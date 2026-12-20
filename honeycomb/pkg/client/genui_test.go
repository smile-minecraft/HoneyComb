package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// genuiTestContext bounds one GenUI call of the suite.
func genuiTestContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// genuiHost stands in for the honeycombd GenUI surface: it answers the three
// GenUI RPCs and records what the client sent, so the client's GenUI methods can
// be checked on every transport.
type genuiHost struct {
	mu       sync.Mutex
	snapshot protocol.GenUISnapshot
	ack      protocol.UIActionAck
	asked    []protocol.GenUISnapshotRequest
	events   []protocol.UIActionEvent
	actors   []string
	closed   []string
	service  *gateway.Server
}

// newGenUIHost builds a gateway serving the GenUI surface of one fake host.
func newGenUIHost(t *testing.T) *genuiHost {
	t.Helper()
	host := &genuiHost{
		snapshot: protocol.GenUISnapshot{
			BootID:  "boot_host",
			LastSeq: 7,
			Artifacts: []protocol.UIArtifact{{
				ID:        "art-1",
				SessionID: "sess-1",
			}},
		},
		ack: protocol.UIActionAck{
			RequestID:       "req-1",
			Status:          protocol.UIActionAckDelivered,
			Message:         "delivered",
			UpdatedRevision: 2,
		},
	}
	server, err := gateway.NewServer(gateway.ServerConfig{Events: gateway.NewMemoryEventSource()})
	if err != nil {
		t.Fatalf("gateway.NewServer() error = %v", err)
	}
	host.service = server
	for name, handler := range map[string]gateway.RPCHandlerFunc{
		MethodGenUISnapshot:       host.snapshotHandler,
		MethodGenUIDispatchAction: host.dispatchHandler,
		MethodGenUICloseSurface:   host.closeHandler,
	} {
		if err := server.RegisterMethod(name, handler); err != nil {
			t.Fatalf("RegisterMethod(%s) error = %v", name, err)
		}
	}
	return host
}

// snapshotHandler answers genui.snapshot.
func (h *genuiHost) snapshotHandler(_ context.Context, params json.RawMessage) (any, error) {
	var req protocol.GenUISnapshotRequest
	if len(params) > 0 {
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &gateway.RPCError{Code: CodeInvalidParams, Message: err.Error()}
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asked = append(h.asked, req)
	return h.snapshot, nil
}

// dispatchHandler answers genui.dispatchAction and records the actor the
// gateway authenticated, which is the only actor a host may act on.
func (h *genuiHost) dispatchHandler(ctx context.Context, params json.RawMessage) (any, error) {
	var event protocol.UIActionEvent
	if len(params) > 0 {
		if err := json.Unmarshal(params, &event); err != nil {
			return nil, &gateway.RPCError{Code: CodeInvalidParams, Message: err.Error()}
		}
	}
	actor, _ := gateway.ActorFromContext(ctx)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, event)
	h.actors = append(h.actors, actor)
	return h.ack, nil
}

// closeHandler answers genui.closeSurface.
func (h *genuiHost) closeHandler(_ context.Context, params json.RawMessage) (any, error) {
	var req protocol.GenUICloseSurfaceRequest
	if len(params) > 0 {
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &gateway.RPCError{Code: CodeInvalidParams, Message: err.Error()}
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = append(h.closed, req.ArtifactID)
	return protocol.GenUICloseSurfaceResult{Closed: true}, nil
}

// calls reports what the host saw.
func (h *genuiHost) calls() ([]protocol.GenUISnapshotRequest, []protocol.UIActionEvent, []string, []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]protocol.GenUISnapshotRequest(nil), h.asked...),
		append([]protocol.UIActionEvent(nil), h.events...),
		append([]string(nil), h.actors...),
		append([]string(nil), h.closed...)
}

// testGenUIEvent is one valid action the client dispatches.
func testGenUIEvent() protocol.UIActionEvent {
	return protocol.UIActionEvent{
		RequestID:       "req-1",
		ArtifactID:      "art-1",
		ArtifactVersion: 1,
		NodeID:          "node-approve",
		ActionID:        "approve",
		Target:          protocol.UIActionTargetApprovalDecision,
		Values:          map[string]string{"decision": "approve"},
		Actor:           "claimed-by-the-caller",
		Timestamp:       testTime,
	}
}

// exerciseGenUIClient runs the three GenUI calls of the SDK against one
// transport and checks what the host received.
func exerciseGenUIClient(t *testing.T, host *genuiHost, rpc GenUIRPC) {
	t.Helper()
	ctx := genuiTestContext(t)

	snapshot, err := rpc.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{SessionID: "sess-1"})
	if err != nil {
		t.Fatalf("GenUISnapshot() error = %v", err)
	}
	if snapshot.BootID != "boot_host" || snapshot.LastSeq != 7 {
		t.Fatalf("snapshot = %+v, want the host boot id and last seq", snapshot)
	}
	if len(snapshot.Artifacts) != 1 || snapshot.Artifacts[0].ID != "art-1" {
		t.Fatalf("snapshot artifacts = %+v, want art-1", snapshot.Artifacts)
	}

	ack, err := rpc.DispatchGenUIAction(ctx, testGenUIEvent())
	if err != nil {
		t.Fatalf("DispatchGenUIAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDelivered || ack.RequestID != "req-1" {
		t.Fatalf("ack = %+v, want the delivered ack of req-1", ack)
	}

	result, err := rpc.CloseGenUISurface(ctx, "art-1")
	if err != nil {
		t.Fatalf("CloseGenUISurface() error = %v", err)
	}
	if !result.Closed {
		t.Fatalf("CloseGenUISurface() = %+v, want the surface closed", result)
	}

	asked, events, actors, closed := host.calls()
	if len(asked) != 1 || asked[0].SessionID != "sess-1" {
		t.Fatalf("snapshot requests = %+v, want the session filter", asked)
	}
	if len(events) != 1 || events[0].Target != protocol.UIActionTargetApprovalDecision {
		t.Fatalf("dispatched events = %+v, want one approval decision", events)
	}
	if events[0].RequestID != "req-1" || events[0].Values["decision"] != "approve" {
		t.Fatalf("dispatched event = %+v, want the values the caller sent", events[0])
	}
	// The host acts on the authenticated connection identity, never on the actor
	// the event claims for itself.
	if len(actors) != 1 || actors[0] == "" || actors[0] == "claimed-by-the-caller" {
		t.Fatalf("actors = %v, want the authenticated connection identity", actors)
	}
	if len(closed) != 1 || closed[0] != "art-1" {
		t.Fatalf("closed surfaces = %v, want art-1", closed)
	}
}

// GenUIRPC is the GenUI surface of every client transport.
type GenUIRPC interface {
	GenUISnapshot(ctx context.Context, req protocol.GenUISnapshotRequest) (protocol.GenUISnapshot, error)
	DispatchGenUIAction(ctx context.Context, event protocol.UIActionEvent) (protocol.UIActionAck, error)
	CloseGenUISurface(ctx context.Context, artifactID string) (protocol.GenUICloseSurfaceResult, error)
}

func TestGenUIClientCallsOverInProcess(t *testing.T) {
	host := newGenUIHost(t)
	client, err := NewInProcessClient(InProcessConfig{
		Server: host.service,
		Events: gateway.NewMemoryEventSource(),
	})
	if err != nil {
		t.Fatalf("NewInProcessClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	exerciseGenUIClient(t, host, client)
}

func TestGenUIClientCallsOverLocalTransport(t *testing.T) {
	host := newGenUIHost(t)
	server := httptest.NewServer(host.service.Handler())
	t.Cleanup(server.Close)
	client, err := NewLocalClient(LocalConfig{
		Address: strings.TrimPrefix(server.URL, "http://"),
		Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	exerciseGenUIClient(t, host, client)
}

func TestGenUIClientCallsOverRemoteTransport(t *testing.T) {
	host := newGenUIHost(t)
	guard := &tokenGuard{token: "device-token", next: host.service.Handler()}
	server := httptest.NewServer(guard)
	t.Cleanup(server.Close)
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
	exerciseGenUIClient(t, host, client)
}

func TestCloseGenUISurfaceRefusesAnEmptyArtifactID(t *testing.T) {
	host := newGenUIHost(t)
	client, err := NewInProcessClient(InProcessConfig{
		Server: host.service,
		Events: gateway.NewMemoryEventSource(),
	})
	if err != nil {
		t.Fatalf("NewInProcessClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if _, err := client.CloseGenUISurface(genuiTestContext(t), "  "); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("CloseGenUISurface() with an empty id = %v, want ErrInvalidConfig", err)
	}
	if _, _, _, closed := host.calls(); len(closed) != 0 {
		t.Fatalf("closed surfaces = %v, want the call refused before it left the client", closed)
	}
}

// scriptedEventSource is an event log a test controls event by event, which is
// what lets one client see the events of two daemon boots in one process.
type scriptedEventSource struct {
	mu     sync.Mutex
	events []gateway.GatewayEvent
	subs   map[chan gateway.GatewayEvent]struct{}
}

// newScriptedEventSource builds an empty scripted log.
func newScriptedEventSource() *scriptedEventSource {
	return &scriptedEventSource{subs: make(map[chan gateway.GatewayEvent]struct{})}
}

// Append stores one event and broadcasts it to the live subscribers.
func (s *scriptedEventSource) Append(ev gateway.GatewayEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
	for sub := range s.subs {
		select {
		case sub <- ev:
		default:
		}
	}
}

// ListAfter implements gateway.EventSource.
func (s *scriptedEventSource) ListAfter(ctx context.Context, afterSeq int64) ([]gateway.GatewayEvent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]gateway.GatewayEvent, 0, len(s.events))
	for _, ev := range s.events {
		if ev.Seq > afterSeq {
			out = append(out, ev)
		}
	}
	return out, nil
}

// Subscribe implements gateway.EventSource. The subscriber receives every event
// appended from now on, whatever its sequence number, which is how a restarted
// boot reaches a client that still holds the cursor of the previous one.
func (s *scriptedEventSource) Subscribe(ctx context.Context, _ int64) (<-chan gateway.GatewayEvent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ch := make(chan gateway.GatewayEvent, 16)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	go func() {
		<-ctx.Done()
		s.mu.Lock()
		delete(s.subs, ch)
		s.mu.Unlock()
	}()
	return ch, nil
}

// bootEvent is one GenUI event of the named boot.
func bootEvent(bootID string, seq int64) gateway.GatewayEvent {
	return gateway.GatewayEvent{
		Seq:       seq,
		BootID:    bootID,
		Type:      string(protocol.GenUIEventArtifactUpserted),
		Payload:   json.RawMessage(`{"artifactId":"art-1"}`),
		Timestamp: testTime,
	}
}

// TestInProcessClientRewindsTheCursorWhenTheBootChanges proves the cursor of a
// finished daemon boot is never compared with the sequence numbers of the next
// one: the client rewinds, reports the reset and re-reads the new boot.
func TestInProcessClientRewindsTheCursorWhenTheBootChanges(t *testing.T) {
	host := newGenUIHost(t)
	source := newScriptedEventSource()
	source.Append(bootEvent("boot_a", 1))
	source.Append(bootEvent("boot_a", 2))

	client, err := NewInProcessClient(InProcessConfig{Server: host.service, Events: source})
	if err != nil {
		t.Fatalf("NewInProcessClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	resets := make(chan CursorReset, 4)
	client.SetCursorResetHandler(func(reset CursorReset) { resets <- reset })

	ctx := genuiTestContext(t)
	first, err := client.ListEvents(ctx, 0)
	if err != nil {
		t.Fatalf("ListEvents() error = %v", err)
	}
	requireEventSeqs(t, first, 1, 2)
	if client.BootID() != "boot_a" {
		t.Fatalf("BootID() = %q, want boot_a", client.BootID())
	}
	if client.LastSeq() != 2 {
		t.Fatalf("LastSeq() = %d, want 2", client.LastSeq())
	}
	select {
	case reset := <-resets:
		t.Fatalf("the first boot reported a reset: %+v", reset)
	default:
	}

	// A restarted daemon starts its sequence numbers at 1 again under a new boot
	// id. A cursor of 2 must not swallow those events.
	source.Append(bootEvent("boot_b", 1))
	source.Append(bootEvent("boot_b", 2))
	second, err := client.ListEvents(ctx, 0)
	if err != nil {
		t.Fatalf("ListEvents() after the restart error = %v", err)
	}
	if len(second) != 4 {
		t.Fatalf("events after the restart = %d, want the 4 the source holds", len(second))
	}
	if second[2].BootID != "boot_b" || second[2].Seq != 1 {
		t.Fatalf("events[2] = %+v, want the first event of boot_b", second[2])
	}
	select {
	case reset := <-resets:
		if reset.PreviousBootID != "boot_a" || reset.BootID != "boot_b" {
			t.Fatalf("reset = %+v, want the move from boot_a to boot_b", reset)
		}
	default:
		t.Fatal("the boot change was not reported to the caller")
	}
	if client.BootID() != "boot_b" {
		t.Fatalf("BootID() = %q, want boot_b", client.BootID())
	}
	if client.LastSeq() != 2 {
		t.Fatalf("LastSeq() = %d, want the cursor to restart at the new boot", client.LastSeq())
	}
}

// TestInProcessClientStreamsTheNewBootAfterACursorReset checks the same rewind
// on the live stream, where the events of the new boot are below the cursor of
// the old one.
func TestInProcessClientStreamsTheNewBootAfterACursorReset(t *testing.T) {
	host := newGenUIHost(t)
	source := newScriptedEventSource()
	for seq := int64(1); seq <= 3; seq++ {
		source.Append(bootEvent("boot_a", seq))
	}
	client, err := NewInProcessClient(InProcessConfig{Server: host.service, Events: source})
	if err != nil {
		t.Fatalf("NewInProcessClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	resets := make(chan CursorReset, 4)
	client.SetCursorResetHandler(func(reset CursorReset) { resets <- reset })

	ctx := genuiTestContext(t)
	if _, err := client.ListEvents(ctx, 0); err != nil {
		t.Fatalf("ListEvents() error = %v", err)
	}
	if client.LastSeq() != 3 {
		t.Fatalf("LastSeq() = %d, want 3", client.LastSeq())
	}
	stream, err := client.Subscribe(ctx, client.LastSeq())
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	source.Append(bootEvent("boot_b", 1))
	source.Append(bootEvent("boot_b", 2))

	want := []struct {
		seq    int64
		bootID string
	}{{1, "boot_b"}, {2, "boot_b"}}
	for _, w := range want {
		ev := waitEvent(t, stream)
		if ev.Seq != w.seq || ev.BootID != w.bootID {
			t.Fatalf("streamed event = (seq %d, boot %q), want (seq %d, boot %q)", ev.Seq, ev.BootID, w.seq, w.bootID)
		}
	}
	select {
	case reset := <-resets:
		if reset.PreviousBootID != "boot_a" || reset.BootID != "boot_b" {
			t.Fatalf("reset = %+v, want the move from boot_a to boot_b", reset)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the boot change was not reported to the caller")
	}
}

// TestCursorGuardFollowsTheProtocolBootRule pins the guard against the protocol
// rule it exists to apply.
func TestCursorGuardFollowsTheProtocolBootRule(t *testing.T) {
	var guard cursorGuard
	if _, ok := guard.observe(""); ok {
		t.Fatal("an event without a boot id reported a reset")
	}
	if guard.BootID() != "" {
		t.Fatalf("BootID() = %q, want an empty cursor boot", guard.BootID())
	}
	if _, ok := guard.observe("boot_a"); ok {
		t.Fatal("the first known boot reported a reset")
	}
	if reset, ok := guard.observe("boot_a"); ok {
		t.Fatalf("the same boot reported a reset: %+v", reset)
	}
	reset, ok := guard.observe("boot_b")
	if !ok {
		t.Fatal("a different boot id reported no reset")
	}
	if !protocol.ShouldResetEventCursor("boot_a", "boot_b") {
		t.Fatal("the protocol rule disagrees with the guard")
	}
	if reset.PreviousBootID != "boot_a" || reset.BootID != "boot_b" {
		t.Fatalf("reset = %+v, want the move from boot_a to boot_b", reset)
	}
	if guard.BootID() != "boot_b" {
		t.Fatalf("BootID() = %q, want boot_b", guard.BootID())
	}
}

// bootStreamServer serves one daemon of the event stream tests: the websocket
// stream of the boot it is in, and the liveness probe that names that boot. A test
// drives a restart through it, either by handing the events of the new boot to the
// live connection, or by dropping the connection so the client reconnects holding
// the cursor of the boot that is gone.
type bootStreamServer struct {
	mu        sync.Mutex
	boot      string
	events    []Event
	conn      *websocket.Conn
	lastSeqs  []string
	probes    int
	pingFails bool
}

// failPings makes the liveness probe fail, which is what a client has to
// survive across a restart: the boot check then has to come from the events of
// the stream itself.
func (s *bootStreamServer) failPings() {
	s.mu.Lock()
	s.pingFails = true
	s.mu.Unlock()
}

// servePing answers the liveness probe with the boot the server is in.
func (s *bootStreamServer) servePing(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	boot := s.boot
	s.probes++
	fails := s.pingFails
	s.mu.Unlock()
	if fails {
		http.Error(w, "the daemon is restarting", http.StatusServiceUnavailable)
		return
	}
	var request struct {
		ID json.RawMessage `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if len(request.ID) == 0 {
		request.ID = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": JSONRPCVersion,
		"id":      request.ID,
		"result":  map[string]any{"ok": true, "bootId": boot},
	})
}

// ServeHTTP streams the events of the current boot whose sequence number follows
// last_seq and then keeps the connection open.
func (s *bootStreamServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/rpc":
		s.servePing(w, r)
		return
	case "/ws":
	default:
		http.NotFound(w, r)
		return
	}
	raw := r.URL.Query().Get("last_seq")
	lastSeq, err := strconv.ParseInt(raw, 10, 64)
	if raw == "" {
		lastSeq, err = 0, nil
	}
	if err != nil {
		http.Error(w, "bad last_seq", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.lastSeqs = append(s.lastSeqs, raw)
	events := append([]Event(nil), s.events...)
	s.mu.Unlock()
	if len(events) > 0 && lastSeq > events[len(events)-1].Seq {
		// The gateway rewinds a cursor that points past the newest event of the
		// boot it now serves: the cursor belongs to another boot and would
		// otherwise silence the stream for good.
		lastSeq = 0
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.conn == conn {
			s.conn = nil
		}
		s.mu.Unlock()
		conn.CloseNow()
	}()
	if err := writeBootEvents(r.Context(), conn, events, lastSeq); err != nil {
		return
	}
	<-r.Context().Done()
	return
}

// writeBootEvents writes the events of one boot whose sequence number is above
// lastSeq.
func writeBootEvents(ctx context.Context, conn *websocket.Conn, events []Event, lastSeq int64) error {
	for _, ev := range events {
		if ev.Seq <= lastSeq {
			continue
		}
		data, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
			return err
		}
	}
	return nil
}

// handOverBoot moves the server to another boot and streams the events of that boot
// on the live connection as well: the daemon restarted behind an open stream, so
// its first events arrive under the boot id the cursor does not belong to.
func (s *bootStreamServer) handOverBoot(boot string, events []Event) error {
	s.mu.Lock()
	s.boot = boot
	s.events = append([]Event(nil), events...)
	conn := s.conn
	s.mu.Unlock()
	if conn == nil {
		return nil
	}
	return writeBootEvents(context.Background(), conn, events, 0)
}

// restart moves the server to another boot: the events of the new boot replace the
// old ones and the live connection is closed, so the client reconnects holding the
// cursor of the boot that is gone and asks the resumed stream for it.
func (s *bootStreamServer) restart(boot string, events []Event) {
	s.mu.Lock()
	s.boot = boot
	s.events = append([]Event(nil), events...)
	conn := s.conn
	s.conn = nil
	s.mu.Unlock()
	if conn != nil {
		// The old boot is gone: the connection is dropped, not closed politely,
		// so the restart does not wait for a handshake the client may never answer.
		conn.CloseNow()
	}
}

// seen reports what the server observed: the last_seq of every connection it
// accepted and how many liveness probes it answered.
func (s *bootStreamServer) seen() ([]string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.lastSeqs...), s.probes
}

// bootEvents builds one boot's worth of events, one per sequence number.
func bootEvents(bootID string, first, last int64) []Event {
	events := make([]Event, 0, last-first+1)
	for seq := first; seq <= last; seq++ {
		events = append(events, Event{Seq: seq, BootID: bootID, Type: "genui.artifact.upserted", Timestamp: testTime})
	}
	return events
}

// TestRemoteClientReportsTheBootChangeOfALiveStream drives the remote transport
// through a daemon restart behind a live connection: the events of the new boot
// arrive under its new boot id, the client drops that connection, and it dials
// again from last_seq=0 so the new boot replays from its first event.
func TestRemoteClientReportsTheBootChangeOfALiveStream(t *testing.T) {
	fake := &bootStreamServer{boot: "boot_a", events: bootEvents("boot_a", 1, 2)}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	client, err := NewRemoteClient(RemoteConfig{
		BaseURL:               server.URL,
		Token:                 "device-token",
		AllowInsecureLoopback: true,
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	resets := make(chan CursorReset, 4)
	client.SetCursorResetHandler(func(reset CursorReset) { resets <- reset })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := client.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	for _, seq := range []int64{1, 2} {
		ev := waitEvent(t, stream)
		if ev.Seq != seq || ev.BootID != "boot_a" {
			t.Fatalf("streamed event = (seq %d, boot %q), want (seq %d, boot boot_a)", ev.Seq, ev.BootID, seq)
		}
	}

	// The daemon comes back as boot_b and its first events reach the connection
	// that still carries the cursor of boot_a.
	if err := fake.handOverBoot("boot_b", bootEvents("boot_b", 1, 2)); err != nil {
		t.Fatalf("handOverBoot() error = %v", err)
	}
	for _, seq := range []int64{1, 2} {
		ev := waitEvent(t, stream)
		if ev.Seq != seq || ev.BootID != "boot_b" {
			t.Fatalf("streamed event = (seq %d, boot %q), want (seq %d, boot boot_b)", ev.Seq, ev.BootID, seq)
		}
	}
	select {
	case reset := <-resets:
		if reset.PreviousBootID != "boot_a" || reset.BootID != "boot_b" {
			t.Fatalf("reset = %+v, want the move from boot_a to boot_b", reset)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the boot change was not reported to the caller")
	}
	if client.LastSeq() != 2 {
		t.Fatalf("LastSeq() = %d, want the cursor to restart at the new boot", client.LastSeq())
	}
	if client.BootID() != "boot_b" {
		t.Fatalf("BootID() = %q, want boot_b", client.BootID())
	}
	seqs, _ := fake.seen()
	if len(seqs) != 2 || seqs[0] != "0" || seqs[1] != "0" {
		t.Fatalf("last_seq values = %v, want the dial and the redial both resumed from 0", seqs)
	}
}

// TestRemoteClientRedialsTheNewBootFromZero pins the one case a live connection
// cannot carry: the client holds the cursor 100 of boot_a while the daemon
// restarts into boot_b, which has published only 5 events. Resuming that cursor
// would skip all five, so the client asks which boot the stream belongs to,
// rewinds, and reconnects from last_seq=0 to receive 1..5.
func TestRemoteClientRedialsTheNewBootFromZero(t *testing.T) {
	fake := &bootStreamServer{boot: "boot_a", events: bootEvents("boot_a", 100, 100)}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	client, err := NewRemoteClient(RemoteConfig{
		BaseURL:               server.URL,
		Token:                 "device-token",
		AllowInsecureLoopback: true,
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	resets := make(chan CursorReset, 4)
	client.SetCursorResetHandler(func(reset CursorReset) { resets <- reset })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := client.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	ev := waitEvent(t, stream)
	if ev.Seq != 100 || ev.BootID != "boot_a" {
		t.Fatalf("streamed event = (seq %d, boot %q), want (seq 100, boot boot_a)", ev.Seq, ev.BootID)
	}
	if client.LastSeq() != 100 {
		t.Fatalf("LastSeq() = %d, want 100", client.LastSeq())
	}

	// The daemon restarts: boot_b has published five events and the connection of
	// boot_a is gone.
	fake.restart("boot_b", bootEvents("boot_b", 1, 5))

	for _, seq := range []int64{1, 2, 3, 4, 5} {
		ev := waitEvent(t, stream)
		if ev.Seq != seq || ev.BootID != "boot_b" {
			t.Fatalf("streamed event = (seq %d, boot %q), want (seq %d, boot boot_b)", ev.Seq, ev.BootID, seq)
		}
	}
	select {
	case reset := <-resets:
		if reset.PreviousBootID != "boot_a" || reset.BootID != "boot_b" {
			t.Fatalf("reset = %+v, want the move from boot_a to boot_b", reset)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the boot change was not reported to the caller")
	}
	if client.LastSeq() != 5 {
		t.Fatalf("LastSeq() = %d, want the cursor of the new boot at 5", client.LastSeq())
	}
	if client.BootID() != "boot_b" {
		t.Fatalf("BootID() = %q, want boot_b", client.BootID())
	}
	seqs, probes := fake.seen()
	if len(seqs) != 2 || seqs[0] != "0" || seqs[1] != "0" {
		t.Fatalf("last_seq values = %v, want the cursor of the old boot to be rewound before the dial", seqs)
	}
	if probes != 1 {
		t.Fatalf("liveness probes = %d, want one probe that named the new boot", probes)
	}
}

// TestRemoteClientDetectsTheNewBootWhenThePingFails pins the restart the
// liveness probe cannot catch: the probe fails, so the client dials the new boot
// carrying the cursor of the old one (100). The gateway rewinds a cursor past the
// newest event of its boot, the five events of boot_b reach that connection, and
// the client detects the boot change from the events themselves, rewinds and
// redials from zero - so no event of the new boot is lost even though the probe
// never answered.
func TestRemoteClientDetectsTheNewBootWhenThePingFails(t *testing.T) {
	fake := &bootStreamServer{boot: "boot_a", events: bootEvents("boot_a", 100, 100)}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	client, err := NewRemoteClient(RemoteConfig{
		BaseURL:               server.URL,
		Token:                 "test-token",
		AllowInsecureLoopback: true,
	})
	if err != nil {
		t.Fatalf("NewRemoteClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	resets := make(chan CursorReset, 4)
	client.SetCursorResetHandler(func(reset CursorReset) { resets <- reset })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := client.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	ev := waitEvent(t, stream)
	if ev.Seq != 100 || ev.BootID != "boot_a" {
		t.Fatalf("streamed event = (seq %d, boot %q), want (seq 100, boot boot_a)", ev.Seq, ev.BootID)
	}

	// The daemon restarts into boot_b with five events while the liveness probe
	// is down, so the client cannot learn the new boot before it dials.
	fake.failPings()
	fake.restart("boot_b", bootEvents("boot_b", 1, 5))

	for _, seq := range []int64{1, 2, 3, 4, 5} {
		ev := waitEvent(t, stream)
		if ev.Seq != seq || ev.BootID != "boot_b" {
			t.Fatalf("streamed event = (seq %d, boot %q), want (seq %d, boot boot_b)", ev.Seq, ev.BootID, seq)
		}
	}
	select {
	case reset := <-resets:
		if reset.PreviousBootID != "boot_a" || reset.BootID != "boot_b" {
			t.Fatalf("reset = %+v, want the move from boot_a to boot_b", reset)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the boot change was not reported to the caller")
	}
	if client.LastSeq() != 5 {
		t.Fatalf("LastSeq() = %d, want the cursor of the new boot at 5", client.LastSeq())
	}
	if client.BootID() != "boot_b" {
		t.Fatalf("BootID() = %q, want boot_b", client.BootID())
	}
	seqs, probes := fake.seen()
	if probes != 1 {
		t.Fatalf("liveness probes = %d, want the one probe that failed", probes)
	}
	// The first dial resumed from 0, the failed probe left the second dial with
	// the stale cursor 100, and the event-carried boot change rewound the third
	// dial to 0.
	if len(seqs) != 3 || seqs[0] != "0" || seqs[1] != "100" || seqs[2] != "0" {
		t.Fatalf("last_seq values = %v, want [0 100 0]", seqs)
	}
}

// TestLocalClientReadsTheBootIDOfAStream checks the local transport parses the
// boot id out of the streamed envelope as well.
func TestLocalClientReadsTheBootIDOfAStream(t *testing.T) {
	fake := &bootStreamServer{boot: "boot_local", events: bootEvents("boot_local", 1, 2)}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	client, err := NewLocalClient(LocalConfig{
		Address: strings.TrimPrefix(server.URL, "http://"),
		Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := client.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	for _, want := range []int64{1, 2} {
		ev := waitEvent(t, stream)
		if ev.Seq != want || ev.BootID != "boot_local" {
			t.Fatalf("streamed event = (seq %d, boot %q), want (seq %d, boot_local)", ev.Seq, ev.BootID, want)
		}
	}
	if client.BootID() != "boot_local" {
		t.Fatalf("BootID() = %q, want boot_local", client.BootID())
	}
	if got, want := client.LastSeq(), int64(2); got != want {
		t.Fatalf("LastSeq() = %d, want %d", got, want)
	}
}

// TestEventDecodesBootID pins the wire name the daemonlink expects.
func TestEventDecodesBootID(t *testing.T) {
	raw := `{"seq":4,"bootId":"boot_7","type":"genui.artifact.upserted","timestamp":"2025-03-04T09:30:00Z"}`
	var ev Event
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if ev.BootID != "boot_7" || ev.Seq != 4 {
		t.Fatalf("event = %+v, want the boot id of the envelope", ev)
	}
	encoded, err := json.Marshal(Event{Seq: 1, BootID: "boot_7", Type: "work.updated"})
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	if !strings.Contains(string(encoded), `"bootId":"boot_7"`) {
		t.Fatalf("encoded event = %s, want a bootId field", encoded)
	}
}
