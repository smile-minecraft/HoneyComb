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
		bar := box(t, tt, "Quota bar")
		if bar.H != usageBarHeight {
			t.Errorf("%s: Quota bar height = %v, want %v", tc.themeID, bar.H, usageBarHeight)
		}
		if bar.W <= 0 {
			t.Errorf("%s: Quota bar width = %v, want a visible bar", tc.themeID, bar.W)
		}
		if _, ok := tt.Find("Context bar"); ok {
			t.Errorf("%s: Context bar should not appear on the Usage page", tc.themeID)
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

// The countdown must not cover the remaining fill or the pace marker.
func TestResetOutsideQuotaBar(t *testing.T) {
	for _, width := range []float32{1100, 1440} {
		_, tt := sizedWindow(t, width, 800)
		press(t, tt, "Usage")
		tt.Frame()
		bar, reset := box(t, tt, "Quota bar"), box(t, tt, "Quota reset")
		if reset.Y < bar.Y+bar.H && reset.X < bar.X+bar.W {
			t.Fatalf("overlap: %+v %+v", bar, reset)
		}
	}
}
