package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// remoteFixture serves the gateway handler behind a device token.
type remoteFixture struct {
	server  *httptest.Server
	gateway *testServer
	guard   *tokenGuard
	token   string
}

func newRemoteFixture(t *testing.T, token string) *remoteFixture {
	t.Helper()
	ts := newTestServer(t)
	guard := &tokenGuard{token: token, next: ts.server.Handler()}
	server := httptest.NewServer(guard)
	t.Cleanup(server.Close)
	return &remoteFixture{server: server, gateway: ts, guard: guard, token: token}
}

// authHeaders reports the Authorization headers the guard saw.
func (f *remoteFixture) authHeaders() []string {
	f.guard.mu.Lock()
	defer f.guard.mu.Unlock()
	return append([]string(nil), f.guard.seen...)
}

func TestNewRemoteClientValidatesConfig(t *testing.T) {
	if _, err := NewRemoteClient(RemoteConfig{BaseURL: "https://honeycomb.tailnet.ts.net"}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewRemoteClient() without a token = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewRemoteClient(RemoteConfig{BaseURL: "http://honeycomb.tailnet.ts.net", Token: "t"}); !errors.Is(err, ErrInsecureEndpoint) {
		t.Fatalf("NewRemoteClient() with a plaintext public host = %v, want ErrInsecureEndpoint", err)
	}
	if _, err := NewRemoteClient(RemoteConfig{BaseURL: "http://127.0.0.1:7727", Token: "t"}); !errors.Is(err, ErrInsecureEndpoint) {
		t.Fatalf("NewRemoteClient() with a plaintext loopback host = %v, want ErrInsecureEndpoint", err)
	}
	client, err := NewRemoteClient(RemoteConfig{BaseURL: "https://honeycomb.tailnet.ts.net", Token: "t"})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	if got, want := client.Endpoint(), "https://honeycomb.tailnet.ts.net"; got != want {
		t.Fatalf("Endpoint() = %q, want %q", got, want)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func TestRemoteClientSendsDeviceTokenOverLoopback(t *testing.T) {
	fixture := newRemoteFixture(t, "device-token")
	client, err := NewRemoteClient(RemoteConfig{
		BaseURL:               fixture.server.URL,
		Token:                 fixture.token,
		AllowInsecureLoopback: true,
		Timeout:               5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	status, err := client.Health(context.Background())
	if err != nil {
		t.Fatalf("Health() error = %v", err)
	}
	if !status.Healthy() {
		t.Fatalf("Health() = %+v, want a healthy daemon", status)
	}
	if err := client.MarkRead(context.Background(), ReadAck{Count: 1}); err != nil {
		t.Fatalf("MarkRead() error = %v", err)
	}
	state, err := client.NotificationBadge(context.Background())
	if err != nil {
		t.Fatalf("NotificationBadge() error = %v", err)
	}
	if state.TotalUnread != 2 {
		t.Fatalf("TotalUnread = %d, want 2 after one read ack", state.TotalUnread)
	}
	headers := fixture.authHeaders()
	if len(headers) == 0 {
		t.Fatal("the daemon saw no Authorization header")
	}
	for _, header := range headers {
		if header != "Bearer "+fixture.token {
			t.Fatalf("Authorization = %q, want the device token", header)
		}
	}
}

func TestRemoteClientRejectsWrongDeviceToken(t *testing.T) {
	fixture := newRemoteFixture(t, "device-token")
	client, err := NewRemoteClient(RemoteConfig{
		BaseURL:               fixture.server.URL,
		Token:                 "wrong-token",
		AllowInsecureLoopback: true,
		Timeout:               5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if _, err := client.Health(context.Background()); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Health() with a wrong token = %v, want ErrUnauthorized", err)
	}
}

// TestRemoteClientEndsTheStreamOnARefusedCredential covers the stream of a
// device whose credential was revoked: every dial of the event stream is
// answered with a 401, which the same token can never pass, so the stream ends
// instead of retrying for as long as the client lives. The caller learns from
// the closed channel and reports the refused credential on its next call.
func TestRemoteClientEndsTheStreamOnARefusedCredential(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "the device credential was revoked", http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	client, err := NewRemoteClient(RemoteConfig{
		BaseURL:               server.URL,
		Token:                 "revoked-device-token",
		AllowInsecureLoopback: true,
		// A retry delay longer than the test itself proves the stream did not
		// wait out the backoff of a connection that failed.
		Reconnect: ReconnectPolicy{MinDelay: time.Hour, MaxDelay: time.Hour},
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	stream, err := client.Subscribe(context.Background(), 0)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	select {
	case _, ok := <-stream:
		if ok {
			t.Fatal("the stream delivered an event after the credential was refused")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream kept retrying with a refused credential")
	}
}

// reconnectServer drops the first event stream connection after one event and
// replays the rest from the last_seq the client sends.
type reconnectServer struct {
	mu       sync.Mutex
	lastSeqs []string
	conns    int
	total    int64
}

func (s *reconnectServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/ws" {
		http.NotFound(w, r)
		return
	}
	lastSeq := r.URL.Query().Get("last_seq")
	s.mu.Lock()
	s.lastSeqs = append(s.lastSeqs, lastSeq)
	s.conns++
	conn := s.conns
	total := s.total
	s.mu.Unlock()

	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	seq, _ := strconv.ParseInt(lastSeq, 10, 64)
	write := func(n int64) error {
		if n > total {
			return nil
		}
		data, jerr := json.Marshal(Event{Seq: n, Type: "work.updated", Timestamp: testTime})
		if jerr != nil {
			return jerr
		}
		return c.Write(r.Context(), websocket.MessageText, data)
	}
	if conn == 1 {
		_ = write(seq + 1)
		_ = c.Close(websocket.StatusInternalError, "drop")
		return
	}
	defer func() { _ = c.Close(websocket.StatusNormalClosure, "") }()
	for n := seq + 1; n <= total; n++ {
		if err := write(n); err != nil {
			return
		}
	}
	<-r.Context().Done()
}

func (s *reconnectServer) recorded() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.lastSeqs...)
}

func TestRemoteClientResumesAfterReconnect(t *testing.T) {
	fake := &reconnectServer{total: 3}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	client, err := NewRemoteClient(RemoteConfig{
		BaseURL:               server.URL,
		Token:                 "device-token",
		AllowInsecureLoopback: true,
		Reconnect: ReconnectPolicy{
			MinDelay:    5 * time.Millisecond,
			MaxDelay:    20 * time.Millisecond,
			MaxAttempts: 5,
		},
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := client.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	for _, want := range []int64{1, 2, 3} {
		ev := waitEvent(t, stream)
		if ev.Seq != want {
			t.Fatalf("streamed event = %d, want %d", ev.Seq, want)
		}
	}
	if client.LastSeq() != 3 {
		t.Fatalf("LastSeq() = %d, want 3", client.LastSeq())
	}
	seqs := fake.recorded()
	if len(seqs) < 2 {
		t.Fatalf("stream connections = %v, want the dropped connection to be retried", seqs)
	}
	if seqs[0] != "0" {
		t.Fatalf("first last_seq = %q, want 0", seqs[0])
	}
	if seqs[1] != "1" {
		t.Fatalf("retry last_seq = %q, want 1", seqs[1])
	}
}

// TestRemoteClientReportsConnectionChanges proves the connection handler hears
// each drop and reconnect once, and only on a change.
func TestRemoteClientReportsConnectionChanges(t *testing.T) {
	fake := &reconnectServer{total: 2}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	client, err := NewRemoteClient(RemoteConfig{
		BaseURL:               server.URL,
		Token:                 "device-token",
		AllowInsecureLoopback: true,
		Reconnect: ReconnectPolicy{
			MinDelay:    5 * time.Millisecond,
			MaxDelay:    20 * time.Millisecond,
			MaxAttempts: 5,
		},
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	var mu sync.Mutex
	var states []bool
	client.SetConnectionHandler(func(connected bool) {
		mu.Lock()
		states = append(states, connected)
		mu.Unlock()
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := client.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	for _, want := range []int64{1, 2} {
		if ev := waitEvent(t, stream); ev.Seq != want {
			t.Fatalf("streamed event = %d, want %d", ev.Seq, want)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		got := append([]bool(nil), states...)
		mu.Unlock()
		if len(got) >= 3 {
			if len(got) != 3 || !got[0] || got[1] || !got[2] {
				t.Fatalf("connection states = %v, want [true false true]", got)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("connection states = %v, want [true false true]", got)
		}
		time.Sleep(5 * time.Millisecond)
	}
	client.SetConnectionHandler(nil)
}

// TestRemoteClientRetryNowSkipsTheBackoff proves a caller returning to the
// foreground does not wait out the retry delay: RetryNow dials at once.
func TestRemoteClientRetryNowSkipsTheBackoff(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws" {
			http.NotFound(w, r)
			return
		}
		if attempts.Add(1) == 1 {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.Close(websocket.StatusNormalClosure, "") }()
		data, _ := json.Marshal(Event{Seq: 1, Type: "work.updated", Timestamp: testTime})
		_ = c.Write(r.Context(), websocket.MessageText, data)
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	client, err := NewRemoteClient(RemoteConfig{
		BaseURL:               server.URL,
		Token:                 "device-token",
		AllowInsecureLoopback: true,
		Reconnect:             ReconnectPolicy{MinDelay: time.Hour, MaxDelay: time.Hour},
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := client.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for attempts.Load() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("the stream never tried its first connection")
		}
		time.Sleep(5 * time.Millisecond)
	}
	client.RetryNow()
	select {
	case ev := <-stream:
		if ev.Seq != 1 {
			t.Fatalf("streamed event = %d, want 1", ev.Seq)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RetryNow did not wake the stream out of its backoff")
	}
}

// TestRemoteClientDoesNotRepeatTheDropOnFailedRetries proves the connection
// handler is only told about a change: repeated failed dials stay quiet.
func TestRemoteClientDoesNotRepeatTheDropOnFailedRetries(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	client, err := NewRemoteClient(RemoteConfig{
		BaseURL:               server.URL,
		Token:                 "device-token",
		AllowInsecureLoopback: true,
		Reconnect:             ReconnectPolicy{MinDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond, MaxAttempts: 3},
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	var mu sync.Mutex
	var states []bool
	client.SetConnectionHandler(func(connected bool) {
		mu.Lock()
		states = append(states, connected)
		mu.Unlock()
	})
	stream, err := client.Subscribe(context.Background(), 0)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-stream:
			if !ok {
				mu.Lock()
				got := append([]bool(nil), states...)
				mu.Unlock()
				if len(got) != 0 {
					t.Fatalf("connection states after failed dials = %v, want none", got)
				}
				if attempts.Load() < 2 {
					t.Fatalf("dial attempts = %d, want the stream to retry", attempts.Load())
				}
				return
			}
		case <-deadline:
			t.Fatal("the stream kept retrying past MaxAttempts")
		}
	}
}

func TestRemoteClientSubscribeEndsAfterMaxAttempts(t *testing.T) {
	// Every connection of this stream is refused, so the pump runs out of attempts.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	client, err := NewRemoteClient(RemoteConfig{
		BaseURL:               server.URL,
		Token:                 "device-token",
		AllowInsecureLoopback: true,
		Reconnect:             ReconnectPolicy{MinDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond, MaxAttempts: 2},
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	stream, err := client.Subscribe(context.Background(), 0)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-stream:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("the stream kept retrying past MaxAttempts")
		}
	}
}
