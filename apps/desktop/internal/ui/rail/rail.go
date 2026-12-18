// Package rail implements the headless state model, geometry, and semantic
// style description of the HoneyComb Studio server rail.
//
// The rail is the outermost 64 px column of the desktop shell. Every element is
// described through semantic theme token keys and monochrome SVG icon keys so a
// native GPU renderer can draw it without hard-coded colours or system emoji.
// The package depends only on the Go standard library and pkg/protocol and
// performs no I/O, so it is testable without a window system.
package rail

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Rail geometry in density-independent pixels. Rail buttons are squircles: the
// corner radius stays strictly below half the edge length, so a button is never
// rendered as a circle.
const (
	// Width is the fixed rail column width.
	Width = 64
	// ButtonSize is the edge length of a rail button.
	ButtonSize = 42
	// ButtonRadius is the corner radius of a rail button.
	ButtonRadius = 12
	// Padding is the horizontal inset that centres a button inside the rail.
	Padding = (Width - ButtonSize) / 2
	// TopInset is the vertical gap above the first button.
	TopInset = 12
	// ButtonGap is the vertical gap between stacked buttons.
	ButtonGap = 8
	// SectionGap is the vertical gap around the divider hairline.
	SectionGap = 10
	// DividerWidth is the width of the hairline divider below the bot DM toggle.
	DividerWidth = 32
	// DividerHeight is the thickness of the divider hairline.
	DividerHeight = 1
	// BadgeCap is the largest unread count rendered verbatim; larger counts are
	// rendered with a trailing plus sign, like the reference client.
	BadgeCap = 99
)

// Semantic theme token keys referenced by the rail. Every key matches a
// pkg/protocol ThemePalette JSON field name; the renderer resolves the key to a
// colour of the active theme, so the rail never carries a colour value itself.
const (
	// TokenBgRail is the rail column surface and the resting slot surface.
	TokenBgRail = "bgRail"
	// TokenBgActive is the surface of the active slot.
	TokenBgActive = "bgActive"
	// TokenBorderHairline is the divider and slot hairline.
	TokenBorderHairline = "borderHairline"
	// TokenBorderDefault is the outline of the add project button.
	TokenBorderDefault = "borderDefault"
	// TokenTextPrimary is the active label and the badge glyph colour.
	TokenTextPrimary = "textPrimary"
	// TokenTextSecondary is the resting glyph colour.
	TokenTextSecondary = "textSecondary"
	// TokenTextMuted is the muted glyph colour of the add project button.
	TokenTextMuted = "textMuted"
	// TokenAccentHoney is the default project accent and the brand colour.
	TokenAccentHoney = "accentHoney"
	// TokenAccentBot is the bot DM accent.
	TokenAccentBot = "accentBot"
	// TokenSignalRed is the unread badge background and the alert glyph colour.
	TokenSignalRed = "signalRed"
)

// RequiredTokens returns every theme token key the rail references, once each.
func RequiredTokens() []string {
	return []string{
		TokenBgRail,
		TokenBgActive,
		TokenBorderHairline,
		TokenBorderDefault,
		TokenTextPrimary,
		TokenTextSecondary,
		TokenTextMuted,
		TokenAccentHoney,
		TokenAccentBot,
		TokenSignalRed,
	}
}

// isTokenKey reports whether key is one of the rail theme token keys.
func isTokenKey(key string) bool {
	for _, token := range RequiredTokens() {
		if key == token {
			return true
		}
	}
	return false
}

// Monochrome SVG icon keys. The renderer maps each key to a stroke-only vector
// icon; no system emoji is ever used.
const (
	// IconBotDM is the bot direct message toggle glyph.
	IconBotDM = "bot-dm"
	// IconHexagon is the default project glyph.
	IconHexagon = "hexagon"
	// IconPlus is the add project glyph.
	IconPlus = "plus"
	// IconBell is the global notification glyph.
	IconBell = "bell"
	// IconSettings is the settings glyph.
	IconSettings = "settings"
)

// IconKeys returns every SVG icon key the rail may reference.
func IconKeys() []string {
	return []string{IconBotDM, IconHexagon, IconPlus, IconBell, IconSettings}
}

// IsIconKey reports whether key is one of the rail SVG icon keys.
func IsIconKey(key string) bool {
	for _, icon := range IconKeys() {
		if key == icon {
			return true
		}
	}
	return false
}

// Mode is the top-level rail selection that decides which second-level sidebar
// the shell shows.
type Mode string

const (
	// ModeProject shows the project list and the project channel sidebar.
	ModeProject Mode = "project"
	// ModeBotDM shows the bot direct message sidebar.
	ModeBotDM Mode = "bot_dm"
)

// ModeValues returns every supported rail mode.
func ModeValues() []Mode { return []Mode{ModeProject, ModeBotDM} }

// IsValid reports whether m is a supported rail mode.
func (m Mode) IsValid() bool {
	for _, candidate := range ModeValues() {
		if m == candidate {
			return true
		}
	}
	return false
}

// Validate returns an error when m is not a supported rail mode.
func (m Mode) Validate() error {
	if m.IsValid() {
		return nil
	}
	return fmt.Errorf("rail: mode must be %q or %q (got %q)", ModeProject, ModeBotDM, m)
}

// Rect is an axis-aligned rounded rectangle in rail-local density-independent
// pixels.
type Rect struct {
	X      float64
	Y      float64
	Width  float64
	Height float64
	Radius float64
}

// IsSquircle reports whether r is a rounded rectangle rather than a circle: the
// radius must be positive and strictly smaller than half of the shorter edge.
func (r Rect) IsSquircle() bool {
	if r.Width <= 0 || r.Height <= 0 || r.Radius <= 0 {
		return false
	}
	return r.Radius < math.Min(r.Width, r.Height)/2
}

// Kind identifies the role of a rail slot and is also used to address the badge
// a user interaction refers to.
type Kind string

const (
	// KindBotDM is the bot direct message mode toggle at the top of the rail.
	KindBotDM Kind = "bot_dm"
	// KindDivider is the hairline that separates the toggle from the projects.
	KindDivider Kind = "divider"
	// KindProject is one project entry.
	KindProject Kind = "project"
	// KindAddProject is the create project button below the project list.
	KindAddProject Kind = "add_project"
	// KindNotificationBell is the global notification bell at the bottom.
	KindNotificationBell Kind = "notification_bell"
	// KindSettings is the settings entry at the bottom of the rail.
	KindSettings Kind = "settings"
)

// Badge is the Discord-style numeric unread overlay anchored to a rail slot.
// A visible badge with a zero count renders as a plain signal red dot.
type Badge struct {
	Visible    bool
	Count      int64
	Label      string
	Alert      bool
	Background string
	Foreground string
}

// IsDot reports whether the badge renders as a dot because it carries no count.
func (b Badge) IsDot() bool { return b.Visible && b.Count <= 0 }

// badge builds the overlay for a raw unread count and alert flag.
func badge(count int64, alert bool) Badge {
	if count <= 0 && !alert {
		return Badge{}
	}
	return Badge{
		Visible:    true,
		Count:      count,
		Label:      badgeLabel(count),
		Alert:      alert,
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

// Slot is one renderable rail element: its geometry, its semantic style tokens,
// and its unread overlay.
type Slot struct {
	Kind       Kind
	ID         string
	Label      string
	Icon       string
	Rect       Rect
	Active     bool
	Badge      Badge
	Background string
	Foreground string
	Border     string
	Accent     string
}

// Tokens returns every distinct theme token the slot references, in a stable
// order: background, foreground, border, accent, then the badge tokens of a
// visible badge.
func (s Slot) Tokens() []string {
	candidates := []string{s.Background, s.Foreground, s.Border, s.Accent}
	if s.Badge.Visible {
		candidates = append(candidates, s.Badge.Background, s.Badge.Foreground)
	}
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

// ProjectSlot is one project entry rendered in the rail.
type ProjectSlot struct {
	ID     string
	Name   string
	Icon   string
	Accent string
}

// Validate returns an error when the project entry cannot be rendered.
func (p ProjectSlot) Validate() error {
	if strings.TrimSpace(p.ID) == "" {
		return fmt.Errorf("rail: project id is required")
	}
	if strings.TrimSpace(p.Name) == "" {
		return fmt.Errorf("rail: project %q name is required", p.ID)
	}
	if p.Icon != "" && !IsIconKey(p.Icon) {
		return fmt.Errorf("rail: project %q uses unknown icon key %q", p.ID, p.Icon)
	}
	if p.Accent != "" && !isTokenKey(p.Accent) {
		return fmt.Errorf("rail: project %q uses unknown theme token %q", p.ID, p.Accent)
	}
	return nil
}

// normalized fills the optional project fields with their defaults.
func (p ProjectSlot) normalized() ProjectSlot {
	if p.Icon == "" {
		p.Icon = IconHexagon
	}
	if p.Accent == "" {
		p.Accent = TokenAccentHoney
	}
	return p
}

// ActionKind identifies a command the rail emits to the shell.
type ActionKind string

const (
	// ActionSelectMode asks the shell to switch the second-level sidebar mode.
	ActionSelectMode ActionKind = "select_mode"
	// ActionSelectProject asks the shell to show the given project channels.
	ActionSelectProject ActionKind = "select_project"
	// ActionAddProject asks the shell to start the create project flow.
	ActionAddProject ActionKind = "add_project"
	// ActionOpenNotifications asks the shell to open the notification centre.
	ActionOpenNotifications ActionKind = "open_notifications"
	// ActionOpenSettings asks the shell to open the settings surface.
	ActionOpenSettings ActionKind = "open_settings"
	// ActionMarkRead tells the shell that the given badge was acknowledged.
	ActionMarkRead ActionKind = "mark_read"
)

// Action is one command emitted by the rail controller.
type Action struct {
	Kind     ActionKind
	Target   Kind
	TargetID string
	Mode     Mode
	Count    int64
}
