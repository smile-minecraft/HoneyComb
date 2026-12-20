package genui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestHandleActionPersistsInFlightPlaceholderBeforeRouting(t *testing.T) {
	t.Parallel()
	store := newRecordingStore()
	clock := newFakeClock()
	router := &inspectingRouter{}
	var placeholder ProcessedRequest
	var found bool
	router.onRoute = func(protocol.UIActionEvent, protocol.UIArtifact) {
		record, err := store.LoadSession(context.Background(), "sess_1")
		if err != nil {
			t.Errorf("LoadSession during routing: %v", err)
			return
		}
		for _, proc := range record.Processed {
			if proc.RequestID == "req_1" {
				placeholder, found = proc, true
			}
		}
	}
	rt, err := NewRuntime(store, WithClock(clock.Now), WithBootID("boot"), WithActionRouter(router))
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	ctx := context.Background()
	rendered := renderReplyFixture(t, rt)

	ack, err := rt.HandleAction(ctx, testActor, testEvent("req_1", "art_1", rendered.Revision, "refresh", "act_refresh", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction: %v", err)
	}
	if ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("ack = %+v, want delivered", ack)
	}
	if !found {
		t.Fatal("the ActionRouter ran before the in-flight placeholder was persisted")
	}
	if !placeholder.Pending {
		t.Fatalf("placeholder = %+v, want the pending flag", placeholder)
	}
	if placeholder.Ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("placeholder ack = %+v, want the queued in-flight ack", placeholder.Ack)
	}
	if placeholder.ArtifactID != "art_1" || placeholder.NodeID != "refresh" || placeholder.ActionID != "act_refresh" {
		t.Fatalf("placeholder names %q/%q/%q, want art_1/refresh/act_refresh",
			placeholder.ArtifactID, placeholder.NodeID, placeholder.ActionID)
	}
	settled, ok := store.savedProcessed(t, "req_1")
	if !ok {
		t.Fatal("the settled record is missing from the session document")
	}
	if settled.Pending {
		t.Fatalf("settled record = %+v, want the placeholder replaced", settled)
	}
	if settled.Ack != ack {
		t.Fatalf("settled ack = %+v, want %+v", settled.Ack, ack)
	}
}

func TestHandleActionDoesNotRedeliverWhenTheFinalSaveFails(t *testing.T) {
	t.Parallel()
	store := newRecordingStore()
	clock := newFakeClock()
	router := &inspectingRouter{}
	rt, err := NewRuntime(store, WithClock(clock.Now), WithBootID("boot"), WithActionRouter(router))
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	ctx := context.Background()
	rendered := renderReplyFixture(t, rt)

	// Every save of a settled record fails: the action is delivered while the
	// session document keeps the in-flight placeholder.
	store.setFailSave(func(record SessionRecord) error {
		for _, proc := range record.Processed {
			if proc.RequestID == "req_1" && !proc.Pending {
				return errors.New("simulated disk failure")
			}
		}
		return nil
	})
	event := testEvent("req_1", "art_1", rendered.Revision, "refresh", "act_refresh", protocol.UIActionTargetAgentReply)
	ack, err := rt.HandleAction(ctx, testActor, event)
	if err == nil {
		t.Fatal("HandleAction returned nil error while the outcome could not be persisted")
	}
	if ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("ack = %+v, want the delivered outcome reported alongside the save error", ack)
	}
	if router.count() != 1 {
		t.Fatalf("router calls = %d, want 1", router.count())
	}

	// The process still answers consistently with the outcome it delivered.
	again, againErr := rt.HandleAction(ctx, testActor, event)
	if againErr != nil || again != ack {
		t.Fatalf("in-process retry = %+v, %v; want %+v, nil", again, againErr, ack)
	}
	if router.count() != 1 {
		t.Fatalf("router calls after in-process retry = %d, want 1", router.count())
	}

	// A restart finds the placeholder and replays it instead of delivering the
	// action a second time.
	store.setFailSave(nil)
	restarted, err := NewRuntime(store, WithClock(clock.Now), WithBootID("boot-2"), WithActionRouter(router))
	if err != nil {
		t.Fatalf("NewRuntime(restarted): %v", err)
	}
	replay, err := restarted.HandleAction(ctx, testActor, event)
	if err != nil {
		t.Fatalf("HandleAction(replay after restart): %v", err)
	}
	if replay.Status != protocol.UIActionAckQueued {
		t.Fatalf("replayed ack = %+v, want the queued in-flight outcome", replay)
	}
	if router.count() != 1 {
		t.Fatalf("router calls after restart = %d, want 1: the placeholder must stop a second delivery", router.count())
	}
}

func TestHandleActionRouterErrorIsSettledAndNeverRetried(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{err: errors.New("bot channel is offline")}
	rt, _, _ := testRuntime(t, router)
	ctx := context.Background()
	rendered := renderReplyFixture(t, rt)

	ack, err := rt.HandleAction(ctx, testActor, testEvent("req_err", "art_1", rendered.Revision, "refresh", "act_refresh", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction: %v", err)
	}
	if ack.Status != protocol.UIActionAckError || !strings.Contains(ack.Message, "offline") {
		t.Fatalf("ack = %+v, want an error ack carrying the router failure", ack)
	}
	if router.count() != 1 {
		t.Fatalf("router calls = %d, want 1", router.count())
	}
	// The same requestId is settled for good: the client retries with a new one.
	again, err := rt.HandleAction(ctx, testActor, testEvent("req_err", "art_1", rendered.Revision, "refresh", "act_refresh", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction(replay): %v", err)
	}
	if again != ack {
		t.Fatalf("replayed ack = %+v, want %+v", again, ack)
	}
	if router.count() != 1 {
		t.Fatalf("router calls after replaying an error ack = %d, want 1", router.count())
	}
	retry, err := rt.HandleAction(ctx, testActor, testEvent("req_err_retry", "art_1", rendered.Revision, "refresh", "act_refresh", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction(retry with a new requestId): %v", err)
	}
	if retry.Status != protocol.UIActionAckError || router.count() != 2 {
		t.Fatalf("retry ack = %+v with %d calls, want an error ack and a second delivery attempt", retry, router.count())
	}
}

func TestHandleActionUsesTrustedActorNotTheClientClaim(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{}
	rt, _, _ := testRuntime(t, router)
	ctx := context.Background()
	rendered := renderReplyFixture(t, rt)

	event := testEvent("req_actor", "art_1", rendered.Revision, "refresh", "act_refresh", protocol.UIActionTargetAgentReply)
	if event.Actor == testActor {
		t.Fatal("the fixture event must claim a different actor than the trusted layer")
	}
	if _, err := rt.HandleAction(ctx, testActor, event); err != nil {
		t.Fatalf("HandleAction: %v", err)
	}
	if got := router.last(t).event.Actor; got != testActor {
		t.Fatalf("routed actor = %q, want the trusted actor %q", got, testActor)
	}

	// Without a trusted actor the host refuses the event outright.
	refused := testEvent("req_no_actor", "art_1", rendered.Revision, "refresh", "act_refresh", protocol.UIActionTargetAgentReply)
	if _, err := rt.HandleAction(ctx, "   ", refused); !errors.Is(err, ErrActorRequired) {
		t.Fatalf("HandleAction(empty actor) error = %v, want ErrActorRequired", err)
	}
	if router.count() != 1 {
		t.Fatalf("router calls = %d, want 1", router.count())
	}
	// The refused requestId was not recorded, so a properly authenticated
	// delivery of it still goes through.
	if _, err := rt.HandleAction(ctx, testActor, refused); err != nil {
		t.Fatalf("HandleAction(after authenticated retry): %v", err)
	}
	if router.count() != 2 {
		t.Fatalf("router calls = %d, want 2", router.count())
	}
}

func TestHandleActionRejectsOversizedValues(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{}
	rt, _, _ := testRuntime(t, router)
	ctx := context.Background()
	form := testArtifact("art_form", "sess_1",
		stackTree(formNode("form", "act_submit", "")),
		replyAction("act_submit", "Submit"))
	rendered, err := rt.Render(ctx, form)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	tooBig := testEvent("req_big", "art_form", rendered.Revision, "form", "act_submit", protocol.UIActionTargetAgentReply)
	tooBig.Values = map[string]string{"blob": strings.Repeat("x", MaxActionValuesBytes+1)}
	if _, err := rt.HandleAction(ctx, testActor, tooBig); !errors.Is(err, ErrValuesTooLarge) {
		t.Fatalf("HandleAction(oversized values) error = %v, want ErrValuesTooLarge", err)
	}
	if router.count() != 0 {
		t.Fatalf("router calls = %d, want 0", router.count())
	}

	atLimit := testEvent("req_limit", "art_form", rendered.Revision, "form", "act_submit", protocol.UIActionTargetAgentReply)
	atLimit.Values = map[string]string{"blob": strings.Repeat("x", MaxActionValuesBytes-len("blob"))}
	if _, err := rt.HandleAction(ctx, testActor, atLimit); err != nil {
		t.Fatalf("HandleAction(values at the limit): %v", err)
	}
	if router.count() != 1 {
		t.Fatalf("router calls = %d, want 1", router.count())
	}
}

func TestHandleActionKeepsRequestIDScopedToItsSession(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{}
	rt, _, _ := testRuntime(t, router)
	ctx := context.Background()
	for _, fixture := range []struct{ artifactID, sessionID string }{
		{"art_a", "sess_a"},
		{"art_b", "sess_b"},
	} {
		artifact := testArtifact(fixture.artifactID, fixture.sessionID,
			stackTree(textNode("badge", "x"), buttonNode("refresh", "Refresh", "act_refresh")),
			replyAction("act_refresh", "Refresh"))
		if _, err := rt.Render(ctx, artifact); err != nil {
			t.Fatalf("Render(%s): %v", fixture.artifactID, err)
		}
	}
	// The same requestId in two sessions is two independent actions: the
	// idempotency key is the pair (sessionId, requestId).
	for _, fixture := range []struct{ artifactID, sessionID string }{
		{"art_a", "sess_a"},
		{"art_b", "sess_b"},
	} {
		ack, err := rt.HandleAction(ctx, testActor, testEvent("req_shared", fixture.artifactID, 1, "refresh", "act_refresh", protocol.UIActionTargetAgentReply))
		if err != nil {
			t.Fatalf("HandleAction(%s): %v", fixture.sessionID, err)
		}
		if ack.Status != protocol.UIActionAckDelivered {
			t.Fatalf("ack(%s) = %+v, want delivered", fixture.sessionID, ack)
		}
	}
	if router.count() != 2 {
		t.Fatalf("router calls = %d, want one delivery per session", router.count())
	}
}

func TestRuntimeCapsProcessedRequestsPerSession(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{}
	rt, _, _ := testRuntime(t, router, WithMaxProcessedRequests(2))
	ctx := context.Background()
	rendered := renderReplyFixture(t, rt)

	for i := 0; i < 3; i++ {
		requestID := fmt.Sprintf("req_%d", i)
		if _, err := rt.HandleAction(ctx, testActor, testEvent(requestID, "art_1", rendered.Revision, "refresh", "act_refresh", protocol.UIActionTargetAgentReply)); err != nil {
			t.Fatalf("HandleAction(%s): %v", requestID, err)
		}
	}
	if router.count() != 3 {
		t.Fatalf("router calls = %d, want 3", router.count())
	}
	// The newest requestId still replays; the oldest record was dropped, so it
	// is routed again.
	if _, err := rt.HandleAction(ctx, testActor, testEvent("req_2", "art_1", rendered.Revision, "refresh", "act_refresh", protocol.UIActionTargetAgentReply)); err != nil {
		t.Fatalf("HandleAction(replay of the newest): %v", err)
	}
	if router.count() != 3 {
		t.Fatalf("router calls after replaying the newest record = %d, want 3", router.count())
	}
	if _, err := rt.HandleAction(ctx, testActor, testEvent("req_0", "art_1", rendered.Revision, "refresh", "act_refresh", protocol.UIActionTargetAgentReply)); err != nil {
		t.Fatalf("HandleAction(dropped record): %v", err)
	}
	if router.count() != 4 {
		t.Fatalf("router calls after the cap dropped the oldest record = %d, want 4", router.count())
	}
}

func TestRuntimeExpiresProcessedRequestsByTTL(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{}
	rt, clock, _ := testRuntime(t, router, WithProcessedRequestTTL(time.Minute))
	ctx := context.Background()
	rendered := renderReplyFixture(t, rt)

	event := testEvent("req_ttl", "art_1", rendered.Revision, "refresh", "act_refresh", protocol.UIActionTargetAgentReply)
	if _, err := rt.HandleAction(ctx, testActor, event); err != nil {
		t.Fatalf("HandleAction: %v", err)
	}
	clock.Advance(30 * time.Second)
	if _, err := rt.HandleAction(ctx, testActor, event); err != nil {
		t.Fatalf("HandleAction(replay inside the ttl): %v", err)
	}
	if router.count() != 1 {
		t.Fatalf("router calls = %d, want 1 while the record is fresh", router.count())
	}
	clock.Advance(2 * time.Minute)
	if _, err := rt.HandleAction(ctx, testActor, event); err != nil {
		t.Fatalf("HandleAction(replay after the ttl): %v", err)
	}
	if router.count() != 2 {
		t.Fatalf("router calls = %d, want 2 once the record expired", router.count())
	}
}

func TestRuntimeRejectsOversizedSessionID(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t, &fakeRouter{})
	ctx := context.Background()
	tooLong := strings.Repeat("s", MaxSessionIDLength+1)
	artifact := testArtifact("art_long", tooLong, stackTree(textNode("badge", "x")))
	if _, err := rt.Render(ctx, artifact); !errors.Is(err, ErrSessionIDInvalid) {
		t.Fatalf("Render(oversized sessionId) error = %v, want ErrSessionIDInvalid", err)
	}

	store, err := NewFileStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	if err := store.SaveSession(ctx, SessionRecord{SessionID: tooLong}); !errors.Is(err, ErrSessionIDInvalid) {
		t.Fatalf("SaveSession(oversized sessionId) error = %v, want ErrSessionIDInvalid", err)
	}
	if _, err := store.LoadSession(ctx, tooLong); !errors.Is(err, ErrSessionIDInvalid) {
		t.Fatalf("LoadSession(oversized sessionId) error = %v, want ErrSessionIDInvalid", err)
	}
}

func TestApprovalIDIsDecidedOncePerSession(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	rt, _, _ := testRuntime(t, router)
	ctx := context.Background()

	// Two cards carrying the same approvalId under different node ids, both
	// rendered while the approval is still pending.
	first := testArtifact("art_apr_a", "sess_1",
		stackTree(approvalNode("approval", "apr_1", "pending", "act_approve", "act_reject")),
		approveAction("act_approve"), approveAction("act_reject"))
	renderedFirst, err := rt.Render(ctx, first)
	if err != nil {
		t.Fatalf("Render(first card): %v", err)
	}
	second := testArtifact("art_apr_b", "sess_1",
		stackTree(approvalNode("approval_copy", "apr_1", "pending", "act_approve_b", "act_reject_b")),
		approveAction("act_approve_b"), approveAction("act_reject_b"))
	if _, err := rt.Render(ctx, second); err != nil {
		t.Fatalf("Render(second card): %v", err)
	}

	decided, err := rt.HandleAction(ctx, testActor, testEvent("req_approve", "art_apr_a", renderedFirst.Revision, "approval", "act_approve", protocol.UIActionTargetApprovalDecision))
	if err != nil {
		t.Fatalf("HandleAction(approve): %v", err)
	}
	if decided.Status != protocol.UIActionAckDelivered {
		t.Fatalf("decision ack = %+v, want delivered", decided)
	}

	// The same approvalId under another node id is already settled.
	again, err := rt.HandleAction(ctx, testActor, testEvent("req_approve_copy", "art_apr_b", 1, "approval_copy", "act_approve_b", protocol.UIActionTargetApprovalDecision))
	if err != nil {
		t.Fatalf("HandleAction(second card): %v", err)
	}
	if again.Status != protocol.UIActionAckAlreadyResolved {
		t.Fatalf("second card ack = %+v, want already_resolved", again)
	}
	if router.count() != 1 {
		t.Fatalf("router calls = %d, want 1", router.count())
	}

	// A fresh card may not reopen the decided approvalId.
	reopen := testArtifact("art_apr_c", "sess_1",
		stackTree(approvalNode("approval_v3", "apr_1", "pending", "act_approve_c", "act_reject_c")),
		approveAction("act_approve_c"), approveAction("act_reject_c"))
	if _, err := rt.Render(ctx, reopen); !errors.Is(err, ErrForgedApproval) {
		t.Fatalf("Render(reopened approvalId) error = %v, want ErrForgedApproval", err)
	}
}

func TestValidateActionBindingsKeepsApprovalDecisionsOnApprovalNodes(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t, &fakeRouter{})
	ctx := context.Background()

	// A button and a form may not expose an approval_decision action.
	for _, node := range []protocol.DeclarativeUINode{
		buttonNode("approve_button", "Approve", "act_approve"),
		formNode("approve_form", "act_approve", ""),
	} {
		artifact := testArtifact("art_forged_target", "sess_1",
			stackTree(node, approvalNode("approval", "apr_1", "pending", "act_approve", "act_reject")),
			approveAction("act_approve"), approveAction("act_reject"))
		if _, err := rt.Render(ctx, artifact); !errors.Is(err, ErrActionTargetMismatch) {
			t.Fatalf("Render(%s node binding approval_decision) error = %v, want ErrActionTargetMismatch", node.Type, err)
		}
	}

	// The same action id exposed by the approval node itself is accepted.
	ok := testArtifact("art_ok", "sess_1",
		stackTree(approvalNode("approval", "apr_1", "pending", "act_approve", "act_reject")),
		approveAction("act_approve"), approveAction("act_reject"))
	if _, err := rt.Render(ctx, ok); err != nil {
		t.Fatalf("Render(approval node binding approval_decision): %v", err)
	}
}
