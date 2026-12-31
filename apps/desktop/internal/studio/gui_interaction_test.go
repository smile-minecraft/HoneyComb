package studio

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestDemoSendPersistsAcrossViewsAndAnswers proves the demo workspace keeps a
// message the person sent when the window changes views, and answers it: a
// demo window that swallowed the message left the transcript empty on return,
// which read as a message that was never sent.
func TestDemoSendPersistsAcrossViewsAndAnswers(t *testing.T) {
	model, tt := sizedWindow(t, 1440, 900)
	click(t, tt, "studio-native-app")
	sendMessage(t, tt, "persist check")
	tt.Frame()
	if !tt.HasText("persist check") {
		t.Fatal("the sent message never reached the transcript")
	}
	if !tt.HasText(demoReplyText) {
		t.Error("the demo workspace answered nothing: a send with no reply, no error and no loading reads as a dead control")
	}

	click(t, tt, "Hex Map")
	if model.Shell().Stage().View() != stage.ViewHexMap {
		t.Fatal("the hex map did not open")
	}
	click(t, tt, "studio-native-app")
	tt.Frame()
	if !tt.HasText("persist check") {
		t.Error("the message left the transcript when the window changed views")
	}
}

// TestHexMapSelectsEveryTileItShows proves a press on a tile opens that tile's
// own card. The popover reserves room for the tallest card a room may grow, and
// a hit test on that reserve swallowed every tile under it: four different
// tiles all answered with the card that was already open.
func TestHexMapSelectsEveryTileItShows(t *testing.T) {
	model, tt := sizedWindow(t, 1440, 900)
	hex := model.Shell().Stage().HexMap()
	for _, want := range []struct {
		coord protocol.AxialCoord
		work  string
	}{
		{protocol.AxialCoord{Q: 0, R: 0}, "native-window"},
		{protocol.AxialCoord{Q: 0, R: 1}, "daemon-link"},
		{protocol.AxialCoord{Q: -2, R: 1}, "plugin-ui"},
		{protocol.AxialCoord{Q: 1, R: -1}, "rail-view"},
		{protocol.AxialCoord{Q: 2, R: -2}, "usage-drawer"},
	} {
		center := hex.Layout().Center(want.coord)
		tt.ClickAt(stagePoint(t, model, tt, center))
		tt.Frame()
		if got := hex.Selection().WorkID; got != want.work {
			t.Fatalf("a press at %v selected %q, want %q", want.coord, got, want.work)
		}
	}
}

// TestHexPopoverPanelKeepsItsPress proves the popover still owns the presses on
// the panel it painted: a press on the card header leaves the selection alone
// instead of reading as a press on the map behind it.
func TestHexPopoverPanelKeepsItsPress(t *testing.T) {
	model, tt := sizedWindow(t, 1440, 900)
	hex := model.Shell().Stage().HexMap()
	center := hex.Layout().Center(protocol.AxialCoord{Q: 0, R: 1})
	tt.ClickAt(stagePoint(t, model, tt, center))
	tt.Frame()
	panel := box(t, tt, "Hex card popover")
	tt.ClickAt(ui.Point{X: panel.X + panel.W/2, Y: panel.Y + 14})
	tt.Frame()
	if got := hex.Selection().WorkID; got != "daemon-link" {
		t.Fatalf("a press on the popover panel selected %q, want the card it shows", got)
	}
}

// boardCard returns the rendered card of one work item on the task board.
func boardCard(t *testing.T, model *Model, workID string) stage.KanbanCard {
	t.Helper()
	card, ok := model.Shell().Stage().Kanban().Card(workID)
	if !ok {
		t.Fatalf("the board holds no card %q", workID)
	}
	return card
}

// TestBoardCardPressOpensTheInspector proves a press on a task card answers
// with something the person can see and assistive technology can read: the card
// opens and its Inspector, the native panel of that task, comes up with it.
func TestBoardCardPressOpensTheInspector(t *testing.T) {
	model, tt := sizedWindow(t, 1440, 900)
	click(t, tt, "Task Board")
	card := boardCard(t, model, "native-window")
	tt.ClickAt(stagePoint(t, model, tt, stage.Point{X: card.Rect.X + 20, Y: card.Rect.Y + 12}))
	tt.Frame()
	if !model.Shell().Stage().Kanban().Expanded("native-window") {
		t.Fatal("the card did not open")
	}
	if got := model.inspectorOpenWorkID(); got != "native-window" {
		t.Fatalf("inspector shows %q, want the card that was pressed", got)
	}
	if _, ok := tt.Find("Work inspector"); !ok {
		t.Error("the Inspector panel is not on screen")
	}
	if !tt.HasText("Open the native Studio window") {
		t.Error("the Inspector does not name the task it shows")
	}
}

// TestShowBlockedTasksNarrowsTheBoardAndBack proves the Show blocked tasks
// control answers with a change the person can see: the board narrows to the
// blocked tasks, and a second press gives the whole board back.
func TestShowBlockedTasksNarrowsTheBoardAndBack(t *testing.T) {
	model, tt := sizedWindow(t, 1440, 900)
	click(t, tt, "Task Board")
	board := model.Shell().Stage().Kanban()
	before := len(board.Columns())
	click(t, tt, "Show blocked tasks")
	tt.Frame()
	if got := board.StatusFilter(); !onlyBlocked(got) {
		t.Fatalf("filter after a press = %v, want the blocked tasks alone", got)
	}
	if after := len(board.Columns()); after >= before {
		t.Errorf("board shows %d columns after the press, want fewer than %d", after, before)
	}
	click(t, tt, "Show blocked tasks")
	tt.Frame()
	if got := board.StatusFilter(); len(got) != 0 {
		t.Errorf("filter after a second press = %v, want the whole board back", got)
	}
	if after := len(board.Columns()); after != before {
		t.Errorf("board shows %d columns after the second press, want %d", after, before)
	}
}

// TestPluginChannelPressShowsItsSurface proves a plugin channel opens the
// surface it stands for where the person can see it. Pressed on the task board,
// which fills the stage with its columns, the surface used to open into a deck
// the window kept hidden, and the press read as a channel that does nothing.
func TestPluginChannelPressShowsItsSurface(t *testing.T) {
	for _, channel := range []string{"Scorecard", "docs-hub"} {
		model, tt := sizedWindow(t, 1440, 900)
		click(t, tt, "Task Board")
		click(t, tt, channel)
		tt.Frame()
		if model.Shell().DeckHidden() {
			t.Fatalf("after pressing %s the deck is still hidden: nothing of the surface is on screen", channel)
		}
		if _, ok := tt.Find("Workspace deck"); !ok {
			t.Fatalf("after pressing %s the workspace deck is not on screen", channel)
		}
		if !tt.HasText("Review notes") {
			t.Errorf("after pressing %s the surface it stands for is not on screen", channel)
		}
	}
}

// TestAddNoteClearsTheFormItSent proves the note form stands empty again once
// the note is in the table: a form that keeps the values it just sent reads as
// a submit that did nothing.
func TestAddNoteClearsTheFormItSent(t *testing.T) {
	_, tt := newTestWindow(t)
	click(t, tt, "Scorecard")
	tt.Frame()
	if err := tt.Focus("Field item"); err != nil {
		t.Fatalf("Focus(Field item): %v", err)
	}
	tt.Type("first check")
	if err := tt.Focus("Field note"); err != nil {
		t.Fatalf("Focus(Field note): %v", err)
	}
	tt.Type("first note")
	tt.Frame()
	click(t, tt, "Add note")
	tt.Frame()
	if !tt.HasText("first note") {
		t.Fatalf("the note never reached the surface table: %q", tt.Texts())
	}

	// The next note starts from empty fields, not from the one just sent.
	if err := tt.Focus("Field item"); err != nil {
		t.Fatalf("Focus(Field item): %v", err)
	}
	tt.Type("second")
	tt.Frame()
	click(t, tt, "Add note")
	tt.Frame()
	if tt.HasText("first checksecond") {
		t.Errorf("the form kept the values it already sent: %q", tt.Texts())
	}
	if !tt.HasText("first note") {
		t.Errorf("the note in the table changed with the second submit: %q", tt.Texts())
	}
}

// TestDiffViewerBelongsToTheFileItNames proves the diff viewer shows the change
// of the file the window says it shows. In the demo workspace the viewer kept
// the one demo change while the person had moved to another file, so the diff
// of view.go stood under go.work.
func TestDiffViewerBelongsToTheFileItNames(t *testing.T) {
	model, tt := newTestWindow(t)
	click(t, tt, "go.work")
	tt.Frame()
	click(t, tt, "Editor")
	click(t, tt, "Diff")
	tt.Frame()
	if got := model.files.diffPath; got != "go.work" {
		t.Fatalf("the diff viewer names %q, want the file that was opened", got)
	}
	if model.files.diffOld != "" || model.files.diffNew != "" {
		t.Errorf("the diff viewer holds the change of another file (old %q, new %q)", model.files.diffOld, model.files.diffNew)
	}
	if !tt.HasText("No uncommitted changes in this file.") {
		t.Errorf("the diff viewer does not say the file has no change: %q", tt.Texts())
	}

	// The file the demo holds a change for still shows that change.
	model.openFileInEditor("apps/desktop/internal/studio/view.go")
	tt.Frame()
	if model.files.diffPath != "apps/desktop/internal/studio/view.go" || model.files.diffNew == "" {
		t.Fatalf("the change of view.go left the diff viewer: %q", model.files.diffPath)
	}
	if _, ok := tt.Find("Diff viewer"); !ok {
		t.Error("the diff viewer is gone")
	}
}

// TestTurnWorkedMsAnswersWithTheSpanItWorked proves the capsule over a turn
// never says "Worked for 0s" about a turn that ran for seconds: a daemon that
// reported no duration of its own still reported when the turn started and
// when it ended.
func TestTurnWorkedMsAnswersWithTheSpanItWorked(t *testing.T) {
	started := time.Date(2024, 5, 1, 10, 0, 0, 0, time.UTC)
	ended := started.Add(19 * time.Second)
	if got := turnWorkedMs(protocol.TurnWorkGroup{StartedAt: started, EndedAt: &ended, DurationMs: 19}); got != 19000 {
		t.Errorf("a turn with no duration of its own read as %d ms, want the %d ms it worked", got, 19000)
	}
	if got := turnWorkedMs(protocol.TurnWorkGroup{StartedAt: started, EndedAt: &ended, DurationMs: 19000}); got != 19000 {
		t.Errorf("a turn that reported its duration read as %d ms, want 19000", got)
	}
	live := protocol.TurnWorkGroup{StartedAt: started, DurationMs: 4200}
	if got := turnWorkedMs(live); got != 4200 {
		t.Errorf("a turn still at work read as %d ms, want the 4200 it reported", got)
	}
}

// TestConversationPagesFromTheKeyboard proves the transcript moves from the
// keyboard as well as the wheel, and that its scrollbar appears with the
// history it pages: a reader with no wheel had no way back through the
// transcript, and nothing on screen said how much of it there was.
func TestConversationPagesFromTheKeyboard(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.Frame()
	if err := tt.Focus("Stage"); err != nil {
		t.Fatalf("Focus(Stage): %v", err)
	}
	tt.Key(0, ui.KeyPageUp)
	tt.Frame()
	back := model.stream.offset.Peek()
	if back <= conversationJumpThreshold {
		t.Fatalf("PageUp left the stream %v DIPs above the tail, want a screenful of history", back)
	}
	if _, found := tt.Find("Conversation scroll position"); !found {
		t.Error("the transcript is scrolled back but shows no scrollbar")
	}
	tt.Key(0, ui.KeyEnd)
	tt.Frame()
	if got := model.stream.offset.Peek(); got != 0 {
		t.Fatalf("End left the stream %v DIPs above the tail, want it following the newest turn", got)
	}
	tt.Key(0, ui.KeyHome)
	tt.Frame()
	limit, _ := model.stream.maxOffset()
	if got := model.stream.offset.Peek(); got != limit {
		t.Fatalf("Home left the stream at %v, want its oldest entry at %v", got, limit)
	}
	tt.Key(0, ui.KeyPageDown)
	tt.Frame()
	if got := model.stream.offset.Peek(); got >= limit {
		t.Fatalf("PageDown moved the stream to %v, want it a screen closer to the tail than %v", got, limit)
	}
}

// TestReviewNotesFieldTakesAFocusFromAPress proves a press on a field of the
// review notes surface puts the cursor in that field: the press reached the
// stage behind the surface instead, so what was typed went to the keyboard
// matrix as shortcuts.
func TestReviewNotesFieldTakesAFocusFromAPress(t *testing.T) {
	_, tt := newTestWindow(t)
	click(t, tt, "Scorecard")
	tt.Frame()
	field := box(t, tt, "Field item")
	tt.ClickAt(ui.Point{X: field.X + field.W/2, Y: field.Y + field.H/2})
	tt.Type("pressed into the field")
	tt.Frame()
	if err := tt.Focus("Field note"); err != nil {
		t.Fatalf("Focus(Field note): %v", err)
	}
	tt.Type("a note")
	tt.Frame()
	click(t, tt, "Add note")
	tt.Frame()
	if !tt.HasText("pressed into the field") {
		t.Errorf("the press on the field left it unfocused: the note is not in the table: %q", tt.Texts())
	}
}
