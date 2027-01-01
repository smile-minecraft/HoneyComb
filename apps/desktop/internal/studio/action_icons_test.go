package studio

import (
	"image"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
)

// actionIconKeys are the operation glyphs of the Studio: the arithmetic symbols
// and the arrows of the browser toolbar.
var actionIconKeys = []string{"plus", "minus", "multiply", "divide", "arrow-left", "arrow-right"}

// actionIconDisc is the jelly disc every operation glyph is painted on. The
// disc carries the contrast the white strokes need on a light theme.
const actionIconDisc = "#339CFF"

// TestActionIconsAreWhiteStrokesOnAColouredDisc proves each operation glyph is
// minimal white line art over one coloured disc, with no coloured stroke left in
// the glyph itself, so the lines stay legible on a light ground.
func TestActionIconsAreWhiteStrokesOnAColouredDisc(t *testing.T) {
	for _, key := range actionIconKeys {
		key := key
		t.Run(key, func(t *testing.T) {
			if iconSVG(key) == nil {
				t.Fatalf("icon %q has no embedded asset", key)
			}
			data, err := app.ResolveIconSVG(key)
			if err != nil {
				t.Fatalf("ResolveIconSVG(%q): %v", key, err)
			}
			svg := string(data)
			if !strings.Contains(svg, `stroke="white"`) {
				t.Errorf("icon %q does not paint white line strokes: %s", key, svg)
			}
			if strings.Contains(svg, `stroke="#`) {
				t.Errorf("icon %q still strokes its glyph in colour: %s", key, svg)
			}
			if got := strings.Count(svg, `fill="#`); got != 1 {
				t.Errorf("icon %q has %d coloured fills, want the single disc behind the strokes: %s", key, got, svg)
			}
			if !strings.Contains(svg, `fill="`+actionIconDisc+`"`) {
				t.Errorf("icon %q lost its %s disc: %s", key, actionIconDisc, svg)
			}
		})
	}
}

// TestBrowserIconCarriesAWhiteRim proves the browser badge keeps its blue globe
// and gains the white circular rim the operation glyphs carry.
func TestBrowserIconCarriesAWhiteRim(t *testing.T) {
	data, err := app.ResolveIconSVG("browser")
	if err != nil {
		t.Fatalf("ResolveIconSVG(browser): %v", err)
	}
	svg := string(data)
	if !strings.Contains(svg, `<circle cx="0" cy="0" r="8.3" fill="none" stroke="white"`) {
		t.Errorf("browser icon has no white circular rim: %s", svg)
	}
	if !strings.Contains(svg, `<circle cx="0" cy="0" r="10.5" fill="#48B5FF"/>`) {
		t.Errorf("browser icon lost its blue disc: %s", svg)
	}
}

// TestColourIconsKeepTheirPalette proves the restyle reached only the operation
// glyphs: the remaining icons keep their full-colour Jelly drawing.
func TestColourIconsKeepTheirPalette(t *testing.T) {
	cases := map[string]string{
		"bell":   "#FFC544",
		"search": "#977AFF",
		"kanban": "#FFC544",
		"folder": "#FFC544",
		"close":  "#FF4769",
		"check":  "#22CA91",
	}
	for key, ink := range cases {
		key, ink := key, ink
		t.Run(key, func(t *testing.T) {
			data, err := app.ResolveIconSVG(key)
			if err != nil {
				t.Fatalf("ResolveIconSVG(%q): %v", key, err)
			}
			if !strings.Contains(string(data), ink) {
				t.Errorf("icon %q lost its %s drawing: %s", key, ink, data)
			}
		})
	}
}

// actionIconLooks measures one disc button in a rendered frame: how many pixels
// belong to the coloured disc, and how many pixels inside that disc the white
// strokes lightened.
func actionIconLooks(picture *image.RGBA, area ui.Rect) (disc, strokes int) {
	left, top := int(area.X), int(area.Y)
	right, bottom := int(area.X+area.W), int(area.Y+area.H)
	minX, minY, maxX, maxY := right, bottom, left, top
	for y := top; y < bottom; y++ {
		for x := left; x < right; x++ {
			if !companionNearHex(picture.RGBAAt(x, y), actionIconDisc, 60) {
				continue
			}
			disc++
			if x < minX {
				minX = x
			}
			if x > maxX {
				maxX = x
			}
			if y < minY {
				minY = y
			}
			if y > maxY {
				maxY = y
			}
		}
	}
	if disc == 0 {
		return 0, 0
	}
	// The strokes live inside the disc, so the count stays a margin in from the
	// disc edge where the ground around it could bleed in.
	inset := (maxX - minX) / 6
	for y := minY + inset; y <= maxY-inset; y++ {
		for x := minX + inset; x <= maxX-inset; x++ {
			pixel := picture.RGBAAt(x, y)
			if pixel.R >= 190 && pixel.G >= 190 && pixel.B >= 190 {
				strokes++
			}
		}
	}
	return disc, strokes
}

// TestActionIconsRenderOnBothThemes renders the buttons that show the operation
// glyphs in the dark and in the light theme and counts what they paint: a
// coloured disc, and white strokes inside it that keep their contrast instead of
// dissolving into the light ground.
func TestActionIconsRenderOnBothThemes(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	host.finish()
	// Both history buttons carry a glyph only while the page has a step in
	// their direction, so the frame gives them one.
	view := host.view()
	view.canBack, view.canForward = true, true
	syncBrowserHistory(model)
	for _, tc := range []struct {
		themeID string
		dark    bool
	}{
		{theme.PresetMidnightPlumDarkID, true},
		{theme.PresetDaylightHoneycombID, false},
	} {
		tc := tc
		t.Run(tc.themeID, func(t *testing.T) {
			model.act(func() error { _, err := model.Shell().SelectTheme(tc.themeID); return err })
			tt.SetDark(tc.dark)
			tt.Frame()
			picture := tt.Image()
			for _, name := range []string{"Open a surface", "Back", "Forward"} {
				area := box(t, tt, name)
				disc, strokes := actionIconLooks(picture, area)
				if disc == 0 {
					t.Errorf("%q paints no coloured disc behind its glyph", name)
					continue
				}
				if strokes == 0 {
					t.Errorf("%q paints no white line strokes on its disc", name)
					continue
				}
				if inner := (int(area.W) * 2 / 3) * (int(area.H) * 2 / 3); strokes > inner/2 {
					t.Errorf("%q paints %d light pixels of %d inside the button: the glyph is a blob rather than a line", name, strokes, inner)
				}
			}
		})
	}
}

// TestActionIconButtonsKeepTheirHitAreaAndLabel proves the disc buttons that
// carry the restyled glyphs keep the hit area and the accessible name they had,
// so neither the tap target nor the announcement changed.
func TestActionIconButtonsKeepTheirHitAreaAndLabel(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	host.finish()
	tt.Frame()
	for _, name := range []string{"Open a surface", "Back", "Forward"} {
		name := name
		t.Run(name, func(t *testing.T) {
			if _, ok := tt.AccessByRole(ui.RoleButton, name); !ok {
				t.Fatalf("%q is no longer a labelled button (texts %q)", name, tt.Texts())
			}
			area := box(t, tt, name)
			if area.W != float32(iconButtonSize) || area.H != float32(iconButtonSize) {
				t.Errorf("%q hit area = %.0f x %.0f, want %d square", name, area.W, area.H, iconButtonSize)
			}
		})
	}
}
