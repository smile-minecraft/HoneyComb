package studio

import (
	"fmt"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
)

// appearance reads the live appearance settings and tracks the shell revision,
// so every style that depends on the interface zoom or the three font roles
// repaints as soon as the settings window changes them.
func (m *Model) appearance() app.AppearanceUpdate {
	m.rev.Get()
	return m.shell.Appearance()
}

// zoomOf reports a usable interface zoom factor.
func zoomOf(scale float64) float32 {
	if scale <= 0 {
		return float32(app.DefaultUIScale)
	}
	return float32(scale)
}

// fontSizeOf scales a configured font size from its shipped default, so an
// element keeps its place in the type scale when the user picks another size.
func fontSizeOf(size, fallback int) float32 {
	if size <= 0 {
		size = fallback
	}
	return float32(size) / float32(fallback)
}

// scaled multiplies a length in DIPs by the interface zoom.
func (m *Model) scaled(px float32) float32 {
	return px * zoomOf(m.appearance().UIScale)
}

// uiFontSize is the size an interface element of px base size renders at: the
// configured interface font size scaled from the shipped default, then zoomed.
func (m *Model) uiFontSize(px float32) float32 {
	a := m.appearance()
	return px * fontSizeOf(a.UIFontSize, app.DefaultUIFontSize) * zoomOf(a.UIScale)
}

// codeFontSize is the size code text of px base size renders at, following the
// code font size and the interface zoom.
func (m *Model) codeFontSize(px float32) float32 {
	a := m.appearance()
	return px * fontSizeOf(a.CodeFontSize, app.DefaultCodeFontSize) * zoomOf(a.UIScale)
}

// terminalFontSize is the size terminal text of px base size renders at,
// following the terminal font size and the interface zoom.
func (m *Model) terminalFontSize(px float32) float32 {
	a := m.appearance()
	return px * fontSizeOf(a.TerminalFontSize, app.DefaultTerminalFontSize) * zoomOf(a.UIScale)
}

// uiFontFamily reports the configured interface font family.
func (m *Model) uiFontFamily() string {
	if family := m.appearance().UIFontFamily; family != "" {
		return family
	}
	return app.DefaultUIFontFamily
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
// of the comma-separated families. The generic families always exist.
func fontMissing(installed map[string]bool, families string) bool {
	if len(installed) == 0 {
		return false
	}
	for family := range strings.SplitSeq(families, ",") {
		family = strings.ToLower(strings.TrimSpace(family))
		if installed[family] || family == app.DefaultUIFontFamily || family == monospaceFamily {
			return false
		}
	}
	return true
}

// codeFontFamily reports the font families the editor draws with, the
// configured one first.
func (m *Model) codeFontFamily() string {
	family := m.appearance().CodeFontFamily
	if family == "" {
		family = app.DefaultCodeFontFamily
	}
	return withMonospace(family)
}

// terminalFontFamily reports the font families the terminal draws with, the
// configured one first.
func (m *Model) terminalFontFamily() string {
	family := m.appearance().TerminalFontFamily
	if family == "" {
		family = app.DefaultTerminalFontFamily
	}
	return withMonospace(family)
}

// uiText styles interface copy at px base size with the configured interface
// font family, following the interface font size and the interface zoom.
func (m *Model) uiText(px float32, extra ...s.Attr) s.Attr {
	attrs := []s.Attr{
		s.Font(func() string { return m.uiFontFamily() }),
		s.FontSize(func() float32 { return m.uiFontSize(px) }),
	}
	return s.Of(append(attrs, extra...)...)
}

// codeText styles code copy at px base size with the configured editor font
// family, following the code font size and the interface zoom.
func (m *Model) codeText(px float32, extra ...s.Attr) s.Attr {
	attrs := []s.Attr{
		s.Font(func() string { return m.codeFontFamily() }),
		s.FontSize(func() float32 { return m.codeFontSize(px) }),
	}
	return s.Of(append(attrs, extra...)...)
}

// sectionLabel styles a small uppercase section heading.
func (m *Model) sectionLabel() s.Attr {
	return m.uiText(11, s.FontWeight(s.Semibold), s.LetterSpacing(0.4), s.SingleLine(true))
}

// bodyText styles primary interface copy.
func (m *Model) bodyText() s.Attr {
	return m.uiText(float32(app.DefaultUIFontSize), s.SingleLine(true))
}

// metaText styles secondary interface copy.
func (m *Model) metaText() s.Attr {
	return m.uiText(11, s.SingleLine(true))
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
// that shape a terminal cell; the size and family are resolved eagerly because
// a shape takes a fixed style.
func (m *Model) terminalConstText(px float32, extra ...s.Attr) s.Attr {
	attrs := []s.Attr{
		s.Font(m.terminalFontFamily()),
		s.FontSize(m.terminalFontSize(px)),
		s.SingleLine(true),
	}
	return s.Of(append(attrs, extra...)...)
}

// terminalText styles a terminal cell at px base size with the configured
// terminal font family, following the terminal font size and the interface
// zoom.
func (m *Model) terminalText(px float32, extra ...s.Attr) s.Attr {
	attrs := []s.Attr{
		s.Font(func() string { return m.terminalFontFamily() }),
		s.FontSize(func() float32 { return m.terminalFontSize(px) }),
		s.SingleLine(true),
	}
	return s.Of(append(attrs, extra...)...)
}

// terminalMeasureKey names the terminal font a measured cell size belongs to,
// so a change in family, size or zoom measures the cells again.
func (m *Model) terminalMeasureKey() string {
	return m.terminalFontFamily() + "|" + fmt.Sprintf("%.2f", m.terminalFontSize(terminalFontSize))
}

// titleText styles a panel title.
func (m *Model) titleText() s.Attr {
	return m.uiText(15, s.FontWeight(s.Semibold), s.SingleLine(true))
}

// editorFont is the font the code editor and the diff view draw with.
func (m *Model) editorFont() editor.Font {
	a := m.appearance()
	size := float32(a.CodeFontSize)
	if size <= 0 {
		size = app.DefaultCodeFontSize
	}
	return editor.Font{Family: m.codeFontFamily(), Size: size * zoomOf(a.UIScale)}
}
