package remote

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// bootTestEndpoint is the TLS endpoint the boot tests reconnect to.
func bootTestEndpoint(t *testing.T) Endpoint {
	t.Helper()
	return testEndpoint(t)
}

// scriptedProbe returns the listed boot ids in order and repeats the last one.
type scriptedProbe struct {
	mu    sync.Mutex
	boots []string
	err   error
	calls int
}

// probe answers the boot question for the reconnect loop.
func (p *scriptedProbe) probe(context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.err != nil {
		return "", p.err
	}
	if len(p.boots) == 0 {
		return "", nil
	}
	index := p.calls - 1
	if index >= len(p.boots) {
		index = len(p.boots) - 1
	}
	return p.boots[index], nil
}

// TestReconnectorRewindsCursorWhenTheBootChanges checks the reconnection rule of
// a restarted broker: the sequence numbers of the new boot start over, so the
// cursor is rewound to zero, the snapshot is refetched, and the subscription is
// replayed from the first event of the new boot.
func TestReconnectorRewindsCursorWhenTheBootChanges(t *testing.T) {
	transport := &mockTransport{streams: []Stream{
		&mockStream{events: []protocol.Event{testEvent(t, 1, "work.updated")}, terminal: ErrStreamClosed},
		&mockStream{events: []protocol.Event{testEvent(t, 1, "work.updated")}, terminal: ErrStreamClosed},
	}}
	probe := &scriptedProbe{boots: []string{"boot-a", "boot-b"}}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var resets []BootReset
	var opensAtReset []int
	sleep := func(ctx context.Context, _ time.Duration) error {
		mu.Lock()
		calls := len(resets)
		mu.Unlock()
		if calls >= 1 || afterSecondWait(ctx, transport) {
			cancel()
		}
		return ctx.Err()
	}
	reconnector, err := NewReconnector(transport, bootTestEndpoint(t), testToken(t),
		WithBackoff(Backoff{Base: time.Millisecond, Max: time.Millisecond, Multiplier: 1}),
		WithHandler(func(protocol.Event) error { return nil }),
		WithSleep(sleep),
		WithBootProbe(probe.probe),
		WithBootReset(func(_ context.Context, reset BootReset) error {
			mu.Lock()
			resets = append(resets, reset)
			opensAtReset = append(opensAtReset, len(transport.requests()))
			mu.Unlock()
			return nil
		}),
	)
	if err != nil {
		t.Fatalf("NewReconnector: %v", err)
	}
	if err := reconnector.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}

	mu.Lock()
	gotResets := append([]BootReset(nil), resets...)
	gotOpens := append([]int(nil), opensAtReset...)
	mu.Unlock()
	if len(gotResets) != 1 {
		t.Fatalf("boot resets = %+v, want exactly one", gotResets)
	}
	if gotResets[0].PreviousBootID != "boot-a" || gotResets[0].BootID != "boot-b" {
		t.Fatalf("boot reset = %+v, want boot-a -> boot-b", gotResets[0])
	}
	if gotOpens[0] != 1 {
		t.Fatalf("snapshot refetch ran after %d subscriptions, want it between the two sessions", gotOpens[0])
	}
	requests := transport.requests()
	if len(requests) != 2 {
		t.Fatalf("subscriptions = %d, want 2", len(requests))
	}
	if requests[1].LastSeq != 0 {
		t.Fatalf("resubscription LastSeq = %d, want 0 after the boot change", requests[1].LastSeq)
	}
	if requests[1].Endpoint != bootTestEndpoint(t) {
		t.Fatalf("resubscription endpoint = %s, want the configured endpoint", requests[1].Endpoint.String())
	}
	stats := reconnector.Stats()
	if stats.BootResets != 1 {
		t.Errorf("BootResets = %d, want 1", stats.BootResets)
	}
	if stats.BootID != "boot-b" {
		t.Errorf("BootID = %q, want boot-b", stats.BootID)
	}
}

// afterSecondWait reports whether the loop already reached its second backoff
// wait, which means both sessions ran.
func afterSecondWait(_ context.Context, transport *mockTransport) bool {
	return len(transport.requests()) >= 2
}

// TestReconnectorKeepsCursorOnTheSameBoot checks that an ordinary reconnect
// against the same broker boot resumes at the cursor instead of replaying the
// log.
func TestReconnectorKeepsCursorOnTheSameBoot(t *testing.T) {
	transport := &mockTransport{streams: []Stream{
		&mockStream{events: []protocol.Event{testEvent(t, 1, "work.updated"), testEvent(t, 2, "work.updated")}, terminal: ErrStreamClosed},
		&mockStream{terminal: ErrStreamClosed},
	}}
	probe := &scriptedProbe{boots: []string{"boot-a"}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	resets := 0
	reconnector, err := NewReconnector(transport, bootTestEndpoint(t), testToken(t),
		WithBackoff(Backoff{Base: time.Millisecond, Max: time.Millisecond, Multiplier: 1}),
		WithHandler(func(protocol.Event) error { return nil }),
		WithSleep(func(ctx context.Context, _ time.Duration) error {
			if afterSecondWait(ctx, transport) {
				cancel()
			}
			return ctx.Err()
		}),
		WithBootProbe(probe.probe),
		WithBootReset(func(context.Context, BootReset) error {
			mu.Lock()
			resets++
			mu.Unlock()
			return nil
		}),
	)
	if err != nil {
		t.Fatalf("NewReconnector: %v", err)
	}
	if err := reconnector.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}
	requests := transport.requests()
	if len(requests) < 2 {
		t.Fatalf("subscriptions = %d, want at least 2", len(requests))
	}
	if requests[1].LastSeq != 2 {
		t.Fatalf("resubscription LastSeq = %d, want the cursor 2", requests[1].LastSeq)
	}
	mu.Lock()
	gotResets := resets
	mu.Unlock()
	if gotResets != 0 {
		t.Fatalf("boot resets = %d, want none on the same boot", gotResets)
	}
	if stats := reconnector.Stats(); stats.BootResets != 0 {
		t.Errorf("BootResets = %d, want 0", stats.BootResets)
	}
}

// TestReconnectorKeepsCursorWhenTheProbeFails checks that a flaky health probe
// never replays the log: the cursor survives a failing or empty probe.
func TestReconnectorKeepsCursorWhenTheProbeFails(t *testing.T) {
	cases := []struct {
		name  string
		probe *scriptedProbe
	}{
		{name: "probe error", probe: &scriptedProbe{err: errors.New("health probe unreachable")}},
		{name: "empty boot id", probe: &scriptedProbe{boots: []string{""}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			transport := &mockTransport{streams: []Stream{
				&mockStream{events: []protocol.Event{testEvent(t, 1, "work.updated")}, terminal: ErrStreamClosed},
				&mockStream{terminal: ErrStreamClosed},
			}}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			reconnector, err := NewReconnector(transport, bootTestEndpoint(t), testToken(t),
				WithBackoff(Backoff{Base: time.Millisecond, Max: time.Millisecond, Multiplier: 1}),
				WithHandler(func(protocol.Event) error { return nil }),
				WithSleep(func(ctx context.Context, _ time.Duration) error {
					if afterSecondWait(ctx, transport) {
						cancel()
					}
					return ctx.Err()
				}),
				WithBootProbe(tc.probe.probe),
				WithBootReset(func(context.Context, BootReset) error {
					t.Error("a boot reset fired without an observed boot change")
					return nil
				}),
			)
			if err != nil {
				t.Fatalf("NewReconnector: %v", err)
			}
			if err := reconnector.Run(ctx); err != nil {
				t.Fatalf("Run: %v", err)
			}
			requests := transport.requests()
			if len(requests) < 2 {
				t.Fatalf("subscriptions = %d, want at least 2", len(requests))
			}
			if requests[1].LastSeq != 1 {
				t.Fatalf("resubscription LastSeq = %d, want the cursor 1", requests[1].LastSeq)
			}
			if stats := reconnector.Stats(); stats.BootResets != 0 {
				t.Errorf("BootResets = %d, want 0", stats.BootResets)
			}
		})
	}
}

// TestReconnectorStreamsOnWhenTheSnapshotsRefetchFails checks that a failing
// snapshot refetch does not stop the reconnect loop: the cursor is already
// rewound, so the next session replays the new boot from the start.
func TestReconnectorStreamsOnWhenTheSnapshotsRefetchFails(t *testing.T) {
	transport := &mockTransport{streams: []Stream{
		&mockStream{events: []protocol.Event{testEvent(t, 1, "work.updated")}, terminal: ErrStreamClosed},
		&mockStream{events: []protocol.Event{testEvent(t, 2, "work.updated")}, terminal: ErrStreamClosed},
	}}
	probe := &scriptedProbe{boots: []string{"boot-a", "boot-b"}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	delivered := 0
	reconnector, err := NewReconnector(transport, bootTestEndpoint(t), testToken(t),
		WithBackoff(Backoff{Base: time.Millisecond, Max: time.Millisecond, Multiplier: 1}),
		WithHandler(func(protocol.Event) error {
			mu.Lock()
			delivered++
			mu.Unlock()
			return nil
		}),
		WithSleep(func(ctx context.Context, _ time.Duration) error {
			if afterSecondWait(ctx, transport) {
				cancel()
			}
			return ctx.Err()
		}),
		WithBootProbe(probe.probe),
		WithBootReset(func(context.Context, BootReset) error {
			return errors.New("snapshot refetch refused")
		}),
	)
	if err != nil {
		t.Fatalf("NewReconnector: %v", err)
	}
	if err := reconnector.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}
	requests := transport.requests()
	if len(requests) < 2 {
		t.Fatalf("subscriptions = %d, want at least 2", len(requests))
	}
	if requests[1].LastSeq != 0 {
		t.Fatalf("resubscription LastSeq = %d, want 0", requests[1].LastSeq)
	}
	mu.Lock()
	gotDelivered := delivered
	mu.Unlock()
	if gotDelivered != 2 {
		t.Fatalf("delivered events = %d, want 2 across both boots", gotDelivered)
	}
}

// TestRPCClientBootProbeStaysOnTheValidatedOrigin checks that the probe the
// reconnect loop uses never leaves the validated endpoint origin or drops the
// pairing credential.
func TestRPCClientBootProbeStaysOnTheValidatedOrigin(t *testing.T) {
	endpoint := testEndpoint(t)
	bootURL := endpoint.BootURL()
	if bootURL.Scheme != "https" {
		t.Fatalf("probe scheme = %q, want https for a wss endpoint", bootURL.Scheme)
	}
	if bootURL.Host != endpoint.URL.Host {
		t.Fatalf("probe host = %q, want the stream host %q", bootURL.Host, endpoint.URL.Host)
	}
	if bootURL.Path != BootPath {
		t.Fatalf("probe path = %q, want %q", bootURL.Path, BootPath)
	}
	plaintext := Endpoint{URL: mustParseURL(t, "http://100.64.0.7:8443/stream")}
	if _, err := NewRPCClient(plaintext, testToken(t), nil); !errors.Is(err, ErrInsecureEndpoint) {
		t.Fatalf("NewRPCClient() error = %v, want ErrInsecureEndpoint for a tailnet plaintext endpoint", err)
	}
}

// TestReconnectorRetriesABootResetThatFailed checks that a boot reset the
// callback could not finish is retried at the start of the next session: the
// companion must never keep the artifacts of a boot that is gone because one
// snapshot refetch failed while the connection dropped.
func TestReconnectorRetriesABootResetThatFailed(t *testing.T) {
	transport := &mockTransport{streams: []Stream{
		&mockStream{events: []protocol.Event{testEvent(t, 1, "work.updated")}, terminal: ErrStreamClosed},
		&mockStream{terminal: ErrStreamClosed},
		&mockStream{terminal: ErrStreamClosed},
	}}
	probe := &scriptedProbe{boots: []string{"boot-a", "boot-b"}}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var attempts []BootReset
	reconnector, err := NewReconnector(transport, bootTestEndpoint(t), testToken(t),
		WithBackoff(Backoff{Base: time.Millisecond, Max: time.Millisecond, Multiplier: 1}),
		WithHandler(func(protocol.Event) error { return nil }),
		WithSleep(func(ctx context.Context, _ time.Duration) error {
			if len(transport.requests()) >= 3 {
				cancel()
			}
			return ctx.Err()
		}),
		WithBootProbe(probe.probe),
		WithBootReset(func(_ context.Context, reset BootReset) error {
			mu.Lock()
			attempts = append(attempts, reset)
			attempt := len(attempts)
			mu.Unlock()
			if attempt == 1 {
				return errors.New("snapshot refetch failed")
			}
			return nil
		}),
	)
	if err != nil {
		t.Fatalf("NewReconnector: %v", err)
	}
	if err := reconnector.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}

	mu.Lock()
	got := append([]BootReset(nil), attempts...)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("boot reset attempts = %d, want the failed reset retried once", len(got))
	}
	for i, reset := range got {
		if reset.PreviousBootID != "boot-a" || reset.BootID != "boot-b" {
			t.Fatalf("boot reset %d = %+v, want boot-a -> boot-b", i, reset)
		}
	}
	if reconnector.BootResetPending() {
		t.Fatal("a reset that succeeded stayed pending")
	}
	requests := transport.requests()
	if len(requests) != 3 {
		t.Fatalf("subscriptions = %d, want 3", len(requests))
	}
	for i := 1; i < len(requests); i++ {
		if requests[i].LastSeq != 0 {
			t.Fatalf("subscription %d LastSeq = %d, want 0 after the boot change", i, requests[i].LastSeq)
		}
	}
	if stats := reconnector.Stats(); stats.BootResets != 1 {
		t.Errorf("BootResets = %d, want 1", stats.BootResets)
	}
}
