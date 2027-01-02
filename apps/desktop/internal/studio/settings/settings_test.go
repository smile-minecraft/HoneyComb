package settings

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/uikit"
)

func TestCatalogNormalizationAndSearch(t *testing.T) {
	if got := NormalizeTab(TabFonts); got != TabAppearance {
		t.Fatalf("NormalizeTab(fonts) = %q, want %q", got, TabAppearance)
	}
	if got := NormalizeTab(TabSubscriptions); got != TabModels {
		t.Fatalf("NormalizeTab(subscriptions) = %q, want %q", got, TabModels)
	}
	if got := PageTitle(TabCapabilities); got != "MCP" {
		t.Fatalf("PageTitle(capabilities) = %q, want MCP", got)
	}
	if got := ActiveSection(TabAppearance, ""); got != "Colour theme" {
		t.Fatalf("ActiveSection(appearance, empty) = %q, want Colour theme", got)
	}
	hits := MatchDestinations("zoom", nil)
	if len(hits) != 1 || hits[0].Page != TabAppearance || hits[0].Label != "Interface zoom" {
		t.Fatalf("MatchDestinations(zoom) = %+v, want Appearance / Interface zoom", hits)
	}
}

func TestParseStepperValue(t *testing.T) {
	if v, ok := ParseStepperValue("14", 10, 24); !ok || v != 14 {
		t.Fatalf("ParseStepperValue(14) = (%d, %v), want (14, true)", v, ok)
	}
	for _, bad := range []string{"", "+14", "9", "25", "abc"} {
		if _, ok := ParseStepperValue(bad, 10, 24); ok {
			t.Errorf("ParseStepperValue(%q) unexpectedly accepted", bad)
		}
	}
}

func TestNumberStepperAndSectionTabsInteractive(t *testing.T) {
	th := uikit.Theme{}
	size := ui.NewSignal(14)
	field := ui.NewSignal("14")
	page := ui.NewSignal(TabAppearance)
	section := ui.NewSignal("")

	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(12), s.Background(th.Token("bgCanvas"))).Children(func() {
			SectionTabs(
				th,
				page.Get,
				func(label string) bool { return ActiveSection(page.Get(), section.Get()) == label },
				section.Set,
				nil,
			)
			NumberStepper(th, Stepper{
				Field:   field,
				Label:   "Font size",
				Unit:    "pt",
				Smaller: func() string { return "Smaller font" },
				Larger:  func() string { return "Larger font" },
				Low:     10,
				High:    24,
				Value:   size.Get,
				Step:    func(dir int) { size.Set(size.Peek() + dir) },
				Commit:  size.Set,
			})
		})
	}, 640, 240)
	t.Cleanup(tt.Close)
	tt.Frame()

	if err := tt.Click("Settings section Typography"); err != nil {
		t.Fatalf("Click(Typography): %v", err)
	}
	if err := tt.Click("Larger font"); err != nil {
		t.Fatalf("Click(Larger font): %v", err)
	}
	tt.Frame()
	if got := section.Peek(); got != "Typography" {
		t.Fatalf("section = %q, want Typography", got)
	}
	if got := size.Peek(); got != 15 {
		t.Fatalf("size = %d, want 15", got)
	}
	if img := tt.Image(); img == nil || img.Bounds().Empty() {
		t.Fatal("rendered image is empty")
	}
}
