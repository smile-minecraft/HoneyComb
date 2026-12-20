package genui

import (
	"encoding/json"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestDecisionCardsAggregateTheMostUrgent checks that the phone aggregates at
// most three cards and puts the ones that need a person first.
func TestDecisionCardsAggregateTheMostUrgent(t *testing.T) {
	store := NewStore()
	artifacts := []protocol.UIArtifact{
		testDecisionArtifact(t, "art_low_inline", "Low inline", protocol.UISurfaceInline, protocol.ApprovalRiskLow),
		testDecisionArtifact(t, "art_mid_inline", "Medium inline", protocol.UISurfaceInline, protocol.ApprovalRiskMedium),
		testDecisionArtifact(t, "art_high_widget", "High widget", protocol.UISurfaceSpotWidget, protocol.ApprovalRiskHigh),
		testDecisionArtifact(t, "art_high_notice", "High notification", protocol.UISurfaceNotificationAction, protocol.ApprovalRiskHigh),
		testDecisionArtifact(t, "art_mid_popover", "Medium popover", protocol.UISurfaceHexPopover, protocol.ApprovalRiskMedium),
	}
	if err := store.ApplySnapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 3, Artifacts: artifacts}); err != nil {
		t.Fatalf("ApplySnapshot() error = %v", err)
	}
	cards := store.DecisionCards(MaxDecisionCards)
	if len(cards) != MaxDecisionCards {
		t.Fatalf("DecisionCards(3) returned %d cards, want %d", len(cards), MaxDecisionCards)
	}
	want := []string{"art_high_notice", "art_high_widget", "art_mid_popover"}
	for i, id := range want {
		if cards[i].ArtifactID != id {
			t.Fatalf("card %d = %s, want %s (got %v)", i, cards[i].ArtifactID, id, cardIDs(cards))
		}
	}
	if cards[0].Risk != protocol.ApprovalRiskHigh || cards[0].ApprovalID != testApprovalID {
		t.Fatalf("first card = %+v", cards[0])
	}
	if cards[0].Title != "High notification" || cards[0].Summary == "" {
		t.Fatalf("first card lost its title or summary: %+v", cards[0])
	}
}

// TestDecisionCardsClampTheLimit checks that the aggregation never drops the
// section and never grows past three cards.
func TestDecisionCardsClampTheLimit(t *testing.T) {
	store := NewStore()
	artifacts := make([]protocol.UIArtifact, 0, 5)
	for _, id := range []string{"art_a", "art_b", "art_c", "art_d", "art_e"} {
		artifacts = append(artifacts, testDecisionArtifact(t, id, id, protocol.UISurfaceInline, protocol.ApprovalRiskMedium))
	}
	if err := store.ApplySnapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: artifacts}); err != nil {
		t.Fatalf("ApplySnapshot() error = %v", err)
	}
	if got := len(store.DecisionCards(0)); got != 1 {
		t.Fatalf("DecisionCards(0) returned %d cards, want 1", got)
	}
	if got := len(store.DecisionCards(-4)); got != 1 {
		t.Fatalf("DecisionCards(-4) returned %d cards, want 1", got)
	}
	if got := len(store.DecisionCards(99)); got != MaxDecisionCards {
		t.Fatalf("DecisionCards(99) returned %d cards, want %d", got, MaxDecisionCards)
	}
}

// TestDecisionCardsSkipSurfacesWithoutAPendingApproval checks that only cards a
// person can settle are aggregated.
func TestDecisionCardsSkipSurfacesWithoutAPendingApproval(t *testing.T) {
	store := NewStore()
	settled := testArtifact(t, "art_settled", "Settled", protocol.UISurfaceNotificationAction,
		[]protocol.DeclarativeUINode{approvalNodeWithStatus(t, "art_settled_approval", protocol.ApprovalStatusApproved)},
		testApprovalActions(),
	)
	pending := testDecisionArtifact(t, "art_pending", "Pending", protocol.UISurfaceInline, protocol.ApprovalRiskHigh)
	if err := store.ApplySnapshot(protocol.GenUISnapshot{
		BootID: "boot-a", LastSeq: 1,
		Artifacts: []protocol.UIArtifact{settled, testButtonArtifact(t), testFormArtifact(t), pending},
	}); err != nil {
		t.Fatalf("ApplySnapshot() error = %v", err)
	}
	cards := store.DecisionCards(MaxDecisionCards)
	if len(cards) != 1 || cards[0].ArtifactID != "art_pending" {
		t.Fatalf("DecisionCards() = %v, want only the pending decision", cardIDs(cards))
	}
	if err := store.ApplyClosed(protocol.UIArtifactClosed{ArtifactID: "art_pending", SessionID: testSessionID}); err != nil {
		t.Fatalf("ApplyClosed() error = %v", err)
	}
	if cards := store.DecisionCards(MaxDecisionCards); len(cards) != 0 {
		t.Fatalf("DecisionCards() after close = %v, want none", cardIDs(cards))
	}
}

// TestDecisionCardsCarryThePreviewedDecision checks that an in-flight decision
// is visible on the card, so the view can lock the buttons.
func TestDecisionCardsCarryThePreviewedDecision(t *testing.T) {
	artifact := testDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceNotificationAction, protocol.ApprovalRiskHigh)
	store := storeWith(t, artifact)
	if _, err := store.Prepare(approvalRequest(artifact.ID, artifact.ID+"_approval", protocol.ApprovalStatusApproved), testTime); err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	cards := store.DecisionCards(MaxDecisionCards)
	if len(cards) != 1 {
		t.Fatalf("DecisionCards() = %v, want one card", cardIDs(cards))
	}
	if !cards[0].Pending || cards[0].Decision != protocol.ApprovalStatusApproved {
		t.Fatalf("card = %+v, want a pending approved preview", cards[0])
	}
}

// TestSettleDecisionsDropsThePreviewOnceTheArtifactSettles checks that the
// broker revision is the authority: once the approval is no longer pending the
// preview and the card are gone.
func TestSettleDecisionsDropsThePreviewOnceTheArtifactSettles(t *testing.T) {
	artifact := testDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceNotificationAction, protocol.ApprovalRiskHigh)
	store := storeWith(t, artifact)
	if _, err := store.Prepare(approvalRequest(artifact.ID, artifact.ID+"_approval", protocol.ApprovalStatusApproved), testTime); err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	settled := artifact
	settled.Revision = 2
	settled.Tree.Children[0] = approvalNodeWithStatus(t, artifact.ID+"_approval", protocol.ApprovalStatusApproved)
	if err := store.ApplyUpserted(settled); err != nil {
		t.Fatalf("ApplyUpserted() error = %v", err)
	}
	if _, previewed := store.Decision(artifact.ID, testApprovalID); previewed {
		t.Fatal("the previewed decision outlived the settled approval")
	}
	if cards := store.DecisionCards(MaxDecisionCards); len(cards) != 0 {
		t.Fatalf("DecisionCards() = %v, want none after the approval settled", cardIDs(cards))
	}
}

// TestSettleDecisionsKeepsThePreviewWhileTheApprovalWaits checks that a patch
// of another node keeps the in-flight preview.
func TestSettleDecisionsKeepsThePreviewWhileTheApprovalWaits(t *testing.T) {
	artifact := testDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceNotificationAction, protocol.ApprovalRiskHigh)
	store := storeWith(t, artifact)
	if _, err := store.Prepare(approvalRequest(artifact.ID, artifact.ID+"_approval", protocol.ApprovalStatusApproved), testTime); err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	// A notification surface artfact still carries a pending approval: the
	// preview stays because nothing the broker published contradicts it.
	if err := store.ApplyUpserted(artifact); err != nil {
		t.Fatalf("ApplyUpserted() error = %v", err)
	}
	if decided, ok := store.Decision(artifact.ID, testApprovalID); !ok || decided != protocol.ApprovalStatusApproved {
		t.Fatalf("previewed decision = %q, %v, want approved", decided, ok)
	}
}

// TestDecisionCardsAreRecomputedAfterEveryMutation checks that the memoised
// cards never hide a decision the operator just raised, rolled back or closed.
func TestDecisionCardsAreRecomputedAfterEveryMutation(t *testing.T) {
	artifact := testDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceNotificationAction, protocol.ApprovalRiskHigh)
	store := storeWith(t, artifact)
	if cards := store.DecisionCards(MaxDecisionCards); len(cards) != 1 || cards[0].Pending {
		t.Fatalf("DecisionCards() = %+v, want one card that is not pending", cards)
	}
	event, err := store.Prepare(approvalRequest(artifact.ID, artifact.ID+"_approval", protocol.ApprovalStatusApproved), testTime)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	cards := store.DecisionCards(MaxDecisionCards)
	if len(cards) != 1 || !cards[0].Pending || cards[0].Decision != protocol.ApprovalStatusApproved {
		t.Fatalf("DecisionCards() after Prepare = %+v, want the pending approval preview", cards)
	}
	if err := store.Fail(event.RequestID, errRetryable()); err != nil {
		t.Fatalf("Fail() error = %v", err)
	}
	if cards := store.DecisionCards(MaxDecisionCards); len(cards) != 1 || cards[0].Pending {
		t.Fatalf("DecisionCards() after Fail = %+v, want the rolled back card", cards)
	}
	closed := protocol.UIArtifactClosed{ArtifactID: artifact.ID, SessionID: testSessionID, Reason: "session_ended"}
	if err := store.ApplyClosed(closed); err != nil {
		t.Fatalf("ApplyClosed() error = %v", err)
	}
	if cards := store.DecisionCards(MaxDecisionCards); len(cards) != 0 {
		t.Fatalf("DecisionCards() after ApplyClosed() = %v, want none", cardIDs(cards))
	}
}

// approvalNodeWithStatus builds an approval node of the fixture approval with
// the given status.
func approvalNodeWithStatus(t *testing.T, nodeID string, status protocol.ApprovalStatus) protocol.DeclarativeUINode {
	t.Helper()
	props, err := json.Marshal(protocol.ApprovalProps{
		ApprovalID:      testApprovalID,
		Title:           "Release the rollout",
		Summary:         "The lead wants to start the rollout.",
		Risk:            protocol.ApprovalRiskHigh,
		Status:          status,
		ApproveActionID: testApproveAct,
		RejectActionID:  testRejectAct,
	})
	if err != nil {
		t.Fatalf("marshal approval props: %v", err)
	}
	return protocol.DeclarativeUINode{ID: nodeID, Type: protocol.UINodeApproval, Props: props}
}

// cardIDs names the cards of a decision list.
func cardIDs(cards []DecisionCard) []string {
	ids := make([]string, 0, len(cards))
	for _, card := range cards {
		ids = append(ids, card.ArtifactID)
	}
	return ids
}
