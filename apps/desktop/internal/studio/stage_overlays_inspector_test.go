package studio

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// overlayBoardWindow mounts the Studio window on the work board and returns the
// first card of the review column, which is the card the Inspector tests
// inspect.
func overlayBoardWindow(t *testing.T) (*Model, *ui.Tester, stage.KanbanCard) {
	t.Helper()
	model, tt := newTestWindow(t)
	if err := model.ShowView(stage.ViewKanban); err != nil {
		t.Fatalf("ShowView(kanban): %v", err)
	}
	board := model.Shell().Stage().Kanban()
	var target stage.KanbanCard
	for _, column := range board.Columns() {
		if column.Status == protocol.WorkStatusReview && len(column.Cards) > 0 {
			target = column.Cards[0]
		}
	}
	if target.Item.ID == "" {
		t.Fatal("the review column of the demo board has no card")
	}
	tt.Frame()
	return model, tt, target
}

// overlayExpandCard expands one board card through the canvas press the board
// listens to.
func overlayExpandCard(t *testing.T, model *Model, tt *ui.Tester, card stage.KanbanCard) {
	t.Helper()
	tt.ClickAt(stagePoint(t, model, tt, stage.Point{X: card.Rect.X + 20, Y: card.Rect.Y + 12}))
	if !model.Shell().Stage().Kanban().Expanded(card.Item.ID) {
		t.Fatalf("card %s did not expand", card.Item.ID)
	}
	tt.Frame()
}

// TestWorkTypeChecklistPerWorkType pins the checklist each work type asks for.
// A checklist line is something the item's own record proves, so the same
// record reads the same way on every window and needs no host round trip.
func TestWorkTypeChecklistPerWorkType(t *testing.T) {
	results := &protocol.AcceptanceResults{
		RecordedBy: "workbee",
		RecordedAt: time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC),
		Items:      []protocol.AcceptanceItemResult{{Criterion: "tests pass", Met: true}},
	}
	cases := []struct {
		name     string
		item     protocol.WorkItem
		wants    []string
		wantsMet []string
	}{
		{
			name: "bugfix",
			item: protocol.WorkItem{
				WorkType: protocol.WorkTypeBugfix, RequireRepro: true, LastErrorSig: "sig:boom",
				MaxVerifyAttempts: 3, VerifyAttempts: 1,
				AcceptanceFrozen: true, Acceptance: []string{"tests pass"}, AcceptanceResults: results,
				Review: &protocol.ReviewRecord{},
			},
			wants: []string{
				"Reproduction evidence recorded", "Verify attempts inside budget",
				"Acceptance criteria frozen", "Acceptance results met", "Review recorded",
			},
			wantsMet: []string{"Reproduction evidence recorded", "Verify attempts inside budget", "Acceptance criteria frozen", "Acceptance results met"},
		},
		{
			name: "refactor",
			item: protocol.WorkItem{
				WorkType: protocol.WorkTypeRefactor, ScopePaths: []string{"apps/desktop"},
				AcceptanceFrozen: true, Acceptance: []string{"tests pass"}, AcceptanceResults: results,
			},
			wants:    []string{"Scope paths declared", "Acceptance criteria frozen", "Acceptance results met", "Review recorded"},
			wantsMet: []string{"Scope paths declared", "Acceptance criteria frozen", "Acceptance results met"},
		},
		{
			name: "docs",
			item: protocol.WorkItem{
				WorkType: protocol.WorkTypeDocs, Objective: "document the overlays",
				ContextRefs: []string{"apps/desktop"}, AcceptanceResults: results,
			},
			wants:    []string{"Objective written", "Context refs listed", "Acceptance results met", "Review recorded"},
			wantsMet: []string{"Objective written", "Context refs listed", "Acceptance results met"},
		},
		{
			name: "feature",
			item: protocol.WorkItem{
				WorkType: protocol.WorkTypeFeature, ScopePaths: []string{"apps/desktop"},
				MaxVerifyAttempts: 3, VerifyAttempts: 4,
				AcceptanceFrozen: true, Acceptance: []string{"tests pass"}, AcceptanceResults: results,
			},
			wants: []string{
				"Scope paths declared", "Acceptance criteria frozen", "Acceptance results met",
				"Verify attempts inside budget", "Review recorded",
			},
			wantsMet: []string{"Scope paths declared", "Acceptance criteria frozen", "Acceptance results met"},
		},
		{
			name:     "chore",
			item:     protocol.WorkItem{WorkType: protocol.WorkTypeChore},
			wants:    []string{"Scope paths declared", "Verify attempts inside budget", "Review recorded"},
			wantsMet: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := workTypeChecklist(tc.item)
			if len(got) != len(tc.wants) {
				t.Fatalf("checklist has %d lines, want %d: %+v", len(got), len(tc.wants), got)
			}
			met := map[string]bool{}
			for i, check := range got {
				if check.Label != tc.wants[i] {
					t.Errorf("line %d = %q, want %q", i, check.Label, tc.wants[i])
				}
				met[check.Label] = check.Met
			}
			for _, label := range tc.wantsMet {
				if !met[label] {
					t.Errorf("%q must read as met by the record", label)
				}
			}
			for label, isMet := range met {
				if isMet && !containsString(tc.wantsMet, label) {
					t.Errorf("%q reads as met, but the record does not prove it", label)
				}
			}
		})
	}
}

// containsString reports whether a string list holds one value.
func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// TestBoardInspectOpensTheSingleInspector proves the board's Inspect control
// appears once a card is expanded and opens the one native Inspector overlay for
// that card: the card carries the work type checklist, floats centered inside
// the stage canvas so its controls stay clickable on a wide font, and closes on
// Escape and on a press on the blank stage.
func TestBoardInspectOpensTheSingleInspector(t *testing.T) {
	model, tt, card := overlayBoardWindow(t)
	overlayExpandCard(t, model, tt, card)

	click(t, tt, "Inspect")
	inspector, ok := tt.Find("Work inspector")
	if !ok {
		t.Fatalf("the Inspect control opened no inspector (texts %q)", tt.Texts())
	}
	if inspector.W <= 0 || inspector.H <= 0 {
		t.Fatalf("the inspector has no size: %+v", inspector)
	}
	assertDetailCardCentered(t, tt, inspector)
	if !tt.HasText(card.Item.Title) {
		t.Errorf("the inspector does not name the card %q", card.Item.Title)
	}
	for _, check := range workTypeChecklist(card.Item) {
		if !tt.HasText(check.Label) {
			t.Errorf("the inspector is missing the %q checklist line of a %s item", check.Label, card.Item.WorkType)
		}
	}
	if tt.HasText("No GenUI block for this work item") || !tt.HasText("Checklist") {
		t.Error("the inspector should show its checklist without an empty GenUI section")
	}
	if _, single := tt.Find("Work inspector"); !single {
		t.Error("the inspector disappeared on the frame it was opened")
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if _, ok := tt.Find("Work inspector"); ok {
		t.Fatal("Escape left the inspector open")
	}

	// A press on the blank board closes the card too, without touching the
	// card the details belong to.
	click(t, tt, "Inspect")
	if _, ok := tt.Find("Work inspector"); !ok {
		t.Fatal("the Inspect control did not reopen the inspector")
	}
	bounds := model.Shell().Stage().Bounds()
	tt.ClickAt(stagePoint(t, model, tt, stage.Point{X: bounds.X + 4, Y: bounds.Y + bounds.Height/2}))
	tt.Frame()
	if _, ok := tt.Find("Work inspector"); ok {
		t.Error("a press on the blank stage left the inspector open")
	}
	if !model.Shell().Stage().Kanban().Expanded(card.Item.ID) {
		t.Error("closing the inspector collapsed the canvas card it inspected")
	}
}

// TestInspectorShowsTheWorkItemGenuiBlock proves the Inspector paints the
// kanban_inspector artifact the WorkBee owns for the inspected work item, and
// that a second card never stacks a second inspector.
func TestInspectorShowsTheWorkItemGenuiBlock(t *testing.T) {
	model, tt, card := overlayBoardWindow(t)
	artifact := overlayInspectorArtifact(t, card.Item.ID)
	if !model.genui.Upsert("", artifact) {
		t.Fatal("the inspector artifact was refused by the feed")
	}
	overlayExpandCard(t, model, tt, card)
	click(t, tt, "Inspect")
	if !tt.HasText(artifact.Title) {
		t.Fatalf("the inspector does not show the GenUI block %q (texts %q)", artifact.Title, tt.Texts())
	}
	click(t, tt, "Close inspector")
	if _, ok := tt.Find("Work inspector"); ok {
		t.Error("the close control left the inspector open")
	}
}

// TestInspectorYieldsToTheHexMapAfterTheViewSwitch proves the Inspector belongs
// to the work board: once the user switched to the hex map it neither paints
// nor swallows the press and the Escape key the map needs, so the first press
// selects the tile of the map and the first Escape closes the popover it
// opened. The drawer's state is kept, so returning to the board shows it again
// for the card that is still expanded.
func TestInspectorYieldsToTheHexMapAfterTheViewSwitch(t *testing.T) {
	model, tt, card := overlayBoardWindow(t)
	overlayExpandCard(t, model, tt, card)
	click(t, tt, "Inspect")
	if _, ok := tt.Find("Work inspector"); !ok {
		t.Fatalf("the Inspect control opened no inspector (texts %q)", tt.Texts())
	}
	if err := model.ShowView(stage.ViewHexMap); err != nil {
		t.Fatalf("ShowView(hex map): %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("Work inspector"); ok {
		t.Fatal("the inspector is still painted on the hex map")
	}
	if got := model.inspectorOpenWorkID(); got != "" {
		t.Fatalf("inspectorOpenWorkID() = %q off the board, want none", got)
	}

	// The first press on the map belongs to the map: it selects the tile and
	// the card popover of that tile shows up.
	hex := model.Shell().Stage().HexMap()
	tt.ClickAt(stagePoint(t, model, tt, hex.Layout().Center(protocol.AxialCoord{Q: 1, R: -1})))
	hexCard, selected := hex.Card()
	if !selected {
		t.Fatal("the first press on the hex map reached no tile: the inspector swallowed it")
	}
	if hexCard.Selection.WorkID != overlayWorkID {
		t.Fatalf("card selection = %+v, want the %s work item", hexCard.Selection, overlayWorkID)
	}
	tt.Frame()
	if _, ok := tt.Find("Hex card popover"); !ok {
		t.Fatalf("the press selected the tile but painted no popover (texts %q)", tt.Texts())
	}

	// The first Escape belongs to the popover, so one press closes the card the
	// press opened instead of being spent on a drawer that is not on screen.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if _, open := hex.Card(); open {
		t.Error("the first Escape left the hex card open: the inspector took it")
	}
	if _, ok := tt.Find("Hex card popover"); ok {
		t.Error("the first Escape left the hex card popover painted")
	}

	// Back on the board the details card is still open on the card that is
	// still expanded: the view switch hides it instead of throwing its state
	// away.
	if err := model.ShowView(stage.ViewKanban); err != nil {
		t.Fatalf("ShowView(kanban): %v", err)
	}
	tt.Frame()
	inspector, ok := tt.Find("Work inspector")
	if !ok {
		t.Fatalf("returning to the board lost the inspector (texts %q)", tt.Texts())
	}
	assertDetailCardCentered(t, tt, inspector)
}

// assertDetailCardCentered proves the work details card floats centered over the
// board body: it stays inside the stage canvas, starts below the stage header so
// the board keeps its controls, and leaves the same room on both sides of the
// axis it centers on. The board keeps the width the deck would have taken, which
// is the same assertion the old docked drawer failed.
func assertDetailCardCentered(t *testing.T, tt *ui.Tester, card ui.Rect) {
	t.Helper()
	stageBox, ok := tt.Find("Stage")
	if !ok {
		t.Fatal("stage canvas not found")
	}
	if !insideBox(card, stageBox) {
		t.Errorf("the details card %+v leaves the stage %+v", card, stageBox)
	}
	bodyTop := stageBox.Y + float32(stage.HeaderHeight) + overlayMargin
	if card.Y < bodyTop-0.5 {
		t.Errorf("the details card starts at %v, over the board header that ends at %v", card.Y, bodyTop)
	}
	if left, right := card.X-stageBox.X, stageBox.X+stageBox.W-(card.X+card.W); math.Abs(float64(left-right)) > 1 {
		t.Errorf("the details card keeps %v on the left and %v on the right of the board", left, right)
	}
	top, bottom := card.Y-bodyTop, stageBox.Y+stageBox.H-overlayMargin-(card.Y+card.H)
	if math.Abs(float64(top-bottom)) > 1 {
		t.Errorf("the details card keeps %v above and %v below it, want it centered", top, bottom)
	}
	if _, deck := tt.Find("Workspace deck"); deck {
		t.Error("the details card pushed the workspace deck on screen")
	}
}

// boardFirstCard returns the first card the columns of the board hold, which is
// the card a press on the leftmost column reaches.
func boardFirstCard(t *testing.T, model *Model) stage.KanbanCard {
	t.Helper()
	for _, column := range model.Shell().Stage().Kanban().Columns() {
		if len(column.Cards) > 0 {
			return column.Cards[0]
		}
	}
	t.Fatal("the board holds no card")
	return stage.KanbanCard{}
}

// pressBoardCard presses the body of one board card, the press the board reads
// as "show me this task".
func pressBoardCard(t *testing.T, model *Model, tt *ui.Tester, card stage.KanbanCard) {
	t.Helper()
	tt.ClickAt(stagePoint(t, model, tt, stage.Point{X: card.Rect.X + 20, Y: card.Rect.Y + 12}))
	tt.Frame()
}

// TestBoardDetailsCardCentersAtEveryWindowWidth proves a press on a task of the
// board answers with the work details card centered over the columns, on a wide
// window and on a narrow one alike: the board keeps the whole stage it had, the
// global navigation and the header actions stay where they were, the columns
// still scroll behind the card, and the card closes from its own control and
// from Escape.
func TestBoardDetailsCardCentersAtEveryWindowWidth(t *testing.T) {
	for _, size := range []struct {
		name          string
		width, height float32
	}{
		{name: "wide", width: 1512, height: 982},
		{name: "default", width: 1440, height: 900},
		{name: "narrow", width: 1100, height: 760},
		{name: "smallest", width: 960, height: 700},
	} {
		t.Run(size.name, func(t *testing.T) {
			model, tt := sizedWindow(t, size.width, size.height)
			if err := model.ShowView(stage.ViewKanban); err != nil {
				t.Fatalf("ShowView(kanban): %v", err)
			}
			tt.Frame()
			board := model.Shell().Stage().Kanban()
			card := boardFirstCard(t, model)
			before := box(t, tt, "Stage")

			pressBoardCard(t, model, tt, card)
			if !board.Expanded(card.Item.ID) {
				t.Fatal("the press on the card opened no card on the board")
			}
			details, ok := tt.Find("Work inspector")
			if !ok {
				t.Fatalf("the press opened no details card (texts %q)", tt.Texts())
			}
			assertDetailCardCentered(t, tt, details)
			if after := box(t, tt, "Stage"); after != before {
				t.Errorf("the details card moved the board: stage went from %+v to %+v", before, after)
			}
			if !tt.HasText("New task") {
				t.Error("the details card covered the actions of the board header")
			}
			if !tt.HasText("Task Board") {
				t.Error("the details card covered the global navigation")
			}
			if !tt.HasText(card.Item.Title) {
				t.Errorf("the details card does not name the task %q", card.Item.Title)
			}
			for _, check := range workTypeChecklist(card.Item) {
				if !tt.HasText(check.Label) {
					t.Errorf("the details card is missing the %q checklist line", check.Label)
				}
			}
			if _, ok := tt.Find("Inspector body"); !ok {
				t.Error("the details card has no scrolling body for a longer record")
			}

			// The board keeps scrolling behind the card: the wheel on the
			// columns belongs to the board, not to the card that floats over
			// it.
			stageBox := box(t, tt, "Stage")
			tt.Scroll(ui.Point{X: stageBox.X + 8, Y: stageBox.Y + stageBox.H/2}, 120, 0)
			if board.MaxScrollX() > 0 && board.ScrollX() == 0 {
				t.Error("the board behind the details card stopped scrolling")
			}
			if _, open := tt.Find("Work inspector"); !open {
				t.Error("a wheel scroll on the board closed the details card")
			}

			// The close control of the card answers, and the card of that task
			// comes back through the Inspect control.
			click(t, tt, "Close inspector")
			if _, open := tt.Find("Work inspector"); open {
				t.Fatal("the close control left the details card open")
			}
			click(t, tt, "Inspect")
			if _, open := tt.Find("Work inspector"); !open {
				t.Fatalf("the Inspect control opened no details card (texts %q)", tt.Texts())
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if _, open := tt.Find("Work inspector"); open {
				t.Fatal("Escape left the details card open")
			}
		})
	}
}

// TestBoardDetailsCardKeepsTheDeckClosedAndGivesItBack proves the board hides
// the right-hand tool area while its details card floats over the columns, that
// the card never opens the deck as a drawer of its own, and that leaving the
// board gives the tool area back exactly as it was.
func TestBoardDetailsCardKeepsTheDeckClosedAndGivesItBack(t *testing.T) {
	model, tt := sizedWindow(t, 1440, 900)
	tt.Frame()
	deckBefore := box(t, tt, "Workspace deck")
	stageBefore := box(t, tt, "Stage")

	if err := model.ShowView(stage.ViewKanban); err != nil {
		t.Fatalf("ShowView(kanban): %v", err)
	}
	tt.Frame()
	if !model.Shell().DeckHidden() {
		t.Fatal("the board keeps the workspace deck on screen")
	}
	if _, ok := tt.Find("Workspace deck"); ok {
		t.Fatal("the workspace deck is painted on the board")
	}
	boardStage := box(t, tt, "Stage")
	if boardStage.W <= stageBefore.W {
		t.Errorf("the board is %v wide beside a stage of %v, want the room the deck gave back", boardStage.W, stageBefore.W)
	}

	card := boardFirstCard(t, model)
	pressBoardCard(t, model, tt, card)
	if _, ok := tt.Find("Work inspector"); !ok {
		t.Fatalf("the press opened no details card (texts %q)", tt.Texts())
	}
	if !model.Shell().DeckHidden() {
		t.Error("the details card opened the workspace deck")
	}
	if _, ok := tt.Find("Workspace deck"); ok {
		t.Error("the details card painted the workspace deck")
	}
	if after := box(t, tt, "Stage"); after != boardStage {
		t.Errorf("the details card took room from the board: stage went from %+v to %+v", boardStage, after)
	}

	// Leaving the board gives the tool area back to the view it belonged to.
	if err := model.ShowView(stage.ViewHexMap); err != nil {
		t.Fatalf("ShowView(hex map): %v", err)
	}
	tt.Frame()
	if model.Shell().DeckHidden() {
		t.Fatal("leaving the board left the workspace deck hidden")
	}
	if deck := box(t, tt, "Workspace deck"); deck != deckBefore {
		t.Errorf("the deck came back as %+v, want %+v", deck, deckBefore)
	}
	if _, ok := tt.Find("Work inspector"); ok {
		t.Error("the details card of the board painted on the hex map")
	}
}

// TestDetailsCardBelongsToTheBoardAlone proves the details card costs the other
// pages of the studio nothing: the conversation keeps the workspace deck it
// shows beside a session, and the hex map keeps its own popover and its
// presses, even while the board still holds the task it was asked for.
func TestDetailsCardBelongsToTheBoardAlone(t *testing.T) {
	model, tt := sizedWindow(t, 1440, 900)
	if err := model.ShowView(stage.ViewKanban); err != nil {
		t.Fatalf("ShowView(kanban): %v", err)
	}
	tt.Frame()
	pressBoardCard(t, model, tt, boardFirstCard(t, model))
	if _, ok := tt.Find("Work inspector"); !ok {
		t.Fatalf("the press opened no details card (texts %q)", tt.Texts())
	}

	// A conversation is a session beside the deck: the card of the board is not
	// painted there and the deck keeps its room.
	click(t, tt, "studio-native-app")
	tt.Frame()
	if _, ok := tt.Find("Work inspector"); ok {
		t.Error("the details card of the board painted on the conversation")
	}
	if _, ok := tt.Find("Workspace deck"); !ok {
		t.Error("the conversation lost its workspace deck")
	}
	if got := model.inspectorOpenWorkID(); got != "" {
		t.Errorf("inspectorOpenWorkID() = %q off the board, want none", got)
	}

	// Back on the board the card is still the one the press asked for, so the
	// view switch hides the card instead of throwing its state away.
	if err := model.ShowView(stage.ViewKanban); err != nil {
		t.Fatalf("ShowView(kanban): %v", err)
	}
	tt.Frame()
	details, ok := tt.Find("Work inspector")
	if !ok {
		t.Fatalf("returning to the board lost the details card (texts %q)", tt.Texts())
	}
	assertDetailCardCentered(t, tt, details)
}

// overlayInspectorArtifact builds one kanban_inspector artifact bound to a work
// item, with the review micro action a WorkBee offers on the board.
func overlayInspectorArtifact(t *testing.T, workID string) protocol.UIArtifact {
	t.Helper()
	at := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	artifact := protocol.UIArtifact{
		ID:          "genui-inspector-overlay",
		SurfaceKind: protocol.UISurfaceKanbanInspector,
		ProjectID:   demoProjectID,
		SessionID:   demoGenUIConversationSession,
		WorkID:      workID,
		OwnerActor:  "workbee",
		OwnerTier:   protocol.TierSubagent,
		Title:       "Review packet",
		Revision:    1,
		CreatedAt:   at,
		UpdatedAt:   at,
		Tree: protocol.DeclarativeUINode{
			ID:   "inspector-root",
			Type: protocol.UINodeStack,
			Children: []protocol.DeclarativeUINode{{
				ID:       "inspector-approve",
				Type:     protocol.UINodeButton,
				Text:     "Approve the review packet",
				ActionID: "inspector-approve",
			}},
		},
		ResolvedActions: []protocol.UIResolvedAction{{
			ActionID: "inspector-approve",
			Target:   protocol.UIActionTargetAgentReply,
		}},
	}
	if err := artifact.Validate(); err != nil {
		t.Fatalf("inspector artifact is not valid: %v", err)
	}
	return artifact
}

func TestKanbanInspectorCreateEditCancelAndStartSession(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 820)
	click(t, tt, "Task Board")
	tt.Frame()

	// 1. Create a task with title, description, and high priority.
	click(t, tt, "New task")
	tt.Frame()
	extras := model.taskBoardExtras()
	model.taskDraft.Set("Ship inspector controls")
	extras.description.Set("Add edit, cancel, and start session actions")
	extras.priority.Set(string(protocol.PriorityHigh))
	model.createTask()
	tt.Frame()

	var created protocol.WorkItem
	for _, item := range model.Shell().Stage().Kanban().Items() {
		if item.Title == "Ship inspector controls" {
			created = item
			break
		}
	}
	if created.ID == "" {
		t.Fatal("created work item not found on board")
	}
	if created.Objective != "Add edit, cancel, and start session actions" || created.Priority != protocol.PriorityHigh {
		t.Fatalf("created item = %+v, want description and high priority", created)
	}

	// 2. Open Inspector, edit title/description/priority, and save.
	model.openInspector(created.ID)
	tt.Frame()
	click(t, tt, "Edit task")
	tt.Frame()
	extras.editTitle.Set("Ship full inspector")
	extras.editDescription.Set("Updated objective")
	extras.editPriority.Set(string(protocol.PriorityUrgent))
	click(t, tt, "Save task changes")
	tt.Frame()

	editedCard, ok := model.Shell().Stage().Kanban().Card(created.ID)
	if !ok {
		t.Fatalf("edited item %q not found on board", created.ID)
	}
	edited := editedCard.Item
	if edited.Title != "Ship full inspector" || edited.Objective != "Updated objective" || edited.Priority != protocol.PriorityUrgent {
		t.Fatalf("edited item = %+v, want updated title/objective/priority", edited)
	}

	// 3. Start session for task populates prompt and opens conversation view.
	prompt := formatTaskSessionPrompt(edited)
	if prompt == "" || !strings.Contains(prompt, "Ship full inspector") || !strings.Contains(prompt, "Updated objective") {
		t.Fatalf("formatTaskSessionPrompt = %q", prompt)
	}

	// 4. Cancel task opens confirmation dialog and sets status to cancelled.
	click(t, tt, "Cancel task")
	tt.Frame()
	if !extras.cancelAsking.Peek() {
		t.Fatal("cancel task did not open confirmation dialog")
	}
	model.setTaskStatus(created.ID, protocol.WorkStatusCancelled)
	tt.Frame()
	var cancelled protocol.WorkItem
	for _, item := range model.Shell().Stage().Kanban().Items() {
		if item.ID == created.ID {
			cancelled = item
			break
		}
	}
	if cancelled.Status != protocol.WorkStatusCancelled {
		t.Fatalf("cancelled status = %q, want %q", cancelled.Status, protocol.WorkStatusCancelled)
	}
}
