package genui

import (
	"errors"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// acceptanceApprovalCard is the card of the acceptance fixture: one inline
// approval the host serves with the given decision status.
func acceptanceApprovalCard(t *testing.T, id string, status protocol.ApprovalStatus) protocol.UIArtifact {
	t.Helper()
	return testArtifact(t, id, "Release approval", protocol.UISurfaceInline,
		[]protocol.DeclarativeUINode{testApprovalNode(t, id+"_approval", protocol.ApprovalRiskHigh, status)},
		testApprovalActions(),
	)
}

// TestPhoneRestoresTheCardsAndTheDecidedApprovalAfterTheDaemonRestarts is the
// mobile half of the closed loop: the phone holds the card of the first boot,
// the operator approves once, and the snapshot of the boot that replaced the
// daemon drops the old sequence number, restores the cards and serves the
// approval as the host decided it. The restored card is then decided, so the
// phone refuses the decision gesture locally and never asks the agent twice.
func TestPhoneRestoresTheCardsAndTheDecidedApprovalAfterTheDaemonRestarts(t *testing.T) {
	const cardID = "art_mobile_rollout"
	nodeID := cardID + "_approval"
	pending := acceptanceApprovalCard(t, cardID, protocol.ApprovalStatusPending)
	store := NewStore()
	if err := store.ApplySnapshot(protocol.GenUISnapshot{
		BootID: "boot-a", LastSeq: 12, Artifacts: []protocol.UIArtifact{pending},
	}); err != nil {
		t.Fatalf("ApplySnapshot(boot-a) error = %v", err)
	}
	if store.BootID() != "boot-a" || store.LastSeq() != 12 {
		t.Fatalf("store after the first snapshot = %q at %d, want boot-a at 12", store.BootID(), store.LastSeq())
	}

	// One approval leaves the phone; a second tap while the first is in flight
	// is locked out, so the agent is asked once.
	event, err := store.Prepare(approvalRequest(cardID, nodeID, protocol.ApprovalStatusApproved), testTime)
	if err != nil {
		t.Fatalf("Prepare(approve) error = %v", err)
	}
	if _, err := store.Prepare(approvalRequest(cardID, nodeID, protocol.ApprovalStatusApproved), testTime); !errors.Is(err, ErrActionLocked) {
		t.Fatalf("second Prepare() error = %v, want ErrActionLocked", err)
	}
	if err := store.Complete(protocol.UIActionAck{RequestID: event.RequestID, Status: protocol.UIActionAckDelivered}); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}

	// The daemon restarts. The phone adopts the new boot, whose sequence
	// numbers start again, and the card comes back with the approval the host
	// decided.
	decided := acceptanceApprovalCard(t, cardID, protocol.ApprovalStatusApproved)
	if err := store.ApplySnapshot(protocol.GenUISnapshot{
		BootID: "boot-b", LastSeq: 1, Artifacts: []protocol.UIArtifact{decided},
	}); err != nil {
		t.Fatalf("ApplySnapshot(boot-b) error = %v", err)
	}
	if store.BootID() != "boot-b" {
		t.Fatalf("BootID() after the restart = %q, want boot-b", store.BootID())
	}
	if store.LastSeq() != 1 {
		t.Fatalf("LastSeq() after the restart = %d, want the sequence of the new snapshot", store.LastSeq())
	}
	if store.Len() != 1 {
		t.Fatalf("Len() after the restart = %d, want the restored card", store.Len())
	}
	restored, ok := store.Artifact(cardID)
	if !ok || restored.Revision != decided.Revision {
		t.Fatalf("restored card = %+v, %v, want the revision %d the new boot serves", restored, ok, decided.Revision)
	}
	if cards := store.DecisionCards(MaxDecisionCards); len(cards) != 0 {
		t.Fatalf("DecisionCards() after the restart = %+v, want none: the approval is already decided", cards)
	}

	// The restored card carries the decided approval, so the phone refuses the
	// gesture locally instead of sending a decision the host would answer
	// already_resolved.
	if _, err := store.Prepare(approvalRequest(cardID, nodeID, protocol.ApprovalStatusApproved), testTime); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("Prepare() on the decided approval error = %v, want ErrActionUnavailable", err)
	}
}
