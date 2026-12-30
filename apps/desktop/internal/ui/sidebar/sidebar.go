// Package sidebar implements the headless state model, geometry, and semantic
// style description of the 248 px second-level channel sidebar of HoneyComb
// Studio.
//
// In project mode the sidebar renders a pinned project overview section (the
// hex map, the task board, and plugin channels that declare the overview
// section), any plugin-owned sections, and the main agent session section below
// them. In bot DM mode it renders the bot direct message list with a
// case-insensitive live search filter. The package depends only on the Go
// standard library, pkg/protocol, and the rail mode vocabulary, and performs no
// I/O.
package sidebar

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Sidebar geometry in density-independent pixels.
const (
	// MinWidth is the narrowest width the expanded sidebar may be resized to.
	MinWidth = 180
	// DefaultWidth is the default expanded sidebar width.
	DefaultWidth = 248
	// MaxWidth is the widest width the expanded sidebar may be resized to.
	MaxWidth = 420
	// Width is the default expanded sidebar width, kept for backwards
	// compatibility with callers that read the unresized constant.
	Width = DefaultWidth
	// CollapsedWidth is the width of the collapsed sidebar.
	CollapsedWidth = 0
	// RowHeight is the height of one channel, session, or bot row.
	RowHeight = 32
	// SectionHeaderHeight is the height of a section header.
	SectionHeaderHeight = 24
	// RowInset is the horizontal padding inside a row.
	RowInset = 10
	// BadgeCap is the largest unread count rendered verbatim; larger counts
	// render with a trailing plus sign.
	BadgeCap = 99
)

// ClampWidth limits width to the resizable sidebar range.
func ClampWidth(width float64) float64 {
	if math.IsNaN(width) || math.IsInf(width, 0) {
		return DefaultWidth
	}
	if width < MinWidth {
		return MinWidth
	}
	if width > MaxWidth {
		return MaxWidth
	}
	return width
}

// Semantic theme token keys referenced by the sidebar. Every key matches a
// pkg/protocol ThemePalette JSON field name.
const (
	// TokenBgSidebar is the sidebar surface and the resting row surface.
	TokenBgSidebar = "bgSidebar"
	// TokenBgElevated is the surface of the bot search field.
	TokenBgElevated = "bgElevated"
	// TokenBgActive is the surface of the selected row.
	TokenBgActive = "bgActive"
	// TokenBorderHairline is the hairline border of the search field.
	TokenBorderHairline = "borderHairline"
	// TokenTextPrimary is the selected row title and the badge glyph colour.
	TokenTextPrimary = "textPrimary"
	// TokenTextSecondary is the resting row title colour.
	TokenTextSecondary = "textSecondary"
	// TokenTextMuted is the colour of row details, hints, and placeholders.
	TokenTextMuted = "textMuted"
	// TokenAccentHoney is the accent of the built-in overview channels.
	TokenAccentHoney = "accentHoney"
	// TokenAccentBot is the accent of the bot direct message list.
	TokenAccentBot = "accentBot"
	// TokenSignalRed is the unread badge background.
	TokenSignalRed = "signalRed"
	// TokenStatusSuccess is the colour of the running and online dots.
	TokenStatusSuccess = "statusSuccess"
)

// RequiredTokens returns every theme token key the sidebar references, once
// each.
func RequiredTokens() []string {
	return []string{
		TokenBgSidebar,
		TokenBgElevated,
		TokenBgActive,
		TokenBorderHairline,
		TokenTextPrimary,
		TokenTextSecondary,
		TokenTextMuted,
		TokenAccentHoney,
		TokenAccentBot,
		TokenSignalRed,
		TokenStatusSuccess,
	}
}

// Session kinds a Session carries. A session a bot runs never joins the project
// session list of the sidebar.
const (
	// SessionKindProject is a conversation of a project.
	SessionKindProject = "project"
	// SessionKindBot is the session a native bot runs.
	SessionKindBot = "bot"
)

// Bot kinds a BotDM carries.
const (
	// BotKindNative is a bot the user created on this computer.
	BotKindNative = "native"
	// BotKindAdapter is a bot an external adapter of an earlier release serves.
	BotKindAdapter = "adapter"
)

// Bot statuses a BotDM carries: the live status of the session the bot runs.
const (
	// BotStatusIdle is a bot whose session runs nothing.
	BotStatusIdle = "idle"
	// BotStatusRunning is a bot whose session is inside a turn.
	BotStatusRunning = "running"
	// BotStatusAwaitingDecision is a bot that waits for a person to answer an
	// escalation it raised.
	BotStatusAwaitingDecision = "awaiting_decision"
	// BotStatusFailed is a bot whose last turn failed.
	BotStatusFailed = "failed"
)

// Monochrome SVG icon keys used by the built-in sidebar rows.
const (
	// IconHexMap is the hex map overview channel icon.
	IconHexMap = "hex-map"
	// IconKanban is the task board overview channel icon.
	IconKanban = "kanban"
	// IconSession is the fallback icon of a main agent session row.
	IconSession = "session"
	// IconBot is the fallback icon of a bot direct message row.
	IconBot = "bot-dm"
	// IconPlugin is the fallback icon of a plugin channel row.
	IconPlugin = "plugin"
	// IconSearch is the search field icon.
	IconSearch = "search"
	// IconPlus is the icon of the add bot row reserved at the end of the bot
	// list.
	IconPlus = "plus"
)

// IconKeys returns every SVG icon key the sidebar renders itself.
func IconKeys() []string {
	return []string{IconHexMap, IconKanban, IconSession, IconBot, IconPlugin, IconSearch, IconPlus}
}

// IsIconKey reports whether key is one of the built-in sidebar icon keys.
// Plugin channels may carry plugin-defined icon keys, so those are not checked.
func IsIconKey(key string) bool {
	for _, icon := range IconKeys() {
		if key == icon {
			return true
		}
	}
	return false
}

// Built-in channel identifiers.
const (
	// ChannelHexMapID is the pinned hex map channel.
	ChannelHexMapID = "hex-map"
	// ChannelTaskBoardID is the pinned task board channel.
	ChannelTaskBoardID = "task-board"
)

// Section identifiers and their header text.
const (
	// SectionOverview is the pinned project overview section.
	SectionOverview Section = "overview"
	// SectionSessions is the main agent session section below the divider.
	SectionSessions Section = "sessions"
	// SectionBots is the bot direct message section shown in bot DM mode.
	SectionBots Section = "bots"
)

// Section header titles.
const (
	// OverviewTitle is the header of the pinned overview section.
	OverviewTitle = "Overview"
	// SessionsTitle is the header of the main agent session section.
	SessionsTitle = "Sessions"
	// BotSectionTitle is the header of the bot direct message section.
	BotSectionTitle = "Bot Direct Messages"
)

// Section identifies one group of sidebar rows. Plugin channels own sections
// whose identifier is the section declared by the contribution.
type Section string

// RowKind identifies what a sidebar row opens.
type RowKind string

const (
	// RowKindChannel is a built-in overview channel.
	RowKindChannel RowKind = "channel"
	// RowKindPlugin is a plugin contributed channel.
	RowKindPlugin RowKind = "plugin"
	// RowKindSession is a main agent session channel.
	RowKindSession RowKind = "session"
	// RowKindBot is a bot direct message entry.
	RowKindBot RowKind = "bot"
	// RowKindBotAdd is the reserved add bot slot after the bot list.
	RowKindBotAdd RowKind = "bot_add"
)

// Badge is the unread pill rendered on a sidebar row.
type Badge struct {
	Visible    bool
	Count      int64
	Label      string
	Background string
	Foreground string
}

// badge builds the unread badge for a raw count.
func badge(count int64) Badge {
	if count <= 0 {
		return Badge{}
	}
	return Badge{
		Visible:    true,
		Count:      count,
		Label:      badgeLabel(count),
		Background: TokenSignalRed,
		Foreground: TokenTextPrimary,
	}
}

// badgeLabel renders the visible badge digits, capping them at BadgeCap.
func badgeLabel(count int64) string {
	switch {
	case count <= 0:
		return ""
	case count > BadgeCap:
		return strconv.Itoa(BadgeCap) + "+"
	default:
		return strconv.FormatInt(count, 10)
	}
}

// AgentMarker describes the tier marker rendered on a session row.
type AgentMarker struct {
	Tier  protocol.AgentTier
	Key   string
	Token string
}

// AgentMarkerFor maps an agent tier to its marker key name and theme token.
func AgentMarkerFor(tier protocol.AgentTier) (AgentMarker, error) {
	switch tier {
	case protocol.TierBot:
		return AgentMarker{Tier: tier, Key: "bot", Token: TokenAccentBot}, nil
	case protocol.TierLead:
		return AgentMarker{Tier: tier, Key: "lead", Token: TokenAccentHoney}, nil
	case protocol.TierSubagent:
		return AgentMarker{Tier: tier, Key: "subagent", Token: TokenTextSecondary}, nil
	default:
		return AgentMarker{}, fmt.Errorf("sidebar: unknown agent tier %q", tier)
	}
}

// Session is one main agent session channel.
type Session struct {
	ID    string
	Title string
	Agent string
	// Kind is SessionKindProject for a conversation of a project and
	// SessionKindBot for the session a native bot runs. Empty is a session of an
	// earlier daemon, which only knew project sessions.
	Kind    string
	Tier    protocol.AgentTier
	Running bool
	Unread  int64
	Icon    string
	// WorktreePath is the working copy this session works in, when it does not
	// work in the project folder.
	WorktreePath   string
	WorktreeBranch string
	// WorktreeShared is whether that copy belongs to another session.
	WorktreeShared bool
	// ParentID is the session this one was dispatched from, when it was.
	ParentID string
	// Waiting is whether the agent waits for an answer of the user.
	Waiting bool
}

// Validate returns an error when the session cannot be rendered.
func (s Session) Validate() error {
	if strings.TrimSpace(s.ID) == "" {
		return fmt.Errorf("sidebar: session id is required")
	}
	if strings.TrimSpace(s.Title) == "" {
		return fmt.Errorf("sidebar: session %q title is required", s.ID)
	}
	if err := s.Tier.Validate(); err != nil {
		return fmt.Errorf("sidebar: session %q: %w", s.ID, err)
	}
	if s.Unread < 0 {
		return fmt.Errorf("sidebar: session %q unread must not be negative (got %d)", s.ID, s.Unread)
	}
	if s.Icon != "" && !IsIconKey(s.Icon) {
		return fmt.Errorf("sidebar: session %q uses unknown icon key %q", s.ID, s.Icon)
	}
	switch s.Kind {
	case "", SessionKindProject, SessionKindBot:
	default:
		return fmt.Errorf("sidebar: session %q has unknown kind %q", s.ID, s.Kind)
	}
	return nil
}

// BotDM is one bot direct message entry. Every bot is one the user created:
// the list ships no built-in bot, keeps no reserved domain and files none of
// them under a domain the user did not name.
type BotDM struct {
	ID     string
	Title  string
	Detail string
	// Kind is BotKindNative for a bot created on this computer and
	// BotKindAdapter for one an external adapter serves. Empty is read as a
	// native bot.
	Kind string
	// Domain is the optional label the user filed the bot under. Empty is an
	// ordinary bot.
	Domain string
	// Status is the live status of the session the bot runs. Empty is a bot
	// that holds no session.
	Status string
	Online bool
	Unread int64
}

// Validate returns an error when the bot entry cannot be rendered.
func (b BotDM) Validate() error {
	if strings.TrimSpace(b.ID) == "" {
		return fmt.Errorf("sidebar: bot id is required")
	}
	if strings.TrimSpace(b.Title) == "" {
		return fmt.Errorf("sidebar: bot %q title is required", b.ID)
	}
	if b.Unread < 0 {
		return fmt.Errorf("sidebar: bot %q unread must not be negative (got %d)", b.ID, b.Unread)
	}
	switch b.Kind {
	case "", BotKindNative, BotKindAdapter:
	default:
		return fmt.Errorf("sidebar: bot %q has unknown kind %q", b.ID, b.Kind)
	}
	switch b.Status {
	case "", BotStatusIdle, BotStatusRunning, BotStatusAwaitingDecision, BotStatusFailed:
	default:
		return fmt.Errorf("sidebar: bot %q has unknown status %q", b.ID, b.Status)
	}
	return nil
}

// BotAddRowID is the reserved identifier of the add bot row a renderer places
// after the bot list. The shell owns the action behind it; the sidebar only
// reserves the slot, so the list never offers a built-in bot to add.
const BotAddRowID = "sidebar:add-bot"

// BotAddTitle is the accessible title of the add bot row.
const BotAddTitle = "New bot"

// Row is one renderable sidebar row.
type Row struct {
	ID          string
	Kind        RowKind
	Section     Section
	Title       string
	Detail      string
	Icon        string
	Agent       string
	Marker      string
	Running     bool
	Online      bool
	Unread      int64
	Selected    bool
	Background  string
	Foreground  string
	DetailToken string
	// Worktree marks a session that works in a copy of the project, and
	// WorktreeShared one whose copy belongs to another session.
	Worktree       bool
	WorktreeShared bool
	DotToken       string
	Accent         string
	Badge          Badge
	// Waiting marks a session whose agent waits for an answer of the user.
	Waiting bool
	// Status is the live status of a bot row: idle, running, awaiting_decision
	// or failed, empty for a bot that holds no session.
	Status string
	// Domain is the optional label the user filed a bot row under. Empty is an
	// ordinary bot, which is no less a bot than one with a label.
	Domain string
	// ParentID is the session a session was dispatched from, when it was.
	ParentID string
	// Nested marks a session shown below the one it was dispatched from, and
	// LastNested the last of those.
	Nested     bool
	LastNested bool
	// Dispatched is what a session dispatched itself.
	Dispatched Dispatched
}

// Tokens returns every distinct theme token the row references in a stable
// order.
func (r Row) Tokens() []string {
	candidates := []string{r.Background, r.Foreground, r.DetailToken, r.DotToken, r.Accent}
	if r.Badge.Visible {
		candidates = append(candidates, r.Badge.Background, r.Badge.Foreground)
	}
	return uniqueTokens(candidates)
}

// uniqueTokens drops empty and duplicate keys while keeping the input order.
func uniqueTokens(candidates []string) []string {
	seen := make(map[string]struct{}, len(candidates))
	tokens := make([]string, 0, len(candidates))
	for _, token := range candidates {
		if token == "" {
			continue
		}
		if _, dup := seen[token]; dup {
			continue
		}
		seen[token] = struct{}{}
		tokens = append(tokens, token)
	}
	return tokens
}

// SearchField is the bot search input rendered at the top of bot DM mode.
type SearchField struct {
	Visible     bool
	Query       string
	Placeholder string
	Icon        string
	Background  string
	Foreground  string
	Border      string
}

// Tokens returns every distinct theme token the search field references.
func (f SearchField) Tokens() []string {
	return uniqueTokens([]string{f.Background, f.Foreground, f.Border})
}

// SectionView is one rendered sidebar section: a header and its rows.
type SectionView struct {
	Section Section
	Title   string
	Rows    []Row
}

// Tokens returns every distinct theme token referenced by the section rows.
func (v SectionView) Tokens() []string {
	candidates := make([]string, 0, len(v.Rows)*3)
	for _, row := range v.Rows {
		candidates = append(candidates, row.Tokens()...)
	}
	return uniqueTokens(candidates)
}

// NavigationEventKind identifies the shell navigation an interaction requests.
type NavigationEventKind string

const (
	// NavigationSelectChannel asks the shell to show a channel surface.
	NavigationSelectChannel NavigationEventKind = "select_channel"
	// NavigationSelectSession asks the shell to show a session transcript.
	NavigationSelectSession NavigationEventKind = "select_session"
	// NavigationSelectBotDM asks the shell to show a bot direct message.
	NavigationSelectBotDM NavigationEventKind = "select_bot_dm"
	// NavigationModeChange asks the shell to swap the sidebar content mode.
	NavigationModeChange NavigationEventKind = "mode_change"
	// NavigationToggleCollapse asks the shell to collapse or expand the sidebar.
	NavigationToggleCollapse NavigationEventKind = "toggle_collapse"
	// NavigationAddBot asks the shell to open the editor of a new bot. Every bot
	// is one the user designs, so the add slot is the only way one comes to
	// exist.
	NavigationAddBot NavigationEventKind = "add_bot"
)

// NavigationEvent is emitted when an interaction changes what the shell shows.
type NavigationEvent struct {
	Kind      NavigationEventKind
	Mode      rail.Mode
	ChannelID string
	Section   Section
	Title     string
	Collapsed bool
}

// displayTitle converts a plugin section identifier such as "deploy-tools" into
// the header text "Deploy Tools".
func displayTitle(id string) string {
	parts := strings.FieldsFunc(id, func(r rune) bool { return r == '-' || r == '_' || r == ' ' })
	if len(parts) == 0 {
		return id
	}
	for i, part := range parts {
		runes := []rune(part)
		runes[0] = unicode.ToUpper(runes[0])
		parts[i] = string(runes)
	}
	return strings.Join(parts, " ")
}
