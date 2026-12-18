// Package theme implements HoneyComb Studio's native VS Code theme engine:
// JSONC parsing, include-chain resolution, Workbench colour mapping onto the
// HoneyComb design tokens, a local theme scanner and a lock-free hot-swap
// registry.
//
// The engine is pure Go: no cgo, no third-party modules and no writes outside
// the caller supplied directories.
package theme

import (
	"fmt"
	"strings"
)

// Kind classifies a theme's contrast mode the way VS Code does.
type Kind string

// Supported theme kinds.
const (
	// KindDark is a standard dark theme.
	KindDark Kind = "dark"
	// KindLight is a standard light theme.
	KindLight Kind = "light"
	// KindHCDark is a high-contrast dark theme.
	KindHCDark Kind = "hcDark"
	// KindHCLight is a high-contrast light theme.
	KindHCLight Kind = "hcLight"
)

// IsDark reports whether the kind paints on a dark background.
func (k Kind) IsDark() bool {
	return k == KindDark || k == KindHCDark
}

// TokenStyleSettings is the VS Code token style block.
type TokenStyleSettings struct {
	Foreground string `json:"foreground,omitempty"`
	Background string `json:"background,omitempty"`
	FontStyle  string `json:"fontStyle,omitempty"`
}

// TokenColorRule is one syntax-highlighting rule from a theme's tokenColors.
type TokenColorRule struct {
	Name     string             `json:"name,omitempty"`
	Scope    []string           `json:"scope,omitempty"`
	Settings TokenStyleSettings `json:"settings"`
}

// Clone returns a deep copy of the rule.
func (r TokenColorRule) Clone() TokenColorRule {
	out := r
	if len(r.Scope) > 0 {
		out.Scope = make([]string, len(r.Scope))
		copy(out.Scope, r.Scope)
	}
	return out
}

// scopeKey identifies a rule by its scope list, falling back to its name so
// that global unnamed rules stay distinct.
func (r TokenColorRule) scopeKey() string {
	if len(r.Scope) > 0 {
		return "scope:" + strings.Join(r.Scope, ",")
	}
	return "name:" + r.Name
}

// ANSIPalette is the 16-colour terminal palette a theme contributes.
type ANSIPalette struct {
	Black         string `json:"black"`
	Red           string `json:"red"`
	Green         string `json:"green"`
	Yellow        string `json:"yellow"`
	Blue          string `json:"blue"`
	Magenta       string `json:"magenta"`
	Cyan          string `json:"cyan"`
	White         string `json:"white"`
	BrightBlack   string `json:"brightBlack"`
	BrightRed     string `json:"brightRed"`
	BrightGreen   string `json:"brightGreen"`
	BrightYellow  string `json:"brightYellow"`
	BrightBlue    string `json:"brightBlue"`
	BrightMagenta string `json:"brightMagenta"`
	BrightCyan    string `json:"brightCyan"`
	BrightWhite   string `json:"brightWhite"`
}

// Palette is the HoneyComb design-token palette derived from one theme.
//
// The twenty colour tokens mirror protocol.ThemePalette field for field and
// tag for tag, so the palette can cross the wire without a translation layer.
// A Palette is immutable once published by the Registry.
type Palette struct {
	BgRail         string `json:"bgRail"`
	BgSidebar      string `json:"bgSidebar"`
	BgCanvas       string `json:"bgCanvas"`
	BgDeck         string `json:"bgDeck"`
	BgSurface      string `json:"bgSurface"`
	BgElevated     string `json:"bgElevated"`
	BgHover        string `json:"bgHover"`
	BgActive       string `json:"bgActive"`
	BorderHairline string `json:"borderHairline"`
	BorderDefault  string `json:"borderDefault"`
	TextPrimary    string `json:"textPrimary"`
	TextSecondary  string `json:"textSecondary"`
	TextMuted      string `json:"textMuted"`
	AccentHoney    string `json:"accentHoney"`
	AccentBot      string `json:"accentBot"`
	SignalRed      string `json:"signalRed"`
	StatusSuccess  string `json:"statusSuccess"`
	StatusReview   string `json:"statusReview"`
	TrackBg        string `json:"trackBg"`
	TrackFill      string `json:"trackFill"`

	TokenColors         []TokenColorRule `json:"tokenColors,omitempty"`
	ANSI                ANSIPalette      `json:"ansi"`
	PreserveHoneyAccent bool             `json:"preserveHoneyAccent"`
}

// TokenNames lists the canonical JSON names of the twenty design tokens in
// declaration order.
func TokenNames() []string {
	return []string{
		"bgRail",
		"bgSidebar",
		"bgCanvas",
		"bgDeck",
		"bgSurface",
		"bgElevated",
		"bgHover",
		"bgActive",
		"borderHairline",
		"borderDefault",
		"textPrimary",
		"textSecondary",
		"textMuted",
		"accentHoney",
		"accentBot",
		"signalRed",
		"statusSuccess",
		"statusReview",
		"trackBg",
		"trackFill",
	}
}

// Clone returns a deep copy of the palette.
func (p *Palette) Clone() *Palette {
	if p == nil {
		return nil
	}
	out := *p
	if len(p.TokenColors) > 0 {
		out.TokenColors = make([]TokenColorRule, len(p.TokenColors))
		for i, rule := range p.TokenColors {
			out.TokenColors[i] = rule.Clone()
		}
	}
	return &out
}

// SetToken assigns one design token by name. Both the JSON tag (bgRail) and the
// Go field name (BgRail) are accepted, case-insensitively.
func (p *Palette) SetToken(name, value string) error {
	field, ok := p.tokenField(name)
	if !ok {
		return fmt.Errorf("theme: unknown palette token %q", name)
	}
	normalized, ok := normalizeColor(value)
	if !ok {
		return fmt.Errorf("theme: invalid colour %q for token %q", value, name)
	}
	*field = normalized
	return nil
}

// tokenField resolves a token name to the addressable field behind it.
func (p *Palette) tokenField(name string) (*string, bool) {
	switch normalizeTokenName(name) {
	case "bgrail":
		return &p.BgRail, true
	case "bgsidebar":
		return &p.BgSidebar, true
	case "bgcanvas":
		return &p.BgCanvas, true
	case "bgdeck":
		return &p.BgDeck, true
	case "bgsurface":
		return &p.BgSurface, true
	case "bgelevated":
		return &p.BgElevated, true
	case "bghover":
		return &p.BgHover, true
	case "bgactive":
		return &p.BgActive, true
	case "borderhairline":
		return &p.BorderHairline, true
	case "borderdefault":
		return &p.BorderDefault, true
	case "textprimary":
		return &p.TextPrimary, true
	case "textsecondary":
		return &p.TextSecondary, true
	case "textmuted":
		return &p.TextMuted, true
	case "accenthoney":
		return &p.AccentHoney, true
	case "accentbot":
		return &p.AccentBot, true
	case "signalred":
		return &p.SignalRed, true
	case "statussuccess":
		return &p.StatusSuccess, true
	case "statusreview":
		return &p.StatusReview, true
	case "trackbg":
		return &p.TrackBg, true
	case "trackfill":
		return &p.TrackFill, true
	default:
		return nil, false
	}
}

// normalizeTokenName folds separators so bgRail, bg_rail and BG-RAIL all match.
func normalizeTokenName(name string) string {
	var builder strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch r {
		case '_', '-', ' ', '.', '/':
			continue
		default:
			builder.WriteRune(r)
		}
	}
	return builder.String()
}

// ThemeSource records where a theme entry was discovered.
type ThemeSource string

// Supported theme sources.
const (
	// SourcePreset is a theme compiled into the binary.
	SourcePreset ThemeSource = "preset"
	// SourceExtension is a theme contributed by a local VS Code extension.
	SourceExtension ThemeSource = "extension"
	// SourceCustom is a loose theme file in the user's HoneyComb theme folder.
	SourceCustom ThemeSource = "custom"
)

// ThemeEntry is the metadata describing one selectable theme.
type ThemeEntry struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	Kind      Kind        `json:"kind"`
	Source    ThemeSource `json:"source"`
	Path      string      `json:"path,omitempty"`
	Extension string      `json:"extension,omitempty"`
	Label     string      `json:"label,omitempty"`

	// Root bounds where this entry's include chain may resolve. It is an
	// internal containment boundary and never leaves the process.
	Root string `json:"-"`
}
