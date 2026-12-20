package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/genui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// settledRouterRuntime wires a GenUI runtime and the session action router the
// way the daemon does: the runtime routes every action through the router, and
// the router reports the terminal outcome of a queued approval decision back
// into the runtime through the settler.
func settledRouterRuntime(t *testing.T, env *testEnv, publisher genui.Publisher, audits *auditLog) (*genui.Runtime, *SessionActionRouter) {
	t.Helper()
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Publisher:  publisher,
		Audit:      audits.record,
	})
	runtime, err := genui.NewRuntime(genui.NewMemoryStore(),
		genui.WithClock(time.Now),
		genui.WithBootID("boot-settle-test"),
		genui.WithPublisher(publisher),
		genui.WithActionRouter(router),
	)
	if err != nil {
		t.Fatalf("genui.NewRuntime() error = %v", err)
	}
	router.SetActionSettler(runtime)
	t.Cleanup(func() { _ = router.Close(context.Background()) })
	return runtime, router
}

// approvalDecisionEvent builds the approval click the GenUI runtime receives.
func approvalDecisionEvent(requestID string, version int, actionID string) protocol.UIActionEvent {
	return protocol.UIActionEvent{
		RequestID:       requestID,
		ArtifactID:      routerArtifactID,
		ArtifactVersion: version,
		NodeID:          routerApprovalID,
		ActionID:        actionID,
		Target:          protocol.UIActionTargetApprovalDecision,
		Actor:           trustedTestActor,
		Timestamp:       time.Now(),
	}
}

// approvalPropsOf reads the approval props the fixture card of one artifact
// carries.
func approvalPropsOf(t *testing.T, artifact protocol.UIArtifact) protocol.ApprovalProps {
	t.Helper()
	node, ok := protocol.FindUINode(&artifact.Tree, routerApprovalID)
	if !ok {
		t.Fatalf("artifact %s carries no node %q", artifact.ID, routerApprovalID)
	}
	var props approvalCardProps
	if err := json.Unmarshal(node.Props, &props); err != nil {
		t.Fatalf("approval props of %s: %v", routerApprovalID, err)
	}
	return props.ApprovalProps
}

// hasAudit reports whether the audit trail carries the named outcome of one
// requestId.
func hasAudit(audits *auditLog, outcome, requestID string) bool {
	for _, record := range audits.all() {
		if record.Outcome == outcome && record.RequestID == requestID {
			return true
		}
	}
	return false
}

// auditOutcome reports the audit record of one outcome and requestId.
func auditOutcome(t *testing.T, audits *auditLog, outcome, requestID string) AuditRecord {
	t.Helper()
	for _, record := range audits.all() {
		if record.Outcome == outcome && record.RequestID == requestID {
			return record
		}
	}
	t.Fatalf("audit trail = %+v, want an %q record for %s", audits.all(), outcome, requestID)
	return AuditRecord{}
}

// holdApprovalChain gates the ready work query the escalation chain runs while it
// applies a decision, so the queued state of the decision stays observable, and
// returns the started channel plus the release function.
func holdApprovalChain(env *testEnv) (started <-chan struct{}, release func()) {
	startedCh := make(chan struct{}, 1)
	releaseCh := make(chan struct{})
	var once sync.Once
	env.work.setGate(func(ctx context.Context) {
		select {
		case startedCh <- struct{}{}:
		default:
		}
		select {
		case <-releaseCh:
		case <-ctx.Done():
		}
	})
	return startedCh, func() { once.Do(func() { close(releaseCh) }) }
}

// TestSessionActionRouterSettlesADeliveredApprovalIntoTheRuntime proves the
// success path end to end: a queued approval decision keeps the card pending
// while the worker runs, locks the approvalId against a second click, and only a
// delivered outcome writes the decided status into the artifact, advances the
// revision and publishes the single terminal resolution.
func TestSessionActionRouterSettlesADeliveredApprovalIntoTheRuntime(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	publisher := &recordingGenUIPublisher{}
	audits := &auditLog{}
	runtime, _ := settledRouterRuntime(t, env, publisher, audits)

	started, release := holdApprovalChain(env)
	t.Cleanup(release)

	card, err := env.bot("work").EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() error = %v", err)
	}
	rendered, err := runtime.Render(ctx, routerCardArtifact(card, routerActions()...))
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}

	ack, err := runtime.HandleAction(ctx, trustedTestActor, approvalDecisionEvent("req-deliver", rendered.Revision, routerApproveAct))
	if err != nil {
		t.Fatalf("HandleAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckQueued || ack.UpdatedRevision != 0 {
		t.Fatalf("ack = %+v, want queued with no revision change", ack)
	}
	select {
	case <-started:
	case <-time.After(testTimeout):
		t.Fatal("the approval worker never reached the escalation chain")
	}

	// While the worker runs the decision is queued, not decided: the card stays
	// pending, the revision stands still and no terminal resolution is out.
	queued, _, err := runtime.Artifact(ctx, routerArtifactID)
	if err != nil {
		t.Fatalf("Artifact(queued) error = %v", err)
	}
	queuedProps := approvalPropsOf(t, queued)
	if queuedProps.Status != protocol.ApprovalStatusPending {
		t.Fatalf("approval status while queued = %q, want pending", queuedProps.Status)
	}
	if queued.Revision != rendered.Revision {
		t.Fatalf("revision while queued = %d, want %d", queued.Revision, rendered.Revision)
	}
	if got := publisher.terminals(); len(got) != 0 {
		t.Fatalf("terminal resolutions while queued = %+v, want none", got)
	}

	// A second click on the same approval is already_resolved while the decision
	// is in flight and never queues a second escalation.
	dup, err := runtime.HandleAction(ctx, trustedTestActor, approvalDecisionEvent("req-deliver-dup", rendered.Revision, routerApproveAct))
	if err != nil {
		t.Fatalf("HandleAction(duplicate) error = %v", err)
	}
	if dup.Status != protocol.UIActionAckAlreadyResolved || !strings.Contains(dup.Message, "still being applied") {
		t.Fatalf("duplicate click ack = %+v, want already_resolved naming the queued decision", dup)
	}
	if got := publisher.terminals(); len(got) != 0 {
		t.Fatalf("terminal resolutions after the duplicate click = %+v, want none", got)
	}

	release()
	waitFor(t, testTimeout, func() bool { return len(publisher.terminals()) == 1 })
	terminals := publisher.terminals()
	if terminals[0].RequestID != "req-deliver" || terminals[0].Status != protocol.UIActionAckDelivered {
		t.Fatalf("terminal resolution = %+v, want req-deliver delivered", terminals[0])
	}

	settled, _, err := runtime.Artifact(ctx, routerArtifactID)
	if err != nil {
		t.Fatalf("Artifact(settled) error = %v", err)
	}
	if settled.Revision != rendered.Revision+1 {
		t.Fatalf("revision after delivery = %d, want %d", settled.Revision, rendered.Revision+1)
	}
	if terminals[0].Revision != settled.Revision {
		t.Fatalf("terminal resolution revision = %d, want the settled revision %d", terminals[0].Revision, settled.Revision)
	}
	settledProps := approvalPropsOf(t, settled)
	if settledProps.Status != protocol.ApprovalStatusApproved {
		t.Fatalf("approval status after delivery = %q, want approved", settledProps.Status)
	}
	storedCard, err := env.sup.Escalation(card.CardID)
	if err != nil {
		t.Fatalf("Escalation() error = %v", err)
	}
	if storedCard.Status != EscalationApproved {
		t.Fatalf("escalation card status = %q, want approved", storedCard.Status)
	}
	waitFor(t, testTimeout, func() bool { return hasAudit(audits, "approved", "req-deliver") })
	if record := auditOutcome(t, audits, "approved", "req-deliver"); record.CardID != card.CardID || record.Status != protocol.UIActionAckDelivered {
		t.Fatalf("audit record = %+v, want the approved card", record)
	}

	// The requestId replays the delivered outcome, a new click on the decided
	// approval is already_resolved, and the runtime published the single
	// terminal resolution itself.
	replay, err := runtime.HandleAction(ctx, trustedTestActor, approvalDecisionEvent("req-deliver", settled.Revision, routerApproveAct))
	if err != nil {
		t.Fatalf("HandleAction(replay) error = %v", err)
	}
	if replay.Status != protocol.UIActionAckDelivered || replay.UpdatedRevision != settled.Revision {
		t.Fatalf("replayed ack = %+v, want delivered at revision %d", replay, settled.Revision)
	}
	again, err := runtime.HandleAction(ctx, trustedTestActor, approvalDecisionEvent("req-deliver-again", settled.Revision, routerApproveAct))
	if err != nil {
		t.Fatalf("HandleAction(again) error = %v", err)
	}
	if again.Status != protocol.UIActionAckAlreadyResolved {
		t.Fatalf("click after delivery ack = %+v, want already_resolved", again)
	}
	if got := len(publisher.terminals()); got != 1 {
		t.Fatalf("terminal resolutions = %d, want the runtime to publish exactly one", got)
	}
}

// TestSessionActionRouterWithdrawsAQueuedApprovalWhenTheWorkerFails proves the
// failure path end to end: when the approval worker cannot apply the decision -
// here the kill switch is engaged - the runtime withdraws the queued decision,
// the card stays pending at the same revision, the terminal resolution and the
// audit record carry the failure, and the card can be decided again once the
// failure is cleared.
func TestSessionActionRouterWithdrawsAQueuedApprovalWhenTheWorkerFails(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	publisher := &recordingGenUIPublisher{}
	audits := &auditLog{}
	runtime, _ := settledRouterRuntime(t, env, publisher, audits)

	card, err := env.bot("work").EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() error = %v", err)
	}
	env.sup.KillSwitch().Engage("operator", "stop the workspace")
	rendered, err := runtime.Render(ctx, routerCardArtifact(card, routerActions()...))
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}

	ack, err := runtime.HandleAction(ctx, trustedTestActor, approvalDecisionEvent("req-fail", rendered.Revision, routerApproveAct))
	if err != nil {
		t.Fatalf("HandleAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("ack = %+v, want queued", ack)
	}
	waitFor(t, testTimeout, func() bool { return len(publisher.terminals()) == 1 })
	withdrawn := publisher.terminals()[0]
	if withdrawn.RequestID != "req-fail" || withdrawn.Status != protocol.UIActionAckDenied || withdrawn.Revision != 0 {
		t.Fatalf("terminal resolution = %+v, want req-fail denied with no revision change", withdrawn)
	}

	artifact, _, err := runtime.Artifact(ctx, routerArtifactID)
	if err != nil {
		t.Fatalf("Artifact() error = %v", err)
	}
	props := approvalPropsOf(t, artifact)
	if props.Status != protocol.ApprovalStatusPending {
		t.Fatalf("approval status after the failure = %q, want pending", props.Status)
	}
	if artifact.Revision != rendered.Revision {
		t.Fatalf("revision after the failure = %d, want %d", artifact.Revision, rendered.Revision)
	}
	storedCard, err := env.sup.Escalation(card.CardID)
	if err != nil {
		t.Fatalf("Escalation() error = %v", err)
	}
	if storedCard.Status != EscalationPending {
		t.Fatalf("escalation card status = %q, want pending", storedCard.Status)
	}
	waitFor(t, testTimeout, func() bool { return hasAudit(audits, "approval_approve_failed", "req-fail") })
	if record := auditOutcome(t, audits, "approval_approve_failed", "req-fail"); record.Status != protocol.UIActionAckDenied || record.CardID != card.CardID {
		t.Fatalf("audit record = %+v, want the refused card decision", record)
	}

	// The failed requestId replays its failure and never routes again.
	replay, err := runtime.HandleAction(ctx, trustedTestActor, approvalDecisionEvent("req-fail", rendered.Revision, routerApproveAct))
	if err != nil {
		t.Fatalf("HandleAction(replay) error = %v", err)
	}
	if replay.Status != protocol.UIActionAckDenied {
		t.Fatalf("replayed ack = %+v, want the denied failure", replay)
	}
	if got := len(publisher.terminals()); got != 1 {
		t.Fatalf("terminal resolutions after the replay = %d, want 1", got)
	}

	// With the kill switch released the card is decidable again under a new
	// requestId, and this time the decision is written into the artifact.
	env.sup.KillSwitch().Reset("operator", "the workspace is running again")
	retry, err := runtime.HandleAction(ctx, trustedTestActor, approvalDecisionEvent("req-retry", rendered.Revision, routerApproveAct))
	if err != nil {
		t.Fatalf("HandleAction(retry) error = %v", err)
	}
	if retry.Status != protocol.UIActionAckQueued {
		t.Fatalf("retry ack = %+v, want queued", retry)
	}
	waitFor(t, testTimeout, func() bool { return len(publisher.terminals()) == 2 })
	settled := publisher.terminals()[1]
	if settled.RequestID != "req-retry" || settled.Status != protocol.UIActionAckDelivered {
		t.Fatalf("retry terminal resolution = %+v, want req-retry delivered", settled)
	}
	artifact, _, err = runtime.Artifact(ctx, routerArtifactID)
	if err != nil {
		t.Fatalf("Artifact(retry) error = %v", err)
	}
	props = approvalPropsOf(t, artifact)
	if props.Status != protocol.ApprovalStatusApproved {
		t.Fatalf("approval status after the retry = %q, want approved", props.Status)
	}
	if artifact.Revision != rendered.Revision+1 || settled.Revision != artifact.Revision {
		t.Fatalf("revision after the retry = %d, terminal resolution revision = %d, want %d", artifact.Revision, settled.Revision, rendered.Revision+1)
	}
}

// TestSessionActionRouterAuditsARefusedFullApprovalQueue proves a decision the
// full approval queue refused is written to the audit trail: the worker never
// sees the task, so the refusal is the only trace it leaves.
func TestSessionActionRouterAuditsARefusedFullApprovalQueue(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	started, release := holdApprovalChain(env)

	first, err := env.bot("work").EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan(first) error = %v", err)
	}
	second, err := env.bot("work").EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan(second) error = %v", err)
	}
	audits := &auditLog{}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor:            func() *Supervisor { return env.sup },
		ApprovalQueueCapacity: 1,
		Audit:                 audits.record,
	})
	// This test drives the router without a runtime behind it, so the queued
	// decisions stay unowned and the refusals of the queue are the subject.
	router.SetActionSettler(unownedActionSettler{})
	t.Cleanup(func() {
		release()
		_ = router.Close(context.Background())
	})

	// The worker takes the first decision and blocks in the escalation chain,
	// the second fills the single slot of the queue and the third is refused.
	queued, err := router.RouteAction(ctx, routerEvent("req-audit-q1", routerApprovalID, routerApproveAct,
		protocol.UIActionTargetApprovalDecision, nil), routerCardArtifact(first, routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction(req-audit-q1) error = %v", err)
	}
	if queued.Status != protocol.UIActionAckQueued {
		t.Fatalf("first ack = %+v, want queued", queued)
	}
	select {
	case <-started:
	case <-time.After(testTimeout):
		t.Fatal("the approval worker never started the first decision")
	}
	slot, err := router.RouteAction(ctx, routerEvent("req-audit-q2", routerApprovalID, routerApproveAct,
		protocol.UIActionTargetApprovalDecision, nil), routerCardArtifact(second, routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction(req-audit-q2) error = %v", err)
	}
	if slot.Status != protocol.UIActionAckQueued {
		t.Fatalf("second ack = %+v, want queued into the free slot", slot)
	}
	refused, err := router.RouteAction(ctx, routerEvent("req-audit-q3", routerApprovalID, routerApproveAct,
		protocol.UIActionTargetApprovalDecision, nil), routerCardArtifact(second, routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction(req-audit-q3) error = %v", err)
	}
	if refused.Status != protocol.UIActionAckDenied || !strings.Contains(refused.Message, "queue is full") {
		t.Fatalf("refused ack = %+v, want denied by the full queue", refused)
	}
	record := auditOutcome(t, audits, "approval_queue_full", "req-audit-q3")
	if record.Status != protocol.UIActionAckDenied || record.CardID != second.CardID || record.Actor != trustedTestActor {
		t.Fatalf("audit record = %+v, want the refused decision of %s", record, second.CardID)
	}
	if !strings.Contains(record.Detail, "queue is full") {
		t.Fatalf("audit detail = %q, want the refusal reason", record.Detail)
	}
}

// TestSessionActionRouterAuditsAnApprovalRefusedByAClosedRouter proves the
// other refusal path - a router that is already closed - writes the same trail
// instead of refusing silently.
func TestSessionActionRouterAuditsAnApprovalRefusedByAClosedRouter(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	card, err := env.bot("work").EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() error = %v", err)
	}
	audits := &auditLog{}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Audit:      audits.record,
	})
	// A wired settler is what lets a decision be queued at all, so the closed
	// router is the only reason this decision is refused.
	router.SetActionSettler(unownedActionSettler{})
	if err := router.Close(ctx); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	ack, err := router.RouteAction(ctx, routerEvent("req-audit-closed", routerApprovalID, routerApproveAct,
		protocol.UIActionTargetApprovalDecision, nil), routerCardArtifact(card, routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDenied || !strings.Contains(ack.Message, "closed") {
		t.Fatalf("ack = %+v, want denied by the closed router", ack)
	}
	record := auditOutcome(t, audits, "approval_router_closed", "req-audit-closed")
	if record.Status != protocol.UIActionAckDenied || record.CardID != card.CardID || record.Actor != trustedTestActor {
		t.Fatalf("audit record = %+v, want the refused decision of %s", record, card.CardID)
	}
}

// TestSessionActionRouterRefusesAnApprovalWithoutASettler proves a host that
// routes approval decisions into a router whose settler was never wired gets a
// clear refusal instead of a queued decision nothing could ever settle. A queued
// decision is settled by the worker alone, so without the settler the runtime
// would keep it pending and lock the approvalId for good.
func TestSessionActionRouterRefusesAnApprovalWithoutASettler(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	card, err := env.bot("work").EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() error = %v", err)
	}
	audits := &auditLog{}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Audit:      audits.record,
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	ack, err := router.RouteAction(ctx, routerEvent("req-unwired", routerApprovalID, routerApproveAct,
		protocol.UIActionTargetApprovalDecision, nil), routerCardArtifact(card, routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDenied || !strings.Contains(ack.Message, "approval settlement is not wired") {
		t.Fatalf("ack = %+v, want denied with the missing settlement wiring named", ack)
	}
	record := auditOutcome(t, audits, "approval_settlement_unwired", "req-unwired")
	if record.Status != protocol.UIActionAckDenied || record.CardID != card.CardID || record.Actor != trustedTestActor {
		t.Fatalf("audit record = %+v, want the refused decision of %s", record, card.CardID)
	}

	// The refusal queued nothing: the escalation card is untouched and the same
	// decision is queued once the host wires the settler.
	still, err := env.sup.Escalation(card.CardID)
	if err != nil {
		t.Fatalf("Escalation() error = %v", err)
	}
	if still.Status != EscalationPending || still.ApprovedBy != "" {
		t.Fatalf("card = %+v, want it still pending with no decision applied", still)
	}
	router.SetActionSettler(unownedActionSettler{})
	queued, err := router.RouteAction(ctx, routerEvent("req-wired", routerApprovalID, routerApproveAct,
		protocol.UIActionTargetApprovalDecision, nil), routerCardArtifact(card, routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction(wired) error = %v", err)
	}
	if queued.Status != protocol.UIActionAckQueued {
		t.Fatalf("wired ack = %+v, want queued once the settler is wired", queued)
	}
}
