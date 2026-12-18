package capbroker

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// recordedCall captures one upstream tool invocation.
type recordedCall struct {
	Tool string
	Args map[string]any
}

// mockUpstream is an in-process Upstream implementation. No external process is
// ever started by the test suite.
type mockUpstream struct {
	mu         sync.Mutex
	spec       protocol.MCPServerSpec
	tools      []ToolDescriptor
	calls      []recordedCall
	listCalls  int
	pingCount  int
	closeCount int
	pingErr    error
	listErr    error
	callErr    error
	handler    func(name string, args map[string]any) (ToolResult, error)
}

func newMockUpstream(spec protocol.MCPServerSpec, tools []ToolDescriptor) *mockUpstream {
	return &mockUpstream{spec: spec, tools: tools}
}

func (m *mockUpstream) ListTools(context.Context) ([]ToolDescriptor, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listCalls++
	if m.listErr != nil {
		return nil, m.listErr
	}
	return append([]ToolDescriptor(nil), m.tools...), nil
}

func (m *mockUpstream) CallTool(_ context.Context, name string, args map[string]any) (ToolResult, error) {
	m.mu.Lock()
	m.calls = append(m.calls, recordedCall{Tool: name, Args: cloneArgs(args)})
	callErr := m.callErr
	handler := m.handler
	m.mu.Unlock()
	if callErr != nil {
		return ToolResult{}, callErr
	}
	if handler != nil {
		return handler(name, args)
	}
	return TextResult("ok:" + name), nil
}

func (m *mockUpstream) Ping(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pingCount++
	return m.pingErr
}

func (m *mockUpstream) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closeCount++
	return nil
}

func (m *mockUpstream) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.calls)
}

func (m *mockUpstream) lastCall() (recordedCall, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.calls) == 0 {
		return recordedCall{}, false
	}
	return m.calls[len(m.calls)-1], true
}

func (m *mockUpstream) pingCountValue() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pingCount
}

func (m *mockUpstream) closeCountValue() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closeCount
}

func (m *mockUpstream) listCountValue() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listCalls
}

func (m *mockUpstream) setPingErr(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pingErr = err
}

func (m *mockUpstream) setCallErr(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.callErr = err
}

func (m *mockUpstream) setListErr(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listErr = err
}

// mockLauncher is a Launcher that hands out mock upstreams.
type mockLauncher struct {
	mu        sync.Mutex
	attempts  int
	launches  int
	failNext  int
	failAll   bool
	tools     map[string][]ToolDescriptor
	created   []*mockUpstream
	configure func(attempt int, upstream *mockUpstream)
}

func newMockLauncher(tools map[string][]ToolDescriptor) *mockLauncher {
	return &mockLauncher{tools: tools}
}

func (l *mockLauncher) Launch(_ context.Context, spec protocol.MCPServerSpec) (Upstream, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.attempts++
	if l.failAll || l.failNext > 0 {
		if l.failNext > 0 {
			l.failNext--
		}
		return nil, errors.New("mock launcher: transport unavailable")
	}
	l.launches++
	upstream := newMockUpstream(spec, l.tools[spec.Name])
	if l.configure != nil {
		l.configure(l.launches, upstream)
	}
	l.created = append(l.created, upstream)
	return upstream, nil
}

func (l *mockLauncher) attemptCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.attempts
}

func (l *mockLauncher) launchCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.launches
}

func (l *mockLauncher) upstreams() []*mockUpstream {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]*mockUpstream(nil), l.created...)
}

func (l *mockLauncher) firstUpstream() *mockUpstream {
	upstreams := l.upstreams()
	if len(upstreams) == 0 {
		return nil
	}
	return upstreams[0]
}

// recordingSink captures audit events.
type recordingSink struct {
	mu     sync.Mutex
	events []protocol.Event
	err    error
}

func (s *recordingSink) EmitEvent(_ context.Context, ev protocol.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
	return s.err
}

func (s *recordingSink) snapshot() []protocol.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]protocol.Event(nil), s.events...)
}

func (s *recordingSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.events)
}

func (s *recordingSink) byKind(kind string) []protocol.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]protocol.Event, 0, len(s.events))
	for _, ev := range s.events {
		if ev.Kind == kind {
			out = append(out, ev)
		}
	}
	return out
}

func cloneArgs(args map[string]any) map[string]any {
	out := make(map[string]any, len(args))
	for key, value := range args {
		out[key] = value
	}
	return out
}

func boolPtr(value bool) *bool { return &value }

// testSpec builds a validated server spec for tests.
func testSpec(t *testing.T, name string, scopes []string, readOnly bool) protocol.MCPServerSpec {
	t.Helper()
	spec := protocol.MCPServerSpec{
		Name:     name,
		Command:  "mock-upstream",
		Scopes:   scopes,
		ReadOnly: readOnly,
	}
	if err := spec.Validate(); err != nil {
		t.Fatalf("test spec %q is invalid: %v", name, err)
	}
	return spec
}

// newTestPool builds a pool over specs with fast backoff for tests.
func newTestPool(t *testing.T, launcher Launcher, specs []protocol.MCPServerSpec, opts ...PoolOption) *Pool {
	t.Helper()
	base := []PoolOption{WithBaseBackoff(time.Millisecond), WithMaxBackoff(2 * time.Millisecond), WithMaxAttempts(3)}
	pool, err := NewPool(launcher, specs, append(base, opts...)...)
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	return pool
}
