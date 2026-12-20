package genui

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// clickApproval drives one approval click through the runtime.
func clickApproval(t *testing.T, rt *Runtime, requestID string, version int, actionID string) protocol.UIActionAck {
	t.Helper()
	return clickApprovalOn(t, rt, requestID, "art_apr", version, "approval", actionID)
}

// clickApprovalOn drives one approval click of the named card through the
// runtime, so a test can decide cards of more than one session.
func clickApprovalOn(t *testing.T, rt *Runtime, requestID, artifactID string, version int, nodeID, actionID string) protocol.UIActionAck {
	t.Helper()
	ack, err := rt.HandleAction(context.Background(), testActor,
		testEvent(requestID, artifactID, version, nodeID, actionID, protocol.UIActionTargetApprovalDecision))
	if err != nil {
		t.Fatalf("HandleAction(%s): %v", requestID, err)
	}
	return ack
}

// approvalCardOf reads the stored approval card of one artifact and its props.
func approvalCardOf(t *testing.T, rt *Runtime, artifactID, nodeID string) (protocol.UIArtifact, protocol.ApprovalProps) {
	t.Helper()
	artifact, _, err := rt.Artifact(context.Background(), artifactID)
	if err != nil {
		t.Fatalf("Artifact(%s): %v", artifactID, err)
	}
	node, ok := protocol.FindUINode(&artifact.Tree, nodeID)
	if !ok {
		t.Fatalf("artifact %s carries no node %q", artifactID, nodeID)
	}
	props, err := decodeApprovalProps(node)
	if err != nil {
		t.Fatalf("decodeApprovalProps(%s): %v", nodeID, err)
	}
	return artifact, props
}

// approvalStateOf reads the stored approval card of the fixture and its props.
func approvalStateOf(t *testing.T, rt *Runtime) (protocol.UIArtifact, protocol.ApprovalProps) {
	t.Helper()
	artifact, _, err := rt.Artifact(context.Background(), "art_apr")
	if err != nil {
		t.Fatalf("Artifact: %v", err)
	}
	props, err := decodeApprovalProps(&artifact.Tree.Children[0])
	if err != nil {
		t.Fatalf("decodeApprovalProps: %v", err)
	}
	return artifact, props
}

// TestQueuedApprovalDecisionLocksTheApprovalUntilItSettles pins that a queued
// decision is not a decision: the card stays pending, the revision does not move
// and the approvalId is locked against a second click until the worker reports
// the terminal outcome.
func TestQueuedApprovalDecisionLocksTheApprovalUntilItSettles(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckQueued, Message: "queued"}}
	rt, _, pub := testRuntime(t, router)
	rendered := renderApprovalFixture(t, rt)
	pub.take()

	first := clickApproval(t, rt, "req_approve_1", rendered.Revision, "act_approve")
	if first.Status != protocol.UIActionAckQueued || first.UpdatedRevision != 0 {
		t.Fatalf("first click ack = %+v, want queued with no revision change", first)
	}
	artifact, props := approvalStateOf(t, rt)
	if artifact.Revision != rendered.Revision {
		t.Fatalf("revision while queued = %d, want %d", artifact.Revision, rendered.Revision)
	}
	if props.Status != protocol.ApprovalStatusPending {
		t.Fatalf("approval status while queued = %q, want pending", props.Status)
	}
	events := pub.take()
	if len(events) != 1 || events[0].kind != protocol.GenUIEventActionResolved {
		t.Fatalf("events while queued = %+v, want one genui.action.resolved", events)
	}
	if payload := events[0].payload.(protocol.UIActionResolved); payload.Status != protocol.UIActionAckQueued {
		t.Fatalf("queued resolved payload = %+v", payload)
	}

	// A second click on the same approval is answered already_resolved while
	// the decision is in flight: it never reaches the escalation chain again.
	second := clickApproval(t, rt, "req_approve_2", rendered.Revision, "act_approve")
	if second.Status != protocol.UIActionAckAlreadyResolved {
		t.Fatalf("second click ack = %+v, want already_resolved", second)
	}
	if !strings.Contains(second.Message, "still being applied") {
		t.Fatalf("second click message = %q, want it to name the queued decision", second.Message)
	}
	if router.count() != 1 {
		t.Fatalf("router calls = %d, want the queued decision to route once", router.count())
	}
	if len(pub.take()) != 0 {
		t.Fatal("the already_resolved answer published an event")
	}

	// Both requestIds replay their ack and neither routes again.
	if replay := clickApproval(t, rt, "req_approve_2", rendered.Revision, "act_approve"); replay.Status != protocol.UIActionAckAlreadyResolved {
		t.Fatalf("replayed second click ack = %+v, want already_resolved", replay)
	}
	if replay := clickApproval(t, rt, "req_approve_1", rendered.Revision, "act_approve"); replay.Status != protocol.UIActionAckQueued {
		t.Fatalf("replayed queued ack = %+v, want queued", replay)
	}
	if router.count() != 1 {
		t.Fatalf("router calls after replays = %d, want 1", router.count())
	}
}

// TestSettlingAQueuedDecisionWritesItOnlyWhenDelivered pins the success path:
// only a delivered outcome writes the decided status into the card, advances the
// revision, marks the approvalId decided and publishes the artifact update.
func TestSettlingAQueuedDecisionWritesItOnlyWhenDelivered(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckQueued, Message: "queued"}}
	rt, _, pub := testRuntime(t, router)
	ctx := context.Background()
	rendered := renderApprovalFixture(t, rt)
	pub.take()

	if ack := clickApproval(t, rt, "req_approve_1", rendered.Revision, "act_approve"); ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("click ack = %+v, want queued", ack)
	}
	pub.take()

	settled, err := rt.SettleAction(ctx, ActionOutcome{
		SessionID: "sess_1",
		RequestID: "req_approve_1",
		Status:    protocol.UIActionAckDelivered,
		Message:   "escalation card apr_1 approved",
	})
	if err != nil || !settled {
		t.Fatalf("SettleAction(delivered) = %v, %v; want settled", settled, err)
	}
	artifact, props := approvalStateOf(t, rt)
	if props.Status != protocol.ApprovalStatusApproved {
		t.Fatalf("approval status = %q, want approved", props.Status)
	}
	if artifact.Revision != rendered.Revision+1 {
		t.Fatalf("revision after delivery = %d, want %d", artifact.Revision, rendered.Revision+1)
	}
	events := pub.take()
	if len(events) != 2 || events[0].kind != protocol.GenUIEventArtifactUpserted || events[1].kind != protocol.GenUIEventActionResolved {
		t.Fatalf("events = %+v, want upserted then action.resolved", events)
	}
	if payload := events[1].payload.(protocol.UIActionResolved); payload.Status != protocol.UIActionAckDelivered || payload.Revision != artifact.Revision {
		t.Fatalf("resolved payload = %+v, want delivered at revision %d", payload, artifact.Revision)
	}

	// The requestId replays the delivered outcome and never routes again.
	replay := clickApproval(t, rt, "req_approve_1", artifact.Revision, "act_approve")
	if replay.Status != protocol.UIActionAckDelivered || replay.UpdatedRevision != artifact.Revision {
		t.Fatalf("replayed ack = %+v, want delivered at revision %d", replay, artifact.Revision)
	}
	// The approvalId is decided for good: a new click is already_resolved.
	again := clickApproval(t, rt, "req_approve_2", artifact.Revision, "act_approve")
	if again.Status != protocol.UIActionAckAlreadyResolved {
		t.Fatalf("click after delivery ack = %+v, want already_resolved", again)
	}
	if router.count() != 1 {
		t.Fatalf("router calls = %d, want 1", router.count())
	}
}

// TestWithdrawnQueuedDecisionLeavesTheCardPending pins the failure path: a
// denied outcome withdraws the queued decision, the card stays pending at the
// same revision and the user can decide it again under a new requestId.
func TestWithdrawnQueuedDecisionLeavesTheCardPending(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckQueued, Message: "queued"}}
	rt, _, pub := testRuntime(t, router)
	ctx := context.Background()
	rendered := renderApprovalFixture(t, rt)
	pub.take()

	if ack := clickApproval(t, rt, "req_approve_1", rendered.Revision, "act_approve"); ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("click ack = %+v, want queued", ack)
	}
	pub.take()

	settled, err := rt.SettleAction(ctx, ActionOutcome{
		SessionID: "sess_1",
		RequestID: "req_approve_1",
		Status:    protocol.UIActionAckDenied,
		Message:   "the kill switch is engaged",
	})
	if err != nil || !settled {
		t.Fatalf("SettleAction(denied) = %v, %v; want settled", settled, err)
	}
	artifact, props := approvalStateOf(t, rt)
	if props.Status != protocol.ApprovalStatusPending {
		t.Fatalf("approval status after withdrawal = %q, want pending", props.Status)
	}
	if artifact.Revision != rendered.Revision {
		t.Fatalf("revision after withdrawal = %d, want %d", artifact.Revision, rendered.Revision)
	}
	events := pub.take()
	if len(events) != 1 || events[0].kind != protocol.GenUIEventActionResolved {
		t.Fatalf("events after withdrawal = %+v, want one genui.action.resolved", events)
	}
	withdrawn := events[0].payload.(protocol.UIActionResolved)
	if withdrawn.Status != protocol.UIActionAckDenied || withdrawn.Revision != 0 {
		t.Fatalf("withdrawn resolved payload = %+v, want denied at revision 0", withdrawn)
	}

	// The failed requestId replays its failure and never routes again.
	replay := clickApproval(t, rt, "req_approve_1", artifact.Revision, "act_approve")
	if replay.Status != protocol.UIActionAckDenied || !strings.Contains(replay.Message, "kill switch") {
		t.Fatalf("replayed ack = %+v, want the denied failure", replay)
	}
	if router.count() != 1 {
		t.Fatalf("router calls after the failed replay = %d, want 1", router.count())
	}
	if len(pub.take()) != 0 {
		t.Fatal("the replayed failure published an event")
	}

	// The card is decidable again under a new requestId, and this time the
	// delivered outcome writes the decision.
	retry := clickApproval(t, rt, "req_approve_2", artifact.Revision, "act_approve")
	if retry.Status != protocol.UIActionAckQueued {
		t.Fatalf("retry click ack = %+v, want queued", retry)
	}
	if router.count() != 2 {
		t.Fatalf("router calls = %d, want the retry to route again", router.count())
	}
	pub.take()
	if settled, err := rt.SettleAction(ctx, ActionOutcome{
		SessionID: "sess_1",
		RequestID: "req_approve_2",
		Status:    protocol.UIActionAckDelivered,
		Message:   "escalation card apr_1 approved",
	}); err != nil || !settled {
		t.Fatalf("SettleAction(retry delivered) = %v, %v; want settled", settled, err)
	}
	settledArtifact, settledProps := approvalStateOf(t, rt)
	if settledProps.Status != protocol.ApprovalStatusApproved {
		t.Fatalf("approval status after the retry = %q, want approved", settledProps.Status)
	}
	if settledArtifact.Revision != rendered.Revision+1 {
		t.Fatalf("revision after the retry = %d, want %d", settledArtifact.Revision, rendered.Revision+1)
	}
}

// TestSettleActionLeavesQueuedWorkItDoesNotOwn pins that a queued action which
// leaves no approval decision behind - an agent reply - is not owned by
// SettleAction, so the caller keeps publishing its terminal resolution.
func TestSettleActionLeavesQueuedWorkItDoesNotOwn(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckQueued, Message: "queued"}}
	rt, _, pub := testRuntime(t, router)
	ctx := context.Background()
	artifact := testArtifact("art_reply", "sess_reply",
		stackTree(buttonNode("go", "Go", "act_go")),
		replyAction("act_go", "Go"))
	rendered, err := rt.Render(ctx, artifact)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	pub.take()

	ack, err := rt.HandleAction(ctx, testActor, testEvent("req_go", "art_reply", rendered.Revision, "go", "act_go", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction: %v", err)
	}
	if ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("ack = %+v, want queued", ack)
	}
	pub.take()

	settled, err := rt.SettleAction(ctx, ActionOutcome{SessionID: "sess_reply", RequestID: "req_go", Status: protocol.UIActionAckDelivered})
	if err != nil || settled {
		t.Fatalf("SettleAction(queued reply) = %v, %v; want not settled and no error", settled, err)
	}
	if settled, err := rt.SettleAction(ctx, ActionOutcome{SessionID: "sess_reply", RequestID: "req_unknown", Status: protocol.UIActionAckDelivered}); err != nil || settled {
		t.Fatalf("SettleAction(unknown request) = %v, %v; want not settled and no error", settled, err)
	}
	// The idempotency key is the pair (sessionId, requestId): the same requestId
	// of another session is another decision, and settling it must not reach the
	// queued decision of this one.
	if settled, err := rt.SettleAction(ctx, ActionOutcome{SessionID: "sess_other", RequestID: "req_go", Status: protocol.UIActionAckDelivered}); err != nil || settled {
		t.Fatalf("SettleAction(other session, same requestId) = %v, %v; want not settled and no error", settled, err)
	}
	if len(pub.take()) != 0 {
		t.Fatal("SettleAction published an event for a queued action it does not own")
	}
	after, _, err := rt.Artifact(ctx, "art_reply")
	if err != nil {
		t.Fatalf("Artifact: %v", err)
	}
	if after.Revision != rendered.Revision {
		t.Fatalf("revision = %d, want %d", after.Revision, rendered.Revision)
	}

	if _, err := rt.SettleAction(ctx, ActionOutcome{SessionID: "sess_reply", RequestID: "", Status: protocol.UIActionAckDelivered}); !errors.Is(err, ErrRequestIDInvalid) {
		t.Fatalf("SettleAction(empty requestId) error = %v, want ErrRequestIDInvalid", err)
	}
	if _, err := rt.SettleAction(ctx, ActionOutcome{RequestID: "req_go", Status: protocol.UIActionAckDelivered}); !errors.Is(err, ErrSessionIDInvalid) {
		t.Fatalf("SettleAction(empty sessionId) error = %v, want ErrSessionIDInvalid", err)
	}
	if _, err := rt.SettleAction(ctx, ActionOutcome{SessionID: "sess_reply", RequestID: "req_go", Status: protocol.UIActionAckQueued}); err == nil {
		t.Fatal("SettleAction(queued status) error = nil, want a rejected status")
	}
}

// TestRestartWithdrawsAQueuedDecisionLeftInTheStore pins the restart path: a
// queued decision the new boot finds in its store belongs to a worker that died
// with the previous boot, so the runtime withdraws it, publishes the error
// resolution and reports it for the audit trail, and the card is decidable
// again.
func TestRestartWithdrawsAQueuedDecisionLeftInTheStore(t *testing.T) {
	t.Parallel()
	store := NewMemoryStore()
	ctx := context.Background()

	firstRouter := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckQueued, Message: "queued"}}
	firstPub := &recordingPublisher{}
	firstRT, err := NewRuntime(store,
		WithClock(newFakeClock().Now),
		WithPublisher(firstPub),
		WithBootID("boot-1"),
		WithActionRouter(firstRouter),
	)
	if err != nil {
		t.Fatalf("NewRuntime(first boot): %v", err)
	}
	rendered := renderApprovalFixture(t, firstRT)
	if ack := clickApproval(t, firstRT, "req_approve_1", rendered.Revision, "act_approve"); ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("click ack = %+v, want queued", ack)
	}
	record, err := store.LoadSession(ctx, "sess_1")
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if len(record.PendingDecisions) != 1 {
		t.Fatalf("persisted pending decisions = %+v, want one", record.PendingDecisions)
	}
	if pending := record.PendingDecisions[0]; pending.RequestID != "req_approve_1" || pending.ApprovalID != "apr_1" || pending.Outcome != protocol.ApprovalStatusApproved {
		t.Fatalf("persisted pending decision = %+v", pending)
	}

	secondRouter := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckQueued, Message: "queued"}}
	secondPub := &recordingPublisher{}
	var abandoned []AbandonedDecision
	secondRT, err := NewRuntime(store,
		WithClock(newFakeClock().Now),
		WithPublisher(secondPub),
		WithBootID("boot-2"),
		WithActionRouter(secondRouter),
		WithAbandonedDecisionObserver(func(decision AbandonedDecision) {
			abandoned = append(abandoned, decision)
		}),
	)
	if err != nil {
		t.Fatalf("NewRuntime(second boot): %v", err)
	}
	artifact, props := approvalStateOf(t, secondRT)
	if props.Status != protocol.ApprovalStatusPending {
		t.Fatalf("approval status after the restart = %q, want pending", props.Status)
	}
	if artifact.Revision != rendered.Revision {
		t.Fatalf("revision after the restart = %d, want %d", artifact.Revision, rendered.Revision)
	}
	if len(abandoned) != 1 {
		t.Fatalf("abandoned decisions = %+v, want one", abandoned)
	}
	if abandoned[0].SessionID != "sess_1" || abandoned[0].ApprovalID != "apr_1" ||
		abandoned[0].RequestID != "req_approve_1" || abandoned[0].Actor != testActor ||
		!strings.Contains(abandoned[0].Reason, "restarted") ||
		!strings.Contains(abandoned[0].Reason, "outcome is unknown") ||
		!strings.Contains(abandoned[0].Reason, "supervisor may already have applied it") {
		t.Fatalf("abandoned decision = %+v", abandoned[0])
	}
	events := secondPub.take()
	if len(events) != 1 || events[0].kind != protocol.GenUIEventActionResolved {
		t.Fatalf("events after the restart = %+v, want one genui.action.resolved", events)
	}
	if payload := events[0].payload.(protocol.UIActionResolved); payload.Status != protocol.UIActionAckError || payload.RequestID != "req_approve_1" {
		t.Fatalf("abandoned resolved payload = %+v", payload)
	}
	record, err = store.LoadSession(ctx, "sess_1")
	if err != nil {
		t.Fatalf("LoadSession after the restart: %v", err)
	}
	if len(record.PendingDecisions) != 0 {
		t.Fatalf("persisted pending decisions after the withdrawal = %+v, want none", record.PendingDecisions)
	}
	for _, proc := range record.Processed {
		if proc.RequestID == "req_approve_1" && proc.Ack.Status != protocol.UIActionAckError {
			t.Fatalf("persisted ack of the abandoned decision = %+v, want error", proc.Ack)
		}
	}

	// The abandoned requestId replays its error; a new click decides the card.
	if replay := clickApproval(t, secondRT, "req_approve_1", rendered.Revision, "act_approve"); replay.Status != protocol.UIActionAckError {
		t.Fatalf("replayed abandoned ack = %+v, want error", replay)
	}
	if secondRouter.count() != 0 {
		t.Fatalf("router calls after the abandoned replay = %d, want 0", secondRouter.count())
	}
	if retry := clickApproval(t, secondRT, "req_approve_2", rendered.Revision, "act_approve"); retry.Status != protocol.UIActionAckQueued {
		t.Fatalf("retry after the restart ack = %+v, want queued", retry)
	}
	if secondRouter.count() != 1 {
		t.Fatalf("router calls after the retry = %d, want 1", secondRouter.count())
	}
	secondPub.take()
	if settled, err := secondRT.SettleAction(ctx, ActionOutcome{
		SessionID: "sess_1",
		RequestID: "req_approve_2",
		Status:    protocol.UIActionAckDelivered,
		Message:   "escalation card apr_1 approved",
	}); err != nil || !settled {
		t.Fatalf("SettleAction(delivered) = %v, %v; want settled", settled, err)
	}
	settledArtifact, settledProps := approvalStateOf(t, secondRT)
	if settledProps.Status != protocol.ApprovalStatusApproved {
		t.Fatalf("approval status after the retry = %q, want approved", settledProps.Status)
	}
	if settledArtifact.Revision != rendered.Revision+1 {
		t.Fatalf("revision after the retry = %d, want %d", settledArtifact.Revision, rendered.Revision+1)
	}
}

// TestQueuedDecisionsOfTwoSessionsSharingARequestIDAreIndependent pins the
// idempotency key of a queued decision: it is the pair (sessionId, requestId),
// not the requestId alone. Two sessions may name their requests the same way, so
// a settle must reach only the queued decision of the session it names - neither
// the artifact nor the lock of the other session may move.
func TestQueuedDecisionsOfTwoSessionsSharingARequestIDAreIndependent(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckQueued, Message: "queued"}}
	rt, _, pub := testRuntime(t, router)
	ctx := context.Background()

	first := testArtifact("art_apr", "sess_1",
		stackTree(approvalNode("approval", "apr_1", "pending", "act_approve", "act_reject")),
		approveAction("act_approve"), approveAction("act_reject"))
	renderedFirst, err := rt.Render(ctx, first)
	if err != nil {
		t.Fatalf("Render(sess_1 card): %v", err)
	}
	second := testArtifact("art_apr_b", "sess_2",
		stackTree(approvalNode("approval_b", "apr_2", "pending", "act_approve_b", "act_reject_b")),
		approveAction("act_approve_b"), approveAction("act_reject_b"))
	renderedSecond, err := rt.Render(ctx, second)
	if err != nil {
		t.Fatalf("Render(sess_2 card): %v", err)
	}
	pub.take()

	// Both sessions queue a decision under the same requestId.
	if ack := clickApprovalOn(t, rt, "req_shared", "art_apr", renderedFirst.Revision, "approval", "act_approve"); ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("sess_1 click ack = %+v, want queued", ack)
	}
	if ack := clickApprovalOn(t, rt, "req_shared", "art_apr_b", renderedSecond.Revision, "approval_b", "act_approve_b"); ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("sess_2 click ack = %+v, want queued", ack)
	}
	pub.take()

	// The worker of sess_1 reports a failure: only the decision of sess_1 is
	// withdrawn, so apr_1 is free again.
	settled, err := rt.SettleAction(ctx, ActionOutcome{
		SessionID: "sess_1",
		RequestID: "req_shared",
		Status:    protocol.UIActionAckDenied,
		Message:   "the kill switch is engaged",
	})
	if err != nil || !settled {
		t.Fatalf("SettleAction(sess_1 denied) = %v, %v; want settled", settled, err)
	}
	withdrawnArtifact, withdrawnProps := approvalCardOf(t, rt, "art_apr", "approval")
	if withdrawnProps.Status != protocol.ApprovalStatusPending || withdrawnArtifact.Revision != renderedFirst.Revision {
		t.Fatalf("sess_1 card after its own withdrawal = %+v at revision %d, want pending at %d",
			withdrawnProps, withdrawnArtifact.Revision, renderedFirst.Revision)
	}
	if ack := clickApprovalOn(t, rt, "req_sess_1_retry", "art_apr", withdrawnArtifact.Revision, "approval", "act_approve"); ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("sess_1 retry ack = %+v, want queued: the withdrawn decision freed apr_1", ack)
	}

	// The queued decision of sess_2 is untouched: its card is still pending and
	// still locked against a second click, and it settles when its own worker
	// reports the outcome.
	lockedArtifact, lockedProps := approvalCardOf(t, rt, "art_apr_b", "approval_b")
	if lockedProps.Status != protocol.ApprovalStatusPending || lockedArtifact.Revision != renderedSecond.Revision {
		t.Fatalf("sess_2 card after the settle of sess_1 = %+v at revision %d, want pending at %d",
			lockedProps, lockedArtifact.Revision, renderedSecond.Revision)
	}
	if ack := clickApprovalOn(t, rt, "req_sess_2_second", "art_apr_b", lockedArtifact.Revision, "approval_b", "act_approve_b"); ack.Status != protocol.UIActionAckAlreadyResolved {
		t.Fatalf("sess_2 second click ack = %+v, want already_resolved: its decision is still in flight", ack)
	}
	// The session that already settled cannot settle the same requestId again,
	// and the other session's outcome still applies to its own card.
	if settled, err := rt.SettleAction(ctx, ActionOutcome{SessionID: "sess_1", RequestID: "req_shared", Status: protocol.UIActionAckDelivered}); err != nil || settled {
		t.Fatalf("SettleAction(sess_1 delivered, already settled) = %v, %v; want not settled and no error", settled, err)
	}
	if settled, err := rt.SettleAction(ctx, ActionOutcome{
		SessionID: "sess_2",
		RequestID: "req_shared",
		Status:    protocol.UIActionAckDelivered,
		Message:   "escalation card apr_2 approved",
	}); err != nil || !settled {
		t.Fatalf("SettleAction(sess_2 delivered) = %v, %v; want settled", settled, err)
	}
	settledArtifact, settledProps := approvalCardOf(t, rt, "art_apr_b", "approval_b")
	if settledProps.Status != protocol.ApprovalStatusApproved {
		t.Fatalf("sess_2 approval status = %q, want approved", settledProps.Status)
	}
	if settledArtifact.Revision != renderedSecond.Revision+1 {
		t.Fatalf("sess_2 revision = %d, want %d", settledArtifact.Revision, renderedSecond.Revision+1)
	}
	if _, props := approvalCardOf(t, rt, "art_apr", "approval"); props.Status != protocol.ApprovalStatusPending {
		t.Fatalf("sess_1 card after the settle of sess_2 = %q, want pending: no other session may write it", props.Status)
	}
}

// TestDeliveredQueuedDecisionLeavesAReplacedApprovalCardPending pins that a
// delivered outcome writes into the card the decision was made on and nowhere
// else: a patch that replaced the approval node with one of another approvalId
// while the decision was queued leaves that replacement pending, so no approval
// is marked decided that no escalation ever applied.
func TestDeliveredQueuedDecisionLeavesAReplacedApprovalCardPending(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckQueued, Message: "queued"}}
	rt, _, pub := testRuntime(t, router)
	ctx := context.Background()
	rendered := renderApprovalFixture(t, rt)
	pub.take()

	if ack := clickApproval(t, rt, "req_approve_1", rendered.Revision, "act_approve"); ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("click ack = %+v, want queued", ack)
	}
	pub.take()

	// A patch swaps the approval card of the node for another approval while the
	// first decision is still queued on the worker.
	replacement, err := json.Marshal(protocol.ApprovalProps{
		ApprovalID:      "apr_2",
		Title:           "Merge pull request 60",
		Risk:            protocol.ApprovalRiskHigh,
		Status:          protocol.ApprovalStatusPending,
		Summary:         "Second approval",
		ApproveActionID: "act_approve",
		RejectActionID:  "act_reject",
	})
	if err != nil {
		t.Fatalf("encoding apr_2 props: %v", err)
	}
	patched, err := rt.Patch(ctx, PatchRequest{
		ArtifactID:   "art_apr",
		SessionID:    "sess_1",
		BaseRevision: rendered.Revision,
		Patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{
			{Op: protocol.UIPatchOpSetProps, NodeID: "approval", Props: replacement},
		}},
	})
	if err != nil {
		t.Fatalf("Patch(apr_1 -> apr_2): %v", err)
	}
	pub.take()

	settled, err := rt.SettleAction(ctx, ActionOutcome{
		SessionID: "sess_1",
		RequestID: "req_approve_1",
		Status:    protocol.UIActionAckDelivered,
		Message:   "escalation card apr_1 approved",
	})
	if err != nil || !settled {
		t.Fatalf("SettleAction(delivered) = %v, %v; want settled", settled, err)
	}
	artifact, props := approvalStateOf(t, rt)
	if props.ApprovalID != "apr_2" || props.Status != protocol.ApprovalStatusPending {
		t.Fatalf("replacement card after the delivered decision = %+v, want apr_2 still pending", props)
	}
	if artifact.Revision != patched.Revision {
		t.Fatalf("revision after the delivered decision = %d, want %d: the replaced card is left untouched",
			artifact.Revision, patched.Revision)
	}
	events := pub.take()
	if len(events) != 1 || events[0].kind != protocol.GenUIEventActionResolved {
		t.Fatalf("events after the delivered decision = %+v, want one genui.action.resolved", events)
	}
	if payload := events[0].payload.(protocol.UIActionResolved); payload.Status != protocol.UIActionAckDelivered || payload.Revision != 0 {
		t.Fatalf("resolved payload = %+v, want delivered at revision 0", payload)
	}

	// The replacement approval was never decided, so it can be decided now and
	// that decision does write its card.
	if ack := clickApproval(t, rt, "req_approve_2", artifact.Revision, "act_approve"); ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("replacement click ack = %+v, want queued", ack)
	}
	pub.take()
	if settled, err := rt.SettleAction(ctx, ActionOutcome{
		SessionID: "sess_1",
		RequestID: "req_approve_2",
		Status:    protocol.UIActionAckDelivered,
		Message:   "escalation card apr_2 approved",
	}); err != nil || !settled {
		t.Fatalf("SettleAction(apr_2 delivered) = %v, %v; want settled", settled, err)
	}
	decidedArtifact, decidedProps := approvalStateOf(t, rt)
	if decidedProps.ApprovalID != "apr_2" || decidedProps.Status != protocol.ApprovalStatusApproved {
		t.Fatalf("replacement card after its own decision = %+v, want apr_2 approved", decidedProps)
	}
	if decidedArtifact.Revision != patched.Revision+1 {
		t.Fatalf("revision = %d, want %d", decidedArtifact.Revision, patched.Revision+1)
	}
}
