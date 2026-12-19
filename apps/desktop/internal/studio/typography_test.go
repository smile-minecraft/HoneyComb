package studio

import (
	"image"
	"math"
	"testing"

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

// TestZoomShortcutsScaleEveryTextRole drives the zoom shortcuts through the
// window model: every text role follows the zoom factor, the window repaints,
// and Cmd+0 puts the interface back to its shipped size.
func TestZoomShortcutsScaleEveryTextRole(t *testing.T) {
	model, tt := newTestWindow(t)
	if got := model.scaled(12); math.Abs(float64(got-12)) > 0.01 {
		t.Fatalf("scaled(12) at the shipped zoom = %v, want 12", got)
	}
	tt.Frame()
	before := tt.Image()
	model.handleKey(app.KeyEvent{Key: "=", Modifiers: app.ModCmd})
	tt.Frame()
	zoom := model.Shell().UIScale()
	if zoom <= app.DefaultUIScale {
		t.Fatalf("zoom after Cmd+= = %v, want more than %v", zoom, app.DefaultUIScale)
	}
	want := func(px float32) float32 { return px * float32(zoom) }
	for _, probe := range []struct {
		role     string
		got, exp float32
	}{
		{"interface length", model.scaled(12), want(12)},
		{"ui text", model.uiFontSize(13), want(13)},
		{"code text", model.codeFontSize(13), want(13)},
		{"terminal text", model.terminalFontSize(13), want(13)},
	} {
		if math.Abs(float64(probe.got-probe.exp)) > 0.01 {
			t.Errorf("%s = %v, want %v", probe.role, probe.got, probe.exp)
		}
	}
	if differingPixels(before, tt.Image()) == 0 {
		t.Error("the window did not repaint at the new zoom")
	}
	model.handleKey(app.KeyEvent{Key: "-", Modifiers: app.ModCmd})
	if lowered := model.Shell().UIScale(); lowered >= zoom {
		t.Errorf("zoom after Cmd+- = %v, want less than %v", lowered, zoom)
	}
	model.handleKey(app.KeyEvent{Key: "0", Modifiers: app.ModCmd})
	if reset := model.Shell().UIScale(); math.Abs(reset-app.DefaultUIScale) > 0.0001 {
		t.Errorf("zoom after Cmd+0 = %v, want %v", reset, app.DefaultUIScale)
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
	if got := model.codeFontFamily(); got != fonts.CodeFontFamily {
		t.Errorf("codeFontFamily = %q, want %q", got, fonts.CodeFontFamily)
	}
	if got := model.terminalFontFamily(); got != fonts.TerminalFontFamily {
		t.Errorf("terminalFontFamily = %q, want %q", got, fonts.TerminalFontFamily)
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
	if font.Family != fonts.CodeFontFamily {
		t.Errorf("editorFont().Family = %q, want %q", font.Family, fonts.CodeFontFamily)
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
	press(t, tt, "Zoom in")
	if zoom := model.Shell().UIScale(); zoom <= app.DefaultUIScale {
		t.Fatalf("zoom after the settings Zoom in = %v, want more than %v", zoom, app.DefaultUIScale)
	}
	press(t, tt, "Reset the interface zoom")
	if zoom := model.Shell().UIScale(); math.Abs(zoom-app.DefaultUIScale) > 0.0001 {
		t.Fatalf("zoom after Reset = %v, want %v", zoom, app.DefaultUIScale)
	}
	press(t, tt, "Open the Fonts settings page")
	if got := model.settingsTab.Peek(); got != settingsTabFonts {
		t.Fatalf("settings tab = %q, want %q", got, settingsTabFonts)
	}
	if !tt.HasText("Interface text font") || !tt.HasText("Terminal font") {
		t.Fatalf("the fonts page is missing a role row: %q", tt.Texts())
	}
	press(t, tt, "Use JetBrains Mono")
	if got := model.Shell().Appearance().CodeFontFamily; got != "JetBrains Mono" {
		t.Errorf("code font after the quick pick = %q, want JetBrains Mono", got)
	}
}
