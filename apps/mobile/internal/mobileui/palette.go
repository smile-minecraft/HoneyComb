package mobileui

import (
	"math"
	"strconv"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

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

	accent         app.Token
	colors         map[app.Token]s.Color
	fallback       s.Color
	workspaceIcons sync.Map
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

func paletteWithAccent(theme app.Theme, token app.Token) *Palette {
	p := NewPalette(theme)
	if token != "" {
		p.accent = token
		if color, ok := parseColor(string(token)); ok {
			p.colors[app.TokenAccentHoney] = color
		} else {
			p.colors[app.TokenAccentHoney] = p.Color(token)
		}
	}
	return p
}

// Color resolves one semantic token.
func (p *Palette) Color(token app.Token) s.Color {
	if c, ok := p.colors[token]; ok {
		return c
	}
	if hex, ok := protocol.ProviderColor(string(token), p.Dark); ok {
		if c, valid := parseColor(hex); valid {
			return c
		}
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
	t.BorderStrong = p.Color(app.TokenTextSecondary).Alpha(0.42)
	t.Scrollbar = p.Color(app.TokenTextSecondary).Alpha(0.32)
	t.ScrollbarWidth = 4
	t.ScrollbarStyle = ui.ScrollbarStyle{TrackWidth: 8, ThumbWidth: 4, Hover: p.Color(app.TokenTextSecondary).Alpha(0.48), Active: p.Color(app.TokenTextSecondary).Alpha(0.65)}
	t.Text = p.Color(app.TokenTextPrimary)
	t.TextMuted = p.Color(app.TokenTextSecondary)
	t.Danger = p.Color(app.TokenSignalRed)
	t.Success = p.Color(app.TokenStatusSuccess)
	t.Focus = honey
	t.Radius = mobileCornerControl
	themed := t.WithAccent(honey)
	themed.Selection = honey.Alpha(0.24)
	themed.Focus = honey
	return themed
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

func touchTarget() s.Attr {
	return s.Of(s.MinWidth(45), s.MinHeight(45), s.Radius(mobileCornerControl), s.NoShrink(true), mobileJellyTap())
}

func (m *Model) tint(token app.Token, opacity float32) func() s.Color {
	return func() s.Color { return m.pal.Get().Color(token).Alpha(opacity) }
}

// selectionFill matches the desktop sidebar's quiet honey-tinted active wash.
func (m *Model) selectionFill() s.Color {
	p := m.pal.Get()
	return p.Color(app.TokenAccentHoney).Alpha(0.08).Over(p.Color(app.TokenBgActive))
}

// cooledBadgeBg returns a desaturated tint-and-shade background for unread
// counters so solid red stays reserved for urgent halts and errors.
func (m *Model) cooledBadgeBg(surface app.Token) func() s.Color {
	return func() s.Color {
		p := m.pal.Get()
		alpha := float32(0.10)
		if p.Dark {
			alpha = 0.18
		}
		return p.Color(app.TokenSignalRed).Alpha(alpha).Over(p.Color(surface))
	}
}

// cooledBadgeBorder returns a subtle hairline border for cooled counter pills.
func (m *Model) cooledBadgeBorder() s.Color {
	return m.pal.Get().Color(app.TokenSignalRed).Alpha(0.28)
}

// cooledBadgeInk returns a high-contrast softened red ink for unread counters.
func (m *Model) cooledBadgeInk() s.Color {
	p := m.pal.Get()
	if p.Dark {
		return p.Color(app.TokenSignalRed).Mix(p.Color(app.TokenTextPrimary), 0.38)
	}
	return p.Color(app.TokenSignalRed).Mix(p.Color(app.TokenTextPrimary), 0.26)
}

// onFill selects the higher-contrast ink independently of the window mode.
func (m *Model) onFill(token app.Token) func() s.Color {
	return func() s.Color {
		c := m.pal.Get().Color(token)
		linear := func(v uint8) float64 {
			x := float64(v) / 255
			if x <= 0.04045 {
				return x / 12.92
			}
			return math.Pow((x+0.055)/1.055, 2.4)
		}
		if 0.2126*linear(c.R)+0.7152*linear(c.G)+0.0722*linear(c.B) > 0.179 {
			return s.RGB(0, 0, 0)
		}
		return s.RGB(255, 255, 255)
	}
}

// dangerInk separates small warning copy from tinted surfaces without
// changing the danger fill used by the emergency confirmation control.
func (m *Model) dangerInk() s.Color {
	p := m.pal.Get()
	return p.Color(app.TokenSignalRed).Mix(p.Color(app.TokenTextPrimary), .32)
}
