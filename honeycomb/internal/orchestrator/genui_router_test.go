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

// unownedActionSettler is the settler of a router test that drives the router
// without a GenUI runtime behind it. It reports every queued decision as unowned,
// which is what a router whose host never recorded the decision as pending sees:
// the router keeps publishing the terminal resolution itself.
type unownedActionSettler struct{}

func (unownedActionSettler) SettleAction(context.Context, genui.ActionOutcome) (bool, error) {
	return false, nil
}

// fakeMailbox is a mountable ACP session mailbox double. It records every
// message the router hands it and answers with the configured outcome.
type fakeMailbox struct {
	mu       sync.Mutex
	messages []SessionMessage
	delivery AgentDelivery
	err      error
	// sessionID, when set, is the one session this mailbox belongs to: a message
	// of another session is answered ErrSessionInactive, as a live ACP session
	// of the daemon does.
	sessionID string
}

// Deliver implements AgentMailbox.
func (m *fakeMailbox) Deliver(_ context.Context, msg SessionMessage) (AgentDelivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return AgentDelivery{}, m.err
	}
	if m.sessionID != "" && msg.SessionID != m.sessionID {
		return AgentDelivery{}, ErrSessionInactive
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

// terminals reports the resolutions that are not the queued one the runtime
// publishes inside HandleAction, that is the terminal outcomes the router
// publishes once the work it queued has finished.
func (p *recordingGenUIPublisher) terminals() []protocol.UIActionResolved {
	out := make([]protocol.UIActionResolved, 0, len(p.resolutions()))
	for _, resolved := range p.resolutions() {
		if resolved.Status != protocol.UIActionAckQueued {
			out = append(out, resolved)
		}
	}
	return out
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
	// routerApprovalTitle is the approval props title of the fixture artifact.
	routerApprovalTitle = "Release the plan"
	routerApproveAct    = "act-approve"
	routerRejectAct     = "act-reject"
	routerReplyAct      = "act-reply"
	routerNavAct        = "act-nav"
)

// routerArtifact builds one inline artifact of the router tests.
func routerArtifact(approvalID string, actions ...protocol.UIResolvedAction) protocol.UIArtifact {
	return routerApprovalArtifact(approvalID, routerApprovalTitle, "", actions...)
}

// routerCardArtifact builds one inline artifact whose approval props describe an
// escalation card of this boot, so the router binds the decision to that card.
func routerCardArtifact(card EscalationCard, actions ...protocol.UIResolvedAction) protocol.UIArtifact {
	return routerApprovalArtifact(card.CardID, card.Title, card.PlanID, actions...)
}

// routerApprovalArtifact builds one inline artifact carrying an approval node of
// the given id, title and optional plan id.
func routerApprovalArtifact(approvalID, title, planID string, actions ...protocol.UIResolvedAction) protocol.UIArtifact {
	approvalProps, err := json.Marshal(approvalCardProps{
		ApprovalProps: protocol.ApprovalProps{
			ApprovalID:      approvalID,
			Title:           title,
			Summary:         "The lead wants to start the rollout.",
			Risk:            protocol.ApprovalRiskLow,
			Status:          protocol.ApprovalStatusPending,
			ApproveActionID: routerApproveAct,
			RejectActionID:  routerRejectAct,
		},
		PlanID: planID,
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

// TestSessionActionRouterRefusesAReplyNoAgentTakes proves a reply with no agent
// attached is refused with session_inactive and a message that says so: the
// router holds no message back, because a stored reply with no consumer would
// look delivered while nothing ever reads it.
func TestSessionActionRouterRefusesAReplyNoAgentTakes(t *testing.T) {
	ctx := testContext(t)
	audits := &auditLog{}
	publisher := &recordingGenUIPublisher{}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Publisher: publisher,
		Audit:     audits.record,
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	event := routerEvent("req-no-agent", routerButtonID, routerReplyAct, protocol.UIActionTargetAgentReply,
		map[string]string{"text": "remember this"})
	ack, err := router.RouteAction(ctx, event, routerArtifact("apr-unused", routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckSessionInactive {
		t.Fatalf("ack = %+v, want session_inactive", ack)
	}
	if !strings.Contains(ack.Message, "no agent is attached") {
		t.Fatalf("ack message = %q, want it to say no agent is attached", ack.Message)
	}
	// Nothing was queued, so nothing is resolved and nothing is published: a
	// queued answer would have promised a terminal outcome that cannot arrive.
	if len(publisher.kinds()) != 0 {
		t.Fatalf("published events = %+v, want none for a refused reply", publisher.kinds())
	}
	for _, record := range audits.all() {
		if record.Outcome == "agent_reply_queued" || record.Outcome == "agent_reply_aborted" {
			t.Fatalf("audit record = %+v, want no queued reply record for a refused reply", record)
		}
	}
}

// TestSessionActionRouterMountMailboxIgnoresNil proves a nil mailbox leaves the
// mounted one in place: a caller that failed to open a session cannot silently
// drop the mailbox the router hands messages to.
func TestSessionActionRouterMountMailboxIgnoresNil(t *testing.T) {
	ctx := testContext(t)
	mailbox := &fakeMailbox{delivery: AgentDelivery{State: DeliveryDelivered, Target: "acp"}}
	router := NewSessionActionRouter(SessionActionRouterConfig{})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	router.MountMailbox(mailbox)
	router.MountMailbox(nil)

	delivery, err := router.DeliverAgentMessage(ctx, SessionMessage{SessionID: "sess-router", Actor: trustedTestActor, Text: "still here"})
	if err != nil {
		t.Fatalf("DeliverAgentMessage() error = %v", err)
	}
	if delivery.State != DeliveryDelivered || delivery.Target != "acp" {
		t.Fatalf("delivery = %+v, want the mounted mailbox to take the message", delivery)
	}
	seen := mailbox.seen()
	if len(seen) != 1 || seen[0].Text != "still here" {
		t.Fatalf("mailbox received %+v, want the message after the nil mount", seen)
	}
}

// TestSessionActionRouterUnmountMailboxDetaches proves a client can still detach
// the mailbox, after which a message no bot takes is refused instead of lost.
func TestSessionActionRouterUnmountMailboxDetaches(t *testing.T) {
	ctx := testContext(t)
	mailbox := &fakeMailbox{delivery: AgentDelivery{State: DeliveryDelivered, Target: "acp"}}
	router := NewSessionActionRouter(SessionActionRouterConfig{Mailbox: mailbox})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	router.UnmountMailbox()
	delivery, err := router.DeliverAgentMessage(ctx, SessionMessage{SessionID: "sess-router", Actor: trustedTestActor, Text: "after the detach"})
	if err != nil {
		t.Fatalf("DeliverAgentMessage() error = %v", err)
	}
	if delivery.State != DeliverySessionInactive || delivery.Message == "" {
		t.Fatalf("delivery = %+v, want a loud session_inactive", delivery)
	}
	if seen := mailbox.seen(); len(seen) != 0 {
		t.Fatalf("mailbox received %+v, want none after the detach", seen)
	}
}

// TestSessionActionRouterRefusesADeniedMailboxDelivery proves a mailbox that
// refuses a message is reported as denied rather than retried on another agent,
// and that two sessions of one daemon keep their own answers: the mailbox of the
// live session takes its message while the session with no agent is refused.
func TestSessionActionRouterRefusesADeniedMailboxDelivery(t *testing.T) {
	ctx := testContext(t)
	live := &fakeMailbox{delivery: AgentDelivery{State: DeliveryDelivered, Target: "acp"}, sessionID: "sess-live"}
	router := NewSessionActionRouter(SessionActionRouterConfig{Mailbox: live})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	refused, err := router.DeliverAgentMessage(ctx, SessionMessage{SessionID: "sess-live", Actor: trustedTestActor, Text: "taken"})
	if err != nil {
		t.Fatalf("DeliverAgentMessage(live) error = %v", err)
	}
	if refused.State != DeliveryDelivered || refused.Target != "acp" {
		t.Fatalf("delivery(live) = %+v, want delivered by the mailbox", refused)
	}

	other, err := router.DeliverAgentMessage(ctx, SessionMessage{SessionID: "sess-other", Actor: trustedTestActor, Text: "another session"})
	if err != nil {
		t.Fatalf("DeliverAgentMessage(other) error = %v", err)
	}
	if other.State != DeliverySessionInactive || !strings.Contains(other.Message, "sess-other") {
		t.Fatalf("delivery(other) = %+v, want session_inactive naming the session", other)
	}
	if seen := live.seen(); len(seen) != 1 || seen[0].SessionID != "sess-live" {
		t.Fatalf("mailbox received %+v, want the live session message only", seen)
	}

	denied := &fakeMailbox{delivery: AgentDelivery{State: DeliveryDenied, Message: "the agent refused"}}
	closedRouter := NewSessionActionRouter(SessionActionRouterConfig{Mailbox: denied})
	t.Cleanup(func() { _ = closedRouter.Close(context.Background()) })
	delivery, err := closedRouter.DeliverAgentMessage(ctx, SessionMessage{SessionID: "sess-router", Actor: trustedTestActor, Text: "no"})
	if err != nil {
		t.Fatalf("DeliverAgentMessage(denied) error = %v", err)
	}
	if delivery.State != DeliveryDenied {
		t.Fatalf("delivery = %+v, want denied as the mailbox answered", delivery)
	}
}

// TestSessionActionRouterInactiveMailboxWithoutABotIsRefused proves a mailbox
// that answers ErrSessionInactive does not swallow the message and that no agent
// means refused: the session has nothing left to hand the message to.
func TestSessionActionRouterInactiveMailboxWithoutABotIsRefused(t *testing.T) {
	ctx := testContext(t)
	mailbox := &fakeMailbox{err: ErrSessionInactive}
	router := NewSessionActionRouter(SessionActionRouterConfig{Mailbox: mailbox})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	delivery, err := router.DeliverAgentMessage(ctx, SessionMessage{SessionID: "sess-router", Actor: trustedTestActor, Text: "hello"})
	if err != nil {
		t.Fatalf("DeliverAgentMessage() error = %v", err)
	}
	if delivery.State != DeliverySessionInactive {
		t.Fatalf("delivery = %+v, want session_inactive", delivery)
	}
	if delivery.Message == "" {
		t.Fatal("a refused message carries no message; it must not fail silently")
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
// card whose approval id names an escalation card is queued at once, runs the
// existing approval chain on the approval worker, and reports its terminal
// outcome there, with the trusted actor the gateway authenticated as the approver.
func TestSessionActionRouterApprovesEscalationCard(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	bot := env.bot("work")
	card, err := bot.EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() error = %v", err)
	}
	publisher := &recordingGenUIPublisher{}
	audits := &auditLog{}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Publisher:  publisher,
		Audit:      audits.record,
	})
	// The router publishes the terminal resolution of a queued decision the
	// runtime holds; this test drives it without one.
	router.SetActionSettler(unownedActionSettler{})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	event := routerEvent("req-approve", routerApprovalID, routerApproveAct, protocol.UIActionTargetApprovalDecision,
		map[string]string{"note": "ship it"})
	ack, err := router.RouteAction(ctx, event, routerCardArtifact(card, routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("ack = %+v, want queued for the approval worker", ack)
	}
	waitFor(t, testTimeout, func() bool {
		return len(publisher.resolutions()) == 1
	})
	resolved := publisher.resolutions()[0]
	if resolved.Status != protocol.UIActionAckDelivered || resolved.RequestID != "req-approve" {
		t.Fatalf("terminal resolution = %+v, want delivered for the queued decision", resolved)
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
	records := audits.all()
	last := records[len(records)-1]
	if last.Outcome != "approved" || last.Status != protocol.UIActionAckDelivered || last.CardID != card.CardID {
		t.Fatalf("audit record = %+v, want an approved record for %s", last, card.CardID)
	}

	// A second decision on the same card is refused, not applied twice.
	ack, err = router.RouteAction(ctx, routerEvent("req-approve-2", routerApprovalID, routerApproveAct,
		protocol.UIActionTargetApprovalDecision, nil), routerCardArtifact(card, routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction(second) error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDenied {
		t.Fatalf("second ack = %+v, want denied", ack)
	}
	if !strings.Contains(ack.Message, "no longer pending") {
		t.Fatalf("second ack message = %q, want it to say the decision is no longer pending", ack.Message)
	}
}

// TestSessionActionRouterRejectsEscalationCard proves the reject action cancels
// the escalation card through the same chain, on the approval worker.
func TestSessionActionRouterRejectsEscalationCard(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	bot := env.bot("work")
	card, err := bot.EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() error = %v", err)
	}
	publisher := &recordingGenUIPublisher{}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Publisher:  publisher,
	})
	// The router publishes the terminal resolution of a queued decision the
	// runtime holds; this test drives it without one.
	router.SetActionSettler(unownedActionSettler{})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	event := routerEvent("req-reject", routerApprovalID, routerRejectAct, protocol.UIActionTargetApprovalDecision,
		map[string]string{"reason": "the plan is not ready"})
	ack, err := router.RouteAction(ctx, event, routerCardArtifact(card, routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("ack = %+v, want queued for the approval worker", ack)
	}
	waitFor(t, testTimeout, func() bool { return len(publisher.resolutions()) == 1 })
	if resolved := publisher.resolutions()[0]; resolved.Status != protocol.UIActionAckDelivered || resolved.RequestID != "req-reject" {
		t.Fatalf("terminal resolution = %+v, want delivered for the queued decision", resolved)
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

// TestSessionActionRouterRefusesAnApprovalWithNoEscalationCard proves a decision
// on an approval id no escalation card of this boot carries is refused with denied
// and a message that says so, instead of being answered delivered as if something
// had applied it. Nothing is queued, so nothing is published, and the refusal is
// recorded in the audit trail.
func TestSessionActionRouterRefusesAnApprovalWithNoEscalationCard(t *testing.T) {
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
	if ack.Status != protocol.UIActionAckDenied {
		t.Fatalf("ack = %+v, want denied", ack)
	}
	if !strings.Contains(ack.Message, "no longer pending in this daemon") {
		t.Fatalf("ack message = %q, want it to say the approval is no longer pending", ack.Message)
	}
	if len(env.sup.Escalations()) != 0 {
		t.Fatalf("escalation cards = %+v, want none touched", env.sup.Escalations())
	}

	records := audits.all()
	if len(records) != 1 {
		t.Fatalf("audit records = %+v, want one", records)
	}
	record := records[0]
	if record.Outcome != "approval_unknown_card" || record.Status != protocol.UIActionAckDenied ||
		record.Actor != trustedTestActor || record.RequestID != "req-audit" || record.CardID != "apr_no_card" {
		t.Fatalf("audit record = %+v, want a refused approval from the trusted actor", record)
	}
	if record.At.IsZero() {
		t.Fatal("audit record carries no timestamp")
	}
	if len(publisher.kinds()) != 0 {
		t.Fatalf("published events = %+v, want none for a refused decision", publisher.kinds())
	}
}

// TestSessionActionRouterRefusesAnApprovalOfAnotherCard proves the decision is
// bound to the card the artifact names: an artifact whose approval props describe
// another plan than the escalation card of this boot is refused, and the card
// behind the approval id stays pending.
func TestSessionActionRouterRefusesAnApprovalOfAnotherCard(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	bot := env.bot("work")
	card, err := bot.EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() error = %v", err)
	}
	publisher := &recordingGenUIPublisher{}
	audits := &auditLog{}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Publisher:  publisher,
		Audit:      audits.record,
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	// The approval id names the card, but the plan the card describes - and its
	// title - are those of another artifact.
	artifact := routerApprovalArtifact(card.CardID, routerApprovalTitle, "plan_other", routerActions()...)
	event := routerEvent("req-mismatch", routerApprovalID, routerApproveAct, protocol.UIActionTargetApprovalDecision, nil)
	ack, err := router.RouteAction(ctx, event, artifact)
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDenied {
		t.Fatalf("ack = %+v, want denied", ack)
	}
	if !strings.Contains(ack.Message, "the decision was not applied") {
		t.Fatalf("ack message = %q, want it to say the decision was not applied", ack.Message)
	}
	pending, err := env.sup.Escalation(card.CardID)
	if err != nil {
		t.Fatalf("Escalation() error = %v", err)
	}
	if pending.Status != EscalationPending {
		t.Fatalf("card status = %q, want the card left pending", pending.Status)
	}
	records := audits.all()
	if len(records) != 1 || records[0].Outcome != "approval_card_mismatch" {
		t.Fatalf("audit records = %+v, want one card mismatch record", records)
	}
	if len(publisher.kinds()) != 0 {
		t.Fatalf("published events = %+v, want none for a refused decision", publisher.kinds())
	}
}

// TestSessionActionRouterApprovalDecisionDoesNotBlockTheGenUIRuntime proves a
// decision whose escalation chain blocks - here the project lead it wakes never
// finishes its prompt - still answers queued at once and leaves the runtime
// usable: a snapshot answers while the chain is stuck, and the terminal
// resolution is published only when the chain comes back.
func TestSessionActionRouterApprovalDecisionDoesNotBlockTheGenUIRuntime(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	bot := env.bot("work")
	card, err := bot.EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() error = %v", err)
	}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	// The escalation chain wakes the project lead, which polls the work store: a
	// store that never answers holds the chain in flight while every lock of the
	// tree stays free.
	env.work.setGate(func(ctx context.Context) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
	})

	clock := newTestClock()
	publisher := &recordingGenUIPublisher{}
	audits := &auditLog{}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Publisher:  publisher,
		Audit:      audits.record,
		Now:        clock.Now,
	})
	// The worker joins on Close, so the held prompt is released first.
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		_ = router.Close(context.Background())
	})
	rt, err := genui.NewRuntime(genui.NewMemoryStore(),
		genui.WithPublisher(genuiPublisherAdapter{publisher}),
		genui.WithActionRouter(router),
		genui.WithClock(clock.Now),
		genui.WithBootID("boot-approval"))
	if err != nil {
		t.Fatalf("genui.NewRuntime() error = %v", err)
	}
	// The runtime that records the decision as pending is also the settler that
	// receives its terminal outcome, as in the daemon.
	router.SetActionSettler(rt)
	if _, err := rt.Render(ctx, routerCardArtifact(card, routerActions()...)); err != nil {
		t.Fatalf("Render() error = %v", err)
	}

	event := routerEvent("req-blocked-approval", routerApprovalID, routerApproveAct,
		protocol.UIActionTargetApprovalDecision, map[string]string{"note": "ship it"})
	event.Timestamp = clock.Now()
	acks := make(chan protocol.UIActionAck, 1)
	errs := make(chan error, 1)
	go func() {
		ack, err := rt.HandleAction(ctx, trustedTestActor, event)
		if err != nil {
			errs <- err
			return
		}
		acks <- ack
	}()
	select {
	case err := <-errs:
		t.Fatalf("HandleAction() error = %v", err)
	case ack := <-acks:
		if ack.Status != protocol.UIActionAckQueued {
			t.Fatalf("ack = %+v, want queued while the chain blocks", ack)
		}
	case <-time.After(testTimeout):
		t.Fatal("HandleAction waited for the escalation chain")
	}

	// The chain is really in flight: the lead prompt it wakes is held, and the
	// runtime keeps answering its other calls meanwhile.
	select {
	case <-started:
	case <-time.After(testTimeout):
		t.Fatal("the escalation chain never reached the project lead")
	}
	snapshots := make(chan error, 1)
	go func() {
		_, err := rt.Snapshot(ctx, "", "")
		snapshots <- err
	}()
	select {
	case err := <-snapshots:
		if err != nil {
			t.Fatalf("Snapshot() error = %v", err)
		}
	case <-time.After(testTimeout):
		t.Fatal("the runtime was blocked while the escalation chain was stuck")
	}
	if got := publisher.terminals(); len(got) != 0 {
		t.Fatalf("terminal resolutions = %+v, want none before the chain returns", got)
	}

	close(release)
	waitFor(t, testTimeout, func() bool { return len(publisher.terminals()) == 1 })
	terminals := publisher.terminals()
	if resolved := terminals[0]; resolved.Status != protocol.UIActionAckDelivered ||
		resolved.RequestID != "req-blocked-approval" {
		t.Fatalf("terminal resolution = %+v, want delivered for the queued decision", resolved)
	}
	// One decision, two resolutions of the same request: the runtime published
	// the queued status while it held its lock, and the router published the
	// terminal one here.
	resolved := publisher.resolutions()
	if len(resolved) != 2 || resolved[0].Status != protocol.UIActionAckQueued ||
		resolved[1].Status != protocol.UIActionAckDelivered ||
		resolved[0].RequestID != resolved[1].RequestID {
		t.Fatalf("resolutions = %+v, want queued then delivered for one request", resolved)
	}
	records := audits.all()
	last := records[len(records)-1]
	if last.Outcome != "approved" || last.CardID != card.CardID {
		t.Fatalf("audit record = %+v, want an approved record for %s", last, card.CardID)
	}
}

// TestSessionActionRouterDeniesAnApprovalWhenTheQueueIsFull proves the approval
// queue never blocks the caller: a decision that arrives while the worker is busy
// and its queue is full is refused with denied and a message that says so.
func TestSessionActionRouterDeniesAnApprovalWhenTheQueueIsFull(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	env.work.setGate(func(ctx context.Context) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
	})

	first, err := env.bot("work").EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan(first) error = %v", err)
	}
	second, err := env.bot("work").EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan(second) error = %v", err)
	}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor:            func() *Supervisor { return env.sup },
		ApprovalQueueCapacity: 1,
	})
	// A wired settler is what lets a decision be queued at all; this test drives
	// the router without a runtime behind it.
	router.SetActionSettler(unownedActionSettler{})
	// The worker joins on Close, so the held prompt is released first.
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		_ = router.Close(context.Background())
	})

	ack, err := router.RouteAction(ctx, routerEvent("req-q1", routerApprovalID, routerApproveAct,
		protocol.UIActionTargetApprovalDecision, nil), routerCardArtifact(first, routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction(first) error = %v", err)
	}
	if ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("first ack = %+v, want queued", ack)
	}
	select {
	case <-started:
	case <-time.After(testTimeout):
		t.Fatal("the approval worker never started the first decision")
	}

	queued, err := router.RouteAction(ctx, routerEvent("req-q2", routerApprovalID, routerApproveAct,
		protocol.UIActionTargetApprovalDecision, nil), routerCardArtifact(second, routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction(second) error = %v", err)
	}
	if queued.Status != protocol.UIActionAckQueued {
		t.Fatalf("second ack = %+v, want queued into the free slot", queued)
	}

	refused, err := router.RouteAction(ctx, routerEvent("req-q3", routerApprovalID, routerApproveAct,
		protocol.UIActionTargetApprovalDecision, nil), routerCardArtifact(second, routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction(third) error = %v", err)
	}
	if refused.Status != protocol.UIActionAckDenied {
		t.Fatalf("third ack = %+v, want denied while the queue is full", refused)
	}
	if !strings.Contains(refused.Message, "queue is full") {
		t.Fatalf("third ack message = %q, want it to say the approval queue is full", refused.Message)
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
// with no supervision tree refuses the decision with denied and a message that
// says why: nothing can apply an approval there, so answering delivered would
// record an approval that never happened.
func TestSessionActionRouterDeniesAnApprovalWithoutASupervisionTree(t *testing.T) {
	ctx := testContext(t)
	audits := &auditLog{}
	publisher := &recordingGenUIPublisher{}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Publisher: publisher,
		Audit:     audits.record,
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	event := routerEvent("req-no-tree", routerApprovalID, routerApproveAct, protocol.UIActionTargetApprovalDecision, nil)
	ack, err := router.RouteAction(ctx, event, routerArtifact("apr-1", routerActions()...))
	if err != nil {
		t.Fatalf("RouteAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDenied {
		t.Fatalf("ack = %+v, want denied", ack)
	}
	if !strings.Contains(ack.Message, "no longer pending in this daemon") {
		t.Fatalf("ack message = %q, want it to say the approval is no longer pending", ack.Message)
	}
	records := audits.all()
	if len(records) != 1 || records[0].Outcome != "approval_refused" {
		t.Fatalf("audit records = %+v, want one refused approval", records)
	}
	if !strings.Contains(records[0].Detail, "supervision tree") {
		t.Fatalf("audit detail = %q, want it to say there is no supervision tree", records[0].Detail)
	}
	if len(publisher.kinds()) != 0 {
		t.Fatalf("published events = %+v, want none for a refused decision", publisher.kinds())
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
