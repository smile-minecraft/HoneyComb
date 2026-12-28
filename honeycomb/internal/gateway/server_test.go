package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
}

func postRPC(t *testing.T, url, method string, params any, headers map[string]string) (int, rpcEnvelope) {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
		"id":      1,
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	var env rpcEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return resp.StatusCode, env
}

func seedEvents(t *testing.T, src *MemoryEventSource) {
	t.Helper()
	for i := 1; i <= 3; i++ {
		payload, _ := json.Marshal(map[string]int{"n": i})
		src.Append(GatewayEvent{Type: "test.event", Payload: payload})
	}
}

func TestGatewayRPCAndHTTPReplay(t *testing.T) {
	src := NewMemoryEventSource()
	seedEvents(t, src)
	srv, err := NewServer(ServerConfig{Events: src})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	status, env := postRPC(t, ts.URL+"/rpc", "gateway.ping", map[string]any{}, nil)
	if status != http.StatusOK || env.Error != nil || !strings.Contains(string(env.Result), "\"ok\":true") {
		t.Fatalf("ping: status=%d env=%+v", status, env)
	}

	_, env = postRPC(t, ts.URL+"/rpc", "gateway.listEvents", map[string]any{"lastSeq": 1}, nil)
	if env.Error != nil {
		t.Fatalf("listEvents: %+v", env.Error)
	}
	var events []GatewayEvent
	if err := json.Unmarshal(env.Result, &events); err != nil {
		t.Fatalf("decode events: %v", err)
	}
	if len(events) != 2 || events[0].Seq != 2 || events[1].Seq != 3 {
		t.Fatalf("events after seq 1 = %+v, want seqs 2,3", events)
	}

	resp, err := http.Get(ts.URL + "/events?last_seq=2")
	if err != nil {
		t.Fatalf("get events: %v", err)
	}
	defer resp.Body.Close()
	var httpEvents []GatewayEvent
	if err := json.NewDecoder(resp.Body).Decode(&httpEvents); err != nil {
		t.Fatalf("decode http events: %v", err)
	}
	if len(httpEvents) != 1 || httpEvents[0].Seq != 3 {
		t.Fatalf("http events = %+v, want seq 3 only", httpEvents)
	}

	_, env = postRPC(t, ts.URL+"/rpc", "gateway.nope", map[string]any{}, nil)
	if env.Error == nil || env.Error.Code != -32601 {
		t.Fatalf("unknown method env = %+v, want -32601", env)
	}
}

func TestGatewayReadModelRPC(t *testing.T) {
	store := NewReadModelStore()
	if err := store.SetNotificationBadge(testBadge()); err != nil {
		t.Fatalf("seed badge: %v", err)
	}
	if err := store.SetUsageSnapshot(testUsage()); err != nil {
		t.Fatalf("seed usage: %v", err)
	}
	if err := store.SetPlanHexMap(testPlan()); err != nil {
		t.Fatalf("seed plan: %v", err)
	}
	srv, err := NewServer(ServerConfig{ReadModels: store})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	_, env := postRPC(t, ts.URL+"/rpc", "gateway.notificationBadge", map[string]any{}, nil)
	if env.Error != nil || !strings.Contains(string(env.Result), "\"totalUnread\":7") {
		t.Fatalf("badge rpc = %+v result=%s", env.Error, env.Result)
	}
	_, env = postRPC(t, ts.URL+"/rpc", "gateway.usageSnapshot", map[string]any{"sessionId": "session-1"}, nil)
	if env.Error != nil || !strings.Contains(string(env.Result), "\"sessionId\":\"session-1\"") {
		t.Fatalf("usage rpc = %+v result=%s", env.Error, env.Result)
	}
	_, env = postRPC(t, ts.URL+"/rpc", "gateway.planHexMap", map[string]any{"planId": "wrk_plan"}, nil)
	if env.Error != nil || !strings.Contains(string(env.Result), "\"planTitle\":\"gateway\"") {
		t.Fatalf("plan rpc = %+v result=%s", env.Error, env.Result)
	}
	_, env = postRPC(t, ts.URL+"/rpc", "gateway.activePlanHexMap", map[string]any{"projectId": "prj_honeycomb"}, nil)
	if env.Error != nil || !strings.Contains(string(env.Result), "\"planTitle\":\"gateway\"") {
		t.Fatalf("active plan rpc = %+v result=%s", env.Error, env.Result)
	}
	_, env = postRPC(t, ts.URL+"/rpc", "gateway.activePlanHexMap", map[string]any{}, nil)
	if env.Error != nil || !strings.Contains(string(env.Result), "\"planId\":\"wrk_plan\"") {
		t.Fatalf("latest plan rpc = %+v result=%s", env.Error, env.Result)
	}
	_, env = postRPC(t, ts.URL+"/rpc", "gateway.activePlanHexMap", map[string]any{"projectId": "prj_gone"}, nil)
	if env.Error == nil || env.Error.Code != -32004 {
		t.Fatalf("active plan rpc of an unknown project = %+v, want not found", env)
	}
}

func TestGatewayWebSocketLastSeqReplay(t *testing.T) {
	src := NewMemoryEventSource()
	seedEvents(t, src)
	srv, err := NewServer(ServerConfig{Events: src})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?last_seq=1"
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.CloseNow()

	readEvent := func() GatewayEvent {
		t.Helper()
		_, data, rerr := conn.Read(ctx)
		if rerr != nil {
			t.Fatalf("ws read: %v", rerr)
		}
		var ev GatewayEvent
		if jerr := json.Unmarshal(data, &ev); jerr != nil {
			t.Fatalf("decode ws event: %v", jerr)
		}
		return ev
	}
	if ev := readEvent(); ev.Seq != 2 {
		t.Fatalf("first replayed seq = %d, want 2", ev.Seq)
	}
	if ev := readEvent(); ev.Seq != 3 {
		t.Fatalf("second replayed seq = %d, want 3", ev.Seq)
	}
	// Live events keep flowing on the same connection after the backlog.
	src.Append(GatewayEvent{Type: "test.live"})
	if ev := readEvent(); ev.Seq != 4 || ev.Type != "test.live" {
		t.Fatalf("live event = %+v, want seq 4 test.live", ev)
	}
}

func TestGatewayAuthFlow(t *testing.T) {
	pm := NewPairingManager()
	srv, err := NewServer(ServerConfig{Pairing: pm, RequireAuth: true})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	status, env := postRPC(t, ts.URL+"/rpc", "gateway.ping", map[string]any{}, nil)
	if status != http.StatusUnauthorized || env.Error == nil || env.Error.Code != -32001 {
		t.Fatalf("unauthenticated ping: status=%d env=%+v", status, env)
	}

	code, _, err := pm.CreatePairingCode("phone")
	if err != nil {
		t.Fatalf("create code: %v", err)
	}
	_, env = postRPC(t, ts.URL+"/rpc", "pairing.exchange", map[string]any{"code": code, "deviceName": "phone"}, nil)
	if env.Error != nil {
		t.Fatalf("exchange rpc: %+v", env.Error)
	}
	var exchanged struct {
		Token    string `json:"token"`
		DeviceID string `json:"deviceId"`
	}
	if err := json.Unmarshal(env.Result, &exchanged); err != nil {
		t.Fatalf("decode exchange: %v", err)
	}
	if exchanged.Token == "" || exchanged.DeviceID == "" {
		t.Fatalf("exchange result = %+v", exchanged)
	}

	auth := map[string]string{"Authorization": "Bearer " + exchanged.Token}
	status, env = postRPC(t, ts.URL+"/rpc", "gateway.ping", map[string]any{}, auth)
	if status != http.StatusOK || env.Error != nil {
		t.Fatalf("authenticated ping: status=%d env=%+v", status, env)
	}

	if err := pm.Revoke(exchanged.DeviceID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	status, _ = postRPC(t, ts.URL+"/rpc", "gateway.ping", map[string]any{}, auth)
	if status != http.StatusUnauthorized {
		t.Fatalf("ping after revoke: status=%d, want 401", status)
	}
}
