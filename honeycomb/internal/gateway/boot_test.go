package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestMemoryEventSourceBootIDIsUniquePerSource proves every daemon boot gets its
// own boot id, so two processes started in the same millisecond still never
// share one.
func TestMemoryEventSourceBootIDIsUniquePerSource(t *testing.T) {
	seen := make(map[string]int)
	for i := 0; i < 64; i++ {
		src := NewMemoryEventSource()
		bootID := src.BootID()
		if bootID == "" {
			t.Fatalf("boot id of source %d is empty", i)
		}
		if first, dup := seen[bootID]; dup {
			t.Fatalf("sources %d and %d share the boot id %q", first, i, bootID)
		}
		seen[bootID] = i
	}
}

// TestMemoryEventSourceTagsEventsWithBootID proves every event envelope carries
// the boot id of its source and that sequence numbers restart at 1 in a new boot.
func TestMemoryEventSourceTagsEventsWithBootID(t *testing.T) {
	ctx := context.Background()
	first := NewMemoryEventSource()
	for i := 0; i < 3; i++ {
		first.Append(GatewayEvent{Type: "test.event"})
	}

	second := NewMemoryEventSource()
	second.Append(GatewayEvent{Type: "test.event"})

	if first.BootID() == second.BootID() {
		t.Fatalf("a rebuilt event source kept the boot id %q", first.BootID())
	}
	if first.LastSeq() != 3 || second.LastSeq() != 1 {
		t.Fatalf("last seq after restart = %d, want 1 (first boot had %d)", second.LastSeq(), first.LastSeq())
	}
	events, err := second.ListAfter(ctx, 0)
	if err != nil {
		t.Fatalf("list after restart: %v", err)
	}
	if len(events) != 1 || events[0].Seq != 1 || events[0].BootID != second.BootID() {
		t.Fatalf("events of the new boot = %+v, want seq 1 tagged with %q", events, second.BootID())
	}
}

// TestMemoryEventSourceStaleCursorFromAnotherBoot defines what a cursor carried
// over from a previous boot sees: an empty backlog, while the boot id on every
// event is what tells the client to rewind instead of resuming.
func TestMemoryEventSourceStaleCursorFromAnotherBoot(t *testing.T) {
	ctx := context.Background()
	old := NewMemoryEventSource()
	seedEvents(t, old)
	staleCursor := old.LastSeq()
	if staleCursor != 3 {
		t.Fatalf("cursor of the old boot = %d, want 3", staleCursor)
	}

	restarted := NewMemoryEventSource()
	seedEvents(t, restarted)

	stale, err := restarted.ListAfter(ctx, staleCursor)
	if err != nil {
		t.Fatalf("list with a stale cursor: %v", err)
	}
	if len(stale) != 0 {
		t.Fatalf("stale cursor %d answered %+v, want an empty backlog", staleCursor, stale)
	}

	fresh, err := restarted.ListAfter(ctx, 0)
	if err != nil {
		t.Fatalf("list after the rewind: %v", err)
	}
	if len(fresh) != 3 {
		t.Fatalf("rewound backlog = %+v, want the three events of the new boot", fresh)
	}
	for i, ev := range fresh {
		if ev.Seq != int64(i+1) {
			t.Fatalf("event %d of the new boot has seq %d, want %d", i, ev.Seq, i+1)
		}
		if ev.BootID != restarted.BootID() {
			t.Fatalf("event %d carries boot id %q, want %q", i, ev.BootID, restarted.BootID())
		}
		if !protocol.ShouldResetEventCursor(old.BootID(), ev.BootID) {
			t.Fatalf("boot change %q -> %q is not reported as a reset", old.BootID(), ev.BootID)
		}
	}
}

// TestGatewayEventsCarryBootIDEverywhere proves the boot id reaches a client on
// every surface: the HTTP backlog, the websocket stream, the health probe and
// the ping handshake.
func TestGatewayEventsCarryBootIDEverywhere(t *testing.T) {
	src := NewMemoryEventSource()
	seedEvents(t, src)
	srv, err := NewServer(ServerConfig{Events: src})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	if srv.EventBootID() != src.BootID() {
		t.Fatalf("EventBootID() = %q, want %q", srv.EventBootID(), src.BootID())
	}
	lastSeq, err := srv.EventLastSeq(context.Background())
	if err != nil || lastSeq != 3 {
		t.Fatalf("EventLastSeq() = %d, %v, want 3", lastSeq, err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/events?last_seq=0")
	if err != nil {
		t.Fatalf("get events: %v", err)
	}
	defer resp.Body.Close()
	var httpEvents []GatewayEvent
	if err := json.NewDecoder(resp.Body).Decode(&httpEvents); err != nil {
		t.Fatalf("decode http events: %v", err)
	}
	if len(httpEvents) != 3 {
		t.Fatalf("http backlog = %+v, want 3 events", httpEvents)
	}
	for _, ev := range httpEvents {
		if ev.BootID != src.BootID() {
			t.Fatalf("http event %d carries boot id %q, want %q", ev.Seq, ev.BootID, src.BootID())
		}
	}

	healthResp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatalf("get healthz: %v", err)
	}
	defer healthResp.Body.Close()
	var health pingResult
	if err := json.NewDecoder(healthResp.Body).Decode(&health); err != nil {
		t.Fatalf("decode healthz: %v", err)
	}
	if !health.OK || health.BootID != src.BootID() {
		t.Fatalf("healthz = %+v, want ok with boot id %q", health, src.BootID())
	}

	_, env := postRPC(t, ts.URL+"/rpc", "gateway.ping", map[string]any{}, nil)
	if env.Error != nil {
		t.Fatalf("ping: %+v", env.Error)
	}
	var ping pingResult
	if err := json.Unmarshal(env.Result, &ping); err != nil {
		t.Fatalf("decode ping: %v", err)
	}
	if !ping.OK || ping.BootID != src.BootID() {
		t.Fatalf("ping = %+v, want ok with boot id %q", ping, src.BootID())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?last_seq=2"
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.CloseNow()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("ws read: %v", err)
	}
	var streamed GatewayEvent
	if err := json.Unmarshal(data, &streamed); err != nil {
		t.Fatalf("decode ws event: %v", err)
	}
	if streamed.Seq != 3 || streamed.BootID != src.BootID() {
		t.Fatalf("ws event = %+v, want seq 3 with boot id %q", streamed, src.BootID())
	}
}

// TestGatewayMethodReceivesTrustedIdentity proves a method handler learns who
// called it from the transport alone: the local socket is the operator, a paired
// device is its device identity, and an unauthenticated call never reaches a
// handler at all.
func TestGatewayMethodReceivesTrustedIdentity(t *testing.T) {
	pm := NewPairingManager()
	srv, err := NewServer(ServerConfig{Events: NewMemoryEventSource(), Pairing: pm, RequireAuth: true})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	local, err := NewServer(ServerConfig{Events: NewMemoryEventSource(), Pairing: pm})
	if err != nil {
		t.Fatalf("new local server: %v", err)
	}

	var mu sync.Mutex
	seen := map[string]Identity{}
	record := func(ctx context.Context, _ json.RawMessage) (any, error) {
		identity, ok := IdentityFromContext(ctx)
		if !ok {
			return map[string]any{"trusted": false}, nil
		}
		mu.Lock()
		seen[identity.Actor()] = identity
		mu.Unlock()
		return map[string]any{
			"kind":    identity.Kind(),
			"actor":   identity.Actor(),
			"device":  identity.DeviceID(),
			"trusted": identity.Trusted(),
		}, nil
	}
	if err := srv.RegisterMethod("test.whoami", record); err != nil {
		t.Fatalf("register remote method: %v", err)
	}
	if err := local.RegisterMethod("test.whoami", record); err != nil {
		t.Fatalf("register local method: %v", err)
	}

	remoteTS := httptest.NewServer(srv.Handler())
	defer remoteTS.Close()
	localTS := httptest.NewServer(local.Handler())
	defer localTS.Close()

	// The trusted local transport is the local operator.
	status, env := postRPC(t, localTS.URL+"/rpc", "test.whoami", map[string]any{}, nil)
	if status != http.StatusOK || env.Error != nil {
		t.Fatalf("local call: status=%d env=%+v", status, env)
	}
	if !strings.Contains(string(env.Result), "\"actor\":\"local\"") {
		t.Fatalf("local identity result = %s, want actor local", env.Result)
	}

	// A paired device authenticates with its bearer token and nothing else.
	code, _, err := pm.CreatePairingCode("phone")
	if err != nil {
		t.Fatalf("create code: %v", err)
	}
	_, exchanged := postRPC(t, remoteTS.URL+"/rpc", "pairing.exchange", map[string]any{"code": code, "deviceName": "phone"}, nil)
	if exchanged.Error != nil {
		t.Fatalf("exchange: %+v", exchanged.Error)
	}
	var token struct {
		Token    string `json:"token"`
		DeviceID string `json:"deviceId"`
	}
	if err := json.Unmarshal(exchanged.Result, &token); err != nil {
		t.Fatalf("decode exchange: %v", err)
	}

	status, env = postRPC(t, remoteTS.URL+"/rpc", "test.whoami", map[string]any{}, map[string]string{"Authorization": "Bearer " + token.Token})
	if status != http.StatusOK || env.Error != nil {
		t.Fatalf("authenticated call: status=%d env=%+v", status, env)
	}
	var who struct {
		Kind   string `json:"kind"`
		Actor  string `json:"actor"`
		Device string `json:"device"`
	}
	if err := json.Unmarshal(env.Result, &who); err != nil {
		t.Fatalf("decode whoami: %v", err)
	}
	if who.Kind != IdentityKindDevice || who.Device != token.DeviceID || who.Actor != "device:"+token.DeviceID {
		t.Fatalf("device identity = %+v, want device kind with id %q", who, token.DeviceID)
	}

	// A request the gateway cannot authenticate never reaches the handler.
	status, env = postRPC(t, remoteTS.URL+"/rpc", "test.whoami", map[string]any{}, nil)
	if status != http.StatusUnauthorized || env.Error == nil || env.Error.Code != -32001 {
		t.Fatalf("unauthenticated call: status=%d env=%+v", status, env)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 {
		t.Fatalf("handlers saw %d identities, want the local operator and one device: %+v", len(seen), seen)
	}
}

// TestIdentityContextHelpers covers the identity plumbing a method handler uses
// to find its trusted caller.
func TestIdentityContextHelpers(t *testing.T) {
	if _, ok := IdentityFromContext(context.Background()); ok {
		t.Fatal("a bare context reported an identity")
	}
	// A zero identity is not trusted, so an empty value can never pass for a
	// caller.
	if (Identity{}).Trusted() {
		t.Fatal("the zero identity reported itself as trusted")
	}
	ctx := WithIdentity(context.Background(), DeviceIdentity("dev-1", "phone"))
	identity, ok := IdentityFromContext(ctx)
	if !ok || identity.Kind() != IdentityKindDevice || identity.DeviceName() != "phone" {
		t.Fatalf("identity from context = %+v, ok=%v", identity, ok)
	}
	actor, ok := ActorFromContext(ctx)
	if !ok || actor != "device:dev-1" {
		t.Fatalf("actor from context = %q, ok=%v", actor, ok)
	}
	local := WithIdentity(context.Background(), LocalIdentity())
	if actor, ok := ActorFromContext(local); !ok || actor != "local" {
		t.Fatalf("local actor = %q, ok=%v", actor, ok)
	}
	// A device identity without an id still names a device, never the operator.
	if got := DeviceIdentity("", "phone").Actor(); got != IdentityKindDevice {
		t.Fatalf("anonymous device actor = %q, want %q", got, IdentityKindDevice)
	}
}
