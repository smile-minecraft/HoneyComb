package studio

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// boardItemNamed returns the work item of the board the window lays out.
func boardItemNamed(t *testing.T, model *Model, id string) protocol.WorkItem {
	t.Helper()
	for _, item := range model.Shell().Stage().Kanban().Items() {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("the board holds no work item %q", id)
	return protocol.WorkItem{}
}

// TestTaskBoardNewTaskAddsACardToTheDemoBoard proves the board writes its own
// work items: the New task control opens one form, the title typed into it
// becomes a card in the Open column, and the form closes behind the task.
func TestTaskBoardNewTaskAddsACardToTheDemoBoard(t *testing.T) {
	model, tt := newTestWindow(t)
	if err := model.ShowView(stage.ViewKanban); err != nil {
		t.Fatalf("ShowView(kanban): %v", err)
	}
	tt.Frame()
	before := len(model.Shell().Stage().Kanban().Items())

	click(t, tt, "New task")
	form, ok := tt.Find("New task form")
	if !ok {
		t.Fatalf("the New task control opened no form (texts %q)", tt.Texts())
	}
	stageBox, ok := tt.Find("Stage")
	if !ok {
		t.Fatal("stage canvas not found")
	}
	if !insideBox(form, stageBox) {
		t.Errorf("the New task form %+v leaves the stage canvas %+v", form, stageBox)
	}

	if err := tt.Focus("Task title"); err != nil {
		t.Fatalf("Focus(Task title): %v", err)
	}
	tt.Type("Wire the new card")
	tt.Frame()
	click(t, tt, "Add task")
	tt.Frame()

	if _, open := tt.Find("New task form"); open {
		t.Error("the form stayed open after the task was created")
	}
	items := model.Shell().Stage().Kanban().Items()
	if len(items) != before+1 {
		t.Fatalf("the board holds %d items, want the new task beside the %d it had", len(items), before)
	}
	created := false
	for _, item := range items {
		if item.Title != "Wire the new card" {
			continue
		}
		created = true
		if item.Status != protocol.WorkStatusOpen {
			t.Errorf("the new task stands in %q, want the Open column", item.Status)
		}
	}
	if !created {
		t.Fatalf("the board holds no task named after the title typed: %+v", items)
	}
}

// TestTaskBoardNewTaskNeedsATitle proves an empty form writes nothing and says
// why: a task without a title is not a task the daemon could store.
func TestTaskBoardNewTaskNeedsATitle(t *testing.T) {
	model, tt := newTestWindow(t)
	if err := model.ShowView(stage.ViewKanban); err != nil {
		t.Fatalf("ShowView(kanban): %v", err)
	}
	tt.Frame()
	before := len(model.Shell().Stage().Kanban().Items())

	click(t, tt, "New task")
	click(t, tt, "Add task")
	tt.Frame()

	if got, want := model.status.Peek(), model.t("Enter a task title."); got != want {
		t.Errorf("status = %q, want %q", got, want)
	}
	if got := len(model.Shell().Stage().Kanban().Items()); got != before {
		t.Errorf("the board holds %d items, want the %d it had", got, before)
	}
	if _, open := tt.Find("New task form"); !open {
		t.Error("the form closed on an empty title")
	}
}

// TestTaskBoardNewTaskFormClosesOnEscapeAndOnABlankPress proves the form is one
// of the stage overlays: the Escape key and a press on the blank canvas close
// it, and the board keeps its cards.
func TestTaskBoardNewTaskFormClosesOnEscapeAndOnABlankPress(t *testing.T) {
	model, tt := newTestWindow(t)
	if err := model.ShowView(stage.ViewKanban); err != nil {
		t.Fatalf("ShowView(kanban): %v", err)
	}
	tt.Frame()
	before := len(model.Shell().Stage().Kanban().Items())

	click(t, tt, "New task")
	if _, open := tt.Find("New task form"); !open {
		t.Fatalf("the New task control opened no form (texts %q)", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if _, open := tt.Find("New task form"); open {
		t.Fatal("Escape left the New task form open")
	}

	click(t, tt, "New task")
	bounds := model.Shell().Stage().Bounds()
	tt.ClickAt(stagePoint(t, model, tt, stage.Point{X: bounds.X + 4, Y: bounds.Y + bounds.Height - 8}))
	tt.Frame()
	if _, open := tt.Find("New task form"); open {
		t.Error("a press on the blank stage left the New task form open")
	}
	if got := len(model.Shell().Stage().Kanban().Items()); got != before {
		t.Errorf("the board holds %d items, want the %d it had", got, before)
	}
}

// TestInspectorStatusButtonsMoveTheCardOnTheDemoBoard proves the Inspector's
// status row is a real write: the card the drawer inspects changes column on
// the press, and the drawer reads the card it moved.
func TestInspectorStatusButtonsMoveTheCardOnTheDemoBoard(t *testing.T) {
	model, tt, card := overlayBoardWindow(t)
	overlayExpandCard(t, model, tt, card)
	click(t, tt, "Inspect")
	if _, ok := tt.Find("Work inspector"); !ok {
		t.Fatalf("the Inspect control opened no inspector (texts %q)", tt.Texts())
	}
	if !tt.HasText(model.t("Task status")) {
		t.Errorf("the inspector shows no status row (texts %q)", tt.Texts())
	}
	for _, status := range stage.KanbanColumns() {
		label := "Set the task status to " + inspectorStatusLabel(status)
		if _, found := tt.Find(label); !found {
			t.Errorf("the inspector is missing the control %q", label)
		}
	}

	click(t, tt, "Set the task status to Blocked")
	tt.Frame()
	if moved := boardItemNamed(t, model, card.Item.ID); moved.Status != protocol.WorkStatusBlocked {
		t.Fatalf("the card stands in %q, want the Blocked column", moved.Status)
	}
	inspected, ok := model.Shell().Stage().Kanban().Card(card.Item.ID)
	if !ok {
		t.Fatal("the board lost the card the Inspector moved")
	}
	if inspected.Item.Status != protocol.WorkStatusBlocked {
		t.Errorf("the inspector reads the card as %q, want blocked", inspected.Item.Status)
	}

	click(t, tt, "Set the task status to Done")
	tt.Frame()
	if done := boardItemNamed(t, model, card.Item.ID); done.Status != protocol.WorkStatusDone {
		t.Errorf("the card stands in %q, want the Done column", done.Status)
	}
}
