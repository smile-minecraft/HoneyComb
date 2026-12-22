package genui

import (
	"errors"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestStoreApplySnapshotHoldsBootAndArtifacts checks that a snapshot replaces
// the held surfaces and remembers the boot it belongs to.
func TestStoreApplySnapshotHoldsBootAndArtifacts(t *testing.T) {
	store := NewStore()
	first := testDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceNotificationAction, protocol.ApprovalRiskHigh)
	second := testFormArtifact(t)
	snapshot := protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 7, Artifacts: []protocol.UIArtifact{first, second}}
	if err := store.ApplySnapshot(snapshot); err != nil {
		t.Fatalf("ApplySnapshot() error = %v", err)
	}
	if store.BootID() != "boot-a" || store.LastSeq() != 7 {
		t.Fatalf("store boot/seq = %q/%d, want boot-a/7", store.BootID(), store.LastSeq())
	}
	if store.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", store.Len())
	}
	held, ok := store.Artifact("art_one")
	if !ok || held.Title != "Release approval" {
		t.Fatalf("Artifact(art_one) = %+v, %v", held, ok)
	}
	if _, ok := store.Artifact(second.ID); !ok {
		t.Fatalf("Artifact(%s) was not held", second.ID)
	}
}

// TestStoreRejectsInvalidSnapshot checks that a snapshot which breaks the
// protocol contract is refused and leaves the held surfaces untouched.
func TestStoreRejectsInvalidSnapshot(t *testing.T) {
	store := NewStore()
	held := testDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceInline, protocol.ApprovalRiskLow)
	if err := store.ApplySnapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{held}}); err != nil {
		t.Fatalf("ApplySnapshot() error = %v", err)
	}
	broken := held
	broken.ID = ""
	broken.Title = ""
	if err := store.ApplySnapshot(protocol.GenUISnapshot{BootID: "boot-b", LastSeq: 2, Artifacts: []protocol.UIArtifact{broken}}); err == nil {
		t.Fatal("ApplySnapshot() accepted a snapshot the protocol refuses")
	}
	if store.BootID() != "boot-a" || store.Len() != 1 {
		t.Fatalf("store = %q with %d artifacts, want boot-a with 1", store.BootID(), store.Len())
	}
}

// TestStoreApplyEventUpsertsPatchesAndCloses walks one artifact through the
// three surface events of the stream.
func TestStoreApplyEventUpsertsPatchesAndCloses(t *testing.T) {
	store := NewStore()
	artifact := testButtonArtifact(t)
	if err := store.ApplyEvent(string(protocol.GenUIEventArtifactUpserted), testEvent(t, string(protocol.GenUIEventArtifactUpserted), artifact).Payload); err != nil {
		t.Fatalf("ApplyEvent(upserted) error = %v", err)
	}
	if store.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", store.Len())
	}
	text := "Run the plan"
	patched := protocol.UIArtifactPatched{
		ArtifactID:   artifact.ID,
		SessionID:    testSessionID,
		BaseRevision: 1,
		Revision:     2,
		Patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{{
			Op:     protocol.UIPatchOpSetText,
			NodeID: testButtonID,
			Text:   &text,
		}}},
	}
	if err := store.ApplyEvent(string(protocol.GenUIEventArtifactPatched), testEvent(t, string(protocol.GenUIEventArtifactPatched), patched).Payload); err != nil {
		t.Fatalf("ApplyEvent(patched) error = %v", err)
	}
	held, _ := store.Artifact(artifact.ID)
	if held.Revision != 2 {
		t.Fatalf("revision = %d, want 2", held.Revision)
	}
	if held.Tree.Children[0].Text != text {
		t.Fatalf("button text = %q, want %q", held.Tree.Children[0].Text, text)
	}
	closed := protocol.UIArtifactClosed{ArtifactID: artifact.ID, SessionID: testSessionID, Reason: "session_ended"}
	if err := store.ApplyEvent(string(protocol.GenUIEventArtifactClosed), testEvent(t, string(protocol.GenUIEventArtifactClosed), closed).Payload); err != nil {
		t.Fatalf("ApplyEvent(closed) error = %v", err)
	}
	if store.Len() != 0 {
		t.Fatalf("Len() = %d after close, want 0", store.Len())
	}
}

// TestStorePatchOnStaleRevisionNeedsResync checks that a patch the phone can
// not place on the revision it holds asks for a snapshot instead of guessing.
func TestStorePatchOnStaleRevisionNeedsResync(t *testing.T) {
	store := NewStore()
	artifact := testButtonArtifact(t)
	if err := store.ApplyUpserted(artifact); err != nil {
		t.Fatalf("ApplyUpserted() error = %v", err)
	}
	bumped := artifact
	bumped.Revision = 2
	text := "second revision"
	bumped.Tree.Children[0].Text = text
	if err := store.ApplyUpserted(bumped); err != nil {
		t.Fatalf("ApplyUpserted(rev 2) error = %v", err)
	}
	// The phone missed revisions 2 and 3 of the host: the patch it receives
	// turns revision 4 into 5.
	next := "fifth revision"
	patched := protocol.UIArtifactPatched{
		ArtifactID:   artifact.ID,
		SessionID:    testSessionID,
		BaseRevision: 4,
		Revision:     5,
		Patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{{
			Op:     protocol.UIPatchOpSetText,
			NodeID: testButtonID,
			Text:   &next,
		}}},
	}
	err := store.ApplyPatched(patched)
	if !errors.Is(err, ErrResyncRequired) || !IsResync(err) {
		t.Fatalf("ApplyPatched() error = %v, want ErrResyncRequired", err)
	}
	held, _ := store.Artifact(artifact.ID)
	if held.Revision != 2 || held.Tree.Children[0].Text != text {
		t.Fatalf("artifact changed to revision %d with text %q", held.Revision, held.Tree.Children[0].Text)
	}
}

// TestStorePatchForUnknownArtifactNeedsResync checks that a patch for a card the
// phone never held asks for a snapshot.
func TestStorePatchForUnknownArtifactNeedsResync(t *testing.T) {
	store := NewStore()
	text := "orphan"
	patched := protocol.UIArtifactPatched{
		ArtifactID:   "art_missing",
		SessionID:    testSessionID,
		BaseRevision: 1,
		Revision:     2,
		Patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{{
			Op:     protocol.UIPatchOpSetText,
			NodeID: testButtonID,
			Text:   &text,
		}}},
	}
	if err := store.ApplyPatched(patched); !errors.Is(err, ErrResyncRequired) {
		t.Fatalf("ApplyPatched() error = %v, want ErrResyncRequired", err)
	}
}

// TestStoreIgnoresReplayedRevision checks that a replayed older revision never
// rolls a card back.
func TestStoreIgnoresReplayedRevision(t *testing.T) {
	store := NewStore()
	artifact := testButtonArtifact(t)
	newer := artifact
	newer.Revision = 4
	newer.Tree.Children[0].Text = "newer"
	if err := store.ApplyUpserted(newer); err != nil {
		t.Fatalf("ApplyUpserted(rev 4) error = %v", err)
	}
	if err := store.ApplyUpserted(artifact); err != nil {
		t.Fatalf("ApplyUpserted(rev 1) error = %v", err)
	}
	held, _ := store.Artifact(artifact.ID)
	if held.Revision != 4 || held.Tree.Children[0].Text != "newer" {
		t.Fatalf("artifact rolled back to revision %d with text %q", held.Revision, held.Tree.Children[0].Text)
	}
	text := "stale patch"
	patched := protocol.UIArtifactPatched{
		ArtifactID:   artifact.ID,
		SessionID:    testSessionID,
		BaseRevision: 1,
		Revision:     2,
		Patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{{
			Op:     protocol.UIPatchOpSetText,
			NodeID: testButtonID,
			Text:   &text,
		}}},
	}
	if err := store.ApplyPatched(patched); err != nil {
		t.Fatalf("ApplyPatched() error = %v", err)
	}
	held, _ = store.Artifact(artifact.ID)
	if held.Revision != 4 || held.Tree.Children[0].Text != "newer" {
		t.Fatalf("stale patch applied: revision %d with text %q", held.Revision, held.Tree.Children[0].Text)
	}
}

// TestStoreIgnoresForeignEventKinds checks that the store keeps to its four
// surface events.
func TestStoreIgnoresForeignEventKinds(t *testing.T) {
	store := NewStore()
	if err := store.ApplyEvent("approval.updated", []byte(`{"approvalId":"appr"}`)); err != nil {
		t.Fatalf("ApplyEvent(approval.updated) error = %v", err)
	}
	if store.Len() != 0 {
		t.Fatalf("Len() = %d, want 0", store.Len())
	}
}

// TestStoreResolvedActionReleasesInFlightDecision checks that the host's own
// resolution settles the action the phone raised.
func TestStoreResolvedActionReleasesInFlightDecision(t *testing.T) {
	store := NewStore()
	artifact := testDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceInline, protocol.ApprovalRiskHigh)
	if err := store.ApplyUpserted(artifact); err != nil {
		t.Fatalf("ApplyUpserted() error = %v", err)
	}
	event, err := store.Prepare(ActionRequest{
		Kind:       ActionDecide,
		ArtifactID: artifact.ID,
		NodeID:     artifact.ID + "_approval",
		ApprovalID: testApprovalID,
		Status:     protocol.ApprovalStatusApproved,
	}, testTime)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if !store.PendingApproval(artifact.ID, testApprovalID) {
		t.Fatal("the decision is not locked while it is in flight")
	}
	resolved := protocol.UIActionResolved{
		RequestID:  event.RequestID,
		ArtifactID: artifact.ID,
		NodeID:     event.NodeID,
		ActionID:   event.ActionID,
		Status:     protocol.UIActionAckDelivered,
		Revision:   2,
	}
	if err := store.ApplyResolved(resolved); err != nil {
		t.Fatalf("ApplyResolved() error = %v", err)
	}
	if store.PendingApproval(artifact.ID, testApprovalID) {
		t.Fatal("the action is still locked after the host resolved it")
	}
	if _, previewed := store.Decision(artifact.ID, testApprovalID); previewed {
		t.Fatal("the previewed decision outlived the host resolution")
	}
}

// TestStoreResolvedActionKeepsOtherApprovalPreviews checks that the resolution
// of one approval forgets only that approval: another approval of the same
// artifact keeps its optimistic decision and its lock.
func TestStoreResolvedActionKeepsOtherApprovalPreviews(t *testing.T) {
	store := NewStore()
	artifact := testTwoApprovalArtifact(t)
	if err := store.ApplyUpserted(artifact); err != nil {
		t.Fatalf("ApplyUpserted() error = %v", err)
	}
	first, err := store.Prepare(ActionRequest{
		Kind:       ActionDecide,
		ArtifactID: artifact.ID,
		NodeID:     artifact.ID + "_approval_one",
		ApprovalID: "appr_one",
		Status:     protocol.ApprovalStatusApproved,
	}, testTime)
	if err != nil {
		t.Fatalf("Prepare(appr_one) error = %v", err)
	}
	second, err := store.Prepare(ActionRequest{
		Kind:       ActionDecide,
		ArtifactID: artifact.ID,
		NodeID:     artifact.ID + "_approval_two",
		ApprovalID: "appr_two",
		Status:     protocol.ApprovalStatusRejected,
	}, testTime)
	if err != nil {
		t.Fatalf("Prepare(appr_two) error = %v", err)
	}
	if err := store.ApplyResolved(protocol.UIActionResolved{
		RequestID:  first.RequestID,
		ArtifactID: artifact.ID,
		NodeID:     first.NodeID,
		ActionID:   first.ActionID,
		Status:     protocol.UIActionAckDelivered,
		Revision:   2,
	}); err != nil {
		t.Fatalf("ApplyResolved() error = %v", err)
	}
	if _, previewed := store.Decision(artifact.ID, "appr_one"); previewed {
		t.Fatal("the resolved approval kept its preview")
	}
	if decision, ok := store.Decision(artifact.ID, "appr_two"); !ok || decision != protocol.ApprovalStatusRejected {
		t.Fatalf("preview of appr_two = %q, %v, want rejected", decision, ok)
	}
	if !store.PendingApproval(artifact.ID, "appr_two") {
		t.Fatal("the second approval lost the lock of its action in flight")
	}
	if err := store.Complete(protocol.UIActionAck{RequestID: second.RequestID, Status: protocol.UIActionAckDelivered}); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
}

// TestStoreResetBootDropsTheArtifactsOfThePreviousBoot checks that a broker
// boot change empties the store, so a fresh revision 1 of the new boot is
// applied instead of being refused by the revision guard of the old one.
func TestStoreResetBootDropsTheArtifactsOfThePreviousBoot(t *testing.T) {
	store := NewStore()
	stale := testDecisionArtifact(t, "art_one", "Old boot approval", protocol.UISurfaceNotificationAction, protocol.ApprovalRiskHigh)
	stale.Revision = 4
	if err := store.ApplySnapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 9, Artifacts: []protocol.UIArtifact{stale}}); err != nil {
		t.Fatalf("ApplySnapshot() error = %v", err)
	}
	if dropped := store.ResetBoot("boot-b"); dropped != 1 {
		t.Fatalf("ResetBoot() dropped %d artifacts, want 1", dropped)
	}
	if store.Len() != 0 || store.BootID() != "boot-b" || store.LastSeq() != 0 {
		t.Fatalf("store after the reset = %d artifacts of boot %q at seq %d, want empty boot-b at 0",
			store.Len(), store.BootID(), store.LastSeq())
	}
	if cards := store.DecisionCards(MaxDecisionCards); len(cards) != 0 {
		t.Fatalf("DecisionCards() = %v after the boot reset, want none", cardIDs(cards))
	}

	fresh := testDecisionArtifact(t, "art_one", "New boot approval", protocol.UISurfaceNotificationAction, protocol.ApprovalRiskHigh)
	if err := store.ApplyUpserted(fresh); err != nil {
		t.Fatalf("ApplyUpserted(fresh) error = %v", err)
	}
	held, ok := store.Artifact(fresh.ID)
	if !ok || held.Revision != 1 || held.Title != "New boot approval" {
		t.Fatalf("held artifact = %+v, %v, want revision 1 of the new boot", held, ok)
	}
	if cards := store.DecisionCards(MaxDecisionCards); len(cards) != 1 || cards[0].Title != "New boot approval" {
		t.Fatalf("DecisionCards() = %v, want the new boot card", cardIDs(cards))
	}
}

// TestStoreSnapshotOfAnotherBootDropsCarriedOverState checks that a snapshot of
// a new boot carries neither the in-flight gesture nor the previewed decision
// of the boot that is gone.
func TestStoreSnapshotOfAnotherBootDropsCarriedOverState(t *testing.T) {
	store := NewStore()
	stale := testDecisionArtifact(t, "art_one", "Old boot approval", protocol.UISurfaceNotificationAction, protocol.ApprovalRiskHigh)
	stale.Revision = 3
	if err := store.ApplySnapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 9, Artifacts: []protocol.UIArtifact{stale}}); err != nil {
		t.Fatalf("ApplySnapshot(boot-a) error = %v", err)
	}
	if _, err := store.Prepare(approvalRequest(stale.ID, stale.ID+"_approval", protocol.ApprovalStatusApproved), testTime); err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	fresh := testDecisionArtifact(t, "art_one", "New boot approval", protocol.UISurfaceNotificationAction, protocol.ApprovalRiskHigh)
	if err := store.ApplySnapshot(protocol.GenUISnapshot{BootID: "boot-b", LastSeq: 2, Artifacts: []protocol.UIArtifact{fresh}}); err != nil {
		t.Fatalf("ApplySnapshot(boot-b) error = %v", err)
	}
	if store.Pending(stale.ID) != 0 {
		t.Fatal("a gesture of the previous boot stayed in flight across the boot change")
	}
	if _, previewed := store.Decision(stale.ID, testApprovalID); previewed {
		t.Fatal("a previewed decision of the previous boot outlived its boot")
	}
	held, _ := store.Artifact(stale.ID)
	if held.Revision != 1 || held.Title != "New boot approval" {
		t.Fatalf("held artifact = %+v, want the revision 1 of the new boot", held)
	}
}
