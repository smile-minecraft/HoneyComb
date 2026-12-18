package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// fakeLauncher counts the EnsureRunning calls of the connector.
type fakeLauncher struct {
	calls atomic.Int64
	err   error
}

func (l *fakeLauncher) EnsureRunning(ctx context.Context) error {
	l.calls.Add(1)
	return l.err
}

// fakeDaemonClient is an in-memory DaemonClient that records requests.
type fakeDaemonClient struct {
	results   map[string]json.RawMessage
	errors    map[string]error
	calls     []string
	lastParam any
	closed    bool
	failTimes int
}

func (c *fakeDaemonClient) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.calls = append(c.calls, method)
	c.lastParam = params
	if c.failTimes > 0 {
		c.failTimes--
		return nil, fmt.Errorf("%w: connection refused", ErrDaemonUnavailable)
	}
	if err, ok := c.errors[method]; ok {
		return nil, err
	}
	result, ok := c.results[method]
	if !ok {
		return nil, fmt.Errorf("unexpected method %q", method)
	}
	return result, nil
}

func (c *fakeDaemonClient) Endpoint() string { return "unix:///tmp/fake.sock" }

func (c *fakeDaemonClient) Close() error {
	c.closed = true
	return nil
}

func TestEndpointValidate(t *testing.T) {
	table := []struct {
		name     string
		endpoint Endpoint
		wantErr  bool
	}{
		{name: "unix socket", endpoint: Endpoint{SocketPath: "/tmp/honeycombd.sock"}},
		{name: "ipv4 loopback", endpoint: Endpoint{Host: "127.0.0.1", Port: 47800}},
		{name: "ipv6 loopback", endpoint: Endpoint{Host: "::1", Port: 47800}},
		{name: "localhost", endpoint: Endpoint{Host: "localhost", Port: 47800}},
		{name: "public host", endpoint: Endpoint{Host: "example.com", Port: 47800}, wantErr: true},
		{name: "private lan host", endpoint: Endpoint{Host: "192.168.1.20", Port: 47800}, wantErr: true},
		{name: "wildcard bind", endpoint: Endpoint{Host: "0.0.0.0", Port: 47800}, wantErr: true},
		{name: "missing both", endpoint: Endpoint{}, wantErr: true},
		{name: "port out of range", endpoint: Endpoint{Host: "127.0.0.1", Port: 70000}, wantErr: true},
		{name: "missing port", endpoint: Endpoint{Host: "127.0.0.1"}, wantErr: true},
		{name: "control characters", endpoint: Endpoint{SocketPath: "/tmp/honey" + string(rune(10)) + "d.sock"}, wantErr: true},
	}
	for _, tc := range table {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.endpoint.Validate()
			if tc.wantErr && !errors.Is(err, ErrInvalidEndpoint) {
				t.Fatalf("Validate returned %v, want %v", err, ErrInvalidEndpoint)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("Validate returned %v, want nil", err)
			}
		})
	}
}

func TestEndpointNetworkAndString(t *testing.T) {
	socket := Endpoint{SocketPath: "/tmp/honeycombd.sock"}
	network, address, err := socket.Network()
	if err != nil || network != "unix" || address != "/tmp/honeycombd.sock" {
		t.Fatalf("socket network = %q %q %v", network, address, err)
	}
	if got := socket.String(); got != "unix:///tmp/honeycombd.sock" {
		t.Fatalf("socket String = %q", got)
	}
	loopback := Endpoint{Host: "localhost", Port: 47800}
	network, address, err = loopback.Network()
	if err != nil || network != "tcp" || address != "127.0.0.1:47800" {
		t.Fatalf("loopback network = %q %q %v", network, address, err)
	}
	if got := loopback.String(); got != "http://127.0.0.1:47800" {
		t.Fatalf("loopback String = %q", got)
	}
	if _, _, err := (Endpoint{Host: "example.com", Port: 80}).Network(); err == nil {
		t.Fatal("a public endpoint must not produce a dial address")
	}
}

func TestDefaultEndpointStaysLocal(t *testing.T) {
	t.Setenv("HONEYCOMB_SOCKET", "")
	endpoint := DefaultEndpoint()
	if endpoint.SocketPath == "" {
		t.Fatal("the default endpoint must be a unix socket")
	}
	if !strings.HasSuffix(endpoint.SocketPath, "honeycombd.sock") {
		t.Fatalf("default socket = %q", endpoint.SocketPath)
	}
	if strings.Contains(endpoint.SocketPath, ".honeycomb") {
		t.Fatalf("the default socket must not live in the user's home directory, got %q", endpoint.SocketPath)
	}
	if err := endpoint.Validate(); err != nil {
		t.Fatalf("the default endpoint must validate: %v", err)
	}

	t.Setenv("HONEYCOMB_SOCKET", "/tmp/custom-honeycombd.sock")
	if got := DefaultEndpoint().SocketPath; got != "/tmp/custom-honeycombd.sock" {
		t.Fatalf("the environment override must win, got %q", got)
	}
}

// newLoopbackDaemon serves JSON-RPC on a loopback test server.
func newLoopbackDaemon(t *testing.T, handler func(method string, params json.RawMessage) (any, *rpcError)) (*httptest.Server, Endpoint) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		result, rpcErr := handler(request.Method, request.Params)
		response := rpcResponse{JSONRPC: DaemonRPCVersion, ID: request.ID}
		if rpcErr != nil {
			response.Error = rpcErr
		} else {
			raw, err := json.Marshal(result)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			response.Result = raw
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(response); err != nil {
			t.Errorf("encode response: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	host, portText, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatalf("split test server address: %v", err)
	}
	port, err := net.LookupPort("tcp", portText)
	if err != nil {
		t.Fatalf("resolve test server port: %v", err)
	}
	return server, Endpoint{Host: host, Port: port}
}

func TestHTTPClientSpeaksJSONRPCToLoopbackDaemon(t *testing.T) {
	var seenMethod string
	var seenParams json.RawMessage
	_, endpoint := newLoopbackDaemon(t, func(method string, params json.RawMessage) (any, *rpcError) {
		seenMethod = method
		seenParams = params
		switch method {
		case MethodBadgeState:
			return testBadgeState(), nil
		case MethodHealth:
			return map[string]any{"status": "ok"}, nil
		default:
			return nil, &rpcError{Code: -32601, Message: "method not found"}
		}
	})
	client, err := NewHTTPClient(endpoint, time.Second)
	if err != nil {
		t.Fatalf("NewHTTPClient failed: %v", err)
	}
	defer func() {
		if err := client.Close(); err != nil {
			t.Fatalf("Close failed: %v", err)
		}
	}()
	if client.Endpoint() != endpoint.String() {
		t.Fatalf("Endpoint = %q, want %q", client.Endpoint(), endpoint.String())
	}
	raw, err := client.Call(context.Background(), MethodBadgeState, map[string]string{"scope": "all"})
	if err != nil {
		t.Fatalf("Call failed: %v", err)
	}
	if seenMethod != MethodBadgeState {
		t.Fatalf("daemon saw method %q", seenMethod)
	}
	if !strings.Contains(string(seenParams), `"scope":"all"`) {
		t.Fatalf("daemon saw params %s", seenParams)
	}
	var state protocol.NotificationBadgeState
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if state.TotalUnread != 2 {
		t.Fatalf("badge state total = %d, want 2", state.TotalUnread)
	}
	if _, err := client.Call(context.Background(), "no.such.method", nil); err == nil {
		t.Fatal("a JSON-RPC error must surface as a Go error")
	}
	if _, err := client.Call(context.Background(), "  ", nil); err == nil {
		t.Fatal("an empty method must be rejected")
	}
}

func TestNewHTTPClientRejectsPublicEndpoint(t *testing.T) {
	if _, err := NewHTTPClient(Endpoint{Host: "example.com", Port: 443}, time.Second); !errors.Is(err, ErrInvalidEndpoint) {
		t.Fatalf("NewHTTPClient returned %v, want %v", err, ErrInvalidEndpoint)
	}
}

// shortSocketDir creates a socket directory with a path short enough for the
// unix domain socket limit on every host platform.
func shortSocketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(os.TempDir(), "hc-")
	if err != nil {
		t.Fatalf("create socket directory: %v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("clean socket directory: %v", err)
		}
	})
	return dir
}

func TestHTTPClientSpeaksJSONRPCToUnixSocket(t *testing.T) {
	socket := filepath.Join(shortSocketDir(t), "d.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen on the test unix socket: %v", err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		result, err := json.Marshal(map[string]string{"status": "ok"})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(rpcResponse{JSONRPC: DaemonRPCVersion, ID: request.ID, Result: result}); err != nil {
			t.Errorf("encode response: %v", err)
		}
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Errorf("close daemon server: %v", err)
		}
	})

	endpoint := Endpoint{SocketPath: socket}
	client, err := NewHTTPClient(endpoint, time.Second)
	if err != nil {
		t.Fatalf("NewHTTPClient failed: %v", err)
	}
	defer func() { _ = client.Close() }()
	raw, err := client.Call(context.Background(), MethodHealth, nil)
	if err != nil {
		t.Fatalf("Call over the unix socket failed: %v", err)
	}
	if !strings.Contains(string(raw), `"status":"ok"`) {
		t.Fatalf("health result = %s", raw)
	}
}

func TestHTTPClientReportsUnavailableDaemon(t *testing.T) {
	client, err := NewHTTPClient(Endpoint{SocketPath: filepath.Join(shortSocketDir(t), "missing.sock")}, 200*time.Millisecond)
	if err != nil {
		t.Fatalf("NewHTTPClient failed: %v", err)
	}
	defer func() { _ = client.Close() }()
	if _, err := client.Call(context.Background(), MethodHealth, nil); !errors.Is(err, ErrDaemonUnavailable) {
		t.Fatalf("an unreachable socket must report %v, got %v", ErrDaemonUnavailable, err)
	}
}

func TestConnectorLaunchesTheDaemonAndRetriesOnce(t *testing.T) {
	endpoint := Endpoint{SocketPath: "/tmp/honeycombd-test.sock"}
	launcher := &fakeLauncher{}
	connector, err := NewConnector(endpoint, launcher)
	if err != nil {
		t.Fatalf("NewConnector failed: %v", err)
	}
	if connector.Endpoint() != endpoint.String() {
		t.Fatalf("Endpoint = %q, want %q", connector.Endpoint(), endpoint.String())
	}
	client := &fakeDaemonClient{
		results:   map[string]json.RawMessage{MethodHealth: json.RawMessage(`{"status":"ok"}`)},
		failTimes: 1,
	}
	connector.newClient = func(endpoint Endpoint, timeout time.Duration) (DaemonClient, error) {
		return client, nil
	}
	raw, err := connector.Call(context.Background(), MethodHealth, nil)
	if err != nil {
		t.Fatalf("Call failed: %v", err)
	}
	if !strings.Contains(string(raw), `"status":"ok"`) {
		t.Fatalf("result = %s", raw)
	}
	if got := launcher.calls.Load(); got != 2 {
		t.Fatalf("the launcher ran %d times, want an initial launch plus one relaunch", got)
	}
	if len(client.calls) != 2 {
		t.Fatalf("the request was sent %d times, want the retry pair", len(client.calls))
	}
	if err := connector.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if !client.closed {
		t.Fatal("Close must release the cached client")
	}
	if err := connector.Close(); err != nil {
		t.Fatalf("a second Close must be a no-op, got %v", err)
	}
}

func TestConnectorSurfacesLauncherFailure(t *testing.T) {
	launcher := &fakeLauncher{err: fmt.Errorf("spawn honeycombd: %w", os.ErrNotExist)}
	connector, err := NewConnector(Endpoint{SocketPath: "/tmp/honeycombd-test.sock"}, launcher)
	if err != nil {
		t.Fatalf("NewConnector failed: %v", err)
	}
	if _, err := connector.Call(context.Background(), MethodHealth, nil); err == nil {
		t.Fatal("a launcher failure must abort the call")
	}
	if _, err := NewConnector(Endpoint{Host: "example.com", Port: 80}, nil); !errors.Is(err, ErrInvalidEndpoint) {
		t.Fatalf("NewConnector returned %v, want %v", err, ErrInvalidEndpoint)
	}
	withoutLauncher, err := NewConnector(Endpoint{Host: "127.0.0.1", Port: 47800}, nil)
	if err != nil {
		t.Fatalf("NewConnector without launcher failed: %v", err)
	}
	withoutLauncher.newClient = func(endpoint Endpoint, timeout time.Duration) (DaemonClient, error) {
		return &fakeDaemonClient{
			results: map[string]json.RawMessage{MethodHealth: json.RawMessage(`{"status":"ok"}`)},
			errors:  map[string]error{MethodWorkList: errors.New("boom")},
		}, nil
	}
	if _, err := withoutLauncher.Call(context.Background(), MethodHealth, nil); err != nil {
		t.Fatalf("a connector without a launcher must still work: %v", err)
	}
	if _, err := withoutLauncher.Call(context.Background(), MethodWorkList, nil); err == nil {
		t.Fatal("a daemon error must surface unchanged when there is no launcher to retry")
	}
}

func TestFetchBadgeStateAndMarkNotificationsRead(t *testing.T) {
	stateJSON, err := json.Marshal(testBadgeState())
	if err != nil {
		t.Fatalf("marshal badge state: %v", err)
	}
	client := &fakeDaemonClient{results: map[string]json.RawMessage{
		MethodBadgeState: stateJSON,
		MethodMarkRead:   json.RawMessage(`{"ok":true}`),
	}}
	state, err := FetchBadgeState(context.Background(), client)
	if err != nil {
		t.Fatalf("FetchBadgeState failed: %v", err)
	}
	if state.TotalUnread != 2 || state.ByProject["proj-alpha"] != 2 {
		t.Fatalf("badge state = %+v", state)
	}
	if client.calls[0] != MethodBadgeState {
		t.Fatalf("the first call was %q", client.calls[0])
	}

	ack := AckResult{IDs: []string{"n1"}, Count: 1, ProjectID: "proj-alpha", ChannelID: "hex-map", Domain: "work"}
	if err := MarkNotificationsRead(context.Background(), client, ack); err != nil {
		t.Fatalf("MarkNotificationsRead failed: %v", err)
	}
	encoded, err := json.Marshal(client.lastParam)
	if err != nil {
		t.Fatalf("marshal recorded params: %v", err)
	}
	for _, want := range []string{`"ids":["n1"]`, `"count":1`, `"projectId":"proj-alpha"`, `"channelId":"hex-map"`} {
		if !strings.Contains(string(encoded), want) {
			t.Fatalf("mark read params %s are missing %s", encoded, want)
		}
	}

	empty := &fakeDaemonClient{results: map[string]json.RawMessage{
		MethodBadgeState: json.RawMessage(""),
		MethodMarkRead:   json.RawMessage(`{}`),
	}}
	if _, err := FetchBadgeState(context.Background(), empty); err == nil {
		t.Fatal("an empty badge payload must be rejected")
	}
	invalid := &fakeDaemonClient{results: map[string]json.RawMessage{MethodBadgeState: json.RawMessage(`{"totalUnread":-4}`)}}
	if _, err := FetchBadgeState(context.Background(), invalid); err == nil {
		t.Fatal("an invalid badge payload must be rejected")
	}
	failing := &fakeDaemonClient{errors: map[string]error{MethodMarkRead: errors.New("daemon offline")}}
	if err := MarkNotificationsRead(context.Background(), failing, ack); err == nil {
		t.Fatal("a daemon error must surface from MarkNotificationsRead")
	}
}
