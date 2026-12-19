package studio

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// boardWindow opens a clean window, fills the work board with more cards than
// one column can show and switches the stage to the board view.
func boardWindow(t *testing.T) (*Model, *ui.Tester) {
	t.Helper()
	model := standaloneWindow(t)
	items := make([]protocol.WorkItem, 0, 60)
	for i := 0; i < 60; i++ {
		status := protocol.WorkStatusOpen
		if i%3 == 0 {
			status = protocol.WorkStatusInProgress
		}
		items = append(items, protocol.WorkItem{
			ID:        fmt.Sprintf("card-%02d", i),
			ProjectID: "honeycomb",
			Kind:      protocol.WorkKindTask,
			WorkType:  protocol.WorkTypeFeature,
			Title:     fmt.Sprintf("Board card %02d", i),
			Status:    status,
			Priority:  protocol.PriorityNormal,
		})
	}
	model.Shell().ApplyWorkItems(items)
	if err := model.ShowView(stage.ViewKanban); err != nil {
		t.Fatalf("ShowView(kanban): %v", err)
	}
	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)
	return model, tt
}

// columnPoint is the point of the stage canvas that sits in the middle of the
// board column the test scrolls.
func columnPoint(t *testing.T, tt *ui.Tester, model *Model, column stage.KanbanColumn) ui.Point {
	t.Helper()
	box, ok := tt.Find("Stage")
	if !ok {
		t.Fatal("the stage was not found")
	}
	bounds := model.Shell().Stage().Bounds()
	return ui.Point{
		X: box.X + float32(column.Rect.X-bounds.X+column.Rect.Width/2),
		Y: box.Y + box.H/2,
	}
}

// TestBoardWheelScrollsTheColumnUnderThePointer proves a vertical wheel over
// the board scrolls the column under the pointer instead of the window.
func TestBoardWheelScrollsTheColumnUnderThePointer(t *testing.T) {
	model, tt := boardWindow(t)
	kanban := model.Shell().Stage().Kanban()
	columns := kanban.Columns()
	if len(columns) == 0 {
		t.Fatal("the board has no column")
	}
	column := columns[0]
	if column.MaxScrollY <= 0 {
		t.Fatalf("column %q of %d cards cannot scroll (max %v)", column.Status, column.Count, column.MaxScrollY)
	}
	point := columnPoint(t, tt, model, column)
	tt.MoveTo(point)
	tt.Scroll(point, 0, 140)
	if got := kanban.ScrollY(column.Status); got <= 0 {
		t.Fatalf("column %q scrollY = %v after a vertical wheel, want more than 0", column.Status, got)
	}
	if got := kanban.ScrollX(); got != 0 {
		t.Errorf("board scrollX = %v after a vertical wheel, want 0", got)
	}
	before := kanban.ScrollY(column.Status)
	tt.Scroll(point, 0, -140)
	if got := kanban.ScrollY(column.Status); got >= before {
		t.Errorf("column %q scrollY = %v after scrolling back, want it below %v", column.Status, got, before)
	}
}

// TestBoardWheelScrollsSideways proves a horizontal wheel pans the board, which
// is what keeps every column reachable on a narrow window.
func TestBoardWheelScrollsSideways(t *testing.T) {
	model, tt := boardWindow(t)
	kanban := model.Shell().Stage().Kanban()
	if kanban.MaxScrollX() <= 0 {
		t.Fatalf("expected kanban MaxScrollX > 0 at %dx%d, got %v", DefaultWindowWidth, DefaultWindowHeight, kanban.MaxScrollX())
	}
	box, _ := tt.Find("Stage")
	point := ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2}
	tt.MoveTo(point)
	tt.Scroll(point, 160, 0)
	if got := kanban.ScrollX(); got <= 0 {
		t.Fatalf("board scrollX = %v after a horizontal wheel, want more than 0", got)
	}
}

// TestBoardArrowKeysScroll proves the arrow keys scroll the board: left and
// right pan it, up and down scroll the column under the pointer.
func TestBoardArrowKeysScroll(t *testing.T) {
	model, tt := boardWindow(t)
	kanban := model.Shell().Stage().Kanban()
	columns := kanban.Columns()
	if len(columns) == 0 {
		t.Fatal("the board has no column")
	}
	box, _ := tt.Find("Stage")
	tt.MoveTo(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2})
	if !model.stageKey(ui.KeyEvent{Key: ui.KeyDown}) {
		t.Fatal("the down arrow did not reach the board")
	}
	scrolled, ok := scrolledColumn(kanban)
	if !ok || scrolled <= 0 {
		t.Fatalf("no board column scrolled after the down arrow (columns %+v)", columns)
	}
	if !model.stageKey(ui.KeyEvent{Key: ui.KeyUp}) {
		t.Fatal("the up arrow did not reach the board")
	}
	if kanban.MaxScrollX() <= 0 {
		t.Fatalf("expected kanban MaxScrollX > 0 at %dx%d, got %v", DefaultWindowWidth, DefaultWindowHeight, kanban.MaxScrollX())
	}
	if !model.stageKey(ui.KeyEvent{Key: ui.KeyRight}) {
		t.Fatal("the right arrow did not reach the board")
	}
	if got := kanban.ScrollX(); got <= 0 {
		t.Errorf("board scrollX after the right arrow = %v, want more than 0", got)
	}
	if !model.stageKey(ui.KeyEvent{Key: ui.KeyLeft}) {
		t.Fatal("the left arrow did not reach the board")
	}
	if got := kanban.ScrollX(); got != 0 {
		t.Errorf("board scrollX after the left arrow = %v, want it back at 0", got)
	}
}

// scrolledColumn reports the first board column that has been scrolled.
func scrolledColumn(kanban *stage.KanbanView) (float64, bool) {
	for _, column := range kanban.Columns() {
		if got := kanban.ScrollY(column.Status); got > 0 {
			return got, true
		}
	}
	return 0, false
}

// TestBoardWheelIsIgnoredOffTheBoard proves the wheel handler leaves the other
// stage views alone, so the hex map and the transcript keep their own input.
func TestBoardWheelIsIgnoredOffTheBoard(t *testing.T) {
	model, _ := boardWindow(t)
	if err := model.ShowView(stage.ViewHexMap); err != nil {
		t.Fatalf("ShowView(hex): %v", err)
	}
	if model.stageScroll(ui.ScrollEvent{DY: 120}) {
		t.Error("a wheel on the hex map was taken by the work board")
	}
}
