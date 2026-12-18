package usage

import (
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Config is the initial content of the usage dock.
type Config struct {
	// Host is the initial execution host; it defaults to HostLocal.
	Host HostKind
	// Editor is the external editor action; it defaults to DefaultEditor.
	Editor Editor
	// Scripts are the project scripts in render order.
	Scripts []ProjectScript
	// PluginActions are the plugin contributed actions. Each action mounts into
	// the section it declares.
	PluginActions []protocol.PluginUsageActionContribution
}

// Controller is the state machine of the bottom-left usage dock. It is owned by
// the UI goroutine, performs no I/O, and is not safe for concurrent use.
type Controller struct {
	expanded    bool
	host        HostKind
	editor      Editor
	scripts     []ProjectScript
	plugins     []protocol.PluginUsageActionContribution
	snapshot    protocol.UsageAndContextSnapshot
	hasSnapshot bool
}

// NewController builds a usage dock controller.
func NewController(cfg Config) (*Controller, error) {
	c := &Controller{
		editor:  cfg.Editor,
		scripts: append([]ProjectScript(nil), cfg.Scripts...),
	}

	switch {
	case cfg.Host == "":
		c.host = HostLocal
	default:
		if err := cfg.Host.Validate(); err != nil {
			return nil, err
		}
		c.host = cfg.Host
	}

	if c.editor.ID == "" && c.editor.Title == "" {
		c.editor = DefaultEditor()
	}
	if err := c.editor.Validate(); err != nil {
		return nil, err
	}

	scriptIDs := make(map[string]struct{}, len(c.scripts))
	for i, script := range c.scripts {
		if err := script.Validate(); err != nil {
			return nil, fmt.Errorf("usage: scripts[%d]: %w", i, err)
		}
		if _, dup := scriptIDs[script.ID]; dup {
			return nil, fmt.Errorf("usage: scripts[%d]: duplicate script id %q", i, script.ID)
		}
		scriptIDs[script.ID] = struct{}{}
	}

	pluginIDs := make(map[string]struct{}, len(cfg.PluginActions))
	for i, contribution := range cfg.PluginActions {
		if err := contribution.Validate(); err != nil {
			return nil, fmt.Errorf("usage: pluginActions[%d]: invalid contribution: %w", i, err)
		}
		section := Section(strings.TrimSpace(contribution.Section))
		if !isSection(section) {
			return nil, fmt.Errorf("usage: pluginActions[%d]: contribution %q mounts into unknown section %q",
				i, contribution.ID, contribution.Section)
		}
		if _, dup := pluginIDs[contribution.ID]; dup {
			return nil, fmt.Errorf("usage: pluginActions[%d]: duplicate contribution id %q", i, contribution.ID)
		}
		pluginIDs[contribution.ID] = struct{}{}
		c.plugins = append(c.plugins, contribution)
	}
	return c, nil
}

// Expanded reports whether the drawer is expanded.
func (c *Controller) Expanded() bool { return c.expanded }

// SetExpanded expands or collapses the drawer and reports whether the state
// changed.
func (c *Controller) SetExpanded(expanded bool) bool {
	if c.expanded == expanded {
		return false
	}
	c.expanded = expanded
	return true
}

// ToggleExpanded flips the drawer and returns the new expansion state.
func (c *Controller) ToggleExpanded() bool {
	c.expanded = !c.expanded
	return c.expanded
}

// Host returns the active execution host.
func (c *Controller) Host() HostKind { return c.host }

// Editor returns the external editor action.
func (c *Controller) Editor() Editor { return c.editor }

// Scripts returns a copy of the project script list.
func (c *Controller) Scripts() []ProjectScript {
	return append([]ProjectScript(nil), c.scripts...)
}

// SetEditor replaces the external editor action.
func (c *Controller) SetEditor(editor Editor) error {
	if err := editor.Validate(); err != nil {
		return err
	}
	c.editor = editor
	return nil
}

// AddScript appends a project script to the Tools section.
func (c *Controller) AddScript(script ProjectScript) error {
	if err := script.Validate(); err != nil {
		return err
	}
	for _, existing := range c.scripts {
		if existing.ID == script.ID {
			return fmt.Errorf("usage: duplicate script id %q", script.ID)
		}
	}
	c.scripts = append(c.scripts, script)
	return nil
}

// SelectHost switches the execution host and emits the matching command.
// Selecting the active host emits nothing.
func (c *Controller) SelectHost(host HostKind) ([]Action, error) {
	if err := host.Validate(); err != nil {
		return nil, err
	}
	if c.host == host {
		return nil, nil
	}
	c.host = host
	return []Action{{
		Kind:     ActionSelectHost,
		Section:  SectionTools,
		RowID:    hostRowID(host),
		TargetID: string(host),
	}}, nil
}

// ApplySnapshot validates a usage projection and stores a defensive copy. An
// invalid snapshot is rejected and leaves the previous projection untouched.
func (c *Controller) ApplySnapshot(snap protocol.UsageAndContextSnapshot) error {
	if err := snap.Validate(); err != nil {
		return fmt.Errorf("usage: invalid snapshot: %w", err)
	}
	clone := snap
	clone.Context = snap.Context.Normalize()
	clone.Quotas = append([]protocol.QuotaBucket(nil), snap.Quotas...)
	if snap.Git != nil {
		git := *snap.Git
		clone.Git = &git
	}
	c.snapshot = clone
	c.hasSnapshot = true
	return nil
}

// Snapshot returns a copy of the current projection and whether one has been
// applied.
func (c *Controller) Snapshot() (protocol.UsageAndContextSnapshot, bool) {
	if !c.hasSnapshot {
		return protocol.UsageAndContextSnapshot{}, false
	}
	clone := c.snapshot
	clone.Quotas = append([]protocol.QuotaBucket(nil), c.snapshot.Quotas...)
	if c.snapshot.Git != nil {
		git := *c.snapshot.Git
		clone.Git = &git
	}
	return clone, true
}

// Context returns the normalized context threshold of the current projection.
func (c *Controller) Context() (protocol.ContextThreshold, bool) {
	if !c.hasSnapshot {
		return protocol.ContextThreshold{}, false
	}
	return c.snapshot.Context, true
}

// OpenDiff returns the payload of the "Changes Uncommitted" row: a jump to the
// right-hand editor diff for the current worktree.
func (c *Controller) OpenDiff() (OpenDiffAction, error) {
	if !c.hasSnapshot || c.snapshot.Git == nil {
		return OpenDiffAction{}, fmt.Errorf("usage: no git status available for the open diff action")
	}
	git := c.snapshot.Git
	return OpenDiffAction{
		SessionID:        c.snapshot.SessionID,
		ProjectID:        c.snapshot.ProjectID,
		Branch:           git.Branch,
		WorktreePath:     git.WorktreePath,
		UncommittedFiles: git.UncommittedFiles,
		Additions:        git.Additions,
		Deletions:        git.Deletions,
	}, nil
}

// Meters returns the context meter followed by one meter per provider quota
// bucket. The context meter carries the normalized prune and compact markers;
// every quota bucket carries its pace marker when one is set.
func (c *Controller) Meters() []Meter {
	if !c.hasSnapshot {
		return nil
	}
	ctx := c.snapshot.Context
	meters := make([]Meter, 0, 1+len(c.snapshot.Quotas))
	meters = append(meters, Meter{
		ID:         RowContext,
		Title:      "Context",
		Detail:     fmt.Sprintf("%d / %d tokens", ctx.UsedTokens, ctx.MaxTokens),
		Percent:    contextPercent(ctx),
		TrackToken: TokenTrackBg,
		FillToken:  TokenTrackFill,
		Markers: []MeterMarker{
			{
				Kind:    MarkerPrune,
				Percent: ctx.PruneThresholdPercent,
				Label:   percentLabel(ctx.PruneThresholdPercent),
				Token:   TokenStatusReview,
			},
			{
				Kind:    MarkerCompact,
				Percent: ctx.CompactThresholdPercent,
				Label:   percentLabel(ctx.CompactThresholdPercent),
				Token:   TokenSignalRed,
			},
		},
	})
	for _, bucket := range c.snapshot.Quotas {
		meter := Meter{
			ID:         quotaRowID(bucket),
			Title:      bucket.Label,
			Detail:     quotaDetail(bucket),
			Percent:    quotaPercent(bucket),
			TrackToken: TokenTrackBg,
			FillToken:  TokenTrackFill,
		}
		if bucket.PaceMarkerPercent > 0 {
			meter.Markers = []MeterMarker{{
				Kind:    MarkerPace,
				Percent: clampPercent(bucket.PaceMarkerPercent),
				Label:   percentLabel(bucket.PaceMarkerPercent),
				Token:   TokenAccentHoney,
			}}
		}
		meters = append(meters, meter)
	}
	return meters
}

// Bar returns the always visible context strip view.
func (c *Controller) Bar() Bar {
	bar := Bar{
		Expanded:    c.expanded,
		Background:  TokenBgDeck,
		Foreground:  TokenTextPrimary,
		BranchToken: TokenTextSecondary,
		Border:      TokenBorderHairline,
		TrackToken:  TokenTrackBg,
		FillToken:   TokenTrackFill,
	}
	if !c.hasSnapshot {
		bar.Foreground = TokenTextMuted
		return bar
	}
	percent := contextPercent(c.snapshot.Context)
	bar.HasContext = true
	bar.Percent = percent
	bar.PercentLabel = percentLabel(percent)
	if git := c.snapshot.Git; git != nil {
		bar.HasGit = true
		bar.Branch = git.Branch
	}
	return bar
}

// Sections returns the three drawer sections in render order. A collapsed
// drawer renders no sections.
func (c *Controller) Sections() []SectionView {
	if !c.expanded {
		return nil
	}
	return c.buildSections()
}

// buildSections builds the drawer sections regardless of the expansion state so
// that row lookups keep working while the drawer is collapsed.
func (c *Controller) buildSections() []SectionView {
	return []SectionView{
		c.section(SectionTools, c.toolsRows()),
		c.section(SectionGit, c.gitRows()),
		c.section(SectionMeters, c.meterRows()),
	}
}

// section wraps the rows of a drawer section.
func (c *Controller) section(section Section, rows []Row) SectionView {
	return SectionView{
		Section:    section,
		Title:      SectionTitle(section),
		Background: TokenBgElevated,
		Border:     TokenBorderHairline,
		Rows:       rows,
	}
}

// toolsRows builds the host, editor, and project script rows.
func (c *Controller) toolsRows() []Row {
	rows := make([]Row, 0, 3+len(c.scripts)+len(c.plugins))
	for _, host := range HostKindValues() {
		rows = append(rows, c.hostRow(host))
	}
	rows = append(rows,
		Row{
			ID:          RowEditor,
			Kind:        RowKindAction,
			Section:     SectionTools,
			Title:       c.editor.Title,
			Detail:      c.editor.ID,
			Icon:        IconEditor,
			Background:  TokenBgDeck,
			Foreground:  TokenTextPrimary,
			DetailToken: TokenTextMuted,
		},
		Row{
			ID:         RowAddScript,
			Kind:       RowKindAction,
			Section:    SectionTools,
			Title:      "+ Add project script",
			Icon:       IconPlus,
			Background: TokenBgDeck,
			Foreground: TokenTextPrimary,
			Border:     TokenBorderDefault,
		},
	)
	for _, script := range c.scripts {
		rows = append(rows, Row{
			ID:          RowScriptPrefix + script.ID,
			Kind:        RowKindAction,
			Section:     SectionTools,
			Title:       script.Name,
			Detail:      script.Command,
			Icon:        IconScript,
			Background:  TokenBgDeck,
			Foreground:  TokenTextPrimary,
			DetailToken: TokenTextMuted,
		})
	}
	return append(rows, c.pluginRows(SectionTools)...)
}

// hostRow builds one host toggle row.
func (c *Controller) hostRow(host HostKind) Row {
	row := Row{
		ID:         hostRowID(host),
		Kind:       RowKindToggle,
		Section:    SectionTools,
		Title:      "Local Host",
		Icon:       IconHostLocal,
		Background: TokenBgDeck,
		Foreground: TokenTextSecondary,
	}
	if host == HostRemote {
		row.Title = "Remote Host"
		row.Icon = IconHostRemote
	}
	if c.host == host {
		row.Active = true
		row.Background = TokenBgActive
		row.Foreground = TokenTextPrimary
	}
	return row
}

// gitRows builds the branch, worktree, publish, and uncommitted changes rows.
// The section stays empty until a projection with git status arrives.
func (c *Controller) gitRows() []Row {
	rows := make([]Row, 0, 5+len(c.plugins))
	if c.hasSnapshot && c.snapshot.Git != nil {
		git := c.snapshot.Git
		publishDetail := "Not published"
		publishForeground := TokenTextPrimary
		if git.Published {
			publishDetail = "Published"
			publishForeground = TokenStatusSuccess
		}
		rows = append(rows,
			Row{
				ID:          RowBranch,
				Kind:        RowKindAction,
				Section:     SectionGit,
				Title:       "Switch Branch",
				Detail:      git.Branch,
				Icon:        IconBranch,
				Background:  TokenBgDeck,
				Foreground:  TokenTextPrimary,
				DetailToken: TokenTextMuted,
			},
			Row{
				ID:          RowWorktree,
				Kind:        RowKindAction,
				Section:     SectionGit,
				Title:       "Switch Worktree",
				Detail:      git.WorktreePath,
				Icon:        IconWorktree,
				Background:  TokenBgDeck,
				Foreground:  TokenTextPrimary,
				DetailToken: TokenTextMuted,
			},
			Row{
				ID:          RowPublish,
				Kind:        RowKindAction,
				Section:     SectionGit,
				Title:       "Publish repository",
				Detail:      publishDetail,
				Icon:        IconPublish,
				Background:  TokenBgDeck,
				Foreground:  publishForeground,
				DetailToken: TokenTextMuted,
				Disabled:    git.Published,
			},
			Row{
				ID:          RowChanges,
				Kind:        RowKindAction,
				Section:     SectionGit,
				Title:       changesTitle(git.Additions, git.Deletions),
				Detail:      fmt.Sprintf("%d files", git.UncommittedFiles),
				Icon:        IconDiff,
				Background:  TokenBgDeck,
				Foreground:  TokenTextPrimary,
				DetailToken: TokenTextMuted,
			},
		)
	}
	return append(rows, c.pluginRows(SectionGit)...)
}

// changesTitle renders the "Changes Uncommitted (+N -M)" row title.
func changesTitle(additions, deletions int64) string {
	return fmt.Sprintf("Changes Uncommitted (+%d -%d)", additions, deletions)
}

// meterRows builds the context meter row, the quota meter rows, and the plugin
// actions that mount into the meters section.
func (c *Controller) meterRows() []Row {
	meters := c.Meters()
	rows := make([]Row, 0, len(meters)+len(c.plugins))
	for _, meter := range meters {
		meter := meter
		rows = append(rows, Row{
			ID:          meter.ID,
			Kind:        RowKindMeter,
			Section:     SectionMeters,
			Title:       meter.Title,
			Detail:      meter.Detail,
			Icon:        IconMeter,
			Background:  TokenBgDeck,
			Foreground:  TokenTextPrimary,
			DetailToken: TokenTextMuted,
			Meter:       &meter,
		})
	}
	return append(rows, c.pluginRows(SectionMeters)...)
}

// pluginRows builds the plugin action rows that mount into one section.
func (c *Controller) pluginRows(section Section) []Row {
	rows := make([]Row, 0, len(c.plugins))
	for _, contribution := range c.plugins {
		if Section(strings.TrimSpace(contribution.Section)) != section {
			continue
		}
		icon := strings.TrimSpace(contribution.Icon)
		if icon == "" {
			icon = IconPlugin
		}
		rows = append(rows, Row{
			ID:          pluginRowID(section, contribution.ID),
			Kind:        RowKindAction,
			Section:     section,
			Title:       contribution.Title,
			Detail:      contribution.Command,
			Icon:        icon,
			Background:  TokenBgDeck,
			Foreground:  TokenTextPrimary,
			DetailToken: TokenTextMuted,
		})
	}
	return rows
}

// hostRowID returns the row identifier of a host toggle.
func hostRowID(host HostKind) string {
	if host == HostRemote {
		return RowHostRemote
	}
	return RowHostLocal
}

// quotaRowID returns the row identifier of a quota bucket meter.
func quotaRowID(bucket protocol.QuotaBucket) string {
	return RowQuotaPrefix + bucket.Provider + "." + string(bucket.Window)
}

// pluginRowID returns the row identifier of a plugin usage action.
func pluginRowID(section Section, contributionID string) string {
	return RowPluginPrefix + string(section) + "." + contributionID
}

// Activate dispatches a click on one drawer row and returns the emitted
// commands. Meter rows are read only and reject activation.
func (c *Controller) Activate(rowID string) ([]Action, error) {
	row, ok := c.findRow(rowID)
	if !ok {
		return nil, fmt.Errorf("usage: unknown row %q", rowID)
	}
	if row.Kind == RowKindMeter {
		return nil, fmt.Errorf("usage: row %q is read only", rowID)
	}
	if row.Disabled {
		return nil, fmt.Errorf("usage: row %q is disabled", rowID)
	}
	switch {
	case rowID == RowHostLocal:
		return c.SelectHost(HostLocal)
	case rowID == RowHostRemote:
		return c.SelectHost(HostRemote)
	case rowID == RowEditor:
		return []Action{{
			Kind:     ActionSelectEditor,
			Section:  SectionTools,
			RowID:    RowEditor,
			TargetID: c.editor.ID,
		}}, nil
	case rowID == RowAddScript:
		return []Action{{
			Kind:    ActionAddProjectScript,
			Section: SectionTools,
			RowID:   RowAddScript,
		}}, nil
	case strings.HasPrefix(rowID, RowScriptPrefix):
		return c.scriptAction(rowID)
	case rowID == RowBranch:
		git, err := c.gitSummary()
		if err != nil {
			return nil, err
		}
		return []Action{{
			Kind:     ActionSwitchBranch,
			Section:  SectionGit,
			RowID:    RowBranch,
			TargetID: git.Branch,
		}}, nil
	case rowID == RowWorktree:
		git, err := c.gitSummary()
		if err != nil {
			return nil, err
		}
		return []Action{{
			Kind:     ActionSwitchWorktree,
			Section:  SectionGit,
			RowID:    RowWorktree,
			TargetID: git.WorktreePath,
		}}, nil
	case rowID == RowPublish:
		git, err := c.gitSummary()
		if err != nil {
			return nil, err
		}
		return []Action{{
			Kind:     ActionPublishRepository,
			Section:  SectionGit,
			RowID:    RowPublish,
			TargetID: git.Branch,
		}}, nil
	case rowID == RowChanges:
		diff, err := c.OpenDiff()
		if err != nil {
			return nil, err
		}
		return []Action{{
			Kind:    ActionOpenDiff,
			Section: SectionGit,
			RowID:   RowChanges,
			Diff:    &diff,
		}}, nil
	case strings.HasPrefix(rowID, RowPluginPrefix):
		return c.pluginAction(rowID)
	default:
		return nil, fmt.Errorf("usage: row %q has no interaction", rowID)
	}
}

// scriptAction builds the run command of a project script row.
func (c *Controller) scriptAction(rowID string) ([]Action, error) {
	id := strings.TrimPrefix(rowID, RowScriptPrefix)
	for _, script := range c.scripts {
		if script.ID == id {
			return []Action{{
				Kind:     ActionRunProjectScript,
				Section:  SectionTools,
				RowID:    rowID,
				TargetID: script.ID,
				Command:  script.Command,
			}}, nil
		}
	}
	return nil, fmt.Errorf("usage: unknown script %q", id)
}

// pluginAction builds the command of a plugin usage action row.
func (c *Controller) pluginAction(rowID string) ([]Action, error) {
	for _, contribution := range c.plugins {
		section := Section(strings.TrimSpace(contribution.Section))
		if pluginRowID(section, contribution.ID) != rowID {
			continue
		}
		return []Action{{
			Kind:     ActionPluginCommand,
			Section:  section,
			RowID:    rowID,
			TargetID: contribution.ID,
			Command:  contribution.Command,
		}}, nil
	}
	return nil, fmt.Errorf("usage: unknown plugin action row %q", rowID)
}

// gitSummary returns the git projection or an error when none is available.
func (c *Controller) gitSummary() (protocol.GitStatusSummary, error) {
	if !c.hasSnapshot || c.snapshot.Git == nil {
		return protocol.GitStatusSummary{}, fmt.Errorf("usage: no git status available")
	}
	return *c.snapshot.Git, nil
}

// findRow looks up a drawer row by identifier.
func (c *Controller) findRow(rowID string) (Row, bool) {
	for _, section := range c.buildSections() {
		for _, row := range section.Rows {
			if row.ID == rowID {
				return row, true
			}
		}
	}
	return Row{}, false
}

// Height returns the dock height for the current expansion state.
func (c *Controller) Height() float64 {
	height := float64(BarHeight)
	if !c.expanded {
		return height
	}
	for _, section := range c.buildSections() {
		height += float64(SectionHeaderHeight) + float64(len(section.Rows)*RowHeight)
	}
	return height
}
