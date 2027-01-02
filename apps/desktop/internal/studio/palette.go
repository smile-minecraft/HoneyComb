package studio

import (
	"encoding/json"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studioparts"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/uikit"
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
	if name == "" {
		return s.Color{}
	}
	if c, ok := p.tokens[name]; ok {
		return c
	}
	if hex, ok := protocol.ProviderColor(name, p.Dark); ok {
		if c, valid := parseColor(hex); valid {
			return c
		}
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

// uikitColors projects the Studio palette into a uikit.Colors snapshot.
func (p *Palette) uikitColors() uikit.Colors {
	if p == nil {
		return uikit.DefaultDarkColors()
	}
	return uikit.Colors{
		Dark:          p.Dark,
		Rail:          p.Rail,
		Sidebar:       p.Sidebar,
		Canvas:        p.Canvas,
		Surface:       p.Surface,
		Elevated:      p.Elevated,
		Hover:         p.Hover,
		Active:        p.Active,
		Hairline:      p.Hairline,
		Border:        p.Border,
		Text:          p.Text,
		TextSecondary: p.TextSecondary,
		Muted:         p.Muted,
		Honey:         p.Honey,
		Danger:        p.Danger,
		Token:         p.Token,
	}
}

// uiTheme binds the model's reactive palette and typography roles into a
// uikit.Theme for reusable components and extracted panel subpackages.
func (m *Model) uiTheme() uikit.Theme {
	return uikit.Theme{
		Colors:   func() uikit.Colors { return m.pal.Get().uikitColors() },
		Peek:     func() uikit.Colors { return m.pal.Peek().uikitColors() },
		UIText:   m.uiText,
		BodyText: m.bodyText,
		MetaText: m.metaText,
		MonoText: m.monoText,
	}
}

// panelShadow follows the live palette, including open popovers, using soft
// layered Jelly shadows.
func (m *Model) panelShadow() s.Attr {
	return uikit.PanelShadow(m.uiTheme())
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
// presets use. The reading lives in studioparts, the leaf that also writes the
// accent back and picks the text colour for it.
func parseColor(raw string) (s.Color, bool) { return studioparts.ParseColor(raw) }

// readableOn is black or white, whichever is easier to read on a colour.
func readableOn(c s.Color) s.Color { return studioparts.ReadableOn(c) }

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
