package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// recordingMethod registers a method that counts its invocations, so a test can
// tell a request the gateway refused from one it handed to a handler.
func recordingMethod(t *testing.T, srv *Server, name string) *atomic.Int64 {
	t.Helper()
	var calls atomic.Int64
	err := srv.RegisterMethod(name, func(ctx context.Context, params json.RawMessage) (any, error) {
		calls.Add(1)
		return map[string]any{"ok": true}, nil
	})
	if err != nil {
		t.Fatalf("register %s: %v", name, err)
	}
	return &calls
}

func TestDispatchRefusesCallerWithUnacceptedScope(t *testing.T) {
	for _, declared := range []string{string(protocol.CallerScopePairedMobile), "totally-unknown"} {
		srv, err := NewServer(ServerConfig{})
		if err != nil {
			t.Fatalf("new server: %v", err)
		}
		calls := recordingMethod(t, srv, "test.record")
		ts := httptest.NewServer(srv.Handler())

		status, env := postRPC(t, ts.URL+"/rpc", "test.record", map[string]any{}, map[string]string{
			HeaderCallerScope: declared,
		})
		if status != http.StatusUnauthorized {
			t.Fatalf("declared %q: status = %d, want %d", declared, status, http.StatusUnauthorized)
		}
		if env.Error == nil || env.Error.Code != codeUnauthorized {
			t.Fatalf("declared %q: error = %+v, want code %d", declared, env.Error, codeUnauthorized)
		}
		if !strings.Contains(env.Error.Message, declared) {
			t.Fatalf("declared %q: message = %q, want the rejected scope named", declared, env.Error.Message)
		}
		if got := calls.Load(); got != 0 {
			t.Fatalf("declared %q: handler called %d times, want 0", declared, got)
		}
		if clients := srv.clients.Snapshot(); len(clients) != 0 {
			t.Fatalf("declared %q: clients = %+v, want none registered", declared, clients)
		}
		ts.Close()
	}
}

func TestDispatchAcceptsLocalCLICaller(t *testing.T) {
	srv, err := NewServer(ServerConfig{})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	calls := recordingMethod(t, srv, "test.record")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	status, env := postRPC(t, ts.URL+"/rpc", "test.record", map[string]any{}, map[string]string{
		HeaderCallerScope: string(protocol.CallerScopeLocalCLI),
		HeaderClientID:    "hc",
		HeaderSessionID:   "term-1",
	})
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d", status, http.StatusOK)
	}
	if env.Error != nil {
		t.Fatalf("error = %+v, want none", env.Error)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("handler called %d times, want 1", got)
	}
	if scopes := srv.clients.Scopes(); scopes[protocol.CallerScopeLocalCLI] != 1 {
		t.Fatalf("scopes = %+v, want one local-cli caller", scopes)
	}
}
