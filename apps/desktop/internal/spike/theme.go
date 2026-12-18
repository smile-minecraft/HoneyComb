package spike

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// SwitchBudget is the technical spike target for a theme hot switch: the palette swap
// plus the token rule swap must land well under this budget so the four-column
// shell never drops a frame when the user changes theme.
const SwitchBudget = 100 * time.Millisecond

// Color is an sRGB color with eight bits per channel, alpha included.
type Color struct {
	R uint8
	G uint8
	B uint8
	A uint8
}

// ParseColor parses #rgb, #rgba, #rrggbb and #rrggbbaa.
func ParseColor(value string) (Color, error) {
	trimmed := bytes.TrimSpace([]byte(value))
	if len(trimmed) == 0 {
		return Color{}, errors.New("color: empty value")
	}
	if trimmed[0] != '#' {
		return Color{}, fmt.Errorf("color %q: want a value that starts with #", value)
	}
	digits := string(trimmed[1:])

	switch len(digits) {
	case 3, 4:
		expanded := make([]byte, 0, len(digits)*2)
		for i := 0; i < len(digits); i++ {
			expanded = append(expanded, digits[i], digits[i])
		}
		digits = string(expanded)
	case 6, 8:
	default:
		return Color{}, fmt.Errorf("color %q: want 3, 4, 6 or 8 hex digits", value)
	}

	raw, err := hex.DecodeString(digits)
	if err != nil {
		return Color{}, fmt.Errorf("color %q: %w", value, err)
	}

	color := Color{R: raw[0], G: raw[1], B: raw[2], A: 0xFF}
	if len(raw) == 4 {
		color.A = raw[3]
	}
	return color, nil
}

// Hex formats the color as #rrggbb, dropping alpha.
func (c Color) Hex() string {
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

// HexAlpha formats the color as #rrggbbaa.
func (c Color) HexAlpha() string {
	return fmt.Sprintf("#%02x%02x%02x%02x", c.R, c.G, c.B, c.A)
}

// String formats the color, keeping alpha only when it is not opaque.
func (c Color) String() string {
	if c.A == 0xFF {
		return c.Hex()
	}
	return c.HexAlpha()
}

// WithAlpha returns the color with a new alpha channel.
func (c Color) WithAlpha(alpha uint8) Color {
	c.A = alpha
	return c
}

// Mix blends two colors in sRGB, with t clamped to 0..1.
func (c Color) Mix(other Color, t float64) Color {
	if t <= 0 {
		return c
	}
	if t >= 1 {
		return other
	}
	mixChannel := func(a, b uint8) uint8 {
		return uint8(float64(a) + (float64(b)-float64(a))*t + 0.5)
	}
	return Color{
		R: mixChannel(c.R, other.R),
		G: mixChannel(c.G, other.G),
		B: mixChannel(c.B, other.B),
		A: mixChannel(c.A, other.A),
	}
}

// Luminance returns the relative luminance of the color, used to decide whether
// a theme without an explicit type reads as dark or light.
func (c Color) Luminance() float64 {
	channel := func(v uint8) float64 {
		scaled := float64(v) / 255
		if scaled <= 0.03928 {
			return scaled / 12.92
		}
		return ((scaled + 0.055) / 1.055) * ((scaled + 0.055) / 1.055)
	}
	return 0.2126*channel(c.R) + 0.7152*channel(c.G) + 0.0722*channel(c.B)
}

// StringList decodes a VS Code scope value, which is either one string holding
// comma separated scopes or an array of strings.
type StringList []string

// UnmarshalJSON accepts both shapes VS Code color themes use for "scope".
func (s *StringList) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		*s = nil
		return nil
	}

	switch trimmed[0] {
	case '"':
		var single string
		if err := json.Unmarshal(trimmed, &single); err != nil {
			return err
		}
		*s = splitScopes(single)
		return nil
	case '[':
		var many []string
		if err := json.Unmarshal(trimmed, &many); err != nil {
			return err
		}
		list := make(StringList, 0, len(many))
		for _, item := range many {
			list = append(list, splitScopes(item)...)
		}
		*s = list
		return nil
	default:
		return fmt.Errorf("scope must be a string or an array of strings, got %s", string(trimmed))
	}
}

func splitScopes(value string) StringList {
	var scopes StringList
	start := 0
	for i := 0; i <= len(value); i++ {
		if i != len(value) && value[i] != ',' {
			continue
		}
		part := string(bytes.TrimSpace([]byte(value[start:i])))
		if part != "" {
			scopes = append(scopes, part)
		}
		start = i + 1
	}
	return scopes
}

// TokenSettings is the VS Code "settings" object of one tokenColors entry.
type TokenSettings struct {
	Foreground string `json:"foreground"`
	Background string `json:"background"`
	FontStyle  string `json:"fontStyle"`
}

// TokenColorRule is one entry of the VS Code "tokenColors" array.
type TokenColorRule struct {
	Name     string        `json:"name"`
	Scope    StringList    `json:"scope"`
	Settings TokenSettings `json:"settings"`
}

// ThemeSource is the parsed shape of a VS Code color theme file.
type ThemeSource struct {
	Name        string            `json:"name"`
	Type        string            `json:"type"`
	Colors      map[string]string `json:"colors"`
	TokenColors []TokenColorRule  `json:"tokenColors"`
	Include     string            `json:"include"`
	Semantic    map[string]string `json:"semanticColorTokens"`
}

// ParseThemeJSONC parses a VS Code theme document, comments and trailing commas
// included. Themes that delegate to another file through "include" are rejected
// so the probe never silently paints half a theme.
func ParseThemeJSONC(data []byte) (ThemeSource, error) {
	cleaned, err := stripJSONC(data)
	if err != nil {
		return ThemeSource{}, err
	}
	cleaned = stripTrailingCommas(cleaned)

	var source ThemeSource
	if err := json.Unmarshal(cleaned, &source); err != nil {
		return ThemeSource{}, fmt.Errorf("theme: %w", err)
	}
	if source.Include != "" {
		return ThemeSource{}, fmt.Errorf("theme: include %q is not supported", source.Include)
	}
	if len(source.Colors) == 0 {
		return ThemeSource{}, errors.New("theme: colors is empty")
	}
	return source, nil
}

// stripJSONC removes // line comments and /* block */ comments while keeping
// string literals untouched.
func stripJSONC(data []byte) ([]byte, error) {
	out := make([]byte, 0, len(data))
	inString := false
	escaped := false

	for i := 0; i < len(data); {
		ch := data[i]

		if inString {
			out = append(out, ch)
			switch {
			case escaped:
				escaped = false
			case ch == '\\':
				escaped = true
			case ch == '"':
				inString = false
			}
			i++
			continue
		}

		switch ch {
		case '"':
			inString = true
			out = append(out, ch)
			i++
		case '/':
			if i+1 >= len(data) {
				out = append(out, ch)
				i++
				continue
			}
			switch data[i+1] {
			case '/':
				i += 2
				for i < len(data) && data[i] != '\n' {
					i++
				}
			case '*':
				i += 2
				closed := false
				for i < len(data) {
					if data[i] == '*' && i+1 < len(data) && data[i+1] == '/' {
						i += 2
						closed = true
						break
					}
					if data[i] == '\n' {
						out = append(out, '\n')
					}
					i++
				}
				if !closed {
					return nil, errors.New("theme: unterminated block comment")
				}
			default:
				out = append(out, ch)
				i++
			}
		default:
			out = append(out, ch)
			i++
		}
	}

	return out, nil
}

// stripTrailingCommas drops the comma that precedes a closing brace or bracket,
// which JSON rejects but VS Code theme files allow.
func stripTrailingCommas(data []byte) []byte {
	out := make([]byte, 0, len(data))
	inString := false
	escaped := false

	for i := 0; i < len(data); i++ {
		ch := data[i]

		if inString {
			out = append(out, ch)
			switch {
			case escaped:
				escaped = false
			case ch == '\\':
				escaped = true
			case ch == '"':
				inString = false
			}
			continue
		}

		if ch == '"' {
			inString = true
			out = append(out, ch)
			continue
		}

		if ch == ',' {
			next := i + 1
			for next < len(data) && isJSONSpace(data[next]) {
				next++
			}
			if next < len(data) && (data[next] == '}' || data[next] == ']') {
				continue
			}
		}

		out = append(out, ch)
	}

	return out
}

func isJSONSpace(ch byte) bool {
	return ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r'
}

// PaletteMode names whether a palette paints a dark or a light shell.
type PaletteMode string

const (
	// PaletteDark is the dark shell.
	PaletteDark PaletteMode = "dark"
	// PaletteLight is the light shell.
	PaletteLight PaletteMode = "light"
)

// String returns the mode name.
func (m PaletteMode) String() string { return string(m) }

// Palette is the semantic token set every UI component reads. Components never
// hard-code a colour: they ask the active palette for a token, and the token
// values come from the theme JSON files in presets.go or a user theme.
type Palette struct {
	Mode PaletteMode

	Canvas         Color
	Surface        Color
	SurfaceRaised  Color
	SurfaceOverlay Color
	Rail           Color
	Channel        Color

	Border       Color
	BorderStrong Color
	Divider      Color

	Text         Color
	TextMuted    Color
	TextInverted Color

	Accent      Color
	AccentHover Color
	AccentText  Color

	Badge     Color
	BadgeText Color

	DiffAddedSurface   Color
	DiffAddedText      Color
	DiffRemovedSurface Color
	DiffRemovedText    Color

	HexCell       Color
	HexCellActive Color
	HexCellBorder Color
	BeeGlyph      Color

	Selection Color
	Focus     Color
}

// MapPalette maps VS Code colour identifiers to the semantic tokens. A token
// falls back to another resolved token, never to a literal colour, so the theme
// files stay the only place that defines base values.
func MapPalette(source ThemeSource) (Palette, error) {
	lookup := newPaletteLookup(source.Colors)

	canvas, ok := lookup("editor.background")
	if !ok {
		return Palette{}, errors.New("theme: editor.background is required")
	}
	text, ok := lookup("editor.foreground", "foreground")
	if !ok {
		return Palette{}, errors.New("theme: editor.foreground is required")
	}
	or := func(fallback Color, keys ...string) Color {
		if color, found := lookup(keys...); found {
			return color
		}
		return fallback
	}

	surface := or(canvas, "sideBar.background", "activityBar.background")
	surfaceRaised := or(surface, "panel.background", "editorWidget.background")
	accent := or(surface, "button.background", "focusBorder", "activityBarBadge.background")
	borderTone := canvas.Mix(text, 0.16)

	palette := Palette{
		Mode:           paletteMode(source.Type, canvas),
		Canvas:         canvas,
		Surface:        surface,
		SurfaceRaised:  surfaceRaised,
		SurfaceOverlay: or(surface, "menu.background", "editorWidget.background"),
		Rail:           or(surface, "activityBar.background"),
		Channel:        or(surface, "sideBar.background", "activityBar.background"),

		Border:       or(borderTone, "panel.border", "editorGroup.border"),
		BorderStrong: or(borderTone, "sideBar.border", "panel.border"),
		Divider:      or(borderTone, "editorGroup.border", "panel.border"),

		Text:         text,
		TextMuted:    or(text.Mix(canvas, 0.4), "editorLineNumber.foreground", "descriptionForeground"),
		TextInverted: or(canvas, "button.foreground"),

		Accent:      accent,
		AccentHover: or(accent.Mix(text, 0.2), "button.hoverBackground"),
		AccentText:  or(canvas, "button.foreground"),

		Badge:     or(accent, "activityBarBadge.background"),
		BadgeText: or(text, "activityBarBadge.foreground"),

		DiffAddedSurface:   or(accent.Mix(canvas, 0.75), "diffEditor.insertedTextBackground"),
		DiffAddedText:      or(accent, "editorGutter.addedBackground"),
		DiffRemovedSurface: or(accent.Mix(canvas, 0.75), "diffEditor.removedTextBackground"),
		DiffRemovedText:    or(accent, "editorGutter.deletedBackground"),

		HexCell:       or(surfaceRaised, "editorWidget.background", "panel.background"),
		HexCellActive: or(accent.Mix(surface, 0.6), "list.activeSelectionBackground"),
		HexCellBorder: or(surface.Mix(text, 0.16), "editorWidget.border", "panel.border"),
		BeeGlyph:      or(text, "activityBar.foreground"),

		Selection: or(accent.Mix(canvas, 0.6), "editor.selectionBackground"),
		Focus:     or(accent, "focusBorder"),
	}

	return palette, nil
}

func newPaletteLookup(colors map[string]string) func(keys ...string) (Color, bool) {
	return func(keys ...string) (Color, bool) {
		for _, key := range keys {
			value, ok := colors[key]
			if !ok {
				continue
			}
			parsed, err := ParseColor(value)
			if err != nil {
				continue
			}
			return parsed, true
		}
		return Color{}, false
	}
}

func paletteMode(declared string, canvas Color) PaletteMode {
	switch PaletteMode(declared) {
	case PaletteDark:
		return PaletteDark
	case PaletteLight:
		return PaletteLight
	}
	if canvas.Luminance() < 0.5 {
		return PaletteDark
	}
	return PaletteLight
}

// TokenRule is one resolved tokenColors entry, one scope each.
type TokenRule struct {
	Scope     string
	Color     Color
	HasColor  bool
	FontStyle string
}

// Theme is a parsed theme ready to paint: the semantic palette plus the token
// rules the syntax highlighter resolves scopes against.
type Theme struct {
	Name    string
	Mode    PaletteMode
	Palette Palette
	Rules   []TokenRule
	Source  ThemeSource
}

// NewTheme parses a VS Code theme document into a paint-ready theme.
func NewTheme(data []byte) (Theme, error) {
	source, err := ParseThemeJSONC(data)
	if err != nil {
		return Theme{}, err
	}
	palette, err := MapPalette(source)
	if err != nil {
		return Theme{}, err
	}

	rules := make([]TokenRule, 0, len(source.TokenColors))
	for _, entry := range source.TokenColors {
		rule := TokenRule{FontStyle: entry.Settings.FontStyle}
		if entry.Settings.Foreground != "" {
			if color, parseErr := ParseColor(entry.Settings.Foreground); parseErr == nil {
				rule.Color = color
				rule.HasColor = true
			}
		}
		for _, scope := range entry.Scope {
			rule.Scope = scope
			rules = append(rules, rule)
		}
	}

	name := source.Name
	if name == "" {
		name = "untitled"
	}

	return Theme{Name: name, Mode: palette.Mode, Palette: palette, Rules: rules, Source: source}, nil
}

// ColorForScope resolves a TextMate scope to a colour by the longest matching
// scope prefix, the way VS Code resolves tokenColors. It falls back to the
// palette text token when no rule matches.
func (t Theme) ColorForScope(scope string) (Color, bool) {
	bestLength := -1
	bestColor := Color{}
	for _, rule := range t.Rules {
		if !rule.HasColor || !scopeMatches(rule.Scope, scope) {
			continue
		}
		if len(rule.Scope) > bestLength {
			bestLength = len(rule.Scope)
			bestColor = rule.Color
		}
	}
	if bestLength < 0 {
		return t.Palette.Text, false
	}
	return bestColor, true
}

func scopeMatches(rule, scope string) bool {
	if rule == "" {
		return false
	}
	if rule == scope {
		return true
	}
	return len(scope) > len(rule) && scope[:len(rule)] == rule && scope[len(rule)] == '.'
}

// Registry keeps the loaded themes and swaps the active one atomically, so the
// paint thread reads one consistent palette without taking a lock.
type Registry struct {
	mu     sync.RWMutex
	themes map[string]*Theme
	order  []string

	active atomic.Pointer[Theme]
	last   atomic.Int64
}

// NewRegistry creates an empty theme registry.
func NewRegistry() *Registry {
	return &Registry{themes: make(map[string]*Theme)}
}

// Load parses a theme document and stores it under name.
func (r *Registry) Load(name string, data []byte) error {
	if name == "" {
		return errors.New("themes: name is required")
	}
	theme, err := NewTheme(data)
	if err != nil {
		return fmt.Errorf("themes: %s: %w", name, err)
	}
	theme.Name = name

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.themes[name]; !exists {
		r.order = append(r.order, name)
	}
	r.themes[name] = &theme
	return nil
}

// Switch makes the named theme active and reports how long the swap took.
func (r *Registry) Switch(name string) (time.Duration, error) {
	r.mu.RLock()
	theme, ok := r.themes[name]
	r.mu.RUnlock()
	if !ok {
		return 0, fmt.Errorf("themes: %q is not loaded", name)
	}

	start := time.Now()
	r.active.Store(theme)
	elapsed := time.Since(start)
	r.last.Store(int64(elapsed))
	return elapsed, nil
}

// Active returns the theme the paint thread reads, or nil before the first
// switch.
func (r *Registry) Active() *Theme { return r.active.Load() }

// LastSwitch returns how long the most recent switch took.
func (r *Registry) LastSwitch() time.Duration { return time.Duration(r.last.Load()) }

// Names lists the loaded theme names in load order.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string(nil), r.order...)
}
