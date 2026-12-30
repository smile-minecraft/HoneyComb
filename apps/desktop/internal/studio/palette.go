package studio

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Palette is the active HoneyComb theme resolved into MyGo colours. Every
// colour the Studio window paints comes from one Palette, which is rebuilt
// from the shell's theme registry on each hot switch, so no view carries a
// colour literal of its own.
type Palette struct {
	Generation uint64
	ThemeID    string
	ThemeName  string
	Dark       bool

	Rail          s.Color
	Sidebar       s.Color
	Canvas        s.Color
	Deck          s.Color
	Surface       s.Color
	Elevated      s.Color
	Hover         s.Color
	Active        s.Color
	Hairline      s.Color
	Border        s.Color
	Text          s.Color
	TextSecondary s.Color
	Muted         s.Color
	Honey         s.Color
	Bot           s.Color
	Danger        s.Color
	Success       s.Color
	Review        s.Color
	TrackBg       s.Color
	TrackFill     s.Color

	tokens map[string]s.Color
	proto  protocol.ThemePalette
	ansi   [16]s.Color
}

// newPalette resolves a theme palette into MyGo colours. Unparseable or
// missing values fall back to the text colour so a malformed extension theme
// never paints an invisible control.
func newPalette(src *theme.Palette, entry theme.ThemeEntry, generation uint64) (*Palette, error) {
	if src == nil {
		return nil, fmt.Errorf("studio: no active theme palette")
	}
	raw, err := json.Marshal(src)
	if err != nil {
		return nil, fmt.Errorf("studio: encode theme palette: %w", err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, fmt.Errorf("studio: decode theme palette: %w", err)
	}
	var proto protocol.ThemePalette
	if err := json.Unmarshal(raw, &proto); err != nil {
		return nil, fmt.Errorf("studio: project theme palette: %w", err)
	}
	tokens := make(map[string]s.Color, len(fields))
	for name, value := range fields {
		text, ok := value.(string)
		if !ok {
			continue
		}
		if color, ok := parseColor(text); ok {
			tokens[name] = color
		}
	}
	p := &Palette{
		Generation: generation,
		ThemeID:    entry.ID,
		ThemeName:  entry.Name,
		Dark:       entry.Kind.IsDark(),
		tokens:     tokens,
		proto:      proto,
	}
	fallback := tokens["textPrimary"]
	if !fallback.IsSet() {
		fallback = s.Hex("#808080")
	}
	pick := func(name string) s.Color {
		if c, ok := tokens[name]; ok {
			return c
		}
		return fallback
	}
	p.Rail = pick("bgRail")
	p.Sidebar = pick("bgSidebar")
	p.Canvas = pick("bgCanvas")
	p.Deck = pick("bgDeck")
	p.Surface = pick("bgSurface")
	p.Elevated = pick("bgElevated")
	p.Hover = pick("bgHover")
	p.Active = pick("bgActive")
	p.Hairline = pick("borderHairline")
	p.Border = pick("borderDefault")
	p.Text = pick("textPrimary")
	p.TextSecondary = pick("textSecondary")
	p.Muted = pick("textMuted")
	p.Honey = pick("accentHoney")
	p.Bot = pick("accentBot")
	p.Danger = pick("signalRed")
	p.Success = pick("statusSuccess")
	p.Review = pick("statusReview")
	p.TrackBg = pick("trackBg")
	p.TrackFill = pick("trackFill")
	a := src.ANSI
	for i, value := range []string{
		a.Black, a.Red, a.Green, a.Yellow, a.Blue, a.Magenta, a.Cyan, a.White,
		a.BrightBlack, a.BrightRed, a.BrightGreen, a.BrightYellow, a.BrightBlue, a.BrightMagenta, a.BrightCyan, a.BrightWhite,
	} {
		if color, ok := parseColor(value); ok {
			p.ansi[i] = color
		} else {
			p.ansi[i] = p.Text
		}
	}
	return p, nil
}

// ANSI reports one of the sixteen terminal colours of the theme.
func (p *Palette) ANSI(index int) s.Color {
	if index < 0 || index >= len(p.ansi) {
		return p.Text
	}
	return p.ansi[index]
}

// Token resolves a semantic token name emitted by the headless controllers
// (rail, sidebar, usage, deck and stage) into a colour of this palette.
func (p *Palette) Token(name string) s.Color {
	if hex, ok := protocol.ProviderColor(name, p.Dark); ok {
		if c, valid := parseColor(hex); valid {
			return c
		}
	}
	if name == "" {
		return s.Color{}
	}
	if c, ok := p.tokens[name]; ok {
		return c
	}
	if alias, ok := tokenAliases[name]; ok {
		if c, ok := p.tokens[alias]; ok {
			return c
		}
	}
	if raw, ok := stage.Token(name).Resolve(p.proto); ok {
		if c, ok := parseColor(raw); ok {
			return c
		}
	}
	return p.Text
}

// tokenAliases maps the workbench-style keys the deck model emits onto the
// HoneyComb palette tokens that colour them.
var tokenAliases = map[string]string{
	"fileStatus.modified":               "statusReview",
	"fileStatus.added":                  "statusSuccess",
	"fileStatus.deleted":                "signalRed",
	"fileStatus.untracked":              "accentHoney",
	"fileTree.foreground":               "textSecondary",
	"editor.foreground":                 "textPrimary",
	"editor.background":                 "bgDeck",
	"surface.icon.stroke":               "textSecondary",
	"surface.keycap.foreground":         "textMuted",
	"sideBar.background":                "bgDeck",
	"sideBar.border":                    "borderHairline",
	"terminal.foreground":               "textPrimary",
	"terminal.background":               "bgSurface",
	"diffEditor.insertedTextBackground": "statusSuccess",
	"diffEditor.removedTextBackground":  "signalRed",
}

// UITheme builds the MyGo window theme from the palette, so the built-in
// controls (fields, buttons, scroll bars, the code editor) follow the
// HoneyComb theme instead of the system appearance.
func (p *Palette) UITheme() *ui.Theme {
	base := ui.LightTheme()
	if p.Dark {
		base = ui.DarkTheme()
	}
	t := *base
	t.Background = p.Canvas
	t.Surface = p.Surface
	t.SurfaceHover = p.Elevated
	t.SurfacePressed = p.Active.Over(p.Elevated)
	t.Border = p.Border
	t.BorderStrong = p.TextSecondary.Alpha(0.42)
	t.Scrollbar = p.TextSecondary.Alpha(0.32)
	t.ScrollbarWidth = 4
	t.ScrollbarStyle = ui.ScrollbarStyle{TrackWidth: 8, ThumbWidth: 4, Hover: p.TextSecondary.Alpha(0.48), Active: p.TextSecondary.Alpha(0.65)}
	t.Text = p.Text
	t.TextMuted = p.TextSecondary
	t.Danger = p.Danger
	t.Success = p.Success
	t.Focus = p.Honey
	t.Radius = cornerControl
	themed := t.WithAccent(p.Honey)
	themed.Selection = p.Honey.Alpha(0.24)
	themed.Focus = p.Honey
	return themed
}

// panelShadow follows the live palette, including open popovers, using soft
// layered Jelly shadows.
func (m *Model) panelShadow() s.Attr {
	return s.Dynamic(func() s.Attr {
		pal := m.pal.Get()
		if pal.Dark {
			return s.Shadow(
				s.BoxShadow{Y: 4, Blur: 14, Color: pal.Rail.Alpha(0.45)},
				s.BoxShadow{Y: 16, Blur: 44, Color: pal.Rail.Alpha(0.68)},
			)
		}
		return s.Shadow(
			s.BoxShadow{Y: 3, Blur: 10, Color: pal.Text.Alpha(0.08)},
			s.BoxShadow{Y: 14, Blur: 36, Color: pal.Text.Alpha(0.14)},
		)
	})
}

// EditorTheme builds the code editor and diff viewer colours from the window
// theme and the active theme's TextMate token rules.
func (p *Palette) EditorTheme(base *ui.Theme, rules []protocol.TokenColorRule) *editor.Theme {
	th := editor.DefaultTheme(base)
	th.Background = p.Deck
	th.Text = p.Text
	th.LineNumber = p.Muted
	th.ActiveLineNumber = p.TextSecondary
	th.ActiveLine = p.Hover
	th.Cursor = p.Honey
	th.Selection = p.Honey.Alpha(0.24)
	// MyGo derives both line washes and word highlights from these markers.
	th.Added = p.Success.Mix(p.Deck, 0.14).Alpha(0.85)
	th.Deleted = p.Danger.Mix(p.Deck, 0.14).Alpha(0.85)
	th.Brackets = [4]s.Color{p.Honey, p.Review, p.Success, p.TextSecondary}
	th.Error, th.Warning, th.Info, th.Hint = p.Danger, p.Honey, p.Review, p.Muted
	th.Modified = p.Review.Alpha(.42)
	for _, mapping := range editorTokenScopes {
		rule, ok := bestTokenRule(rules, mapping.scopes)
		if !ok {
			continue
		}
		color, ok := parseColor(rule.Foreground)
		if !ok {
			continue
		}
		style := th.Tokens[mapping.kind]
		style.Color = color
		style.Italic = strings.Contains(rule.FontStyle, "italic")
		style.Bold = strings.Contains(rule.FontStyle, "bold")
		th.Tokens[mapping.kind] = style
	}
	return th
}

// editorTokenScopes maps the editor token kinds onto the TextMate scopes a
// VS Code theme colours them with, most specific first.
var editorTokenScopes = []struct {
	kind   editor.TokenKind
	scopes []string
}{
	{editor.TokenKeyword, []string{"keyword.control", "keyword", "storage.type", "storage.modifier"}},
	{editor.TokenString, []string{"string.quoted", "string"}},
	{editor.TokenComment, []string{"comment"}},
	{editor.TokenNumber, []string{"constant.numeric", "constant"}},
	{editor.TokenConstant, []string{"constant.language", "constant"}},
	{editor.TokenFunction, []string{"entity.name.function", "support.function"}},
	{editor.TokenType, []string{"entity.name.type", "support.type", "storage.type"}},
	{editor.TokenVariable, []string{"variable"}},
	{editor.TokenProperty, []string{"variable.other.property", "support.variable.property", "variable"}},
	{editor.TokenOperator, []string{"keyword.operator"}},
	{editor.TokenPunctuation, []string{"punctuation"}},
}

// bestTokenRule finds the rule that colours the first scope any rule covers.
// A rule covers a scope when one of its selectors is the scope or a prefix of
// it at a dot boundary, as TextMate matching does.
func bestTokenRule(rules []protocol.TokenColorRule, scopes []string) (protocol.TokenColorRule, bool) {
	for _, scope := range scopes {
		best := -1
		bestLen := -1
		for i, rule := range rules {
			if strings.TrimSpace(rule.Foreground) == "" {
				continue
			}
			for _, selector := range rule.Scope {
				selector = strings.TrimSpace(selector)
				if selector == scope || strings.HasPrefix(scope, selector+".") {
					if len(selector) > bestLen {
						best, bestLen = i, len(selector)
					}
				}
			}
		}
		if best >= 0 {
			return rules[best], true
		}
	}
	return protocol.TokenColorRule{}, false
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

// readableOn is black or white, whichever is easier to read on a colour.
func readableOn(c s.Color) s.Color {
	linear := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	// Black and white contrast equally with a luminance of about 0.18.
	if 0.2126*linear(c.R)+0.7152*linear(c.G)+0.0722*linear(c.B) > 0.179 {
		return s.RGB(0x14, 0x10, 0x08)
	}
	return s.RGB(0xff, 0xff, 0xff)
}

// mascotTint ties the model's illustration to the active window palette.
func (p *Palette) mascotTint(kind assets.MascotKind) s.Color {
	switch kind {
	case assets.MascotClaude:
		return p.Danger.Mix(p.Honey, .48)
	case assets.MascotOpenAI:
		return p.Success
	case assets.MascotDeepSeek, assets.MascotGLM:
		return p.Review
	case assets.MascotQwen, assets.MascotKimi:
		return p.Bot
	case assets.MascotGemini:
		return p.Review.Mix(p.Bot, .45)
	case assets.MascotDefault:
		return p.Honey
	default:
		return p.Muted
	}
}
