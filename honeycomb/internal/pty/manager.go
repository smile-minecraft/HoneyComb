package pty

import (
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"
)

// ErrClosed is returned by Write and Resize after a session has finished.
var ErrClosed = errors.New("pty: session is closed")

// EventKind classifies a Session event.
type EventKind string

const (
	// EventOutput carries raw terminal output bytes (OSC sequences removed).
	EventOutput EventKind = "output"
	// EventTitle is emitted when the process sets the window title via OSC.
	EventTitle EventKind = "title"
	// EventTruncated reports output that was discarded because the consumer did
	// not keep up. Dropped counts the lost bytes, so a consumer can tell a gap
	// in the stream from a terminal that simply went quiet.
	EventTruncated EventKind = "truncated"
	// EventExit is the final event; the events channel closes after it. It is
	// never dropped, however slow the consumer is.
	EventExit EventKind = "exit"
)

// Event is one item streamed from a Session.
type Event struct {
	Kind     EventKind
	Data     []byte
	Title    string
	ExitCode int
	Err      error
	// Dropped is the number of output bytes lost before this event. It is set
	// on EventTruncated and left zero on every other event.
	Dropped int64
}

// StartRequest describes a process to run on a pseudo-terminal.
type StartRequest struct {
	Command string
	Args    []string
	Dir     string
	Env     []string
	Cols    uint16
	Rows    uint16
}

// ptyHandle abstracts the platform pseudo-terminal. waitFn blocks until the
// process exits and reports its exit code.
type ptyHandle interface {
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	Close() error
	Resize(cols, rows uint16) error
}

// Session is one running process attached to a pseudo-terminal.
type Session struct {
	id     string
	cmd    *exec.Cmd
	handle ptyHandle

	manager *Manager

	events chan Event
	done   chan struct{}
	// closing is closed when a caller ends the session, releasing a delivery
	// that a departed consumer never picks up.
	closing chan struct{}

	closeOnce sync.Once
	parser    *OSCParser
	queue     *eventQueue

	dropped    atomic.Int64
	lastActive atomic.Int64

	mu       sync.RWMutex
	title    string
	exitCode int
	waitErr  error
}

func (s *Session) ID() string { return s.id }

// Events returns the stream of output, title, truncation, and exit events. The
// channel is closed after the final EventExit event.
func (s *Session) Events() <-chan Event { return s.events }

// Title returns the most recent window title reported by the process.
func (s *Session) Title() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.title
}

// Dropped returns how many bytes of terminal output the session discarded
// because its consumer could not keep up. Zero means every byte the process
// wrote reached the consumer; a non-zero value is also announced in band by an
// EventTruncated carrying the per-gap count.
func (s *Session) Dropped() int64 { return s.dropped.Load() }

// LastActivity returns the last time the session saw terminal activity: output
// from the process, or input and resize requests from a caller.
func (s *Session) LastActivity() time.Time {
	nanos := s.lastActive.Load()
	if nanos == 0 {
		return time.Time{}
	}
	return time.Unix(0, nanos)
}

// touch records terminal activity, which keeps the session out of IdleTimeout.
func (s *Session) touch() { s.lastActive.Store(time.Now().UnixNano()) }

// idleFor reports how long the session has been without activity at now.
func (s *Session) idleFor(now time.Time) time.Duration {
	last := s.lastActive.Load()
	if last == 0 {
		return 0
	}
	idle := now.Sub(time.Unix(0, last))
	if idle < 0 {
		return 0
	}
	return idle
}

// ended reports whether the terminal stopped taking input: the process exited
// or a caller closed the session.
func (s *Session) ended() bool {
	select {
	case <-s.done:
		return true
	default:
	}
	select {
	case <-s.closing:
		return true
	default:
	}
	return false
}

// Write sends input bytes to the process's terminal.
func (s *Session) Write(p []byte) (int, error) {
	if s.ended() {
		return 0, ErrClosed
	}
	n, err := s.handle.Write(p)
	if n > 0 {
		s.touch()
	}
	return n, err
}

// Resize changes the terminal size in character cells.
func (s *Session) Resize(cols, rows uint16) error {
	if cols == 0 || rows == 0 {
		return errors.New("pty: cols and rows must be positive")
	}
	if s.ended() {
		return ErrClosed
	}
	if err := s.handle.Resize(cols, rows); err != nil {
		return err
	}
	s.touch()
	return nil
}

// Close terminates the session: the terminal is closed and the process is
// killed if it is still running. A consumer that is no longer reading loses
// whatever was still queued, and those bytes are counted by Dropped rather than
// going missing silently.
func (s *Session) Close() error {
	var err error
	s.closeOnce.Do(func() {
		// Wake a delivery parked on a consumer that left, and let the pump see
		// that nothing more will arrive.
		close(s.closing)
		s.queue.seal()
		err = s.handle.Close()
		if s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
		}
	})
	return err
}

// Wait blocks until the process exits and returns its exit code.
func (s *Session) Wait() (int, error) {
	<-s.done
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.exitCode, s.waitErr
}

// enqueue hands an event to the bounded queue and counts whatever the queue had
// to drop.
func (s *Session) enqueue(ev Event) {
	if !s.queue.push(ev) {
		s.dropped.Add(int64(len(ev.Data)))
	}
}

// deliver hands ev to the consumer, waiting for it when the consumer is behind:
// an attached reader therefore slows the terminal down instead of losing
// output. Only a Close by a caller releases a delivery nobody is waiting for.
func (s *Session) deliver(ev Event) bool {
	select {
	case s.events <- ev:
		return true
	default:
	}
	select {
	case s.events <- ev:
		return true
	case <-s.closing:
		return false
	}
}

// pump feeds the events channel from the queue and closes it once the exit
// event has been delivered.
func (s *Session) pump() {
	defer close(s.events)
	for {
		ev, dropped, ok := s.queue.take()
		if dropped > 0 {
			if !s.deliver(Event{Kind: EventTruncated, Dropped: dropped}) {
				s.dropped.Add(s.queue.discard())
				return
			}
		}
		if !ok {
			if s.queue.isSealed() {
				return
			}
			<-s.queue.ready
			continue
		}
		if !s.deliver(ev) {
			// The caller closed the session and nobody is reading: count what
			// is left instead of letting it disappear unaccounted for.
			s.dropped.Add(s.queue.discard())
			return
		}
		if ev.Kind == EventExit {
			return
		}
	}
}

func (s *Session) run(waitFn func() (int, error)) {
	// Wait for the process alongside the read loop. On ConPTY the output pipe
	// stays open after the client exits until the pseudo console is closed,
	// which the waiter does, so waiting after the read loop would never fire.
	type waitResult struct {
		code int
		err  error
	}
	waited := make(chan waitResult, 1)
	go func() {
		code, err := waitFn()
		waited <- waitResult{code: code, err: err}
	}()

	buf := make([]byte, 4096)
readLoop:
	for {
		n, err := s.handle.Read(buf)
		if n > 0 {
			s.touch()
			out, titles := s.parser.Feed(buf[:n])
			for _, t := range titles {
				s.mu.Lock()
				s.title = t
				s.mu.Unlock()
				s.enqueue(Event{Kind: EventTitle, Title: t})
			}
			if len(out) > 0 {
				cp := make([]byte, len(out))
				copy(cp, out)
				s.enqueue(Event{Kind: EventOutput, Data: cp})
			}
		}
		if err != nil {
			break readLoop
		}
	}
	res := <-waited
	s.mu.Lock()
	s.exitCode = res.code
	s.waitErr = res.err
	s.mu.Unlock()
	// The process is gone, so Wait and Write see that at once. The exit event
	// itself waits in the queue until the consumer reads it, however slow it is.
	close(s.done)
	s.enqueue(Event{Kind: EventExit, ExitCode: res.code, Err: res.err})
	s.queue.seal()
	if s.manager != nil {
		s.manager.sessionEnded(s)
	}
}

// Manager owns a set of live PTY sessions.
type Manager struct {
	// IdleTimeout, when positive, is how long a session may go without terminal
	// activity before Reap closes it. Zero, the default, never idles a session
	// out. Set it before the manager is shared, or through SetIdleTimeout.
	IdleTimeout time.Duration

	// OnExit, when set, is called once for every session whose process ended,
	// after the session has been removed from the Manager. It runs on the
	// goroutine that watched the process, so it must not block. Set it before
	// the manager is shared, or through SetOnExit.
	OnExit func(*Session)

	mu       sync.Mutex
	sessions map[string]*Session
	counter  atomic.Int64

	// start is the platform pseudo-terminal factory. Tests replace it to
	// exercise the session lifecycle without starting a real process.
	start func(cmd *exec.Cmd, cols, rows uint16) (ptyHandle, func() (int, error), error)
}

// NewManager returns an empty session manager.
func NewManager() *Manager {
	return &Manager{sessions: make(map[string]*Session)}
}

// SetIdleTimeout sets how long a session may stay idle before Reap closes it.
// A timeout of zero or less disables idle collection.
func (m *Manager) SetIdleTimeout(d time.Duration) {
	m.mu.Lock()
	m.IdleTimeout = d
	m.mu.Unlock()
}

// SetOnExit installs the callback run when a session's process ends.
func (m *Manager) SetOnExit(fn func(*Session)) {
	m.mu.Lock()
	m.OnExit = fn
	m.mu.Unlock()
}

// Start launches req.Command on a new pseudo-terminal.
func (m *Manager) Start(req StartRequest) (*Session, error) {
	if req.Command == "" {
		return nil, errors.New("pty: command is required")
	}
	cols, rows := req.Cols, req.Rows
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	cmd := exec.Command(req.Command, req.Args...)
	cmd.Dir = req.Dir
	cmd.Env = req.Env
	m.mu.Lock()
	start := m.start
	m.mu.Unlock()
	if start == nil {
		start = startPTY
	}
	handle, waitFn, err := start(cmd, cols, rows)
	if err != nil {
		return nil, fmt.Errorf("pty: start %q: %w", req.Command, err)
	}
	id := fmt.Sprintf("pty-%d", m.counter.Add(1))
	s := &Session{
		id:      id,
		cmd:     cmd,
		handle:  handle,
		manager: m,
		events:  make(chan Event, eventsChannelBuffer),
		done:    make(chan struct{}),
		closing: make(chan struct{}),
		parser:  NewOSCParser(),
		queue:   newEventQueue(),
	}
	s.touch()
	m.mu.Lock()
	m.sessions[id] = s
	m.mu.Unlock()
	go s.pump()
	go s.run(waitFn)
	return s, nil
}

// Session returns the session with the given id, if tracked. A session is
// tracked from Start until its process ends or a caller closes it.
func (m *Manager) Session(id string) (*Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	return s, ok
}

// sessionEnded forgets a session whose process ended and reports it to OnExit.
func (m *Manager) sessionEnded(s *Session) {
	m.mu.Lock()
	if tracked, ok := m.sessions[s.id]; ok && tracked == s {
		delete(m.sessions, s.id)
	}
	onExit := m.OnExit
	m.mu.Unlock()
	if onExit != nil {
		onExit(s)
	}
}

// Close terminates and forgets the session with the given id.
func (m *Manager) Close(id string) error {
	m.mu.Lock()
	s, ok := m.sessions[id]
	if ok {
		delete(m.sessions, id)
	}
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("pty: unknown session %q", id)
	}
	return s.Close()
}

// Reap closes every session that has been idle for at least IdleTimeout and
// returns how many it closed. A session counts as active while its process
// writes output or a caller writes input or resizes it, so a busy terminal is
// never collected. Reap does nothing while IdleTimeout is not positive; call it
// from a ticker to keep long-lived shells from piling up.
func (m *Manager) Reap() int {
	m.mu.Lock()
	timeout := m.IdleTimeout
	var expired []*Session
	if timeout > 0 {
		now := time.Now()
		for _, s := range m.sessions {
			if s.idleFor(now) >= timeout {
				expired = append(expired, s)
			}
		}
	}
	m.mu.Unlock()
	for _, s := range expired {
		_ = m.Close(s.id)
	}
	return len(expired)
}

// CloseAll terminates every tracked session.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	all := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		all = append(all, s)
	}
	m.sessions = make(map[string]*Session)
	m.mu.Unlock()
	for _, s := range all {
		_ = s.Close()
	}
}
