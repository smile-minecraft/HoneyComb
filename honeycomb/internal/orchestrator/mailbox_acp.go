package orchestrator

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
)

// DefaultACPMailboxCapacity is the number of session messages one ACP session
// may have waiting for its turn. The bound exists for the same reason a bot
// mailbox is bounded: the router hands a message over from inside the GenUI
// runtime lock, so Deliver answers at once and refuses a full mailbox with
// denied instead of waiting for room.
const DefaultACPMailboxCapacity = 16

// DefaultACPMailboxPromptTimeout bounds one turn a mailbox runs on its session.
// It is the bound the router puts on a turn of the L1 bot as well: a provider
// session that never answers must not hold the turn of the session for ever,
// because everything else addressed to that session waits on the same turn.
const DefaultACPMailboxPromptTimeout = DefaultAgentPromptTimeout

// DefaultACPMailboxStopTimeout bounds how long closing a mailbox waits for its
// worker. The worker ends as soon as the turn it may be running gives up on the
// canceled context of the mailbox, so the bound only matters for a provider host
// that ignores the cancellation of its turn.
const DefaultACPMailboxStopTimeout = 5 * time.Second

// turnGate lets exactly one prompt run at a time on one ACP session. The
// protocol runs one turn per session, and both the bot that holds the session
// and the mailbox mounted for it prompt that session, so they share the gate.
type turnGate struct {
	ch chan struct{}
}

// newTurnGate builds an idle gate.
func newTurnGate() *turnGate { return &turnGate{ch: make(chan struct{}, 1)} }

// acquire takes the turn of the session, or gives up when ctx is done so a
// waiting caller can never be pinned to a turn that outlives its context.
func (g *turnGate) acquire(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case g.ch <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// release hands the turn of the session back.
func (g *turnGate) release() { <-g.ch }

// ACPMailboxStatus is the observable snapshot of one ACP session mailbox.
type ACPMailboxStatus struct {
	// SessionID is the ACP session the mailbox delivers to.
	SessionID string `json:"sessionId"`
	// Applied is the number of turns the mailbox ran to completion.
	Applied int `json:"applied"`
	// Failed is the number of turns the session refused.
	Failed int `json:"failed"`
	// LastError is the failure of the last failed turn, empty after an applied
	// one.
	LastError string `json:"lastError,omitempty"`
}

// ACPMailbox is the AgentMailbox of one live ACP session. It owns the bounded
// queue of that session and the worker goroutine that runs its turns, so the
// router can hand a message over without ever running a prompt itself.
//
// A mailbox is created by ACPMailboxRegistry.OpenMailbox when the session host
// opens a session, and is detached when the bot that holds the session drops it.
type ACPMailbox struct {
	registry      *ACPMailboxRegistry
	host          acp.SessionHost
	sessionID     string
	turn          *turnGate
	promptTimeout time.Duration

	queue  chan SessionMessage
	ctx    context.Context
	cancel context.CancelFunc
	// done is closed by the worker when it ended, so a caller about to close the
	// provider host of the session can join the turn that may still be running.
	done chan struct{}

	mu        sync.Mutex
	closed    bool
	applied   int
	failed    int
	lastError string
	// onFailure reports a failed turn to the bot that holds the session. It is
	// called from the worker goroutine and must not block.
	onFailure func(error)
}

// newACPMailbox builds the mailbox of one session without starting its worker.
func newACPMailbox(registry *ACPMailboxRegistry, host acp.SessionHost, sessionID string, turn *turnGate, capacity int, promptTimeout time.Duration) *ACPMailbox {
	if capacity <= 0 {
		capacity = DefaultACPMailboxCapacity
	}
	if turn == nil {
		turn = newTurnGate()
	}
	if promptTimeout <= 0 {
		promptTimeout = DefaultACPMailboxPromptTimeout
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &ACPMailbox{
		registry:      registry,
		host:          host,
		sessionID:     sessionID,
		turn:          turn,
		promptTimeout: promptTimeout,
		queue:         make(chan SessionMessage, capacity),
		ctx:           ctx,
		cancel:        cancel,
		done:          make(chan struct{}),
	}
}

// SessionID reports the ACP session the mailbox delivers to.
func (m *ACPMailbox) SessionID() string { return m.sessionID }

// Status reports the turns the mailbox ran, so an operator can tell a session
// that keeps answering from one that stopped accepting turns.
func (m *ACPMailbox) Status() ACPMailboxStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return ACPMailboxStatus{
		SessionID: m.sessionID,
		Applied:   m.applied,
		Failed:    m.failed,
		LastError: m.lastError,
	}
}

// Deliver implements AgentMailbox. It answers at once: a message the session
// can still take goes into the bounded queue of the mailbox and is reported
// queued, a mailbox with no room refuses it with denied instead of waiting for a
// turn to finish, and a mailbox whose session is gone reports the session
// inactive so the router falls back to the L1 bot of the session.
func (m *ACPMailbox) Deliver(_ context.Context, msg SessionMessage) (AgentDelivery, error) {
	if msg.SessionID != m.sessionID {
		return AgentDelivery{}, fmt.Errorf("%w: the mailbox of ACP session %q takes no message for session %q",
			ErrSessionInactive, m.sessionID, msg.SessionID)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return AgentDelivery{}, fmt.Errorf("%w: the ACP session %q is closed", ErrSessionInactive, m.sessionID)
	}
	if strings.TrimSpace(msg.Text) == "" {
		return AgentDelivery{
			State:   DeliveryDenied,
			Target:  "acp",
			Message: fmt.Sprintf("the message for the ACP session %q carries no text", m.sessionID),
		}, nil
	}
	select {
	case m.queue <- msg:
		return AgentDelivery{
			State:   DeliveryQueued,
			Target:  "acp",
			Message: fmt.Sprintf("queued for the ACP session %q", m.sessionID),
		}, nil
	default:
		return AgentDelivery{
			State:  DeliveryDenied,
			Target: "acp",
			Message: fmt.Sprintf("the ACP session %q mailbox is full (%d waiting); the message was not accepted",
				m.sessionID, cap(m.queue)),
		}, nil
	}
}

// start launches the worker that drains the queue of the session. The worker is
// tracked by the wait group of the registry, so the supervision tree never
// returns from Close while a turn of a mailbox is still running.
func (m *ACPMailbox) start(wg *sync.WaitGroup) { go m.run(wg) }

// run drains the queue one message at a time. The turn of a message runs on the
// worker, never on the caller of Deliver, so a prompt that takes minutes cannot
// stall the GenUI runtime.
//
// Every message the mailbox took is reported once: an applied turn is reported
// as delivered, a turn the session refused is reported with its error, and the
// messages still waiting when the worker ends are reported as never delivered.
// That is what resolves a reply the router answered queued instead of leaving it
// pending for ever.
func (m *ACPMailbox) run(wg *sync.WaitGroup) {
	defer wg.Done()
	defer close(m.done)
	defer m.abandon()
	for {
		select {
		case <-m.ctx.Done():
			return
		case msg := <-m.queue:
			err := m.apply(msg)
			m.settle(msg, err)
			if err != nil {
				// The session stopped taking turns. Withdrawing the mailbox
				// leaves the router on the L1 bot of the session, which rebuilds
				// the provider session instead of losing the next message here
				// against a session that no longer answers.
				m.notifyFailure(err)
				m.registry.withdraw(m)
				return
			}
		}
	}
}

// apply runs one queued message as a turn of this session. The turn is bounded
// by the prompt timeout of the mailbox, exactly like a turn the router runs on
// the L1 bot: a provider that never answers must not hold the turn of the
// session for ever.
func (m *ACPMailbox) apply(msg SessionMessage) error {
	ctx, cancel := context.WithTimeout(m.ctx, m.promptTimeout)
	defer cancel()
	if err := m.turn.acquire(ctx); err != nil {
		m.record(err)
		return err
	}
	defer m.turn.release()
	if _, err := m.host.Prompt(ctx, m.sessionID, strings.TrimSpace(msg.Text)); err != nil {
		m.record(err)
		return err
	}
	m.record(nil)
	return nil
}

// record keeps the outcome of one turn.
func (m *ACPMailbox) record(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		m.failed++
		m.lastError = err.Error()
		return
	}
	m.applied++
	m.lastError = ""
}

// settle reports the terminal outcome of one message the mailbox took to the
// router that handed it over, so a reply answered queued is resolved on the
// event log and audited the way a reply that travelled the bot path is. A
// message no router handed over carries no callback and ends here.
func (m *ACPMailbox) settle(msg SessionMessage, err error) {
	if msg.settle == nil {
		return
	}
	if err != nil {
		msg.settle(fmt.Errorf("the ACP session %q did not take the message: %w", m.sessionID, err))
		return
	}
	msg.settle(nil)
}

// abandon reports every message still waiting in the queue as never delivered.
// It is called when the worker ends and when the mailbox stops accepting
// messages, and a channel receive hands each message to exactly one of them, so
// a message is never reported twice.
func (m *ACPMailbox) abandon() {
	for {
		select {
		case msg := <-m.queue:
			m.settle(msg, fmt.Errorf("the ACP session %q closed before the message was delivered", m.sessionID))
		default:
			return
		}
	}
}

// setFailureHandler wires the bot that holds the session, so a turn the mailbox
// could not complete is reported to it and counts toward the consecutive
// failures of the bot.
func (m *ACPMailbox) setFailureHandler(fn func(error)) {
	m.mu.Lock()
	m.onFailure = fn
	m.mu.Unlock()
}

// notifyFailure reports one failed turn to the handler, if any. The handler
// must not block: the worker calls it for the turn it just gave up on.
func (m *ACPMailbox) notifyFailure(err error) {
	m.mu.Lock()
	handler := m.onFailure
	m.mu.Unlock()
	if handler != nil {
		handler(err)
	}
}

// isClosed reports whether the mailbox stopped accepting messages.
func (m *ACPMailbox) isClosed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

// stop closes the mailbox: it refuses every message from now on, cancels the
// turn in flight and reports every waiting message as never delivered. It never
// waits for the worker, because the worker is one of the callers of it when a
// turn fails; Close and unmountMailbox wait instead.
func (m *ACPMailbox) stop() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	m.cancel()
	m.mu.Unlock()
	m.abandon()
}

// wait joins the worker of the mailbox, up to timeout, and reports whether it
// ended in time. A caller that is about to close the provider host of the
// session waits first, so a host is never closed under a turn that is still
// running.
func (m *ACPMailbox) wait(timeout time.Duration) bool {
	if timeout <= 0 {
		timeout = DefaultACPMailboxStopTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-m.done:
		return true
	case <-timer.C:
		return false
	}
}

// ACPMailboxRegistry holds the mailbox of every live ACP session and dispatches
// one session message to the mailbox of the session it names.
//
// The router mounts one mailbox for the whole process rather than one per
// session, so the registry is keyed three ways: by the ACP session id the
// session host handed out, by the studio session id a host addresses its
// messages to, and by the bot domain that holds a session. A studio session id
// names the conversation a user is in while a mailbox belongs to the provider
// session a bot opened, so the two are bound together the first time a message
// of that studio session reaches the bot that holds a live session (BindStudio);
// from then on the studio session id is dispatched straight to the mailbox. A
// message whose session holds no mailbox is reported inactive: the router then
// falls back to the L1 bot of the session, which is the path that opens an ACP
// session in the first place.
type ACPMailboxRegistry struct {
	// TurnTimeout bounds one mailbox turn; zero selects
	// DefaultACPMailboxPromptTimeout. Set it before the first mailbox opens.
	TurnTimeout time.Duration

	mu      sync.RWMutex
	workers sync.WaitGroup
	// sessions maps an ACP session id to its mailbox.
	sessions map[string]*ACPMailbox
	// aliases maps a studio session id to the mailbox of the bot that serves it.
	aliases map[string]*ACPMailbox
	// owners maps a bot domain id to the mailbox of the session it holds.
	owners map[string]*ACPMailbox
}

// NewACPMailboxRegistry builds an empty registry.
func NewACPMailboxRegistry() *ACPMailboxRegistry {
	return &ACPMailboxRegistry{
		sessions: make(map[string]*ACPMailbox),
		aliases:  make(map[string]*ACPMailbox),
		owners:   make(map[string]*ACPMailbox),
	}
}

// OpenMailbox binds a mailbox to one live session and starts the worker that
// drains it. The session id names one session, so a registry that already holds
// a live mailbox for it reports that mailbox: two mailboxes on one session would
// race each other for the turns of the same provider session.
func (r *ACPMailboxRegistry) OpenMailbox(host acp.SessionHost, sessionID string, turn *turnGate, capacity int) *ACPMailbox {
	if host == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if live, ok := r.sessions[sessionID]; ok {
		if !live.isClosed() {
			return live
		}
		r.detachLocked(live)
	}
	mailbox := newACPMailbox(r, host, sessionID, turn, capacity, r.TurnTimeout)
	r.sessions[sessionID] = mailbox
	r.workers.Add(1)
	mailbox.start(&r.workers)
	return mailbox
}

// AttachBot records that one bot holds the mailbox of the session it serves, so
// the session action router can bind a studio session id to the mailbox of the
// bot that took its message. A mailbox that is closed or no longer registered is
// never attached.
func (r *ACPMailboxRegistry) AttachBot(domainID string, mailbox *ACPMailbox) bool {
	if strings.TrimSpace(domainID) == "" || mailbox == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sessions[mailbox.SessionID()] != mailbox || mailbox.isClosed() {
		return false
	}
	r.owners[domainID] = mailbox
	return true
}

// BindStudio binds one studio session id to the live mailbox of the bot of one
// domain and reports the ACP session that mailbox serves. It reports false when
// the bot holds no live mailbox, which leaves the message of that session on the
// L1 bot path.
//
// Binding is idempotent and survives only as long as the mailbox does: closing
// or withdrawing the mailbox drops the alias by pointer, so a studio session id
// never stays pointed at a session that is gone.
func (r *ACPMailboxRegistry) BindStudio(domainID, sessionID string) (string, bool) {
	if strings.TrimSpace(domainID) == "" || strings.TrimSpace(sessionID) == "" {
		return "", false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// An id that already names a live ACP session needs no alias: the registry
	// dispatches it to the mailbox of that session directly.
	if live, ok := r.sessions[sessionID]; ok && !live.isClosed() {
		return live.SessionID(), true
	}
	mailbox, ok := r.owners[domainID]
	if !ok || mailbox == nil || mailbox.isClosed() {
		return "", false
	}
	r.aliases[sessionID] = mailbox
	return mailbox.SessionID(), true
}

// Close detaches the mailbox of one session and stops it, then waits for its
// worker so the provider host of the session is never closed under a turn that
// is still running. Closing a session the registry no longer holds detaches
// nothing, so a late close can never detach the mailbox of another session.
func (r *ACPMailboxRegistry) Close(sessionID string) {
	r.mu.Lock()
	mailbox := r.sessions[sessionID]
	if mailbox != nil {
		r.detachLocked(mailbox)
	}
	r.mu.Unlock()
	if mailbox != nil {
		mailbox.stop()
		mailbox.wait(DefaultACPMailboxStopTimeout)
	}
}

// detachLocked removes every entry of the registry that points at one mailbox:
// the ACP session it serves, the studio sessions bound to it and the bot that
// holds it. The comparison is by pointer on purpose, so a mailbox that withdrew
// late can never detach the mailbox that took its place. The caller holds r.mu.
func (r *ACPMailboxRegistry) detachLocked(mailbox *ACPMailbox) {
	if mailbox == nil {
		return
	}
	for sessionID, live := range r.sessions {
		if live == mailbox {
			delete(r.sessions, sessionID)
		}
	}
	for studioID, live := range r.aliases {
		if live == mailbox {
			delete(r.aliases, studioID)
		}
	}
	for domainID, live := range r.owners {
		if live == mailbox {
			delete(r.owners, domainID)
		}
	}
}

// Mailbox reports the mailbox of one live ACP session.
func (r *ACPMailboxRegistry) Mailbox(sessionID string) (*ACPMailbox, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	mailbox, ok := r.sessions[sessionID]
	return mailbox, ok
}

// lookup finds the mailbox one session message belongs to: the mailbox of the
// ACP session the id names, or the mailbox the studio session id is bound to. A
// mailbox that stopped accepting messages counts as no mailbox, so a message
// never queues behind a session that is gone.
func (r *ACPMailboxRegistry) lookup(sessionID string) (*ACPMailbox, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if mailbox, ok := r.sessions[sessionID]; ok && !mailbox.isClosed() {
		return mailbox, true
	}
	if mailbox, ok := r.aliases[sessionID]; ok && !mailbox.isClosed() {
		return mailbox, true
	}
	return nil, false
}

// Deliver implements AgentMailbox. A message whose session holds no mailbox is
// refused with ErrSessionInactive, which is the signal the router uses to fall
// back to the L1 bot of the session.
func (r *ACPMailboxRegistry) Deliver(ctx context.Context, msg SessionMessage) (AgentDelivery, error) {
	mailbox, ok := r.lookup(msg.SessionID)
	if !ok {
		return AgentDelivery{}, fmt.Errorf("%w: no ACP session %q is live", ErrSessionInactive, msg.SessionID)
	}
	// The mailbox takes the messages of the ACP session it serves, whichever
	// name - ACP session id or studio session id - the message arrived under.
	msg.SessionID = mailbox.SessionID()
	return mailbox.Deliver(ctx, msg)
}

// withdraw detaches one mailbox whose session stopped taking turns. Everything
// that pointed at it goes with it, so the next message of those sessions falls
// back to the L1 bot, which rebuilds the provider session.
func (r *ACPMailboxRegistry) withdraw(mailbox *ACPMailbox) {
	r.mu.Lock()
	r.detachLocked(mailbox)
	r.mu.Unlock()
	mailbox.stop()
}

// waitAll joins the worker of every mailbox the registry holds. The supervision
// tree calls it once every bot stopped: a bot detaches the mailbox of its session
// when it ends, so no mailbox opens after that.
func (r *ACPMailboxRegistry) waitAll() { r.workers.Wait() }

// SupervisorMailboxes is the AgentMailbox a host mounts: it reads the mailbox
// registry of the supervision tree that is open at the moment of the call,
// because the router is built before the runtime that opens the tree. A host
// without a tree reports every session inactive, which leaves the router on the
// L1 bot path.
type SupervisorMailboxes struct {
	// Supervisor reports the supervision tree of the moment. Nil reports no tree.
	Supervisor func() *Supervisor
}

// NewSupervisorMailboxes builds the mounted mailbox of one lazy supervision
// tree.
func NewSupervisorMailboxes(supervisor func() *Supervisor) SupervisorMailboxes {
	return SupervisorMailboxes{Supervisor: supervisor}
}

// registry reports the mailbox registry of the supervision tree of the moment.
func (m SupervisorMailboxes) registry() *ACPMailboxRegistry {
	if m.Supervisor == nil {
		return nil
	}
	sup := m.Supervisor()
	if sup == nil {
		return nil
	}
	return sup.Mailboxes()
}

// Deliver implements AgentMailbox.
func (m SupervisorMailboxes) Deliver(ctx context.Context, msg SessionMessage) (AgentDelivery, error) {
	registry := m.registry()
	if registry == nil {
		return AgentDelivery{}, fmt.Errorf("%w: no supervision tree holds ACP sessions", ErrSessionInactive)
	}
	return registry.Deliver(ctx, msg)
}

// BindStudio implements agentMailboxBinder by delegating to the registry of the
// supervision tree that is open at the moment of the call.
func (m SupervisorMailboxes) BindStudio(domainID, sessionID string) (string, bool) {
	registry := m.registry()
	if registry == nil {
		return "", false
	}
	return registry.BindStudio(domainID, sessionID)
}

var _ AgentMailbox = (*ACPMailboxRegistry)(nil)
var _ AgentMailbox = (*ACPMailbox)(nil)
var _ AgentMailbox = SupervisorMailboxes{}
var _ agentMailboxBinder = (*ACPMailboxRegistry)(nil)
var _ agentMailboxBinder = SupervisorMailboxes{}
