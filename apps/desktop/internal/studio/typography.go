package studio

import (
	"fmt"
	"runtime"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
)

// OpenType feature sets for monospace views. The terminal always disables
// contextual alternates and ligatures so characters align strictly with the
// cursor grid; code and diff views follow the user's ligature setting.
const (
	terminalFontFeatures     = "calt=0,liga=0"
	codeLigaturesOnFeatures  = "calt=1,liga=1"
	codeLigaturesOffFeatures = "calt=0,liga=0"
)

// appearance reads the live appearance settings and tracks the shell revision,
// so every style that depends on the three font roles repaints as soon as the settings window changes them.
func (m *Model) appearance() app.AppearanceUpdate {
	m.rev.Get()
	return m.shell.Appearance()
}

// fontSizeOf scales a configured font size from its shipped default, so an
// element keeps its place in the type scale when the user picks another size.
func fontSizeOf(size, fallback int) float32 {
	if size <= 0 {
		size = fallback
	}
	return float32(size) / float32(fallback)
}

// uiFontSize is the size an interface element of px base size renders at: the
// configured interface font size scaled from the shipped default.
func (m *Model) uiFontSize(px float32) float32 {
	a := m.appearance()
	return px * fontSizeOf(a.UIFontSize, app.DefaultUIFontSize)
}

// codeFontSize is the size code text of px base size renders at, following the
// code font size.
func (m *Model) codeFontSize(px float32) float32 {
	a := m.appearance()
	return px * fontSizeOf(a.CodeFontSize, app.DefaultCodeFontSize)
}

// terminalFontSize is the size terminal text of px base size renders at,
// following the terminal font size.
func (m *Model) terminalFontSize(px float32) float32 {
	a := m.appearance()
	return px * fontSizeOf(a.TerminalFontSize, app.DefaultTerminalFontSize)
}

// uiFontFamily reports the configured interface font family. When the user
// keeps the bundled default Inter family, Studio appends OS-native CJK and
// Emoji fallbacks ordered for the active locale. Selecting system-ui reverts
// directly to the platform UI font; custom installed fonts win verbatim.
func (m *Model) uiFontFamily() string {
	_ = registerBundledFonts()
	family := strings.TrimSpace(m.appearance().UIFontFamily)
	if family == "" || strings.EqualFold(family, assets.BundledUIFontFamily) {
		return bundledFontStack(assets.BundledUIFontFamily, systemUIFallback, runtime.GOOS, string(m.locale()))
	}
	return family
}

// monospaceFamily is the generic family of the system's own monospaced font.
const monospaceFamily = "monospace"

// withMonospace is the family list that draws text of fixed columns in family,
// and in the system's monospaced font where family is not installed. Without it
// the text falls back to the interface font and leaves its columns.
func withMonospace(family string) string {
	return family + ", " + monospaceFamily
}

// installedFamilies are the lowercase names of the installed font families. It
// is empty where the system does not tell them. Listing them takes a while, so
// only the settings page that names them asks.
var installedFamilies = sync.OnceValue(func() map[string]bool {
	names := map[string]bool{}
	for _, family := range ui.FontFamilies() {
		names[strings.ToLower(family.Name)] = true
	}
	return names
})

// fontMissing reports whether installed, the families of the system, has none
// of the comma-separated families. Bundled desktop fonts and the generic
// families always exist.
func fontMissing(installed map[string]bool, families string) bool {
	if len(installed) == 0 {
		return false
	}
	for family := range strings.SplitSeq(families, ",") {
		family = strings.ToLower(strings.TrimSpace(family))
		if installed[family] || isBundledFont(family) || family == systemUIFallback || family == monospaceFamily {
			return false
		}
	}
	return true
}

// monoFontFamily resolves a code or terminal family with bundled Fira Code
// getting locale-ordered OS CJK and Emoji fallbacks, while system-default
// monospace and custom installed fonts stay directly selectable.
func (m *Model) monoFontFamily(family string) string {
	_ = registerBundledFonts()
	trimmed := strings.TrimSpace(family)
	if trimmed == "" || strings.EqualFold(trimmed, assets.BundledMonoFontFamily) {
		return bundledFontStack(assets.BundledMonoFontFamily, monospaceFamily, runtime.GOOS, string(m.locale()))
	}
	if strings.EqualFold(trimmed, monospaceFamily) {
		return monospaceFamily
	}
	return withMonospace(trimmed)
}

// codeFontFamily reports the font families the editor draws with, the
// configured one first.
func (m *Model) codeFontFamily() string {
	return m.monoFontFamily(m.appearance().CodeFontFamily)
}

// codeFontFeatures returns the OpenType feature string for code and diff text.
func (m *Model) codeFontFeatures() string {
	if m.appearance().CodeLigatures {
		return codeLigaturesOnFeatures
	}
	return codeLigaturesOffFeatures
}

// terminalFontFamily reports the font families the terminal draws with, the
// configured one first.
func (m *Model) terminalFontFamily() string {
	return m.monoFontFamily(m.appearance().TerminalFontFamily)
}

// uiText styles interface copy at px base size with the configured interface
// font family, following the interface font size.
func (m *Model) uiText(px float32, extra ...s.Attr) s.Attr {
	attrs := []s.Attr{
		s.Font(func() string { return m.uiFontFamily() }),
		s.FontSize(func() float32 { return m.uiFontSize(px) }),
	}
	return s.Of(append(attrs, extra...)...)
}

// codeText styles code copy at px base size with the configured editor font
// family, following the code font size and ligature preference.
func (m *Model) codeText(px float32, extra ...s.Attr) s.Attr {
	attrs := []s.Attr{
		s.Font(func() string { return m.codeFontFamily() }),
		s.FontSize(func() float32 { return m.codeFontSize(px) }),
		s.FontFeatures(func() string { return m.codeFontFeatures() }),
	}
	return s.Of(append(attrs, extra...)...)
}

// sectionLabel styles a small uppercase section heading.
func (m *Model) sectionLabel() s.Attr {
	return m.uiText(11, s.FontWeight(s.Semibold), s.LetterSpacing(0.3), s.SingleLine(true))
}

// bodyText styles primary interface copy.
func (m *Model) bodyText() s.Attr {
	return m.uiText(float32(app.DefaultUIFontSize), s.SingleLine(true))
}

// metaText styles secondary interface copy.
func (m *Model) metaText() s.Attr {
	return m.uiText(12, s.SingleLine(true))
}

// monoText styles a line of code or a path.
func (m *Model) monoText() s.Attr {
	return m.codeText(float32(app.DefaultCodeFontSize), s.NoWrap(true))
}

// uiConstText is the constant twin of uiText for the calls that hand a style
// to the painter instead of an element: the interface font family and size are
// read once here, so the shape of the text follows the typography settings
// while the caller repaints on the change.
func (m *Model) uiConstText(px float32, extra ...s.Attr) s.Attr {
	attrs := []s.Attr{
		s.Font(m.uiFontFamily()),
		s.FontSize(m.uiFontSize(px)),
	}
	return s.Of(append(attrs, extra...)...)
}

// terminalConstText is the constant twin of terminalText for the painter calls
// that shape a terminal cell; ligatures are always disabled so wide glyphs and
// cursor columns stay strictly aligned.
func (m *Model) terminalConstText(px float32, extra ...s.Attr) s.Attr {
	attrs := []s.Attr{
		s.Font(m.terminalFontFamily()),
		s.FontSize(m.terminalFontSize(px)),
		s.FontFeatures(terminalFontFeatures),
		s.SingleLine(true),
	}
	return s.Of(append(attrs, extra...)...)
}

// terminalText styles a terminal cell at px base size with the configured
// terminal font family, following the terminal font size and disabling
// ligatures for strict column alignment.
func (m *Model) terminalText(px float32, extra ...s.Attr) s.Attr {
	attrs := []s.Attr{
		s.Font(func() string { return m.terminalFontFamily() }),
		s.FontSize(func() float32 { return m.terminalFontSize(px) }),
		s.FontFeatures(terminalFontFeatures),
		s.SingleLine(true),
	}
	return s.Of(append(attrs, extra...)...)
}

// terminalMeasureKey names the terminal font a measured cell size belongs to,
// so a change in family or size measures the cells again.
func (m *Model) terminalMeasureKey() string {
	return m.terminalFontFamily() + "|" + fmt.Sprintf("%.2f", m.terminalFontSize(terminalFontSize))
}

// titleText styles a panel title.
func (m *Model) titleText() s.Attr {
	return m.uiText(15, s.FontWeight(s.Semibold), s.SingleLine(true))
}

// editorFont is the font the code editor and the diff view draw with.
func (m *Model) editorFont() editor.Font {
	size := m.codeFontSize(app.DefaultCodeFontSize)
	return editor.Font{
		Family:   m.codeFontFamily(),
		Size:     size,
		Features: m.codeFontFeatures(),
	}
}
