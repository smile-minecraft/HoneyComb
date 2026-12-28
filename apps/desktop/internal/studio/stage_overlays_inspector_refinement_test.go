package studio

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// longInspectorTitle is a work item title that is longer than one line of the
// Inspector drawer, so the drawer has to wrap it instead of cutting it off.
const longInspectorTitle = "Keep every checklist demand of a long work item readable on the drawer of the work board"

// inspectorOnBoard opens a clean window holding one work item, expands its card
// on the board and opens the Inspector for that card.
func inspectorOnBoard(t *testing.T, item protocol.WorkItem) (*Model, *ui.Tester) {
	t.Helper()
	model := standaloneWindow(t)
	model.Shell().ApplyWorkItems([]protocol.WorkItem{item})
	if err := model.ShowView(stage.ViewKanban); err != nil {
		t.Fatalf("ShowView(kanban): %v", err)
	}
	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)
	tt.Frame()
	var target stage.KanbanCard
	for _, column := range model.Shell().Stage().Kanban().Columns() {
		if len(column.Cards) > 0 {
			target = column.Cards[0]
		}
	}
	if target.Item.ID == "" {
		t.Fatalf("the board holds no card for %q", item.Title)
	}
	overlayExpandCard(t, model, tt, target)
	click(t, tt, "Inspect")
	if _, ok := tt.Find("Work inspector"); !ok {
		t.Fatalf("the Inspect control opened no inspector (texts %q)", tt.Texts())
	}
	return model, tt
}

// inspectorMetResults records every acceptance criterion as met, which is the
// one acceptance record the checklist of every work type reads the same way.
func inspectorMetResults() *protocol.AcceptanceResults {
	return &protocol.AcceptanceResults{
		RecordedBy: "workbee",
		RecordedAt: time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC),
		Items:      []protocol.AcceptanceItemResult{{Criterion: "tests pass", Met: true}},
	}
}

// TestInspectorChecklistDrawsItsStateAndKeepsItsRowsApart proves the checklist
// of the Inspector reads as a list of states: the box of a row is drawn instead
// of being spelled with brackets, the state of the row is read aloud, and the
// rows keep room between them so a wrapped demand is not read as the next row.
func TestInspectorChecklistDrawsItsStateAndKeepsItsRowsApart(t *testing.T) {
	item := protocol.WorkItem{
		ID: "inspector-rows", ProjectID: "honeycomb", Kind: protocol.WorkKindTask,
		WorkType: protocol.WorkTypeFeature, Title: "Draw the checklist state",
		Status: protocol.WorkStatusReview, Priority: protocol.PriorityNormal,
		ScopePaths: []string{"apps/desktop"}, MaxVerifyAttempts: 3, VerifyAttempts: 1,
		AcceptanceFrozen: true, Acceptance: []string{"tests pass"},
		AcceptanceResults: inspectorMetResults(),
	}
	_, tt := inspectorOnBoard(t, item)

	checks := workTypeChecklist(item)
	for _, text := range tt.Texts() {
		if strings.Contains(text, "[ ]") || strings.Contains(text, "[x]") || strings.Contains(text, "[X]") {
			t.Errorf("the inspector still spells a check state with brackets: %q", text)
		}
	}

	met, unmet := 0, 0
	for _, info := range tt.AccessAll() {
		if info.Role != ui.RoleStatus {
			continue
		}
		switch info.Name {
		case "Met":
			met++
		case "Not met":
			unmet++
		}
	}
	wantMet, wantUnmet := 0, 0
	for _, check := range checks {
		if check.Met {
			wantMet++
		} else {
			wantUnmet++
		}
	}
	if met != wantMet || unmet != wantUnmet {
		t.Errorf("the inspector reads %d met and %d unmet rows, want %d and %d", met, unmet, wantMet, wantUnmet)
	}

	previous := ui.Rect{}
	for i, check := range checks {
		row, ok := tt.Find(check.Label)
		if !ok {
			t.Fatalf("the inspector is missing the %q checklist line (texts %q)", check.Label, tt.Texts())
		}
		if row.H < 12 {
			t.Errorf("the %q checklist line is %.1f high, want a readable line", check.Label, row.H)
		}
		if i > 0 && row.Y < previous.Y+previous.H+inspectorCheckGap-0.5 {
			t.Errorf("the %q checklist line sits %.1f below the one above it, want at least %d", check.Label, row.Y-(previous.Y+previous.H), inspectorCheckGap)
		}
		previous = row
	}
}

// TestInspectorReadsEveryWorkTypeWithALongTitle proves the drawer holds up for
// every work type of the protocol: the checklist of the type is there, the title
// of a long work item wraps instead of being cut off, and the status of the item
// is named in words rather than in the wire spelling of its enum.
func TestInspectorReadsEveryWorkTypeWithALongTitle(t *testing.T) {
	results := inspectorMetResults()
	for _, workType := range protocol.WorkTypeValues() {
		t.Run(string(workType), func(t *testing.T) {
			item := protocol.WorkItem{
				ID: "inspector-" + string(workType), ProjectID: "honeycomb", Kind: protocol.WorkKindTask,
				WorkType: workType, Title: longInspectorTitle,
				Status: protocol.WorkStatusReview, Risk: protocol.RiskHigh, Priority: protocol.PriorityHigh,
				ScopePaths: []string{"apps/desktop"}, Objective: "keep the drawer readable",
				ContextRefs: []string{"apps/desktop"}, MaxVerifyAttempts: 3, VerifyAttempts: 1,
				AcceptanceFrozen: true, Acceptance: []string{"tests pass"}, AcceptanceResults: results,
				Review: &protocol.ReviewRecord{},
			}
			_, tt := inspectorOnBoard(t, item)
			if !tt.HasText(longInspectorTitle) {
				t.Fatalf("the inspector does not name the card in full (texts %q)", tt.Texts())
			}
			for _, check := range workTypeChecklist(item) {
				if !tt.HasText(check.Label) {
					t.Errorf("the inspector is missing the %q checklist line of a %s item", check.Label, workType)
				}
			}
			title, ok := tt.Find(longInspectorTitle)
			if !ok {
				t.Fatalf("the title of the card has no box (texts %q)", tt.Texts())
			}
			heading, ok := tt.Find("Checklist")
			if !ok {
				t.Fatal("the inspector lost its Checklist heading")
			}
			if title.H < heading.H*1.6 {
				t.Errorf("the long title is %.1f high beside a %.1f heading, want it wrapped onto a second line", title.H, heading.H)
			}
			for _, want := range []string{"In review", "High risk"} {
				if !tt.HasText(want) {
					t.Errorf("the inspector does not read %q (texts %q)", want, tt.Texts())
				}
			}
		})
	}
}

// TestInspectorSkipsStatusFieldsWithoutData proves the drawer paints a chip only
// for a field the record holds: a work item that records no risk gets no risk
// chip, and no status chip is spelled out of an empty field.
func TestInspectorSkipsStatusFieldsWithoutData(t *testing.T) {
	item := protocol.WorkItem{
		ID: "inspector-bare", ProjectID: "honeycomb", Kind: protocol.WorkKindTask,
		WorkType: protocol.WorkTypeChore, Title: "Trim the chore list",
		Status: protocol.WorkStatusOpen, Priority: protocol.PriorityNormal,
	}
	_, tt := inspectorOnBoard(t, item)
	if !tt.HasText("Chore") || !tt.HasText("Open") {
		t.Errorf("the inspector does not name the work type and the status of the card (texts %q)", tt.Texts())
	}
	for _, absent := range []string{"Low risk", "Medium risk", "High risk", " risk"} {
		if hasTextWith(tt, absent) {
			t.Errorf("the inspector shows %q for a card that records no risk (texts %q)", absent, tt.Texts())
		}
	}
}
