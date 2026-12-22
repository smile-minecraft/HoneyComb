package pty

import (
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"sync/atomic"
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
	// EventExit is the final event; the events channel closes after it.
	EventExit EventKind = "exit"
)

// Event is one item streamed from a Session.
type Event struct {
	Kind     EventKind
	Data     []byte
	Title    string
	ExitCode int
	Err      error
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
	events chan Event
	done   chan struct{}

	closeOnce sync.Once
	parser    *OSCParser

	mu       sync.RWMutex
	title    string
	exitCode int
	waitErr  error
}

func (s *Session) ID() string { return s.id }

// Events returns the stream of output, title, and exit events. The channel
// is closed after the final EventExit event.
func (s *Session) Events() <-chan Event { return s.events }

// Title returns the most recent window title reported by the process.
func (s *Session) Title() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.title
}

// Write sends input bytes to the process's terminal.
func (s *Session) Write(p []byte) (int, error) {
	select {
	case <-s.done:
		return 0, ErrClosed
	default:
	}
	return s.handle.Write(p)
}

// Resize changes the terminal size in character cells.
func (s *Session) Resize(cols, rows uint16) error {
	if cols == 0 || rows == 0 {
		return errors.New("pty: cols and rows must be positive")
	}
	select {
	case <-s.done:
		return ErrClosed
	default:
	}
	return s.handle.Resize(cols, rows)
}

// Close terminates the session: the terminal is closed and the process is
// killed if it is still running.
func (s *Session) Close() error {
	var err error
	s.closeOnce.Do(func() {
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

func (s *Session) emit(ev Event) {
	// Never block the reader/wait loop on a slow or detached consumer;
	// otherwise done never closes and Wait/Close hang indefinitely.
	select {
	case s.events <- ev:
	default:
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
			out, titles := s.parser.Feed(buf[:n])
			for _, t := range titles {
				s.mu.Lock()
				s.title = t
				s.mu.Unlock()
				s.emit(Event{Kind: EventTitle, Title: t})
			}
			if len(out) > 0 {
				cp := make([]byte, len(out))
				copy(cp, out)
				s.emit(Event{Kind: EventOutput, Data: cp})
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
	s.emit(Event{Kind: EventExit, ExitCode: res.code, Err: res.err})
	close(s.events)
	close(s.done)
}

// Manager owns a set of live PTY sessions.
type Manager struct {
	mu       sync.Mutex
	sessions map[string]*Session
	counter  atomic.Int64
}

// NewManager returns an empty session manager.
func NewManager() *Manager {
	return &Manager{sessions: make(map[string]*Session)}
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
	handle, waitFn, err := startPTY(cmd, cols, rows)
	if err != nil {
		return nil, fmt.Errorf("pty: start %q: %w", req.Command, err)
	}
	id := fmt.Sprintf("pty-%d", m.counter.Add(1))
	s := &Session{
		id:     id,
		cmd:    cmd,
		handle: handle,
		events: make(chan Event, 128),
		done:   make(chan struct{}),
		parser: NewOSCParser(),
	}
	m.mu.Lock()
	m.sessions[id] = s
	m.mu.Unlock()
	go s.run(waitFn)
	return s, nil
}

// Session returns the session with the given id, if tracked.
func (m *Manager) Session(id string) (*Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	return s, ok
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
