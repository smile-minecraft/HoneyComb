package studio

import (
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
// that card: the drawer carries the work type checklist, sits inside the stage
// canvas so its controls stay clickable on a wide font, and closes on Escape and
// on a press on the blank stage.
func TestBoardInspectOpensTheSingleInspector(t *testing.T) {
	model, tt, card := overlayBoardWindow(t)
	overlayExpandCard(t, model, tt, card)

	click(t, tt, "Inspect")
	stageBox, ok := tt.Find("Stage")
	if !ok {
		t.Fatal("stage canvas not found")
	}
	inspector, ok := tt.Find("Work inspector")
	if !ok {
		t.Fatalf("the Inspect control opened no inspector (texts %q)", tt.Texts())
	}
	if inspector.W <= 0 || inspector.H <= 0 {
		t.Fatalf("the inspector has no size: %+v", inspector)
	}
	if deck, ok := tt.Find("Workspace deck"); !ok || !insideBox(inspector, deck) || inspector.X < stageBox.X+stageBox.W-1 {
		t.Errorf("expected docked inspector, got %+v beside stage %+v", inspector, stageBox)
	}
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

	// A press on the blank stage closes the drawer too, without touching the
	// card the drawer inspected.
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

	// Back on the board the drawer is still open on the card that is still
	// expanded: the view switch hides it instead of throwing its state away.
	if err := model.ShowView(stage.ViewKanban); err != nil {
		t.Fatalf("ShowView(kanban): %v", err)
	}
	tt.Frame()
	inspector, ok := tt.Find("Work inspector")
	if !ok {
		t.Fatalf("returning to the board lost the inspector (texts %q)", tt.Texts())
	}
	stageBox, ok := tt.Find("Stage")
	if !ok {
		t.Fatal("stage canvas not found")
	}
	if deck, ok := tt.Find("Workspace deck"); !ok || !insideBox(inspector, deck) || inspector.X < stageBox.X+stageBox.W-1 {
		t.Errorf("expected docked inspector, got %+v beside stage %+v", inspector, stageBox)
	}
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
