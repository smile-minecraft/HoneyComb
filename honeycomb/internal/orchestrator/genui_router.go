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
	// DefaultAgentPromptTimeout bounds one asynchronous Bot.Prompt call.
	DefaultAgentPromptTimeout = 2 * time.Minute
	// DefaultApprovalQueueCapacity is the number of approval decisions that may
	// wait for the worker that runs them.
	DefaultApprovalQueueCapacity = 8
	// DefaultApprovalTimeout bounds one asynchronous escalation decision.
	DefaultApprovalTimeout = time.Minute
	// DefaultRouterActor is recorded as the actor when a caller handed the
	// router no actor at all.
	DefaultRouterActor = "genui"
)

// ErrSessionInactive reports that no live agent session accepts a message. An
// AgentMailbox returns it wrapped when its session is gone, and the router falls
// back to the L1 bot of the session instead of dropping the message.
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
	// DeliverySessionInactive reports a message no agent would take: the router
	// holds nothing back, so a message without a consumer is refused loudly
	// instead of being stored as if it were delivered.
	DeliverySessionInactive DeliveryState = "session_inactive"
)

// SessionAttachment is one file of a session message. It names the stored
// file and the type it was detected as; the bytes stay in the store and are
// read by whoever needs them, so a message that waits in a queue or starts over
// in a new agent process keeps its files without copying them around.
type SessionAttachment struct {
	// ID names the stored file.
	ID string
	// Name is the file name stored with the attachment, when it has one.
	Name string
	// MIMEType is the type the daemon detected in its bytes.
	MIMEType string
}

// AgentDelivery is the outcome of handing one message to its agent.
type AgentDelivery struct {
	// State is the delivery outcome.
	State DeliveryState
	// Target names what took the message: "acp" or "bot:<domainId>".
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
	// Attachments are the images the message carries. A message may be images
	// alone, which is why Text can be empty beside them.
	Attachments []SessionAttachment
	// ArtifactID, NodeID, ActionID and RequestID name the GenUI action the
	// message came from. They are empty for session.send.
	ArtifactID string
	NodeID     string
	ActionID   string
	RequestID  string
	// settle is called exactly once for a message a mailbox took, with nil when
	// the session took the message and with the error the turn failed with. It
	// is what lets the router resolve and audit the terminal outcome of a reply
	// answered queued on the mailbox path the way it does on the bot path. Nil
	// for a message no mailbox took.
	settle func(error)
}

// Settle reports the terminal outcome of a message a mailbox outside this
// package took: nil once its agent finished the turn, or the error the turn
// failed with. A mailbox calls it exactly once per message it queued.
func (m SessionMessage) Settle(err error) {
	if m.settle != nil {
		m.settle(err)
	}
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

// agentMailboxBinder is the optional capability of a mounted mailbox that can
// bind a studio session id to the mailbox of a live ACP session. session.send and
// a GenUI agent_reply carry the session id of the session the user is in, while a
// mailbox belongs to the provider session a bot opened; a mailbox that only knows
// ACP session ids would never be reached by a production message. The router
// binds the studio session id the first time a message of that session reaches
// the bot that holds a live ACP session, and the next message goes straight to
// the mailbox.
type agentMailboxBinder interface {
	// BindStudio binds one studio session id to the live mailbox of the bot of
	// one domain and reports the ACP session that mailbox serves. It reports
	// false when the bot holds no live mailbox, which leaves the message on the
	// L1 bot path that opens the ACP session.
	BindStudio(domainID, sessionID string) (string, bool)
}

// AuditRecord is one action the router settled on its own behalf, outside the
// GenUI runtime: the terminal outcome of an approval decision or of an agent
// reply the router queued, a decision it refused, or a client side navigation.
//
// A queued action is published twice on purpose. The runtime publishes
// genui.action.resolved with the queued status while it holds its lock, and this
// router publishes the terminal resolution of the same requestId once the work
// it queued has finished, so a client follows the action from queued to its
// outcome instead of waiting for a single event.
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
	// "approval_refused", "approval_unknown_card", "approval_not_pending",
	// "approval_card_mismatch", "approval_aborted", "approval_<decision>_failed",
	// "approval_queue_full", "approval_router_closed", "agent_reply_queued",
	// "agent_reply_delivered", "agent_reply_error", "agent_reply_denied" or
	// "agent_reply_session_inactive".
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
// optional; the zero configuration refuses every approval (there is no
// supervision tree to apply it to) and answers every agent reply
// session_inactive (there is no agent to take it), and records nothing.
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
	// Publisher receives the terminal genui.action.resolved events of the
	// queued work the router owns. A queued approval decision a runtime settled
	// through ActionSettler is resolved by that runtime instead. Nil publishes
	// nothing.
	Publisher genui.Publisher
	// Audit receives one record per action the router settled outside the
	// runtime. Nil drops the records.
	Audit func(AuditRecord)
	// Now is the clock. Nil uses time.Now.
	Now func() time.Time
	// AgentQueueCapacity bounds the waiting messages of one L1 bot.
	AgentQueueCapacity int
	// ApprovalQueueCapacity bounds the waiting approval decisions.
	ApprovalQueueCapacity int
	// PromptTimeout bounds one asynchronous Bot.Prompt call.
	PromptTimeout time.Duration
	// ApprovalTimeout bounds one asynchronous escalation decision.
	ApprovalTimeout time.Duration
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

// approvalTask is one approval card decision waiting for the worker that runs
// it. It carries the trusted actor and the approval props the runtime validated,
// so the worker never reads a caller supplied value again.
type approvalTask struct {
	// sessionID is the session the artifact of the decision belongs to. The
	// runtime idempotency key is the pair (sessionId, requestId), so the worker
	// names both when it reports the terminal outcome: two sessions may use the
	// same requestId.
	sessionID string
	event     protocol.UIActionEvent
	props     approvalCardProps
	decision  approvalDecisionKind
	actor     string
}

// approvalCardProps are the approval props of one approval node plus the optional
// plan id the card claims to describe. protocol.ApprovalProps leaves the plan out,
// so the router reads that one extra key itself, which is what binds a decision to
// one escalation card.
type approvalCardProps struct {
	protocol.ApprovalProps
	PlanID string `json:"planId,omitempty"`
}

// SessionActionRouter routes GenUI actions and session messages to the agents
// and the approval chain the orchestrator owns. It implements
// genui.ActionRouter, which means RouteAction runs inside the GenUI runtime
// lock: RouteAction never calls back into the runtime, never waits for an agent
// turn and never waits for the escalation chain. Long work - one Bot.Prompt turn
// or one ApproveEscalation / CancelEscalation - is handed to a bounded queue plus
// its own worker goroutine, and the action is answered queued until that worker
// reports the outcome on the event log. A worker reports the terminal outcome of
// a queued approval decision to the runtime through ActionSettler, which runs
// outside the runtime lock.
type SessionActionRouter struct {
	cfg SessionActionRouterConfig

	baseCtx context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup

	mu        sync.Mutex
	mailbox   AgentMailbox
	queues    map[string]*agentQueue
	approvals chan approvalTask
	// approvalWorker reports whether the goroutine that drains the approval
	// queue is already running, so the router keeps no worker for a tree that
	// never sees an approval decision.
	approvalWorker bool
	closed         bool
	// settler is the GenUI runtime a queued approval decision is settled into.
	// It is nil until SetActionSettler wires the runtime, and a router without
	// a settler refuses every approval decision: the runtime would hold the
	// decision as pending with its approvalId locked, and nothing could ever
	// report the outcome that releases it.
	settler ActionSettler
}

// ActionSettler reports the terminal outcome of a queued approval decision back
// to the GenUI runtime that recorded the decision as pending. The router calls
// it from its approval worker, outside the runtime lock: the runtime applies a
// delivered outcome and withdraws every other one, and it publishes the terminal
// resolution itself. It reports whether the runtime held a queued decision for
// the requestId; false leaves the terminal resolution to the caller.
type ActionSettler interface {
	SettleAction(ctx context.Context, outcome genui.ActionOutcome) (bool, error)
}

var (
	_ genui.ActionRouter = (*SessionActionRouter)(nil)
	_ SessionActionHost  = (*SessionActionRouter)(nil)
)

// NewSessionActionRouter builds a router on cfg. The returned router owns the
// goroutines of the bot queues and must be closed with Close.
func NewSessionActionRouter(cfg SessionActionRouterConfig) *SessionActionRouter {
	baseCtx, cancel := context.WithCancel(context.Background())
	capacity := cfg.ApprovalQueueCapacity
	if capacity <= 0 {
		capacity = DefaultApprovalQueueCapacity
	}
	return &SessionActionRouter{
		cfg:       cfg,
		baseCtx:   baseCtx,
		cancel:    cancel,
		mailbox:   cfg.Mailbox,
		queues:    make(map[string]*agentQueue),
		approvals: make(chan approvalTask, capacity),
	}
}

// SetActionSettler wires the GenUI runtime the router reports the terminal
// outcome of a queued approval decision to. The runtime holds the router, so the
// router cannot be given it at construction; it is set once, right after the
// runtime exists, before the first action is routed.
func (r *SessionActionRouter) SetActionSettler(settler ActionSettler) {
	r.mu.Lock()
	r.settler = settler
	r.mu.Unlock()
}

// actionSettler reads the wired runtime.
func (r *SessionActionRouter) actionSettler() ActionSettler {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.settler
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

// routeApprovalDecision answers one approval card decision. It runs inside the
// GenUI runtime lock, so the only work it does there is a read of the card the
// approval id names plus an enqueue: the escalation chain itself
// (ApproveEscalation / CancelEscalation) writes the work store, wakes the
// project lead and touches the transcript, so it runs on the approval worker
// with a deadline and the decision is answered queued until that worker reports
// the outcome on the event log.
//
// A decision is never answered delivered on the strength of the artifact alone.
// When no escalation card of this boot carries the approval id — no supervision
// tree, a card the tree never minted, or a card of a previous boot, whose ids are
// retired because every boot names its cards differently — the decision is
// refused with a message that says so, because the runtime must not record an
// approval nothing applied.
//
// Queued does not mean the approval took effect. The runtime holds the decision
// as pending - the card stays pending and the approvalId is locked against a
// second decision - and the worker reports the terminal outcome back through
// genui.ActionSettler: a delivered outcome writes the decision into the card, and
// a failure (kill switch, shutdown, timeout or a supervisor error) withdraws it so
// the card can be decided again.
func (r *SessionActionRouter) routeApprovalDecision(_ context.Context, event protocol.UIActionEvent, artifact protocol.UIArtifact) (protocol.UIActionAck, error) {
	ack := protocol.UIActionAck{RequestID: event.RequestID}
	props, decision, err := readApprovalDecision(artifact, event)
	if err != nil {
		ack.Status = protocol.UIActionAckDenied
		ack.Message = err.Error()
		return ack, nil
	}
	actor := r.actorOf(event)

	// sup.Escalation is a map read under the supervisor mutex, so it blocks on no
	// I/O and is safe inside the runtime lock. It is also what lets a decision on
	// a card that is gone fail at once instead of queueing work nothing can apply.
	sup := r.supervisor()
	if sup == nil {
		return r.refuseApproval(ack, event, props, actor, "approval_refused",
			fmt.Sprintf("no supervision tree is attached, so approval %q is no longer pending in this daemon", props.ApprovalID)), nil
	}
	card, err := sup.Escalation(props.ApprovalID)
	if err != nil {
		if errors.Is(err, ErrUnknownEscalation) {
			return r.refuseApproval(ack, event, props, actor, "approval_unknown_card",
				fmt.Sprintf("approval %q is no longer pending in this daemon: this boot has no escalation card named that way", props.ApprovalID)), nil
		}
		ack.Status = protocol.UIActionAckError
		ack.Message = err.Error()
		return ack, nil
	}
	if err := approvalCardBinding(card, props); err != nil {
		return r.refuseApproval(ack, event, props, actor, "approval_card_mismatch", err.Error()), nil
	}
	if card.Status != EscalationPending {
		return r.refuseApproval(ack, event, props, actor, "approval_not_pending",
			fmt.Sprintf("escalation card %s is already %s, so the approval decision is no longer pending", card.CardID, card.Status)), nil
	}
	// A queued decision outlives the lock that accepted it and is settled by the
	// worker alone, so a host that never wired the runtime as the settler can
	// never settle it: the runtime would hold the decision as pending with its
	// approvalId locked for good. Refuse the decision instead, with a message an
	// operator can act on, rather than locking the card forever.
	if r.actionSettler() == nil {
		return r.refuseApproval(ack, event, props, actor, "approval_settlement_unwired",
			"approval settlement is not wired: the decision on this approval was not queued because nothing could report its outcome back to the GenUI runtime"), nil
	}
	return r.enqueueApproval(approvalTask{sessionID: artifact.SessionID, event: event, props: props, decision: decision, actor: actor}), nil
}

// refuseApproval answers a decision the escalation chain cannot apply and records
// why, so a decision on an approval that is gone leaves a trail instead of a
// silent yes.
func (r *SessionActionRouter) refuseApproval(ack protocol.UIActionAck, event protocol.UIActionEvent, props approvalCardProps, actor, outcome, detail string) protocol.UIActionAck {
	ack.Status = protocol.UIActionAckDenied
	ack.Message = detail
	r.recordAudit(AuditRecord{
		RequestID:  event.RequestID,
		ArtifactID: event.ArtifactID,
		NodeID:     event.NodeID,
		ActionID:   event.ActionID,
		Target:     event.Target,
		Actor:      actor,
		Outcome:    outcome,
		Status:     ack.Status,
		CardID:     props.ApprovalID,
		Detail:     detail,
	})
	return ack
}

// approvalCardBinding checks that the approval props of the rendered card describe
// the escalation card the approval id names. The runtime reads the props out of
// the artifact while the supervisor reads the card out of its own state, so a
// decision is only applied when both describe the same plan: an artifact edited
// to point at another card cannot decide it.
func approvalCardBinding(card EscalationCard, props approvalCardProps) error {
	title := strings.TrimSpace(props.Title)
	cardTitle := strings.TrimSpace(card.Title)
	if title != "" && cardTitle != "" && title != cardTitle {
		return fmt.Errorf("approval %q names the plan %q while escalation card %s of this boot is %q: the decision was not applied",
			props.ApprovalID, title, card.CardID, cardTitle)
	}
	planID := strings.TrimSpace(props.PlanID)
	cardPlan := strings.TrimSpace(card.PlanID)
	if planID != "" && cardPlan != "" && planID != cardPlan {
		return fmt.Errorf("approval %q names plan %q while escalation card %s describes plan %s: the decision was not applied",
			props.ApprovalID, planID, card.CardID, cardPlan)
	}
	return nil
}

// enqueueApproval hands one approval decision to the approval worker. A full
// queue is refused with denied rather than waited on, because the caller runs
// inside the GenUI runtime lock.
//
// Both refusal paths - a closed router and a full queue - record their refusal
// in the audit trail, like every other refused decision: the worker never sees
// these tasks, so this is the only place the trail can learn of them. The audit
// record is written after r.mu is released.
func (r *SessionActionRouter) enqueueApproval(task approvalTask) protocol.UIActionAck {
	ack := protocol.UIActionAck{RequestID: task.event.RequestID}
	outcome := ""
	r.mu.Lock()
	if r.closed {
		ack.Status = protocol.UIActionAckDenied
		ack.Message = "the session action router is closed"
		outcome = "approval_router_closed"
	} else {
		r.startApprovalWorkerLocked()
		select {
		case r.approvals <- task:
			ack.Status = protocol.UIActionAckQueued
			ack.Message = fmt.Sprintf("the decision on escalation card %s is queued", task.props.ApprovalID)
		default:
			ack.Status = protocol.UIActionAckDenied
			ack.Message = fmt.Sprintf("the approval queue is full (%d waiting); the decision on escalation card %s was not accepted",
				cap(r.approvals), task.props.ApprovalID)
			outcome = "approval_queue_full"
		}
	}
	r.mu.Unlock()
	if outcome != "" {
		r.recordAudit(AuditRecord{
			RequestID:  task.event.RequestID,
			ArtifactID: task.event.ArtifactID,
			NodeID:     task.event.NodeID,
			ActionID:   task.event.ActionID,
			Target:     task.event.Target,
			Actor:      task.actor,
			Outcome:    outcome,
			Status:     ack.Status,
			CardID:     task.props.ApprovalID,
			Detail:     ack.Message,
		})
	}
	return ack
}

// startApprovalWorkerLocked starts the goroutine that drains the approval queue.
// The caller holds r.mu.
func (r *SessionActionRouter) startApprovalWorkerLocked() {
	if r.approvalWorker {
		return
	}
	r.approvalWorker = true
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		for {
			select {
			case <-r.baseCtx.Done():
				for {
					select {
					case task := <-r.approvals:
						r.settleApproval(task, protocol.UIActionAckError, "approval_aborted",
							"the router closed before the approval decision was applied")
					default:
						return
					}
				}
			case task := <-r.approvals:
				r.runApproval(task)
			}
		}
	}()
}

// runApproval applies one queued approval decision on the escalation chain,
// outside the GenUI runtime lock and under a deadline, then reports its terminal
// outcome.
func (r *SessionActionRouter) runApproval(task approvalTask) {
	timeout := r.cfg.ApprovalTimeout
	if timeout <= 0 {
		timeout = DefaultApprovalTimeout
	}
	ctx, cancel := context.WithTimeout(r.baseCtx, timeout)
	defer cancel()

	sup := r.supervisor()
	if sup == nil {
		r.settleApproval(task, protocol.UIActionAckDenied, "approval_refused",
			fmt.Sprintf("no supervision tree is attached any more, so approval %q was not applied", task.props.ApprovalID))
		return
	}
	// The card is read again here: the queue may have waited, so the state the
	// lock saw is not the state the decision applies to.
	card, err := sup.Escalation(task.props.ApprovalID)
	if err != nil {
		status := protocol.UIActionAckError
		outcome := "approval_" + string(task.decision) + "_failed"
		if errors.Is(err, ErrUnknownEscalation) {
			status = protocol.UIActionAckDenied
			outcome = "approval_unknown_card"
		}
		r.settleApproval(task, status, outcome, err.Error())
		return
	}
	if err := approvalCardBinding(card, task.props); err != nil {
		r.settleApproval(task, protocol.UIActionAckDenied, "approval_card_mismatch", err.Error())
		return
	}
	switch task.decision {
	case approvalApprove:
		note := strings.TrimSpace(firstValue(task.event.Values, "text", "note", "comment"))
		if _, err := sup.ApproveEscalation(ctx, task.props.ApprovalID, Approval{Actor: task.actor, Text: note}); err != nil {
			r.settleApprovalTask(task, err)
			return
		}
	case approvalReject:
		reason := strings.TrimSpace(firstValue(task.event.Values, "reason", "note", "comment"))
		if reason == "" {
			reason = "rejected from the approval card"
		}
		if _, err := sup.CancelEscalation(ctx, task.props.ApprovalID, Cancellation{Actor: task.actor, Reason: reason}); err != nil {
			r.settleApprovalTask(task, err)
			return
		}
	default:
		r.settleApproval(task, protocol.UIActionAckDenied, "approval_refused",
			fmt.Sprintf("action %q is not a decision of approval %q", task.event.ActionID, task.props.ApprovalID))
		return
	}
	r.settleApproval(task, protocol.UIActionAckDelivered, approvalOutcome(task.decision),
		fmt.Sprintf("escalation card %s %s", task.props.ApprovalID, approvalOutcome(task.decision)))
}

// settleApprovalTask maps one escalation chain failure onto the terminal outcome
// of the queued decision.
func (r *SessionActionRouter) settleApprovalTask(task approvalTask, err error) {
	status := protocol.UIActionAckError
	switch {
	case errors.Is(err, ErrInvalidTransition), errors.Is(err, ErrKillSwitchEngaged), errors.Is(err, ErrClosed):
		status = protocol.UIActionAckDenied
	}
	r.settleApproval(task, status, "approval_"+string(task.decision)+"_failed", err.Error())
}

// settleApproval reports the terminal outcome of one queued approval decision
// to the GenUI runtime, publishes the terminal genui.action.resolved and records
// the outcome in the audit trail. It runs on the approval worker, outside the
// runtime lock.
//
// A decision the runtime held queued is settled there: a delivered outcome is
// written into the approval card, and a denied or error outcome withdraws the
// queued decision so the card stays pending and can be decided again. The
// runtime publishes the terminal resolution of a decision it held; only a
// decision the runtime knows nothing about is resolved by the router here.
func (r *SessionActionRouter) settleApproval(task approvalTask, status protocol.UIActionAckStatus, outcome, detail string) {
	settled, detail := r.settleQueuedDecision(task, status, detail)
	if !settled {
		r.publishResolved(task.event.RequestID, task.event.ArtifactID, task.event.NodeID, task.event.ActionID, status)
	}
	r.recordAudit(AuditRecord{
		RequestID:  task.event.RequestID,
		ArtifactID: task.event.ArtifactID,
		NodeID:     task.event.NodeID,
		ActionID:   task.event.ActionID,
		Target:     task.event.Target,
		Actor:      task.actor,
		Outcome:    outcome,
		Status:     status,
		CardID:     task.props.ApprovalID,
		Detail:     detail,
	})
}

// settleQueuedDecision hands the terminal outcome of one queued approval
// decision back to the GenUI runtime. The runtime takes its own lock, so this
// must stay on the approval worker: RouteAction runs under the runtime lock and
// must never call back into the runtime.
func (r *SessionActionRouter) settleQueuedDecision(task approvalTask, status protocol.UIActionAckStatus, detail string) (bool, string) {
	settler := r.actionSettler()
	if settler == nil {
		return false, detail
	}
	ctx := context.WithoutCancel(r.baseCtx)
	settled, err := settler.SettleAction(ctx, genui.ActionOutcome{
		SessionID: task.sessionID,
		RequestID: task.event.RequestID,
		Status:    status,
		Message:   detail,
	})
	if err == nil {
		return settled, detail
	}
	if detail == "" {
		return settled, "the runtime could not record the outcome: " + err.Error()
	}
	return settled, detail + "; the runtime could not record the outcome: " + err.Error()
}

// publishResolved publishes the terminal genui.action.resolved of one action the
// router answered queued. The runtime already published the queued status of the
// same requestId while it held its lock, so this event is the second and last one
// a client sees for that request. A queued approval decision the runtime held is
// resolved by the runtime instead, and this method is only reached for the
// queued work the runtime knows nothing about.
func (r *SessionActionRouter) publishResolved(requestID, artifactID, nodeID, actionID string, status protocol.UIActionAckStatus) {
	if r.cfg.Publisher == nil {
		return
	}
	resolved := protocol.UIActionResolved{
		RequestID:  requestID,
		ArtifactID: artifactID,
		NodeID:     nodeID,
		ActionID:   actionID,
		Status:     status,
	}
	_ = r.cfg.Publisher.Publish(context.WithoutCancel(r.baseCtx), protocol.GenUIEventActionResolved, resolved)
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
// the order: the mounted ACP mailbox, then the L1 bot of the session. The router
// holds no message back: a message no agent takes is reported session_inactive
// with a message that says so, because a stored message with no consumer would
// look delivered while nothing ever reads it.
//
// A message a mailbox took is resolved later by that mailbox: the router stamps
// the message with the callback that publishes and audits its terminal outcome,
// so a reply answered queued ends as delivered or error exactly as it does on
// the bot path.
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
		delivery, err := mailbox.Deliver(ctx, msg.settledBy(r))
		switch {
		case err == nil:
			// A mailbox that refused the message is not a success, and the
			// refusal is reported as it came: the router never retries a
			// refused message on another agent behind the caller's back.
			return normalizeMailboxDelivery(delivery), nil
		case errors.Is(err, ErrSessionInactive):
			// The mailbox has no live session for this message; the L1 bot of
			// the session is the next stop.
		default:
			return AgentDelivery{}, err
		}
	}

	if bot, ok := r.resolveAgent(msg.SessionID, msg.ProjectID); ok {
		// The bot may already hold a live ACP session of its own, which is the
		// session the message belongs to: bind the studio session id to that
		// session's mailbox and hand the message to the mailbox. Without a live
		// mailbox the message stays on the bot path, which is the path that
		// opens the ACP session in the first place.
		if delivery, bound := r.deliverToSessionMailbox(ctx, mailbox, bot, msg); bound {
			return delivery, nil
		}
		return r.enqueueForBot(bot, msg), nil
	}
	return AgentDelivery{
		State:   DeliverySessionInactive,
		Message: fmt.Sprintf("no agent is attached to session %q, so the message was not accepted", msg.SessionID),
	}, nil
}

// settledBy stamps one session message with the callback the mailbox calls once
// it finished the turn, so the router resolves and audits the outcome of every
// message a mailbox took.
func (m SessionMessage) settledBy(r *SessionActionRouter) SessionMessage {
	m.settle = func(err error) { r.settleMailboxMessage(m, err) }
	return m
}

// deliverToSessionMailbox binds the session id of one message to the mailbox of
// the bot that took it and hands the message straight to that mailbox. It
// reports false when the mounted mailbox cannot bind sessions, when the bot
// holds no live ACP session, or when that session went away between the bind and
// the delivery: the message then stays on the L1 bot path.
func (r *SessionActionRouter) deliverToSessionMailbox(ctx context.Context, mounted AgentMailbox, bot *Bot, msg SessionMessage) (AgentDelivery, bool) {
	if mounted == nil || bot == nil {
		return AgentDelivery{}, false
	}
	binder, ok := mounted.(agentMailboxBinder)
	if !ok {
		return AgentDelivery{}, false
	}
	if _, bound := binder.BindStudio(bot.DomainID(), msg.SessionID); !bound {
		return AgentDelivery{}, false
	}
	delivery, err := mounted.Deliver(ctx, msg.settledBy(r))
	if err != nil {
		return AgentDelivery{}, false
	}
	return normalizeMailboxDelivery(delivery), true
}

// normalizeMailboxDelivery fills the defaults a mounted mailbox may leave out. A
// delivery that did not name a target is the ACP session the mailbox serves.
func normalizeMailboxDelivery(delivery AgentDelivery) AgentDelivery {
	if delivery.State == "" {
		delivery.State = DeliveryDelivered
	}
	if delivery.Target == "" {
		delivery.Target = "acp"
	}
	return delivery
}

// settleMailboxMessage publishes and audits the terminal outcome of one message
// a mailbox took. It mirrors what runPrompt publishes for a bot turn, so a reply
// to an ACP session resolves on the event log and in the audit the same way as a
// reply to a bot.
func (r *SessionActionRouter) settleMailboxMessage(msg SessionMessage, err error) {
	if err != nil {
		r.finishQueued(msg, protocol.UIActionAckError, "")
		r.recordAudit(AuditRecord{
			RequestID:  msg.RequestID,
			ArtifactID: msg.ArtifactID,
			NodeID:     msg.NodeID,
			ActionID:   msg.ActionID,
			Target:     protocol.UIActionTargetAgentReply,
			Actor:      msg.Actor,
			Outcome:    "agent_reply_error",
			Status:     protocol.UIActionAckError,
			Detail:     "the ACP session did not take the message: " + err.Error(),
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
		Detail:     "the ACP session took the message",
	})
}

// MountMailbox attaches the ACP session mailbox of the live session. A nil
// mailbox is ignored instead of clearing the mounted one: detaching is
// UnmountMailbox, so a caller that failed to open a session cannot silently drop
// the mailbox the router hands messages to.
func (r *SessionActionRouter) MountMailbox(mb AgentMailbox) {
	if mb == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.mailbox = mb
}

// UnmountMailbox detaches the ACP mailbox, for example when its session ends.
func (r *SessionActionRouter) UnmountMailbox() {
	r.mu.Lock()
	r.mailbox = nil
	r.mu.Unlock()
}

// Mailbox reports the ACP mailbox the router hands session messages to, nil
// when none is mounted. It reports what is mounted at the moment of the call,
// so a host can tell a router that mounts the session mailbox registry of its
// supervision tree from one that leaves every message on the L1 bot path.
func (r *SessionActionRouter) Mailbox() AgentMailbox {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.mailbox
}

// enqueueForBot hands one message to the bounded mailbox of one bot. A full
// mailbox is refused with denied rather than waited on, because the caller runs
// inside the GenUI runtime lock.
func (r *SessionActionRouter) enqueueForBot(bot *Bot, msg SessionMessage) AgentDelivery {
	domainID := bot.DomainID()
	target := "bot:" + domainID
	if msg.Text == "" && len(msg.Attachments) > 0 {
		// A chat channel carries text only, so an image without text would
		// reach the agent as an empty prompt.
		return AgentDelivery{State: DeliveryDenied, Target: target, Message: "the chat channel of this session can not carry an image on its own"}
	}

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

// finishQueued publishes the terminal genui.action.resolved of a reply that was
// answered queued. Only replies that came from a GenUI action carry the fields
// the event needs, so a session.send message publishes nothing.
func (r *SessionActionRouter) finishQueued(msg SessionMessage, status protocol.UIActionAckStatus, _ string) {
	if !msg.fromAction() {
		return
	}
	r.publishResolved(msg.RequestID, msg.ArtifactID, msg.NodeID, msg.ActionID, status)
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
// ambiguous: the resolver refuses to guess and reports no agent, which has the
// router answer session_inactive instead of misdelivering the message.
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

// supervisor reports the supervision tree the router routes approvals to. The
// accessor is called inside the GenUI runtime lock, so a config must hand back a
// tree it already holds and never wait for one to open.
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
func readApprovalDecision(artifact protocol.UIArtifact, event protocol.UIActionEvent) (approvalCardProps, approvalDecisionKind, error) {
	node, ok := protocol.FindUINode(&artifact.Tree, event.NodeID)
	if !ok {
		return approvalCardProps{}, "", fmt.Errorf("node %q is not part of artifact %q", event.NodeID, artifact.ID)
	}
	if node.Type != protocol.UINodeApproval {
		return approvalCardProps{}, "", fmt.Errorf("node %q is a %s node, not an approval card", event.NodeID, node.Type)
	}
	if len(node.Props) == 0 {
		return approvalCardProps{}, "", fmt.Errorf("approval node %q carries no props", event.NodeID)
	}
	var props approvalCardProps
	if err := json.Unmarshal(node.Props, &props); err != nil {
		return approvalCardProps{}, "", fmt.Errorf("approval node %q props: %w", event.NodeID, err)
	}
	if strings.TrimSpace(props.ApprovalID) == "" {
		return approvalCardProps{}, "", fmt.Errorf("approval node %q names no approval id", event.NodeID)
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
