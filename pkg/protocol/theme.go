package protocol

import (
	"fmt"
	"strings"
)

// ThemeKind is the VS Code colour theme kind a palette was derived from.
type ThemeKind string

const (
	// ThemeKindDark is a dark VS Code theme.
	ThemeKindDark ThemeKind = "dark"
	// ThemeKindLight is a light VS Code theme.
	ThemeKindLight ThemeKind = "light"
	// ThemeKindHCDark is a dark high contrast VS Code theme.
	ThemeKindHCDark ThemeKind = "hcDark"
	// ThemeKindHCLight is a light high contrast VS Code theme.
	ThemeKindHCLight ThemeKind = "hcLight"
)

var themeKinds = newEnumSet("kind", ThemeKindDark, ThemeKindLight, ThemeKindHCDark, ThemeKindHCLight)

// ThemeKindValues returns every defined theme kind.
func ThemeKindValues() []ThemeKind { return themeKinds.Values() }

// IsValid reports whether k is a defined theme kind.
func (k ThemeKind) IsValid() bool { return themeKinds.IsValid(k) }

// Validate returns a *ValidationError when k is not a defined theme kind.
func (k ThemeKind) Validate() error { return themeKinds.Validate(k) }

// TokenColorRule is the HoneyComb mapping of one VS Code tokenColors rule.
// A rule must set at least one visual effect so that it is not a no-op.
type TokenColorRule struct {
	Name       string   `json:"name"`
	Scope      []string `json:"scope"`
	Foreground string   `json:"foreground,omitempty"`
	Background string   `json:"background,omitempty"`
	FontStyle  string   `json:"fontStyle,omitempty"`
}

// Validate returns a *ValidationError describing every invalid token colour rule field.
func (r TokenColorRule) Validate() error {
	var v ValidationError
	requireField(&v, "name", r.Name)
	requireEntries(&v, "scope", r.Scope, true)
	if strings.TrimSpace(r.Foreground) == "" &&
		strings.TrimSpace(r.Background) == "" &&
		strings.TrimSpace(r.FontStyle) == "" {
		v.add("foreground", "foreground, background, or fontStyle is required")
	}
	return v.err()
}

// ANSIPalette holds the sixteen terminal colours mapped from a VS Code theme.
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

// namedColors returns every ANSI slot with its JSON field name.
func (a ANSIPalette) namedColors() []namedColor {
	return []namedColor{
		{"black", a.Black},
		{"red", a.Red},
		{"green", a.Green},
		{"yellow", a.Yellow},
		{"blue", a.Blue},
		{"magenta", a.Magenta},
		{"cyan", a.Cyan},
		{"white", a.White},
		{"brightBlack", a.BrightBlack},
		{"brightRed", a.BrightRed},
		{"brightGreen", a.BrightGreen},
		{"brightYellow", a.BrightYellow},
		{"brightBlue", a.BrightBlue},
		{"brightMagenta", a.BrightMagenta},
		{"brightCyan", a.BrightCyan},
		{"brightWhite", a.BrightWhite},
	}
}

// Validate returns a *ValidationError when any ANSI slot is empty.
func (a ANSIPalette) Validate() error {
	var v ValidationError
	a.collect(&v, "ansi")
	return v.err()
}

// collect records a violation for every empty ANSI slot under prefix.
func (a ANSIPalette) collect(v *ValidationError, prefix string) {
	for _, c := range a.namedColors() {
		if strings.TrimSpace(c.value) == "" {
			v.add(prefix+"."+c.name, "is required")
		}
	}
}

// namedColor pairs a colour field name with its value for validation.
type namedColor struct {
	name  string
	value string
}

// ThemePalette is the HoneyComb mapping of a VS Code theme: the twenty design
// tokens of the app, the token colour rules, and the terminal palette. When
// PreserveHoneyAccent is true the accent token keeps the HoneyComb brand colour
// instead of the VS Code accent colour.
type ThemePalette struct {
	ID                  string           `json:"id"`
	Name                string           `json:"name"`
	Kind                ThemeKind        `json:"kind"`
	Source              string           `json:"source,omitempty"`
	BgRail              string           `json:"bgRail"`
	BgSidebar           string           `json:"bgSidebar"`
	BgCanvas            string           `json:"bgCanvas"`
	BgDeck              string           `json:"bgDeck"`
	BgSurface           string           `json:"bgSurface"`
	BgElevated          string           `json:"bgElevated"`
	BgHover             string           `json:"bgHover"`
	BgActive            string           `json:"bgActive"`
	BorderHairline      string           `json:"borderHairline"`
	BorderDefault       string           `json:"borderDefault"`
	TextPrimary         string           `json:"textPrimary"`
	TextSecondary       string           `json:"textSecondary"`
	TextMuted           string           `json:"textMuted"`
	AccentHoney         string           `json:"accentHoney"`
	AccentBot           string           `json:"accentBot"`
	SignalRed           string           `json:"signalRed"`
	StatusSuccess       string           `json:"statusSuccess"`
	StatusReview        string           `json:"statusReview"`
	TrackBg             string           `json:"trackBg"`
	TrackFill           string           `json:"trackFill"`
	TokenColors         []TokenColorRule `json:"tokenColors,omitempty"`
	ANSI                ANSIPalette      `json:"ansi"`
	PreserveHoneyAccent bool             `json:"preserveHoneyAccent"`
}

// namedColors returns every design token with its JSON field name.
func (p ThemePalette) namedColors() []namedColor {
	return []namedColor{
		{"bgRail", p.BgRail},
		{"bgSidebar", p.BgSidebar},
		{"bgCanvas", p.BgCanvas},
		{"bgDeck", p.BgDeck},
		{"bgSurface", p.BgSurface},
		{"bgElevated", p.BgElevated},
		{"bgHover", p.BgHover},
		{"bgActive", p.BgActive},
		{"borderHairline", p.BorderHairline},
		{"borderDefault", p.BorderDefault},
		{"textPrimary", p.TextPrimary},
		{"textSecondary", p.TextSecondary},
		{"textMuted", p.TextMuted},
		{"accentHoney", p.AccentHoney},
		{"accentBot", p.AccentBot},
		{"signalRed", p.SignalRed},
		{"statusSuccess", p.StatusSuccess},
		{"statusReview", p.StatusReview},
		{"trackBg", p.TrackBg},
		{"trackFill", p.TrackFill},
	}
}

// Validate returns a *ValidationError describing every invalid palette field.
func (p ThemePalette) Validate() error {
	var v ValidationError
	requireField(&v, "id", p.ID)
	requireField(&v, "name", p.Name)
	themeKinds.collect(&v, "kind", p.Kind)
	for _, c := range p.namedColors() {
		if strings.TrimSpace(c.value) == "" {
			v.add(c.name, "is required")
		}
	}
	for i, rule := range p.TokenColors {
		v.absorb(fmt.Sprintf("tokenColors[%d]", i), rule.Validate())
	}
	p.ANSI.collect(&v, "ansi")
	return v.err()
}

// Clone returns a deep copy of the palette, so a shared catalogue entry can be
// handed to a caller without aliasing its token colour rules.
func (p ThemePalette) Clone() ThemePalette {
	out := p
	if p.TokenColors != nil {
		out.TokenColors = make([]TokenColorRule, len(p.TokenColors))
		for i, rule := range p.TokenColors {
			out.TokenColors[i] = rule.Clone()
		}
	}
	return out
}

// Clone returns a deep copy of the rule, copying its scope list.
func (r TokenColorRule) Clone() TokenColorRule {
	out := r
	if r.Scope != nil {
		out.Scope = append([]string(nil), r.Scope...)
	}
	return out
}
