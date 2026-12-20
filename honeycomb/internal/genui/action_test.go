package genui

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// renderReplyFixture renders an inline artifact with one button action and
// returns the stored revision.
func renderReplyFixture(t *testing.T, rt *Runtime, extraChildren ...protocol.DeclarativeUINode) protocol.UIArtifact {
	t.Helper()
	children := append([]protocol.DeclarativeUINode{
		textNode("badge", "first"),
		buttonNode("refresh", "Refresh", "act_refresh"),
	}, extraChildren...)
	artifact := testArtifact("art_1", "sess_1", stackTree(children...), replyAction("act_refresh", "Refresh"))
	rendered, err := rt.Render(context.Background(), artifact)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	return rendered
}

// renderApprovalFixture renders an inline artifact whose approval node is
// pending with two approval_decision actions.
func renderApprovalFixture(t *testing.T, rt *Runtime) protocol.UIArtifact {
	t.Helper()
	artifact := testArtifact("art_apr", "sess_1",
		stackTree(approvalNode("approval", "apr_1", "pending", "act_approve", "act_reject")),
		approveAction("act_approve"), approveAction("act_reject"))
	rendered, err := rt.Render(context.Background(), artifact)
	if err != nil {
		t.Fatalf("Render approval: %v", err)
	}
	return rendered
}

func TestHandleActionRoutesAgentReplyAndPublishesResolved(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	rt, _, pub := testRuntime(t, router)
	ctx := context.Background()
	renderReplyFixture(t, rt)
	pub.take()

	event := testEvent("req_1", "art_1", 1, "refresh", "act_refresh", protocol.UIActionTargetAgentReply)
	ack, err := rt.HandleAction(ctx, testActor, event)
	if err != nil {
		t.Fatalf("HandleAction: %v", err)
	}
	if ack.RequestID != "req_1" || ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("ack = %+v, want delivered req_1", ack)
	}
	if ack.UpdatedRevision != 0 {
		t.Fatalf("ack.UpdatedRevision = %d, want 0 for a reply that changes no tree", ack.UpdatedRevision)
	}
	if err := ack.Validate(); err != nil {
		t.Fatalf("ack.Validate: %v", err)
	}
	if router.count() != 1 {
		t.Fatalf("router calls = %d, want 1", router.count())
	}
	if call := router.last(t); call.event.RequestID != "req_1" || call.artifact.ID != "art_1" {
		t.Fatalf("routed call = %+v", call)
	}
	events := pub.take()
	if len(events) != 1 || events[0].kind != protocol.GenUIEventActionResolved {
		t.Fatalf("events = %+v, want one genui.action.resolved", events)
	}
	payload, ok := events[0].payload.(protocol.UIActionResolved)
	if !ok {
		t.Fatalf("payload type = %T", events[0].payload)
	}
	if payload.RequestID != "req_1" || payload.ArtifactID != "art_1" || payload.NodeID != "refresh" ||
		payload.ActionID != "act_refresh" || payload.Status != protocol.UIActionAckDelivered || payload.Revision != 0 {
		t.Fatalf("resolved payload = %+v", payload)
	}
	if err := payload.Validate(); err != nil {
		t.Fatalf("payload.Validate: %v", err)
	}

	// The same requestId never routes twice.
	again, err := rt.HandleAction(ctx, testActor, event)
	if err != nil {
		t.Fatalf("HandleAction retry: %v", err)
	}
	if again != ack {
		t.Fatalf("retry ack = %+v, want the first ack %+v", again, ack)
	}
	if router.count() != 1 {
		t.Fatalf("router calls after retry = %d, want 1", router.count())
	}
	if len(pub.take()) != 0 {
		t.Fatal("a retried requestId published another event")
	}
}

func TestHandleActionQueuedStatusIsRecordedAndPublished(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckQueued}}
	rt, _, pub := testRuntime(t, router)
	ctx := context.Background()
	renderReplyFixture(t, rt)
	pub.take()

	ack, err := rt.HandleAction(ctx, testActor, testEvent("req_q", "art_1", 1, "refresh", "act_refresh", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction: %v", err)
	}
	if ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("ack.Status = %q, want queued", ack.Status)
	}
	events := pub.take()
	if len(events) != 1 || events[0].kind != protocol.GenUIEventActionResolved {
		t.Fatalf("events = %+v, want one genui.action.resolved", events)
	}
	if payload := events[0].payload.(protocol.UIActionResolved); payload.Status != protocol.UIActionAckQueued {
		t.Fatalf("resolved status = %q, want queued", payload.Status)
	}
	again, err := rt.HandleAction(ctx, testActor, testEvent("req_q", "art_1", 1, "refresh", "act_refresh", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction retry: %v", err)
	}
	if again != ack || router.count() != 1 {
		t.Fatalf("retry = %+v calls %d, want queued ack and one call", again, router.count())
	}
}

func TestHandleActionRouterOutcomesThatResolveNothing(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		ack         protocol.UIActionAck
		err         error
		wantStatus  protocol.UIActionAckStatus
		wantMessage string
	}{
		{
			name:        "session inactive",
			ack:         protocol.UIActionAck{Status: protocol.UIActionAckSessionInactive, Message: "the session is gone"},
			wantStatus:  protocol.UIActionAckSessionInactive,
			wantMessage: "the session is gone",
		},
		{
			name:        "denied without a message gets one",
			ack:         protocol.UIActionAck{Status: protocol.UIActionAckDenied},
			wantStatus:  protocol.UIActionAckDenied,
			wantMessage: "the action router refused the action",
		},
		{
			name:        "router error return",
			err:         errors.New("approval chain unavailable"),
			wantStatus:  protocol.UIActionAckError,
			wantMessage: "approval chain unavailable",
		},
		{
			name:        "router reports error status",
			ack:         protocol.UIActionAck{Status: protocol.UIActionAckError, Message: "transport failed"},
			wantStatus:  protocol.UIActionAckError,
			wantMessage: "transport failed",
		},
		{
			name:        "router returns an unsupported status",
			ack:         protocol.UIActionAck{Status: protocol.UIActionAckAlreadyResolved, Message: "hmm"},
			wantStatus:  protocol.UIActionAckError,
			wantMessage: "unsupported status",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			router := &fakeRouter{ack: tc.ack, err: tc.err}
			rt, _, pub := testRuntime(t, router)
			ctx := context.Background()
			rendered := renderApprovalFixture(t, rt)
			pub.take()

			event := testEvent("req_fail", "art_apr", rendered.Revision, "approval", "act_approve", protocol.UIActionTargetApprovalDecision)
			ack, err := rt.HandleAction(ctx, testActor, event)
			if err != nil {
				t.Fatalf("HandleAction: %v", err)
			}
			if ack.Status != tc.wantStatus {
				t.Fatalf("ack.Status = %q, want %q", ack.Status, tc.wantStatus)
			}
			if got := ack.Message; tc.wantMessage != "" && !contains(got, tc.wantMessage) {
				t.Fatalf("ack.Message = %q, want it to mention %q", got, tc.wantMessage)
			}
			if ack.UpdatedRevision != 0 {
				t.Fatalf("ack.UpdatedRevision = %d, want 0", ack.UpdatedRevision)
			}
			if len(pub.take()) != 0 {
				t.Fatal("an unresolved action published an event")
			}
			stored, ok, err := rt.Artifact(ctx, "art_apr")
			if err != nil || !ok {
				t.Fatalf("Artifact = ok %v err %v", ok, err)
			}
			if stored.Revision != rendered.Revision {
				t.Fatalf("revision = %d, want %d", stored.Revision, rendered.Revision)
			}
			props, err := decodeApprovalProps(&stored.Tree.Children[0])
			if err != nil {
				t.Fatalf("decodeApprovalProps: %v", err)
			}
			if props.Status != protocol.ApprovalStatusPending {
				t.Fatalf("approval status = %q, want pending", props.Status)
			}
			// The failure is persisted under its requestId.
			again, err := rt.HandleAction(ctx, testActor, event)
			if err != nil {
				t.Fatalf("HandleAction retry: %v", err)
			}
			if again != ack || router.count() != 1 {
				t.Fatalf("retry = %+v calls %d, want the recorded ack and one route attempt", again, router.count())
			}
		})
	}
}

func TestHandleActionApprovalDecisionWritesStatusAndResolvesOnce(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	rt, clock, pub := testRuntime(t, router)
	ctx := context.Background()
	rendered := renderApprovalFixture(t, rt)
	pub.take()
	clock.Advance(time.Minute)

	event := testEvent("req_approve", "art_apr", rendered.Revision, "approval", "act_approve", protocol.UIActionTargetApprovalDecision)
	ack, err := rt.HandleAction(ctx, testActor, event)
	if err != nil {
		t.Fatalf("HandleAction: %v", err)
	}
	if ack.Status != protocol.UIActionAckDelivered || ack.UpdatedRevision != 2 {
		t.Fatalf("ack = %+v, want delivered updating revision 2", ack)
	}
	stored, ok, err := rt.Artifact(ctx, "art_apr")
	if err != nil || !ok {
		t.Fatalf("Artifact = ok %v err %v", ok, err)
	}
	if stored.Revision != 2 || !stored.UpdatedAt.Equal(testEpoch.Add(time.Minute)) {
		t.Fatalf("stored = rev %d updated %v, want rev 2 at t+1m", stored.Revision, stored.UpdatedAt)
	}
	props, err := decodeApprovalProps(&stored.Tree.Children[0])
	if err != nil {
		t.Fatalf("decodeApprovalProps: %v", err)
	}
	if props.Status != protocol.ApprovalStatusApproved {
		t.Fatalf("approval status = %q, want approved", props.Status)
	}
	if props.ApprovalID != "apr_1" || props.Title != "Merge pull request 59" ||
		props.ApproveActionID != "act_approve" || props.RejectActionID != "act_reject" {
		t.Fatalf("approval props lost fields: %+v", props)
	}
	events := pub.take()
	if len(events) != 2 {
		t.Fatalf("events = %+v, want upserted then action.resolved", events)
	}
	if events[0].kind != protocol.GenUIEventArtifactUpserted || events[1].kind != protocol.GenUIEventActionResolved {
		t.Fatalf("event kinds = %v, want upserted, action.resolved", []protocol.GenUIEventType{events[0].kind, events[1].kind})
	}
	upserted := events[0].payload.(protocol.UIArtifact)
	if upserted.Revision != 2 {
		t.Fatalf("upserted revision = %d, want 2", upserted.Revision)
	}
	upsertedProps, err := decodeApprovalProps(&upserted.Tree.Children[0])
	if err != nil || upsertedProps.Status != protocol.ApprovalStatusApproved {
		t.Fatalf("upserted status = %q err %v, want approved", upsertedProps.Status, err)
	}
	resolvedPayload := events[1].payload.(protocol.UIActionResolved)
	if resolvedPayload.RequestID != "req_approve" || resolvedPayload.NodeID != "approval" ||
		resolvedPayload.ActionID != "act_approve" || resolvedPayload.Status != protocol.UIActionAckDelivered ||
		resolvedPayload.Revision != 2 {
		t.Fatalf("resolved payload = %+v", resolvedPayload)
	}

	// Any later decision on the same node is already_resolved, whatever the
	// action or requestId.
	for _, tc := range []struct{ requestID, actionID string }{
		{"req_reject_after", "act_reject"},
		{"req_approve_again", "act_approve"},
	} {
		after, err := rt.HandleAction(ctx, testActor, testEvent(tc.requestID, "art_apr", stored.Revision, "approval", tc.actionID, protocol.UIActionTargetApprovalDecision))
		if err != nil {
			t.Fatalf("HandleAction(%s): %v", tc.requestID, err)
		}
		if after.Status != protocol.UIActionAckAlreadyResolved {
			t.Fatalf("%s status = %q, want already_resolved", tc.requestID, after.Status)
		}
		if after.UpdatedRevision != 0 {
			t.Fatalf("%s UpdatedRevision = %d, want 0", tc.requestID, after.UpdatedRevision)
		}
	}
	if router.count() != 1 {
		t.Fatalf("router calls = %d, want the second decision to never route", router.count())
	}
	if len(pub.take()) != 0 {
		t.Fatal("an already_resolved answer published an event")
	}
	still, _, _ := rt.Artifact(ctx, "art_apr")
	if still.Revision != 2 {
		t.Fatalf("revision after already_resolved = %d, want 2", still.Revision)
	}

	// An agent can neither reset the approval to pending nor claim another status.
	renderedAgain := rendered
	renderedAgain.Tree = stackTree(approvalNode("approval", "apr_1", "pending", "act_approve", "act_reject"))
	if _, err := rt.Render(ctx, renderedAgain); !errors.Is(err, ErrForgedApproval) {
		t.Fatalf("Render(reset to pending) = %v, want ErrForgedApproval", err)
	}
	kept := rendered
	kept.Tree = stackTree(approvalNode("approval", "apr_1", "approved", "act_approve", "act_reject"))
	kept.Title = "Swarm summary, refreshed"
	if _, err := rt.Render(ctx, kept); err != nil {
		t.Fatalf("Render keeping the decided status: %v", err)
	}
}

func TestHandleActionApprovalRejection(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckQueued}}
	rt, _, pub := testRuntime(t, router)
	ctx := context.Background()
	rendered := renderApprovalFixture(t, rt)
	pub.take()

	ack, err := rt.HandleAction(ctx, testActor, testEvent("req_reject", "art_apr", rendered.Revision, "approval", "act_reject", protocol.UIActionTargetApprovalDecision))
	if err != nil {
		t.Fatalf("HandleAction: %v", err)
	}
	// A queued decision is not a decision yet: the card keeps its pending
	// status and the revision does not move until the router reports the
	// terminal outcome.
	if ack.Status != protocol.UIActionAckQueued || ack.UpdatedRevision != 0 {
		t.Fatalf("ack = %+v, want queued with no revision change", ack)
	}
	queued, _, err := rt.Artifact(ctx, "art_apr")
	if err != nil {
		t.Fatalf("Artifact after queued decision: %v", err)
	}
	if queued.Revision != rendered.Revision {
		t.Fatalf("revision while the decision is queued = %d, want %d", queued.Revision, rendered.Revision)
	}
	queuedProps, err := decodeApprovalProps(&queued.Tree.Children[0])
	if err != nil {
		t.Fatalf("decodeApprovalProps: %v", err)
	}
	if queuedProps.Status != protocol.ApprovalStatusPending {
		t.Fatalf("approval status while queued = %q, want pending", queuedProps.Status)
	}
	events := pub.take()
	if len(events) != 1 || events[0].kind != protocol.GenUIEventActionResolved {
		t.Fatalf("events = %+v, want only the queued genui.action.resolved", events)
	}
	queuedPayload := events[0].payload.(protocol.UIActionResolved)
	if queuedPayload.Status != protocol.UIActionAckQueued || queuedPayload.ActionID != "act_reject" || queuedPayload.Revision != 0 {
		t.Fatalf("queued resolved payload = %+v", queuedPayload)
	}

	// The worker reports the rejection as delivered: only now is the card
	// decided, the revision advanced and the approvalId settled for good.
	settled, err := rt.SettleAction(ctx, ActionOutcome{
		SessionID: "sess_1",
		RequestID: "req_reject",
		Status:    protocol.UIActionAckDelivered,
		Message:   "escalation card apr_1 rejected",
	})
	if err != nil || !settled {
		t.Fatalf("SettleAction(delivered) = %v, %v; want settled", settled, err)
	}
	stored, _, _ := rt.Artifact(ctx, "art_apr")
	if stored.Revision != rendered.Revision+1 {
		t.Fatalf("revision after the delivered rejection = %d, want %d", stored.Revision, rendered.Revision+1)
	}
	props, err := decodeApprovalProps(&stored.Tree.Children[0])
	if err != nil {
		t.Fatalf("decodeApprovalProps: %v", err)
	}
	if props.Status != protocol.ApprovalStatusRejected {
		t.Fatalf("approval status = %q, want rejected", props.Status)
	}
	events = pub.take()
	if len(events) != 2 || events[0].kind != protocol.GenUIEventArtifactUpserted || events[1].kind != protocol.GenUIEventActionResolved {
		t.Fatalf("events = %+v, want upserted then action.resolved", events)
	}
	payload := events[1].payload.(protocol.UIActionResolved)
	if payload.Status != protocol.UIActionAckDelivered || payload.ActionID != "act_reject" || payload.Revision != stored.Revision {
		t.Fatalf("resolved payload = %+v, want delivered at revision %d", payload, stored.Revision)
	}

	// The approvalId is decided now: a later click is answered already_resolved
	// and never reaches the escalation chain again.
	again, err := rt.HandleAction(ctx, testActor, testEvent("req_reject_again", "art_apr", stored.Revision, "approval", "act_reject", protocol.UIActionTargetApprovalDecision))
	if err != nil {
		t.Fatalf("HandleAction(after settlement): %v", err)
	}
	if again.Status != protocol.UIActionAckAlreadyResolved {
		t.Fatalf("click after settlement status = %q, want already_resolved", again.Status)
	}
	if router.count() != 1 {
		t.Fatalf("router calls = %d, want the decided approval to route once", router.count())
	}
}

func TestHandleActionSingleUseFormResolvesAfterSubmit(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	rt, _, pub := testRuntime(t, router)
	ctx := context.Background()
	onceArtifact := testArtifact("art_form", "sess_1",
		stackTree(formNode("form", "act_submit", `{"singleUse":true}`)),
		replyAction("act_submit", "Submit"))
	rendered, err := rt.Render(ctx, onceArtifact)
	if err != nil {
		t.Fatalf("Render single-use form: %v", err)
	}
	pub.take()

	first, err := rt.HandleAction(ctx, testActor, testEvent("req_submit_1", "art_form", rendered.Revision, "form", "act_submit", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction first submit: %v", err)
	}
	if first.Status != protocol.UIActionAckDelivered || first.UpdatedRevision != 0 {
		t.Fatalf("first submit ack = %+v, want delivered with no revision change", first)
	}
	events := pub.take()
	if len(events) != 1 || events[0].kind != protocol.GenUIEventActionResolved {
		t.Fatalf("events = %+v, want one genui.action.resolved", events)
	}
	second, err := rt.HandleAction(ctx, testActor, testEvent("req_submit_2", "art_form", rendered.Revision, "form", "act_submit", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction second submit: %v", err)
	}
	if second.Status != protocol.UIActionAckAlreadyResolved {
		t.Fatalf("second submit status = %q, want already_resolved", second.Status)
	}
	if router.count() != 1 {
		t.Fatalf("router calls = %d, want the single-use form to route once", router.count())
	}

	// A form without the singleUse marker may be submitted again.
	multiArtifact := testArtifact("art_form_multi", "sess_1",
		stackTree(formNode("form", "act_submit", `{}`)),
		replyAction("act_submit", "Submit"))
	multi, err := rt.Render(ctx, multiArtifact)
	if err != nil {
		t.Fatalf("Render multi-use form: %v", err)
	}
	pub.take()
	for i, requestID := range []string{"req_multi_1", "req_multi_2"} {
		ack, err := rt.HandleAction(ctx, testActor, testEvent(requestID, "art_form_multi", multi.Revision, "form", "act_submit", protocol.UIActionTargetAgentReply))
		if err != nil {
			t.Fatalf("HandleAction multi %d: %v", i, err)
		}
		if ack.Status != protocol.UIActionAckDelivered {
			t.Fatalf("multi submit %d status = %q, want delivered", i, ack.Status)
		}
	}
	if router.count() != 3 {
		t.Fatalf("router calls = %d, want 1 + 2", router.count())
	}
}

func TestHandleActionToleratesStaleVersionOnlyWhileNodeUnchanged(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	rt, _, pub := testRuntime(t, router)
	ctx := context.Background()
	artifact := testArtifact("art_1", "sess_1",
		stackTree(
			textNode("badge", "first"),
			buttonNode("refresh", "Refresh", "act_refresh"),
			buttonNode("extra", "Extra", "act_extra"),
		),
		replyAction("act_refresh", "Refresh"), replyAction("act_extra", "Extra"))
	if _, err := rt.Render(ctx, artifact); err != nil {
		t.Fatalf("Render: %v", err)
	}
	patch := protocol.UIPatch{Ops: []protocol.UIPatchOperation{
		{Op: protocol.UIPatchOpSetText, NodeID: "badge", Text: textPtr("second")},
		{Op: protocol.UIPatchOpRemove, NodeID: "extra"},
	}}
	current, err := rt.Patch(ctx, PatchRequest{ArtifactID: "art_1", BaseRevision: 1, Patch: patch})
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}
	if current.Revision != 2 {
		t.Fatalf("patched revision = %d, want 2", current.Revision)
	}
	pub.take()

	// stale version, node and action untouched: tolerated.
	stale, err := rt.HandleAction(ctx, testActor, testEvent("req_stale_ok", "art_1", 1, "refresh", "act_refresh", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction(stale but unchanged node): %v", err)
	}
	if stale.Status != protocol.UIActionAckDelivered {
		t.Fatalf("stale-unchanged status = %q, want delivered", stale.Status)
	}
	if router.count() != 1 {
		t.Fatalf("router calls = %d, want 1", router.count())
	}

	// stale version, node removed by the patch: denied.
	gone, err := rt.HandleAction(ctx, testActor, testEvent("req_stale_gone", "art_1", 1, "extra", "act_extra", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction(stale removed node): %v", err)
	}
	if gone.Status != protocol.UIActionAckDenied {
		t.Fatalf("stale-removed status = %q, want denied", gone.Status)
	}

	// a version ahead of the stored revision is an error ack.
	ahead, err := rt.HandleAction(ctx, testActor, testEvent("req_ahead", "art_1", 3, "refresh", "act_refresh", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction(ahead): %v", err)
	}
	if ahead.Status != protocol.UIActionAckError || !contains(ahead.Message, "ahead") {
		t.Fatalf("ahead ack = %+v, want error mentioning ahead", ahead)
	}
	if router.count() != 1 {
		t.Fatalf("router calls = %d, want refused stale events to never route", router.count())
	}
}

func TestHandleActionDeniesForgedEvents(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	rt, _, pub := testRuntime(t, router)
	ctx := context.Background()
	artifact := testArtifact("art_1", "sess_1",
		stackTree(
			textNode("badge", "first"),
			buttonNode("refresh", "Refresh", "act_refresh"),
			buttonNode("cancel", "Cancel", "act_cancel"),
		),
		replyAction("act_refresh", "Refresh"), navigateAction("act_cancel", "Cancel"))
	if _, err := rt.Render(ctx, artifact); err != nil {
		t.Fatalf("Render: %v", err)
	}
	pub.take()

	cases := []struct {
		name string
		ev   protocol.UIActionEvent
		want string
	}{
		{
			name: "target disagrees with the resolved action",
			ev:   testEvent("req_target", "art_1", 1, "refresh", "act_refresh", protocol.UIActionTargetUINavigate),
			want: "targets",
		},
		{
			name: "action id is not in resolvedActions",
			ev:   testEvent("req_unbound", "art_1", 1, "refresh", "act_unknown", protocol.UIActionTargetAgentReply),
			want: "resolvedActions",
		},
		{
			name: "node does not expose the named action",
			ev:   testEvent("req_other_node", "art_1", 1, "refresh", "act_cancel", protocol.UIActionTargetUINavigate),
			want: "does not expose",
		},
		{
			name: "node is not an actionable control",
			ev:   testEvent("req_badge", "art_1", 1, "badge", "act_refresh", protocol.UIActionTargetAgentReply),
			want: "does not expose",
		},
		{
			name: "node is missing",
			ev:   testEvent("req_ghost", "art_1", 1, "ghost", "act_refresh", protocol.UIActionTargetAgentReply),
			want: "not part of artifact",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ack, err := rt.HandleAction(ctx, testActor, tc.ev)
			if err != nil {
				t.Fatalf("HandleAction: %v", err)
			}
			if ack.Status != protocol.UIActionAckDenied {
				t.Fatalf("status = %q, want denied", ack.Status)
			}
			if !contains(ack.Message, tc.want) {
				t.Fatalf("message = %q, want it to mention %q", ack.Message, tc.want)
			}
			if err := ack.Validate(); err != nil {
				t.Fatalf("ack.Validate: %v", err)
			}
		})
	}
	if router.count() != 0 {
		t.Fatalf("router calls = %d, want every forged event refused before routing", router.count())
	}
	if len(pub.take()) != 0 {
		t.Fatal("a denied action published an event")
	}
	stored, _, _ := rt.Artifact(ctx, "art_1")
	if stored.Revision != 1 {
		t.Fatalf("revision = %d, want 1", stored.Revision)
	}
}

func TestHandleActionRejectsInvalidEventAndUnknownArtifact(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	rt, _, pub := testRuntime(t, router)
	ctx := context.Background()
	renderReplyFixture(t, rt)
	pub.take()

	invalid := testEvent("", "art_1", 1, "refresh", "act_refresh", protocol.UIActionTargetAgentReply)
	if _, err := rt.HandleAction(ctx, testActor, invalid); err == nil {
		t.Fatal("HandleAction(invalid event) returned nil error")
	}
	if router.count() != 0 {
		t.Fatalf("router calls = %d, want an invalid event to never route", router.count())
	}

	unknown, err := rt.HandleAction(ctx, testActor, testEvent("req_unknown", "art_missing", 1, "refresh", "act_refresh", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction(unknown artifact): %v", err)
	}
	if unknown.Status != protocol.UIActionAckError || !contains(unknown.Message, "not open") {
		t.Fatalf("unknown artifact ack = %+v, want error mentioning not open", unknown)
	}
	if router.count() != 0 {
		t.Fatalf("router calls = %d, want unknown artifacts to never route", router.count())
	}

	if closed, err := rt.Close(ctx, CloseRequest{ArtifactID: "art_1", SessionID: "sess_1"}); err != nil || !closed {
		t.Fatalf("Close = %v, %v", closed, err)
	}
	pub.take()
	afterClose, err := rt.HandleAction(ctx, testActor, testEvent("req_closed", "art_1", 1, "refresh", "act_refresh", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction(closed artifact): %v", err)
	}
	if afterClose.Status != protocol.UIActionAckError {
		t.Fatalf("closed artifact status = %q, want error", afterClose.Status)
	}
	if router.count() != 0 {
		t.Fatalf("router calls = %d, want closed artifacts to never route", router.count())
	}
}

func TestHandleActionWithoutRouterAnswersError(t *testing.T) {
	t.Parallel()
	rt, _, pub := testRuntime(t, nil)
	ctx := context.Background()
	rendered := renderApprovalFixture(t, rt)
	pub.take()

	ack, err := rt.HandleAction(ctx, testActor, testEvent("req_norouter", "art_apr", rendered.Revision, "approval", "act_approve", protocol.UIActionTargetApprovalDecision))
	if err != nil {
		t.Fatalf("HandleAction: %v", err)
	}
	if ack.Status != protocol.UIActionAckError || !contains(ack.Message, "no action router") {
		t.Fatalf("ack = %+v, want an error about the missing router", ack)
	}
	if len(pub.take()) != 0 {
		t.Fatal("an unrouted decision published an event")
	}
	stored, _, _ := rt.Artifact(ctx, "art_apr")
	if stored.Revision != rendered.Revision {
		t.Fatalf("revision = %d, want %d", stored.Revision, rendered.Revision)
	}
	props, err := decodeApprovalProps(&stored.Tree.Children[0])
	if err != nil || props.Status != protocol.ApprovalStatusPending {
		t.Fatalf("approval status = %q err %v, want pending", props.Status, err)
	}
	if again, err := rt.HandleAction(ctx, testActor, testEvent("req_norouter", "art_apr", rendered.Revision, "approval", "act_approve", protocol.UIActionTargetApprovalDecision)); err != nil || again != ack {
		t.Fatalf("retry = %+v, %v, want the recorded ack", again, err)
	}
}
