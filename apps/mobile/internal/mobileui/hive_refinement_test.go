package mobileui

import (
	"fmt"
	"math"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestAmbientRingMeetsTheRoomsEdgeForEdge checks that the ambient honeycomb of
// empty neighbour rooms shares the projection, the scale and the radius of the
// rooms it surrounds, so the backdrop meets the plan edge for edge instead of
// drifting into a wallpaper of its own.
func TestAmbientRingMeetsTheRoomsEdgeForEdge(t *testing.T) {
	h := newHarness(t)
	h.apply(app.KindPlanHexMapUpdated, testPlanSnapshot())
	layout := h.ctl.Hive().Layout()
	if len(layout.Tiles) == 0 {
		t.Fatal("the plan has no tiles")
	}
	occupied := make(map[protocol.AxialCoord]bool, len(layout.Tiles))
	for _, tile := range layout.Tiles {
		occupied[tile.Coord] = true
	}
	ambient := ambientRingTiles(layout.Tiles, hiveAmbientDepth)
	if len(ambient) == 0 {
		t.Fatal("the ambient ring is empty")
	}
	depths := map[int]int{}
	ring := make(map[protocol.AxialCoord]int, len(ambient))
	for _, cell := range ambient {
		if occupied[cell.coord] {
			t.Fatalf("ambient ring paints the occupied cell %+v", cell.coord)
		}
		if cell.depth < 1 || cell.depth > hiveAmbientDepth {
			t.Fatalf("ambient cell %+v has depth %d", cell.coord, cell.depth)
		}
		depths[cell.depth]++
		ring[cell.coord] = cell.depth
	}
	if depths[1] == 0 || depths[2] == 0 {
		t.Fatalf("ambient ring depths = %v, want both rings", depths)
	}
	h.tt.Resize(768, 1024)
	h.selectTab(app.TabHive)
	canvas, ok := h.tt.Find("Hive map")
	if !ok {
		t.Fatal("no hive map")
	}
	scale, origin := hiveMapFit(canvas, layout)
	pitch := float32(math.Sqrt(3)*layout.Size) * scale
	for _, tile := range layout.Tiles {
		cx := origin.X + float32(tile.Center.X)*scale
		cy := origin.Y + float32(tile.Center.Y)*scale
		for _, neighbor := range ambientNeighbors(tile.Coord) {
			if occupied[neighbor] {
				continue
			}
			if ring[neighbor] != 1 {
				t.Fatalf("empty neighbour %+v of %+v is not in the first ring", neighbor, tile.Coord)
			}
			nx, ny := ambientCenter(layout, neighbor, scale, origin)
			gap := math.Hypot(float64(nx-cx), float64(ny-cy))
			if math.Abs(gap-float64(pitch)) > 0.01 {
				t.Errorf("ambient cell %+v sits %.4f from %+v, want the tile pitch %.4f", neighbor, gap, tile.Coord, pitch)
			}
		}
	}
}

// TestRoomDecorFollowsTheActiveLens checks the four lenses of the desktop
// Studio: the risk lens grades every room, the token cost lens reads the burn
// of a running room and the critical path lens shouts only for a blocked one.
func TestRoomDecorFollowsTheActiveLens(t *testing.T) {
	h := newHarness(t)
	h.apply(app.KindPlanHexMapUpdated, testPlanSnapshot())
	pal := h.model.pal.Get()
	layout := h.ctl.Hive().Layout()
	tiles := make(map[string]app.HexTileView, len(layout.Tiles))
	for _, tile := range layout.Tiles {
		tiles[tile.WorkID] = tile
	}
	running := tiles["task-api"]
	if running.Bee == nil {
		t.Fatal("the running task has no bee")
	}
	bee := *running.Bee

	status := roomDecorFor(pal, running, bee, 2, hiveLensStatus)
	if status.right != "62%" || !status.hasGauge {
		t.Errorf("status lens of a running room = %+v, want its 62%% gauge", status)
	}
	risk := roomDecorFor(pal, running, bee, 2, hiveLensRisk)
	if risk.right != "MED" || !risk.hasGauge || risk.gauge != .60 {
		t.Errorf("risk lens of an in progress room = %+v, want MED at 60%%", risk)
	}
	blocked := tiles["task-docs"]
	if got := roomDecorFor(pal, blocked, app.BeeCard{}, 4, hiveLensRisk); got.right != "HIGH" || !got.urgent {
		t.Errorf("risk lens of a blocked room = %+v, want HIGH", got)
	}
	if got := roomDecorFor(pal, blocked, app.BeeCard{}, 4, hiveLensCriticalPath); got.right != "BLOCKED" || got.gauge != 1 {
		t.Errorf("critical path lens of a blocked room = %+v, want a full BLOCKED gauge", got)
	}
	if got := roomDecorFor(pal, running, bee, 2, hiveLensCriticalPath); got.right != "--" || got.hasGauge {
		t.Errorf("critical path lens of a healthy room = %+v, want a quiet room", got)
	}
	token := roomDecorFor(pal, running, bee, 2, hiveLensTokenCost)
	if token.right != "62%" || !token.hasGauge {
		t.Errorf("token cost lens of a running room = %+v, want its burn gauge", token)
	}
	if got := roomDecorFor(pal, tiles["task-root"], app.BeeCard{}, 1, hiveLensTokenCost); got.right != "--" || got.hasGauge {
		t.Errorf("token cost lens of an idle room = %+v, want a quiet room", got)
	}
}

// TestHexMapOffersEveryLensOnPhoneAndTablet keeps all four lenses of the
// desktop Studio on both form factors: the phone floats the short names under
// the plan title and the tablet puts the full segmented control in its stage
// header.
func TestHexMapOffersEveryLensOnPhoneAndTablet(t *testing.T) {
	for _, size := range []ui.Size{{Width: phoneWidth, Height: phoneHeight}, {Width: 768, Height: 1024}} {
		t.Run(fmt.Sprintf("%gx%g", size.Width, size.Height), func(t *testing.T) {
			h := newHarness(t)
			h.tt.Resize(size.Width, size.Height)
			h.apply(app.KindPlanHexMapUpdated, testPlanSnapshot())
			h.selectTab(app.TabHive)
			if _, ok := h.tt.Find("Hex map lens"); !ok {
				t.Fatal("the hex map has no lens switcher")
			}
			for _, lens := range hiveLensValues() {
				node, ok := h.tt.AccessByRole(ui.RoleTab, "Hex map lens "+lens.label())
				if !ok {
					t.Fatalf("lens switcher is missing %s", lens.label())
				}
				h.tt.ClickAt(ui.Point{X: node.Bounds.X + node.Bounds.W/2, Y: node.Bounds.Y + node.Bounds.H/2})
				h.tt.Frame()
				if got := h.model.hiveLens.Get(); got != lens {
					t.Fatalf("tapping %s selected lens %v", lens.label(), got)
				}
			}
		})
	}
}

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
// stage the device offers, that the map sits centred on it and that a tap
// lands on the room it touches on every width.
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
		scale, origin := hiveMapFit(r, layout)
		if scale <= 1 {
			t.Fatalf("width %g: map scale %.2f did not grow past the projected size", width, scale)
		}
		// The projection is centred on the canvas, so the room cluster keeps
		// the same room on both sides.
		left := origin.X - r.X
		right := r.X + r.W - (origin.X + float32(layout.Width)*scale)
		if math.Abs(float64(left-right)) > 1 {
			t.Fatalf("width %g: map is not centred: %.1f left, %.1f right", width, left, right)
		}
		for _, tile := range layout.Tiles {
			h.tt.ClickAt(hiveRoomPoint(layout, tile.WorkID, scale, origin))
			h.tt.Frame()
			if tile.Bee == nil {
				if _, ok := h.ctl.Hive().Selected(); ok {
					t.Fatalf("width %g: idle room %s selected a bee", width, tile.WorkID)
				}
				if got := h.model.hiveSelectedWork.Peek(); got != tile.WorkID {
					t.Fatalf("width %g: idle room %s opened %q", width, tile.WorkID, got)
				}
			} else if bee, ok := h.ctl.Hive().Selected(); !ok || bee.RunID != tile.Bee.RunID {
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
			// The phone keeps the whole stage for the map, so the task list
			// lives in the tablet sidebar only.
			_, listed := h.tt.Find("Task Companion API")
			if listed != (size.width >= tabletBreakpoint) {
				t.Fatalf("%s theme at %g: task list shown = %t", theme.name, size.width, listed)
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

// TestPhoneHiveFillsTheStageAndOpensTheInfoBar checks the phone Hive tab: the
// map takes the whole stage between the header and the tab bar with no task
// list under it, and a tap on a running room or on an idle one raises the
// compact info bar from the bottom, which a tap on the blank canvas closes.
func TestPhoneHiveFillsTheStageAndOpensTheInfoBar(t *testing.T) {
	h := newHarness(t)
	h.apply(app.KindPlanHexMapUpdated, testPlanSnapshot())
	h.selectTab(app.TabHive)

	canvas, ok := h.tt.Find("Hive map")
	if !ok {
		t.Fatalf("hive map missing; texts %q", h.tt.Texts())
	}
	if want := float32(phoneHeight - headerHeight - tabBarHeight); canvas.H < want-1 {
		t.Fatalf("hive map %.0f tall, want the whole %.0f stage", canvas.H, want)
	}
	h.wantNoText("Tasks")

	layout := h.ctl.Hive().Layout()
	scale, origin := hiveMapFit(canvas, layout)

	// A running room opens its card from the bottom of the stage.
	h.tt.ClickAt(hiveRoomPoint(layout, "task-api", scale, origin))
	h.tt.Frame()
	card, ok := h.tt.Find("Bee card")
	if !ok {
		t.Fatalf("no info bar after tapping a running room; texts %q", h.tt.Texts())
	}
	if card.Y+card.H < phoneHeight-80 || card.H > 160 {
		t.Fatalf("info bar %v is not a compact bar at the bottom of the phone", card)
	}
	h.wantText("Bee run-api")

	// A tap on the bar itself leaves the room open.
	h.tt.ClickAt(ui.Point{X: card.X + 8, Y: card.Y + card.H/2})
	h.tt.Frame()
	if _, ok := h.ctl.Hive().Selected(); !ok {
		t.Fatal("a tap on the info bar closed it")
	}

	// An idle room opens the same bar for its task.
	h.tt.ClickAt(hiveRoomPoint(layout, "task-docs", scale, origin))
	h.tt.Frame()
	if _, ok := h.ctl.Hive().Selected(); ok {
		t.Fatal("an idle room selected a bee")
	}
	if got := h.model.hiveSelectedWork.Peek(); got != "task-docs" {
		t.Fatalf("idle room opened %q, want task-docs", got)
	}
	if _, ok := h.tt.Find("Bee card"); !ok {
		t.Fatalf("no info bar after tapping an idle room; texts %q", h.tt.Texts())
	}
	h.wantText("blocked")

	// A tap on the blank canvas closes it again.
	h.tt.ClickAt(ui.Point{X: canvas.X + 8, Y: canvas.Y + 8})
	h.tt.Frame()
	if got := h.model.hiveSelectedWork.Peek(); got != "" {
		t.Fatalf("blank canvas left %q open", got)
	}
	if _, ok := h.tt.Find("Bee card"); ok {
		t.Fatal("blank canvas left the info bar open")
	}
	h.wantText(hiveHintText)
}

// TestPhoneHiveIdleHintRidesWithThePlanTitle keeps the idle guidance out of
// the bottom of the phone stage: with no room open the hint sits with the
// floating plan title at the top, and the bottom of the map still answers a
// tap on the room nearest it.
func TestPhoneHiveIdleHintRidesWithThePlanTitle(t *testing.T) {
	h := newHarness(t)
	h.apply(app.KindPlanHexMapUpdated, testPlanSnapshot())
	h.selectTab(app.TabHive)

	canvas, ok := h.tt.Find("Hive map")
	if !ok {
		t.Fatalf("hive map missing; texts %q", h.tt.Texts())
	}
	hint, ok := h.tt.Find(hiveHintText)
	if !ok {
		t.Fatalf("the idle hint is not on the stage; texts %q", h.tt.Texts())
	}
	if hint.Y+hint.H > canvas.Y+canvas.H/2 {
		t.Fatalf("idle hint %v sits in the lower half of the map %v", hint, canvas)
	}

	layout := h.ctl.Hive().Layout()
	scale, origin := hiveMapFit(canvas, layout)
	lowest, lowestY := "", float32(-1)
	for _, tile := range layout.Tiles {
		if y := origin.Y + float32(tile.Center.Y)*scale; y > lowestY {
			lowest, lowestY = tile.WorkID, y
		}
	}
	if lowest == "" || lowestY < canvas.Y+canvas.H/2 {
		t.Fatalf("no room sits in the lower half of the stage; lowest %q at %.0f", lowest, lowestY)
	}
	h.tt.ClickAt(hiveRoomPoint(layout, lowest, scale, origin))
	h.tt.Frame()
	if _, ok := h.tt.Find("Bee card"); !ok {
		t.Fatalf("a tap on the lowest room %q opened no card; texts %q", lowest, h.tt.Texts())
	}
}

// TestTabletHiveWearsTheDesktopStage checks the tablet Hive tab against the
// desktop Studio: a stage header over the map, the plan and its task list in
// the sidebar, and the detail popover floating over the bottom right of the
// stage.
func TestTabletHiveWearsTheDesktopStage(t *testing.T) {
	h := newHarness(t)
	h.tt.Resize(1024, 768)
	h.apply(app.KindPlanHexMapUpdated, testPlanSnapshot())
	h.apply(app.KindUsageUpdated, testUsageSnapshot())
	h.selectTab(app.TabHive)

	header, ok := h.tt.Find("Stage header")
	if !ok {
		t.Fatalf("tablet hive has no stage header; texts %q", h.tt.Texts())
	}
	if header.H != stageHeaderHeight {
		t.Fatalf("stage header %.0f tall, want %d", header.H, stageHeaderHeight)
	}
	h.wantText("Hex Map")
	h.wantText("Companion rollout")
	h.wantText("5 tasks")
	h.wantText("1 blocked")

	sidebar, ok := h.tt.Find("Sidebar")
	if !ok || sidebar.W != sidebarWidth {
		t.Fatalf("tablet hive sidebar %v, want %d wide", sidebar, sidebarWidth)
	}
	h.wantText("60% context")

	canvas, ok := h.tt.Find("Hive map")
	if !ok {
		t.Fatalf("tablet hive map missing; texts %q", h.tt.Texts())
	}
	if canvas.Y < header.Y+header.H-1 {
		t.Fatalf("hive map %v overlaps the stage header %v", canvas, header)
	}

	h.click("Task Companion API")
	card, ok := h.tt.Find("Bee card")
	if !ok {
		t.Fatalf("no detail popover; texts %q", h.tt.Texts())
	}
	if card.W != hivePopoverWidth || card.X+card.W > canvas.X+canvas.W+1 || card.Y+card.H > canvas.Y+canvas.H+1 {
		t.Fatalf("popover %v does not sit inside the stage %v", card, canvas)
	}
	h.wantText("Bee run-api")
	h.wantText("claude-opus-4-6")
	h.wantText("62% context")
	h.wantText("feat/task-api")
	h.wantText("https://github.com/example/repo/pull/7")

	h.click("Close bee card")
	if _, ok := h.tt.Find("Bee card"); ok {
		t.Fatal("closing the popover left it on screen")
	}
}

// statusColourDistance is the squared RGB distance between two colours.
func statusColourDistance(a, b s.Color) int {
	dr := int(a.R) - int(b.R)
	dg := int(a.G) - int(b.G)
	db := int(a.B) - int(b.B)
	return dr*dr + dg*dg + db*db
}

// TestTaskStatusColoursAgreeAcrossListRoomAndCard checks that one task wears
// one semantic colour everywhere it appears: the dot of the tablet task list,
// the rim of its hive room and the status dot of its card. Honey means work in
// flight, blue means review, red means blocked, emerald means done and a
// neutral border means open.
func TestTaskStatusColoursAgreeAcrossListRoomAndCard(t *testing.T) {
	h := newHarness(t)
	h.apply(app.KindPlanHexMapUpdated, testPlanSnapshot())
	pal := h.model.pal.Get()
	layout := h.ctl.Hive().Layout()
	tiles := make(map[string]app.HexTileView, len(layout.Tiles))
	for _, tile := range layout.Tiles {
		tiles[tile.WorkID] = tile
	}
	want := map[string]app.Token{
		"task-root":    app.TokenBorderDefault,
		"task-api":     app.TokenAccentHoney,
		"task-ui":      app.TokenStatusReview,
		"task-docs":    app.TokenSignalRed,
		"task-release": app.TokenStatusSuccess,
	}
	surface := pal.Color(app.TokenBgSurface)
	for workID, token := range want {
		tile := tiles[workID]
		if tile.Border != token {
			t.Errorf("%s list dot = %q, want %q", workID, tile.Border, token)
		}
		// The room tint is the state colour itself; an open room reads neutral.
		wantTint := pal.Color(token)
		if tile.State == protocol.HexTileOpen {
			wantTint = pal.Color(app.TokenTextMuted)
		}
		if got := roomStateTint(pal, tile); got != wantTint {
			t.Errorf("%s room tint = %v, want %v", workID, got, wantTint)
		}
		// A bee working the task carries the colour of the task it works on.
		bee := app.BeeCard{}
		if tile.Bee != nil {
			bee = *tile.Bee
			if bee.StatusToken != tile.Border {
				t.Errorf("%s bee status dot = %q, want the task colour %q", workID, bee.StatusToken, tile.Border)
			}
		}
		// The room rim leans towards its own state colour rather than the bare
		// surface, so the room reads as the same colour as the list dot.
		decor := roomDecorFor(pal, tile, bee, 1, hiveLensStatus)
		own := statusColourDistance(decor.rim, wantTint)
		if own >= statusColourDistance(surface, wantTint) {
			t.Errorf("%s room rim %v does not lean towards its state colour %v", workID, decor.rim, wantTint)
		}
	}
}
