package client

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// shortSocketPath returns a unix socket path that fits the platform limit, which
// is 104 bytes on macOS.
func shortSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "hc")
	if err != nil {
		t.Fatalf("MkdirTemp() error = %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "s.sock")
}

// newLoopbackClient serves handler on a loopback port and returns the local
// client a test drives it through. It is how a test reaches the gateway the way
// a real client does, without opening a unix socket.
func newLoopbackClient(t *testing.T, handler http.Handler) *LocalClient {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := NewLocalClient(LocalConfig{
		Address: strings.TrimPrefix(server.URL, "http://"),
		Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// serveOnSocket serves the gateway handler on a unix socket.
func serveOnSocket(t *testing.T, handler http.Handler, path string) {
	t.Helper()
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("net.Listen(unix) error = %v", err)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		_ = server.Close()
		_ = listener.Close()
	})
}

func TestNewLocalClientValidatesConfig(t *testing.T) {
	if _, err := NewLocalClient(LocalConfig{}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewLocalClient() without a target = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewLocalClient(LocalConfig{SocketPath: "/tmp/hc.sock", Address: "127.0.0.1:7727"}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewLocalClient() with both targets = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewLocalClient(LocalConfig{SocketPath: "relative.sock"}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewLocalClient() with a relative socket = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewLocalClient(LocalConfig{Address: "10.0.0.5:7727"}); !errors.Is(err, ErrInsecureEndpoint) {
		t.Fatalf("NewLocalClient() with a public address = %v, want ErrInsecureEndpoint", err)
	}
	if _, err := NewLocalClient(LocalConfig{Address: "https://127.0.0.1:7727"}); !errors.Is(err, ErrInsecureEndpoint) {
		t.Fatalf("NewLocalClient() with an https address = %v, want ErrInsecureEndpoint", err)
	}
}

func TestLocalClientOverUnixSocket(t *testing.T) {
	ts := newTestServer(t)
	path := shortSocketPath(t)
	serveOnSocket(t, ts.server.Handler(), path)
	client, err := NewLocalClient(LocalConfig{SocketPath: path, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if got, want := client.Endpoint(), "unix://"+path; got != want {
		t.Fatalf("Endpoint() = %q, want %q", got, want)
	}
	status, err := client.Health(context.Background())
	if err != nil {
		t.Fatalf("Health() error = %v", err)
	}
	if !status.Healthy() || status.ProtocolVersion != JSONRPCVersion {
		t.Fatalf("Health() = %+v, want the daemon summary", status)
	}
	state, err := client.NotificationBadge(context.Background())
	if err != nil {
		t.Fatalf("NotificationBadge() error = %v", err)
	}
	if state.TotalUnread != 3 {
		t.Fatalf("TotalUnread = %d, want 3", state.TotalUnread)
	}
	if err := client.MarkRead(context.Background(), ReadAck{IDs: []string{"n-1"}, Count: 1}); err != nil {
		t.Fatalf("MarkRead() error = %v", err)
	}
	acks := ts.acks()
	if len(acks) != 1 || len(acks[0].IDs) != 1 || acks[0].IDs[0] != "n-1" {
		t.Fatalf("acks = %+v, want the mark read request", acks)
	}
	works, err := client.WorkList(context.Background(), WorkFilter{Limit: 1})
	if err != nil {
		t.Fatalf("WorkList() error = %v", err)
	}
	if len(works) != 2 {
		t.Fatalf("WorkList() = %d items, want the two seeded items", len(works))
	}
}

func TestLocalClientStreamsEventsOverUnixSocket(t *testing.T) {
	ts := newTestServer(t)
	path := shortSocketPath(t)
	serveOnSocket(t, ts.server.Handler(), path)
	client, err := NewLocalClient(LocalConfig{SocketPath: path, Reconnect: ReconnectPolicy{MinDelay: 5 * time.Millisecond, MaxDelay: 20 * time.Millisecond}})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	ts.appendEvent("work.created")

	events, err := client.ListEvents(context.Background(), 0)
	if err != nil {
		t.Fatalf("ListEvents() error = %v", err)
	}
	requireEventSeqs(t, events, 1)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := client.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	first := waitEvent(t, stream)
	if first.Seq != 1 || first.Type != "work.created" {
		t.Fatalf("first event = %+v, want the replayed work.created", first)
	}
	ts.appendEvent("work.updated")
	second := waitEvent(t, stream)
	if second.Seq != 2 || second.Type != "work.updated" {
		t.Fatalf("second event = %+v, want the live work.updated", second)
	}
	if client.LastSeq() != 2 {
		t.Fatalf("LastSeq() = %d, want 2", client.LastSeq())
	}
	if _, err := client.ListEvents(context.Background(), -1); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("ListEvents(-1) = %v, want ErrInvalidConfig", err)
	}
}

func TestLocalClientOverLoopbackAddress(t *testing.T) {
	ts := newTestServer(t)
	server := &http.Server{Handler: ts.server.Handler(), ReadHeaderTimeout: 5 * time.Second}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen(tcp) error = %v", err)
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		_ = server.Close()
		_ = listener.Close()
	})

	client, err := NewLocalClient(LocalConfig{Address: listener.Addr().String(), Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if got, want := client.Endpoint(), "http://"+listener.Addr().String(); got != want {
		t.Fatalf("Endpoint() = %q, want %q", got, want)
	}
	status, err := client.Health(context.Background())
	if err != nil {
		t.Fatalf("Health() error = %v", err)
	}
	if !status.Healthy() {
		t.Fatalf("Health() = %+v, want a healthy daemon", status)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := client.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	ts.appendEvent("plan.ready")
	if ev := waitEvent(t, stream); ev.Seq != 1 || ev.Type != "plan.ready" {
		t.Fatalf("streamed event = %+v, want plan.ready", ev)
	}
}

func TestLocalClientReportsUnreachableDaemon(t *testing.T) {
	path := shortSocketPath(t)
	client, err := NewLocalClient(LocalConfig{SocketPath: path, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if _, err := client.Health(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Health() without a daemon = %v, want ErrUnavailable", err)
	}
}

func TestLocalClientCloseStopsStream(t *testing.T) {
	ts := newTestServer(t)
	path := shortSocketPath(t)
	serveOnSocket(t, ts.server.Handler(), path)
	client, err := NewLocalClient(LocalConfig{SocketPath: path})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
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
}
