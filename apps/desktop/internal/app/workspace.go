package app

import (
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/usage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Workspace is the structural state honeycombd owns: the projects of the
// rail, the sessions and bots of the sidebar, and the plugins whose
// contributions the panes mount. Work items, transcripts, usage and
// notifications stream in separately through the Apply methods.
type Workspace struct {
	Projects []rail.ProjectSlot
	Sessions []sidebar.Session
	// Bots are the bot direct message rows of the sidebar, as the daemon
	// reported them with the unread counts of the badge projection.
	Bots []sidebar.BotDM
	// LocalBots are the bots of this computer the shell caches and updates from
	// the bot events of the gateway stream. The daemon ships no bot of its own,
	// so the cache holds exactly the bots the user created.
	LocalBots []LocalBot
	// Plugins are the enabled plugin manifests the daemon reported; their
	// channels, surfaces and usage actions join the locally installed ones.
	Plugins []protocol.PluginManifest
}

// The bot lifecycle events the shell applies to the cached bots.
const (
	// BotEventUpdated reports that a bot was created, changed or reset.
	BotEventUpdated = "bot.updated"
	// BotEventDeleted reports that a bot was removed.
	BotEventDeleted = "bot.deleted"
	// BotEventEscalationCreated reports that a bot raised an escalation.
	BotEventEscalationCreated = "bot.escalation.created"
	// BotEventEscalationDecided reports that a person answered an escalation.
	BotEventEscalationDecided = "bot.escalation.decided"
)

// The escalation statuses of BotEscalation.Status.
const (
	// BotEscalationPending is an escalation nobody answered yet.
	BotEscalationPending = "pending"
	// BotEscalationApproved is an escalation a person approved.
	BotEscalationApproved = "approved"
	// BotEscalationRejected is an escalation a person rejected.
	BotEscalationRejected = "rejected"
)

// LocalBot is one bot of this computer the shell caches from honeycombd. Every
// field comes from the daemon: the shell adds no built-in bot and no required
// domain, and Domain stays the optional label the user filed the bot under.
type LocalBot struct {
	ID           string
	Kind         string
	Name         string
	Description  string
	Avatar       string
	Domain       string
	SystemPrompt string
	Agent        string
	Account      string
	Options      map[string]string
	SessionID    string
	Enabled      bool
	Status       string
	Online       bool
	Adapters     []string
}

// BotEscalation is one request a bot raised for a person to answer.
type BotEscalation struct {
	ID        string
	BotID     string
	SessionID string
	Title     string
	Question  string
	Context   string
	Options   []string
	Status    string
	Decision  string
	Note      string
}

// Pending reports whether nobody answered the escalation yet.
func (e BotEscalation) Pending() bool {
	return e.Status == "" || e.Status == BotEscalationPending
}

// BotEvent is one change of the local bot state, as the gateway stream
// reported it.
type BotEvent struct {
	// Kind is one of the BotEvent values.
	Kind string
	// Bot is the bot a bot.updated event carries.
	Bot LocalBot
	// BotID names the bot a bot.deleted event removed, and the bot of the
	// escalation the event carries.
	BotID string
	// Escalation is the escalation of an escalation event.
	Escalation BotEscalation
}

// LivePlugins reports the plugin manifests the daemon reported last.
func (s *Shell) LivePlugins() []protocol.PluginManifest {
	return append([]protocol.PluginManifest(nil), s.livePlugins...)
}

// Sessions reports the sidebar sessions of the last workspace.
func (s *Shell) Sessions() []sidebar.Session {
	return append([]sidebar.Session(nil), s.sessions...)
}

// Bots reports the sidebar bots of the last workspace.
func (s *Shell) Bots() []sidebar.BotDM {
	return append([]sidebar.BotDM(nil), s.bots...)
}

// LocalBots reports the bots of this computer the shell caches. The cache holds
// exactly what the daemon reported: the shell ships no bot of its own.
func (s *Shell) LocalBots() []LocalBot {
	return append([]LocalBot(nil), s.localBots...)
}

// BotEscalations reports the escalations the cached bots raised, in the order
// the daemon reported them.
func (s *Shell) BotEscalations() []BotEscalation {
	return append([]BotEscalation(nil), s.botEscalations...)
}

// SetLocalBots replaces the cached bots with the list honeycombd answered and
// refreshes the bot list of the sidebar.
func (s *Shell) SetLocalBots(bots []LocalBot) error {
	cached := make([]LocalBot, 0, len(bots))
	for i, bot := range bots {
		bot = normalizeLocalBot(bot)
		if bot.ID == "" {
			return fmt.Errorf("app: localBots[%d] has no id", i)
		}
		cached = append(cached, bot)
	}
	s.localBots = cached
	return s.reloadBots()
}

// ApplyBotEvent applies one bot lifecycle event to the cached bots and the
// escalations they raised, and refreshes the bot list of the sidebar. A bot
// event never adds a session to the project session list: the sessions a bot
// runs stay out of SidebarSessions.
func (s *Shell) ApplyBotEvent(ev BotEvent) error {
	switch ev.Kind {
	case BotEventUpdated:
		bot := normalizeLocalBot(ev.Bot)
		if bot.ID == "" {
			bot.ID = strings.TrimSpace(ev.BotID)
		}
		if bot.ID == "" {
			return fmt.Errorf("app: bot.updated event names no bot")
		}
		s.upsertLocalBot(bot)
	case BotEventDeleted:
		botID := strings.TrimSpace(ev.BotID)
		if botID == "" {
			botID = strings.TrimSpace(ev.Bot.ID)
		}
		if botID == "" {
			return fmt.Errorf("app: bot.deleted event names no bot")
		}
		s.deleteLocalBot(botID)
	case BotEventEscalationCreated, BotEventEscalationDecided:
		if err := s.applyBotEscalation(ev.Escalation); err != nil {
			return err
		}
	default:
		return fmt.Errorf("app: unknown bot event %q", ev.Kind)
	}
	return s.reloadBots()
}

// SidebarSessions reports the project sessions of the sidebar. A session a bot
// runs is dropped: a bot conversation belongs to the bot list and never joins
// the project session list on the left.
func (s *Shell) SidebarSessions() []sidebar.Session {
	return projectSessions(s.sessions)
}

// projectSessions drops the sessions a bot runs from a session list.
func projectSessions(sessions []sidebar.Session) []sidebar.Session {
	out := make([]sidebar.Session, 0, len(sessions))
	for _, session := range sessions {
		if session.Kind == sidebar.SessionKindBot {
			continue
		}
		out = append(out, session)
	}
	return out
}

// normalizeLocalBot fills the defaults of a bot the daemon reported: a bot that
// names no kind is one the user created on this computer, and the name falls
// back to the identifier so the row stays accessible.
func normalizeLocalBot(bot LocalBot) LocalBot {
	bot.ID = strings.TrimSpace(bot.ID)
	bot.Name = strings.TrimSpace(bot.Name)
	bot.Domain = strings.TrimSpace(bot.Domain)
	bot.Status = strings.TrimSpace(bot.Status)
	if bot.Kind == "" {
		bot.Kind = sidebar.BotKindNative
	}
	if bot.Name == "" {
		bot.Name = bot.ID
	}
	return bot
}

// upsertLocalBot stores one bot, replacing the bot of the same id in place and
// appending a bot the cache does not know yet.
func (s *Shell) upsertLocalBot(bot LocalBot) {
	for i := range s.localBots {
		if s.localBots[i].ID == bot.ID {
			s.localBots[i] = bot
			return
		}
	}
	s.localBots = append(s.localBots, bot)
}

// deleteLocalBot removes one bot and the escalations it raised.
func (s *Shell) deleteLocalBot(botID string) {
	bots := make([]LocalBot, 0, len(s.localBots))
	for _, bot := range s.localBots {
		if bot.ID != botID {
			bots = append(bots, bot)
		}
	}
	s.localBots = bots
	escalations := make([]BotEscalation, 0, len(s.botEscalations))
	for _, escalation := range s.botEscalations {
		if escalation.BotID != botID {
			escalations = append(escalations, escalation)
		}
	}
	s.botEscalations = escalations
}

// applyBotEscalation stores one escalation a bot raised or a person answered,
// replacing the escalation of the same id in place. An escalation nobody
// answered yet is pending, which is what the daemon reports for it.
func (s *Shell) applyBotEscalation(escalation BotEscalation) error {
	escalation.ID = strings.TrimSpace(escalation.ID)
	if escalation.ID == "" {
		return fmt.Errorf("app: bot escalation event names no escalation")
	}
	if escalation.Status == "" {
		escalation.Status = BotEscalationPending
	}
	for i := range s.botEscalations {
		if s.botEscalations[i].ID == escalation.ID {
			s.botEscalations[i] = escalation
			return nil
		}
	}
	s.botEscalations = append(s.botEscalations, escalation)
	return nil
}

// botRows converts the cached bots into the bot direct message rows of the
// sidebar, carrying the live status of each bot.
func (s *Shell) botRows() []sidebar.BotDM {
	out := make([]sidebar.BotDM, 0, len(s.localBots))
	for _, bot := range s.localBots {
		out = append(out, sidebar.BotDM{
			ID:     bot.ID,
			Title:  bot.Name,
			Detail: bot.Description,
			Kind:   bot.Kind,
			Domain: bot.Domain,
			Status: bot.Status,
			Online: bot.Online,
			Unread: s.botUnread(bot.ID),
		})
	}
	return out
}

// botUnread reports the unread count the bot list holds for one bot, so a live
// bot update never clears the badge the notification projection set.
func (s *Shell) botUnread(id string) int64 {
	for _, row := range s.bots {
		if row.ID == id {
			return row.Unread
		}
	}
	return 0
}

// mergeBotRows combines the rows the workspace supplied with the rows the cached
// bots stand for. A cached bot wins, and it keeps the unread count of the row
// the badge projection filled.
func mergeBotRows(supplied, cached []sidebar.BotDM) []sidebar.BotDM {
	out := make([]sidebar.BotDM, 0, len(cached)+len(supplied))
	index := make(map[string]int, len(cached))
	for _, row := range cached {
		index[row.ID] = len(out)
		out = append(out, row)
	}
	for _, row := range supplied {
		if at, exists := index[row.ID]; exists {
			out[at].Unread = row.Unread
			continue
		}
		index[row.ID] = len(out)
		out = append(out, row)
	}
	return out
}

// reloadBots rebuilds the bot list of the sidebar from the cached bots without
// touching the sessions, the plugin channels, the selection or the mode.
func (s *Shell) reloadBots() error {
	rows := mergeBotRows(s.botSeeds, s.botRows())
	if err := s.sidebar.Reload(sidebar.Config{
		Sessions:       projectSessions(s.sessions),
		Bots:           rows,
		PluginChannels: append([]protocol.PluginChannelContribution(nil), s.channels...),
	}); err != nil {
		return fmt.Errorf("app: reload bots: %w", err)
	}
	s.bots = rows
	return nil
}

// ReplaceWorkspace swaps the projects, sessions, bots and live plugins in
// place. Every selection, the sidebar mode and collapse state, the usage
// drawer and the deck keep their state, so a live update never resets what
// the user is looking at.
func (s *Shell) ReplaceWorkspace(ws Workspace) error {
	if err := s.rail.SetProjects(ws.Projects); err != nil {
		return fmt.Errorf("app: replace projects: %w", err)
	}
	channels, surfaces, actions := s.pluginContributions(ws.Plugins)
	s.channels = append([]protocol.PluginChannelContribution(nil), channels...)
	s.sessions = append([]sidebar.Session(nil), ws.Sessions...)
	s.localBots = make([]LocalBot, 0, len(ws.LocalBots))
	for _, bot := range ws.LocalBots {
		if bot = normalizeLocalBot(bot); bot.ID != "" {
			s.localBots = append(s.localBots, bot)
		}
	}
	s.botSeeds = append([]sidebar.BotDM(nil), ws.Bots...)
	if err := s.reloadBots(); err != nil {
		return err
	}
	if err := s.reloadUsage(actions); err != nil {
		return err
	}
	for _, surface := range surfaces {
		if _, exists := s.deck.Surfaces().Entry(surface.ID); exists {
			continue
		}
		if err := s.deck.MountPluginSurface(surface); err != nil {
			return fmt.Errorf("app: mount plugin surface %s: %w", surface.ID, err)
		}
	}
	s.livePlugins = append([]protocol.PluginManifest(nil), ws.Plugins...)
	return s.syncBadges()
}

// pluginContributions merges the locally enabled plugins with the live ones,
// the local manifest winning when both name the same contribution id.
func (s *Shell) pluginContributions(live []protocol.PluginManifest) (
	[]protocol.PluginChannelContribution, []protocol.PluginSurfaceContribution, []protocol.PluginUsageActionContribution,
) {
	var channels []protocol.PluginChannelContribution
	var surfaces []protocol.PluginSurfaceContribution
	var actions []protocol.PluginUsageActionContribution
	seen := map[string]bool{}
	add := func(manifest protocol.PluginManifest) {
		for _, c := range manifest.Contributes.Channels {
			if !seen["channel:"+c.ID] {
				seen["channel:"+c.ID] = true
				channels = append(channels, c)
			}
		}
		for _, c := range manifest.Contributes.Surfaces {
			if !seen["surface:"+c.ID] {
				seen["surface:"+c.ID] = true
				surfaces = append(surfaces, c)
			}
		}
		for _, c := range manifest.Contributes.UsageActions {
			if !seen["action:"+c.ID] {
				seen["action:"+c.ID] = true
				actions = append(actions, c)
			}
		}
	}
	for _, manifest := range s.settings.EnabledPlugins() {
		add(manifest)
	}
	for _, manifest := range live {
		add(manifest)
	}
	return channels, surfaces, actions
}

// reloadUsage rebuilds the usage drawer with a new set of plugin actions and
// carries its host, editor, scripts, expansion and snapshot over.
func (s *Shell) reloadUsage(actions []protocol.PluginUsageActionContribution) error {
	previous := s.usage
	next, err := usage.NewController(usage.Config{
		Host:          previous.Host(),
		Editor:        previous.Editor(),
		Scripts:       previous.Scripts(),
		PluginActions: actions,
	})
	if err != nil {
		return fmt.Errorf("app: replace usage actions: %w", err)
	}
	next.SetExpanded(previous.Expanded())
	if snap, ok := previous.Snapshot(); ok {
		if err := next.ApplySnapshot(snap); err != nil {
			return fmt.Errorf("app: carry usage snapshot: %w", err)
		}
	}
	s.usage = next
	return nil
}

// SyncNotifications replaces the drawer with the daemon's feed and badge.
func (s *Shell) SyncNotifications(items []Notification, state protocol.NotificationBadgeState) error {
	if err := s.notifications.Sync(items, state); err != nil {
		return err
	}
	return s.syncBadges()
}
