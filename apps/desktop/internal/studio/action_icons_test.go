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
var actionIconKeys = []string{"plus", "minus", "multiply", "divide", "arrow-left", "arrow-right", "reload", "external-link"}

func TestActionIconKeysResolve(t *testing.T) {
	for _, key := range actionIconKeys {
		if iconSVG(key) == nil || themedIcon(key, "#282633") == nil {
			t.Errorf("missing icon %s", key)
		}
	}
}

// TestBrowserIconCarriesAWhiteRim proves the browser badge keeps its blue globe
// and gains a white circular rim.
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

// Count high-contrast neutral strokes and reject blue backgrounds.
func actionIconLooks(picture *image.RGBA, area ui.Rect, dark bool) (blue, ink int) {
	for y := int(area.Y) + 4; y < int(area.Y+area.H)-4; y++ {
		for x := int(area.X) + 4; x < int(area.X+area.W)-4; x++ {
			c := picture.RGBAAt(x, y)
			if int(c.B)-int(c.R) > 75 {
				blue++
			}
			if (dark && c.R > 190 && c.G > 190 && c.B > 190) || (!dark && c.R < 100 && c.G < 100 && c.B < 110) {
				ink++
			}
		}
	}
	return
}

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
			for _, name := range []string{"Open a surface", "Back", "Forward", "Reload", "Open in system browser"} {
				area := box(t, tt, name)
				blue, strokes := actionIconLooks(picture, area, tc.dark)
				if blue != 0 || strokes < 4 {
					t.Errorf("%s: %d blue pixels, %d contrasting stroke pixels", name, blue, strokes)
				}
				if inner := (int(area.W) * 2 / 3) * (int(area.H) * 2 / 3); strokes > inner/2 {
					t.Errorf("%q paints %d light pixels of %d inside the button: the glyph is a blob rather than a line", name, strokes, inner)
				}
			}
		})
	}
}

// TestActionIconButtonsKeepTheirHitAreaAndLabel proves the buttons that
// carry the restyled glyphs keep the hit area and the accessible name they had,
// so neither the tap target nor the announcement changed.
func TestActionIconButtonsKeepTheirHitAreaAndLabel(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	host.finish()
	tt.Frame()
	for _, name := range []string{"Open a surface", "Back", "Forward", "Reload", "Open in system browser"} {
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
