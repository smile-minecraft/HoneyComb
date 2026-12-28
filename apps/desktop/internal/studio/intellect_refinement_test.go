package studio

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestLensProjectionCoverage(t *testing.T) {
	m, _ := sizedWindow(t, 1280, 800)
	tiles := []protocol.HexTile{{WorkID: "A"}, {WorkID: "B", State: protocol.HexTileBlocked}}
	data := stage.LensData{Risk: map[string]protocol.RiskLevel{"A": protocol.RiskHigh}}
	if got := m.lensSummary(stage.LensRisk, tiles, data); got != "1 high risk · 1/2 rated" {
		t.Error(got)
	}
	if got := m.lensSummary(stage.LensTokenCost, tiles, data); got != "No per-task usage" {
		t.Error(got)
	}
	data.Tokens = map[string]int64{"A": 0}
	if got := m.lensSummary(stage.LensTokenCost, tiles, data); got != "0 tokens · 1/2 tasks" {
		t.Error(got)
	}
	if got := m.lensSummary(stage.LensCriticalPath, tiles, data); got != "1 blocked · no dependency data" {
		t.Error(got)
	}
}

// TestDemoWorkItemsCarryASpreadOfRiskLevels proves the demo carries a high, a
// medium and a low risk room, so the risk lens has three finishes to tell
// apart instead of one flat colour.
func TestDemoWorkItemsCarryASpreadOfRiskLevels(t *testing.T) {
	risks := make(map[string]protocol.RiskLevel)
	counts := make(map[protocol.RiskLevel]int)
	for _, item := range demoWorkItems() {
		risks[item.ID] = item.Risk
		counts[item.Risk]++
	}
	if counts[protocol.RiskHigh] != 2 || counts[protocol.RiskMedium] != 6 || counts[protocol.RiskLow] != 4 {
		t.Fatalf("demo risk spread = %v, want 2 high, 6 medium, 4 low", counts)
	}
	// The lens contract test pins these two work items to medium risk.
	for _, id := range []string{"native-window", "daemon-link"} {
		if got := risks[id]; got != protocol.RiskMedium {
			t.Errorf("risk of %q = %q, want %q", id, got, protocol.RiskMedium)
		}
	}
	for _, id := range []string{"stage-canvas", "theme-switch"} {
		if got := risks[id]; got != protocol.RiskHigh {
			t.Errorf("risk of %q = %q, want %q", id, got, protocol.RiskHigh)
		}
	}
	for _, id := range []string{"rail-view", "sidebar-view", "icon-atlas", "plugin-ui"} {
		if got := risks[id]; got != protocol.RiskLow {
			t.Errorf("risk of %q = %q, want %q", id, got, protocol.RiskLow)
		}
	}
}

// TestEveryLensKeepsTheRoomsAndItsOwnAlert proves each projection keeps the
// same 3D rooms and still answers its own question: every lens paints a room
// that breathes an alert halo, so the frame rate keeps the pulse smooth on all
// four projections and not only on the resting one.
func TestEveryLensKeepsTheRoomsAndItsOwnAlert(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	hexMap := model.Shell().Stage().HexMap()
	pal := model.pal.Peek()
	for _, lens := range stage.LensValues() {
		if lens != stage.LensStatus {
			click(t, tt, "Hex map lens "+lens.Label())
		}
		tt.Frame()
		if got := hexMap.Lens(); got != lens {
			t.Fatalf("lens = %q, want %q", got, lens)
		}
		if !model.hasUrgentRooms(pal, model.Shell().Stage()) {
			t.Errorf("%s: no room breathes an alert halo", lens.Label())
		}
	}
}

// TestRiskLensFinishesTheRoomsByLevel proves the risk lens paints the same
// rooms with three different finishes instead of one flat tile.
func TestRiskLensFinishesTheRoomsByLevel(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	click(t, tt, "Hex map lens Risk")
	tt.Frame()
	hm := model.Shell().Stage().HexMap()
	pal := model.pal.Peek()
	data := hm.LensData()
	labels := make(map[string]int)
	for _, tile := range hm.Rooms {
		cell, ok := hm.Cell(tile.Coord)
		if !ok {
			t.Fatalf("tile %s left the map", tile.WorkID)
		}
		labels[roomDecorFor(pal, stage.LensRisk, tile, cell, data, 0).right]++
	}
	if labels["HIGH"] != 2 || labels["MED"] != 6 || labels["LOW"] != 4 {
		t.Fatalf("risk bevel labels = %v, want 2 HIGH, 6 MED, 4 LOW", labels)
	}
}

// TestTokenCostLensFallsBackToTheContextEachWorkerBurns proves the token cost
// lens still answers which agent spends the most while the desktop holds no
// per-task usage: the room whose worker burns the most context breathes the
// alert halo, and a vacant room stays a calm room with no gauge.
func TestTokenCostLensFallsBackToTheContextEachWorkerBurns(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	click(t, tt, "Hex map lens Token Cost")
	tt.Frame()
	hm := model.Shell().Stage().HexMap()
	pal := model.pal.Peek()
	data := hm.LensData()
	if len(data.Tokens) != 0 {
		t.Fatalf("the projection invented token usage: %v", data.Tokens)
	}
	for _, tile := range hm.Rooms {
		cell, _ := hm.Cell(tile.Coord)
		decor := roomDecorFor(pal, stage.LensTokenCost, tile, cell, data, 0)
		switch tile.WorkID {
		case "daemon-link":
			if !decor.urgent || decor.right != "84%" {
				t.Errorf("daemon-link decor = %+v, want the 84%% context alert", decor)
			}
		case "deck-editor":
			if decor.urgent || decor.right != "--" || decor.hasGauge {
				t.Errorf("deck-editor decor = %+v, want a calm room with no gauge", decor)
			}
		}
	}
}

// TestCriticalPathLensShoutsTheBlockedRoom proves the critical path lens keeps
// the rooms and marks the blocked one, so the chain reads at a glance.
func TestCriticalPathLensShoutsTheBlockedRoom(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	click(t, tt, "Hex map lens Critical Path")
	tt.Frame()
	hm := model.Shell().Stage().HexMap()
	pal := model.pal.Peek()
	data := hm.LensData()
	for _, tile := range hm.Rooms {
		cell, _ := hm.Cell(tile.Coord)
		decor := roomDecorFor(pal, stage.LensCriticalPath, tile, cell, data, 0)
		if tile.State == protocol.HexTileBlocked {
			if !decor.urgent || decor.right != "BLOCKED" || decor.gauge != 1 {
				t.Errorf("blocked room decor = %+v, want the full alert", decor)
			}
			continue
		}
		if decor.urgent {
			t.Errorf("room %s breathes an alert halo without a blocker", tile.WorkID)
		}
	}
}
