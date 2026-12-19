package mobileui

import (
	"math"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Palette is the active controller theme resolved into MyGo colours. Views
// never hold colour literals: they ask the palette for a semantic token of
// internal/app, so a theme switch repaints the whole companion at once.
type Palette struct {
	// ThemeID is the id of the palette the colours came from.
	ThemeID string
	// Dark reports whether the theme is a dark or high contrast dark theme.
	Dark bool

	colors   map[app.Token]s.Color
	fallback s.Color
}

// NewPalette resolves every semantic token of theme. A token whose value is
// not a colour notation falls back to the primary text colour, so a malformed
// theme never paints an invisible control.
func NewPalette(theme app.Theme) *Palette {
	palette := theme.Palette()
	p := &Palette{
		ThemeID: palette.ID,
		Dark:    palette.Kind == protocol.ThemeKindDark || palette.Kind == protocol.ThemeKindHCDark,
		colors:  make(map[app.Token]s.Color, len(app.TokenValues())),
	}
	for _, token := range app.TokenValues() {
		if c, ok := parseColor(theme.Color(token)); ok {
			p.colors[token] = c
		}
	}
	p.fallback = p.colors[app.TokenTextPrimary]
	if !p.fallback.IsSet() {
		if p.Dark {
			p.fallback = ui.DarkTheme().Text
		} else {
			p.fallback = ui.LightTheme().Text
		}
	}
	return p
}

// Color resolves one semantic token.
func (p *Palette) Color(token app.Token) s.Color {
	if c, ok := p.colors[token]; ok {
		return c
	}
	return p.fallback
}

// UITheme builds the MyGo window theme from the palette, so the built-in
// controls (buttons, fields, scroll bars, bars and sheets of ui/mobile) follow
// the HoneyComb theme instead of the system appearance.
func (p *Palette) UITheme() *ui.Theme {
	base := ui.LightTheme()
	if p.Dark {
		base = ui.DarkTheme()
	}
	t := *base
	honey := p.Color(app.TokenAccentHoney)
	t.Background = p.Color(app.TokenBgCanvas)
	t.Surface = p.Color(app.TokenBgSurface)
	t.SurfaceHover = p.Color(app.TokenBgElevated)
	t.SurfacePressed = p.Color(app.TokenBgActive).Over(p.Color(app.TokenBgElevated))
	t.Border = p.Color(app.TokenBorderDefault)
	t.BorderStrong = p.Color(app.TokenBorderDefault)
	t.Text = p.Color(app.TokenTextPrimary)
	t.TextMuted = p.Color(app.TokenTextSecondary)
	t.Danger = p.Color(app.TokenSignalRed)
	t.Success = p.Color(app.TokenStatusSuccess)
	t.Selection = honey.Alpha(0.28)
	t.Focus = honey
	t.Radius = 10
	return t.WithAccent(honey)
}

// EditorTheme builds the diff viewer colours from the palette.
func (p *Palette) EditorTheme() *editor.Theme {
	th := editor.DefaultTheme(p.UITheme())
	th.Background = p.Color(app.TokenBgSurface)
	th.Text = p.Color(app.TokenTextPrimary)
	th.LineNumber = p.Color(app.TokenTextMuted)
	th.ActiveLineNumber = p.Color(app.TokenTextSecondary)
	th.ActiveLine = p.Color(app.TokenBgHover)
	th.Cursor = p.Color(app.TokenAccentHoney)
	th.Selection = p.Color(app.TokenAccentHoney).Alpha(0.24)
	th.Added = p.Color(app.TokenStatusSuccess)
	th.Deleted = p.Color(app.TokenSignalRed)
	th.Modified = p.Color(app.TokenStatusReview)
	return th
}

// parseColor reads the colour notations VS Code themes and the HoneyComb
// presets use: #rgb, #rgba, #rrggbb, #rrggbbaa and rgb()/rgba() with 0..255
// channels and a 0..1 alpha.
func parseColor(raw string) (s.Color, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return s.Color{}, false
	}
	if strings.HasPrefix(value, "#") {
		c, err := s.ParseHex(value)
		if err != nil {
			return s.Color{}, false
		}
		return c, true
	}
	lower := strings.ToLower(value)
	var body string
	switch {
	case strings.HasPrefix(lower, "rgba(") && strings.HasSuffix(lower, ")"):
		body = lower[len("rgba(") : len(lower)-1]
	case strings.HasPrefix(lower, "rgb(") && strings.HasSuffix(lower, ")"):
		body = lower[len("rgb(") : len(lower)-1]
	default:
		return s.Color{}, false
	}
	parts := strings.Split(body, ",")
	if len(parts) != 3 && len(parts) != 4 {
		return s.Color{}, false
	}
	var channels [3]uint8
	for i := 0; i < 3; i++ {
		v, err := strconv.ParseFloat(strings.TrimSpace(parts[i]), 64)
		if err != nil || math.IsNaN(v) || v < 0 || v > 255 {
			return s.Color{}, false
		}
		channels[i] = uint8(math.Round(v))
	}
	alpha := 1.0
	if len(parts) == 4 {
		v, err := strconv.ParseFloat(strings.TrimSpace(parts[3]), 64)
		if err != nil || math.IsNaN(v) || v < 0 || v > 1 {
			return s.Color{}, false
		}
		alpha = v
	}
	return s.RGBA(channels[0], channels[1], channels[2], float32(alpha)), true
}
