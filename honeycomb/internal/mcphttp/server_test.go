package mcphttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// echoToolName is a broker-owned tool the test registers on the firewall so
// tools/list and tools/call have a deterministic answer to check.
const echoToolName = "mcphttp_echo"

var testClient = &http.Client{Timeout: 10 * time.Second}

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcErrorBody   `json:"error"`
}

type rpcErrorBody struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// virtualMCPRig serves a real capbroker.VirtualMCP over the loopback server and
// returns the server together with the session token the broker issued.
func virtualMCPRig(t *testing.T) (*Server, string) {
	t.Helper()
	fw, err := capbroker.NewFirewall(nil)
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	vmc, err := capbroker.NewVirtualMCP(fw, nil)
	if err != nil {
		t.Fatalf("NewVirtualMCP: %v", err)
	}
	echo := capbroker.BuiltinTool{
		Name:        echoToolName,
		Description: "Echo one string back to the caller.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`),
		ReadOnly:    true,
	}
	err = fw.RegisterBuiltin(echo, func(_ context.Context, _ capbroker.SessionContext, args map[string]any) (capbroker.ToolResult, error) {
		text, _ := args["text"].(string)
		return capbroker.TextResult("echo: " + text), nil
	})
	if err != nil {
		t.Fatalf("RegisterBuiltin: %v", err)
	}
	sess, err := fw.IssueSession(capbroker.SessionContext{Actor: "agent", Role: protocol.RunRoleWorker})
	if err != nil {
		t.Fatalf("IssueSession: %v", err)
	}
	server, err := Start("", vmc)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Close(ctx); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return server, sess.Token
}

// postJSON sends one JSON-RPC payload to endpoint and returns the response and
// its body.
func postJSON(t *testing.T, endpoint string, payload map[string]any, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := testClient.Do(req)
	if err != nil {
		t.Fatalf("post %s: %v", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, raw
}

// callRPC posts one JSON-RPC request and decodes the envelope, failing the test
// on a transport, status or JSON-RPC error.
func callRPC(t *testing.T, endpoint string, payload map[string]any) json.RawMessage {
	t.Helper()
	resp, raw := postJSON(t, endpoint, payload, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body = %s)", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	var envelope rpcEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("decode envelope: %v (body = %s)", err, raw)
	}
	if envelope.Error != nil {
		t.Fatalf("json-rpc error: %+v (body = %s)", envelope.Error, raw)
	}
	return envelope.Result
}

func TestStartServesVirtualMCPJSONRPC(t *testing.T) {
	server, token := virtualMCPRig(t)
	addr := server.Addr()
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("Addr() = %q, want a 127.0.0.1 listener", addr)
	}
	if strings.HasSuffix(addr, ":0") {
		t.Fatalf("Addr() = %q, want the port the kernel chose", addr)
	}
	endpoint := server.EndpointURL(token)
	if want := "http://" + addr + "/mcp/" + token; endpoint != want {
		t.Fatalf("EndpointURL() = %q, want %q", endpoint, want)
	}

	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name string `json:"name"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(callRPC(t, endpoint, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
	}), &init); err != nil {
		t.Fatalf("decode initialize: %v", err)
	}
	if init.ProtocolVersion == "" {
		t.Fatal("initialize returned no protocolVersion")
	}
	if init.ServerInfo.Name != "honeycomb-capbroker" {
		t.Fatalf("serverInfo.name = %q, want honeycomb-capbroker", init.ServerInfo.Name)
	}

	var listed struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(callRPC(t, endpoint, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/list",
	}), &listed); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	found := false
	for _, tool := range listed.Tools {
		if tool.Name == echoToolName {
			found = true
		}
	}
	if !found {
		t.Fatalf("tools/list = %+v, want it to include %q", listed.Tools, echoToolName)
	}

	var called capbroker.ToolResult
	if err := json.Unmarshal(callRPC(t, endpoint, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{
			"name":      echoToolName,
			"arguments": map[string]any{"text": "loopback"},
		},
	}), &called); err != nil {
		t.Fatalf("decode tools/call: %v", err)
	}
	if called.IsError {
		t.Fatalf("tools/call reported an error result: %+v", called)
	}
	if len(called.Content) != 1 || called.Content[0].Text != "echo: loopback" {
		t.Fatalf("tools/call content = %+v, want one \"echo: loopback\" block", called.Content)
	}
}

func TestEndpointURLPathEscapesToken(t *testing.T) {
	server, err := Start("127.0.0.1:0", http.NotFoundHandler())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		if err := server.Close(context.Background()); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	got := server.EndpointURL("hcs_a/b c")
	want := "http://" + server.Addr() + "/mcp/hcs_a%2Fb%20c"
	if got != want {
		t.Fatalf("EndpointURL() = %q, want %q", got, want)
	}
}

func TestStartDefaultsToLoopbackPortZero(t *testing.T) {
	server, err := Start("", http.NotFoundHandler())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		if err := server.Close(context.Background()); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	host, port, err := net.SplitHostPort(server.Addr())
	if err != nil {
		t.Fatalf("SplitHostPort(%q): %v", server.Addr(), err)
	}
	if host != "127.0.0.1" {
		t.Fatalf("host = %q, want 127.0.0.1", host)
	}
	if port == "" || port == "0" {
		t.Fatalf("port = %q, want the port the kernel chose", port)
	}
}

func TestStartServesIPv6Loopback(t *testing.T) {
	server, err := Start("[::1]:0", http.NotFoundHandler())
	if err != nil {
		t.Skipf("IPv6 loopback is unavailable on this host: %v", err)
	}
	t.Cleanup(func() {
		if err := server.Close(context.Background()); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	host, _, err := net.SplitHostPort(server.Addr())
	if err != nil {
		t.Fatalf("SplitHostPort(%q): %v", server.Addr(), err)
	}
	if host != "::1" {
		t.Fatalf("host = %q, want ::1", host)
	}
}

func TestStartRejectsNonLoopbackAddresses(t *testing.T) {
	for _, addr := range []string{
		"0.0.0.0:0",
		"0.0.0.0:8080",
		"[::]:0",
		"192.168.1.2:8080",
		"10.0.0.5:0",
		"8.8.8.8:80",
		":8080",
		":0",
		"localhost:8080",
		"example.com:8080",
	} {
		t.Run(addr, func(t *testing.T) {
			server, err := Start(addr, http.NotFoundHandler())
			if err == nil {
				_ = server.Close(context.Background())
				t.Fatalf("Start(%q) succeeded, want a refusal", addr)
			}
			if server != nil {
				t.Fatalf("Start(%q) returned a server together with an error", addr)
			}
			if !errors.Is(err, ErrNonLoopbackAddr) {
				t.Fatalf("Start(%q) error = %v, want ErrNonLoopbackAddr", addr, err)
			}
		})
	}
}

func TestStartRejectsMalformedAddresses(t *testing.T) {
	for _, addr := range []string{
		"127.0.0.1",
		"::1",
		"127.0.0.1:",
		"127.0.0.1:notaport",
	} {
		t.Run(addr, func(t *testing.T) {
			server, err := Start(addr, http.NotFoundHandler())
			if err == nil {
				_ = server.Close(context.Background())
				t.Fatalf("Start(%q) succeeded, want an error", addr)
			}
			if server != nil {
				t.Fatalf("Start(%q) returned a server together with an error", addr)
			}
		})
	}
}

func TestStartRequiresHandler(t *testing.T) {
	server, err := Start("", nil)
	if err == nil {
		_ = server.Close(context.Background())
		t.Fatal("Start with a nil handler succeeded, want an error")
	}
	if server != nil {
		t.Fatal("Start with a nil handler returned a server")
	}
}

func TestStartHardensServer(t *testing.T) {
	server, err := Start("", http.NotFoundHandler())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		if err := server.Close(context.Background()); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	if got := server.httpServer.ReadHeaderTimeout; got != 10*time.Second {
		t.Fatalf("ReadHeaderTimeout = %v, want 10s", got)
	}
	// A connection that never finishes its request, a kept-alive connection
	// nobody uses and an oversized header are all bounded, so a local page can
	// not hold the listener or fill it with headers.
	for name, got := range map[string]time.Duration{
		"ReadTimeout":  server.httpServer.ReadTimeout,
		"WriteTimeout": server.httpServer.WriteTimeout,
		"IdleTimeout":  server.httpServer.IdleTimeout,
	} {
		if got <= 0 {
			t.Errorf("%s = %v, want a positive bound", name, got)
		}
	}
	if got := server.httpServer.MaxHeaderBytes; got <= 0 || got > 1<<20 {
		t.Errorf("MaxHeaderBytes = %d, want a sane positive bound", got)
	}
	if got := server.listener.Addr().String(); got != server.Addr() {
		t.Fatalf("listener address = %q, Addr() = %q", got, server.Addr())
	}
}

// TestForeignKeyHostHeaderIsForbidden proves the listener only answers to the
// address it bound: a request that arrives under a name of its own, which is how
// a DNS rebinding page reaches a loopback port, is refused.
func TestForeignHostHeaderIsForbidden(t *testing.T) {
	var calls atomic.Int64
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	server, err := Start("", handler)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		if err := server.Close(context.Background()); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	_, port, err := net.SplitHostPort(server.Addr())
	if err != nil {
		t.Fatalf("split %q: %v", server.Addr(), err)
	}
	for _, host := range []string{"evil.example:" + port, "honeycomb.local:" + port, "127.0.0.1:1"} {
		req, reqErr := http.NewRequest(http.MethodPost, "http://"+server.Addr()+"/mcp/token", strings.NewReader("{}"))
		if reqErr != nil {
			t.Fatalf("build request: %v", reqErr)
		}
		req.Host = host
		resp, postErr := http.DefaultClient.Do(req)
		if postErr != nil {
			t.Fatalf("post with Host %q: %v", host, postErr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("Host %q: status = %d, want 403 (body = %s)", host, resp.StatusCode, raw)
		}
		if got := resp.Header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Host %q: Cache-Control = %q, want no-store", host, got)
		}
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("handler ran %d times for foreign Host requests, want 0", got)
	}

	resp, raw := postJSON(t, "http://"+server.Addr()+"/mcp/token", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status for the bound host = %d, want 200 (body = %s)", resp.StatusCode, raw)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("handler ran %d times, want 1", got)
	}
}

func TestOriginHeaderIsForbidden(t *testing.T) {
	var calls atomic.Int64
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	server, err := Start("", handler)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		if err := server.Close(context.Background()); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	endpoint := "http://" + server.Addr() + "/mcp/token"

	for _, origin := range []string{"https://evil.example", "null", "http://127.0.0.1:3000"} {
		resp, raw := postJSON(t, endpoint, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}, map[string]string{"Origin": origin})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("Origin %q: status = %d, want 403 (body = %s)", origin, resp.StatusCode, raw)
		}
		if got := resp.Header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Origin %q: Cache-Control = %q, want no-store", origin, got)
		}
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("handler ran %d times for Origin requests, want 0", got)
	}

	resp, raw := postJSON(t, endpoint, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status without Origin = %d, want 200 (body = %s)", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control without Origin = %q, want no-store", got)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("handler ran %d times, want 1", got)
	}
}

func TestOriginHeaderIsForbiddenOnVirtualMCP(t *testing.T) {
	server, token := virtualMCPRig(t)
	endpoint := server.EndpointURL(token)
	resp, raw := postJSON(t, endpoint, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/list",
	}, map[string]string{"Origin": "https://evil.example"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (body = %s)", resp.StatusCode, raw)
	}
	if bytes.Contains(raw, []byte("honeycomb-capbroker")) {
		t.Fatalf("refused request leaked a JSON-RPC result: %s", raw)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
}

func TestCloseIsIdempotent(t *testing.T) {
	server, err := Start("", http.NotFoundHandler())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	addr := server.Addr()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Close(ctx); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := server.Close(ctx); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err == nil {
		_ = conn.Close()
		t.Fatalf("server still accepts connections on %s after Close", addr)
	}
}

// TestCloseImmediatelyAfterStartReleasesListener repeats Start followed at once
// by Close, which lands Close inside the window where the Serve goroutine has
// not registered the listener yet. Every iteration must leave the port closed,
// so a dial after Close fails instead of reaching a leaked listener.
func TestCloseImmediatelyAfterStartReleasesListener(t *testing.T) {
	const iterations = 50
	for i := 0; i < iterations; i++ {
		server, err := Start("", http.NotFoundHandler())
		if err != nil {
			t.Fatalf("iteration %d: Start: %v", i, err)
		}
		addr := server.Addr()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = server.Close(ctx)
		cancel()
		if err != nil {
			t.Fatalf("iteration %d: Close: %v", i, err)
		}
		conn, dialErr := net.DialTimeout("tcp", addr, time.Second)
		if dialErr == nil {
			_ = conn.Close()
			t.Fatalf("iteration %d: server still accepts connections on %s after Close", i, addr)
		}
	}
}
