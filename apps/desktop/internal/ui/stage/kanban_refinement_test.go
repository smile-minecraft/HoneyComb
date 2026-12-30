package stage

import (
	"fmt"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// kanbanLongAcceptanceItem returns a work item whose criteria are far longer
// than one line of a board card can hold, so an expanded card has something to
// wrap and the card under it has something to collide with.
func kanbanLongAcceptanceItem(id string, status protocol.WorkStatus) protocol.WorkItem {
	item := testWorkItem(id, status)
	item.Acceptance = []string{
		"The board reports every blocked item that scrolls past the edge of a narrow stage viewport",
		"An expanded card wraps its criteria instead of clipping them to one narrow line",
		"A wrapped criterion never overlaps the card that follows it in its column",
	}
	return item
}

// TestKanbanCardsKeepPriorityAndRiskApart proves a risky card and a high
// priority card read as two different signals: each one has a chip of its own,
// with its own tag, its own words and its own token.
func TestKanbanCardsKeepPriorityAndRiskApart(t *testing.T) {
	item := testWorkItem("task-priority", protocol.WorkStatusInProgress)
	item.Risk = protocol.RiskHigh
	item.Priority = protocol.PriorityHigh
	view := NewKanbanView()
	view.SetBounds(Rect{Width: 1400, Height: 900})
	view.Apply([]protocol.WorkItem{item})
	card := cardOf(t, view, "task-priority")
	compact := kanbanCardCommands(card)
	if len(commandsWithTag(compact, "kanban.card.type")) != 0 || len(commandsWithTag(compact, "kanban.card.priority")) != 1 || len(commandsWithTag(compact, "kanban.card.risk")) != 1 {
		t.Fatal("summary must retain high priority and high risk only")
	}
	card.Expanded = true
	card.Rect.Height = kanbanCardHeight(card)
	commands := kanbanCardCommands(card)
	assertCommandsUseTokens(t, commands)
	for _, want := range []struct {
		tag  string
		text string
	}{
		{"kanban.card.risk.label", "High risk"},
		{"kanban.card.priority.label", "High priority"},
		{"kanban.card.type.label", "Feature"},
	} {
		labels := commandsWithTag(commands, want.tag)
		if len(labels) != 1 || labels[0].Text != want.text {
			t.Fatalf("%s = %+v, want %q", want.tag, labels, want.text)
		}
	}
	risk, priority, kind := commandsWithTag(commands, "kanban.card.risk"), commandsWithTag(commands, "kanban.card.priority"), commandsWithTag(commands, "kanban.card.type")
	if len(risk) != 1 || len(priority) != 1 || len(kind) != 1 {
		t.Fatalf("chips = %d risk, %d priority, %d kind, want one of each", len(risk), len(priority), len(kind))
	}
	if risk[0].Fill == priority[0].Fill {
		t.Fatalf("the priority chip paints %q, the same as the risk chip", priority[0].Fill)
	}
	assertRectsDisjoint(t, "card chips", []Rect{risk[0].Rect, priority[0].Rect, kind[0].Rect})

	// Ordinary metadata is visible on expansion.
	plain := testWorkItem("task-plain", protocol.WorkStatusInProgress)
	plain.Risk = protocol.RiskLow
	view.Apply([]protocol.WorkItem{plain})
	if !view.ToggleCard("task-plain") {
		t.Fatal("cannot expand ordinary card")
	}
	plainCommands := kanbanCardCommands(cardOf(t, view, "task-plain"))
	if chips := commandsWithTag(plainCommands, "kanban.card.priority.label"); len(chips) != 1 || chips[0].Text != "Normal priority" {
		t.Fatalf("expected normal priority, got %v", chips)
	}
	if labels := commandsWithTag(plainCommands, "kanban.card.type.label"); len(labels) != 1 || labels[0].Text != "Feature" {
		t.Fatalf("kind label = %+v, want %q", labels, "Feature")
	}
	if labels := commandsWithTag(plainCommands, "kanban.card.risk.label"); len(labels) != 1 || labels[0].Text != "Low risk" {
		t.Fatalf("risk label = %+v, want %q", labels, "Low risk")
	}
}

// TestKanbanExpandedAcceptanceWrapsWithoutOverlappingTheNextCard proves an
// expanded card spends its room on the criteria it reads: the criterion wraps
// instead of clipping, the card grows by the wrapped lines, the card under it
// moves down instead of being overlapped, and the card stays where it stands
// and stays clickable.
func TestKanbanExpandedAcceptanceWrapsWithoutOverlappingTheNextCard(t *testing.T) {
	for _, width := range []float64{960, 1280} {
		t.Run(fmt.Sprintf("width %.0f", width), func(t *testing.T) {
			bounds := Rect{Width: width, Height: 760}
			view := NewKanbanView()
			view.SetBounds(bounds)
			view.Apply([]protocol.WorkItem{
				kanbanLongAcceptanceItem("task-long", protocol.WorkStatusInProgress),
				kanbanLongAcceptanceItem("task-next", protocol.WorkStatusInProgress),
			})
			collapsed := cardOf(t, view, "task-long")
			if !view.ToggleCard("task-long") {
				t.Fatal("task-long is not on the board")
			}
			expanded := cardOf(t, view, "task-long")
			next := cardOf(t, view, "task-next")
			if expanded.Rect.Height <= collapsed.Rect.Height {
				t.Fatalf("expanded card height = %v, want more than the collapsed %v", expanded.Rect.Height, collapsed.Rect.Height)
			}
			if expanded.Rect.X != collapsed.Rect.X || expanded.Rect.Y != collapsed.Rect.Y {
				t.Fatalf("expanding moved the card from %+v to %+v", collapsed.Rect, expanded.Rect)
			}
			if expanded.Rect.Height != kanbanCardHeight(expanded) {
				t.Fatalf("card rect height %v differs from kanbanCardHeight %v", expanded.Rect.Height, kanbanCardHeight(expanded))
			}
			if next.Rect.Y < expanded.Rect.Bottom()+kanbanCardGap-kanbanGeometryEpsilon {
				t.Fatalf("next card starts at %v, overlapping the expanded card ending at %v", next.Rect.Y, expanded.Rect.Bottom())
			}

			commands := kanbanCardCommands(expanded)
			assertCommandsUseTokens(t, commands)
			rows := commandsWithTag(commands, "kanban.card.acceptance")
			wrapped := commandsWithTag(commands, "kanban.card.acceptance.line")
			if len(rows) != len(expanded.Acceptance) {
				t.Fatalf("acceptance rows = %d, want one first line per criterion (%d)", len(rows), len(expanded.Acceptance))
			}
			if len(wrapped) == 0 {
				t.Fatal("a criterion longer than one line must wrap into a second line")
			}
			lines := append(append([]DrawCommand(nil), rows...), wrapped...)
			rects := make([]Rect, 0, len(lines))
			for _, line := range lines {
				assertRectInside(t, "acceptance line", line.Rect, expanded.Rect)
				if measured := textWidth(line.Text, line.FontSize); measured > line.Rect.Width+kanbanGeometryEpsilon {
					t.Fatalf("acceptance line %q measures %v, wider than its slot %v", line.Text, measured, line.Rect.Width)
				}
				rects = append(rects, line.Rect)
			}
			assertRectsDisjoint(t, "acceptance lines", rects)

			out := view.Click(expanded.Rect.Center())
			if !out.Handled || !out.Changed || out.Action != ActionToggleWorkCard || out.WorkID != "task-long" {
				t.Fatalf("click outcome = %+v, want toggle_work_card task-long", out)
			}
			if view.Expanded("task-long") {
				t.Fatal("the click must collapse the expanded card again")
			}
		})
	}
}
