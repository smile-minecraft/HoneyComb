package daemonlink

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// SnapshotSection identifies independent read-model sections of a Snapshot so
// event-driven refreshes only re-read the subsets affected by incoming events.
type SnapshotSection uint32

const (
	SectionHealth SnapshotSection = 1 << iota
	SectionProjects
	SectionWork
	SectionSessions
	SectionBots
	SectionNotifications
	SectionPlugins
	SectionTheme
	SectionAgents
	SectionAccounts
	SectionWorkBeeModel

	sectionCount = 11

	// SectionAll covers every read model included in Snapshot.
	SectionAll = SectionHealth |
		SectionProjects |
		SectionWork |
		SectionSessions |
		SectionBots |
		SectionNotifications |
		SectionPlugins |
		SectionTheme |
		SectionAgents |
		SectionAccounts |
		SectionWorkBeeModel
)

// canonicalMissingOrder matches the order Load records missing read models.
var canonicalMissingOrder = []string{
	"projects",
	"sessions",
	"bots",
	"notifications",
	"badge",
	"plugins",
	"theme",
	"accounts",
	"agents",
}

// RefreshMaskForEvent returns the Snapshot sections invalidated by one gateway
// event. Events that do not affect any Snapshot read model return 0; unknown
// event types conservatively return SectionAll.
func RefreshMaskForEvent(ev Event) SnapshotSection {
	switch ev.Type {
	case protocol.EventLogTruncatedType:
		return SectionAll
	case "project.registered":
		return SectionProjects
	case "project.removed":
		return SectionProjects | SectionWork | SectionSessions
	case "work.changed", EventPlanHexMapUpdated:
		return SectionWork
	case "session.created",
		"session.deleted",
		EventSessionUpdated:
		return SectionSessions | SectionBots
	case "session.renamed",
		"session.message",
		"session.worktree.released":
		return SectionSessions
	case BotEventUpdated, BotEventDeleted:
		return SectionBots | SectionSessions
	case BotEventEscalationCreated, BotEventEscalationDecided:
		return SectionBots
	case "notification.created", "notifications.read":
		return SectionNotifications
	case "plugin.changed":
		return SectionPlugins
	case "theme.changed":
		return SectionTheme
	case "acp.changed":
		return SectionAgents | SectionAccounts
	case EventAccountChanged:
		return SectionAccounts
	case "workbee.model.changed":
		return SectionWorkBeeModel
	case EventSessionState,
		"usage.reported",
		EventAgentDispatchChanged,
		EventMCPChanged,
		EventSkillChanged,
		EventCapabilitySyncUpdated,
		EventPRTrainUpdated,
		EventResourceBudgetChanged,
		EventPromptSettingsChanged,
		EventDispatchQuotaChanged,
		"pr.watch.event",
		"dispatch.checkpoint",
		"dispatch.completed",
		"config.changed",
		"subscriptions.changed",
		"genui.action.audit",
		string(protocol.GenUIEventArtifactUpserted),
		string(protocol.GenUIEventArtifactPatched),
		string(protocol.GenUIEventArtifactClosed),
		string(protocol.GenUIEventActionResolved),
		string(protocol.GenUIEventIntellectDirective):
		return 0
	default:
		return SectionAll
	}
}

// RefreshMaskForEvents returns the union of Snapshot sections invalidated by a
// batch of gateway events.
func RefreshMaskForEvents(events []Event) SnapshotSection {
	var mask SnapshotSection
	for _, ev := range events {
		mask |= RefreshMaskForEvent(ev)
		if mask == SectionAll {
			return SectionAll
		}
	}
	return mask
}

// mutationMaskForMethod returns the Snapshot sections invalidated when a
// mutating JSON-RPC call succeeds on this Link, so an immediate Load sees the
// write even before its gateway event arrives on the websocket.
func mutationMaskForMethod(method string) SnapshotSection {
	switch method {
	case MethodHealth,
		MethodCapabilities,
		MethodBadgeState,
		MethodNotificationsList,
		MethodWorkList,
		MethodProjectList,
		MethodSessionList,
		MethodSessionMessages,
		MethodSessionAttachment,
		MethodSessionState,
		MethodSessionWorktreeCheck,
		MethodBotList,
		MethodBotGet,
		MethodBotEscalationList,
		MethodUsageGet,
		MethodPluginList,
		MethodPluginContributions,
		MethodPluginRender,
		MethodThemeGet,
		MethodListEvents,
		MethodAccountList,
		MethodACPList,
		MethodACPRegistrySearch,
		MethodWorkBeeModelGet,
		MethodSubscriptionsList,
		MethodSubscriptionsCatalog,
		MethodSubscriptionsModels,
		MethodSubscriptionsDiscover,
		MethodCredentialsStatus,
		MethodAgentOptions,
		MethodAgentDispatchGet,
		MethodResourceBudgetGet,
		MethodResourceStatus,
		MethodPromptSettingsGet,
		MethodPromptPreview,
		MethodDispatchQuotaGet,
		MethodPRTrainStatus,
		MethodPRTrainPolicyGet,
		MethodRemoteGatewayGet,
		MethodPairingList,
		protocol.GenUIMethodSnapshot:
		return 0
	case MethodSystemShutdown:
		return SectionAll
	case MethodProjectRemove:
		return SectionProjects | SectionWork | SectionSessions
	case MethodSubscriptionsUpsert, MethodSubscriptionsImport, MethodSubscriptionsDelete:
		return SectionWorkBeeModel
	}
	switch {
	case strings.HasPrefix(method, "work."):
		return SectionWork
	case strings.HasPrefix(method, "project."):
		return SectionProjects
	case strings.HasPrefix(method, "session."):
		return SectionSessions | SectionBots
	case strings.HasPrefix(method, "bot."):
		return SectionBots | SectionSessions
	case strings.HasPrefix(method, "notifications."):
		return SectionNotifications
	case strings.HasPrefix(method, "plugin."):
		return SectionPlugins
	case strings.HasPrefix(method, "theme."):
		return SectionTheme
	case strings.HasPrefix(method, "account."):
		return SectionAccounts
	case strings.HasPrefix(method, "acp."):
		return SectionAgents | SectionAccounts
	case strings.HasPrefix(method, "workbee."):
		return SectionWorkBeeModel
	default:
		return 0
	}
}

// Refresh reloads only the requested Snapshot sections from the daemon,
// merging them onto a copy of base and preserving untouched sections and their
// Missing entries. Passing sections == 0 performs no RPCs.
func (l *Link) Refresh(ctx context.Context, base Snapshot, sections SnapshotSection) (Snapshot, error) {
	if ctx != nil && ctx.Err() != nil {
		return Snapshot{}, ctx.Err()
	}
	sections &= SectionAll
	if sections == 0 {
		return cloneSnapshot(base), nil
	}
	return l.refreshSections(ctx, base, sections)
}

// RefreshForEvents reloads only the Snapshot sections affected by events,
// merging them onto a copy of base.
func (l *Link) RefreshForEvents(ctx context.Context, base Snapshot, events []Event) (Snapshot, error) {
	return l.Refresh(ctx, base, RefreshMaskForEvents(events))
}

// LoadFull always reads every Snapshot section from the daemon, bypassing any
// stream-backed incremental cache, and updates the cache when a stream is
// active.
func (l *Link) LoadFull(ctx context.Context) (Snapshot, error) {
	plan := l.cache.plan(true)
	snap, err := l.refreshSections(ctx, Snapshot{}, SectionAll)
	if err != nil {
		return Snapshot{}, err
	}
	l.cache.commit(plan, SectionAll, snap)
	return cloneSnapshot(snap), nil
}

// InvalidateSnapshot marks all cached Snapshot sections dirty so the next Load
// performs a full read from the daemon.
func (l *Link) InvalidateSnapshot() {
	l.cache.invalidate(SectionAll)
}

func (l *Link) refreshSections(ctx context.Context, base Snapshot, sections SnapshotSection) (Snapshot, error) {
	var snap Snapshot
	if sections != SectionAll {
		snap = cloneSnapshot(base)
	}
	missing := make(map[string]bool, len(snap.Missing))
	for _, name := range snap.Missing {
		missing[name] = true
	}

	optional := func(name, method string, params, out any) error {
		delete(missing, name)
		err := l.Call(ctx, method, params, out)
		if err != nil && IsMethodNotFound(err) {
			missing[name] = true
			return nil
		}
		if err != nil {
			return fmt.Errorf("daemonlink: load %s: %w", name, err)
		}
		return nil
	}

	if sections&SectionHealth != 0 {
		health, err := l.Health(ctx)
		if err != nil {
			return Snapshot{}, err
		}
		snap.Health = health
	}
	if sections&SectionProjects != 0 {
		snap.Projects = nil
		if err := optional("projects", MethodProjectList, nil, &snap.Projects); err != nil {
			return Snapshot{}, err
		}
		sort.SliceStable(snap.Projects, func(i, j int) bool {
			return snap.Projects[i].CreatedAt.Before(snap.Projects[j].CreatedAt)
		})
	}
	if sections&SectionWork != 0 {
		work, err := l.loadWork(ctx)
		if err != nil {
			return Snapshot{}, err
		}
		snap.Work = work
	}
	if sections&SectionSessions != 0 {
		snap.Sessions = nil
		if err := optional("sessions", MethodSessionList, nil, &snap.Sessions); err != nil {
			return Snapshot{}, err
		}
		l.markWaiting(ctx, snap.Sessions)
	}
	if sections&SectionBots != 0 {
		snap.Bots = nil
		if err := optional("bots", MethodBotList, nil, &snap.Bots); err != nil {
			return Snapshot{}, err
		}
	}
	if sections&SectionNotifications != 0 {
		snap.Notifications = nil
		if err := optional("notifications", MethodNotificationsList, map[string]int{"limit": allNotifications}, &snap.Notifications); err != nil {
			return Snapshot{}, err
		}
		snap.Badge = protocol.NotificationBadgeState{}
		if err := optional("badge", MethodBadgeState, nil, &snap.Badge); err != nil {
			return Snapshot{}, err
		}
	}
	if sections&SectionPlugins != 0 {
		snap.Plugins = nil
		if err := optional("plugins", MethodPluginContributions, nil, &snap.Plugins); err != nil {
			return Snapshot{}, err
		}
	}
	if sections&SectionTheme != 0 {
		snap.Theme = ThemeState{}
		if err := optional("theme", MethodThemeGet, nil, &snap.Theme); err != nil {
			return Snapshot{}, err
		}
	}
	if sections&SectionAccounts != 0 {
		snap.Accounts = AccountList{}
		if err := optional("accounts", MethodAccountList, nil, &snap.Accounts); err != nil {
			return Snapshot{}, err
		}
	}
	if sections&SectionAgents != 0 {
		delete(missing, "agents")
		snap.Agents = nil
		agents, err := l.ACPList(ctx)
		if err != nil {
			if !IsMethodNotFound(err) {
				return Snapshot{}, fmt.Errorf("daemonlink: load agents: %w", err)
			}
			missing["agents"] = true
		} else {
			snap.Agents = agents
		}
	}
	if sections&SectionWorkBeeModel != 0 {
		snap.WorkBeeModel = ""
		model, err := l.WorkBeeModelGet(ctx)
		if err != nil && !IsMethodNotFound(err) {
			return Snapshot{}, fmt.Errorf("daemonlink: load the WorkBee model: %w", err)
		}
		snap.WorkBeeModel = model.Model
	}

	snap.Missing = buildMissingList(missing)
	return snap, nil
}

func (l *Link) loadWork(ctx context.Context) ([]Work, error) {
	// Project selection happens locally. Read every page before filtering.
	const pageSize = 500
	work := []Work{}
	for {
		var page []Work
		params := map[string]int{"limit": pageSize, "offset": len(work)}
		if err := l.Call(ctx, MethodWorkList, params, &page); err != nil {
			return nil, fmt.Errorf("daemonlink: load work: %w", err)
		}
		// An older daemon ignores offset and repeats the first page.
		if len(work) > 0 && len(page) > 0 && page[0].WorkID == work[0].WorkID {
			break
		}
		work = append(work, page...)
		if len(page) < pageSize {
			break
		}
	}
	return work, nil
}

func buildMissingList(missing map[string]bool) []string {
	if len(missing) == 0 {
		return nil
	}
	out := make([]string, 0, len(missing))
	seen := make(map[string]bool, len(missing))
	for _, name := range canonicalMissingOrder {
		if missing[name] {
			out = append(out, name)
			seen[name] = true
		}
	}
	var extra []string
	for name := range missing {
		if !seen[name] {
			extra = append(extra, name)
		}
	}
	sort.Strings(extra)
	return append(out, extra...)
}

func cloneSnapshot(in Snapshot) Snapshot {
	out := in
	out.Projects = slices.Clone(in.Projects)
	out.Work = slices.Clone(in.Work)
	out.Sessions = slices.Clone(in.Sessions)
	out.Bots = slices.Clone(in.Bots)
	out.Notifications = slices.Clone(in.Notifications)
	out.Badge.ByDomain = maps.Clone(in.Badge.ByDomain)
	out.Badge.ByProject = maps.Clone(in.Badge.ByProject)
	out.Badge.ByChannel = maps.Clone(in.Badge.ByChannel)
	out.Plugins = slices.Clone(in.Plugins)
	out.Theme.Available = slices.Clone(in.Theme.Available)
	out.Agents = slices.Clone(in.Agents)
	if len(in.Accounts.Agents) > 0 {
		out.Accounts.Agents = slices.Clone(in.Accounts.Agents)
		for i := range out.Accounts.Agents {
			out.Accounts.Agents[i].Accounts = slices.Clone(out.Accounts.Agents[i].Accounts)
		}
	}
	out.Missing = slices.Clone(in.Missing)
	return out
}

// snapshotCache tracks which Snapshot sections have been invalidated by gateway
// events or local mutating RPCs while a SubscribeStream is connected. When no
// stream is connected, Load always falls back to a full read.
type snapshotCache struct {
	mu               sync.Mutex
	activeStreams    int
	streamGen        uint64
	hasBase          bool
	base             Snapshot
	eventsSeen       uint64
	loadedEventsSeen uint64
	dirtyEpoch       [sectionCount]uint64
	loadedEpoch      [sectionCount]uint64
}

type loadPlan struct {
	cacheable       bool
	streamGen       uint64
	sections        SnapshotSection
	base            Snapshot
	startEventsSeen uint64
	startEpoch      [sectionCount]uint64
}

func (c *snapshotCache) streamConnected() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.activeStreams++
	c.streamGen++
	if c.activeStreams == 1 {
		c.hasBase = false
		c.loadedEventsSeen = c.eventsSeen
		c.markDirtyLocked(SectionAll)
	}
}

func (c *snapshotCache) streamDisconnected() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.activeStreams > 0 {
		c.activeStreams--
	}
	c.streamGen++
	if c.activeStreams == 0 {
		c.hasBase = false
		c.loadedEventsSeen = c.eventsSeen
		c.markDirtyLocked(SectionAll)
	}
}

func (c *snapshotCache) noteEvent(mask SnapshotSection) {
	c.mu.Lock()
	c.eventsSeen++
	if mask &= SectionAll; mask != 0 {
		c.markDirtyLocked(mask)
	}
	c.mu.Unlock()
}

func (c *snapshotCache) invalidate(mask SnapshotSection) {
	mask &= SectionAll
	if mask == 0 {
		return
	}
	c.mu.Lock()
	c.markDirtyLocked(mask)
	c.mu.Unlock()
}

func (c *snapshotCache) markDirtyLocked(mask SnapshotSection) {
	for i := range sectionCount {
		if mask&(1<<i) != 0 {
			c.dirtyEpoch[i]++
		}
	}
}

func (c *snapshotCache) plan(forceFull bool) loadPlan {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := loadPlan{
		cacheable:       c.activeStreams > 0,
		streamGen:       c.streamGen,
		startEventsSeen: c.eventsSeen,
		startEpoch:      c.dirtyEpoch,
	}
	if forceFull || !p.cacheable || !c.hasBase {
		p.sections = SectionAll
		return p
	}
	var need SnapshotSection
	for i := range sectionCount {
		if c.loadedEpoch[i] != c.dirtyEpoch[i] {
			need |= 1 << i
		}
	}
	if need == 0 {
		// No event or local mutation occurred since the last load: treat this
		// as an explicit out-of-band refresh and read fresh state from the
		// daemon instead of returning a cached snapshot.
		if c.eventsSeen == c.loadedEventsSeen {
			p.sections = SectionAll
			return p
		}
		c.loadedEventsSeen = c.eventsSeen
	}
	p.sections = need
	p.base = cloneSnapshot(c.base)
	return p
}

func (c *snapshotCache) commit(plan loadPlan, fetched SnapshotSection, snap Snapshot) {
	if !plan.cacheable {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.activeStreams == 0 || c.streamGen != plan.streamGen {
		return
	}
	if c.loadedEventsSeen < plan.startEventsSeen {
		c.loadedEventsSeen = plan.startEventsSeen
	}
	if fetched == SectionAll && !c.hasBase {
		c.base = cloneSnapshot(snap)
		c.loadedEpoch = plan.startEpoch
		c.hasBase = true
		return
	}
	if !c.hasBase {
		return
	}
	merged := cloneSnapshot(c.base)
	missing := make(map[string]bool, len(merged.Missing))
	for _, name := range merged.Missing {
		missing[name] = true
	}
	snapMissing := make(map[string]bool, len(snap.Missing))
	for _, name := range snap.Missing {
		snapMissing[name] = true
	}
	updateMissing := func(names ...string) {
		for _, name := range names {
			if snapMissing[name] {
				missing[name] = true
			} else {
				delete(missing, name)
			}
		}
	}
	for i := range sectionCount {
		bit := SnapshotSection(1 << i)
		if fetched&bit == 0 {
			continue
		}
		if c.loadedEpoch[i] > plan.startEpoch[i] {
			continue
		}
		c.loadedEpoch[i] = plan.startEpoch[i]
		switch bit {
		case SectionHealth:
			merged.Health = snap.Health
		case SectionProjects:
			merged.Projects = slices.Clone(snap.Projects)
			updateMissing("projects")
		case SectionWork:
			merged.Work = slices.Clone(snap.Work)
		case SectionSessions:
			merged.Sessions = slices.Clone(snap.Sessions)
			updateMissing("sessions")
		case SectionBots:
			merged.Bots = slices.Clone(snap.Bots)
			updateMissing("bots")
		case SectionNotifications:
			merged.Notifications = slices.Clone(snap.Notifications)
			merged.Badge = snap.Badge
			merged.Badge.ByDomain = maps.Clone(snap.Badge.ByDomain)
			merged.Badge.ByProject = maps.Clone(snap.Badge.ByProject)
			merged.Badge.ByChannel = maps.Clone(snap.Badge.ByChannel)
			updateMissing("notifications", "badge")
		case SectionPlugins:
			merged.Plugins = slices.Clone(snap.Plugins)
			updateMissing("plugins")
		case SectionTheme:
			merged.Theme = snap.Theme
			merged.Theme.Available = slices.Clone(snap.Theme.Available)
			updateMissing("theme")
		case SectionAgents:
			merged.Agents = slices.Clone(snap.Agents)
			updateMissing("agents")
		case SectionAccounts:
			merged.Accounts = snap.Accounts
			if len(snap.Accounts.Agents) > 0 {
				merged.Accounts.Agents = slices.Clone(snap.Accounts.Agents)
				for j := range merged.Accounts.Agents {
					merged.Accounts.Agents[j].Accounts = slices.Clone(merged.Accounts.Agents[j].Accounts)
				}
			}
			updateMissing("accounts")
		case SectionWorkBeeModel:
			merged.WorkBeeModel = snap.WorkBeeModel
		}
	}
	merged.Missing = buildMissingList(missing)
	c.base = merged
}
