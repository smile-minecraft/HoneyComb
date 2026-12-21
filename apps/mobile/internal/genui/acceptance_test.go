package genui

import (
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// acceptanceRestartGoldenPath is the shared restart snapshot fixture the daemon
// acceptance test compares its restarted daemon against: the genui.snapshot of
// the boot that replaced the seeded one, carrying the cards it restored and the
// approval it serves decided. The path is relative to this package, so the
// phone replays the very file the daemon side wrote.
const acceptanceRestartGoldenPath = "../../../../honeycomb/cmd/honeycombd/testdata/genui_restart_snapshot.golden.json"

// acceptanceApprovalCard is the card of the acceptance fixture: one inline
// approval the host serves with the given decision status.
func acceptanceApprovalCard(t *testing.T, id string, status protocol.ApprovalStatus) protocol.UIArtifact {
	t.Helper()
	return testArtifact(t, id, "Release approval", protocol.UISurfaceInline,
		[]protocol.DeclarativeUINode{testApprovalNode(t, id+"_approval", protocol.ApprovalRiskHigh, status)},
		testApprovalActions(),
	)
}

// acceptanceRestartSnapshot reads the shared restart snapshot fixture the way
// a phone receives it after the daemon came back on a new boot.
func acceptanceRestartSnapshot(t *testing.T) protocol.GenUISnapshot {
	t.Helper()
	raw, err := os.ReadFile(acceptanceRestartGoldenPath)
	if err != nil {
		t.Fatalf("read the shared restart snapshot %s: %v", acceptanceRestartGoldenPath, err)
	}
	var snapshot protocol.GenUISnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatalf("decode the shared restart snapshot: %v", err)
	}
	if err := snapshot.Validate(); err != nil {
		t.Fatalf("the shared restart snapshot is not valid: %v", err)
	}
	return snapshot
}

// acceptanceDecidedCard finds the card of a snapshot whose approval the host
// decided, so the test decides on the approval the restarted daemon actually
// serves instead of one the test built itself.
func acceptanceDecidedCard(t *testing.T, snapshot protocol.GenUISnapshot) (protocol.UIArtifact, protocol.DeclarativeUINode, protocol.ApprovalProps) {
	t.Helper()
	for _, artifact := range snapshot.Artifacts {
		node, ok := acceptanceApprovalNode(artifact.Tree)
		if !ok {
			continue
		}
		props, err := DecodeApproval(node)
		if err != nil {
			t.Fatalf("decode the approval of %s: %v", artifact.ID, err)
		}
		if props.Status == protocol.ApprovalStatusApproved {
			return artifact, node, props
		}
	}
	t.Fatalf("the shared restart snapshot serves no card with a decided approval (%d artifacts)", len(snapshot.Artifacts))
	return protocol.UIArtifact{}, protocol.DeclarativeUINode{}, protocol.ApprovalProps{}
}

// acceptanceApprovalNode finds the approval node of one artifact tree.
func acceptanceApprovalNode(node protocol.DeclarativeUINode) (protocol.DeclarativeUINode, bool) {
	if node.Type == protocol.UINodeApproval {
		return node, true
	}
	for _, child := range node.Children {
		if found, ok := acceptanceApprovalNode(child); ok {
			return found, true
		}
	}
	return protocol.DeclarativeUINode{}, false
}

// TestPhoneRestoresTheCardsAndTheDecidedApprovalAfterTheDaemonRestarts is the
// mobile half of the closed loop: the phone holds the card of the first boot,
// the operator approves once, and the snapshot of the boot that replaced the
// daemon, the shared restart fixture, drops the old sequence number, restores
// the cards and serves the approval as the host decided it. The restored card
// is then decided, so the phone refuses the decision gesture locally and never
// asks the agent twice.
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

	// The daemon restarts. The phone adopts the snapshot of the boot that
	// replaced it, the shared fixture, whose sequence numbers start again, and
	// the cards the fixture serves come back.
	restarted := acceptanceRestartSnapshot(t)
	if len(restarted.Artifacts) == 0 {
		t.Fatal("the shared restart snapshot serves no card to restore")
	}
	if err := store.ApplySnapshot(restarted); err != nil {
		t.Fatalf("ApplySnapshot(restart) error = %v", err)
	}
	if store.BootID() != restarted.BootID {
		t.Fatalf("BootID() after the restart = %q, want %q", store.BootID(), restarted.BootID)
	}
	if store.LastSeq() != restarted.LastSeq {
		t.Fatalf("LastSeq() after the restart = %d, want the %d of the new snapshot", store.LastSeq(), restarted.LastSeq)
	}
	if store.Len() != len(restarted.Artifacts) {
		t.Fatalf("Len() after the restart = %d, want the %d restored cards", store.Len(), len(restarted.Artifacts))
	}
	if _, kept := store.Artifact(cardID); kept {
		t.Fatalf("the card %q of the boot that is gone outlived the restart", cardID)
	}
	for _, want := range restarted.Artifacts {
		restored, ok := store.Artifact(want.ID)
		if !ok || restored.Revision != want.Revision {
			t.Fatalf("restored card %s = %+v, %v, want the revision %d the new boot serves", want.ID, restored, ok, want.Revision)
		}
	}

	// The card the restarted daemon serves decided comes back decided: the
	// phone paints the approval as the host decided it and offers no pending
	// decision card for it.
	decidedCard, decidedNode, decidedProps := acceptanceDecidedCard(t, restarted)
	restored, held := store.Artifact(decidedCard.ID)
	if !held || restored.Revision != decidedCard.Revision {
		t.Fatalf("restored decided card = %+v, %v, want the revision %d the new boot serves", restored, held, decidedCard.Revision)
	}
	restoredNode, ok := acceptanceApprovalNode(restored.Tree)
	if !ok {
		t.Fatalf("the restored card %s carries no approval node", restored.ID)
	}
	restoredProps, err := DecodeApproval(restoredNode)
	if err != nil {
		t.Fatalf("decode the approval of %s: %v", restored.ID, err)
	}
	if restoredNode.ID != decidedNode.ID || restoredProps.ApprovalID != decidedProps.ApprovalID || restoredProps.Status != protocol.ApprovalStatusApproved {
		t.Fatalf("restored approval = node %q approval %q %q, want node %q approval %q approved",
			restoredNode.ID, restoredProps.ApprovalID, restoredProps.Status, decidedNode.ID, decidedProps.ApprovalID)
	}
	if cards := store.DecisionCards(MaxDecisionCards); len(cards) != 0 {
		t.Fatalf("DecisionCards() after the restart = %+v, want none: the approval is already decided", cards)
	}

	// The restored card carries the decided approval, so the phone refuses the
	// gesture locally instead of sending a decision the host would answer
	// already_resolved.
	if _, err := store.Prepare(ActionRequest{
		Kind:       ActionDecide,
		ArtifactID: restored.ID,
		NodeID:     restoredNode.ID,
		ApprovalID: restoredProps.ApprovalID,
		Status:     protocol.ApprovalStatusApproved,
	}, testTime); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("Prepare() on the decided approval error = %v, want ErrActionUnavailable", err)
	}
}
