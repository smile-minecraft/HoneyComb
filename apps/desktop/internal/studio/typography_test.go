package studio

import (
	"image"
	"math"
	"slices"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
)

// differingPixels counts the pixels two frames of the same window disagree on,
// sampled every other row and column to keep a large window cheap.
func differingPixels(a, b *image.RGBA) int {
	bounds := a.Bounds().Intersect(b.Bounds())
	count := 0
	for y := bounds.Min.Y; y < bounds.Max.Y; y += 2 {
		for x := bounds.Min.X; x < bounds.Max.X; x += 2 {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				count++
			}
		}
	}
	return count
}

// TestZoomScalesTheWholeInterface drives the zoom shortcuts through the window:
// the panes, the buttons and the icons grow with the text, the panes still fill
// the window, and Cmd+0 puts it all back.
func TestZoomScalesTheWholeInterface(t *testing.T) {
	model, tt := newTestWindow(t)
	tt.Frame()
	names := []string{"Stage header", "Project rail", "Sidebar", "Settings", "Notifications"}
	before := map[string]ui.Rect{}
	for _, name := range names {
		box, ok := tt.Find(name)
		if !ok {
			t.Fatalf("%q is not on the screen (texts %q)", name, tt.Texts())
		}
		before[name] = box
	}
	image := tt.Image()
	for range 3 {
		model.handleKey(app.KeyEvent{Key: "=", Modifiers: app.ModCmd})
	}
	tt.Frame()
	tt.Frame()
	zoom := float32(model.Shell().UIScale())
	if math.Abs(float64(zoom-1.3)) > 0.001 {
		t.Fatalf("zoom after three Cmd+= = %v, want 1.3", zoom)
	}
	near := func(got, want float32) bool { return math.Abs(float64(got-want)) < 1 }
	for _, name := range names {
		was := before[name]
		box, ok := tt.Find(name)
		if !ok {
			t.Errorf("%q is gone at %v", name, zoom)
			continue
		}
		if !near(box.H, was.H*zoom) && name != "Project rail" && name != "Sidebar" {
			t.Errorf("%q is %.1f high at %v, want %.1f", name, box.H, zoom, was.H*zoom)
		}
		if !near(box.W, was.W*zoom) && name != "Stage header" {
			t.Errorf("%q is %.1f wide at %v, want %.1f", name, box.W, zoom, was.W*zoom)
		}
	}
	if deckBox, _ := tt.Find("Workspace deck"); !near(deckBox.X+deckBox.W, DefaultWindowWidth) {
		t.Errorf("the deck ends at %.1f, want the window's %d", deckBox.X+deckBox.W, DefaultWindowWidth)
	}
	if rail, _ := tt.Find("Project rail"); !near(rail.Y+rail.H, before["Project rail"].Y+before["Project rail"].H) {
		t.Errorf("the rail ends at %.1f, want it to end with the window", rail.Y+rail.H)
	}
	if differingPixels(image, tt.Image()) == 0 {
		t.Error("the window did not repaint at the new zoom")
	}
	// The zoom is one of the window: text has no second one of its own.
	if got := model.uiFontSize(13); math.Abs(float64(got-13)) > 0.01 {
		t.Errorf("interface text is %v in the zoomed window, want 13", got)
	}

	model.handleKey(app.KeyEvent{Key: "-", Modifiers: app.ModCmd})
	if lowered := float32(model.Shell().UIScale()); lowered >= zoom {
		t.Errorf("zoom after Cmd+- = %v, want less than %v", lowered, zoom)
	}
	model.handleKey(app.KeyEvent{Key: "0", Modifiers: app.ModCmd})
	tt.Frame()
	tt.Frame()
	for _, name := range names {
		if box, _ := tt.Find(name); !near(box.W, before[name].W) || !near(box.H, before[name].H) {
			t.Errorf("%q is %v after Cmd+0, want %v", name, box, before[name])
		}
	}
}

// TestZoomStopsWhereTheWindowHasNoRoom keeps zooming a small window in: the
// panes keep the room they need, the settings say why, and a larger window goes
// on to the zoom that was asked for.
func TestZoomStopsWhereTheWindowHasNoRoom(t *testing.T) {
	model, tt := newTestWindow(t)
	if _, err := model.Shell().SetUIScale(app.MaxUIScale); err != nil {
		t.Fatalf("SetUIScale: %v", err)
	}
	tt.Resize(app.LayoutMinWidth, app.LayoutMinHeight)
	model.refresh()
	press(t, tt, "Settings")
	press(t, tt, "Open the Appearance settings page")
	for range 3 {
		tt.Frame()
	}
	if zoom := model.Shell().Zoom(); math.Abs(zoom-1.5) > 0.001 {
		t.Errorf("zoom of a window of %d px = %v, want 1.5", app.LayoutMinWidth, zoom)
	}
	if layout := model.Shell().Layout(); math.Abs(layout.WindowWidth-app.ZoomMinContentWidth) > 1 {
		t.Errorf("the panes share %.1f px, want the %d they need", layout.WindowWidth, app.ZoomMinContentWidth)
	}
	if zoomFieldText(t, tt) != "150" || !hasTextWith(tt, "This window has no room for more.") {
		t.Errorf("the settings do not say the zoom is held (texts %q)", tt.Texts())
	}
	if _, ok := tt.Find("Close settings"); !ok {
		t.Error("the settings can not be closed")
	}
	tt.Resize(1280, 800)
	for range 3 {
		tt.Frame()
	}
	if zoom := model.Shell().Zoom(); math.Abs(zoom-app.MaxUIScale) > 0.001 {
		t.Errorf("zoom of a 1280x800 window = %v, want %v", zoom, app.MaxUIScale)
	}
	if hasTextWith(tt, "This window has no room for more.") {
		t.Error("the settings still say the zoom is held")
	}
}

// TestZoomSettlesInAWindowOfHalfSizes drags a window through the sizes a dense
// screen has, which are not whole, while the zoom is held to the window. The
// size and the zoom follow each other, and must not keep each other busy.
func TestZoomSettlesInAWindowOfHalfSizes(t *testing.T) {
	model, tt := newTestWindow(t)
	for _, scale := range []float64{1.3, app.MaxUIScale} {
		if _, err := model.Shell().SetUIScale(scale); err != nil {
			t.Fatalf("SetUIScale: %v", err)
		}
		model.refresh()
		for _, size := range []ui.Size{
			{Width: 1061.5, Height: 731.5}, {Width: 1055.5, Height: 800}, {Width: 1056, Height: 703.5},
			{Width: 1103.5, Height: 735.5}, {Width: 1279.5, Height: 853.5}, {Width: 960.5, Height: 640.5},
			{Width: 1333.25, Height: 900.75}, {Width: 1700.5, Height: 1130.5},
		} {
			tt.Resize(size.Width, size.Height)
			tt.Frame()
			fits := min(float64(size.Width)/app.ZoomMinContentWidth, float64(size.Height)/app.ZoomMinContentHeight)
			want := min(scale, max(fits, 1))
			if got := model.Shell().Zoom(); math.Abs(got-want) > 0.003 {
				t.Errorf("zoom %v of a window of %v = %v, want %v", scale, size, got, want)
			}
			if deckBox, _ := tt.Find("Workspace deck"); math.Abs(float64(deckBox.X+deckBox.W-size.Width)) > 1 {
				t.Errorf("the deck ends at %v in a window of %v", deckBox.X+deckBox.W, size)
			}
		}
	}
}

// TestFontsReachTheInterfaceCodeAndTerminal sets the three font roles and
// checks the helpers the panes draw with follow them, string family by family
// and the editor font through the deck key.
func TestFontsReachTheInterfaceCodeAndTerminal(t *testing.T) {
	model, tt := newTestWindow(t)
	fonts := app.FontSettings{
		UIFontFamily:       "Avenir Next",
		CodeFontFamily:     "JetBrains Mono",
		TerminalFontFamily: "Menlo",
		UIFontSize:         15,
		CodeFontSize:       14,
		TerminalFontSize:   15,
	}
	if _, err := model.Shell().SetFonts(fonts); err != nil {
		t.Fatalf("SetFonts: %v", err)
	}
	model.refresh()
	if got := model.uiFontFamily(); got != fonts.UIFontFamily {
		t.Errorf("uiFontFamily = %q, want %q", got, fonts.UIFontFamily)
	}
	if got := model.codeFontFamily(); got != "JetBrains Mono, monospace" {
		t.Errorf("codeFontFamily = %q, want the configured family before the system's", got)
	}
	if got := model.terminalFontFamily(); got != "Menlo, monospace" {
		t.Errorf("terminalFontFamily = %q, want the configured family before the system's", got)
	}
	// A role is scaled from its shipped size, so a base size drawn at the
	// role's own shipped size comes out at the configured size.
	if got, want := model.uiFontSize(float32(app.DefaultUIFontSize)), float32(15); math.Abs(float64(got-want)) > 0.01 {
		t.Errorf("uiFontSize at the shipped interface size = %v, want %v", got, want)
	}
	if got, want := model.codeFontSize(float32(app.DefaultCodeFontSize)), float32(14); math.Abs(float64(got-want)) > 0.01 {
		t.Errorf("codeFontSize at the shipped code size = %v, want %v", got, want)
	}
	if got, want := model.terminalFontSize(float32(app.DefaultTerminalFontSize)), float32(15); math.Abs(float64(got-want)) > 0.01 {
		t.Errorf("terminalFontSize at the shipped terminal size = %v, want %v", got, want)
	}
	font := model.editorFont()
	if font.Family != model.codeFontFamily() {
		t.Errorf("editorFont().Family = %q, want %q", font.Family, model.codeFontFamily())
	}
	if math.Abs(float64(font.Size-14)) > 0.01 {
		t.Errorf("editorFont().Size = %v, want 14", font.Size)
	}
	if key := model.deckContentKey(); key.font != model.editorFont() {
		t.Errorf("deck key font = %+v, want %+v", key.font, model.editorFont())
	}
	if tt.Image().Bounds().Dx() == 0 {
		t.Error("the window stopped painting after the font change")
	}
}

// TestZoomAndFontsSurviveASettingsRoundTrip proves the settings panel reports
// what the shell holds and writes it back through the same controller.
func TestZoomAndFontsSurviveASettingsRoundTrip(t *testing.T) {
	model, tt := newTestWindow(t)
	press(t, tt, "Settings")
	press(t, tt, "Open the Appearance settings page")
	reveal(t, tt, "Settings body", "Zoom in")
	press(t, tt, "Zoom in")
	if zoom := model.Shell().UIScale(); zoom <= app.DefaultUIScale {
		t.Fatalf("zoom after the settings Zoom in = %v, want more than %v", zoom, app.DefaultUIScale)
	}
	reveal(t, tt, "Settings body", "Reset the interface zoom")
	press(t, tt, "Reset the interface zoom")
	if zoom := model.Shell().UIScale(); math.Abs(zoom-app.DefaultUIScale) > 0.0001 {
		t.Fatalf("zoom after Reset = %v, want %v", zoom, app.DefaultUIScale)
	}
	press(t, tt, "Settings section Typography")
	// Each role says on the page what it is for, not only to a screen reader.
	for _, title := range []string{"Interface text", "Code and diff", "Terminal"} {
		if !slices.Contains(tt.Texts(), title) {
			t.Fatalf("the appearance page does not show %q: %q", title, tt.Texts())
		}
	}
	reveal(t, tt, "Settings body", "Choose Search Code and diff fonts")
	press(t, tt, "Choose Search Code and diff fonts")
	if got := model.Shell().Appearance().CodeFontFamily; got != "Fira Code" {
		t.Errorf("code font default = %q, want Fira Code", got)
	}
}

// TestTerminalAndCodeKeepTheirColumnsWithoutTheFont proves text of fixed
// columns falls back to the system's monospaced font, not to its interface
// font, when the configured family is not installed: JetBrains Mono, the
// default, comes with no system.
func TestTerminalAndCodeKeepTheirColumnsWithoutTheFont(t *testing.T) {
	model, _ := newTestWindow(t)
	fonts := model.currentFonts()
	fonts.CodeFontFamily, fonts.TerminalFontFamily = "No Such Font", "No Such Font"
	if _, err := model.Shell().SetFonts(fonts); err != nil {
		t.Fatal(err)
	}
	var code, terminal, system [2]float32
	tt := ui.NewTester(func() {
		ui.Box().Style(s.Width(10), s.Height(10)).Draw(func(p *ui.Painter, _ ui.Rect) {
			for i, text := range []string{"iiiiiiiiii", "MMMMMMMMMM"} {
				code[i] = p.ShapeText(text, s.Of(s.Font(model.editorFont().Family), s.FontSize(12)), 0).Width
				terminal[i] = p.ShapeText(text, model.terminalConstText(12), 0).Width
				system[i] = p.ShapeText(text, s.Of(s.Font("monospace"), s.FontSize(12)), 0).Width
			}
		})
	}, 100, 100)
	defer tt.Close()
	tt.Frame()
	if system[0] <= 0 {
		t.Fatal("nothing was measured")
	}
	if code != system || terminal != system {
		t.Errorf("widths of i and M: code %v, terminal %v, want those of the system font %v", code, terminal, system)
	}
}

func TestFontMissing(t *testing.T) {
	installed := map[string]bool{"menlo": true}
	for family, want := range map[string]bool{
		"Menlo": false, " menlo ": false, "Inter": false, "Fira Code": false,
		"JetBrains Mono": true, "JetBrains Mono, Menlo": false,
		"system-ui": false, "monospace": false, "Fira Code, monospace": false,
	} {
		if got := fontMissing(installed, family); got != want {
			t.Errorf("fontMissing(%q) = %v, want %v", family, got, want)
		}
	}
	if fontMissing(nil, "JetBrains Mono") {
		t.Error("a system that does not list its fonts was said to lack one")
	}
}

func TestZoomShortcutsWorkWhileComposerFocusedOnLaptopWindow(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	click(t, tt, "studio-native-app")
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("Focus(Message composer): %v", err)
	}
	for range 4 {
		tt.Key(ui.Cmd, ui.KeyEqual)
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyEqual)
	tt.Frame()
	zoomed := model.Shell().Zoom()
	if zoomed <= 1.25 {
		t.Fatalf("zoom on 1280x800 after Cmd+= and Cmd+Shift+= = %v, want > 1.25", zoomed)
	}
	tt.Key(ui.Cmd, ui.KeyMinus)
	tt.Frame()
	if lowered := model.Shell().Zoom(); lowered >= zoomed {
		t.Fatalf("zoom after Cmd+- = %v, want < %v", lowered, zoomed)
	}
	tt.Key(ui.Cmd, ui.Key0)
	tt.Frame()
	if reset := model.Shell().Zoom(); math.Abs(reset-app.DefaultUIScale) > 0.001 {
		t.Fatalf("zoom after Cmd+0 = %v, want %v", reset, app.DefaultUIScale)
	}
}
