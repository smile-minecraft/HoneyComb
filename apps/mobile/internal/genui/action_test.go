package genui

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// storeWith returns a store that holds the given artifacts.
func storeWith(t *testing.T, artifacts ...protocol.UIArtifact) *Store {
	t.Helper()
	store := NewStore()
	if err := store.ApplySnapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: artifacts}); err != nil {
		t.Fatalf("ApplySnapshot() error = %v", err)
	}
	return store
}

// approvalRequest is the decision gesture of the approval fixture.
func approvalRequest(artifactID, nodeID string, status protocol.ApprovalStatus) ActionRequest {
	return ActionRequest{
		Kind:       ActionDecide,
		ArtifactID: artifactID,
		NodeID:     nodeID,
		ApprovalID: testApprovalID,
		Status:     status,
	}
}

// TestPrepareApprovalDecisionBuildsValidatedEvent checks the event the phone
// raises for an approval decision: the host's naming, the protocol target and
// the values honeycombd resolves the approval with.
func TestPrepareApprovalDecisionBuildsValidatedEvent(t *testing.T) {
	artifact := testDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceInline, protocol.ApprovalRiskHigh)
	store := storeWith(t, artifact)
	event, err := store.Prepare(approvalRequest(artifact.ID, artifact.ID+"_approval", protocol.ApprovalStatusApproved), testTime)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if err := event.Validate(); err != nil {
		t.Fatalf("event rejected by the protocol: %v", err)
	}
	if event.ArtifactID != artifact.ID || event.ArtifactVersion != artifact.Revision {
		t.Fatalf("event artifact = %s@%d, want %s@%d", event.ArtifactID, event.ArtifactVersion, artifact.ID, artifact.Revision)
	}
	if event.ActionID != testApproveAct || event.Target != protocol.UIActionTargetApprovalDecision {
		t.Fatalf("event action = %s/%s, want %s/%s", event.ActionID, event.Target, testApproveAct, protocol.UIActionTargetApprovalDecision)
	}
	if event.Values["approvalId"] != testApprovalID || event.Values["decision"] != "approved" {
		t.Fatalf("event values = %v", event.Values)
	}
	if event.Actor != DefaultActor {
		t.Fatalf("event actor = %q, want %q", event.Actor, DefaultActor)
	}
	if !event.Timestamp.Equal(testTime) {
		t.Fatalf("event timestamp = %s, want %s", event.Timestamp, testTime)
	}
	if len(event.RequestID) == 0 || len(event.RequestID) > 128 {
		t.Fatalf("request id %q is not a usable idempotency key", event.RequestID)
	}
	if !store.PendingApproval(artifact.ID, testApprovalID) {
		t.Fatal("the approval is not locked while its decision is in flight")
	}
	previewed, ok := store.Decision(artifact.ID, testApprovalID)
	if !ok || previewed != protocol.ApprovalStatusApproved {
		t.Fatalf("previewed decision = %q, %v, want approved", previewed, ok)
	}
}

// TestPrepareRejectionUsesRejectAction checks that a rejection resolves the
// reject action of the approval.
func TestPrepareRejectionUsesRejectAction(t *testing.T) {
	artifact := testDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceInline, protocol.ApprovalRiskHigh)
	store := storeWith(t, artifact)
	event, err := store.Prepare(approvalRequest(artifact.ID, artifact.ID+"_approval", protocol.ApprovalStatusRejected), testTime)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if event.ActionID != testRejectAct || event.Values["decision"] != "rejected" {
		t.Fatalf("event = %s with %v, want %s rejected", event.ActionID, event.Values, testRejectAct)
	}
}

// TestPrepareRefusesSecondTapWhileInFlight checks the optimistic lock: a second
// tap on the same approval never sends a second decision.
func TestPrepareRefusesSecondTapWhileInFlight(t *testing.T) {
	artifact := testDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceInline, protocol.ApprovalRiskHigh)
	store := storeWith(t, artifact)
	request := approvalRequest(artifact.ID, artifact.ID+"_approval", protocol.ApprovalStatusApproved)
	first, err := store.Prepare(request, testTime)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if _, err := store.Prepare(request, testTime); !errors.Is(err, ErrActionLocked) {
		t.Fatalf("second Prepare() error = %v, want ErrActionLocked", err)
	}
	if _, err := store.Prepare(approvalRequest(artifact.ID, artifact.ID+"_approval", protocol.ApprovalStatusRejected), testTime); !errors.Is(err, ErrActionLocked) {
		t.Fatalf("opposite Prepare() error = %v, want ErrActionLocked", err)
	}
	if store.Pending(artifact.ID) != 1 {
		t.Fatalf("Pending() = %d, want 1", store.Pending(artifact.ID))
	}
	if first.ActionID != testApproveAct {
		t.Fatalf("first action = %s, want %s", first.ActionID, testApproveAct)
	}
}

// TestPrepareRefusesUnavailableGestures checks the gestures the phone refuses
// before anything leaves it.
func TestPrepareRefusesUnavailableGestures(t *testing.T) {
	buttons := testButtonArtifact(t)
	decided := testDecisionArtifact(t, "art_done", "Already decided", protocol.UISurfaceInline, protocol.ApprovalRiskLow)
	decided.Tree.Children[0], _ = decodeApprovalWith(t, testApprovalID, protocol.ApprovalStatusApproved)
	store := storeWith(t, buttons, decided)

	cases := []struct {
		name string
		req  ActionRequest
		want error
	}{
		{
			name: "unknown artifact",
			req:  ActionRequest{Kind: ActionClick, ArtifactID: "art_missing", NodeID: testButtonID},
			want: ErrUnknownArtifact,
		},
		{
			name: "unknown node",
			req:  ActionRequest{Kind: ActionClick, ArtifactID: buttons.ID, NodeID: "n_missing"},
			want: ErrUnknownNode,
		},
		{
			name: "disabled button",
			req:  ActionRequest{Kind: ActionClick, ArtifactID: buttons.ID, NodeID: testButtonID + "_off"},
			want: ErrActionUnavailable,
		},
		{
			name: "click on an approval node",
			req:  ActionRequest{Kind: ActionClick, ArtifactID: decided.ID, NodeID: decided.ID + "_approval"},
			want: ErrActionUnavailable,
		},
		{
			name: "decision on a button node",
			req: ActionRequest{
				Kind: ActionDecide, ArtifactID: buttons.ID, NodeID: testButtonID,
				ApprovalID: testApprovalID, Status: protocol.ApprovalStatusApproved,
			},
			want: ErrActionUnavailable,
		},
		{
			name: "decision with a status that is no decision",
			req: ActionRequest{
				Kind: ActionDecide, ArtifactID: decided.ID, NodeID: decided.ID + "_approval",
				ApprovalID: testApprovalID, Status: protocol.ApprovalStatusPending,
			},
			want: ErrActionUnavailable,
		},
		{
			name: "decision for another approval",
			req: ActionRequest{
				Kind: ActionDecide, ArtifactID: decided.ID, NodeID: decided.ID + "_approval",
				ApprovalID: "appr_other", Status: protocol.ApprovalStatusApproved,
			},
			want: ErrActionUnavailable,
		},
		{
			name: "decision on an approval that is already settled",
			req:  approvalRequest(decided.ID, decided.ID+"_approval", protocol.ApprovalStatusApproved),
			want: ErrActionUnavailable,
		},
	}
	for _, tc := range cases {
		if _, err := store.Prepare(tc.req, testTime); !errors.Is(err, tc.want) {
			t.Errorf("%s: Prepare() error = %v, want %v", tc.name, err, tc.want)
		}
	}
}

// TestPrepareRefusesUnresolvedAction checks that an action id the host never
// resolved is refused before the round trip, because honeycombd would deny it.
func TestPrepareRefusesUnresolvedAction(t *testing.T) {
	artifact := testButtonArtifact(t)
	artifact.ResolvedActions = nil
	store := storeWith(t, artifact)
	_, err := store.Prepare(ActionRequest{Kind: ActionClick, ArtifactID: artifact.ID, NodeID: testButtonID}, testTime)
	if !errors.Is(err, ErrUnknownAction) {
		t.Fatalf("Prepare() error = %v, want ErrUnknownAction", err)
	}
}

// TestPrepareClickCarriesTheResolvedTarget checks a button tap.
func TestPrepareClickCarriesTheResolvedTarget(t *testing.T) {
	artifact := testButtonArtifact(t)
	store := storeWith(t, artifact)
	event, err := store.Prepare(ActionRequest{Kind: ActionClick, ArtifactID: artifact.ID, NodeID: testButtonID}, testTime)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if event.ActionID != testButtonAct || event.Target != protocol.UIActionTargetUINavigate {
		t.Fatalf("event = %s/%s, want %s/%s", event.ActionID, event.Target, testButtonAct, protocol.UIActionTargetUINavigate)
	}
	if len(event.Values) != 0 {
		t.Fatalf("event values = %v, want none", event.Values)
	}
	if !store.PendingButton(artifact.ID, testButtonID) {
		t.Fatal("the button is not locked while its tap is in flight")
	}
	if store.PendingButton(artifact.ID, testButtonID+"_off") {
		t.Fatal("a tap locked another button")
	}
}

// TestPrepareSubmitValidatesFormValues checks that every submitted value is
// checked against the fields the broker published.
func TestPrepareSubmitValidatesFormValues(t *testing.T) {
	artifact := testFormArtifact(t)
	store := storeWith(t, artifact)
	cases := []struct {
		name   string
		values map[string]string
		want   error
	}{
		{name: "missing required text", values: map[string]string{"retries": "2"}, want: ErrInvalidValues},
		{name: "number that does not parse", values: map[string]string{"note": "go", "retries": "many"}, want: ErrInvalidValues},
		{name: "select option that does not exist", values: map[string]string{"note": "go", "scope": "everything"}, want: ErrInvalidValues},
		{name: "checkbox that is not a boolean", values: map[string]string{"note": "go", "confirm": "yes"}, want: ErrInvalidValues},
		{name: "unknown field", values: map[string]string{"note": "go", "extra": "1"}, want: ErrInvalidValues},
	}
	for _, tc := range cases {
		_, err := store.Prepare(ActionRequest{
			Kind: ActionSubmit, ArtifactID: artifact.ID, NodeID: testFormID, Values: tc.values,
		}, testTime)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: Prepare() error = %v, want %v", tc.name, err, tc.want)
		}
	}
	if store.PendingForm(artifact.ID, testFormID) {
		t.Fatal("a refused form submission left the lock held")
	}
}

// TestPrepareSubmitCarriesTheTypedValues checks that a valid submission travels
// with the trimmed values of every answered field.
func TestPrepareSubmitCarriesTheTypedValues(t *testing.T) {
	artifact := testFormArtifact(t)
	store := storeWith(t, artifact)
	event, err := store.Prepare(ActionRequest{
		Kind:       ActionSubmit,
		ArtifactID: artifact.ID,
		NodeID:     testFormID,
		Values:     map[string]string{"note": "  ship it  ", "retries": "2", "scope": "repo", "confirm": "true"},
		Actor:      "operator",
	}, testTime)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if event.ActionID != testFormAct || event.Target != protocol.UIActionTargetAgentReply {
		t.Fatalf("event = %s/%s, want %s/%s", event.ActionID, event.Target, testFormAct, protocol.UIActionTargetAgentReply)
	}
	if event.Values["note"] != "ship it" || event.Values["confirm"] != "true" {
		t.Fatalf("event values = %v", event.Values)
	}
	if event.Actor != "operator" {
		t.Fatalf("event actor = %q, want operator", event.Actor)
	}
	if !store.PendingForm(artifact.ID, testFormID) {
		t.Fatal("the form is not locked while its submission is in flight")
	}
}

// TestCompleteDeliveredKeepsThePreviewedDecision checks the happy path: the host
// accepted the decision, so the lock is released and the preview stays until the
// artifact revision confirms it.
func TestCompleteDeliveredKeepsThePreviewedDecision(t *testing.T) {
	artifact := testDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceInline, protocol.ApprovalRiskHigh)
	store := storeWith(t, artifact)
	event, err := store.Prepare(approvalRequest(artifact.ID, artifact.ID+"_approval", protocol.ApprovalStatusApproved), testTime)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	ack := protocol.UIActionAck{RequestID: event.RequestID, Status: protocol.UIActionAckDelivered, UpdatedRevision: 2}
	if err := store.Complete(ack); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if store.PendingApproval(artifact.ID, testApprovalID) {
		t.Fatal("the approval is still locked after the host acknowledged it")
	}
	if decided, ok := store.Decision(artifact.ID, testApprovalID); !ok || decided != protocol.ApprovalStatusApproved {
		t.Fatalf("previewed decision = %q, %v, want approved", decided, ok)
	}
}

// TestCompleteDeniedRollsBackTheOptimisticLock checks the refusal path: the
// lock and the previewed decision are rolled back, the error carries the reason
// of the host, and the card can be decided again under a new request id.
func TestCompleteDeniedRollsBackTheOptimisticLock(t *testing.T) {
	artifact := testDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceInline, protocol.ApprovalRiskHigh)
	store := storeWith(t, artifact)
	request := approvalRequest(artifact.ID, artifact.ID+"_approval", protocol.ApprovalStatusApproved)
	event, err := store.Prepare(request, testTime)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	ack := protocol.UIActionAck{RequestID: event.RequestID, Status: protocol.UIActionAckDenied, Message: "approval expired"}
	err = store.Complete(ack)
	if !errors.Is(err, ErrActionDenied) {
		t.Fatalf("Complete() error = %v, want ErrActionDenied", err)
	}
	if !strings.Contains(err.Error(), "approval expired") {
		t.Fatalf("Complete() error = %q, want the host message", err)
	}
	if store.PendingApproval(artifact.ID, testApprovalID) {
		t.Fatal("the approval is still locked after the host refused the decision")
	}
	if _, ok := store.Decision(artifact.ID, testApprovalID); ok {
		t.Fatal("the previewed decision survived the refusal")
	}
	again, err := store.Prepare(request, testTime)
	if err != nil {
		t.Fatalf("Prepare() after refusal error = %v", err)
	}
	if again.RequestID == event.RequestID {
		t.Fatal("the refused decision was resent under its old request id")
	}
}

// TestFailKeepsTheRequestForAnIdempotentResend checks that a dropped connection
// releases the optimistic lock and keeps the request, so the next tap resends
// the same request id and honeycombd applies the action at most once.
func TestFailKeepsTheRequestForAnIdempotentResend(t *testing.T) {
	artifact := testDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceInline, protocol.ApprovalRiskHigh)
	store := storeWith(t, artifact)
	request := approvalRequest(artifact.ID, artifact.ID+"_approval", protocol.ApprovalStatusApproved)
	first, err := store.Prepare(request, testTime)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if err := store.Fail(first.RequestID, errRetryable()); err != nil {
		t.Fatalf("Fail() error = %v", err)
	}
	if store.PendingApproval(artifact.ID, testApprovalID) {
		t.Fatal("the optimistic lock is still held after the dispatch failed")
	}
	if _, ok := store.Decision(artifact.ID, testApprovalID); ok {
		t.Fatal("the previewed decision survived the failed dispatch")
	}
	second, err := store.Prepare(request, time.Now())
	if err != nil {
		t.Fatalf("Prepare() after failure error = %v", err)
	}
	if second.RequestID != first.RequestID {
		t.Fatalf("resend request id = %q, want %q", second.RequestID, first.RequestID)
	}
	if second.Timestamp.Before(first.Timestamp) {
		t.Fatalf("resend timestamp %s precedes the original %s", second.Timestamp, first.Timestamp)
	}
	if !store.PendingApproval(artifact.ID, testApprovalID) {
		t.Fatal("the retry did not take the lock again")
	}
}

// TestFailDropsTheRequestAfterATerminalFailure checks that a failure the host
// answered drops the resend candidate: a later tap is a new action.
func TestFailDropsTheRequestAfterATerminalFailure(t *testing.T) {
	artifact := testDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceInline, protocol.ApprovalRiskHigh)
	store := storeWith(t, artifact)
	request := approvalRequest(artifact.ID, artifact.ID+"_approval", protocol.ApprovalStatusApproved)
	first, err := store.Prepare(request, testTime)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if err := store.Fail(first.RequestID, ErrNotAuthorised); err != nil {
		t.Fatalf("Fail() error = %v", err)
	}
	second, err := store.Prepare(request, testTime)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if second.RequestID == first.RequestID {
		t.Fatal("a refused device resent the request the broker refused")
	}
}

// TestCompleteUnknownRequest checks that a stale acknowledgement is reported and
// changes nothing.
func TestCompleteUnknownRequest(t *testing.T) {
	store := storeWith(t, testDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceInline, protocol.ApprovalRiskHigh))
	ack := protocol.UIActionAck{RequestID: "mob_stale", Status: protocol.UIActionAckDelivered}
	if err := store.Complete(ack); !errors.Is(err, ErrUnknownRequest) {
		t.Fatalf("Complete() error = %v, want ErrUnknownRequest", err)
	}
	if err := store.Fail("mob_stale", nil); !errors.Is(err, ErrUnknownRequest) {
		t.Fatalf("Fail() error = %v, want ErrUnknownRequest", err)
	}
}

// TestOptimisticLocksOfDifferentGesturesStayApart checks that one lock never
// blocks another gesture.
func TestOptimisticLocksOfDifferentGesturesStayApart(t *testing.T) {
	buttons := testButtonArtifact(t)
	forms := testFormArtifact(t)
	store := storeWith(t, buttons, forms)
	if _, err := store.Prepare(ActionRequest{Kind: ActionClick, ArtifactID: buttons.ID, NodeID: testButtonID}, testTime); err != nil {
		t.Fatalf("Prepare(click) error = %v", err)
	}
	if _, err := store.Prepare(ActionRequest{
		Kind: ActionSubmit, ArtifactID: forms.ID, NodeID: testFormID, Values: map[string]string{"note": "go"},
	}, testTime); err != nil {
		t.Fatalf("Prepare(submit) error = %v", err)
	}
	if store.PendingButton(buttons.ID, testButtonID+"_off") {
		t.Fatal("a tap locked the sibling button")
	}
}

// TestDecisionsSurviveASnapshotResync checks that a resync keeps the in-flight
// lock of an action that is still on its way to the broker. A resync is a
// snapshot of the same broker boot; a snapshot of another boot drops the
// gesture with the artifacts that gesture was raised on.
func TestDecisionsSurviveASnapshotResync(t *testing.T) {
	artifact := testDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceInline, protocol.ApprovalRiskHigh)
	store := storeWith(t, artifact)
	event, err := store.Prepare(approvalRequest(artifact.ID, artifact.ID+"_approval", protocol.ApprovalStatusApproved), testTime)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if err := store.ApplySnapshot(protocol.GenUISnapshot{BootID: "boot-a", LastSeq: 1, Artifacts: []protocol.UIArtifact{artifact}}); err != nil {
		t.Fatalf("ApplySnapshot() error = %v", err)
	}
	if !store.PendingApproval(artifact.ID, testApprovalID) {
		t.Fatal("a resync dropped the lock of an action in flight")
	}
	if err := store.Complete(protocol.UIActionAck{RequestID: event.RequestID, Status: protocol.UIActionAckDelivered}); err != nil {
		t.Fatalf("Complete() after resync error = %v", err)
	}
}

// errRetryable is the failure of a dispatch that never reached the broker.
func errRetryable() error {
	return fmt.Errorf("%w: connection reset by the broker", ErrRetryable)
}

// decodeApprovalWith builds an approval node with the given status and node id.
func decodeApprovalWith(t *testing.T, approvalID string, status protocol.ApprovalStatus) (protocol.DeclarativeUINode, error) {
	t.Helper()
	props, err := json.Marshal(protocol.ApprovalProps{
		ApprovalID:      approvalID,
		Title:           "Release the rollout",
		Summary:         "The lead wants to start the rollout.",
		Risk:            protocol.ApprovalRiskLow,
		Status:          status,
		ApproveActionID: testApproveAct,
		RejectActionID:  testRejectAct,
	})
	if err != nil {
		t.Fatalf("marshal approval props: %v", err)
	}
	return protocol.DeclarativeUINode{ID: "art_done_approval", Type: protocol.UINodeApproval, Props: props}, nil
}
