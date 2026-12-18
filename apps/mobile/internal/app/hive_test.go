package app

import (
	"math"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// layoutEpsilon is the tolerance used for projected geometry comparisons.
const layoutEpsilon = 1e-6

// assertClose fails the test when got and want differ by more than epsilon.
func assertClose(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-6 {
		t.Errorf("%s = %f, want %f", name, got, want)
	}
}

// findTile returns the projected tile of one work id.
func findTile(t *testing.T, layout HiveLayout, workID string) HexTileView {
	t.Helper()
	for _, tile := range layout.Tiles {
		if tile.WorkID == workID {
			return tile
		}
	}
	t.Fatalf("layout has no tile for %q", workID)
	return HexTileView{}
}

func TestHiveLayoutProjectsUprightTightHexes(t *testing.T) {
	state := NewHiveState()
	if got := len(state.Layout().Tiles); got != 0 {
		t.Fatalf("fresh layout projects %d tiles, want 0", got)
	}
	if err := state.ApplySnapshot(testPlanSnapshot()); err != nil {
		t.Fatalf("ApplySnapshot: %v", err)
	}
	layout := state.Layout()
	if layout.Size != HexSize {
		t.Fatalf("Size = %f, want %f", layout.Size, HexSize)
	}
	tileWidth := math.Sqrt(3) * HexSize
	rowPitch := 1.5 * HexSize

	// The map is ordered by row and then by column so painting is stable.
	wantOrder := []string{"task-root", "task-api", "task-docs", "task-ui", "task-release"}
	if len(layout.Tiles) != len(wantOrder) {
		t.Fatalf("tiles = %d, want %d", len(layout.Tiles), len(wantOrder))
	}
	for i, wantID := range wantOrder {
		if layout.Tiles[i].WorkID != wantID {
			t.Fatalf("tiles[%d] = %q, want %q", i, layout.Tiles[i].WorkID, wantID)
		}
	}

	// Axial centers are normalized so the map starts at the coordinate origin.
	for _, tile := range layout.Tiles {
		wantX := tileWidth * (float64(tile.Coord.Q) + float64(tile.Coord.R)/2 + 1)
		wantY := HexSize * (1 + 1.5*float64(tile.Coord.R))
		assertClose(t, tile.WorkID+" center X", tile.Center.X, wantX)
		assertClose(t, tile.WorkID+" center Y", tile.Center.Y, wantY)
	}

	// Neighbouring rows are packed vertically at three quarters of the tile
	// height and offset sideways by half a tile width.
	root := findTile(t, layout, "task-root")
	api := findTile(t, layout, "task-api")
	ui := findTile(t, layout, "task-ui")
	assertClose(t, "row pitch", ui.Center.Y-api.Center.Y, rowPitch)
	assertClose(t, "row offset", api.Center.X-ui.Center.X, tileWidth/2)
	assertClose(t, "same row pitch", api.Center.Y-root.Center.Y, 0)
	assertClose(t, "same row offset", api.Center.X-root.Center.X, tileWidth)

	assertClose(t, "width", layout.Width, 4*tileWidth)
	assertClose(t, "height", layout.Height, 3.5*HexSize)

	for _, tile := range layout.Tiles {
		if len(tile.Corners) != 6 {
			t.Fatalf("%s has %d corners, want 6", tile.WorkID, len(tile.Corners))
		}
		top := tile.Corners[0]
		assertClose(t, tile.WorkID+" top corner X", top.X, tile.Center.X)
		assertClose(t, tile.WorkID+" top corner Y", top.Y, tile.Center.Y-HexSize)
		for i, corner := range tile.Corners {
			assertClose(t, tile.WorkID+" corner radius", math.Hypot(corner.X-tile.Center.X, corner.Y-tile.Center.Y), HexSize)
			if corner.X < -layoutEpsilon || corner.Y < -layoutEpsilon {
				t.Errorf("%s corner %d = (%f, %f) fell outside the map origin", tile.WorkID, i, corner.X, corner.Y)
			}
			if corner.X > layout.Width+layoutEpsilon || corner.Y > layout.Height+layoutEpsilon {
				t.Errorf("%s corner %d = (%f, %f) fell outside the map bounds", tile.WorkID, i, corner.X, corner.Y)
			}
		}
	}
}

func TestHiveLayoutCarriesTileAndBeeRenderState(t *testing.T) {
	state := NewHiveState()
	if err := state.ApplySnapshot(testPlanSnapshot()); err != nil {
		t.Fatalf("ApplySnapshot: %v", err)
	}
	layout := state.Layout()
	wantBorder := map[string]Token{
		"task-root":    TokenBorderDefault,
		"task-api":     TokenAccentHoney,
		"task-ui":      TokenStatusReview,
		"task-docs":    TokenSignalRed,
		"task-release": TokenStatusSuccess,
	}
	for _, tile := range layout.Tiles {
		if tile.Fill != TokenBgElevated {
			t.Errorf("%s fill = %q, want %q", tile.WorkID, tile.Fill, TokenBgElevated)
		}
		if tile.Label != TokenTextPrimary {
			t.Errorf("%s label = %q, want %q", tile.WorkID, tile.Label, TokenTextPrimary)
		}
		if tile.Border != wantBorder[tile.WorkID] {
			t.Errorf("%s border = %q, want %q", tile.WorkID, tile.Border, wantBorder[tile.WorkID])
		}
	}
	if bee := findTile(t, layout, "task-root").Bee; bee != nil {
		t.Errorf("an idle tile carries the bee card %+v", bee)
	}

	api := findTile(t, layout, "task-api").Bee
	if api == nil {
		t.Fatal("task-api has no bee card")
	}
	if api.RunID != "run-api" || api.Name != "Bee run-api" {
		t.Errorf("bee card = %+v", api)
	}
	if api.Elapsed != 187*time.Second || api.ElapsedText != "3m 07s" {
		t.Errorf("elapsed = %v (%q), want 187s (3m 07s)", api.Elapsed, api.ElapsedText)
	}
	if api.Accent != TokenAccentHoney {
		t.Errorf("worker amber accent = %q, want %q", api.Accent, TokenAccentHoney)
	}
	if api.StatusToken != TokenAccentHoney {
		t.Errorf("running status token = %q, want %q", api.StatusToken, TokenAccentHoney)
	}
	if api.BranchName != "feat/task-api" || api.PRURL == "" {
		t.Errorf("bee card lost its branch or pull request: %+v", api)
	}

	ui := findTile(t, layout, "task-ui").Bee
	if ui == nil {
		t.Fatal("task-ui has no bee card")
	}
	if ui.Accent != TokenAccentBot {
		t.Errorf("reviewer blue accent = %q, want %q", ui.Accent, TokenAccentBot)
	}
	if ui.StatusToken != TokenStatusSuccess {
		t.Errorf("reviewing status token = %q, want %q", ui.StatusToken, TokenStatusSuccess)
	}
}

func TestHiveTapSelectsBeeCard(t *testing.T) {
	state := NewHiveState()
	if err := state.ApplySnapshot(testPlanSnapshot()); err != nil {
		t.Fatalf("ApplySnapshot: %v", err)
	}
	layout := state.Layout()
	if _, ok := state.Selected(); ok {
		t.Fatal("fresh map has a selected bee")
	}

	api := findTile(t, layout, "task-api")
	card, ok := state.Tap(api.Center)
	if !ok {
		t.Fatal("Tap on a bee tile returned no card")
	}
	if card.RunID != "run-api" || card.Role != "worker" {
		t.Fatalf("Tap returned %+v", card)
	}
	selected, ok := state.Selected()
	if !ok || selected.RunID != "run-api" {
		t.Fatalf("Selected = %+v (ok=%t)", selected, ok)
	}

	// Tapping the corner-facing area of a neighbour selects that neighbour.
	ui := findTile(t, layout, "task-ui")
	nearUI := Point{X: ui.Center.X, Y: ui.Center.Y + HexSize/2}
	card, ok = state.Tap(nearUI)
	if !ok || card.RunID != "run-ui" {
		t.Fatalf("Tap near the review tile returned %+v (ok=%t)", card, ok)
	}

	// A tile without a bee clears the selection.
	docs := findTile(t, layout, "task-docs")
	if _, ok := state.Tap(docs.Center); ok {
		t.Fatal("Tap on an idle tile returned a card")
	}
	if _, ok := state.Selected(); ok {
		t.Fatal("Tap on an idle tile kept the selection")
	}

	// A tap on empty canvas resolves to no tile at all.
	if _, ok := state.Tap(Point{X: layout.Width + 400, Y: layout.Height + 400}); ok {
		t.Fatal("Tap outside the map returned a card")
	}
}

func TestHiveSelectWorkAndSelectionLifetime(t *testing.T) {
	state := NewHiveState()
	if err := state.ApplySnapshot(testPlanSnapshot()); err != nil {
		t.Fatalf("ApplySnapshot: %v", err)
	}
	card, ok := state.SelectWork("task-ui")
	if !ok || card.RunID != "run-ui" {
		t.Fatalf("SelectWork = %+v (ok=%t)", card, ok)
	}
	if _, ok := state.SelectWork("task-docs"); ok {
		t.Fatal("SelectWork returned a card for an idle tile")
	}
	if _, ok := state.SelectWork("task-missing"); ok {
		t.Fatal("SelectWork returned a card for a missing tile")
	}
	if _, ok := state.Selected(); ok {
		t.Fatal("a failed SelectWork kept the selection")
	}

	if _, ok := state.SelectWork("task-api"); !ok {
		t.Fatal("SelectWork(task-api) returned no card")
	}

	// A refresh that still carries the bee keeps the selection.
	refreshed := testPlanSnapshot()
	refreshed.Tiles[1].ShortTitle = "Companion API v2"
	if err := state.ApplySnapshot(refreshed); err != nil {
		t.Fatalf("ApplySnapshot refresh: %v", err)
	}
	if card, ok := state.Selected(); !ok || card.RunID != "run-api" {
		t.Fatalf("selection after refresh = %+v (ok=%t)", card, ok)
	}
	if got := findTile(t, state.Layout(), "task-api").ShortTitle; got != "Companion API v2" {
		t.Fatalf("projected short title = %q", got)
	}

	// A refresh that drops the bee clears the selection.
	withoutBee := testPlanSnapshot()
	withoutBee.Tiles[1].Bee = nil
	withoutBee.ActiveBees = withoutBee.ActiveBees[1:]
	if err := state.ApplySnapshot(withoutBee); err != nil {
		t.Fatalf("ApplySnapshot without bee: %v", err)
	}
	if card, ok := state.Selected(); ok {
		t.Fatalf("selection %+v survived the removal of its bee", card)
	}

	state.ClearSelection()
	if _, ok := state.Selected(); ok {
		t.Fatal("ClearSelection left a selection behind")
	}
}

func TestHiveRejectsInvalidSnapshot(t *testing.T) {
	state := NewHiveState()
	if err := state.ApplySnapshot(testPlanSnapshot()); err != nil {
		t.Fatalf("ApplySnapshot: %v", err)
	}
	broken := testPlanSnapshot()
	broken.PlanID = ""
	if err := state.ApplySnapshot(broken); err == nil {
		t.Fatal("ApplySnapshot accepted a snapshot without a plan id")
	}
	if got := len(state.Layout().Tiles); got != 5 {
		t.Fatalf("tiles = %d after a rejected snapshot, want 5", got)
	}
	duplicated := testPlanSnapshot()
	duplicated.Tiles[1].Coord = duplicated.Tiles[0].Coord
	if err := state.ApplySnapshot(duplicated); err == nil {
		t.Fatal("ApplySnapshot accepted two tiles on the same coordinate")
	}
}

func TestHiveEmptyPlanProjectsNothing(t *testing.T) {
	state := NewHiveState()
	empty := protocol.PlanHexMapSnapshot{
		ProjectID: "project-core",
		PlanID:    "plan-empty",
		PlanTitle: "Empty plan",
		UpdatedAt: testTime,
	}
	if err := state.ApplySnapshot(empty); err != nil {
		t.Fatalf("ApplySnapshot: %v", err)
	}
	layout := state.Layout()
	if len(layout.Tiles) != 0 || layout.Width != 0 || layout.Height != 0 {
		t.Fatalf("empty plan project = %+v", layout)
	}
	if _, ok := state.Tap(Point{X: 10, Y: 10}); ok {
		t.Fatal("Tap on an empty plan returned a card")
	}
}

func TestFormatElapsed(t *testing.T) {
	cases := []struct {
		name string
		in   time.Duration
		want string
	}{
		{name: "zero", in: 0, want: "0s"},
		{name: "negative clamps to zero", in: -5 * time.Second, want: "0s"},
		{name: "sub second truncates", in: 999 * time.Millisecond, want: "0s"},
		{name: "seconds", in: 45 * time.Second, want: "45s"},
		{name: "minute and seconds", in: 187 * time.Second, want: "3m 07s"},
		{name: "exact minute", in: 3 * time.Minute, want: "3m 00s"},
		{name: "hour and minutes", in: 62*time.Minute + 30*time.Second, want: "1h 02m"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FormatElapsed(tc.in); got != tc.want {
				t.Fatalf("FormatElapsed(%v) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
