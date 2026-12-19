package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
)

// testTime is the deterministic clock of the client tests.
var testTime = time.Date(2025, time.March, 4, 9, 30, 0, 0, time.UTC)

// testServer is a gateway server wired the way honeycombd wires it, so the
// client tests exercise the same method names the daemon serves.
type testServer struct {
	server     *gateway.Server
	events     *gateway.MemoryEventSource
	readModels *gateway.ReadModelStore
	works      []engine.Work

	mu     sync.Mutex
	marked []ReadAck
	badge  protocol.NotificationBadgeState
	token  string
}

// newTestServer builds the gateway server of the client tests.
func newTestServer(t *testing.T) *testServer {
	t.Helper()
	ts := &testServer{
		events:     gateway.NewMemoryEventSource(),
		readModels: gateway.NewReadModelStore(),
		works: []engine.Work{
			{WorkID: "work-1", ProjectID: "proj-a", Title: "Ship the gateway", Status: "in_progress"},
			{WorkID: "work-2", ProjectID: "proj-b", Title: "Water the garden", Status: "done"},
		},
		badge: protocol.NotificationBadgeState{
			TotalUnread: 3,
			ByDomain:    map[string]int64{"work": 2, "life": 1},
			UpdatedAt:   testTime,
		},
	}
	if err := ts.readModels.SetNotificationBadge(ts.badge); err != nil {
		t.Fatalf("SetNotificationBadge() error = %v", err)
	}
	server, err := gateway.NewServer(gateway.ServerConfig{
		Events:     ts.events,
		ReadModels: ts.readModels,
	})
	if err != nil {
		t.Fatalf("gateway.NewServer() error = %v", err)
	}
	ts.server = server
	if err := server.RegisterMethod(MethodSystemHealth, ts.health); err != nil {
		t.Fatalf("RegisterMethod(system.health) error = %v", err)
	}
	if err := server.RegisterMethod(MethodNotificationBadgeState, ts.badgeState); err != nil {
		t.Fatalf("RegisterMethod(notifications.badge_state) error = %v", err)
	}
	if err := server.RegisterMethod(MethodNotificationsMarkRead, ts.markRead); err != nil {
		t.Fatalf("RegisterMethod(notifications.mark_read) error = %v", err)
	}
	if err := server.RegisterMethod(MethodWorkList, ts.workList); err != nil {
		t.Fatalf("RegisterMethod(work.list) error = %v", err)
	}
	return ts
}

// health answers system.health.
func (ts *testServer) health(_ context.Context, _ json.RawMessage) (any, error) {
	return HealthStatus{
		Status:          "ok",
		OK:              true,
		ProtocolVersion: JSONRPCVersion,
		Version:         "test",
		UptimeSeconds:   42.5,
	}, nil
}

// badgeState answers notifications.badge_state.
func (ts *testServer) badgeState(_ context.Context, _ json.RawMessage) (any, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.badge, nil
}

// markRead answers notifications.mark_read and lowers the unread count.
func (ts *testServer) markRead(_ context.Context, params json.RawMessage) (any, error) {
	var ack ReadAck
	if len(params) > 0 {
		if err := json.Unmarshal(params, &ack); err != nil {
			return nil, &gateway.RPCError{Code: CodeInvalidParams, Message: err.Error()}
		}
	}
	ts.mu.Lock()
	ts.marked = append(ts.marked, ack)
	if ack.Count > 0 {
		ts.badge.TotalUnread -= ack.Count
		if ts.badge.TotalUnread < 0 {
			ts.badge.TotalUnread = 0
		}
	}
	ts.badge.UpdatedAt = testTime
	state := ts.badge
	ts.mu.Unlock()
	if err := ts.readModels.SetNotificationBadge(state); err != nil {
		return nil, &gateway.RPCError{Code: CodeInternalError, Message: err.Error()}
	}
	return map[string]any{"ok": true, "totalUnread": state.TotalUnread}, nil
}

// workList answers work.list.
func (ts *testServer) workList(_ context.Context, params json.RawMessage) (any, error) {
	var filter WorkFilter
	if len(params) > 0 {
		if err := json.Unmarshal(params, &filter); err != nil {
			return nil, &gateway.RPCError{Code: CodeInvalidParams, Message: err.Error()}
		}
	}
	out := make([]engine.Work, 0, len(ts.works))
	for _, work := range ts.works {
		if filter.ProjectID != "" && work.ProjectID != filter.ProjectID {
			continue
		}
		out = append(out, work)
	}
	return out, nil
}

// acks reports the read acknowledgements the server received.
func (ts *testServer) acks() []ReadAck {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return append([]ReadAck(nil), ts.marked...)
}

// eventSource exposes the event log of the test server.
func (ts *testServer) eventSource() gateway.EventSource { return ts.events }

// appendEvent stores one event in the log.
func (ts *testServer) appendEvent(kind string) gateway.GatewayEvent {
	return ts.events.Append(gateway.GatewayEvent{
		Type:    kind,
		Payload: json.RawMessage(`{"kind":"` + kind + `"}`),
	})
}

// tokenGuard is an http.Handler that demands a device bearer token.
type tokenGuard struct {
	token string
	next  http.Handler
	mu    sync.Mutex
	seen  []string
}

func (g *tokenGuard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	g.seen = append(g.seen, r.Header.Get("Authorization"))
	g.mu.Unlock()
	if g.token != "" && r.Header.Get("Authorization") != "Bearer "+g.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	g.next.ServeHTTP(w, r)
}

// waitEvent reads one event from a stream or fails the test.
func waitEvent(t *testing.T, ch <-chan Event) Event {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("event stream closed before an event arrived")
		}
		return ev
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for an event")
	}
	return Event{}
}

// requireEventSeqs fails unless the events carry exactly the wanted sequences.
func requireEventSeqs(t *testing.T, events []Event, want ...int64) {
	t.Helper()
	if len(events) != len(want) {
		t.Fatalf("events = %d, want %d", len(events), len(want))
	}
	for i, seq := range want {
		if events[i].Seq != seq {
			t.Fatalf("events[%d].Seq = %d, want %d", i, events[i].Seq, seq)
		}
	}
}

// requireRPCError fails unless err carries the wanted JSON-RPC code.
func requireRPCError(t *testing.T, err error, code int) {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want rpc error %d", code)
	}
	if !errors.Is(err, ErrRPC) {
		t.Fatalf("error = %v, want an rpc error", err)
	}
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) {
		t.Fatalf("error = %v, want an *RPCError", err)
	}
	if rpcErr.Code != code {
		t.Fatalf("rpc error code = %d, want %d", rpcErr.Code, code)
	}
}
