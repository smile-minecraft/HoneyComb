package agentsession

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
)

// Defaults of a manager.
const (
	// queueCapacity bounds the messages that wait behind a running turn.
	queueCapacity = 16
	// defaultIdleTimeout is how long an agent process survives without work.
	defaultIdleTimeout = 15 * time.Minute
	// defaultStopGrace is how long a stopped agent may take to end its turn
	// before its process is closed.
	defaultStopGrace = 10 * time.Second
	// defaultStartTimeout bounds starting an agent and opening a conversation.
	defaultStartTimeout = 90 * time.Second
	// stateInterval spaces the state updates of a streaming turn.
	stateInterval = 250 * time.Millisecond
)

// Config wires a manager.
type Config struct {
	Store    Store
	AgentFor AgentFor
	// LaunchFor says where the agent of a session runs. The session names the
	// agent that is about to start, also when it was left to the default.
	// Without LaunchFor every agent runs in the project folder.
	LaunchFor func(ctx context.Context, stored Session) (Launch, error)
	// OptionsSeen reports the options an agent describes once the picks of the
	// session are applied. It must not block.
	OptionsSeen func(stored Session, options []acp.ConfigOption)
	// Publish reports an update. It must not block.
	Publish func(topic Topic, sessionID string)
	// Announce reports a moment of a turn. It must not block.
	Announce func(sessionID, agentName string, moment Moment)
	// ClientOptions are the options every agent client carries.
	ClientOptions []acp.Option
	Now           func() time.Time

	IdleTimeout  time.Duration
	StopGrace    time.Duration
	StartTimeout time.Duration
}

// Manager owns the live agents of every session.
type Manager struct {
	cfg    Config
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu       sync.Mutex
	closed   bool
	sessions map[string]*session
	retired  map[string]struct{}
	// closing holds the sessions whose agent was told to stop and has not yet.
	closing map[string]*session
}

// New builds a manager. No agent starts before a message asks for one.
func New(cfg Config) (*Manager, error) {
	if cfg.Store == nil || cfg.AgentFor == nil {
		return nil, errors.New("agent sessions need a store and an agent resolver")
	}
	if cfg.LaunchFor == nil {
		cfg.LaunchFor = func(_ context.Context, stored Session) (Launch, error) {
			// A session that owns a working copy works there, so a project folder
			// is only the default.
			dir := stored.ProjectRoot
			if stored.WorkDir != "" {
				dir = stored.WorkDir
			}
			return Launch{WorkingDir: dir}, nil
		}
	}
	if cfg.OptionsSeen == nil {
		cfg.OptionsSeen = func(Session, []acp.ConfigOption) {}
	}
	if cfg.Publish == nil {
		cfg.Publish = func(Topic, string) {}
	}
	if cfg.Announce == nil {
		cfg.Announce = func(string, string, Moment) {}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = defaultIdleTimeout
	}
	if cfg.StopGrace <= 0 {
		cfg.StopGrace = defaultStopGrace
	}
	if cfg.StartTimeout <= 0 {
		cfg.StartTimeout = defaultStartTimeout
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{cfg: cfg, ctx: ctx, cancel: cancel, sessions: map[string]*session{}, retired: map[string]struct{}{}, closing: map[string]*session{}}, nil
}

// session returns the live side of a stored session, and starts its worker the
// first time it is asked for with start set.
func (m *Manager) session(id string, start bool) (*session, error) {
	if _, ok := m.cfg.Store.Session(id); !ok {
		return nil, ErrUnknownSession
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, ErrClosed
	}
	if _, gone := m.retired[id]; gone {
		return nil, ErrUnknownSession
	}
	live, ok := m.sessions[id]
	if !ok {
		live = newSession(m, id)
		m.sessions[id] = live
	}
	if start && !live.working {
		live.working = true
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			defer close(live.done)
			live.work()
		}()
	}
	return live, nil
}

// Deliver implements orchestrator.AgentMailbox: it queues one message for the
// agent of its session and returns at once. A context tagged with WithPromptID
// carries the stored message id the handoff leaves out by id.
func (m *Manager) Deliver(ctx context.Context, msg orchestrator.SessionMessage) (orchestrator.AgentDelivery, error) {
	live, err := m.session(msg.SessionID, true)
	switch {
	case errors.Is(err, ErrUnknownSession):
		return orchestrator.AgentDelivery{}, orchestrator.ErrSessionInactive
	case err != nil:
		return orchestrator.AgentDelivery{State: orchestrator.DeliveryDenied, Target: "agent", Message: err.Error()}, nil
	}
	if err := live.enqueue(queued{msg: msg, promptID: promptIDFrom(ctx), dispatched: dispatchedFrom(ctx)}); err != nil {
		return orchestrator.AgentDelivery{State: orchestrator.DeliveryDenied, Target: "agent", Message: err.Error()}, nil
	}
	return orchestrator.AgentDelivery{State: orchestrator.DeliveryQueued, Target: "agent"}, nil
}

// ImagesSupported reports whether the agent of a session takes images in a
// prompt, and whether that is known at all. It is known once an agent process
// of the session answered the handshake, which is what lets a caller refuse a
// message with images before storing it instead of failing the turn.
func (m *Manager) ImagesSupported(id string) (supported, known bool) {
	live, err := m.session(id, false)
	if err != nil {
		return false, false
	}
	return live.imagesInPrompt()
}

// State reports the live side of one session.
func (m *Manager) State(id string) (State, error) {
	live, err := m.session(id, false)
	if err != nil {
		return State{}, err
	}
	return live.state(), nil
}

// Cancel stops the running turn of a session and drops what waits behind it.
func (m *Manager) Cancel(id string) error {
	live, err := m.session(id, false)
	if err != nil {
		return err
	}
	return live.stop(false)
}

// CancelDispatched stops what the conversation that handed this one out asked
// for. From the moment the user writes into the session until the agent has
// answered, the turn is the user's and ErrUsersTurn is returned.
func (m *Manager) CancelDispatched(id string) error {
	live, err := m.session(id, false)
	if err != nil {
		return err
	}
	return live.stop(true)
}

// Reset starts the conversation of a session over, so a bot whose system
// prompt, agent, account or picks were changed answers in a new context at
// once. The turn that runs ends, the agent process goes, and the conversation
// the provider held is forgotten: the next message opens a new one, led by the
// launch of that moment, and nothing of the old one carries over. The stored
// transcript is left for the caller to keep or delete.
func (m *Manager) Reset(ctx context.Context, id string) error {
	live, err := m.session(id, true)
	if err != nil {
		return err
	}
	return live.startOver(ctx)
}

// Busy names the sessions whose agent is inside a turn or about to start one.
func (m *Manager) Busy() map[string]bool {
	m.mu.Lock()
	sessions := slices.Collect(maps.Values(m.sessions))
	m.mu.Unlock()
	busy := map[string]bool{}
	for _, live := range sessions {
		live.mu.Lock()
		if live.status.Busy() {
			busy[live.id] = true
		}
		live.mu.Unlock()
	}
	return busy
}

// Respond answers one question of the agent.
func (m *Manager) Respond(id, permissionID, choiceID string) error {
	live, err := m.session(id, false)
	if err != nil {
		return err
	}
	return live.respond(permissionID, choiceID)
}

// CloseSession stops the live agent of one session, drops what waits for it,
// and waits until its worker has returned. The stored transcript is left for
// the caller to delete. A closed session is retired: later deliveries are
// refused instead of starting an agent for a record that is going away.
func (m *Manager) CloseSession(ctx context.Context, id string) error {
	m.mu.Lock()
	live, ok := m.sessions[id]
	switch {
	case !ok:
		// Another call may be stopping it still: both wait for the same end.
		live = m.closing[id]
	case live.working:
		m.closing[id] = live
		delete(m.sessions, id)
	default:
		delete(m.sessions, id)
		live.cancel()
		live = nil
	}
	m.retired[id] = struct{}{}
	m.mu.Unlock()
	if live == nil {
		return nil
	}
	live.cancel()
	select {
	case <-live.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("stop the agent of session %s: %w", id, ctx.Err())
	}
}

// ForgetSession clears the retirement mark of a session whose stored record
// was deleted, so the same id can be opened again later, or of a session that
// stays after all, so its next message starts a fresh agent. A live session
// keeps its mark.
func (m *Manager) ForgetSession(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if closing := m.closing[id]; closing != nil {
		select {
		case <-closing.done:
			delete(m.closing, id)
		default:
			// The agent that was told to stop still runs: no other one starts
			// next to it, so the mark goes when it has ended.
			go func() {
				<-closing.done
				m.ForgetSession(id)
			}()
			return
		}
	}
	if _, live := m.sessions[id]; !live {
		delete(m.retired, id)
	}
}

// Close stops every agent and waits for the workers, or gives up with ctx.
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.cancel()
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("stop the agent sessions: %w", ctx.Err())
	}
}

// oneLine folds text into one line.
func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }
