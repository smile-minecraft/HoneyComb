package mobileui

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestRoomGlyphsResolveEveryCharacterFamily keeps the eight character keys of
// the desktop Studio resolvable on the companion.
func TestRoomGlyphsResolveEveryCharacterFamily(t *testing.T) {
	for _, key := range []string{"default", "claude", "openai", "deepseek", "gemini", "glm", "kimi", "qwen"} {
		if roomGlyph(app.BeeCard{Model: key}) == nil {
			t.Fatalf("roomGlyph(%q) = nil", key)
		}
		if got := mascotKind(app.BeeCard{Model: key}); got != key {
			t.Fatalf("mascotKind(%q) = %q", key, got)
		}
	}
	if roomGlyph(app.BeeCard{}) == nil {
		t.Fatal("roomGlyph of an unknown model = nil")
	}
}

// TestMascotDisplayNamesMatchDesktop checks the lower-left bevel nameplates.
func TestMascotDisplayNamesMatchDesktop(t *testing.T) {
	want := map[string]string{
		"claude":   "Claude",
		"openai":   "GPT",
		"gemini":   "Gemini",
		"deepseek": "DeepSeek",
		"qwen":     "Qwen",
		"glm":      "GLM",
		"kimi":     "Kimi",
		"default":  "Agent",
	}
	for kind, name := range want {
		if got := mascotDisplayName(kind); got != name {
			t.Errorf("mascotDisplayName(%q) = %q, want %q", kind, got, name)
		}
	}
	if got := mascotKind(app.BeeCard{Model: "claude-opus-4-6"}); got != "claude" {
		t.Errorf("claude model kind = %q", got)
	}
	if got := mascotKind(app.BeeCard{Model: "gemini-4-hydrogen"}); got != "gemini" {
		t.Errorf("gemini model kind = %q", got)
	}
	if got := mascotKind(app.BeeCard{Name: "Bee run-api", Role: protocol.RunRoleWorker}); got != "default" {
		t.Errorf("unknown model kind = %q", got)
	}
}

// TestBeeBudgetRatioReadsContextThenSteps checks the capacity gauge progress.
func TestBeeBudgetRatioReadsContextThenSteps(t *testing.T) {
	ratio, label, ok := beeBudgetRatio(app.BeeCard{ContextPercent: 62, Steps: 18, MaxSteps: 30})
	if !ok || label != "62%" || math.Abs(float64(ratio)-0.62) > 1e-6 {
		t.Fatalf("context budget = %v %q %t", ratio, label, ok)
	}
	ratio, label, ok = beeBudgetRatio(app.BeeCard{Steps: 12, MaxSteps: 40})
	if !ok || label != "12/40" || math.Abs(float64(ratio)-0.30) > 1e-6 {
		t.Fatalf("step budget = %v %q %t", ratio, label, ok)
	}
	if _, label, ok = beeBudgetRatio(app.BeeCard{ContextPercent: 140}); !ok || label != "100%" {
		t.Fatalf("over budget label = %q (%t)", label, ok)
	}
	if _, _, ok = beeBudgetRatio(app.BeeCard{}); ok {
		t.Fatal("a bee without telemetry reports a budget")
	}
}

// TestRoomGeometryMatchesDesktop checks the isometric room primitives.
func TestRoomGeometryMatchesDesktop(t *testing.T) {
	verts := hexVertices(100, 100, 40)
	if got := verts[0]; math.Abs(float64(got.x)-100) > 1e-4 || math.Abs(float64(got.y)-60) > 1e-4 {
		t.Fatalf("top vertex = %+v, want (100, 60)", got)
	}
	for i, pt := range verts {
		d := math.Hypot(float64(pt.x)-100, float64(pt.y)-100)
		if math.Abs(d-40) > 1e-3 {
			t.Fatalf("vertex %d sits %.3f from the center, want 40", i, d)
		}
	}
	mid := lerpHexPt(hexPt{0, 0}, hexPt{10, 20}, .5)
	if mid.x != 5 || mid.y != 10 {
		t.Fatalf("lerpHexPt = %+v, want (5, 10)", mid)
	}
	// The bevel projection places the label baseline on the lower cube face.
	mat := bevelProjection(100, 100, 50, -1)
	if math.Abs(float64(mat.X)-(100-0.8660254*25)) > 1e-3 || math.Abs(float64(mat.Y)-131) > 1e-3 {
		t.Fatalf("bevel projection origin = (%v, %v)", mat.X, mat.Y)
	}
	if mat.A != 0.8660254 || mat.B != 0.5 || mat.D != 1 {
		t.Fatalf("bevel projection matrix = %+v", mat)
	}
}

// TestHiveRoomsScaleAndSelectAcrossWidths checks that the 3D rooms fill the
// width the device offers and that a tap lands on the room it touches.
func TestHiveRoomsScaleAndSelectAcrossWidths(t *testing.T) {
	h := newHarness(t)
	h.apply(app.KindPlanHexMapUpdated, testPlanSnapshot())
	h.selectTab(app.TabHive)
	for _, width := range []float32{375, 390, 430, 768, 1024} {
		h.tt.Resize(width, 844)
		h.tt.Frame()
		r, ok := h.tt.Find("Hive map")
		if !ok {
			t.Fatalf("width %g: hive map missing; texts %q", width, h.tt.Texts())
		}
		layout := h.ctl.Hive().Layout()
		if r.W <= float32(layout.Width) {
			t.Fatalf("width %g: map %.0f did not scale past %.0f", width, r.W, layout.Width)
		}
		if width == 1024 && r.W <= float32(layout.Width)*1.5 {
			t.Fatalf("width %g: map %.0f did not use the tablet space", width, r.W)
		}
		for _, tile := range layout.Tiles {
			if tile.Bee == nil {
				continue
			}
			h.tt.ClickAt(ui.Point{
				X: r.X + r.W*float32(tile.Center.X/layout.Width),
				Y: r.Y + r.H*float32(tile.Center.Y/layout.Height),
			})
			h.tt.Frame()
			if bee, ok := h.ctl.Hive().Selected(); !ok || bee.RunID != tile.Bee.RunID {
				t.Fatalf("width %g missed %s: selected %+v (%t)", width, tile.WorkID, bee, ok)
			}
			h.click("Close bee card")
		}
	}
}

// TestHiveRoomsRenderInBothThemes paints the 3D rooms on a phone and a tablet
// in the dark and the daylight palette.
func TestHiveRoomsRenderInBothThemes(t *testing.T) {
	h := newHarness(t)
	h.apply(app.KindPlanHexMapUpdated, testPlanSnapshot())
	h.selectTab(app.TabHive)
	dark := NewPalette(h.ctl.Theme())
	light, err := app.NewTheme(DaylightPalette())
	if err != nil {
		t.Fatalf("NewTheme: %v", err)
	}
	for _, theme := range []struct {
		name  string
		apply func() error
	}{
		{"dark", func() error { return h.model.ApplyTheme(h.ctl.Theme()) }},
		{"light", func() error { return h.model.ApplyTheme(light) }},
	} {
		if err := theme.apply(); err != nil {
			t.Fatalf("%s theme: %v", theme.name, err)
		}
		for _, size := range []struct{ width, height float32 }{{phoneWidth, phoneHeight}, {1024, 1366}} {
			h.tt.Resize(size.width, size.height)
			h.tt.Frame()
			if _, ok := h.tt.Find("Hive map"); !ok {
				t.Fatalf("%s theme at %g: hive map missing", theme.name, size.width)
			}
			if _, ok := h.tt.Find("Task Companion API"); !ok {
				t.Fatalf("%s theme at %g: task list missing", theme.name, size.width)
			}
		}
	}
	// The character tint follows the active palette, so a theme switch repaints
	// every room without re-parsing an illustration.
	daylight := NewPalette(light)
	if dark.Color(app.TokenBgSurface) == daylight.Color(app.TokenBgSurface) {
		t.Fatal("the two palettes share a surface colour")
	}
	if mascotTint(dark, "claude") == mascotTint(daylight, "claude") {
		t.Fatal("the claude room tint ignores the palette")
	}
}
