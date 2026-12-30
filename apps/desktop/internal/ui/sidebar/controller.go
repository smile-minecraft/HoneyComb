package sidebar

import (
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// SearchPlaceholder is the placeholder text of the bot search field.
const SearchPlaceholder = "Search bots"

// Config is the initial sidebar content.
type Config struct {
	// Sessions is the main agent session list in render order.
	Sessions []Session
	// Bots is the bot direct message list in render order.
	Bots []BotDM
	// PluginChannels are the plugin contributed channels. Contributions with
	// section "overview" join the pinned overview section; every other
	// contribution opens its own plugin section.
	PluginChannels []protocol.PluginChannelContribution
}

// pluginSection is a plugin-owned sidebar section.
type pluginSection struct {
	id    Section
	title string
	rows  []Row
}

// Controller is the state machine of the second-level sidebar. It is owned by
// the UI goroutine, performs no I/O, and is not safe for concurrent use.
type Controller struct {
	mode      rail.Mode
	collapsed bool
	width     float64
	query     string
	overview  []Row
	plugins   []pluginSection
	sessions  []Row
	// tops has the index of the row every session belongs under.
	tops []int
	// botModels are the bot entries the rows are built from, so a live status
	// or unread update rebuilds the row from its model instead of a lossy row.
	botModels []BotDM
	bots      []Row
	selection map[rail.Mode]string
	// folded has the sessions whose dispatched sessions are hidden. It also
	// remembers those of projects that are not open.
	folded map[string]bool
}

// NewController builds a sidebar controller. Row identifiers must be unique
// across the built-in overview channels, the plugin channels, the sessions, and
// the bots.
func NewController(cfg Config) (*Controller, error) {
	c := &Controller{
		mode:      rail.ModeProject,
		width:     DefaultWidth,
		selection: map[rail.Mode]string{},
		folded:    map[string]bool{},
	}

	seen := make(map[string]struct{}, len(cfg.Sessions)+len(cfg.Bots)+len(cfg.PluginChannels)+2)
	claim := func(id, origin string) error {
		if _, dup := seen[id]; dup {
			return fmt.Errorf("sidebar: duplicate row id %q (%s)", id, origin)
		}
		seen[id] = struct{}{}
		return nil
	}

	c.overview = builtinOverviewRows()
	for _, row := range c.overview {
		if err := claim(row.ID, "built-in overview channel"); err != nil {
			return nil, err
		}
	}

	for i, contribution := range cfg.PluginChannels {
		row, section, err := pluginRow(contribution)
		if err != nil {
			return nil, fmt.Errorf("sidebar: pluginChannels[%d]: %w", i, err)
		}
		if err := claim(row.ID, "plugin channel"); err != nil {
			return nil, err
		}
		if section == SectionOverview {
			c.overview = append(c.overview, row)
			continue
		}
		c.addPluginRow(section, row)
	}

	for i, session := range cfg.Sessions {
		if err := session.Validate(); err != nil {
			return nil, fmt.Errorf("sidebar: sessions[%d]: %w", i, err)
		}
		if err := claim(session.ID, "session"); err != nil {
			return nil, err
		}
		c.sessions = append(c.sessions, sessionRow(session))
	}
	c.tops = topRows(c.sessions)

	for i, bot := range cfg.Bots {
		if err := bot.Validate(); err != nil {
			return nil, fmt.Errorf("sidebar: bots[%d]: %w", i, err)
		}
		if err := claim(bot.ID, "bot"); err != nil {
			return nil, err
		}
		c.botModels = append(c.botModels, bot)
		c.bots = append(c.bots, botRow(bot))
	}
	return c, nil
}

// addPluginRow appends a row to the plugin section with the given identifier,
// creating the section on first use so contributions keep their registration
// order.
func (c *Controller) addPluginRow(section Section, row Row) {
	for i := range c.plugins {
		if c.plugins[i].id == section {
			c.plugins[i].rows = append(c.plugins[i].rows, row)
			return
		}
	}
	c.plugins = append(c.plugins, pluginSection{
		id:    section,
		title: displayTitle(string(section)),
		rows:  []Row{row},
	})
}

// builtinOverviewRows returns the pinned overview channels.
func builtinOverviewRows() []Row {
	return []Row{
		channelRow(ChannelHexMapID, "Hex Map", IconHexMap, SectionOverview),
		channelRow(ChannelTaskBoardID, "Task Board", IconKanban, SectionOverview),
	}
}

// channelRow builds a built-in overview channel row.
func channelRow(id, title, icon string, section Section) Row {
	return Row{
		ID:         id,
		Kind:       RowKindChannel,
		Section:    section,
		Title:      title,
		Icon:       icon,
		Background: TokenBgSidebar,
		Foreground: TokenTextSecondary,
		Accent:     TokenAccentHoney,
	}
}

// pluginRow validates a plugin channel contribution and builds its row. It
// returns the section the row belongs to: either the pinned overview section or
// the dedicated plugin section declared by the contribution.
func pluginRow(contribution protocol.PluginChannelContribution) (Row, Section, error) {
	if err := contribution.Validate(); err != nil {
		return Row{}, "", fmt.Errorf("invalid contribution: %w", err)
	}
	section := Section(strings.TrimSpace(contribution.Section))
	if section == SectionSessions {
		return Row{}, "", fmt.Errorf("contribution %q must use the overview section or its own section, got %q",
			contribution.ID, section)
	}
	icon := strings.TrimSpace(contribution.Icon)
	if icon == "" {
		icon = IconPlugin
	}
	row := Row{
		ID:         contribution.ID,
		Kind:       RowKindPlugin,
		Section:    section,
		Title:      contribution.Title,
		Icon:       icon,
		Background: TokenBgSidebar,
		Foreground: TokenTextSecondary,
		Accent:     TokenAccentHoney,
	}
	return row, section, nil
}

// sessionRow builds a main agent session row.
func sessionRow(session Session) Row {
	marker, err := AgentMarkerFor(session.Tier)
	if err != nil {
		// NewController validates the tier before building rows, so the marker
		// is always available here.
		marker = AgentMarker{Tier: session.Tier, Key: string(session.Tier), Token: TokenTextSecondary}
	}
	icon := session.Icon
	if icon == "" {
		icon = IconSession
	}
	row := Row{
		ID:             session.ID,
		Kind:           RowKindSession,
		Section:        SectionSessions,
		Title:          session.Title,
		Icon:           icon,
		Agent:          strings.TrimSpace(session.Agent),
		Marker:         marker.Key,
		Running:        session.Running,
		Unread:         session.Unread,
		Background:     TokenBgSidebar,
		Foreground:     TokenTextSecondary,
		Accent:         marker.Token,
		Worktree:       session.WorktreePath != "",
		WorktreeShared: session.WorktreeShared,
		Waiting:        session.Waiting,
		ParentID:       session.ParentID,
		DotToken:       dotToken(session.Running, session.Waiting),
	}
	return row
}

// botRow builds a bot direct message row. The dot of the row is the live
// status light of the bot: green while it runs, amber while it waits for a
// person to decide, red after a failed turn, and muted while its session rests.
func botRow(bot BotDM) Row {
	return Row{
		ID:          bot.ID,
		Kind:        RowKindBot,
		Section:     SectionBots,
		Title:       bot.Title,
		Detail:      bot.Detail,
		Icon:        IconBot,
		Marker:      "bot",
		Status:      bot.Status,
		Domain:      bot.Domain,
		Online:      bot.Online,
		Unread:      bot.Unread,
		Background:  TokenBgSidebar,
		Foreground:  TokenTextSecondary,
		Accent:      TokenAccentBot,
		DetailToken: TokenTextMuted,
		DotToken:    botStatusToken(bot),
	}
}

// botStatusToken maps a bot onto the theme token of its live status light. A
// bot that holds no session falls back to the online dot of an adapter bot, and
// a bot that neither runs nor answers has no dot at all.
func botStatusToken(bot BotDM) string {
	switch bot.Status {
	case BotStatusRunning:
		return TokenStatusSuccess
	case BotStatusAwaitingDecision:
		return TokenAccentHoney
	case BotStatusFailed:
		return TokenSignalRed
	case BotStatusIdle:
		return TokenTextMuted
	}
	if bot.Online {
		return TokenStatusSuccess
	}
	return ""
}

// AddBotRow is the reserved add bot slot a renderer places after the bot list.
// It is never part of Sections, so the bot list itself holds only the bots the
// user created; selecting the row asks the shell to open the editor of a new
// bot.
func (c *Controller) AddBotRow() Row {
	return Row{
		ID:          BotAddRowID,
		Kind:        RowKindBotAdd,
		Section:     SectionBots,
		Title:       BotAddTitle,
		Icon:        IconPlus,
		Background:  TokenBgSidebar,
		Foreground:  TokenTextMuted,
		DetailToken: TokenTextMuted,
	}
}

// Mode returns the active sidebar mode.
func (c *Controller) Mode() rail.Mode { return c.mode }

// Collapsed reports whether the sidebar is collapsed.
func (c *Controller) Collapsed() bool { return c.collapsed }

// Width returns the sidebar width for the current collapse state.
func (c *Controller) Width() float64 {
	if c.collapsed {
		return CollapsedWidth
	}
	return c.ExpandedWidth()
}

// ExpandedWidth returns the sidebar width when expanded.
func (c *Controller) ExpandedWidth() float64 {
	if c.width <= 0 {
		return DefaultWidth
	}
	return c.width
}

// SetWidth clamps width into the resizable sidebar range and returns the
// applied expanded width.
func (c *Controller) SetWidth(width float64) float64 {
	c.width = ClampWidth(width)
	return c.width
}

// SelectedID returns the selected row ID in the active mode, if any.
func (c *Controller) SelectedID() string { return c.selection[c.mode] }

// Query returns the active bot search text.
func (c *Controller) Query() string { return c.query }

// SetMode swaps the sidebar between project and bot DM mode. Switching restores
// the selection the target mode had before, and clears the bot search text.
func (c *Controller) SetMode(mode rail.Mode) ([]NavigationEvent, error) {
	if err := mode.Validate(); err != nil {
		return nil, fmt.Errorf("sidebar: invalid mode: %w", err)
	}
	if c.mode == mode {
		return nil, nil
	}
	c.mode = mode
	c.query = ""
	events := []NavigationEvent{{
		Kind:      NavigationModeChange,
		Mode:      mode,
		ChannelID: c.selection[mode],
		Collapsed: c.collapsed,
	}}
	if id := c.selection[mode]; id != "" {
		if row, ok := c.rowByID(id); ok {
			events = append(events, c.navigationEvent(row))
		}
	}
	return events, nil
}

// SetSearch replaces the bot search text. The filter is a case-insensitive
// substring match over the bot ID, title, and detail.
func (c *Controller) SetSearch(query string) { c.query = strings.TrimSpace(query) }

// SetCollapsed collapses or expands the sidebar and emits a navigation event
// when the state changes.
func (c *Controller) SetCollapsed(collapsed bool) []NavigationEvent {
	if c.collapsed == collapsed {
		return nil
	}
	c.collapsed = collapsed
	return []NavigationEvent{c.collapseEvent()}
}

// ToggleCollapse flips the collapse state of the sidebar.
func (c *Controller) ToggleCollapse() []NavigationEvent {
	return c.SetCollapsed(!c.collapsed)
}

// collapseEvent builds the navigation event of a collapse state change.
func (c *Controller) collapseEvent() NavigationEvent {
	return NavigationEvent{
		Kind:      NavigationToggleCollapse,
		Mode:      c.mode,
		ChannelID: c.selection[c.mode],
		Collapsed: c.collapsed,
	}
}

// Select activates the row with the given ID in the active mode and returns the
// navigation event the shell must apply. Re-selecting the active row emits
// nothing.
func (c *Controller) Select(id string) ([]NavigationEvent, error) {
	if id == BotAddRowID {
		if c.mode != rail.ModeBotDM {
			return nil, fmt.Errorf("sidebar: row %q belongs to mode %q, not %q", id, rail.ModeBotDM, c.mode)
		}
		return []NavigationEvent{c.navigationEvent(c.AddBotRow())}, nil
	}
	row, ok := c.rowByID(id)
	if !ok {
		if other := otherMode(c.mode); other != "" {
			if _, ok := c.rowByIDInMode(id, other); ok {
				return nil, fmt.Errorf("sidebar: row %q belongs to mode %q, not %q", id, other, c.mode)
			}
		}
		return nil, fmt.Errorf("sidebar: unknown row %q", id)
	}
	if c.selection[c.mode] == id {
		return nil, nil
	}
	c.selection[c.mode] = id
	return []NavigationEvent{c.navigationEvent(row)}, nil
}

// Deselect clears the selection of the active mode: what is on screen is not a
// row yet, as a conversation nobody wrote in.
func (c *Controller) Deselect() { delete(c.selection, c.mode) }

// UpdateSessionUnread replaces the unread count of one main agent session.
func (c *Controller) UpdateSessionUnread(id string, unread int64) error {
	if unread < 0 {
		return fmt.Errorf("sidebar: unread must not be negative (got %d)", unread)
	}
	for i := range c.sessions {
		if c.sessions[i].ID == id {
			c.sessions[i].Unread = unread
			return nil
		}
	}
	return fmt.Errorf("sidebar: unknown session %q", id)
}

// UpdateBotUnread replaces the unread count of one bot direct message entry.
func (c *Controller) UpdateBotUnread(id string, unread int64) error {
	if unread < 0 {
		return fmt.Errorf("sidebar: unread must not be negative (got %d)", unread)
	}
	bot := c.botModel(id)
	if bot == nil {
		return fmt.Errorf("sidebar: unknown bot %q", id)
	}
	bot.Unread = unread
	return c.applyBot(*bot)
}

// UpdateBotStatus replaces the live status of one bot direct message entry, so
// the status light of its row follows the bot without reloading the list.
func (c *Controller) UpdateBotStatus(id, status string) error {
	bot := c.botModel(id)
	if bot == nil {
		return fmt.Errorf("sidebar: unknown bot %q", id)
	}
	bot.Status = status
	return c.applyBot(*bot)
}

// botModel returns the bot entry of one row identifier, or nil when the list
// holds no such bot.
func (c *Controller) botModel(id string) *BotDM {
	for i := range c.botModels {
		if c.botModels[i].ID == id {
			return &c.botModels[i]
		}
	}
	return nil
}

// applyBot stores a changed bot entry and rebuilds its row, refusing a bot that
// cannot be rendered so a live update never breaks the list.
func (c *Controller) applyBot(bot BotDM) error {
	if err := bot.Validate(); err != nil {
		return err
	}
	for i := range c.botModels {
		if c.botModels[i].ID == bot.ID {
			c.botModels[i] = bot
			c.bots[i] = botRow(bot)
			return nil
		}
	}
	return fmt.Errorf("sidebar: unknown bot %q", bot.ID)
}

// otherMode returns the mode a controller is not currently in.
func otherMode(mode rail.Mode) rail.Mode {
	switch mode {
	case rail.ModeProject:
		return rail.ModeBotDM
	case rail.ModeBotDM:
		return rail.ModeProject
	default:
		return ""
	}
}

// navigationEvent builds the navigation event of a selection.
func (c *Controller) navigationEvent(row Row) NavigationEvent {
	kind := NavigationSelectChannel
	switch row.Kind {
	case RowKindSession:
		kind = NavigationSelectSession
	case RowKindBot:
		kind = NavigationSelectBotDM
	case RowKindBotAdd:
		kind = NavigationAddBot
	}
	return NavigationEvent{
		Kind:      kind,
		Mode:      c.mode,
		ChannelID: row.ID,
		Section:   row.Section,
		Title:     row.Title,
		Collapsed: c.collapsed,
	}
}

// rowByID looks up a row in the active mode, ignoring the bot search filter.
func (c *Controller) rowByID(id string) (Row, bool) {
	return c.rowByIDInMode(id, c.mode)
}

// rowByIDInMode looks up a row in one mode, ignoring the bot search filter.
func (c *Controller) rowByIDInMode(id string, mode rail.Mode) (Row, bool) {
	if mode == rail.ModeBotDM {
		for _, row := range c.bots {
			if row.ID == id {
				return row, true
			}
		}
		return Row{}, false
	}
	for _, row := range c.overview {
		if row.ID == id {
			return row, true
		}
	}
	for _, plugin := range c.plugins {
		for _, row := range plugin.rows {
			if row.ID == id {
				return row, true
			}
		}
	}
	for _, row := range c.sessions {
		if row.ID == id {
			return row, true
		}
	}
	return Row{}, false
}

// render applies the active selection and unread badge to a row list.
func (c *Controller) render(rows []Row) []Row {
	out := make([]Row, len(rows))
	for i, row := range rows {
		row.Selected = c.selection[c.mode] == row.ID
		if row.Selected {
			row.Background = TokenBgActive
			row.Foreground = TokenTextPrimary
		}
		row.Badge = badge(row.Unread)
		out[i] = row
	}
	return out
}

// filterBots applies the case-insensitive search filter to the bot list.
func (c *Controller) filterBots() []Row {
	if c.query == "" {
		return c.bots
	}
	needle := strings.ToLower(c.query)
	filtered := make([]Row, 0, len(c.bots))
	for _, row := range c.bots {
		if strings.Contains(strings.ToLower(row.ID), needle) ||
			strings.Contains(strings.ToLower(row.Title), needle) ||
			strings.Contains(strings.ToLower(row.Detail), needle) ||
			strings.Contains(strings.ToLower(row.Domain), needle) {
			filtered = append(filtered, row)
		}
	}
	return filtered
}

// Sections returns the rendered sections in display order. A collapsed sidebar
// renders no sections.
//
// Project mode renders the pinned overview section first, then any plugin-owned
// sections, and closes with the main agent session section below the divider.
// Bot DM mode renders the filtered bot list.
func (c *Controller) Sections() []SectionView {
	if c.collapsed {
		return nil
	}
	if c.mode == rail.ModeBotDM {
		return []SectionView{{
			Section: SectionBots,
			Title:   BotSectionTitle,
			Rows:    c.render(c.filterBots()),
		}}
	}
	sections := make([]SectionView, 0, 2+len(c.plugins))
	sections = append(sections, SectionView{
		Section: SectionOverview,
		Title:   OverviewTitle,
		Rows:    c.render(c.overview),
	})
	for _, plugin := range c.plugins {
		sections = append(sections, SectionView{
			Section: plugin.id,
			Title:   plugin.title,
			Rows:    c.render(plugin.rows),
		})
	}
	sections = append(sections, SectionView{
		Section: SectionSessions,
		Title:   SessionsTitle,
		Rows:    c.render(c.arrangedSessions()),
	})
	return sections
}

// SearchField returns the bot search field view. The field is only visible in
// bot DM mode while the sidebar is expanded.
func (c *Controller) SearchField() SearchField {
	visible := c.mode == rail.ModeBotDM && !c.collapsed
	field := SearchField{
		Visible:     visible,
		Query:       c.query,
		Placeholder: SearchPlaceholder,
		Icon:        IconSearch,
		Background:  TokenBgElevated,
		Foreground:  TokenTextMuted,
		Border:      TokenBorderHairline,
	}
	if c.query != "" {
		field.Foreground = TokenTextPrimary
	}
	return field
}

// Reload replaces the sessions, bots and plugin channels, as when honeycombd
// reports a new session or a plugin is enabled. The mode, the collapse state,
// the search query, the folded sessions and every selection that still exists
// survive the reload.
func (c *Controller) Reload(cfg Config) error {
	next, err := NewController(cfg)
	if err != nil {
		return err
	}
	c.overview = next.overview
	c.plugins = next.plugins
	c.sessions = next.sessions
	c.tops = next.tops
	c.botModels = next.botModels
	c.bots = next.bots
	for mode, id := range c.selection {
		if _, ok := c.rowByIDInMode(id, mode); !ok {
			delete(c.selection, mode)
		}
	}
	return nil
}
