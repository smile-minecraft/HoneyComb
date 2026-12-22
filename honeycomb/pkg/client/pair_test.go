package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// pairingServer is a fake daemon RPC endpoint for the pairing tests.
type pairingServer struct {
	requests atomic.Int64
	auth     atomic.Value
	method   atomic.Value
	params   atomic.Value

	result any
	error  *RPCError
	status int
}

func newPairingServer(t *testing.T, ps *pairingServer) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ps.requests.Add(1)
		if r.URL.Path != "/rpc" {
			http.NotFound(w, r)
			return
		}
		ps.auth.Store(r.Header.Get("Authorization"))
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ps.method.Store(req.Method)
		if raw, err := json.Marshal(req.Params); err == nil {
			ps.params.Store(string(raw))
		}
		if ps.status != 0 {
			w.WriteHeader(ps.status)
		}
		envelope := rpcResponse{JSONRPC: JSONRPCVersion, ID: json.RawMessage("1")}
		switch {
		case ps.error != nil:
			envelope.Error = ps.error
		case ps.result != nil:
			raw, err := json.Marshal(ps.result)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			envelope.Result = raw
		}
		_ = json.NewEncoder(w).Encode(envelope)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestPairTradesCodeForDeviceToken(t *testing.T) {
	ps := &pairingServer{result: PairingResult{
		Token:      "device-secret-token",
		DeviceID:   "device-1",
		DeviceName: "phone",
	}}
	server := newPairingServer(t, ps)
	result, err := Pair(context.Background(), PairConfig{
		BaseURL:               server.URL,
		Code:                  " 123456 ",
		DeviceName:            "phone",
		AllowInsecureLoopback: true,
	})
	if err != nil {
		t.Fatalf("Pair() error = %v", err)
	}
	if result.Token != "device-secret-token" || result.DeviceID != "device-1" {
		t.Fatalf("Pair() result = %+v", result)
	}
	if got := ps.method.Load(); got != MethodPairingExchange {
		t.Fatalf("method = %v, want %s", got, MethodPairingExchange)
	}
	if got := ps.auth.Load(); got != "" {
		t.Fatalf("Authorization header = %q, want empty", got)
	}
	var sent map[string]string
	if err := json.Unmarshal([]byte(ps.params.Load().(string)), &sent); err != nil {
		t.Fatalf("decode params: %v", err)
	}
	if sent["code"] != "123456" || sent["deviceName"] != "phone" {
		t.Fatalf("params = %v, want the trimmed code and device name", sent)
	}
}

func TestPairRefusesPlaintextRemoteOrigin(t *testing.T) {
	ps := &pairingServer{result: PairingResult{Token: "token"}}
	server := newPairingServer(t, ps)
	_, err := Pair(context.Background(), PairConfig{BaseURL: server.URL, Code: "123456"})
	if !errors.Is(err, ErrInsecureEndpoint) {
		t.Fatalf("Pair() error = %v, want %v", err, ErrInsecureEndpoint)
	}
	if ps.requests.Load() != 0 {
		t.Fatalf("the refused pairing sent %d requests, want 0", ps.requests.Load())
	}
}

func TestPairRefusesNonLoopbackHTTPEvenWhenLoopbackIsAllowed(t *testing.T) {
	_, err := Pair(context.Background(), PairConfig{
		BaseURL:               "http://hive.example:7788",
		Code:                  "123456",
		AllowInsecureLoopback: true,
	})
	if !errors.Is(err, ErrInsecureEndpoint) {
		t.Fatalf("Pair() error = %v, want %v", err, ErrInsecureEndpoint)
	}
}

func TestPairRequiresACode(t *testing.T) {
	ps := &pairingServer{result: PairingResult{Token: "token"}}
	server := newPairingServer(t, ps)
	if _, err := Pair(context.Background(), PairConfig{BaseURL: server.URL, Code: "  ", AllowInsecureLoopback: true}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("Pair() error = %v, want %v", err, ErrInvalidConfig)
	}
	if ps.requests.Load() != 0 {
		t.Fatalf("the refused pairing sent %d requests, want 0", ps.requests.Load())
	}
}

func TestPairRejectsAnEmptyTokenAnswer(t *testing.T) {
	ps := &pairingServer{result: PairingResult{DeviceID: "device-1"}}
	server := newPairingServer(t, ps)
	if _, err := Pair(context.Background(), PairConfig{BaseURL: server.URL, Code: "123456", AllowInsecureLoopback: true}); !errors.Is(err, ErrRPC) {
		t.Fatalf("Pair() error = %v, want %v", err, ErrRPC)
	}
}

func TestPairReportsTheDaemonRefusal(t *testing.T) {
	ps := &pairingServer{error: &RPCError{Code: CodeUnauthorized, Message: "pairing code expired"}}
	server := newPairingServer(t, ps)
	_, err := Pair(context.Background(), PairConfig{BaseURL: server.URL, Code: "123456", AllowInsecureLoopback: true})
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Pair() error = %v, want %v", err, ErrUnauthorized)
	}
	if err == nil || !contains(err.Error(), "pairing code expired") {
		t.Fatalf("Pair() error = %v, want the daemon message", err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
