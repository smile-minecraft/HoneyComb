package stage

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestKanbanUnassignedCardsCollapseInWaterfall checks that unassigned cards
// with no acceptance criteria collapse their empty footer so column cards pack
// tightly in a variable-height waterfall, while #Feature chips use a squarer
// rounded rectangle and acceptance progress includes a check-badge icon.
func TestKanbanUnassignedCardsCollapseInWaterfall(t *testing.T) {
	board := NewKanbanView()
	board.SetBounds(Rect{X: 0, Y: 0, Width: 960, Height: 700})
	board.Apply([]protocol.WorkItem{
		{
			ID:       "open-unassigned-1",
			Title:    "Short unassigned",
			Status:   protocol.WorkStatusOpen,
			Risk:     protocol.RiskMedium,
			Priority: protocol.PriorityHigh,
			WorkType: protocol.WorkTypeFeature,
		},
		{
			ID:       "open-unassigned-2",
			Title:    "Second unassigned",
			Status:   protocol.WorkStatusOpen,
			Risk:     protocol.RiskLow,
			Priority: protocol.PriorityNormal,
			WorkType: protocol.WorkTypeFeature,
		},
		{
			ID:         "prog-assigned",
			Title:      "Short assigned",
			Status:     protocol.WorkStatusInProgress,
			Owner:      "gemini",
			Risk:       protocol.RiskMedium,
			Priority:   protocol.PriorityHigh,
			WorkType:   protocol.WorkTypeFeature,
			Acceptance: []string{"first check", "second check"},
		},
	})

	unassigned1, ok := board.Card("open-unassigned-1")
	if !ok {
		t.Fatal("missing open-unassigned-1 card")
	}
	unassigned2, ok := board.Card("open-unassigned-2")
	if !ok {
		t.Fatal("missing open-unassigned-2 card")
	}
	assigned, ok := board.Card("prog-assigned")
	if !ok {
		t.Fatal("missing prog-assigned card")
	}

	wantDelta := kanbanCardRowGap + kanbanCardAvatar
	if got := assigned.Rect.Height - unassigned1.Rect.Height; got != wantDelta {
		t.Fatalf("assigned height %.1f - unassigned height %.1f = %.1f, want %.1f",
			assigned.Rect.Height, unassigned1.Rect.Height, got, wantDelta)
	}
	if gap := unassigned2.Rect.Y - unassigned1.Rect.Bottom(); gap != kanbanCardGap {
		t.Fatalf("waterfall card gap = %.1f, want %.1f", gap, kanbanCardGap)
	}

	if got := kanbanCardCommands(unassigned2); len(commandsWithTag(got, "kanban.card.priority")) != 0 || len(commandsWithTag(got, "kanban.card.risk")) != 0 {
		t.Fatal("ordinary card has redundant labels")
	}
	assigned.Expanded = true
	assigned.Rect.Height = kanbanCardHeight(assigned)
	cmds := kanbanCardCommands(assigned)
	var sawRiskChip, sawPriorityChip, sawTypeChip, sawProgressIcon bool
	for _, cmd := range cmds {
		switch cmd.Tag {
		case "kanban.card.risk":
			sawRiskChip = true
			if cmd.CornerRadius != kanbanChipCorner {
				t.Fatalf("kanban.card.risk corner radius = %.1f, want %.1f", cmd.CornerRadius, kanbanChipCorner)
			}
		case "kanban.card.priority":
			sawPriorityChip = true
			if cmd.CornerRadius != kanbanChipCorner {
				t.Fatalf("kanban.card.priority corner radius = %.1f, want %.1f", cmd.CornerRadius, kanbanChipCorner)
			}
		case "kanban.card.type":
			sawTypeChip = true
			if cmd.CornerRadius != kanbanChipCorner {
				t.Fatalf("kanban.card.type corner radius = %.1f, want %.1f", cmd.CornerRadius, kanbanChipCorner)
			}
		case "kanban.card.progress.icon":
			sawProgressIcon = true
		}
	}
	if !sawRiskChip || !sawPriorityChip || !sawTypeChip {
		t.Fatalf("missing chip commands: risk=%v priority=%v type=%v", sawRiskChip, sawPriorityChip, sawTypeChip)
	}
	if !sawProgressIcon {
		t.Fatal("missing kanban.card.progress.icon command for acceptance counter")
	}
}
