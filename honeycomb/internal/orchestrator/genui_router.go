package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/genui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Defaults of the router's bounded queues. A mailbox is bounded on purpose:
// the router is called from inside the GenUI runtime lock and must answer
// promptly, so it can never wait for room.
const (
	// DefaultAgentQueueCapacity is the number of messages one L1 bot may have
	// waiting for its prompt turn.
	DefaultAgentQueueCapacity = 32
	// DefaultPendingCapacity is the number of messages the router holds for
	// sessions no agent is attached to.
	DefaultPendingCapacity = 16
	// DefaultAgentPromptTimeout bounds one asynchronous Bot.Prompt call.
	DefaultAgentPromptTimeout = 2 * time.Minute
	// DefaultRouterActor is recorded as the actor when a caller handed the
	// router no actor at all.
	DefaultRouterActor = "genui"
)

// ErrSessionInactive reports that no live agent session accepts a message. An
// AgentMailbox returns it wrapped when its session is gone, and the router
// falls back to a bot or to its pending inbox instead of dropping the message.
var ErrSessionInactive = errors.New("orchestrator: the agent session is not active")

// DeliveryState reports where one session message ended up.
type DeliveryState string

const (
	// DeliveryDelivered reports a message the agent applied immediately.
	DeliveryDelivered DeliveryState = "delivered"
	// DeliveryQueued reports a message a bounded mailbox accepted for later.
	DeliveryQueued DeliveryState = "queued"
	// DeliveryDenied reports a message the router refused, for example because
	// the agent mailbox was full or the card was already decided.
	DeliveryDenied DeliveryState = "denied"
	// DeliverySessionInactive reports a message with no agent to take it and no
	// room left in the pending inbox.
	DeliverySessionInactive DeliveryState = "session_inactive"
)

// AgentDelivery is the outcome of handing one message to its agent.
type AgentDelivery struct {
	// State is the delivery outcome.
	State DeliveryState
	// Target names what took the message: "acp", "bot:<domainId>" or "pending".
	Target string
	// Message is the human readable explanation attached to the ack.
	Message string
}

// SessionMessage is one message addressed to an agent session. It is the one
// shape both session.send and a GenUI agent_reply action travel in, so both
// reach the agent through the same path.
type SessionMessage struct {
	// SessionID is the session the message belongs to.
	SessionID string
	// ProjectID narrows the agent lookup to one project.
	ProjectID string
	// Actor is the trusted actor that produced the message.
	Actor string
	// Text is the message body handed to the agent.
	Text string
	// ArtifactID, NodeID, ActionID and RequestID name the GenUI action the
	// message came from. They are empty for session.send.
	ArtifactID string
	NodeID     string
	ActionID   string
	RequestID  string
}

// fromAction reports whether the message came from a GenUI action, which is
// what decides whether the router publishes a terminal genui.action.resolved.
func (m SessionMessage) fromAction() bool {
	return m.RequestID != "" && m.ArtifactID != "" && m.NodeID != "" && m.ActionID != ""
}

// AgentMailbox is the mountable delivery point of one interactive agent session
// — the ACP session mailbox. The router never runs an ACP turn itself: a host
// mounts a mailbox and the router only hands messages to it.
//
// Deliver must return promptly: queue the message in the mailbox of the session
// and answer DeliveryQueued, answer DeliveryDelivered when the message was
// applied at once, or return an error wrapping ErrSessionInactive when the
// session is gone. The router calls Deliver from inside the GenUI runtime lock,
// so a blocking Deliver would stall the whole runtime.
type AgentMailbox interface {
	Deliver(ctx context.Context, msg SessionMessage) (AgentDelivery, error)
}

// AuditRecord is one action the router settled on its own behalf, outside the
// GenUI runtime — an approval decision with no escalation card behind it, a
// client side navigation, or the terminal outcome of an asynchronously
// delivered reply. The runtime publishes its own genui.action.resolved event,
// so the router never publishes a second one for the same request.
type AuditRecord struct {
	// RequestID, ArtifactID, NodeID and ActionID identify the dispatched action.
	RequestID  string
	ArtifactID string
	NodeID     string
	ActionID   string
	// Target is the action target the runtime routed.
	Target protocol.UIActionTarget
	// Actor is the trusted actor that dispatched the action.
	Actor string
	// Outcome names what the router did: "approved", "rejected", "navigate",
	// "audited_approval", "agent_reply_queued", "agent_reply_delivered",
	// "agent_reply_error" or "agent_reply_aborted".
	Outcome string
	// Status is the ack status the router answered with.
	Status protocol.UIActionAckStatus
	// CardID is the escalation card the decision applied to, when there was one.
	CardID string
	// Detail is the human readable explanation.
	Detail string
	// At is the clock instant the record was made.
	At time.Time
}

// SessionActionRouterConfig wires one SessionActionRouter. Every field is
// optional; the zero configuration routes approvals and agent replies to the
// pending inbox and records nothing.
type SessionActionRouterConfig struct {
	// Supervisor reports the supervision tree the escalation chain lives in. It
	// is a function because the router is built before the runtime that owns the
	// tree opens, and it must never block.
	Supervisor func() *Supervisor
	// ResolveAgent picks the L1 bot that owns one session. Nil applies
	// DefaultAgentResolver on the current supervisor.
	ResolveAgent func(sessionID, projectID string) (*Bot, bool)
	// Mailbox is the ACP session mailbox to start with. Nil leaves the router
	// without one until MountMailbox is called.
	Mailbox AgentMailbox
	// Publisher receives the terminal genui.action.resolved events of replies
	// the router queued. Nil publishes nothing.
	Publisher genui.Publisher
	// Audit receives one record per action the router settled outside the
	// runtime. Nil drops the records.
	Audit func(AuditRecord)
	// Now is the clock. Nil uses time.Now.
	Now func() time.Time
	// AgentQueueCapacity bounds the waiting messages of one L1 bot.
	AgentQueueCapacity int
	// PendingCapacity bounds the pending inbox.
	PendingCapacity int
	// PromptTimeout bounds one asynchronous Bot.Prompt call.
	PromptTimeout time.Duration
}

// SessionActionHost is the unified entry point the host routes both GenUI
// actions and Studio session messages through.
type SessionActionHost interface {
	genui.ActionRouter
	DeliverAgentMessage(ctx context.Context, msg SessionMessage) (AgentDelivery, error)
}

// agentQueue is the bounded mailbox of one L1 bot plus the worker that drains
// it. Bot.Prompt is a synchronous call that can run for minutes, so the router
// never calls it in the caller's goroutine.
type agentQueue struct {
	domainID string
	messages chan SessionMessage
}

// SessionActionRouter routes GenUI actions and session messages to the agents
// and the approval chain the orchestrator owns. It implements
// genui.ActionRouter, which means RouteAction runs inside the GenUI runtime
// lock: the router never calls back into the runtime and never waits for an
// agent turn. Long work is handed to a bounded mailbox plus its own goroutine,
// and the action is answered queued until that goroutine reports the outcome.
type SessionActionRouter struct {
	cfg SessionActionRouterConfig

	baseCtx context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup

	mu      sync.Mutex
	mailbox AgentMailbox
	pending []SessionMessage
	queues  map[string]*agentQueue
	closed  bool
}

var (
	_ genui.ActionRouter = (*SessionActionRouter)(nil)
	_ SessionActionHost  = (*SessionActionRouter)(nil)
)

// NewSessionActionRouter builds a router on cfg. The returned router owns the
// goroutines of the bot queues and must be closed with Close.
func NewSessionActionRouter(cfg SessionActionRouterConfig) *SessionActionRouter {
	baseCtx, cancel := context.WithCancel(context.Background())
	return &SessionActionRouter{
		cfg:     cfg,
		baseCtx: baseCtx,
		cancel:  cancel,
		mailbox: cfg.Mailbox,
		queues:  make(map[string]*agentQueue),
	}
}

// --- genui.ActionRouter ---

// RouteAction resolves one dispatched UI action. It returns promptly and never
// calls into the GenUI runtime.
func (r *SessionActionRouter) RouteAction(ctx context.Context, event protocol.UIActionEvent, artifact protocol.UIArtifact) (protocol.UIActionAck, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ack := protocol.UIActionAck{RequestID: event.RequestID}
	switch event.Target {
	case protocol.UIActionTargetAgentReply:
		return r.routeAgentReply(ctx, event, artifact)
	case protocol.UIActionTargetApprovalDecision:
		return r.routeApprovalDecision(ctx, event, artifact)
	case protocol.UIActionTargetUINavigate:
		return r.routeNavigate(event, artifact), nil
	default:
		ack.Status = protocol.UIActionAckDenied
		ack.Message = fmt.Sprintf("action target %q is not routed by the host", event.Target)
		return ack, nil
	}
}

// routeAgentReply hands the reply to the agent that owns the session.
func (r *SessionActionRouter) routeAgentReply(ctx context.Context, event protocol.UIActionEvent, artifact protocol.UIArtifact) (protocol.UIActionAck, error) {
	msg := SessionMessage{
		SessionID:  artifact.SessionID,
		ProjectID:  artifact.ProjectID,
		Actor:      r.actorOf(event),
		Text:       agentReplyText(event, artifact),
		ArtifactID: artifact.ID,
		NodeID:     event.NodeID,
		ActionID:   event.ActionID,
		RequestID:  event.RequestID,
	}
	delivery, err := r.DeliverAgentMessage(ctx, msg)
	if err != nil {
		return protocol.UIActionAck{}, err
	}
	ack := protocol.UIActionAck{
		RequestID: event.RequestID,
		Status:    ackStatusOf(delivery.State),
		Message:   delivery.Message,
	}
	r.recordAudit(AuditRecord{
		RequestID:  event.RequestID,
		ArtifactID: artifact.ID,
		NodeID:     event.NodeID,
		ActionID:   event.ActionID,
		Target:     event.Target,
		Actor:      msg.Actor,
		Outcome:    "agent_reply_" + string(delivery.State),
		Status:     ack.Status,
		Detail:     delivery.Detail(),
	})
	return ack, nil
}

// routeApprovalDecision applies one approval card decision. When the approval
// id names an escalation card the decision goes through the existing approval
// chain (ApproveEscalation / CancelEscalation); otherwise the decision is
// recorded as an audit record and answered delivered, so a UI card that is not
// backed by an escalation card still resolves.
func (r *SessionActionRouter) routeApprovalDecision(ctx context.Context, event protocol.UIActionEvent, artifact protocol.UIArtifact) (protocol.UIActionAck, error) {
	ack := protocol.UIActionAck{RequestID: event.RequestID}
	props, decision, err := readApprovalDecision(artifact, event)
	if err != nil {
		ack.Status = protocol.UIActionAckDenied
		ack.Message = err.Error()
		return ack, nil
	}
	actor := r.actorOf(event)

	sup := r.supervisor()
	if sup == nil {
		return r.auditApprovalDecision(ack, event, artifact, props, decision, actor,
			"no supervision tree is attached; the approval decision was only audited"), nil
	}
	if _, err := sup.Escalation(props.ApprovalID); err != nil {
		if errors.Is(err, ErrUnknownEscalation) {
			return r.auditApprovalDecision(ack, event, artifact, props, decision, actor,
				fmt.Sprintf("approval %q has no escalation card; the decision was only audited", props.ApprovalID)), nil
		}
		ack.Status = protocol.UIActionAckError
		ack.Message = err.Error()
		return ack, nil
	}

	switch decision {
	case approvalApprove:
		note := strings.TrimSpace(firstValue(event.Values, "text", "note", "comment"))
		if _, err := sup.ApproveEscalation(ctx, props.ApprovalID, Approval{Actor: actor, Text: note}); err != nil {
			return r.approvalFailure(ack, err, event, artifact, props, actor, decision), nil
		}
	case approvalReject:
		reason := strings.TrimSpace(firstValue(event.Values, "reason", "note", "comment"))
		if reason == "" {
			reason = "rejected from the approval card"
		}
		if _, err := sup.CancelEscalation(ctx, props.ApprovalID, Cancellation{Actor: actor, Reason: reason}); err != nil {
			return r.approvalFailure(ack, err, event, artifact, props, actor, decision), nil
		}
	default:
		ack.Status = protocol.UIActionAckDenied
		ack.Message = fmt.Sprintf("action %q is not a decision of approval %q", event.ActionID, props.ApprovalID)
		return ack, nil
	}

	ack.Status = protocol.UIActionAckDelivered
	ack.Message = fmt.Sprintf("escalation card %s %s", props.ApprovalID, approvalOutcome(decision))
	r.recordAudit(AuditRecord{
		RequestID:  event.RequestID,
		ArtifactID: artifact.ID,
		NodeID:     event.NodeID,
		ActionID:   event.ActionID,
		Target:     event.Target,
		Actor:      actor,
		Outcome:    approvalOutcome(decision),
		Status:     ack.Status,
		CardID:     props.ApprovalID,
		Detail:     ack.Message,
	})
	return ack, nil
}

// approvalFailure maps one escalation chain failure onto an ack.
func (r *SessionActionRouter) approvalFailure(ack protocol.UIActionAck, err error, event protocol.UIActionEvent, artifact protocol.UIArtifact, props protocol.ApprovalProps, actor string, decision approvalDecisionKind) protocol.UIActionAck {
	status := protocol.UIActionAckError
	switch {
	case errors.Is(err, ErrInvalidTransition), errors.Is(err, ErrKillSwitchEngaged), errors.Is(err, ErrClosed):
		status = protocol.UIActionAckDenied
	}
	ack.Status = status
	ack.Message = err.Error()
	r.recordAudit(AuditRecord{
		RequestID:  event.RequestID,
		ArtifactID: artifact.ID,
		NodeID:     event.NodeID,
		ActionID:   event.ActionID,
		Target:     event.Target,
		Actor:      actor,
		Outcome:    "approval_" + string(decision) + "_failed",
		Status:     status,
		CardID:     props.ApprovalID,
		Detail:     err.Error(),
	})
	return ack
}

// auditApprovalDecision records a decision no escalation card answered.
func (r *SessionActionRouter) auditApprovalDecision(ack protocol.UIActionAck, event protocol.UIActionEvent, artifact protocol.UIArtifact, props protocol.ApprovalProps, decision approvalDecisionKind, actor, detail string) protocol.UIActionAck {
	ack.Status = protocol.UIActionAckDelivered
	ack.Message = detail
	r.recordAudit(AuditRecord{
		RequestID:  event.RequestID,
		ArtifactID: artifact.ID,
		NodeID:     event.NodeID,
		ActionID:   event.ActionID,
		Target:     event.Target,
		Actor:      actor,
		Outcome:    "audited_approval_" + string(decision),
		Status:     ack.Status,
		Detail:     detail,
	})
	return ack
}

// routeNavigate records a client side navigation. The host moves no UI itself:
// the surface is already on screen, so the router records the click and answers
// delivered.
func (r *SessionActionRouter) routeNavigate(event protocol.UIActionEvent, artifact protocol.UIArtifact) protocol.UIActionAck {
	actor := r.actorOf(event)
	ack := protocol.UIActionAck{
		RequestID: event.RequestID,
		Status:    protocol.UIActionAckDelivered,
		Message:   "navigation stays on the client",
	}
	r.recordAudit(AuditRecord{
		RequestID:  event.RequestID,
		ArtifactID: artifact.ID,
		NodeID:     event.NodeID,
		ActionID:   event.ActionID,
		Target:     event.Target,
		Actor:      actor,
		Outcome:    "navigate",
		Status:     ack.Status,
		Detail:     ack.Message,
	})
	return ack
}

// --- message delivery ---

// DeliverAgentMessage hands one session message to the agent that owns it, in
// the order: the mounted ACP mailbox, then the L1 bot of the session, then the
// bounded pending inbox. A message is never dropped silently: a refused message
// is reported as denied or session_inactive and an empty inbox is reported as
// queued.
func (r *SessionActionRouter) DeliverAgentMessage(ctx context.Context, msg SessionMessage) (AgentDelivery, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	closed := r.closed
	mailbox := r.mailbox
	r.mu.Unlock()
	if closed {
		return AgentDelivery{State: DeliveryDenied, Message: "the session action router is closed"}, nil
	}

	if mailbox != nil {
		delivery, err := mailbox.Deliver(ctx, msg)
		switch {
		case err == nil:
			if delivery.State == "" {
				delivery.State = DeliveryDelivered
			}
			if delivery.Target == "" {
				delivery.Target = "acp"
			}
			return delivery, nil
		case errors.Is(err, ErrSessionInactive):
			// The mailbox has no live session for this message; a bot or the
			// pending inbox is the next stop.
		default:
			return AgentDelivery{}, err
		}
	}

	if bot, ok := r.resolveAgent(msg.SessionID, msg.ProjectID); ok {
		return r.enqueueForBot(bot, msg), nil
	}
	return r.addPending(msg), nil
}

// MountMailbox attaches the ACP session mailbox of the live session and replays
// the pending inbox into it, oldest message first. It reports how many pending
// messages the mailbox took; the ones it refused stay pending.
func (r *SessionActionRouter) MountMailbox(ctx context.Context, mb AgentMailbox) int {
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return 0
	}
	r.mailbox = mb
	pending := r.pending
	r.pending = nil
	r.mu.Unlock()
	if mb == nil || len(pending) == 0 {
		return 0
	}

	drained := 0
	remaining := make([]SessionMessage, 0, len(pending))
	for i, msg := range pending {
		if _, err := mb.Deliver(ctx, msg); err != nil {
			remaining = append(remaining, pending[i:]...)
			break
		}
		drained++
	}
	if len(remaining) > 0 {
		r.mu.Lock()
		r.pending = append(remaining, r.pending...)
		r.mu.Unlock()
	}
	return drained
}

// UnmountMailbox detaches the ACP mailbox, for example when its session ends.
func (r *SessionActionRouter) UnmountMailbox() {
	r.mu.Lock()
	r.mailbox = nil
	r.mu.Unlock()
}

// Pending reports how many messages wait in the pending inbox.
func (r *SessionActionRouter) Pending() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.pending)
}

// PendingMessages reports a copy of the pending inbox, oldest first.
func (r *SessionActionRouter) PendingMessages() []SessionMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]SessionMessage(nil), r.pending...)
}

// enqueueForBot hands one message to the bounded mailbox of one bot. A full
// mailbox is refused with denied rather than waited on, because the caller runs
// inside the GenUI runtime lock.
func (r *SessionActionRouter) enqueueForBot(bot *Bot, msg SessionMessage) AgentDelivery {
	domainID := bot.DomainID()
	target := "bot:" + domainID

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return AgentDelivery{State: DeliveryDenied, Target: target, Message: "the session action router is closed"}
	}
	queue, ok := r.queues[domainID]
	if !ok {
		capacity := r.cfg.AgentQueueCapacity
		if capacity <= 0 {
			capacity = DefaultAgentQueueCapacity
		}
		queue = &agentQueue{domainID: domainID, messages: make(chan SessionMessage, capacity)}
		r.queues[domainID] = queue
		r.startWorkerLocked(queue, bot)
	}
	select {
	case queue.messages <- msg:
		return AgentDelivery{
			State:   DeliveryQueued,
			Target:  target,
			Message: fmt.Sprintf("queued for the %s bot", domainID),
		}
	default:
		return AgentDelivery{
			State:  DeliveryDenied,
			Target: target,
			Message: fmt.Sprintf("the %s bot mailbox is full (%d waiting); the message was not accepted",
				domainID, cap(queue.messages)),
		}
	}
}

// startWorkerLocked starts the goroutine that drains one bot mailbox. The
// caller holds r.mu.
func (r *SessionActionRouter) startWorkerLocked(queue *agentQueue, bot *Bot) {
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		for {
			select {
			case <-r.baseCtx.Done():
				for {
					select {
					case msg := <-queue.messages:
						r.finishQueued(msg, protocol.UIActionAckError, "the router closed before the message was delivered")
					default:
						return
					}
				}
			case msg := <-queue.messages:
				r.runPrompt(queue, bot, msg)
			}
		}
	}()
}

// runPrompt runs the synchronous Bot.Prompt turn of one queued message and
// reports its terminal outcome.
func (r *SessionActionRouter) runPrompt(queue *agentQueue, bot *Bot, msg SessionMessage) {
	timeout := r.cfg.PromptTimeout
	if timeout <= 0 {
		timeout = DefaultAgentPromptTimeout
	}
	ctx, cancel := context.WithTimeout(r.baseCtx, timeout)
	defer cancel()
	if _, err := bot.Prompt(ctx, msg.Text); err != nil {
		r.finishQueued(msg, protocol.UIActionAckError, "the bot did not accept the message: "+err.Error())
		r.recordAudit(AuditRecord{
			RequestID:  msg.RequestID,
			ArtifactID: msg.ArtifactID,
			NodeID:     msg.NodeID,
			ActionID:   msg.ActionID,
			Target:     protocol.UIActionTargetAgentReply,
			Actor:      msg.Actor,
			Outcome:    "agent_reply_error",
			Status:     protocol.UIActionAckError,
			Detail:     "the " + queue.domainID + " bot did not accept the message: " + err.Error(),
		})
		return
	}
	r.finishQueued(msg, protocol.UIActionAckDelivered, "")
	r.recordAudit(AuditRecord{
		RequestID:  msg.RequestID,
		ArtifactID: msg.ArtifactID,
		NodeID:     msg.NodeID,
		ActionID:   msg.ActionID,
		Target:     protocol.UIActionTargetAgentReply,
		Actor:      msg.Actor,
		Outcome:    "agent_reply_delivered",
		Status:     protocol.UIActionAckDelivered,
		Detail:     "the " + queue.domainID + " bot took the message",
	})
}

// finishQueued publishes the terminal genui.action.resolved of a message that
// was answered queued. Only replies that came from a GenUI action carry the
// fields the event needs, so a session.send message publishes nothing.
func (r *SessionActionRouter) finishQueued(msg SessionMessage, status protocol.UIActionAckStatus, _ string) {
	if r.cfg.Publisher == nil || !msg.fromAction() {
		return
	}
	resolved := protocol.UIActionResolved{
		RequestID:  msg.RequestID,
		ArtifactID: msg.ArtifactID,
		NodeID:     msg.NodeID,
		ActionID:   msg.ActionID,
		Status:     status,
	}
	_ = r.cfg.Publisher.Publish(context.WithoutCancel(r.baseCtx), protocol.GenUIEventActionResolved, resolved)
}

// addPending stores a message no agent is attached to in the bounded pending
// inbox. The inbox is drained into the mailbox of the next mounted session.
func (r *SessionActionRouter) addPending(msg SessionMessage) AgentDelivery {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return AgentDelivery{State: DeliveryDenied, Message: "the session action router is closed"}
	}
	capacity := r.cfg.PendingCapacity
	if capacity <= 0 {
		capacity = DefaultPendingCapacity
	}
	if len(r.pending) >= capacity {
		return AgentDelivery{
			State: DeliverySessionInactive,
			Message: fmt.Sprintf("no agent is attached to session %q and the pending inbox is full (%d); the message was not accepted",
				msg.SessionID, capacity),
		}
	}
	r.pending = append(r.pending, msg)
	return AgentDelivery{
		State:   DeliveryQueued,
		Target:  "pending",
		Message: fmt.Sprintf("no agent is attached to session %q; the message waits in the pending inbox", msg.SessionID),
	}
}

// resolveAgent picks the L1 bot that owns one session.
func (r *SessionActionRouter) resolveAgent(sessionID, projectID string) (*Bot, bool) {
	if r.cfg.ResolveAgent != nil {
		return r.cfg.ResolveAgent(sessionID, projectID)
	}
	return DefaultAgentResolver(r.supervisor())(sessionID, projectID)
}

// DefaultAgentResolver maps sessions onto the L1 bots of one supervision tree.
// A tree that serves exactly one bot owns every session, so the router takes it.
// With no bot, or with several bots and no configured resolver, the mapping is
// ambiguous: the resolver refuses to guess and reports no agent, which leaves
// the message in the pending inbox instead of misdelivering it.
func DefaultAgentResolver(sup *Supervisor) func(sessionID, projectID string) (*Bot, bool) {
	return func(_, _ string) (*Bot, bool) {
		if sup == nil {
			return nil, false
		}
		domains := sup.Bots()
		if len(domains) != 1 {
			return nil, false
		}
		bot, err := sup.Bot(domains[0])
		if err != nil {
			return nil, false
		}
		return bot, true
	}
}

// supervisor reports the supervision tree the router routes approvals to.
func (r *SessionActionRouter) supervisor() *Supervisor {
	if r.cfg.Supervisor == nil {
		return nil
	}
	return r.cfg.Supervisor()
}

// Close stops the router: queued bot messages are reported as never delivered
// and later deliveries are refused. It waits for the bot workers until ctx ends.
func (r *SessionActionRouter) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	r.mu.Unlock()

	r.cancel()
	done := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// --- helpers ---

// actorOf reports the trusted actor of one routed action. The runtime overwrites
// the event actor with the identity the gateway authenticated before it routes,
// so event.Actor is the only actor the router records; it never reads an actor
// out of the values the client sent.
func (r *SessionActionRouter) actorOf(event protocol.UIActionEvent) string {
	if actor := strings.TrimSpace(event.Actor); actor != "" {
		return actor
	}
	return DefaultRouterActor
}

// recordAudit hands one record to the configured audit sink.
func (r *SessionActionRouter) recordAudit(record AuditRecord) {
	if r.cfg.Audit == nil {
		return
	}
	if record.At.IsZero() {
		now := time.Now
		if r.cfg.Now != nil {
			now = r.cfg.Now
		}
		record.At = now().UTC()
	}
	r.cfg.Audit(record)
}

// Detail reports the target and message of one delivery as one string.
func (d AgentDelivery) Detail() string {
	if d.Target == "" {
		return d.Message
	}
	if d.Message == "" {
		return d.Target
	}
	return d.Target + ": " + d.Message
}

// ackStatusOf maps one delivery outcome onto the ack status of the action.
func ackStatusOf(state DeliveryState) protocol.UIActionAckStatus {
	switch state {
	case DeliveryDelivered:
		return protocol.UIActionAckDelivered
	case DeliveryQueued:
		return protocol.UIActionAckQueued
	case DeliverySessionInactive:
		return protocol.UIActionAckSessionInactive
	default:
		return protocol.UIActionAckDenied
	}
}

// approvalDecisionKind is the decision one approval node action stands for.
type approvalDecisionKind string

const (
	approvalApprove approvalDecisionKind = "approve"
	approvalReject  approvalDecisionKind = "reject"
)

// approvalOutcome names the escalation transition a decision causes.
func approvalOutcome(decision approvalDecisionKind) string {
	if decision == approvalReject {
		return "rejected"
	}
	return "approved"
}

// readApprovalDecision locates the approval node the event was dispatched on and
// reads which of its two actions the event carries. The tree in the artifact is
// the host side copy of the card, so a decision can never name an approval id
// that the rendered node does not carry.
func readApprovalDecision(artifact protocol.UIArtifact, event protocol.UIActionEvent) (protocol.ApprovalProps, approvalDecisionKind, error) {
	node, ok := protocol.FindUINode(&artifact.Tree, event.NodeID)
	if !ok {
		return protocol.ApprovalProps{}, "", fmt.Errorf("node %q is not part of artifact %q", event.NodeID, artifact.ID)
	}
	if node.Type != protocol.UINodeApproval {
		return protocol.ApprovalProps{}, "", fmt.Errorf("node %q is a %s node, not an approval card", event.NodeID, node.Type)
	}
	if len(node.Props) == 0 {
		return protocol.ApprovalProps{}, "", fmt.Errorf("approval node %q carries no props", event.NodeID)
	}
	var props protocol.ApprovalProps
	if err := json.Unmarshal(node.Props, &props); err != nil {
		return protocol.ApprovalProps{}, "", fmt.Errorf("approval node %q props: %w", event.NodeID, err)
	}
	if strings.TrimSpace(props.ApprovalID) == "" {
		return protocol.ApprovalProps{}, "", fmt.Errorf("approval node %q names no approval id", event.NodeID)
	}
	switch event.ActionID {
	case props.ApproveActionID:
		return props, approvalApprove, nil
	case props.RejectActionID:
		return props, approvalReject, nil
	}
	return props, "", fmt.Errorf("action %q is not bound to approval %q", event.ActionID, props.ApprovalID)
}

// agentReplyText builds the message an agent_reply action sends back to the
// agent. A known text field keeps its exact wording; any other form value is
// appended in key order, so a field with an unexpected name still reaches the
// agent. A button without any value falls back to a sentence naming the action,
// because an empty prompt would otherwise drop the click.
func agentReplyText(event protocol.UIActionEvent, artifact protocol.UIArtifact) string {
	for _, key := range []string{"text", "message", "note", "comment", "reply"} {
		if value := strings.TrimSpace(event.Values[key]); value != "" {
			return appendExtraValues(value, event.Values, key)
		}
	}
	label := event.ActionID
	if action, ok := resolvedAction(artifact, event.ActionID); ok && strings.TrimSpace(action.Label) != "" {
		label = strings.TrimSpace(action.Label)
	}
	headline := fmt.Sprintf("The user chose %q on the %q surface of artifact %s.", label, surfaceName(artifact), artifact.ID)
	return appendExtraValues(headline, event.Values, "")
}

// appendExtraValues appends every value except skip to text in key order.
func appendExtraValues(text string, values map[string]string, skip string) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		if key == skip || strings.TrimSpace(values[key]) == "" {
			continue
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return text
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+strings.TrimSpace(values[key]))
	}
	return text + " (" + strings.Join(parts, "; ") + ")"
}

// surfaceName reports a printable name for the surface of one artifact.
func surfaceName(artifact protocol.UIArtifact) string {
	if strings.TrimSpace(artifact.Title) != "" {
		return strings.TrimSpace(artifact.Title)
	}
	return string(artifact.SurfaceKind)
}

// resolvedAction reports the resolved action of one artifact by id.
func resolvedAction(artifact protocol.UIArtifact, actionID string) (protocol.UIResolvedAction, bool) {
	for _, action := range artifact.ResolvedActions {
		if action.ActionID == actionID {
			return action, true
		}
	}
	return protocol.UIResolvedAction{}, false
}

// firstValue returns the first non-empty value of the named keys.
func firstValue(values map[string]string, keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(values[key]); value != "" {
			return value
		}
	}
	return ""
}
