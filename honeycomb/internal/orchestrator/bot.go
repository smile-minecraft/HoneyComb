package orchestrator

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
)

// BotState is the observable state of one L1 domain bot.
type BotState string

const (
	// BotStateIdle reports a bot that holds its session and sleeps until a message
	// arrives.
	BotStateIdle BotState = "idle"
	// BotStateThinking reports a bot that is inside one model turn.
	BotStateThinking BotState = "thinking"
	// BotStateRestarting reports a bot that is rebuilding its provider session
	// after a disconnect.
	BotStateRestarting BotState = "restarting"
	// BotStateDegraded reports a bot whose session could not be rebuilt.
	BotStateDegraded BotState = "degraded"
	// BotStateStopped reports a bot whose actor ended.
	BotStateStopped BotState = "stopped"
)

// Notice is one message the supervisor pushes into a bot, so the bot tier sees
// the same escalation the human sees.
type Notice struct {
	// Kind is the alert kind that produced the notice.
	Kind string `json:"kind"`
	// Severity is the alert severity.
	Severity string `json:"severity,omitempty"`
	// Text is the human readable body.
	Text string `json:"text"`
	// CardID and PlanID link the notice to an escalation card.
	CardID string `json:"cardId,omitempty"`
	PlanID string `json:"planId,omitempty"`
	// WorkID is the work item the notice is about.
	WorkID string `json:"workId,omitempty"`
	// At is the notice timestamp.
	At time.Time `json:"at"`
}

// BotStatus is the observable snapshot of one L1 bot.
type BotStatus struct {
	// DomainID, Name and Avatar identify the bot.
	DomainID string `json:"domainId"`
	Name     string `json:"name"`
	Avatar   string `json:"avatar,omitempty"`
	// State is the actor state of the moment the snapshot was taken.
	State BotState `json:"state"`
	// SessionID is the provider session the bot holds, empty while it has none.
	SessionID string `json:"sessionId,omitempty"`
	// ResumeMode is the path that rebuilt the current session, empty for a
	// session that was opened fresh.
	ResumeMode acp.ResumeMode `json:"resumeMode,omitempty"`
	// ConsecutiveFailures counts the failed message attempts since the last
	// successful turn.
	ConsecutiveFailures int `json:"consecutiveFailures"`
	// SessionOpens, Resumes, Prompts and Alerts are lifetime counters.
	SessionOpens int `json:"sessionOpens"`
	Resumes      int `json:"resumes"`
	Prompts      int `json:"prompts"`
	Alerts       int `json:"alerts"`
	// LastError is the failure of the last failed attempt, empty after a success.
	LastError string `json:"lastError,omitempty"`
	// LastActiveAt is the timestamp of the last message the bot handled.
	LastActiveAt time.Time `json:"lastActiveAt,omitempty"`
	// Notices are the newest notices the supervisor pushed into the bot.
	Notices []Notice `json:"notices,omitempty"`
}

// clone returns a deep copy so a caller never aliases actor state.
func (s BotStatus) clone() BotStatus {
	out := s
	out.Notices = append([]Notice(nil), s.Notices...)
	return out
}

// Bot is the handle of one persistent L1 domain bot actor. Every method is a
// message to the actor goroutine, so the handle is safe for concurrent use and
// holds no state of its own.
type Bot struct {
	domainID string
	mb       *mailbox[botRequest]
	sup      *Supervisor
}

// DomainID reports the domain the bot serves.
func (b *Bot) DomainID() string { return b.domainID }

// err reports the closed state of the tree the bot belongs to. A call on a
// closed tree fails at once instead of waiting for an actor that already
// stopped.
func (b *Bot) err() error {
	if b.sup == nil {
		return nil
	}
	return b.sup.closedErr()
}

// Prompt sends one conversational message to the bot and returns the answer of
// its provider session. A provider disconnect is handled inside the call: the
// session is rebuilt through acp.ResumeSession, so a caller keeps the same bot
// and never reopens a session itself.
func (b *Bot) Prompt(ctx context.Context, text string) (SessionReply, error) {
	if err := b.err(); err != nil {
		return SessionReply{}, err
	}
	reply := newReply[botResponse]()
	if err := b.mb.send(ctx, botRequest{kind: botRequestPrompt, text: text, reply: reply}); err != nil {
		return SessionReply{}, err
	}
	out, err := await(ctx, reply)
	if err != nil {
		return SessionReply{}, err
	}
	return out.reply, out.err
}

// Status reports the observable state of the bot.
func (b *Bot) Status(ctx context.Context) (BotStatus, error) {
	if err := b.err(); err != nil {
		return BotStatus{}, err
	}
	reply := newReply[botResponse]()
	if err := b.mb.send(ctx, botRequest{kind: botRequestStatus, reply: reply}); err != nil {
		return BotStatus{}, err
	}
	out, err := await(ctx, reply)
	if err != nil {
		return BotStatus{}, err
	}
	return out.status, out.err
}

// EscalatePlan drafts a HiveWork plan and returns the approval card the human
// decides on. The bot can only draft: the request carries an objective and draft
// acceptance criteria, and the work item it creates is a plan, never an
// executable task.
func (b *Bot) EscalatePlan(ctx context.Context, in EscalatePlanInput) (EscalationCard, error) {
	if err := b.err(); err != nil {
		return EscalationCard{}, err
	}
	reply := newReply[botResponse]()
	if err := b.mb.send(ctx, botRequest{kind: botRequestEscalate, escalate: in, reply: reply}); err != nil {
		return EscalationCard{}, err
	}
	out, err := await(ctx, reply)
	if err != nil {
		return EscalationCard{}, err
	}
	return out.card, out.err
}

// Notify pushes one notice into the bot.
func (b *Bot) Notify(ctx context.Context, n Notice) error {
	if err := b.err(); err != nil {
		return err
	}
	reply := newReply[botResponse]()
	if err := b.mb.send(ctx, botRequest{kind: botRequestNotice, notice: n, reply: reply}); err != nil {
		return err
	}
	out, err := await(ctx, reply)
	if err != nil {
		return err
	}
	return out.err
}

// botRequestKind enumerates the messages an L1 bot actor accepts.
type botRequestKind int

const (
	botRequestPrompt botRequestKind = iota
	botRequestStatus
	botRequestEscalate
	botRequestNotice
	// botRequestSessionFailure reports a turn the mailbox of the session this
	// bot holds failed, so it counts toward the consecutive failures of the bot.
	botRequestSessionFailure
)

// botRequest is one message handed to an L1 bot actor. reply is buffered with
// one slot, so the actor never blocks when the caller already gave up.
type botRequest struct {
	kind     botRequestKind
	text     string
	escalate EscalatePlanInput
	notice   Notice
	// cause and mailbox describe a failed mailbox turn for
	// botRequestSessionFailure.
	cause   error
	mailbox *ACPMailbox
	reply   chan botResponse
}

// botResponse is the single answer every bot request produces.
type botResponse struct {
	reply  SessionReply
	status BotStatus
	card   EscalationCard
	err    error
}

// bot is one persistent L1 domain bot actor. It is owned by its goroutine: every
// field below is read and written only from run or from a handler run called
// synchronously on the actor goroutine.
type bot struct {
	sup   *Supervisor
	cfg   BotConfig
	limit int
	mb    *mailbox[botRequest]

	host       acp.SessionHost
	sessionID  string
	deadID     string
	resumeMode acp.ResumeMode
	state      BotState

	// turn lets the bot and the mailbox of its session run turns on that session
	// one at a time: the protocol prompts one turn per session, and a message the
	// session action router hands to the mailbox must not overlap the turn the
	// bot is already running.
	turn *turnGate
	// mailbox is the mailbox the tree registered for the session the bot holds,
	// nil while it holds none.
	mailbox *ACPMailbox

	failures int
	alerted  bool

	opens   int
	resumes int
	prompts int
	alerts  int

	lastError    string
	lastActiveAt time.Time
	history      []acp.HandoffMessage
	notices      []Notice
}

// newBot builds a bot actor in the idle state.
func newBot(sup *Supervisor, cfg BotConfig) *bot {
	return &bot{
		sup:   sup,
		cfg:   cfg,
		limit: sup.cfg.MaxSessionFailures,
		mb:    newMailbox[botRequest](sup.cfg.MailboxCapacity),
		state: BotStateIdle,
		turn:  newTurnGate(),
	}
}

// run is the actor loop. It is the only goroutine that touches bot state: it
// sleeps in the select until a message arrives or the supervisor context ends.
func (b *bot) run(ctx context.Context) {
	defer b.sup.wg.Done()
	defer func() {
		b.state = BotStateStopped
		b.releaseSession()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case req := <-b.mb.recv():
			replySend(req.reply, b.handle(ctx, req))
		}
	}
}

// handle serves one request on the actor goroutine.
func (b *bot) handle(ctx context.Context, req botRequest) botResponse {
	switch req.kind {
	case botRequestStatus:
		return botResponse{status: b.status()}
	case botRequestNotice:
		b.addNotice(req.notice)
		return botResponse{status: b.status()}
	case botRequestEscalate:
		card, err := b.escalate(ctx, req.escalate)
		return botResponse{card: card, err: err, status: b.status()}
	case botRequestPrompt:
		reply, err := b.prompt(ctx, req.text)
		return botResponse{reply: reply, status: b.status(), err: err}
	case botRequestSessionFailure:
		// A turn the mailbox of the session this bot holds failed. It counts as
		// one consecutive failed message of the bot and rebuilds the session,
		// the same way a turn the bot ran itself does. A report about a mailbox
		// the bot no longer holds is dropped: it belongs to a session the bot
		// already dropped.
		if req.cause == nil || req.mailbox == nil || req.mailbox != b.mailbox {
			return botResponse{status: b.status()}
		}
		b.recordFailure(ctx, fmt.Errorf("the ACP session mailbox did not accept the message: %w", req.cause))
		return botResponse{status: b.status()}
	default:
		return botResponse{err: fmt.Errorf("%w: unknown bot request", ErrInvalidConfig)}
	}
}

// prompt serves one conversational message.
//
// A failed attempt is counted once, however many operations failed inside it,
// and the reconnect attempt that follows belongs to the same attempt. That is
// what makes "more than three consecutive failures" a count of consecutive
// failed messages rather than of provider round trips.
func (b *bot) prompt(ctx context.Context, text string) (SessionReply, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return SessionReply{}, fmt.Errorf("%w: prompt text is required", ErrInvalidConfig)
	}
	if err := assertReadOnlyRole(botRole); err != nil {
		return SessionReply{}, err
	}
	if err := b.sup.closedErr(); err != nil {
		return SessionReply{}, err
	}

	activity, cancel := context.WithCancel(ctx)
	const activityID = "bot:"
	id := activityID + b.cfg.DomainID
	if err := b.sup.kill.Register(id, cancel); err != nil {
		cancel()
		return SessionReply{}, err
	}
	defer func() {
		cancel()
		b.sup.kill.Release(id)
	}()

	b.state = BotStateThinking
	b.lastActiveAt = b.sup.now()

	if err := b.ensureSession(activity); err != nil {
		return SessionReply{}, b.recordFailure(activity, err)
	}
	if err := b.turn.acquire(activity); err != nil {
		return SessionReply{}, b.recordFailure(activity, fmt.Errorf("%w: session/prompt: %w", ErrSessionUnavailable, err))
	}
	result, err := b.host.Prompt(activity, b.sessionID, text)
	b.turn.release()
	if err != nil {
		return SessionReply{}, b.recordFailure(activity, fmt.Errorf("%w: session/prompt: %w", ErrSessionUnavailable, err))
	}

	b.prompts++
	b.failures = 0
	b.alerted = false
	b.lastError = ""
	b.state = BotStateIdle
	b.remember(text)
	return SessionReply{
		SessionID:  b.sessionID,
		StopReason: result.StopReason,
		ResumeMode: b.resumeMode,
	}, nil
}

// escalate drafts a plan and hands the card to the supervisor.
func (b *bot) escalate(ctx context.Context, in EscalatePlanInput) (EscalationCard, error) {
	if err := assertReadOnlyRole(botRole); err != nil {
		return EscalationCard{}, err
	}
	b.lastActiveAt = b.sup.now()
	return b.sup.escalatePlan(ctx, b, in)
}

// ensureSession makes sure the bot holds a live provider session, opening a new
// one when it has none. A reopened session keeps the resume mode of the path that
// rebuilt it, so a caller can tell a resumed session from a fresh one.
func (b *bot) ensureSession(ctx context.Context) error {
	if b.host == nil {
		host, err := b.openHost(ctx)
		if err != nil {
			return err
		}
		b.host = host
	}
	if b.sessionID != "" {
		return nil
	}
	sessionID, err := b.host.NewSession(ctx)
	if err != nil {
		return fmt.Errorf("%w: session/new: %w", ErrSessionUnavailable, err)
	}
	b.sessionID = sessionID
	b.opens++
	b.resumeMode = ""
	b.mountMailbox()
	return nil
}

// mountMailbox registers the mailbox of the session the bot just opened, so the
// session action router hands a message addressed to that session straight to
// it. The handle stays on the bot because the mailbox belongs to the session,
// not to the bot: it is detached again the moment the bot drops that session.
func (b *bot) mountMailbox() {
	if b.sessionID == "" || b.host == nil {
		return
	}
	if b.sup == nil {
		return
	}
	registry := b.sup.Mailboxes()
	if registry == nil {
		return
	}
	b.unmountMailbox()
	mailbox := registry.OpenMailbox(b.host, b.sessionID, b.turn, b.sup.cfg.MailboxCapacity)
	if mailbox == nil {
		return
	}
	// The mailbox delivers to the session this bot holds, so a turn it cannot
	// complete counts against the bot like a turn the bot failed itself.
	mailbox.setFailureHandler(func(cause error) { b.reportMailboxTurnFailure(mailbox, cause) })
	registry.AttachBot(b.cfg.DomainID, mailbox)
	b.mailbox = mailbox
}

// reportMailboxTurnFailure hands one failed turn of the mailbox of this bot's
// session to the bot actor. The send never waits: the mailbox worker reports the
// turn it just gave up on, and a bot actor that is busy, or that already moved to
// another session, drops the report instead of pinning the worker. The mailbox
// counts the failure in its own status either way.
func (b *bot) reportMailboxTurnFailure(mailbox *ACPMailbox, cause error) {
	b.mb.trySend(botRequest{kind: botRequestSessionFailure, cause: cause, mailbox: mailbox})
}

// unmountMailbox detaches the mailbox of the session the bot is dropping, so a
// message for that session never reaches a mailbox whose session is gone.
func (b *bot) unmountMailbox() {
	if b.mailbox == nil {
		return
	}
	mailbox := b.mailbox
	b.mailbox = nil
	if b.sup != nil {
		if registry := b.sup.Mailboxes(); registry != nil {
			registry.Close(mailbox.SessionID())
		}
	}
	// Close already stopped the mailbox and waited for its worker; both calls are
	// idempotent and cover a mailbox the registry no longer held. The wait is
	// what keeps the provider host from being closed under a turn that is still
	// running on it.
	mailbox.stop()
	mailbox.wait(DefaultACPMailboxStopTimeout)
}

// openHost builds a provider session host for this bot.
func (b *bot) openHost(ctx context.Context) (acp.SessionHost, error) {
	if b.sup.hosts == nil {
		return nil, fmt.Errorf("%w: no session host factory is configured", ErrSessionUnavailable)
	}
	host, err := b.sup.hosts.Host(ctx, b.sessionConfig())
	if err != nil {
		return nil, fmt.Errorf("%w: open host: %w", ErrSessionUnavailable, err)
	}
	if host == nil {
		return nil, fmt.Errorf("%w: open host returned no host", ErrSessionUnavailable)
	}
	return host, nil
}

// sessionConfig describes the provider session of this bot.
func (b *bot) sessionConfig() SessionConfig {
	return SessionConfig{
		BotID:      b.cfg.DomainID,
		DomainID:   b.cfg.DomainID,
		ProviderID: b.cfg.ProviderID,
		Model:      b.cfg.Model,
		Workdir:    b.cfg.Workdir,
		Goal:       b.cfg.Goal,
	}
}

// recordFailure counts one consecutive failed message attempt and rebuilds the
// session so the next message continues the same work. Once the consecutive
// count passes the configured limit the supervisor raises a system alert, once
// per failure streak, and the bot stays degraded until a turn succeeds.
func (b *bot) recordFailure(ctx context.Context, cause error) error {
	b.failures++
	b.deadID = b.sessionID
	b.sessionID = ""
	b.unmountMailbox()
	b.lastError = cause.Error()
	b.state = BotStateRestarting

	if err := b.reconnect(ctx); err != nil {
		b.state = BotStateDegraded
		b.lastError = cause.Error() + "; reconnect: " + err.Error()
	}
	if b.failures > b.limit && !b.alerted {
		b.alerted = true
		b.alerts++
		b.sup.alert(ctx, Alert{
			Kind:     EventBotSessionAlert,
			Severity: SeverityCritical,
			DomainID: b.cfg.DomainID,
			Actor:    b.cfg.Name,
			Message:  fmt.Sprintf("bot %s failed %d times in a row: %s", b.cfg.Name, b.failures, b.lastError),
			Detail: map[string]any{
				"domainId":            b.cfg.DomainID,
				"botName":             b.cfg.Name,
				"consecutiveFailures": b.failures,
				"sessionId":           b.deadID,
				"resumes":             b.resumes,
			},
		})
	}
	return cause
}

// reconnect rebuilds the provider session through acp.ResumeSession. A provider
// that supports session/load resumes in place; any other provider is handed the
// rendered handoff summary built from the identifier, the goal and the tail of
// the conversation, so the continued session knows what it was doing.
func (b *bot) reconnect(ctx context.Context) error {
	host, err := b.openHost(ctx)
	if err != nil {
		b.host = nil
		return err
	}
	snapshot := acp.SessionSnapshot{
		SessionID:    b.deadID,
		ProviderID:   host.Capabilities().ID,
		Goal:         b.cfg.Goal,
		LastMessages: append([]acp.HandoffMessage(nil), b.history...),
	}
	resumed, err := acp.ResumeSession(ctx, host, snapshot)
	if err != nil {
		b.host = nil
		return fmt.Errorf("%w: %w", ErrSessionUnavailable, err)
	}
	b.host = host
	b.sessionID = resumed.SessionID
	b.deadID = resumed.SessionID
	b.resumeMode = resumed.Mode
	b.resumes++
	b.state = BotStateIdle
	b.mountMailbox()
	return nil
}

// remember appends one exchange to the bounded conversation tail that a handoff
// resume summary carries.
func (b *bot) remember(text string) {
	b.history = append(b.history, acp.HandoffMessage{Role: "user", Text: text})
	if len(b.history) > DefaultHistoryTail {
		b.history = b.history[len(b.history)-DefaultHistoryTail:]
	}
}

// trimmed drops the surrounding space of a notice text so a status report stays
// readable.
func (n Notice) trimmed() Notice {
	out := n
	out.Text = strings.TrimSpace(n.Text)
	return out
}

// addNotice records one notice and keeps the newest DefaultNoticeLimit of them.
func (b *bot) addNotice(n Notice) {
	n = n.trimmed()
	b.notices = append(b.notices, n)
	if len(b.notices) > DefaultNoticeLimit {
		b.notices = b.notices[len(b.notices)-DefaultNoticeLimit:]
	}
}

// status builds the observable snapshot of the bot.
func (b *bot) status() BotStatus {
	return BotStatus{
		DomainID:            b.cfg.DomainID,
		Name:                b.cfg.Name,
		Avatar:              b.cfg.Avatar,
		State:               b.state,
		SessionID:           b.sessionID,
		ResumeMode:          b.resumeMode,
		ConsecutiveFailures: b.failures,
		SessionOpens:        b.opens,
		Resumes:             b.resumes,
		Prompts:             b.prompts,
		Alerts:              b.alerts,
		LastError:           b.lastError,
		LastActiveAt:        b.lastActiveAt,
		Notices:             append([]Notice(nil), b.notices...),
	}.clone()
}

// releaseSession closes the provider connection the bot still holds, if the host
// exposes a Close. The host interface does not require one, so a host that has
// nothing to release is simply dropped.
func (b *bot) releaseSession() {
	b.unmountMailbox()
	if b.host == nil {
		return
	}
	if closer, ok := b.host.(interface{ Close() error }); ok {
		_ = closer.Close()
	}
	b.host = nil
}

// assertReadOnlyRole refuses a role that may mutate work. The capability broker
// owns the policy: L1 bots and L3 reviewers are read-only by construction, so an
// escalation or a session turn can never reach a coding tool.
func assertReadOnlyRole(role string) error {
	if capbroker.IsReadOnlyRole(role) {
		return nil
	}
	return fmt.Errorf("%w: role %q must be read-only", ErrReadOnlyRole, role)
}
