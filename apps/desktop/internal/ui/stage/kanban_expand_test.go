package stage

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestKanbanExpandedCardIsTheLastOneTheUserOpened pins which card the board's
// single Inspector names. The board opens one native overlay, so the card the
// user expanded last is the one it inspects, not the first one column order
// happens to lay out.
func TestKanbanExpandedCardIsTheLastOneTheUserOpened(t *testing.T) {
	view := newTestKanban(t)
	if card, ok := view.ExpandedCard(); ok {
		t.Fatalf("a board with no expanded card names %q", card.Item.ID)
	}
	// task-c sits in the review column and task-a in the open column, so the
	// order of the presses and the column order of the board disagree.
	if !view.ToggleCard("task-c") {
		t.Fatal("task-c is not on the board")
	}
	if card, ok := view.ExpandedCard(); !ok || card.Item.ID != "task-c" {
		t.Fatalf("ExpandedCard = %q, %v, want task-c", card.Item.ID, ok)
	}
	// task-a is the first card column order lays out, so naming it proves the
	// board follows the card the user opened last instead of the layout order.
	if !view.ToggleCard("task-a") {
		t.Fatal("task-a is not on the board")
	}
	if card, ok := view.ExpandedCard(); !ok || card.Item.ID != "task-a" {
		t.Fatalf("ExpandedCard = %q, %v, want task-a", card.Item.ID, ok)
	}
	// Collapsing a card that is not the last one opened leaves the Inspector on
	// the card the user opened last.
	if !view.ToggleCard("task-c") {
		t.Fatal("task-c is not on the board")
	}
	if card, ok := view.ExpandedCard(); !ok || card.Item.ID != "task-a" {
		t.Fatalf("ExpandedCard = %q, %v, want task-a while it is still open", card.Item.ID, ok)
	}
	// Reopening it makes it the card the Inspector names again.
	if !view.ToggleCard("task-c") {
		t.Fatal("task-c is not on the board")
	}
	if card, ok := view.ExpandedCard(); !ok || card.Item.ID != "task-c" {
		t.Fatalf("ExpandedCard = %q, %v, want task-c", card.Item.ID, ok)
	}
	// Collapsing the last opened card falls back to the card still open.
	if !view.ToggleCard("task-c") {
		t.Fatal("task-c is not on the board")
	}
	if card, ok := view.ExpandedCard(); !ok || card.Item.ID != "task-a" {
		t.Fatalf("ExpandedCard = %q, %v, want task-a once task-c collapsed", card.Item.ID, ok)
	}
	if !view.ToggleCard("task-a") {
		t.Fatal("task-a is not on the board")
	}
	if card, ok := view.ExpandedCard(); ok {
		t.Fatalf("ExpandedCard = %q, want no card once the last one collapsed", card.Item.ID)
	}
}

// TestKanbanExpandedCardSkipsACardTheBoardDropped proves the Inspector never
// names a card the board no longer lays out: the last expanded card leaving the
// board falls back to a card that is still open and still on screen.
func TestKanbanExpandedCardSkipsACardTheBoardDropped(t *testing.T) {
	view := newTestKanban(t)
	view.ToggleCard("task-c")
	view.ToggleCard("task-a")
	kept := make([]protocol.WorkItem, 0, len(testWorkItems()))
	for _, item := range testWorkItems() {
		if item.ID != "task-a" {
			kept = append(kept, item)
		}
	}
	view.Apply(kept)
	card, ok := view.ExpandedCard()
	if !ok || card.Item.ID != "task-c" {
		t.Fatalf("ExpandedCard = %q, %v, want the task-c card the board still holds", card.Item.ID, ok)
	}
}
