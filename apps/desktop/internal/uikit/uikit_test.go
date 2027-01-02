package uikit

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestUIKitComponentsRenderAndRespond(t *testing.T) {
	activeTab := ui.NewSignal("Board")
	clicks := 0
	theme := Theme{}

	tt := ui.NewTester(func() {
		ui.Column().Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(10),
			s.Background(theme.Token("bgCanvas")),
		).Children(func() {
			SectionHeading(theme, func() string { return "Workspace" })
			SectionHint(theme, func() string { return "Reusable primitives" })
			SectionGroup("Actions", func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					PrimaryButton(theme, "Launch", nil, func() { clicks++ })
					PillButton(theme, "Filter", nil, func() bool { return clicks > 0 }, func() { clicks++ })
					Badge(theme, "3", false, "signalRed")
					Badge(theme, "", true, "accentHoney")
				})
			})
			TabRow().Style(s.Gap(6), s.Padding(4), s.Radius(CornerPill), PillTrack(theme)).Children(func() {
				SegmentTab(theme, "Board", func() bool { return activeTab.Get() == "Board" }, func() { activeTab.Set("Board") })
				SegmentTab(theme, "Map", func() bool { return activeTab.Get() == "Map" }, func() { activeTab.Set("Map") })
			})
			TabRow().Style(s.Gap(6)).Children(func() {
				Tab(theme, "Overview", func() bool { return activeTab.Get() == "Overview" }, func() { activeTab.Set("Overview") })
			})
		})
	}, 480, 320)
	t.Cleanup(tt.Close)
	tt.Frame()

	for _, want := range []string{"Workspace", "Reusable primitives", "Launch", "Filter", "Board", "Map", "Overview", "3"} {
		if !tt.HasText(want) {
			t.Fatalf("missing rendered text %q in %v", want, tt.Texts())
		}
	}
	if err := tt.Click("Launch"); err != nil {
		t.Fatalf("Click(Launch): %v", err)
	}
	if err := tt.Click("Map"); err != nil {
		t.Fatalf("Click(Map): %v", err)
	}
	tt.Frame()
	if clicks != 1 {
		t.Fatalf("clicks = %d, want 1", clicks)
	}
	if got := activeTab.Peek(); got != "Map" {
		t.Fatalf("activeTab = %q, want Map", got)
	}
	img := tt.Image()
	if img == nil || img.Bounds().Empty() {
		t.Fatal("rendered image is empty")
	}
}

func TestUIKitSurfaceHelpersSupportLightAndDarkThemes(t *testing.T) {
	dark := DefaultDarkColors()
	light := dark
	light.Dark = false

	for _, tc := range []struct {
		name   string
		colors Colors
	}{
		{name: "dark", colors: dark},
		{name: "light", colors: light},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := Theme{Colors: func() Colors { return tc.colors }}
			if border := SoftBorder(th)(); !border.IsSet() {
				t.Fatal("SoftBorder returned unset color")
			}
			if fill := th.ChipFill("accentHoney")(); !fill.IsSet() {
				t.Fatal("ChipFill returned unset color")
			}
			tt := ui.NewTester(func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(8), PillTrack(th), PanelEnter()).Children(func() {
					ui.Box().Style(s.Height(24), CardShadow(th), ButtonMotion())
					ui.Box().Style(s.Height(24), PanelShadow(th), DiscMotion())
					ui.Box().Style(s.Height(24), ChipShadow(th), RowMotion())
				})
			}, 240, 160)
			t.Cleanup(tt.Close)
			tt.Frame()
			if img := tt.Image(); img == nil || img.Bounds().Empty() {
				t.Fatal("surface helper preview rendered empty image")
			}
		})
	}
}
