package studio

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// hexLensButtonName is the accessible name of one lens of the stage header.
func hexLensButtonName(lens stage.Lens) string {
	return "Show the " + lens.Label() + " lens"
}

func TestStageHasOneStatusMap(t *testing.T) {
	model, tt := newTestWindow(t)
	for _, view := range []string{"", "Task Board", "Hex Map"} {
		if view != "" {
			click(t, tt, view)
		}
		for _, lens := range stage.LensValues() {
			if _, ok := tt.AccessByRole(ui.RoleRadio, hexLensButtonName(lens)); ok {
				t.Fatalf("unexpected lens %s", lens)
			}
		}
		if got := model.Shell().Stage().HexMap().Lens(); got != stage.LensStatus {
			t.Fatal(got)
		}
	}
}

// TestStageLensFeedsTheRiskOfTheWorkList proves the risk lens reads the risk
// each task of the work list carries, instead of leaving every room unmarked.
func TestStageLensFeedsTheRiskOfTheWorkList(t *testing.T) {
	model, tt := newTestWindow(t)
	tt.Frame()
	risks := model.Shell().Stage().HexMap().LensData().Risk
	if len(risks) == 0 {
		t.Fatalf("the work map holds no risk data")
	}
	items := model.Shell().Stage().Kanban().Items()
	risked := 0
	for _, item := range items {
		if item.Risk == "" {
			continue
		}
		risked++
		if got := risks[item.ID]; got != item.Risk {
			t.Errorf("risk of %q = %q, want %q", item.ID, got, item.Risk)
		}
	}
	if risked == 0 {
		t.Fatalf("the demo work list carries no risk to read")
	}
	// A room of the map that names one of those tasks is measured by the lens.
	tiles := model.Shell().Stage().HexMap().Snapshot().Tiles
	for _, tile := range tiles {
		if tile.WorkID == "" {
			continue
		}
		if _, ok := risks[tile.WorkID]; ok {
			return
		}
	}
	t.Fatalf("no room of the map is measured by the risk lens")
}

// TestStageHexMapKeysWalkThePlanAndOpenTheCard proves the focused work map
// takes the arrow keys and Enter from the stage: the arrows move the focus room
// by room and Enter opens the info card of the room they reached.
func TestStageHexMapKeysWalkThePlanAndOpenTheCard(t *testing.T) {
	model, tt := newTestWindow(t)
	tt.Frame()
	hexMap := model.Shell().Stage().HexMap()
	if len(hexMap.Snapshot().Tiles) == 0 {
		t.Fatalf("the demo work map has no room to walk")
	}
	if !model.stageKey(ui.KeyEvent{Key: ui.KeyRight}) {
		t.Fatalf("the right arrow did not reach the work map")
	}
	coord, focused := hexMap.Focus()
	if !focused {
		t.Fatalf("the right arrow left no focus on the work map")
	}
	if !model.stageKey(ui.KeyEvent{Key: ui.KeyDown}) && !model.stageKey(ui.KeyEvent{Key: ui.KeyUp}) {
		t.Fatalf("no arrow key moved the focus on from %+v", coord)
	}
	moved, _ := hexMap.Focus()
	if moved == coord {
		t.Fatalf("the focus stayed on %+v", coord)
	}
	if !model.stageKey(ui.KeyEvent{Key: ui.KeyEnter}) {
		t.Fatalf("Enter did not reach the work map")
	}
	card, open := hexMap.Card()
	if !open {
		t.Fatalf("Enter left the info card closed")
	}
	if card.Selection.Coord != moved {
		t.Fatalf("card opened for %+v, want the focused room %+v", card.Selection.Coord, moved)
	}
	// Escape closes the card and drops the focus ring again.
	if !model.stageKey(ui.KeyEvent{Key: ui.KeyEscape}) {
		t.Fatalf("Escape did not reach the work map")
	}
	if _, open := hexMap.Card(); open {
		t.Fatalf("Escape left the info card open")
	}
	if _, focused := hexMap.Focus(); focused {
		t.Fatalf("Escape left the focus ring behind")
	}
}

// TestStageHexMapKeysLeaveTheBoardAlone proves the arrow keys of the board are
// untouched: on the board view Enter stays with the rest of the window.
func TestStageHexMapKeysLeaveTheBoardAlone(t *testing.T) {
	model, tt := newTestWindow(t)
	if err := model.ShowView(stage.ViewKanban); err != nil {
		t.Fatalf("ShowView(kanban): %v", err)
	}
	tt.Frame()
	if model.stageKey(ui.KeyEvent{Key: ui.KeyEnter}) {
		t.Fatalf("Enter was taken by a stage that shows the board")
	}
	if _, focused := model.Shell().Stage().HexMap().Focus(); focused {
		t.Fatalf("the board focused a room of the work map")
	}
}
