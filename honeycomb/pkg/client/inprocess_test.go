package client

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"
)

// newTestInProcess builds an in-process client over the test gateway.
func newTestInProcess(t *testing.T) (*InProcessClient, *testServer) {
	t.Helper()
	ts := newTestServer(t)
	client, err := NewInProcessClient(InProcessConfig{Server: ts.server, Events: ts.eventSource()})
	if err != nil {
		t.Fatalf("NewInProcessClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client, ts
}

func TestNewInProcessClientValidatesConfig(t *testing.T) {
	if _, err := NewInProcessClient(InProcessConfig{}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewInProcessClient() without a handler = %v, want ErrInvalidConfig", err)
	}
	ts := newTestServer(t)
	if _, err := NewInProcessClient(InProcessConfig{Server: ts.server}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewInProcessClient() without an event source = %v, want ErrInvalidConfig", err)
	}
}

func TestInProcessClientHealth(t *testing.T) {
	client, _ := newTestInProcess(t)
	status, err := client.Health(context.Background())
	if err != nil {
		t.Fatalf("Health() error = %v", err)
	}
	if !status.Healthy() || status.ProtocolVersion != JSONRPCVersion || status.UptimeSeconds != 42.5 {
		t.Fatalf("Health() = %+v, want the daemon summary", status)
	}
}

func TestInProcessClientCallReturnsRawResult(t *testing.T) {
	client, _ := newTestInProcess(t)
	raw, err := client.Call(context.Background(), MethodPing, nil)
	if err != nil {
		t.Fatalf("Call(gateway.ping) error = %v", err)
	}
	if string(raw) == "" || string(raw) == "null" {
		t.Fatalf("Call(gateway.ping) = %q, want the result payload", raw)
	}
	if _, err := client.Call(context.Background(), "gateway.unknown", nil); err == nil {
		t.Fatal("Call(gateway.unknown) = nil, want a method error")
	} else {
		requireRPCError(t, err, CodeMethodNotFound)
	}
	if _, err := client.Call(context.Background(), "", nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("Call() without a method = %v, want ErrInvalidConfig", err)
	}
}

func TestInProcessClientNotificationBadgeAndMarkRead(t *testing.T) {
	client, ts := newTestInProcess(t)
	state, err := client.NotificationBadge(context.Background())
	if err != nil {
		t.Fatalf("NotificationBadge() error = %v", err)
	}
	if state.TotalUnread != 3 || state.ByDomain["work"] != 2 {
		t.Fatalf("NotificationBadge() = %+v, want the seeded badge", state)
	}
	if err := client.MarkRead(context.Background(), ReadAck{Count: 2, Domain: "work"}); err != nil {
		t.Fatalf("MarkRead() error = %v", err)
	}
	acks := ts.acks()
	if len(acks) != 1 || acks[0].Count != 2 || acks[0].Domain != "work" {
		t.Fatalf("acks = %+v, want the mark read request", acks)
	}
	state, err = client.NotificationBadge(context.Background())
	if err != nil {
		t.Fatalf("NotificationBadge() after MarkRead error = %v", err)
	}
	if state.TotalUnread != 1 {
		t.Fatalf("TotalUnread = %d, want 1 after marking two read", state.TotalUnread)
	}
}

func TestInProcessClientWorkList(t *testing.T) {
	client, _ := newTestInProcess(t)
	works, err := client.WorkList(context.Background(), WorkFilter{})
	if err != nil {
		t.Fatalf("WorkList() error = %v", err)
	}
	if len(works) != 2 {
		t.Fatalf("WorkList() = %d items, want 2", len(works))
	}
	filtered, err := client.WorkList(context.Background(), WorkFilter{ProjectID: "proj-b", Limit: 5})
	if err != nil {
		t.Fatalf("WorkList(proj-b) error = %v", err)
	}
	if len(filtered) != 1 || filtered[0].WorkID != "work-2" {
		t.Fatalf("WorkList(proj-b) = %+v, want the garden item", filtered)
	}
}

func TestInProcessClientProjectionErrors(t *testing.T) {
	client, _ := newTestInProcess(t)
	if _, err := client.UsageSnapshot(context.Background(), ""); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("UsageSnapshot() without a session = %v, want ErrInvalidConfig", err)
	}
	if _, err := client.UsageSnapshot(context.Background(), "sess-1"); err == nil {
		t.Fatal("UsageSnapshot() on an empty store = nil, want a not found error")
	} else {
		requireRPCError(t, err, CodeNotFound)
	}
	if _, err := client.PlanHexMap(context.Background(), ""); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("PlanHexMap() without a plan = %v, want ErrInvalidConfig", err)
	}
	if _, err := client.PlanHexMap(context.Background(), "plan-1"); err == nil {
		t.Fatal("PlanHexMap() on an empty store = nil, want a not found error")
	} else {
		requireRPCError(t, err, CodeNotFound)
	}
}

func TestInProcessClientListEventsAndSubscribe(t *testing.T) {
	client, ts := newTestInProcess(t)
	ts.appendEvent("work.created")
	ts.appendEvent("work.updated")

	events, err := client.ListEvents(context.Background(), 0)
	if err != nil {
		t.Fatalf("ListEvents() error = %v", err)
	}
	requireEventSeqs(t, events, 1, 2)
	if client.LastSeq() != 2 {
		t.Fatalf("LastSeq() = %d, want 2", client.LastSeq())
	}
	resumed, err := client.ListEvents(context.Background(), 1)
	if err != nil {
		t.Fatalf("ListEvents(after 1) error = %v", err)
	}
	requireEventSeqs(t, resumed, 2)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := client.Subscribe(ctx, 1)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	first := waitEvent(t, stream)
	if first.Seq != 2 {
		t.Fatalf("first streamed event = %d, want the backlog event 2", first.Seq)
	}
	ts.appendEvent("work.done")
	second := waitEvent(t, stream)
	if second.Seq != 3 || second.Type != "work.done" {
		t.Fatalf("second streamed event = %+v, want the live event 3", second)
	}
	if client.LastSeq() != 3 {
		t.Fatalf("LastSeq() = %d, want 3", client.LastSeq())
	}
	if _, err := client.ListEvents(context.Background(), -1); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("ListEvents(-1) = %v, want ErrInvalidConfig", err)
	}
	if _, err := client.Subscribe(ctx, -1); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("Subscribe(-1) = %v, want ErrInvalidConfig", err)
	}
}

func TestInProcessClientCloseStopsStream(t *testing.T) {
	client, ts := newTestInProcess(t)
	ts.appendEvent("work.created")
	stream, err := client.Subscribe(context.Background(), 0)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	if ev := waitEvent(t, stream); ev.Seq != 1 {
		t.Fatalf("streamed event = %d, want 1", ev.Seq)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	select {
	case _, ok := <-stream:
		if ok {
			t.Fatal("stream delivered an event after Close")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stream was not closed by Close")
	}
	if _, err := client.ListEvents(context.Background(), 0); !errors.Is(err, ErrClosed) {
		t.Fatalf("ListEvents() after Close = %v, want ErrClosed", err)
	}
	if _, err := client.Subscribe(context.Background(), 0); !errors.Is(err, ErrClosed) {
		t.Fatalf("Subscribe() after Close = %v, want ErrClosed", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("second Close() error = %v, want nil", err)
	}
}

func TestInProcessSubscribeCloseAndRestartDoNotLeakGoroutines(t *testing.T) {
	ts := newTestServer(t)
	events := ts.eventSource()
	// Warm up runtime state before capturing baseline.
	time.Sleep(10 * time.Millisecond)
	before := runtime.NumGoroutine()

	for i := 0; i < 10; i++ {
		client, err := NewInProcessClient(InProcessConfig{Server: ts.server, Events: events})
		if err != nil {
			t.Fatalf("NewInProcessClient(%d) error = %v", i, err)
		}
		first, err := client.Subscribe(context.Background(), 0)
		if err != nil {
			t.Fatalf("first Subscribe(%d) error = %v", i, err)
		}
		second, err := client.Subscribe(context.Background(), 0)
		if err != nil {
			t.Fatalf("second Subscribe(%d) error = %v", i, err)
		}
		select {
		case _, ok := <-first:
			if ok {
				t.Fatalf("first stream %d remained open after replacement", i)
			}
		case <-time.After(time.Second):
			t.Fatalf("first stream %d was not stopped on second Subscribe", i)
		}
		if err := client.Close(); err != nil {
			t.Fatalf("Close(%d) error = %v", i, err)
		}
		select {
		case _, ok := <-second:
			if ok {
				t.Fatalf("second stream %d delivered after Close", i)
			}
		case <-time.After(time.Second):
			t.Fatalf("second stream %d was not closed by Close", i)
		}
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= before+1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goroutines leaked: before=%d after=%d", before, runtime.NumGoroutine())
}
