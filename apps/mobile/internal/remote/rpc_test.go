package remote

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// rpcTestEndpoint builds the loopback endpoint of an httptest server.
func rpcTestEndpoint(t *testing.T, server *httptest.Server, path string) Endpoint {
	t.Helper()
	parsed, err := url.Parse(server.URL + path)
	if err != nil {
		t.Fatalf("parse %s: %v", server.URL, err)
	}
	endpoint, err := ValidateEndpoint(parsed.String(), Policy{AllowInsecureLoopback: true})
	if err != nil {
		t.Fatalf("ValidateEndpoint(%s): %v", parsed.String(), err)
	}
	return endpoint
}

// rpcTestToken is the pairing credential of the gateway tests.
func rpcTestToken(t *testing.T) AuthToken {
	t.Helper()
	token, err := NewAuthToken("sess_mobile", "secret-token")
	if err != nil {
		t.Fatalf("NewAuthToken: %v", err)
	}
	return token
}

// rpcTestEvent is one valid GenUI action event.
func rpcTestEvent(requestID string) protocol.UIActionEvent {
	return protocol.UIActionEvent{
		RequestID:       requestID,
		ArtifactID:      "art_one",
		ArtifactVersion: 1,
		NodeID:          "art_one_approval",
		ActionID:        "act_approve",
		Target:          protocol.UIActionTargetApprovalDecision,
		Values:          map[string]string{"approvalId": "appr_one", "decision": "approved"},
		Actor:           "mobile-companion",
		Timestamp:       time.Unix(1700000000, 0).UTC(),
	}
}

// TestGatewayURLDerivesRoutesOnTheSameOrigin checks that the RPC and health
// routes stay on the broker origin of the stream: the companion never sends its
// credential to another host, another port or a plaintext hop.
func TestGatewayURLDerivesRoutesOnTheSameOrigin(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantBoot string
		wantRPC  string
	}{
		{
			name:     "wss stream",
			raw:      "wss://broker.tailnet.ts.net/stream",
			wantBoot: "https://broker.tailnet.ts.net/healthz",
			wantRPC:  "https://broker.tailnet.ts.net/rpc",
		},
		{
			name:     "ws stream keeps the port",
			raw:      "ws://127.0.0.1:8443/stream",
			wantBoot: "http://127.0.0.1:8443/healthz",
			wantRPC:  "http://127.0.0.1:8443/rpc",
		},
		{
			name:     "stream query is dropped",
			raw:      "wss://broker.tailnet.ts.net:9443/events?last_seq=12",
			wantBoot: "https://broker.tailnet.ts.net:9443/healthz",
			wantRPC:  "https://broker.tailnet.ts.net:9443/rpc",
		},
	}
	for _, tc := range cases {
		endpoint, err := ValidateEndpoint(tc.raw, Policy{AllowInsecureLoopback: true})
		if err != nil {
			t.Fatalf("%s: ValidateEndpoint: %v", tc.name, err)
		}
		bootURL := endpoint.BootURL()
		if got := bootURL.String(); got != tc.wantBoot {
			t.Errorf("%s: BootURL() = %s, want %s", tc.name, got, tc.wantBoot)
		}
		rpcURL := endpoint.RPCURL()
		if got := rpcURL.String(); got != tc.wantRPC {
			t.Errorf("%s: RPCURL() = %s, want %s", tc.name, got, tc.wantRPC)
		}
	}
}

// TestRPCClientRefusesAnEndpointOutsideThePolicy checks that a plaintext
// endpoint outside loopback can not be used for RPC either.
func TestRPCClientRefusesAnEndpointOutsideThePolicy(t *testing.T) {
	plaintext := Endpoint{URL: mustParseURL(t, "http://broker.tailnet.ts.net/stream")}
	if _, err := NewRPCClient(plaintext, AuthToken{}, nil); !errors.Is(err, ErrInsecureEndpoint) {
		t.Fatalf("NewRPCClient() error = %v, want ErrInsecureEndpoint", err)
	}
	if _, err := NewRPCClient(Endpoint{}, AuthToken{}, nil); !errors.Is(err, ErrInvalidEndpoint) {
		t.Fatalf("NewRPCClient() error = %v, want ErrInvalidEndpoint", err)
	}
}

// TestRPCClientSnapshotSpeaksTheGatewayContract checks the snapshot round trip:
// the method name, the pairing credential and the decoded answer.
func TestRPCClientSnapshotSpeaksTheGatewayContract(t *testing.T) {
	var got rpcEnvelope
	var gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != RPCPath {
			t.Errorf("request path = %s, want %s", r.URL.Path, RPCPath)
		}
		gotAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		writeJSON(t, w, map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result": protocol.GenUISnapshot{
				BootID:  "boot-a",
				LastSeq: 9,
			},
		})
	}))
	defer server.Close()

	client, err := NewRPCClient(rpcTestEndpoint(t, server, "/stream"), rpcTestToken(t), server.Client())
	if err != nil {
		t.Fatalf("NewRPCClient: %v", err)
	}
	snapshot, err := client.Snapshot(context.Background(), protocol.GenUISnapshotRequest{})
	if err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	if snapshot.BootID != "boot-a" || snapshot.LastSeq != 9 {
		t.Fatalf("snapshot = %+v, want boot-a at seq 9", snapshot)
	}
	if got.Method != protocol.GenUIMethodSnapshot {
		t.Fatalf("gateway method = %q, want %q", got.Method, protocol.GenUIMethodSnapshot)
	}
	if gotAuth != "Bearer secret-token" {
		t.Fatalf("Authorization header = %q, want the pairing bearer", gotAuth)
	}
}

// TestRPCClientSnapshotRejectsAnInvalidAnswer checks that a snapshot the
// protocol refuses never reaches the controller.
func TestRPCClientSnapshotRejectsAnInvalidAnswer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"lastSeq": 1}})
	}))
	defer server.Close()
	client, err := NewRPCClient(rpcTestEndpoint(t, server, "/stream"), rpcTestToken(t), server.Client())
	if err != nil {
		t.Fatalf("NewRPCClient: %v", err)
	}
	if _, err := client.Snapshot(context.Background(), protocol.GenUISnapshotRequest{}); err == nil {
		t.Fatal("Snapshot() accepted an answer without a boot id")
	}
}

// TestRPCClientDispatchActionResendsTheSameRequestID checks the idempotency key
// of an action: a resend carries the same request id, so the host resolves the
// action at most once.
func TestRPCClientDispatchActionResendsTheSameRequestID(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var envelope rpcEnvelope
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &envelope); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if envelope.Method != protocol.GenUIMethodDispatchAction {
			t.Errorf("gateway method = %q, want %q", envelope.Method, protocol.GenUIMethodDispatchAction)
		}
		raw, _ := json.Marshal(envelope.Params)
		var event protocol.UIActionEvent
		if err := json.Unmarshal(raw, &event); err != nil {
			t.Errorf("decode params: %v", err)
		}
		mu.Lock()
		seen = append(seen, event.RequestID)
		first := len(seen) == 1
		mu.Unlock()
		status := protocol.UIActionAckAlreadyResolved
		if first {
			status = protocol.UIActionAckDelivered
		}
		writeJSON(t, w, map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result":  protocol.UIActionAck{RequestID: event.RequestID, Status: status, UpdatedRevision: 2},
		})
	}))
	defer server.Close()

	client, err := NewRPCClient(rpcTestEndpoint(t, server, "/stream"), rpcTestToken(t), server.Client())
	if err != nil {
		t.Fatalf("NewRPCClient: %v", err)
	}
	event := rpcTestEvent("mob_once")
	first, err := client.DispatchGenUIAction(context.Background(), event)
	if err != nil {
		t.Fatalf("DispatchGenUIAction() error = %v", err)
	}
	second, err := client.DispatchGenUIAction(context.Background(), event)
	if err != nil {
		t.Fatalf("DispatchGenUIAction(resend) error = %v", err)
	}
	if first.Status != protocol.UIActionAckDelivered || second.Status != protocol.UIActionAckAlreadyResolved {
		t.Fatalf("acks = %s and %s, want delivered then already_resolved", first.Status, second.Status)
	}
	if len(seen) != 2 || seen[0] != "mob_once" || seen[1] != "mob_once" {
		t.Fatalf("gateway saw request ids %v, want the same id twice", seen)
	}
}

// TestRPCClientDispatchActionRefusedByTheDevice checks that a broker which
// serves genui.snapshot only is reported as a refusal, which is what the view
// needs to roll its optimistic lock back and explain itself.
func TestRPCClientDispatchActionRefusedByTheDevice(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"error":   map[string]any{"code": rpcCodeMethodNotFound, "message": "method not found: genui.dispatchAction"},
		})
	}))
	defer server.Close()
	client, err := NewRPCClient(rpcTestEndpoint(t, server, "/stream"), rpcTestToken(t), server.Client())
	if err != nil {
		t.Fatalf("NewRPCClient: %v", err)
	}
	_, err = client.DispatchGenUIAction(context.Background(), rpcTestEvent("mob_once"))
	if !errors.Is(err, ErrActionNotAuthorised) {
		t.Fatalf("DispatchGenUIAction() error = %v, want ErrActionNotAuthorised", err)
	}
}

// TestRPCClientReportsARefusedCredential checks the unauthorized paths: the
// status code and the gateway error code both mean the pairing is not accepted.
func TestRPCClientReportsARefusedCredential(t *testing.T) {
	t.Run("http status", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer server.Close()
		client, err := NewRPCClient(rpcTestEndpoint(t, server, "/stream"), rpcTestToken(t), server.Client())
		if err != nil {
			t.Fatalf("NewRPCClient: %v", err)
		}
		if _, err := client.Snapshot(context.Background(), protocol.GenUISnapshotRequest{}); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("Snapshot() error = %v, want ErrUnauthorized", err)
		}
	})
	t.Run("gateway error code", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(t, w, map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"error":   map[string]any{"code": rpcCodeUnauthorized, "message": "pairing session expired"},
			})
		}))
		defer server.Close()
		client, err := NewRPCClient(rpcTestEndpoint(t, server, "/stream"), rpcTestToken(t), server.Client())
		if err != nil {
			t.Fatalf("NewRPCClient: %v", err)
		}
		if _, err := client.Snapshot(context.Background(), protocol.GenUISnapshotRequest{}); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("Snapshot() error = %v, want ErrUnauthorized", err)
		}
	})
}

// TestRPCClientRejectsAnActionTheProtocolRefuses checks that an invalid action
// never leaves the phone.
func TestRPCClientRejectsAnActionTheProtocolRefuses(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	client, err := NewRPCClient(rpcTestEndpoint(t, server, "/stream"), rpcTestToken(t), server.Client())
	if err != nil {
		t.Fatalf("NewRPCClient: %v", err)
	}
	broken := rpcTestEvent("")
	if _, err := client.DispatchGenUIAction(context.Background(), broken); err == nil {
		t.Fatal("DispatchGenUIAction() accepted an event without a request id")
	}
	if requests != 0 {
		t.Fatalf("gateway saw %d requests for an action the protocol refuses", requests)
	}
}

// TestRPCClientBootIDReadsTheHealthProbe checks the probe the reconnect loop
// uses to name the broker boot.
func TestRPCClientBootIDReadsTheHealthProbe(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if r.Method != http.MethodGet {
			t.Errorf("probe method = %s, want GET", r.Method)
		}
		writeJSON(t, w, map[string]any{"ok": true, "bootId": "boot-a"})
	}))
	defer server.Close()
	client, err := NewRPCClient(rpcTestEndpoint(t, server, "/stream"), rpcTestToken(t), server.Client())
	if err != nil {
		t.Fatalf("NewRPCClient: %v", err)
	}
	bootID, err := client.BootID(context.Background())
	if err != nil {
		t.Fatalf("BootID() error = %v", err)
	}
	if bootID != "boot-a" {
		t.Fatalf("BootID() = %q, want boot-a", bootID)
	}
	if gotPath != BootPath {
		t.Fatalf("probe path = %q, want %q", gotPath, BootPath)
	}
}

// TestRPCClientBootIDReportsAFailingProbe checks that a broker which does not
// serve the health route fails the probe instead of inventing a boot.
func TestRPCClientBootIDReportsAFailingProbe(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	client, err := NewRPCClient(rpcTestEndpoint(t, server, "/stream"), rpcTestToken(t), server.Client())
	if err != nil {
		t.Fatalf("NewRPCClient: %v", err)
	}
	if _, err := client.BootID(context.Background()); err == nil {
		t.Fatal("BootID() invented a boot id from a 404 probe")
	}
}

// TestRPCClientBoundsACallWithoutADeadline checks that a call can not hang: a
// context without a deadline is bounded by the client timeout.
func TestRPCClientBoundsACallWithoutADeadline(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(release)
		server.Close()
	}()
	client, err := NewRPCClient(rpcTestEndpoint(t, server, "/stream"), rpcTestToken(t), server.Client())
	if err != nil {
		t.Fatalf("NewRPCClient: %v", err)
	}
	client.timeout = 20 * time.Millisecond
	if _, err := client.Snapshot(context.Background(), protocol.GenUISnapshotRequest{}); err == nil {
		t.Fatal("Snapshot() waited for a stalled gateway")
	}
}

// writeJSON writes one JSON answer.
func writeJSON(t *testing.T, w http.ResponseWriter, payload any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		t.Errorf("encode answer: %v", err)
	}
}

// TestRPCErrorRendersTheGatewayMessage keeps the gateway error readable.
func TestRPCErrorRendersTheGatewayMessage(t *testing.T) {
	err := &RPCError{Code: rpcCodeMethodNotFound, Message: "method not found: genui.dispatchAction"}
	if !strings.Contains(err.Error(), "method not found") {
		t.Fatalf("RPCError.Error() = %q, want the gateway message", err.Error())
	}
}
