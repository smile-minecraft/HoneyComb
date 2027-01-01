package pty

import (
	"bytes"
	"io"
	"os/exec"
	"sync"
	"testing"
	"time"
)

// fakeTerminal stands in for a platform pseudo-terminal so the session
// lifecycle can be tested without a real process: Read drains the produced
// chunks and then waits, wait reports the configured exit code once the fake
// process ended or the terminal was closed.
type fakeTerminal struct {
	mu      sync.Mutex
	produce [][]byte
	input   []byte
	resizes int

	ended     chan struct{}
	closed    chan struct{}
	exitOnce  sync.Once
	closeOnce sync.Once
	exitCode  int
}

func newFakeTerminal(exitCode int) *fakeTerminal {
	return &fakeTerminal{
		ended:    make(chan struct{}),
		closed:   make(chan struct{}),
		exitCode: exitCode,
	}
}

// produceOutput queues terminal output for the reader to pick up.
func (f *fakeTerminal) produceOutput(p []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.produce = append(f.produce, p)
}

// exit ends the fake process the way a natural exit does: the terminal itself
// stays open, only the process goes away.
func (f *fakeTerminal) exit() {
	f.exitOnce.Do(func() { close(f.ended) })
}

// written reports the input the session sent to the terminal.
func (f *fakeTerminal) written() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return string(f.input)
}

func (f *fakeTerminal) Read(p []byte) (int, error) {
	f.mu.Lock()
	if len(f.produce) > 0 {
		n := copy(p, f.produce[0])
		if n == len(f.produce[0]) {
			f.produce = f.produce[1:]
		} else {
			f.produce[0] = f.produce[0][n:]
		}
		f.mu.Unlock()
		return n, nil
	}
	f.mu.Unlock()
	select {
	case <-f.closed:
	case <-f.ended:
	}
	return 0, io.EOF
}

func (f *fakeTerminal) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.input = append(f.input, p...)
	return len(p), nil
}

func (f *fakeTerminal) Close() error {
	f.closeOnce.Do(func() { close(f.closed) })
	return nil
}

func (f *fakeTerminal) Resize(cols, rows uint16) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resizes++
	return nil
}

func (f *fakeTerminal) wait() (int, error) {
	select {
	case <-f.ended:
	case <-f.closed:
	}
	return f.exitCode, nil
}

// newFakeManager returns a Manager whose sessions run on the given fake
// terminals, handed out in order.
func newFakeManager(t *testing.T, terms ...*fakeTerminal) *Manager {
	t.Helper()
	m := NewManager()
	next := 0
	m.mu.Lock()
	m.start = func(cmd *exec.Cmd, cols, rows uint16) (ptyHandle, func() (int, error), error) {
		if next >= len(terms) {
			return nil, nil, io.EOF
		}
		term := terms[next]
		next++
		return term, term.wait, nil
	}
	m.mu.Unlock()
	t.Cleanup(m.CloseAll)
	return m
}

// waitFor fails the test unless cond becomes true before the deadline.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestSlowConsumerKeepsExitEventAndCountsDroppedOutput proves that a consumer
// which stops reading costs the session output but never the exit event, and
// that every lost byte is accounted for both in band and on the session.
func TestSlowConsumerKeepsExitEventAndCountsDroppedOutput(t *testing.T) {
	const (
		chunkSize = 4096
		chunks    = 1024
	)
	term := newFakeTerminal(0)
	for i := 0; i < chunks; i++ {
		term.produceOutput(bytes.Repeat([]byte{byte('a' + i%26)}, chunkSize))
	}
	m := newFakeManager(t, term)
	s, err := m.Start(StartRequest{Command: "fake-shell"})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	// Nobody reads while the terminal floods several megabytes of output.
	term.exit()

	// The process ending does not wait for the consumer that walked away.
	code, waitErr := s.Wait()
	if waitErr != nil || code != 0 {
		t.Fatalf("Wait = %d, %v; want 0, nil", code, waitErr)
	}

	var (
		delivered int64
		reported  int64
		hints     int
	)
	deadline := time.After(10 * time.Second)
	for exited := false; !exited; {
		select {
		case ev, ok := <-s.Events():
			if !ok {
				t.Fatal("events closed before the exit event")
			}
			switch ev.Kind {
			case EventOutput:
				delivered += int64(len(ev.Data))
			case EventTruncated:
				hints++
				if ev.Dropped <= 0 {
					t.Fatalf("EventTruncated carried Dropped = %d, want the lost bytes", ev.Dropped)
				}
				reported += ev.Dropped
			case EventExit:
				exited = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for the exit event")
		}
	}

	if delivered == 0 {
		t.Fatal("no output was delivered at all")
	}
	if hints == 0 {
		t.Fatal("output was dropped without an EventTruncated hint")
	}
	total := int64(chunks * chunkSize)
	if got := delivered + reported; got != total {
		t.Fatalf("delivered %d + reported dropped %d = %d, want %d", delivered, reported, got, total)
	}
	if dropped := s.Dropped(); dropped != reported {
		t.Fatalf("Dropped() = %d, want %d (the bytes the hints reported)", dropped, reported)
	}

	select {
	case ev, ok := <-s.Events():
		if ok {
			t.Fatalf("event %q arrived after the exit event", ev.Kind)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("events channel stayed open after the exit event")
	}
}

// TestNaturalExitForgetsSessionAndRunsOnExit proves that a session whose
// process ends on its own leaves the Manager and reports itself to OnExit.
func TestNaturalExitForgetsSessionAndRunsOnExit(t *testing.T) {
	term := newFakeTerminal(7)
	m := newFakeManager(t, term)
	exits := make(chan *Session, 4)
	m.SetOnExit(func(s *Session) { exits <- s })

	s, err := m.Start(StartRequest{Command: "fake-shell"})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	id := s.ID()
	if _, ok := m.Session(id); !ok {
		t.Fatalf("session %q is not tracked after start", id)
	}

	term.exit()

	select {
	case got := <-exits:
		if got.ID() != id {
			t.Fatalf("OnExit saw session %q, want %q", got.ID(), id)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("OnExit was not called when the process ended")
	}
	if _, ok := m.Session(id); ok {
		t.Fatalf("session %q is still tracked after its process ended", id)
	}
	code, waitErr := s.Wait()
	if waitErr != nil || code != 7 {
		t.Fatalf("Wait = %d, %v; want 7, nil", code, waitErr)
	}

	// The exit event still reaches the consumer after the bookkeeping.
	var exit Event
	for got := false; !got; {
		select {
		case ev, ok := <-s.Events():
			if !ok {
				t.Fatal("events closed without an exit event")
			}
			if ev.Kind == EventExit {
				exit, got = ev, true
			}
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for the exit event")
		}
	}
	if exit.ExitCode != 7 {
		t.Fatalf("exit event code = %d, want 7", exit.ExitCode)
	}

	select {
	case extra := <-exits:
		t.Fatalf("OnExit ran again for session %q", extra.ID())
	case <-time.After(50 * time.Millisecond):
	}
}

// TestNaturalExitRaceKeepsExitEvent repeats natural exits for a fixed span so
// the pump is caught ending while it sits between queue operations. A pump
// that reads the queue and then asks separately whether it is sealed can miss
// the exit event pushed just before the seal: its empty take sees nothing, the
// seal lands before its check, and it closes events without the exit. The loop
// runs by time rather than by a fixed count so a slow CI host still finishes
// quickly, while every single exit has to deliver its exit event right away.
func TestNaturalExitRaceKeepsExitEvent(t *testing.T) {
	const span = time.Second
	stop := time.Now().Add(span)
	guard := time.NewTimer(30 * time.Second)
	defer guard.Stop()
	for i := 0; i == 0 || time.Now().Before(stop); i++ {
		term := newFakeTerminal(7)
		m := NewManager()
		m.start = func(*exec.Cmd, uint16, uint16) (ptyHandle, func() (int, error), error) {
			return term, term.wait, nil
		}
		s, err := m.Start(StartRequest{Command: "fake-shell"})
		if err != nil {
			t.Fatalf("iteration %d: start: %v", i, err)
		}
		term.exit()
		var exit Event
		for got := false; !got; {
			select {
			case ev, ok := <-s.Events():
				if !ok {
					t.Fatalf("iteration %d: events closed without an exit event", i)
				}
				if ev.Kind == EventExit {
					exit, got = ev, true
				}
			case <-guard.C:
				t.Fatalf("iteration %d: timed out waiting for the exit event", i)
			}
		}
		if exit.ExitCode != 7 {
			t.Fatalf("iteration %d: exit event code = %d, want 7", i, exit.ExitCode)
		}
	}
}

// TestReapClosesIdleSessionsOnly proves that Reap collects quiet sessions past
// IdleTimeout and leaves a freshly active one alone.
func TestReapClosesIdleSessionsOnly(t *testing.T) {
	const timeout = 200 * time.Millisecond
	idleTerm := newFakeTerminal(0)
	busyTerm := newFakeTerminal(0)
	m := newFakeManager(t, idleTerm, busyTerm)
	m.SetIdleTimeout(timeout)
	exits := make(chan *Session, 4)
	m.SetOnExit(func(s *Session) { exits <- s })

	idle, err := m.Start(StartRequest{Command: "fake-idle"})
	if err != nil {
		t.Fatalf("start idle: %v", err)
	}
	if n := m.Reap(); n != 0 {
		t.Fatalf("Reap before the timeout closed %d sessions, want 0", n)
	}

	time.Sleep(timeout + 100*time.Millisecond)
	busy, err := m.Start(StartRequest{Command: "fake-busy"})
	if err != nil {
		t.Fatalf("start busy: %v", err)
	}

	if n := m.Reap(); n != 1 {
		t.Fatalf("Reap closed %d sessions, want 1", n)
	}
	if _, ok := m.Session(idle.ID()); ok {
		t.Fatalf("idle session %q is still tracked after Reap", idle.ID())
	}
	if _, ok := m.Session(busy.ID()); !ok {
		t.Fatalf("active session %q was reaped before its idle timeout", busy.ID())
	}

	select {
	case got := <-exits:
		if got.ID() != idle.ID() {
			t.Fatalf("OnExit saw session %q, want the reaped %q", got.ID(), idle.ID())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the reaped session never reported its exit")
	}
	select {
	case got := <-exits:
		t.Fatalf("OnExit ran for the active session %q", got.ID())
	default:
	}
}

// TestReapWithoutIdleTimeoutKeepsSessions proves idle collection is opt-in.
func TestReapWithoutIdleTimeoutKeepsSessions(t *testing.T) {
	term := newFakeTerminal(0)
	m := newFakeManager(t, term)
	s, err := m.Start(StartRequest{Command: "fake-shell"})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if n := m.Reap(); n != 0 {
		t.Fatalf("Reap with no IdleTimeout closed %d sessions, want 0", n)
	}
	if _, ok := m.Session(s.ID()); !ok {
		t.Fatal("session was forgotten without an IdleTimeout")
	}
}

// TestSessionActivityKeepsIdleSessionAlive proves input counts as activity, so
// a shell a caller is using is never reaped.
func TestSessionActivityKeepsIdleSessionAlive(t *testing.T) {
	const timeout = 300 * time.Millisecond
	term := newFakeTerminal(0)
	m := newFakeManager(t, term)
	m.SetIdleTimeout(timeout)

	s, err := m.Start(StartRequest{Command: "fake-shell"})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := s.Write([]byte("echo hi\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if term.written() != "echo hi\n" {
		t.Fatalf("terminal received %q, want %q", term.written(), "echo hi\n")
	}
	if err := s.Resize(100, 30); err != nil {
		t.Fatalf("resize: %v", err)
	}
	// Past the timeout since Start, but only ~100ms since the last activity.
	time.Sleep(200 * time.Millisecond)
	if n := m.Reap(); n != 0 {
		t.Fatalf("Reap closed %d active sessions, want 0", n)
	}
	if _, ok := m.Session(s.ID()); !ok {
		t.Fatal("an active session was reaped")
	}
}

// TestCloseReleasesUnreadEvents proves that closing a session whose consumer
// stopped reading ends the events stream instead of leaving it parked.
func TestCloseReleasesUnreadEvents(t *testing.T) {
	const (
		chunkSize = 4096
		chunks    = 512
	)
	term := newFakeTerminal(0)
	for i := 0; i < chunks; i++ {
		term.produceOutput(bytes.Repeat([]byte{'z'}, chunkSize))
	}
	m := newFakeManager(t, term)
	s, err := m.Start(StartRequest{Command: "fake-shell"})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	// Wait until the flood overflowed the queue: the pump is now waiting for a
	// consumer that is not there.
	waitFor(t, "the queue to overflow", func() bool { return s.Dropped() > 0 })

	if err := m.Close(s.ID()); err != nil {
		t.Fatalf("close: %v", err)
	}
	deadline := time.After(10 * time.Second)
	for closed := false; !closed; {
		select {
		case _, ok := <-s.Events():
			closed = !ok
		case <-deadline:
			t.Fatal("events channel stayed open after Close")
		}
	}
	if _, err := s.Write([]byte("x")); err != ErrClosed {
		t.Fatalf("Write after Close = %v, want ErrClosed", err)
	}
	if got := s.Dropped(); got == 0 {
		t.Fatal("Dropped() = 0, want the unread bytes to be counted")
	}
}
