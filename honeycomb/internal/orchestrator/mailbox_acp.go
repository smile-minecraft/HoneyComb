package orchestrator

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
)

// DefaultACPMailboxCapacity is the number of session messages one ACP session
// may have waiting for its turn. The bound exists for the same reason a bot
// mailbox is bounded: the router hands a message over from inside the GenUI
// runtime lock, so Deliver answers at once and refuses a full mailbox with
// denied instead of waiting for room.
const DefaultACPMailboxCapacity = 16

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
	registry  *ACPMailboxRegistry
	host      acp.SessionHost
	sessionID string
	turn      *turnGate

	queue  chan SessionMessage
	ctx    context.Context
	cancel context.CancelFunc

	mu        sync.Mutex
	closed    bool
	applied   int
	failed    int
	lastError string
}

// newACPMailbox builds the mailbox of one session without starting its worker.
func newACPMailbox(registry *ACPMailboxRegistry, host acp.SessionHost, sessionID string, turn *turnGate, capacity int) *ACPMailbox {
	if capacity <= 0 {
		capacity = DefaultACPMailboxCapacity
	}
	if turn == nil {
		turn = newTurnGate()
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &ACPMailbox{
		registry:  registry,
		host:      host,
		sessionID: sessionID,
		turn:      turn,
		queue:     make(chan SessionMessage, capacity),
		ctx:       ctx,
		cancel:    cancel,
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
	closed := m.closed
	m.mu.Unlock()
	if closed {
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

// start launches the worker that drains the queue of the session. The worker
// ends when the mailbox is stopped: stop cancels the context of the turns, and
// a turn that outlives the mailbox gives up on it instead of answering into a
// session nobody waits for any more.
func (m *ACPMailbox) start() { go m.run() }

// run drains the queue one message at a time. The turn of a message runs on the
// worker, never on the caller of Deliver, so a prompt that takes minutes cannot
// stall the GenUI runtime.
func (m *ACPMailbox) run() {
	for {
		select {
		case <-m.ctx.Done():
			return
		case msg := <-m.queue:
			if err := m.apply(msg); err != nil {
				// The session stopped taking turns. Withdrawing the mailbox
				// leaves the router on the L1 bot of the session, which rebuilds
				// the provider session instead of losing the next message here
				// against a session that no longer answers.
				m.registry.withdraw(m.sessionID, m)
				return
			}
		}
	}
}

// apply runs one queued message as a turn of this session.
func (m *ACPMailbox) apply(msg SessionMessage) error {
	if err := m.turn.acquire(m.ctx); err != nil {
		m.record(err)
		return err
	}
	defer m.turn.release()
	if _, err := m.host.Prompt(m.ctx, m.sessionID, strings.TrimSpace(msg.Text)); err != nil {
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

// stop closes the mailbox: it refuses every message from now on and cancels the
// turn in flight. It never waits for the worker, because the worker is the one
// that calls it when a turn fails.
func (m *ACPMailbox) stop() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	m.mu.Unlock()
	m.cancel()
}

// ACPMailboxRegistry holds the mailbox of every live ACP session and dispatches
// one session message to the mailbox of the session it names.
//
// The router mounts one mailbox for the whole process rather than one per
// session, so the registry keys the mailboxes by the session id the session host
// handed out. A message whose session holds no mailbox is reported inactive: the
// router then falls back to the L1 bot of the session, which is the path that
// opens an ACP session in the first place.
type ACPMailboxRegistry struct {
	mu       sync.RWMutex
	sessions map[string]*ACPMailbox
}

// NewACPMailboxRegistry builds an empty registry.
func NewACPMailboxRegistry() *ACPMailboxRegistry {
	return &ACPMailboxRegistry{sessions: make(map[string]*ACPMailbox)}
}

// OpenMailbox binds a mailbox to one live session and starts the worker that
// drains it. The session id names one session, so a registry that already holds
// a mailbox for it reports that mailbox: two mailboxes on one session would race
// each other for the turns of the same provider session.
func (r *ACPMailboxRegistry) OpenMailbox(host acp.SessionHost, sessionID string, turn *turnGate, capacity int) *ACPMailbox {
	if host == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if live, ok := r.sessions[sessionID]; ok {
		return live
	}
	mailbox := newACPMailbox(r, host, sessionID, turn, capacity)
	r.sessions[sessionID] = mailbox
	mailbox.start()
	return mailbox
}

// Close detaches the mailbox of one session and stops it. Closing a session the
// registry no longer holds closes nothing, so a late close can never detach the
// mailbox of another session.
func (r *ACPMailboxRegistry) Close(sessionID string) {
	r.mu.Lock()
	mailbox := r.sessions[sessionID]
	delete(r.sessions, sessionID)
	r.mu.Unlock()
	if mailbox != nil {
		mailbox.stop()
	}
}

// Mailbox reports the mailbox of one live session.
func (r *ACPMailboxRegistry) Mailbox(sessionID string) (*ACPMailbox, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	mailbox, ok := r.sessions[sessionID]
	return mailbox, ok
}

// Deliver implements AgentMailbox. A message whose session holds no mailbox is
// refused with ErrSessionInactive, which is the signal the router uses to fall
// back to the L1 bot of the session.
func (r *ACPMailboxRegistry) Deliver(ctx context.Context, msg SessionMessage) (AgentDelivery, error) {
	mailbox, ok := r.Mailbox(msg.SessionID)
	if !ok {
		return AgentDelivery{}, fmt.Errorf("%w: no ACP session %q is live", ErrSessionInactive, msg.SessionID)
	}
	return mailbox.Deliver(ctx, msg)
}

// withdraw detaches one mailbox whose session stopped taking turns. Only the
// mailbox that is still mounted is detached, so a mailbox that withdraws late
// never removes the mailbox that took its place.
func (r *ACPMailboxRegistry) withdraw(sessionID string, mailbox *ACPMailbox) {
	r.mu.Lock()
	if r.sessions[sessionID] == mailbox {
		delete(r.sessions, sessionID)
	}
	r.mu.Unlock()
	mailbox.stop()
}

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

// Deliver implements AgentMailbox.
func (m SupervisorMailboxes) Deliver(ctx context.Context, msg SessionMessage) (AgentDelivery, error) {
	if m.Supervisor == nil {
		return AgentDelivery{}, fmt.Errorf("%w: no supervision tree holds ACP sessions", ErrSessionInactive)
	}
	sup := m.Supervisor()
	if sup == nil {
		return AgentDelivery{}, fmt.Errorf("%w: no supervision tree holds ACP sessions", ErrSessionInactive)
	}
	registry := sup.Mailboxes()
	if registry == nil {
		return AgentDelivery{}, fmt.Errorf("%w: no supervision tree holds ACP sessions", ErrSessionInactive)
	}
	return registry.Deliver(ctx, msg)
}

var _ AgentMailbox = (*ACPMailboxRegistry)(nil)
var _ AgentMailbox = (*ACPMailbox)(nil)
var _ AgentMailbox = SupervisorMailboxes{}
