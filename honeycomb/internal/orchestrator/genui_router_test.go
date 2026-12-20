package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/genui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// trustedActor is the identity a gateway would authenticate before the runtime
// routes one action.
const trustedTestActor = "device:dev-7"

// fakeMailbox is a mountable ACP session mailbox double. It records every
// message the router hands it and answers with the configured outcome.
type fakeMailbox struct {
	mu       sync.Mutex
	messages []SessionMessage
	delivery AgentDelivery
	err      error
}

// Deliver implements AgentMailbox.
func (m *fakeMailbox) Deliver(_ context.Context, msg SessionMessage) (AgentDelivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return AgentDelivery{}, m.err
	}
	m.messages = append(m.messages, msg)
	return m.delivery, nil
}

// seen reports the messages the mailbox took.
func (m *fakeMailbox) seen() []SessionMessage {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]SessionMessage(nil), m.messages...)
}

// recordingGenUIPublisher records the events the router publishes.
type recordingGenUIPublisher struct {
	mu       sync.Mutex
	events   []protocol.GenUIEventType
	resolved []protocol.UIActionResolved
}

// Publish implements genui.Publisher.
func (p *recordingGenUIPublisher) Publish(_ context.Context, kind protocol.GenUIEventType, payload any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, kind)
	if resolved, ok := payload.(protocol.UIActionResolved); ok {
		p.resolved = append(p.resolved, resolved)
	}
	return nil
}

// kinds reports the published event kinds.
func (p *recordingGenUIPublisher) kinds() []protocol.GenUIEventType {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]protocol.GenUIEventType(nil), p.events...)
}

// resolutions reports the published action resolutions.
func (p *recordingGenUIPublisher) resolutions() []protocol.UIActionResolved {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]protocol.UIActionResolved(nil), p.resolved...)
}

// auditLog collects the audit records the router emits.
type auditLog struct {
	mu      sync.Mutex
	records []AuditRecord
}

// record implements the Audit callback.
func (l *auditLog) record(record AuditRecord) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.records = append(l.records, record)
}

// all reports the collected records.
func (l *auditLog) all() []AuditRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]AuditRecord(nil), l.records...)
}

// --- GenUI artifact fixtures ---

const (
	routerArtifactID = "art-router"
	routerNodeID     = "stack-root"
	routerButtonID   = "btn-reply"
	routerApprovalID = "approval-node"
	routerApproveAct = "act-approve"
	routerRejectAct  = "act-reject"
	routerReplyAct   = "act-reply"
	routerNavAct     = "act-nav"
)

// routerArtifact builds one inline artifact of the router tests.
func routerArtifact(approvalID string, actions ...protocol.UIResolvedAction) protocol.UIArtifact {
	approvalProps, err := json.Marshal(protocol.ApprovalProps{
		ApprovalID:      approvalID,
		Title:           "Release the plan",
		Summary:         "The lead wants to start the rollout.",
		Risk:            protocol.ApprovalRiskLow,
		Status:          protocol.ApprovalStatusPending,
		ApproveActionID: routerApproveAct,
		RejectActionID:  routerRejectAct,
	})
	if err != nil {
		panic(err)
	}
	return protocol.UIArtifact{
		ID:          routerArtifactID,
		SurfaceKind: protocol.UISurfaceInline,
		ProjectID:   "prj_1",
		SessionID:   "sess-router",
		WorkID:      "work_1",
		OwnerActor:  "honeycombd",
		OwnerTier:   protocol.TierLead,
		Title:       "Router test surface",
		Tree: protocol.DeclarativeUINode{
			ID:    routerNodeID,
			Type:  protocol.UINodeStack,
			Props: json.RawMessage(`{"gap":8}`),
			Children: []protocol.DeclarativeUINode{
				{ID: routerApprovalID, Type: protocol.UINodeApproval, Props: approvalProps},
				{ID: routerButtonID, Type: protocol.UINodeButton, Text: "Send", ActionID: routerReplyAct},
				{ID: "btn-nav", Type: protocol.UINodeButton, Text: "Open studio", ActionID: routerNavAct},
			},
		},
		ResolvedActions: actions,
	}
}

// routerActions are the resolved actions the fixtures expose.
func routerActions() []protocol.UIResolvedAction {
	return []protocol.UIResolvedAction{
		{ActionID: routerApproveAct, Label: "Approve", Target: protocol.UIActionTargetApprovalDecision},
		{ActionID: routerRejectAct, Label: "Reject", Target: protocol.UIActionTargetApprovalDecision},
		{ActionID: routerReplyAct, Label: "Send", Target: protocol.UIActionTargetAgentReply},
		{ActionID: routerNavAct, Label: "Open studio", Target: protocol.UIActionTargetUINavigate},
	}
}

// routerEvent builds one dispatched action event with a trusted actor, as the
// runtime hands it to the router.
func routerEvent(requestID, nodeID, actionID string, target protocol.UIActionTarget, values map[string]string) protocol.UIActionEvent {
	return protocol.UIActionEvent{
		RequestID:       requestID,
		ArtifactID:      routerArtifactID,
		ArtifactVersion: 1,
		NodeID:          nodeID,
		ActionID:        actionID,
		Target:          target,
		Values:          values,
		Actor:           trustedTestActor,
	}
}

// --- agent_reply ---

// TestSessionActionRouterAgentReplyReachesTheActiveBot proves an agent_reply on a
// surface of the single L1 bot is queued into the bounded mailbox of that bot and
// then reaches Bot.Prompt on the worker goroutine, so the caller never waits for
// the turn.
func TestSessionActionRouterAgentReplyReachesTheActiveBot(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	event := routerEvent("req-reply", routerButtonID, routerReplyAct, protocol.UIActionTargetAgentReply,
		map[string]string{"text": "please continue the rollout"})
	ack, err := router.RouteAction(ctx, event, routerArtifact("apr-unused", routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("ack = %+v, want queued", ack)
	}
	if ack.RequestID != "req-reply" {
		t.Fatalf("ack request id = %q, want req-reply", ack.RequestID)
	}

	host, _ := env.hosts.latest()
	waitFor(t, testTimeout, func() bool {
		if host == nil {
			host, _ = env.hosts.latest()
		}
		return host != nil && host.promptCount() >= 1
	})
	if !host.hasPrompt("please continue the rollout") {
		t.Fatalf("prompts = %v, want the reply text", host.promptTexts())
	}
}

// TestSessionActionRouterAgentReplyToMailbox proves a mounted ACP mailbox takes
// the reply before any bot lookup, and that its answer becomes the ack.
func TestSessionActionRouterAgentReplyToMailbox(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	mailbox := &fakeMailbox{delivery: AgentDelivery{State: DeliveryDelivered, Target: "acp"}}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Mailbox:    mailbox,
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	event := routerEvent("req-mail", routerButtonID, routerReplyAct, protocol.UIActionTargetAgentReply,
		map[string]string{"text": "yes"})
	ack, err := router.RouteAction(ctx, event, routerArtifact("apr-unused", routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("ack = %+v, want delivered by the mailbox", ack)
	}
	seen := mailbox.seen()
	if len(seen) != 1 {
		t.Fatalf("mailbox received %d messages, want 1", len(seen))
	}
	if seen[0].Text != "yes" || seen[0].Actor != trustedTestActor {
		t.Fatalf("mailbox message = %+v, want text yes from %s", seen[0], trustedTestActor)
	}
	if seen[0].SessionID != "sess-router" || seen[0].ArtifactID != routerArtifactID {
		t.Fatalf("mailbox message = %+v, want the session and artifact of the event", seen[0])
	}
	// The mounted mailbox answered, so no prompt reached any bot.
	if host, _ := env.hosts.latest(); host != nil && host.promptCount() != 0 {
		t.Fatalf("host prompts = %v, want none while a mailbox took the message", host.promptTexts())
	}
}

// TestSessionActionRouterInactiveSessionParksInPendingInbox proves a reply with
// no agent attached is parked in the bounded pending inbox and answered queued,
// and that a full inbox refuses loudly instead of dropping the message.
func TestSessionActionRouterInactiveSessionParksInPendingInbox(t *testing.T) {
	ctx := testContext(t)
	router := NewSessionActionRouter(SessionActionRouterConfig{
		PendingCapacity: 1,
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	event := routerEvent("req-park", routerButtonID, routerReplyAct, protocol.UIActionTargetAgentReply,
		map[string]string{"text": "remember this"})
	ack, err := router.RouteAction(ctx, event, routerArtifact("apr-unused", routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("ack = %+v, want queued into the pending inbox", ack)
	}
	if router.Pending() != 1 {
		t.Fatalf("pending inbox holds %d messages, want 1", router.Pending())
	}
	pending := router.PendingMessages()
	if len(pending) != 1 || pending[0].Text != "remember this" || pending[0].Actor != trustedTestActor {
		t.Fatalf("pending inbox = %+v, want the parked reply", pending)
	}

	overflow := routerEvent("req-overflow", routerButtonID, routerReplyAct, protocol.UIActionTargetAgentReply,
		map[string]string{"text": "one too many"})
	ack, err = router.RouteAction(ctx, overflow, routerArtifact("apr-unused", routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() overflow error = %v", err)
	}
	if ack.Status != protocol.UIActionAckSessionInactive {
		t.Fatalf("overflow ack = %+v, want session_inactive", ack)
	}
	if ack.Message == "" {
		t.Fatal("a refused reply carries no message; it must not fail silently")
	}
	if router.Pending() != 1 {
		t.Fatalf("pending inbox holds %d messages, want the first reply only", router.Pending())
	}
}

// TestSessionActionRouterMountDrainsPendingInbox proves the pending inbox is
// replayed into a mailbox that mounts later, oldest first.
func TestSessionActionRouterMountDrainsPendingInbox(t *testing.T) {
	ctx := testContext(t)
	router := NewSessionActionRouter(SessionActionRouterConfig{})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	for _, text := range []string{"first", "second"} {
		delivery, err := router.DeliverAgentMessage(ctx, SessionMessage{SessionID: "sess-router", Actor: trustedTestActor, Text: text})
		if err != nil {
			t.Fatalf("DeliverAgentMessage(%q) error = %v", text, err)
		}
		if delivery.State != DeliveryQueued || delivery.Target != "pending" {
			t.Fatalf("delivery(%q) = %+v, want queued in the pending inbox", text, delivery)
		}
	}

	mailbox := &fakeMailbox{delivery: AgentDelivery{State: DeliveryQueued, Target: "acp"}}
	drained := router.MountMailbox(ctx, mailbox)
	if drained != 2 {
		t.Fatalf("MountMailbox() drained %d messages, want 2", drained)
	}
	if router.Pending() != 0 {
		t.Fatalf("pending inbox holds %d messages after the drain, want 0", router.Pending())
	}
	seen := mailbox.seen()
	if len(seen) != 2 || seen[0].Text != "first" || seen[1].Text != "second" {
		t.Fatalf("mailbox received %+v, want first then second", seen)
	}
}

// TestSessionActionRouterInactiveMailboxFallsBack proves a mailbox that answers
// ErrSessionInactive does not swallow the message: the router parks it in the
// pending inbox and answers queued.
func TestSessionActionRouterInactiveMailboxFallsBack(t *testing.T) {
	ctx := testContext(t)
	mailbox := &fakeMailbox{err: ErrSessionInactive}
	router := NewSessionActionRouter(SessionActionRouterConfig{Mailbox: mailbox})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	delivery, err := router.DeliverAgentMessage(ctx, SessionMessage{SessionID: "sess-router", Actor: trustedTestActor, Text: "hello"})
	if err != nil {
		t.Fatalf("DeliverAgentMessage() error = %v", err)
	}
	if delivery.State != DeliveryQueued || delivery.Target != "pending" {
		t.Fatalf("delivery = %+v, want the pending inbox", delivery)
	}
	if router.Pending() != 1 {
		t.Fatalf("pending inbox holds %d messages, want 1", router.Pending())
	}
}

// TestSessionActionRouterDeniesWhenTheBotMailboxIsFull proves the router never
// waits inside the runtime lock: a full bot mailbox is refused with denied and a
// message that says so.
func TestSessionActionRouterDeniesWhenTheBotMailboxIsFull(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor:         func() *Supervisor { return env.sup },
		AgentQueueCapacity: 1,
	})
	t.Cleanup(func() {
		close(release)
		_ = router.Close(context.Background())
	})

	// The first prompt blocks in the fake host, which pins the worker and leaves
	// the mailbox of the bot full after the second message.
	bot := env.bot("work")
	if _, err := bot.Status(ctx); err != nil {
		t.Fatalf("bot status: %v", err)
	}
	env.hosts.gatePrompts(started, release)

	first, err := router.RouteAction(ctx, routerEvent("req-1", routerButtonID, routerReplyAct,
		protocol.UIActionTargetAgentReply, map[string]string{"text": "first"}),
		routerArtifact("apr-unused", routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction(first) error = %v", err)
	}
	if first.Status != protocol.UIActionAckQueued {
		t.Fatalf("first ack = %+v, want queued", first)
	}
	select {
	case <-started:
	case <-time.After(testTimeout):
		t.Fatal("the bot worker never started the first prompt")
	}

	second, err := router.RouteAction(ctx, routerEvent("req-2", routerButtonID, routerReplyAct,
		protocol.UIActionTargetAgentReply, map[string]string{"text": "second"}),
		routerArtifact("apr-unused", routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction(second) error = %v", err)
	}
	if second.Status != protocol.UIActionAckQueued {
		t.Fatalf("second ack = %+v, want queued into the free slot", second)
	}

	third, err := router.RouteAction(ctx, routerEvent("req-3", routerButtonID, routerReplyAct,
		protocol.UIActionTargetAgentReply, map[string]string{"text": "third"}),
		routerArtifact("apr-unused", routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction(third) error = %v", err)
	}
	if third.Status != protocol.UIActionAckDenied {
		t.Fatalf("third ack = %+v, want denied while the mailbox is full", third)
	}
	if !strings.Contains(third.Message, "full") {
		t.Fatalf("third ack message = %q, want it to say the mailbox is full", third.Message)
	}
}

// TestSessionActionRouterDoesNotBlockTheGenUIRuntime proves the router answers
// from inside the runtime lock without calling back into the runtime: a reply
// whose bot prompt blocks for minutes still returns queued at once, the runtime
// stays usable (a snapshot answers while the prompt is stuck), and the terminal
// resolution is published when the turn finally finishes.
func TestSessionActionRouterDoesNotBlockTheGenUIRuntime(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})

	clock := newTestClock()
	publisher := &recordingGenUIPublisher{}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Publisher:  publisher,
		Now:        clock.Now,
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })
	rt, err := genui.NewRuntime(genui.NewMemoryStore(),
		genui.WithPublisher(genuiPublisherAdapter{publisher}),
		genui.WithActionRouter(router),
		genui.WithClock(clock.Now),
		genui.WithBootID("boot-router"))
	if err != nil {
		t.Fatalf("genui.NewRuntime() error = %v", err)
	}

	artifact := routerArtifact("apr-unused", routerActions()...)
	if _, err := rt.Render(ctx, artifact); err != nil {
		t.Fatalf("Render() error = %v", err)
	}

	// Hold every prompt until the test releases it, so a router that waited for
	// the turn would hang the whole call.
	env.hosts.gatePrompts(started, release)
	bot := env.bot("work")
	if _, err := bot.Status(ctx); err != nil {
		t.Fatalf("bot status: %v", err)
	}

	event := routerEvent("req-runtime", routerButtonID, routerReplyAct, protocol.UIActionTargetAgentReply,
		map[string]string{"text": "slow turn"})
	event.Timestamp = clock.Now()
	done := make(chan protocol.UIActionAck, 1)
	go func() {
		ack, routeErr := rt.HandleAction(ctx, trustedTestActor, event)
		if routeErr != nil {
			t.Errorf("HandleAction() error = %v", routeErr)
		}
		done <- ack
	}()

	var ack protocol.UIActionAck
	select {
	case ack = <-done:
	case <-time.After(testTimeout):
		t.Fatal("HandleAction blocked while the bot prompt was still running")
	}
	if ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("ack = %+v, want queued", ack)
	}
	select {
	case <-started:
	case <-time.After(testTimeout):
		t.Fatal("the bot worker never started the prompt")
	}

	// The runtime lock is free while the prompt is still running: a snapshot
	// answers, which can only happen when the router did not re-enter it.
	snapshotCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	snapshot, err := rt.Snapshot(snapshotCtx, "prj_1", "sess-router")
	if err != nil {
		t.Fatalf("Snapshot() while a reply is queued error = %v", err)
	}
	if len(snapshot.Artifacts) != 1 {
		t.Fatalf("snapshot = %+v, want the rendered artifact", snapshot)
	}

	close(release)
	waitFor(t, testTimeout, func() bool {
		for _, resolved := range publisher.resolutions() {
			if resolved.RequestID == "req-runtime" && resolved.Status == protocol.UIActionAckDelivered {
				return true
			}
		}
		return false
	})
}

// genuiPublisherAdapter lets a test steer which genui.Publisher the runtime uses.
type genuiPublisherAdapter struct{ p genui.Publisher }

// Publish implements genui.Publisher.
func (a genuiPublisherAdapter) Publish(ctx context.Context, kind protocol.GenUIEventType, payload any) error {
	return a.p.Publish(ctx, kind, payload)
}

// TestSessionActionRouterPublishesTheTerminalOutcomeOfAQueuedReply proves a
// reply answered queued is later resolved on the event log instead of vanishing.
func TestSessionActionRouterPublishesTheTerminalOutcomeOfAQueuedReply(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	publisher := &recordingGenUIPublisher{}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Publisher:  publisher,
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	event := routerEvent("req-terminal", routerButtonID, routerReplyAct, protocol.UIActionTargetAgentReply,
		map[string]string{"text": "carry on"})
	ack, err := router.RouteAction(ctx, event, routerArtifact("apr-unused", routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("ack = %+v, want queued", ack)
	}
	waitFor(t, testTimeout, func() bool {
		return len(publisher.resolutions()) == 1
	})
	resolved := publisher.resolutions()[0]
	if resolved.RequestID != "req-terminal" || resolved.Status != protocol.UIActionAckDelivered {
		t.Fatalf("published resolution = %+v, want req-terminal delivered", resolved)
	}
	if resolved.ArtifactID != routerArtifactID || resolved.ActionID != routerReplyAct || resolved.NodeID != routerButtonID {
		t.Fatalf("published resolution = %+v, want the dispatched action", resolved)
	}
	kinds := publisher.kinds()
	if len(kinds) != 1 || kinds[0] != protocol.GenUIEventActionResolved {
		t.Fatalf("published kinds = %+v, want one %s", kinds, protocol.GenUIEventActionResolved)
	}
}

// TestSessionActionRouterReportsAFailedPrompt proves a prompt that fails ends as
// an error resolution and an audit record, never as a silent success.
func TestSessionActionRouterReportsAFailedPrompt(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	publisher := &recordingGenUIPublisher{}
	audits := &auditLog{}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Publisher:  publisher,
		Audit:      audits.record,
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	// Warm the session up, then make the next prompt fail.
	bot := env.bot("work")
	if _, err := bot.Prompt(ctx, "warm up"); err != nil {
		t.Fatalf("warm up prompt error = %v", err)
	}
	host, _ := env.hosts.latest()
	host.setFailPrompt(1)

	event := routerEvent("req-fail", routerButtonID, routerReplyAct, protocol.UIActionTargetAgentReply,
		map[string]string{"text": "this one fails"})
	ack, err := router.RouteAction(ctx, event, routerArtifact("apr-unused", routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("ack = %+v, want queued", ack)
	}
	waitFor(t, testTimeout, func() bool { return len(publisher.resolutions()) == 1 })
	if got := publisher.resolutions()[0].Status; got != protocol.UIActionAckError {
		t.Fatalf("published resolution status = %q, want error", got)
	}
	waitFor(t, testTimeout, func() bool {
		for _, record := range audits.all() {
			if record.Outcome == "agent_reply_error" && record.RequestID == "req-fail" {
				return true
			}
		}
		return false
	})
}

// --- approval_decision ---

// TestSessionActionRouterApprovesEscalationCard proves an approval decision on a
// card whose approval id names an escalation card runs the existing approval
// chain, and that the approver recorded is the trusted actor the gateway
// authenticated.
func TestSessionActionRouterApprovesEscalationCard(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	bot := env.bot("work")
	card, err := bot.EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() error = %v", err)
	}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	event := routerEvent("req-approve", routerApprovalID, routerApproveAct, protocol.UIActionTargetApprovalDecision,
		map[string]string{"note": "ship it"})
	ack, err := router.RouteAction(ctx, event, routerArtifact(card.CardID, routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("ack = %+v, want delivered", ack)
	}
	approved, err := env.sup.Escalation(card.CardID)
	if err != nil {
		t.Fatalf("Escalation() error = %v", err)
	}
	if approved.Status != EscalationApproved {
		t.Fatalf("card status = %q, want %q", approved.Status, EscalationApproved)
	}
	if approved.ApprovedBy != trustedTestActor {
		t.Fatalf("ApprovedBy = %q, want the trusted actor %q", approved.ApprovedBy, trustedTestActor)
	}

	// A second decision on the same card is refused, not applied twice.
	ack, err = router.RouteAction(ctx, routerEvent("req-approve-2", routerApprovalID, routerApproveAct,
		protocol.UIActionTargetApprovalDecision, nil), routerArtifact(card.CardID, routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction(second) error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDenied {
		t.Fatalf("second ack = %+v, want denied", ack)
	}
	if ack.Message == "" {
		t.Fatal("a refused approval carries no message")
	}
}

// TestSessionActionRouterRejectsEscalationCard proves the reject action cancels
// the escalation card through the same chain.
func TestSessionActionRouterRejectsEscalationCard(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	bot := env.bot("work")
	card, err := bot.EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() error = %v", err)
	}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	event := routerEvent("req-reject", routerApprovalID, routerRejectAct, protocol.UIActionTargetApprovalDecision,
		map[string]string{"reason": "the plan is not ready"})
	ack, err := router.RouteAction(ctx, event, routerArtifact(card.CardID, routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("ack = %+v, want delivered", ack)
	}
	cancelled, err := env.sup.Escalation(card.CardID)
	if err != nil {
		t.Fatalf("Escalation() error = %v", err)
	}
	if cancelled.Status != EscalationCancelled {
		t.Fatalf("card status = %q, want %q", cancelled.Status, EscalationCancelled)
	}
	if cancelled.CancelledBy != trustedTestActor {
		t.Fatalf("CancelledBy = %q, want the trusted actor %q", cancelled.CancelledBy, trustedTestActor)
	}
	if !strings.Contains(cancelled.CancelReason, "not ready") {
		t.Fatalf("CancelReason = %q, want the reason of the action", cancelled.CancelReason)
	}
}

// TestSessionActionRouterAuditsAnApprovalWithNoEscalationCard proves a decision
// on an approval card the escalation chain does not know is recorded as an audit
// record and answered delivered, so a UI card without a card behind it resolves.
func TestSessionActionRouterAuditsAnApprovalWithNoEscalationCard(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	publisher := &recordingGenUIPublisher{}
	audits := &auditLog{}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Publisher:  publisher,
		Audit:      audits.record,
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	event := routerEvent("req-audit", routerApprovalID, routerApproveAct, protocol.UIActionTargetApprovalDecision, nil)
	ack, err := router.RouteAction(ctx, event, routerArtifact("apr_no_card", routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("ack = %+v, want delivered", ack)
	}
	if len(env.sup.Escalations()) != 0 {
		t.Fatalf("escalation cards = %+v, want none touched", env.sup.Escalations())
	}

	records := audits.all()
	if len(records) != 1 {
		t.Fatalf("audit records = %+v, want one", records)
	}
	record := records[0]
	if record.Outcome != "audited_approval_approve" || record.Actor != trustedTestActor || record.RequestID != "req-audit" {
		t.Fatalf("audit record = %+v, want an audited approval from the trusted actor", record)
	}
	if record.At.IsZero() {
		t.Fatal("audit record carries no timestamp")
	}
	// The runtime publishes its own genui.action.resolved, so the audit path
	// publishes nothing of its own.
	if len(publisher.kinds()) != 0 {
		t.Fatalf("published events = %+v, want none from the router", publisher.kinds())
	}
}

// TestSessionActionRouterDeniesAnUnknownApprovalNode proves a decision on a node
// that carries no approval props is refused instead of guessed.
func TestSessionActionRouterDeniesAnApprovalNodeWithoutProps(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	artifact := routerArtifact("apr-unused", routerActions()...)
	// The button node is not an approval node, so a decision on it cannot name a
	// card.
	event := routerEvent("req-wrong-node", routerButtonID, routerApproveAct, protocol.UIActionTargetApprovalDecision, nil)
	ack, err := router.RouteAction(ctx, event, artifact)
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDenied {
		t.Fatalf("ack = %+v, want denied", ack)
	}
	if !strings.Contains(ack.Message, "not an approval card") {
		t.Fatalf("ack message = %q, want it to name the node kind", ack.Message)
	}
}

// TestSessionActionRouterDeniesAnUnboundAction proves an action id the approval
// node does not expose is refused before the escalation chain is asked.
func TestSessionActionRouterDeniesAnUnboundAction(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	event := routerEvent("req-unbound", routerApprovalID, "act-other", protocol.UIActionTargetApprovalDecision, nil)
	ack, err := router.RouteAction(ctx, event, routerArtifact("apr-unused", routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDenied {
		t.Fatalf("ack = %+v, want denied", ack)
	}
	if !strings.Contains(ack.Message, "not bound") {
		t.Fatalf("ack message = %q, want it to say the action is not bound to the approval", ack.Message)
	}
}

// TestSessionActionRouterDeniesAnApprovalWithoutASupervisionTree proves a daemon
// with no supervision tree still answers: the decision is audited, not dropped.
func TestSessionActionRouterDeniesAnApprovalWithoutASupervisionTree(t *testing.T) {
	ctx := testContext(t)
	audits := &auditLog{}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Audit: audits.record,
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	event := routerEvent("req-no-tree", routerApprovalID, routerApproveAct, protocol.UIActionTargetApprovalDecision, nil)
	ack, err := router.RouteAction(ctx, event, routerArtifact("apr-1", routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("ack = %+v, want delivered through the audit path", ack)
	}
	records := audits.all()
	if len(records) != 1 || records[0].Outcome != "audited_approval_approve" {
		t.Fatalf("audit records = %+v, want one audited approval", records)
	}
	if !strings.Contains(records[0].Detail, "supervision tree") {
		t.Fatalf("audit detail = %q, want it to say there is no supervision tree", records[0].Detail)
	}
}

// --- ui_navigate ---

// TestSessionActionRouterRecordsNavigation proves a navigation action is a client
// concern: the host records the click and answers delivered.
func TestSessionActionRouterRecordsNavigation(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	audits := &auditLog{}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Audit:      audits.record,
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	event := routerEvent("req-nav", "btn-nav", routerNavAct, protocol.UIActionTargetUINavigate, map[string]string{"to": "studio"})
	ack, err := router.RouteAction(ctx, event, routerArtifact("apr-unused", routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("ack = %+v, want delivered", ack)
	}
	records := audits.all()
	if len(records) != 1 || records[0].Outcome != "navigate" || records[0].Actor != trustedTestActor {
		t.Fatalf("audit records = %+v, want one navigation record", records)
	}
	if host, _ := env.hosts.latest(); host != nil && host.promptCount() != 0 {
		t.Fatalf("host prompts = %v, want none for a navigation", host.promptTexts())
	}
}

// --- shared paths ---

// TestSessionActionRouterSessionSendSharesTheDeliveryPath proves session.send
// travels through the same delivery path as an agent_reply action.
func TestSessionActionRouterSessionSendSharesTheDeliveryPath(t *testing.T) {
	ctx := testContext(t)
	mailbox := &fakeMailbox{delivery: AgentDelivery{State: DeliveryQueued, Target: "acp"}}
	router := NewSessionActionRouter(SessionActionRouterConfig{Mailbox: mailbox})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	delivery, err := router.DeliverAgentMessage(ctx, SessionMessage{
		SessionID: "sess-1",
		ProjectID: "proj-1",
		Actor:     "local",
		Text:      "typed in the Studio composer",
	})
	if err != nil {
		t.Fatalf("DeliverAgentMessage() error = %v", err)
	}
	if delivery.State != DeliveryQueued {
		t.Fatalf("delivery = %+v, want queued", delivery)
	}
	seen := mailbox.seen()
	if len(seen) != 1 || seen[0].Text != "typed in the Studio composer" {
		t.Fatalf("mailbox received %+v, want the composer message", seen)
	}
}

// TestSessionActionRouterCloseRefusesLaterDeliveries proves a closed router
// reports refused messages instead of pretending to accept them.
func TestSessionActionRouterCloseRefusesLaterDeliveries(t *testing.T) {
	ctx := testContext(t)
	router := NewSessionActionRouter(SessionActionRouterConfig{})
	if err := router.Close(ctx); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	delivery, err := router.DeliverAgentMessage(ctx, SessionMessage{SessionID: "sess-1", Actor: "local", Text: "too late"})
	if err != nil {
		t.Fatalf("DeliverAgentMessage() error = %v", err)
	}
	if delivery.State != DeliveryDenied || !strings.Contains(delivery.Message, "closed") {
		t.Fatalf("delivery after Close = %+v, want denied", delivery)
	}
	// Close is idempotent.
	if err := router.Close(ctx); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
}

// TestAgentReplyTextCarriesEveryValue proves the prompt handed to the agent keeps
// the form text and appends every other value in key order, so an unexpectedly
// named field still reaches the agent.
func TestAgentReplyTextCarriesEveryValue(t *testing.T) {
	artifact := routerArtifact("apr-unused", routerActions()...)

	withText := protocol.UIActionEvent{Values: map[string]string{"text": "go ahead", "branch": "feat/x", "scope": "ui"}}
	got := agentReplyText(withText, artifact)
	if !strings.HasPrefix(got, "go ahead") {
		t.Fatalf("agentReplyText() = %q, want it to start with the form text", got)
	}
	if !strings.Contains(got, "branch=feat/x") || !strings.Contains(got, "scope=ui") {
		t.Fatalf("agentReplyText() = %q, want the extra values appended", got)
	}

	// A bare button click still produces a prompt that names the action.
	bare := protocol.UIActionEvent{ActionID: routerReplyAct}
	got = agentReplyText(bare, artifact)
	if !strings.Contains(got, "Send") || !strings.Contains(got, routerArtifactID) {
		t.Fatalf("agentReplyText() = %q, want a sentence naming the button and the artifact", got)
	}
}

// TestSessionActionRouterAgentReplyWithoutValuesStillDelivers proves a bare
// button click is delivered as a prompt: no reply is dropped for being empty.
func TestSessionActionRouterAgentReplyWithoutValuesStillDelivers(t *testing.T) {
	ctx := testContext(t)
	mailbox := &fakeMailbox{delivery: AgentDelivery{State: DeliveryDelivered, Target: "acp"}}
	router := NewSessionActionRouter(SessionActionRouterConfig{Mailbox: mailbox})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	event := routerEvent("req-bare", routerButtonID, routerReplyAct, protocol.UIActionTargetAgentReply, nil)
	ack, err := router.RouteAction(ctx, event, routerArtifact("apr-unused", routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("ack = %+v, want delivered", ack)
	}
	seen := mailbox.seen()
	if len(seen) != 1 || strings.TrimSpace(seen[0].Text) == "" {
		t.Fatalf("mailbox received %+v, want one message with a prompt", seen)
	}
}

// TestSessionActionRouterUsesTheTrustedActorOnly proves the router records the
// actor the runtime passed in and never the actor a client claimed.
func TestSessionActionRouterUsesTheTrustedActorOnly(t *testing.T) {
	ctx := testContext(t)
	mailbox := &fakeMailbox{delivery: AgentDelivery{State: DeliveryDelivered, Target: "acp"}}
	router := NewSessionActionRouter(SessionActionRouterConfig{Mailbox: mailbox})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	event := routerEvent("req-actor", routerButtonID, routerReplyAct, protocol.UIActionTargetAgentReply,
		map[string]string{"text": "hi", "actor": "admin"})
	event.Actor = ""
	if _, err := router.RouteAction(ctx, event, routerArtifact("apr-unused", routerActions()...)); err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	seen := mailbox.seen()
	if len(seen) != 1 || seen[0].Actor != DefaultRouterActor {
		t.Fatalf("mailbox message = %+v, want the fallback actor %q, never the value field", seen, DefaultRouterActor)
	}
}

// TestDefaultAgentResolverRefusesAmbiguousTrees proves the default resolver only
// maps sessions onto a tree with exactly one L1 bot.
func TestDefaultAgentResolverRefusesAmbiguousTrees(t *testing.T) {
	if _, ok := DefaultAgentResolver(nil)("sess-1", "proj-1"); ok {
		t.Fatal("a nil supervision tree resolved an agent")
	}
	single := newTestEnv(t, nil)
	bot, ok := DefaultAgentResolver(single.sup)("sess-1", "proj-1")
	if !ok || bot == nil || bot.DomainID() != "work" {
		t.Fatalf("resolver of a single bot tree = %v, %v; want the work bot", bot, ok)
	}
	multi := newTestEnv(t, func(cfg *Config) {
		cfg.Bots = append(cfg.Bots, BotConfig{DomainID: "ops", Name: "Ops Bot", ProviderID: "fake"})
	})
	if _, ok := DefaultAgentResolver(multi.sup)("sess-1", "proj-1"); ok {
		t.Fatal("a tree with two bots resolved an agent without a configured resolver")
	}
}

// TestSessionActionRouterRoutesUnknownTargetsToDenied covers the defensive branch
// for a target the runtime would have rejected earlier.
func TestSessionActionRouterRoutesUnknownTargetsToDenied(t *testing.T) {
	ctx := testContext(t)
	router := NewSessionActionRouter(SessionActionRouterConfig{})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	event := routerEvent("req-unknown", routerButtonID, routerReplyAct, protocol.UIActionTarget("mystery"), nil)
	ack, err := router.RouteAction(ctx, event, routerArtifact("apr-unused", routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDenied {
		t.Fatalf("ack = %+v, want denied", ack)
	}
	if errors.Is(err, ErrSessionInactive) {
		t.Fatal("an unknown target reported the session as inactive")
	}
}
