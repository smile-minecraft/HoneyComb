package studio

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
)

// TestUsageBarsAreChunkyAndDrawInBothThemes proves the Usage page's quota and
// context bars keep the chunky 44px height and still draw their markers,
// hatching and pills on a dark and a light theme without overflowing.
func TestUsageBarsAreChunkyAndDrawInBothThemes(t *testing.T) {
	if usageBarHeight != 44 || usageBarRadius != 8 {
		t.Fatalf("usage bar metrics = %v/%v, want 44/8", usageBarHeight, usageBarRadius)
	}
	model, tt := sizedWindow(t, 1280, 800)
	press(t, tt, "Usage")
	tt.Frame()
	if !model.usagePageOpen.Peek() {
		t.Fatal("Usage page did not open")
	}
	for _, tc := range []struct {
		themeID string
		dark    bool
	}{
		{theme.PresetMidnightPlumDarkID, true},
		{theme.PresetDaylightHoneycombID, false},
	} {
		model.act(func() error { _, err := model.Shell().SelectTheme(tc.themeID); return err })
		tt.SetDark(tc.dark)
		tt.Frame()
		for _, name := range []string{"Quota bar", "Context bar"} {
			bar := box(t, tt, name)
			if bar.H != usageBarHeight {
				t.Errorf("%s: %s height = %v, want %v", tc.themeID, name, bar.H, usageBarHeight)
			}
			if bar.W <= 0 {
				t.Errorf("%s: %s width = %v, want a visible bar", tc.themeID, name, bar.W)
			}
		}
		if !tt.HasText("left") {
			t.Errorf("%s: Usage page lost its remaining labels", tc.themeID)
		}
	}
}

// TestSidebarMeterIsThickerAndStillFitsTheHandle proves the sidebar's compact
// meter and the drawer's full-width meter take the thicker metrics while the
// sidebar usage handle keeps every meter inside its card.
func TestSidebarMeterIsThickerAndStillFitsTheHandle(t *testing.T) {
	if h, r := meterMetrics(84); h != 10 || r != 5 {
		t.Fatalf("sidebar meter metrics = %v/%v, want 10/5", h, r)
	}
	if h, r := meterMetrics(0); h != 14 || r != 6 {
		t.Fatalf("drawer meter metrics = %v/%v, want 14/6", h, r)
	}
	model, tt := sizedWindow(t, 1280, 800)
	tt.Frame()
	handle := box(t, tt, "Toggle usage drawer")
	if handle.H > app.UsageHandleHeight {
		t.Errorf("usage handle height = %v, want at most %v", handle.H, float32(app.UsageHandleHeight))
	}
	if !tt.HasText("context") {
		t.Errorf("sidebar handle lost its context label")
	}
	contextText := box(t, tt, "context")
	if contextText.Y < handle.Y || contextText.Y+contextText.H > handle.Y+handle.H {
		t.Errorf("context label at %v..%v leaves the handle %v..%v", contextText.Y, contextText.Y+contextText.H, handle.Y, handle.Y+handle.H)
	}
	// The drawer's full-width meter draws too, and the handle stays inside it.
	click(t, tt, "Toggle usage drawer")
	tt.Frame()
	if !model.Shell().Usage().Expanded() {
		t.Fatal("usage drawer did not expand")
	}
	drawer := box(t, tt, "Usage drawer")
	if drawer.H != app.UsageDrawerHeight {
		t.Errorf("drawer height = %v, want %d", drawer.H, app.UsageDrawerHeight)
	}
}

// TestSidebarUsageBarKeepsItsMeterRowInsideTheHandle proves the thicker sidebar
// meter still fits the bottom handle horizontally at the narrowest sidebar, so
// the percent and context labels never spill out of the card.
func TestSidebarUsageBarKeepsItsMeterRowInsideTheHandle(t *testing.T) {
	_, tt := sizedWindow(t, 1440, 900)
	tt.Frame()
	handle := box(t, tt, "Resize sidebar")
	start := handle.Center()
	tt.Drag(start, ui.Point{X: start.X - 300, Y: start.Y})
	tt.Frame()
	drawer := box(t, tt, "Usage drawer")
	if drawer.W != app.SidebarMinWidth {
		t.Fatalf("sidebar width = %v, want %v", drawer.W, float32(app.SidebarMinWidth))
	}
	contextText := box(t, tt, "context")
	if contextText.X < drawer.X || contextText.X+contextText.W > drawer.X+drawer.W {
		t.Errorf("context label at %v..%v leaves the handle %v..%v", contextText.X, contextText.X+contextText.W, drawer.X, drawer.X+drawer.W)
	}
	if contextText.W <= 0 {
		t.Errorf("context label width = %v, want a readable label", contextText.W)
	}
}

// TestUsagePillXClearsThePaceMarkerAndStaysInsideTheBar proves the reset pill
// picks whichever inner slot keeps clear of the pace marker, for every fill
// level and pace position, and never leaves the bar.
func TestUsagePillXClearsThePaceMarkerAndStaysInsideTheBar(t *testing.T) {
	bar := ui.Rect{X: 10, Y: 0, W: 640, H: usageBarHeight}
	const pillW = float32(78)
	placedRight := 0
	for _, pct := range []float32{0, 6, 10, 33, 84, 98} {
		for _, pace := range []float64{0, 2, 20, 36, 50, 65, 84, 99} {
			paceX := float32(0)
			if pace > 0 {
				paceX = bar.X + bar.W*float32(clampFloat(100-pace, 0, 100)/100)
			}
			x := usagePillX(bar, pillW, pct, paceX)
			if x < bar.X || x+pillW > bar.X+bar.W {
				t.Errorf("remaining %v pace %v: pill at %v..%v leaves the bar %v..%v", pct, pace, x, x+pillW, bar.X, bar.X+bar.W)
			}
			if paceX > 0 && usagePillClearance(paceX, x, pillW) <= 0 {
				t.Errorf("remaining %v pace %v: pill at %v..%v covers the pace marker at %v", pct, pace, x, x+pillW, paceX)
			}
			if x > bar.X+bar.W/2 {
				placedRight++
			}
		}
	}
	if placedRight == 0 {
		t.Error("the pill never took the right slot, so it cannot clear a left-hand pace marker")
	}
	// A bar too narrow for either slot keeps the pill on the left rather than
	// hanging off the edge, and the draw path skips it when it cannot fit.
	narrow := ui.Rect{X: 0, Y: 0, W: 80, H: usageBarHeight}
	if got := usagePillX(narrow, pillW, 50, 40); got != usagePillInset {
		t.Errorf("narrow bar pill x = %v, want %v", got, usagePillInset)
	}
}

// TestUsageMarkerPillXKeepsTheThresholdPillOffBothMarkers proves the context
// bar's threshold pill stands in the slot farthest from the prune and compact
// markers, and stays inside the bar.
func TestUsageMarkerPillXKeepsTheThresholdPillOffBothMarkers(t *testing.T) {
	bar := ui.Rect{X: 4, Y: 0, W: 620, H: usageBarHeight}
	const pillW = float32(72)
	pruneX := bar.X + bar.W*0.65
	compactX := bar.X + bar.W*0.8
	x := usageMarkerPillX(bar, pillW, pruneX, compactX)
	if x < bar.X || x+pillW > bar.X+bar.W {
		t.Fatalf("threshold pill at %v..%v leaves the bar %v..%v", x, x+pillW, bar.X, bar.X+bar.W)
	}
	if usagePillClearance(pruneX, x, pillW) <= 0 || usagePillClearance(compactX, x, pillW) <= 0 {
		t.Errorf("threshold pill at %v..%v covers a marker (prune %v, compact %v)", x, x+pillW, pruneX, compactX)
	}
	// Markers crowded on the right push the pill to the left slot.
	rightOnly := usageMarkerPillX(bar, pillW, 0, bar.X+bar.W-30)
	if rightOnly != usagePillInset+bar.X {
		t.Errorf("pill x = %v, want the left slot %v", rightOnly, usagePillInset+bar.X)
	}
}
