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

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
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

// newResourceRemoteServer serves a gateway that holds a paired device to
// PairedDeviceMethods, with the three resource methods registered, so a test
// proves what a phone reaches over its device token and what it does not. The
// returned flag reports whether the write method ran.
func newResourceRemoteServer(t *testing.T) (*httptest.Server, *atomic.Bool) {
	t.Helper()
	wrote := &atomic.Bool{}
	server, err := gateway.NewServer(gateway.ServerConfig{
		Events:         gateway.NewMemoryEventSource(),
		ReadModels:     gateway.NewReadModelStore(),
		AllowedMethods: PairedDeviceMethods(),
	})
	if err != nil {
		t.Fatalf("gateway.NewServer() error = %v", err)
	}
	handlers := map[string]func(context.Context, json.RawMessage) (any, error){
		MethodResourceBudgetGet: func(context.Context, json.RawMessage) (any, error) {
			view := DefaultResourceBudgetView()
			view.Policy.GlobalHeavyExecSlots = 3
			return view, nil
		},
		MethodResourceBudgetSet: func(context.Context, json.RawMessage) (any, error) {
			wrote.Store(true)
			return DefaultResourceBudgetView(), nil
		},
		MethodResourceStatus: func(context.Context, json.RawMessage) (any, error) {
			return ResourceStatus{
				Policy:                  protocol.DefaultResourceBudgetPolicy(),
				LiveAgentProcesses:      2,
				EmbeddedWorkBeeSessions: 1,
				EmbeddedWorkBeeEnabled:  true,
				VirtualMCPHTTPAddr:      "127.0.0.1:7728",
				PooledMCPServers:        4,
				HealthyMCPServers:       3,
				ExecGateCapacity:        4,
				ExecGateInUse:           1,
				ExecGateQueued:          0,
				FreeMemoryBytes:         4 << 30,
				MemoryLowWatermark:      false,
				ReapedWorktrees:         5,
			}, nil
		},
	}
	for method, handler := range handlers {
		if err := server.RegisterMethod(method, handler); err != nil {
			t.Fatalf("RegisterMethod(%s) error = %v", method, err)
		}
	}
	ts := httptest.NewServer(server.Handler())
	t.Cleanup(ts.Close)
	return ts, wrote
}

// TestRemoteClientReadsResourceTelemetryWithinThePairedAllowList proves the
// boundary a paired device reaches over its device token: it reads the resource
// budget and the live resource telemetry of the computer it paired with, and
// the write method is refused as if the daemon did not serve it.
func TestRemoteClientReadsResourceTelemetryWithinThePairedAllowList(t *testing.T) {
	server, wrote := newResourceRemoteServer(t)
	client, err := NewRemoteClient(RemoteConfig{
		BaseURL:               server.URL,
		Token:                 "device-token",
		AllowInsecureLoopback: true,
		Timeout:               5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	budget, err := client.ResourceBudgetGet(ctx)
	if err != nil {
		t.Fatalf("ResourceBudgetGet() error = %v", err)
	}
	if budget.Policy.GlobalHeavyExecSlots != 3 {
		t.Errorf("global heavy exec slots = %d, want the served 3", budget.Policy.GlobalHeavyExecSlots)
	}
	if budget.Policy.UpstreamMCPIdleSeconds != protocol.DefaultUpstreamMCPIdleSeconds {
		t.Errorf("upstream mcp idle seconds = %d, want the default %d", budget.Policy.UpstreamMCPIdleSeconds,
			protocol.DefaultUpstreamMCPIdleSeconds)
	}

	status, err := client.ResourceStatus(ctx)
	if err != nil {
		t.Fatalf("ResourceStatus() error = %v", err)
	}
	if status.LiveAgentProcesses != 2 || status.PooledMCPServers != 4 || status.HealthyMCPServers != 3 {
		t.Errorf("status = %+v, want the served agent and mcp counts", status)
	}
	if status.ExecGateCapacity != 4 || status.ExecGateInUse != 1 || status.ReapedWorktrees != 5 {
		t.Errorf("status = %+v, want the served gate and worktree counts", status)
	}

	_, err = client.ResourceBudgetSet(ctx, protocol.DefaultResourceBudgetPolicy())
	requireRPCError(t, err, CodeMethodNotFound)
	if wrote.Load() {
		t.Error("a paired device reached resource.budget.set, want it refused by the allow-list")
	}
}

// newSteerAndTrainRemoteServer serves a gateway that holds a paired device to
// RemotePairedDeviceMethods, with the steering method and the five merge train
// methods registered, so a test proves what a phone reaches over its device
// token and what it does not. The counter reports how often a merge train write
// handler ran.
func newSteerAndTrainRemoteServer(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	writes := &atomic.Int64{}
	server, err := gateway.NewServer(gateway.ServerConfig{
		Events:         gateway.NewMemoryEventSource(),
		ReadModels:     gateway.NewReadModelStore(),
		AllowedMethods: RemotePairedDeviceMethods(),
	})
	if err != nil {
		t.Fatalf("gateway.NewServer() error = %v", err)
	}
	snapshot := mergeTrainTestSnapshot()
	handlers := map[string]func(context.Context, json.RawMessage) (any, error){
		MethodSessionSteer: func(_ context.Context, params json.RawMessage) (any, error) {
			var request protocol.SteerRequest
			if err := json.Unmarshal(params, &request); err != nil {
				return nil, err
			}
			return protocol.SteerResult{
				SessionID:  request.SessionID,
				RunID:      request.RunID,
				Mode:       request.Mode,
				Accepted:   true,
				AcceptedAt: testTime,
			}, nil
		},
		MethodPRTrainStatus: func(context.Context, json.RawMessage) (any, error) {
			return snapshot, nil
		},
		MethodPRTrainPolicyGet: func(context.Context, json.RawMessage) (any, error) {
			return DefaultPRTrainPolicyView(), nil
		},
		MethodPRTrainEnqueue: func(context.Context, json.RawMessage) (any, error) {
			writes.Add(1)
			return snapshot, nil
		},
		MethodPRTrainCancel: func(context.Context, json.RawMessage) (any, error) {
			writes.Add(1)
			return snapshot, nil
		},
		MethodPRTrainPolicySet: func(context.Context, json.RawMessage) (any, error) {
			writes.Add(1)
			return DefaultPRTrainPolicyView(), nil
		},
	}
	for method, handler := range handlers {
		if err := server.RegisterMethod(method, handler); err != nil {
			t.Fatalf("RegisterMethod(%s) error = %v", method, err)
		}
	}
	ts := httptest.NewServer(server.Handler())
	t.Cleanup(ts.Close)
	return ts, writes
}

// TestRemotePairedDeviceMethodsOpenSteeringAndRefuseTheMergeTrainWrites pins the
// boundary of the remote surface: a paired device steers a session, reads the
// merge train and reads the policy that governs it, and never lands a pull
// request or rewrites that policy.
func TestRemotePairedDeviceMethodsOpenSteeringAndRefuseTheMergeTrainWrites(t *testing.T) {
	methods := RemotePairedDeviceMethods()
	allowed := map[string]bool{}
	for _, method := range methods {
		if allowed[method] {
			t.Errorf("RemotePairedDeviceMethods() names %q twice", method)
		}
		allowed[method] = true
	}
	for _, method := range []string{MethodSessionSteer, MethodPRTrainStatus, MethodPRTrainPolicyGet} {
		if !allowed[method] {
			t.Errorf("RemotePairedDeviceMethods() = missing %q", method)
		}
	}
	for _, method := range MergeTrainPrivilegedMethods() {
		if allowed[method] {
			t.Errorf("RemotePairedDeviceMethods() = %q, want no merge train write on the remote surface", method)
		}
	}
	// The allow-list the daemon is configured with names no merge train write
	// either, so a daemon that predates RemotePairedDeviceMethods still refuses
	// every one of them to a paired device.
	for _, method := range PairedDeviceMethods() {
		for _, write := range MergeTrainPrivilegedMethods() {
			if method == write {
				t.Errorf("PairedDeviceMethods() = %q, want no merge train write", method)
			}
		}
	}
}

// TestRemoteClientSteersAndReadsTheTrainWithinThePairedAllowList proves the
// boundary a paired device reaches over its device token: it steers a session
// whose agent is working, reads the merge train and reads the policy of the
// train, and the three write methods are refused as if the daemon did not serve
// them.
func TestRemoteClientSteersAndReadsTheTrainWithinThePairedAllowList(t *testing.T) {
	server, writes := newSteerAndTrainRemoteServer(t)
	client, err := NewRemoteClient(RemoteConfig{
		BaseURL:               server.URL,
		Token:                 "device-token",
		AllowInsecureLoopback: true,
		Timeout:               5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	answer, err := client.SteerSession(ctx, protocol.SteerRequest{
		SessionID: "sess-1",
		RunID:     "run-7",
		Text:      "keep going, and skip the migration",
		Mode:      protocol.SteerDeliveryInFlight,
	})
	if err != nil {
		t.Fatalf("SteerSession() error = %v", err)
	}
	if !answer.Accepted || answer.Mode != protocol.SteerDeliveryInFlight || answer.RunID != "run-7" {
		t.Errorf("SteerSession() = %+v, want an accepted in-flight delivery to run-7", answer)
	}

	snapshot, err := client.PRTrainStatus(ctx, PRTrainStatusParams{BaseBranch: "main"})
	if err != nil {
		t.Fatalf("PRTrainStatus() error = %v", err)
	}
	if snapshot.TrainID != "train-main" || len(snapshot.Items) != 2 {
		t.Errorf("PRTrainStatus() = %+v, want the served train of main", snapshot)
	}

	view, err := client.PRTrainPolicyGet(ctx)
	if err != nil {
		t.Fatalf("PRTrainPolicyGet() error = %v", err)
	}
	if view.Policy.MaxBatchSize != protocol.DefaultMergeTrainMaxBatchSize {
		t.Errorf("policy = %+v, want the default batch size %d",
			view.Policy, protocol.DefaultMergeTrainMaxBatchSize)
	}

	_, err = client.PRTrainEnqueue(ctx, PRTrainEnqueueRequest{
		PullRequests: []PRTrainEnqueueItem{{PullRequestNumber: 12}},
	})
	requireRPCError(t, err, CodeMethodNotFound)
	_, err = client.PRTrainCancel(ctx, PRTrainCancelRequest{PullRequestNumber: 12})
	requireRPCError(t, err, CodeMethodNotFound)
	_, err = client.PRTrainPolicySet(ctx, protocol.DefaultMergeTrainPolicy())
	requireRPCError(t, err, CodeMethodNotFound)
	if got := writes.Load(); got != 0 {
		t.Errorf("a paired device reached %d merge train writes, want none", got)
	}
}
