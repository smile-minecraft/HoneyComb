package remote

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// mockStream serves a fixed list of events and then fails with a terminal
// error, or blocks until its context ends when block is set.
type mockStream struct {
	mu          sync.Mutex
	events      []protocol.Event
	terminal    error
	block       bool
	blocked     chan struct{}
	blockedOnce sync.Once
	closed      int
}

// Next returns the next scripted event.
func (s *mockStream) Next(ctx context.Context) (protocol.Event, error) {
	s.mu.Lock()
	if len(s.events) > 0 {
		event := s.events[0]
		s.events = s.events[1:]
		s.mu.Unlock()
		return event, nil
	}
	block := s.block
	blocked := s.blocked
	terminal := s.terminal
	s.mu.Unlock()
	if block {
		if blocked != nil {
			s.blockedOnce.Do(func() { close(blocked) })
		}
		<-ctx.Done()
		return protocol.Event{}, ctx.Err()
	}
	if terminal != nil {
		return protocol.Event{}, terminal
	}
	return protocol.Event{}, ErrStreamClosed
}

// Close records that the reconnector released the stream.
func (s *mockStream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed++
	return nil
}

// closedCount reports how often Close was called.
func (s *mockStream) closedCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// mockTransport hands out scripted streams and records every request.
type mockTransport struct {
	mu       sync.Mutex
	streams  []Stream
	openErrs []error
	opened   []StreamRequest
}

// Open returns the next scripted stream or error.
func (t *mockTransport) Open(_ context.Context, req StreamRequest) (Stream, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.opened = append(t.opened, req)
	index := len(t.opened) - 1
	if index < len(t.openErrs) && t.openErrs[index] != nil {
		return nil, t.openErrs[index]
	}
	if index < len(t.streams) && t.streams[index] != nil {
		return t.streams[index], nil
	}
	return &mockStream{terminal: ErrStreamClosed}, nil
}

// requests returns the recorded open requests.
func (t *mockTransport) requests() []StreamRequest {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]StreamRequest(nil), t.opened...)
}

// testToken returns a valid in-memory pairing credential.
func testToken(t *testing.T) AuthToken {
	t.Helper()
	token, err := NewAuthToken("pairing-session", "credential-token")
	if err != nil {
		t.Fatalf("NewAuthToken: %v", err)
	}
	return token
}

// testEndpoint returns a validated TLS endpoint.
func testEndpoint(t *testing.T) Endpoint {
	t.Helper()
	endpoint, err := ValidateEndpoint("wss://broker.tailnet.ts.net/stream", Policy{})
	if err != nil {
		t.Fatalf("ValidateEndpoint: %v", err)
	}
	return endpoint
}

func TestReconnectorDeduplicatesAndResumes(t *testing.T) {
	invalid := protocol.Event{Seq: 9, EventID: "evt-invalid", CreatedAt: testTime}
	transport := &mockTransport{streams: []Stream{
		&mockStream{events: []protocol.Event{
			testEvent(t, 1, "work.created"),
			testEvent(t, 2, "work.updated"),
			testEvent(t, 2, "work.updated"),
			invalid,
		}, terminal: io.EOF},
		&mockStream{events: []protocol.Event{
			testEvent(t, 2, "work.updated"),
			testEvent(t, 3, "work.updated"),
		}, terminal: ErrStreamClosed},
	}}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var seqs []int64
	var delays []time.Duration
	handler := func(event protocol.Event) error {
		mu.Lock()
		defer mu.Unlock()
		seqs = append(seqs, event.Seq)
		return nil
	}
	sleep := func(ctx context.Context, delay time.Duration) error {
		mu.Lock()
		delays = append(delays, delay)
		calls := len(delays)
		mu.Unlock()
		if calls == 2 {
			cancel()
		}
		return ctx.Err()
	}

	reconnector, err := NewReconnector(transport, testEndpoint(t), testToken(t),
		WithBackoff(Backoff{Base: time.Millisecond, Max: 5 * time.Millisecond, Multiplier: 2}),
		WithHandler(handler),
		WithSleep(sleep),
	)
	if err != nil {
		t.Fatalf("NewReconnector: %v", err)
	}
	if err := reconnector.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}

	mu.Lock()
	gotSeqs := append([]int64(nil), seqs...)
	gotDelays := append([]time.Duration(nil), delays...)
	mu.Unlock()
	if len(gotSeqs) != 3 || gotSeqs[0] != 1 || gotSeqs[1] != 2 || gotSeqs[2] != 3 {
		t.Fatalf("delivered sequences = %v, want [1 2 3]", gotSeqs)
	}
	if len(gotDelays) != 2 {
		t.Fatalf("backoff waits = %v, want 2 entries", gotDelays)
	}
	if gotDelays[0] != time.Millisecond || gotDelays[1] != time.Millisecond {
		t.Fatalf("backoff waits = %v, want the base delay for a session that made progress", gotDelays)
	}

	stats := reconnector.Stats()
	if stats.LastSeq != 3 {
		t.Errorf("LastSeq = %d, want 3", stats.LastSeq)
	}
	if stats.Delivered != 3 {
		t.Errorf("Delivered = %d, want 3", stats.Delivered)
	}
	if stats.Duplicates != 2 {
		t.Errorf("Duplicates = %d, want 2", stats.Duplicates)
	}
	if stats.Rejected != 1 {
		t.Errorf("Rejected = %d, want 1", stats.Rejected)
	}
	if stats.Reconnects != 2 {
		t.Errorf("Reconnects = %d, want 2", stats.Reconnects)
	}

	requests := transport.requests()
	if len(requests) != 2 {
		t.Fatalf("open attempts = %d, want 2", len(requests))
	}
	if requests[0].LastSeq != 0 {
		t.Errorf("first subscription LastSeq = %d, want 0", requests[0].LastSeq)
	}
	if requests[1].LastSeq != 2 {
		t.Errorf("resubscription LastSeq = %d, want 2", requests[1].LastSeq)
	}
	if requests[1].Endpoint != testEndpoint(t) {
		t.Errorf("resubscription endpoint = %q, want the configured endpoint", requests[1].Endpoint.String())
	}
	if requests[1].Token.SessionID() != "pairing-session" {
		t.Errorf("resubscription token session = %q", requests[1].Token.SessionID())
	}
	for i, stream := range transport.streams {
		if closed := stream.(*mockStream).closedCount(); closed != 1 {
			t.Errorf("stream %d closed %d times, want 1", i, closed)
		}
	}
}

func TestReconnectorBacksOffOnOpenFailure(t *testing.T) {
	openErr := errors.New("broker unreachable")
	transport := &mockTransport{openErrs: []error{openErr, openErr, openErr, openErr, openErr}}
	var delays []time.Duration
	sleep := func(ctx context.Context, delay time.Duration) error {
		delays = append(delays, delay)
		return ctx.Err()
	}
	reconnector, err := NewReconnector(transport, testEndpoint(t), testToken(t),
		WithBackoff(Backoff{
			Base:        10 * time.Millisecond,
			Max:         25 * time.Millisecond,
			Multiplier:  2,
			MaxAttempts: 4,
		}),
		WithSleep(sleep),
	)
	if err != nil {
		t.Fatalf("NewReconnector: %v", err)
	}
	err = reconnector.Run(context.Background())
	if !errors.Is(err, openErr) {
		t.Fatalf("Run error = %v, want it to wrap %v", err, openErr)
	}
	want := []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 25 * time.Millisecond}
	if len(delays) != len(want) {
		t.Fatalf("backoff waits = %v, want %v", delays, want)
	}
	for i := range want {
		if delays[i] != want[i] {
			t.Fatalf("backoff waits = %v, want %v", delays, want)
		}
	}
	if attempts := len(transport.requests()); attempts != 4 {
		t.Fatalf("open attempts = %d, want 4", attempts)
	}
	if stats := reconnector.Stats(); stats.Reconnects != 3 {
		t.Fatalf("Reconnects = %d, want 3", stats.Reconnects)
	}
}

func TestReconnectorStopsOnHandlerFailure(t *testing.T) {
	handlerErr := errors.New("state update rejected")
	transport := &mockTransport{streams: []Stream{&mockStream{
		events:   []protocol.Event{testEvent(t, 1, "work.updated")},
		terminal: ErrStreamClosed,
	}}}
	reconnector, err := NewReconnector(transport, testEndpoint(t), testToken(t),
		WithHandler(func(protocol.Event) error { return handlerErr }),
	)
	if err != nil {
		t.Fatalf("NewReconnector: %v", err)
	}
	err = reconnector.Run(context.Background())
	if !errors.Is(err, ErrHandlerFailed) {
		t.Fatalf("Run error = %v, want %v", err, ErrHandlerFailed)
	}
	if !errors.Is(err, handlerErr) {
		t.Fatalf("Run error = %v, want it to wrap %v", err, handlerErr)
	}
	if attempts := len(transport.requests()); attempts != 1 {
		t.Fatalf("open attempts = %d, want 1", attempts)
	}
	stats := reconnector.Stats()
	if stats.Delivered != 0 {
		t.Errorf("Delivered = %d, want 0", stats.Delivered)
	}
	if stats.LastSeq != 0 {
		t.Errorf("LastSeq = %d, want 0", stats.LastSeq)
	}
}

func TestReconnectorStopsWhenContextEnds(t *testing.T) {
	stream := &mockStream{block: true, blocked: make(chan struct{})}
	transport := &mockTransport{streams: []Stream{stream}}
	reconnector, err := NewReconnector(transport, testEndpoint(t), testToken(t))
	if err != nil {
		t.Fatalf("NewReconnector: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- reconnector.Run(ctx) }()
	select {
	case <-stream.blocked:
	case <-time.After(2 * time.Second):
		t.Fatal("stream was never opened")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after the context ended")
	}
	if closed := stream.closedCount(); closed != 1 {
		t.Fatalf("stream closed %d times, want 1", closed)
	}
}

func TestReconnectorReportsStateTransitions(t *testing.T) {
	transport := &mockTransport{streams: []Stream{&mockStream{
		events:   []protocol.Event{testEvent(t, 1, "work.updated")},
		terminal: io.EOF,
	}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var states []ConnectionState
	reconnector, err := NewReconnector(transport, testEndpoint(t), testToken(t),
		WithBackoff(Backoff{Base: time.Millisecond, Max: time.Millisecond, Multiplier: 1, MaxAttempts: 2}),
		WithStateObserver(func(state ConnectionState) {
			mu.Lock()
			defer mu.Unlock()
			states = append(states, state)
		}),
	)
	if err != nil {
		t.Fatalf("NewReconnector: %v", err)
	}
	if reconnector.State() != StateIdle {
		t.Fatalf("initial state = %q, want %q", reconnector.State(), StateIdle)
	}
	if err := reconnector.Run(ctx); err == nil {
		t.Fatal("Run succeeded, want exhausted attempts")
	}
	mu.Lock()
	got := append([]ConnectionState(nil), states...)
	mu.Unlock()
	if len(got) == 0 || got[0] != StateConnecting {
		t.Fatalf("state transitions = %v, want to start with %q", got, StateConnecting)
	}
	seen := map[ConnectionState]bool{}
	for _, state := range got {
		seen[state] = true
	}
	for _, want := range []ConnectionState{StateConnecting, StateConnected, StateBackoff} {
		if !seen[want] {
			t.Errorf("state transitions %v never reported %q", got, want)
		}
	}
}

func TestNewReconnectorValidation(t *testing.T) {
	endpoint := testEndpoint(t)
	plaintext := Endpoint{URL: mustParseURL(t, "ws://broker.tailnet.ts.net/stream")}
	cases := []struct {
		name      string
		transport Transport
		endpoint  Endpoint
		wantErr   error
	}{
		{name: "nil transport", transport: nil, endpoint: endpoint, wantErr: ErrNoTransport},
		{name: "zero endpoint", transport: &mockTransport{}, wantErr: ErrInvalidEndpoint},
		{name: "plaintext endpoint", transport: &mockTransport{}, endpoint: plaintext, wantErr: ErrInsecureEndpoint},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewReconnector(tc.transport, tc.endpoint, AuthToken{}); !errors.Is(err, tc.wantErr) {
				t.Fatalf("NewReconnector error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestBackoffDelaySchedule(t *testing.T) {
	cases := []struct {
		name    string
		backoff Backoff
		attempt int
		want    time.Duration
	}{
		{name: "defaults use the first attempt delay", backoff: Backoff{}, attempt: 1, want: time.Second},
		{name: "defaults double", backoff: Backoff{}, attempt: 2, want: 2 * time.Second},
		{name: "defaults quadruple", backoff: Backoff{}, attempt: 3, want: 4 * time.Second},
		{name: "defaults are capped at one minute", backoff: Backoff{}, attempt: 20, want: time.Minute},
		{name: "attempt zero is the first attempt", backoff: Backoff{Base: 250 * time.Millisecond}, attempt: 0, want: 250 * time.Millisecond},
		{name: "negative attempt is the first attempt", backoff: Backoff{Base: 250 * time.Millisecond}, attempt: -3, want: 250 * time.Millisecond},
		{name: "explicit schedule", backoff: Backoff{Base: 100 * time.Millisecond, Max: time.Second, Multiplier: 3}, attempt: 3, want: 900 * time.Millisecond},
		{name: "explicit schedule caps", backoff: Backoff{Base: 100 * time.Millisecond, Max: time.Second, Multiplier: 3}, attempt: 4, want: time.Second},
		{name: "huge attempt stays finite", backoff: Backoff{Base: time.Second, Max: 30 * time.Second, Multiplier: 2}, attempt: 1000, want: 30 * time.Second},
		{name: "max below base clamps to base", backoff: Backoff{Base: 5 * time.Second, Max: time.Second}, attempt: 4, want: 5 * time.Second},
		{name: "multiplier below one uses the default", backoff: Backoff{Base: time.Second, Max: time.Minute, Multiplier: 0.5}, attempt: 2, want: 2 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.backoff.Delay(tc.attempt); got != tc.want {
				t.Fatalf("Delay(%d) = %v, want %v", tc.attempt, got, tc.want)
			}
		})
	}
}

func TestSleepContextReturnsWhenContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepContext(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("sleepContext = %v, want %v", err, context.Canceled)
	}
	if err := sleepContext(context.Background(), 0); err != nil {
		t.Fatalf("sleepContext with zero delay = %v, want nil", err)
	}
}
