package app

import (
	"errors"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// pendingApproval builds a pending approval card with an optional diff link.
func pendingApproval(id, diffURL string) protocol.ApprovalCard {
	return testApprovalCard(id, protocol.ApprovalStatusPending, diffURL)
}

func TestApprovalsStateApplyCardsKeepsPendingQueue(t *testing.T) {
	state := NewApprovalsState()
	if len(state.Cards()) != 0 {
		t.Fatalf("fresh queue = %d cards, want 0", len(state.Cards()))
	}
	cards := []protocol.ApprovalCard{
		pendingApproval("approval-1", "https://broker.example/diff/1"),
		testApprovalCard("approval-2", protocol.ApprovalStatusApproved, ""),
		pendingApproval("approval-3", ""),
	}
	if err := state.ApplyCards(cards); err != nil {
		t.Fatalf("ApplyCards: %v", err)
	}
	pending := state.Cards()
	if len(pending) != 2 {
		t.Fatalf("queue = %d cards, want 2", len(pending))
	}
	if pending[0].ID != "approval-1" || pending[1].ID != "approval-3" {
		t.Fatalf("queue order = %q, %q", pending[0].ID, pending[1].ID)
	}
	if got := state.Pending(); got != 2 {
		t.Fatalf("Pending = %d, want 2", got)
	}
	if card, ok := state.Card("approval-2"); ok {
		t.Fatalf("resolved card %q stayed in the queue", card.ID)
	}
	if err := state.ApplyCards([]protocol.ApprovalCard{{ID: "approval-4"}}); err == nil {
		t.Fatal("ApplyCards accepted a card without a kind")
	}
	if got := state.Pending(); got != 2 {
		t.Fatalf("Pending = %d after a rejected list, want 2", got)
	}
}

func TestApprovalsSwipePreview(t *testing.T) {
	state := NewApprovalsState()
	cases := []struct {
		name   string
		offset float64
		want   ApprovalAction
	}{
		{name: "commit right", offset: SwipeCommitThreshold, want: ApprovalApprove},
		{name: "far right", offset: SwipeCommitThreshold * 2, want: ApprovalApprove},
		{name: "short right", offset: SwipeCommitThreshold - 1, want: ApprovalCancel},
		{name: "zero", offset: 0, want: ApprovalCancel},
		{name: "short left", offset: -(SwipeCommitThreshold - 1), want: ApprovalCancel},
		{name: "commit left", offset: -SwipeCommitThreshold, want: ApprovalReject},
		{name: "far left", offset: -SwipeCommitThreshold * 3, want: ApprovalReject},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := state.SwipePreview(tc.offset); got != tc.want {
				t.Fatalf("SwipePreview(%f) = %q, want %q", tc.offset, got, tc.want)
			}
		})
	}
}

func TestApprovalsSwipeResolvesCards(t *testing.T) {
	state := NewApprovalsState()
	if err := state.ApplyCards([]protocol.ApprovalCard{
		pendingApproval("approval-1", "https://broker.example/diff/1"),
		pendingApproval("approval-2", ""),
		pendingApproval("approval-3", ""),
	}); err != nil {
		t.Fatalf("ApplyCards: %v", err)
	}

	decision, err := state.Swipe("approval-1", SwipeCommitThreshold+24)
	if err != nil {
		t.Fatalf("Swipe(approve): %v", err)
	}
	if decision.CardID != "approval-1" || decision.Action != ApprovalApprove {
		t.Fatalf("decision = %+v", decision)
	}
	if got := state.Pending(); got != 2 {
		t.Fatalf("Pending = %d after an approval, want 2", got)
	}
	if _, ok := state.Card("approval-1"); ok {
		t.Fatal("an approved card stayed in the queue")
	}

	// A swipe that stops short of the threshold changes nothing.
	decision, err = state.Swipe("approval-2", 12)
	if err != nil {
		t.Fatalf("Swipe(cancel): %v", err)
	}
	if decision.Action != ApprovalCancel {
		t.Fatalf("decision action = %q, want %q", decision.Action, ApprovalCancel)
	}
	if got := state.Pending(); got != 2 {
		t.Fatalf("Pending = %d after a cancel, want 2", got)
	}
	if got := len(state.Decisions()); got != 1 {
		t.Fatalf("Decisions = %d, want 1", got)
	}

	decision, err = state.Swipe("approval-2", -(SwipeCommitThreshold + 8))
	if err != nil {
		t.Fatalf("Swipe(reject): %v", err)
	}
	if decision.CardID != "approval-2" || decision.Action != ApprovalReject {
		t.Fatalf("decision = %+v", decision)
	}
	if got := state.Pending(); got != 1 {
		t.Fatalf("Pending = %d after a rejection, want 1", got)
	}
	decisions := state.Decisions()
	if len(decisions) != 2 || decisions[0].CardID != "approval-1" || decisions[1].CardID != "approval-2" {
		t.Fatalf("Decisions = %+v", decisions)
	}

	if _, err := state.Swipe("approval-1", SwipeCommitThreshold+1); !errors.Is(err, ErrUnknownApproval) {
		t.Fatalf("Swipe(unknown card) = %v, want %v", err, ErrUnknownApproval)
	}
}

func TestApprovalsResolveRejectsUnknownAction(t *testing.T) {
	state := NewApprovalsState()
	if err := state.ApplyCards([]protocol.ApprovalCard{
		pendingApproval("approval-1", "https://broker.example/diff/1"),
		pendingApproval("approval-2", ""),
	}); err != nil {
		t.Fatalf("ApplyCards: %v", err)
	}

	decision, err := state.Resolve("approval-1", ApprovalApprove)
	if err != nil {
		t.Fatalf("Resolve(approve): %v", err)
	}
	if decision.Action != ApprovalApprove {
		t.Fatalf("decision = %+v", decision)
	}
	decision, err = state.Resolve("approval-2", ApprovalReject)
	if err != nil {
		t.Fatalf("Resolve(reject): %v", err)
	}
	if decision.Action != ApprovalReject {
		t.Fatalf("decision = %+v", decision)
	}
	if got := state.Pending(); got != 0 {
		t.Fatalf("Pending = %d, want 0", got)
	}
	if got := len(state.Decisions()); got != 2 {
		t.Fatalf("Decisions = %d, want 2", got)
	}

	if _, err := state.Resolve("approval-1", ApprovalApprove); !errors.Is(err, ErrUnknownApproval) {
		t.Fatalf("Resolve(resolved card) = %v, want %v", err, ErrUnknownApproval)
	}
	if _, err := state.Resolve("approval-9", ApprovalApprove); !errors.Is(err, ErrUnknownApproval) {
		t.Fatalf("Resolve(unknown card) = %v, want %v", err, ErrUnknownApproval)
	}

	if err := state.ApplyCards([]protocol.ApprovalCard{pendingApproval("approval-5", "")}); err != nil {
		t.Fatalf("ApplyCards: %v", err)
	}
	cancelled, err := state.Resolve("approval-5", ApprovalCancel)
	if err != nil {
		t.Fatalf("Resolve(cancel): %v", err)
	}
	if cancelled.CardID != "approval-5" || cancelled.Action != ApprovalCancel {
		t.Fatalf("cancel decision = %+v", cancelled)
	}
	if got := state.Pending(); got != 1 {
		t.Fatalf("Pending = %d after a cancel, want 1", got)
	}
	if got := len(state.Decisions()); got != 2 {
		t.Fatalf("Decisions = %d after a cancel, want 2", got)
	}
	if _, err := state.Resolve("approval-5", ApprovalAction("delegate")); err == nil {
		t.Fatal("Resolve accepted an unknown action")
	}
}

func TestApprovalsBottomSheetDiff(t *testing.T) {
	state := NewApprovalsState()
	if err := state.ApplyCards([]protocol.ApprovalCard{
		pendingApproval("approval-1", "https://broker.example/diff/1"),
		pendingApproval("approval-2", ""),
	}); err != nil {
		t.Fatalf("ApplyCards: %v", err)
	}
	if state.Sheet().Open {
		t.Fatal("fresh sheet is open")
	}

	sheet, err := state.OpenDiff("approval-1")
	if err != nil {
		t.Fatalf("OpenDiff: %v", err)
	}
	if !sheet.Open || sheet.CardID != "approval-1" {
		t.Fatalf("sheet = %+v", sheet)
	}
	if sheet.Kind != protocol.ApprovalPRMerge {
		t.Errorf("sheet kind = %q, want %q", sheet.Kind, protocol.ApprovalPRMerge)
	}
	if sheet.Title != "Merge approval-1" {
		t.Errorf("sheet title = %q", sheet.Title)
	}
	if sheet.DiffURL != "https://broker.example/diff/1" {
		t.Errorf("sheet diff url = %q", sheet.DiffURL)
	}
	if got := state.Sheet(); !got.Open || got.CardID != "approval-1" {
		t.Fatalf("Sheet() = %+v", got)
	}

	if _, err := state.OpenDiff("approval-2"); !errors.Is(err, ErrNoDiffAvailable) {
		t.Fatalf("OpenDiff(card without diff) = %v, want %v", err, ErrNoDiffAvailable)
	}
	if got := state.Sheet(); !got.Open || got.CardID != "approval-1" {
		t.Fatalf("a rejected OpenDiff changed the sheet to %+v", got)
	}
	if _, err := state.OpenDiff("approval-9"); !errors.Is(err, ErrUnknownApproval) {
		t.Fatalf("OpenDiff(unknown card) = %v, want %v", err, ErrUnknownApproval)
	}

	state.CloseDiff()
	if state.Sheet().Open {
		t.Fatal("CloseDiff left the sheet open")
	}

	// Resolving the card under review closes its sheet.
	if _, err := state.OpenDiff("approval-1"); err != nil {
		t.Fatalf("OpenDiff: %v", err)
	}
	if _, err := state.Resolve("approval-1", ApprovalApprove); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if state.Sheet().Open {
		t.Fatal("resolving the reviewed card left the sheet open")
	}
}

func TestApprovalsUpsertKeepsQueueConsistent(t *testing.T) {
	state := NewApprovalsState()
	if err := state.ApplyCards([]protocol.ApprovalCard{
		pendingApproval("approval-1", "https://broker.example/diff/1"),
		pendingApproval("approval-2", ""),
	}); err != nil {
		t.Fatalf("ApplyCards: %v", err)
	}

	updated := pendingApproval("approval-2", "")
	updated.Title = "Reject approval-2"
	if err := state.Upsert(updated); err != nil {
		t.Fatalf("Upsert(existing): %v", err)
	}
	pending := state.Cards()
	if len(pending) != 2 || pending[1].Title != "Reject approval-2" {
		t.Fatalf("queue after upsert = %+v", pending)
	}

	if err := state.Upsert(pendingApproval("approval-3", "")); err != nil {
		t.Fatalf("Upsert(new): %v", err)
	}
	if got := state.Pending(); got != 3 {
		t.Fatalf("Pending = %d after an upsert, want 3", got)
	}

	if _, err := state.OpenDiff("approval-1"); err != nil {
		t.Fatalf("OpenDiff: %v", err)
	}
	if err := state.Upsert(testApprovalCard("approval-1", protocol.ApprovalStatusApproved, "")); err != nil {
		t.Fatalf("Upsert(resolved): %v", err)
	}
	if _, ok := state.Card("approval-1"); ok {
		t.Fatal("a resolved upsert stayed in the queue")
	}
	if state.Sheet().Open {
		t.Fatal("a resolved upsert left the sheet open")
	}

	if err := state.Upsert(protocol.ApprovalCard{}); err == nil {
		t.Fatal("Upsert accepted an empty card")
	}
	if got := state.Pending(); got != 2 {
		t.Fatalf("Pending = %d after a rejected upsert, want 2", got)
	}
}

func TestApprovalsApplyCardsClearsRemovedSheet(t *testing.T) {
	state := NewApprovalsState()
	if err := state.ApplyCards([]protocol.ApprovalCard{pendingApproval("approval-1", "https://broker.example/diff/1")}); err != nil {
		t.Fatalf("ApplyCards: %v", err)
	}
	if _, err := state.OpenDiff("approval-1"); err != nil {
		t.Fatalf("OpenDiff: %v", err)
	}
	if err := state.ApplyCards([]protocol.ApprovalCard{pendingApproval("approval-2", "")}); err != nil {
		t.Fatalf("ApplyCards: %v", err)
	}
	if state.Sheet().Open {
		t.Fatal("the sheet stayed open for a card that left the queue")
	}
	if got := state.Decisions(); len(got) != 0 {
		t.Fatalf("Decisions = %+v, want none", got)
	}
}
