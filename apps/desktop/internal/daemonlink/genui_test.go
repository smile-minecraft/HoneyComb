package daemonlink_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// fakeGateway is a minimal honeycombd stand-in: it answers /rpc from a canned
// result table and plays a scripted event list on the first /ws connection.
type fakeGateway struct {
	server *httptest.Server

	mu       sync.Mutex
	calls    []string
	params   map[string]json.RawMessage
	results  map[string]any
	failures map[string]string

	connected int
	script    []map[string]any
}

func newFakeGateway(t *testing.T, script []map[string]any) *fakeGateway {
	t.Helper()
	gateway := &fakeGateway{
		params:   map[string]json.RawMessage{},
		results:  map[string]any{},
		failures: map[string]string{},
		script:   script,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/rpc", gateway.handleRPC)
	mux.HandleFunc("/ws", gateway.handleWS)
	gateway.server = httptest.NewServer(mux)
	t.Cleanup(gateway.server.Close)
	return gateway
}

func (g *fakeGateway) link(t *testing.T) *daemonlink.Link {
	t.Helper()
	address := strings.TrimPrefix(g.server.URL, "http://")
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatalf("split fake gateway address: %v", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatalf("parse fake gateway port %q: %v", portText, err)
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: host, Port: port}, 5*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = link.Close() })
	return link
}

func (g *fakeGateway) handleRPC(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	g.mu.Lock()
	g.calls = append(g.calls, request.Method)
	g.params[request.Method] = request.Params
	result, found := g.results[request.Method]
	message, failed := g.failures[request.Method]
	g.mu.Unlock()
	if failed {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0", "id": request.ID,
			"error": map[string]any{"code": -32000, "message": message},
		})
		return
	}
	if !found {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0", "id": request.ID,
			"error": map[string]any{"code": -32601, "message": "method not found"},
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0", "id": request.ID, "result": result,
	})
}

func (g *fakeGateway) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	g.mu.Lock()
	g.connected++
	first := g.connected == 1
	g.mu.Unlock()
	if !first {
		// Later connections stay idle: the first script already described the
		// whole stream this test needs.
		<-r.Context().Done()
		return
	}
	ctx := r.Context()
	for _, event := range g.script {
		if err := conn.Write(ctx, websocket.MessageText, mustEncode(event)); err != nil {
			return
		}
	}
	<-ctx.Done()
}

func mustEncode(value any) []byte {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data
}

// collect reads count events from stream, failing the test when they never
// arrive.
func collect(t *testing.T, stream <-chan daemonlink.Event, count int) []daemonlink.Event {
	t.Helper()
	out := make([]daemonlink.Event, 0, count)
	deadline := time.After(5 * time.Second)
	for len(out) < count {
		select {
		case event, ok := <-stream:
			if !ok {
				t.Fatalf("stream closed after %d of %d events", len(out), count)
			}
			out = append(out, event)
		case <-deadline:
			t.Fatalf("timed out after %d of %d events", len(out), count)
		}
	}
	return out
}

func eventOf(seq int64, bootID string, kind string) map[string]any {
	event := map[string]any{
		"seq":       seq,
		"type":      kind,
		"payload":   map[string]any{"artifactId": "art_1"},
		"timestamp": time.Unix(1700000000+seq, 0).UTC().Format(time.RFC3339),
	}
	if bootID != "" {
		event["bootId"] = bootID
	}
	return event
}

// TestSubscribeStreamResumesAfterTheGivenSequence covers the ordinary case: one
// daemon boot, a caller resuming from a known sequence, no cursor reset.
func TestSubscribeStreamResumesAfterTheGivenSequence(t *testing.T) {
	gateway := newFakeGateway(t, []map[string]any{
		eventOf(1, "boot-a", "genui.artifact.upserted"),
		eventOf(2, "boot-a", "genui.artifact.patched"),
		eventOf(3, "boot-a", "genui.action.resolved"),
	})
	link := gateway.link(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	resets := make(chan daemonlink.EventCursorReset, 4)
	stream := link.SubscribeStream(ctx, daemonlink.StreamOptions{
		AfterSeq:      1,
		OnCursorReset: func(reset daemonlink.EventCursorReset) { resets <- reset },
	})
	events := collect(t, stream, 2)
	if events[0].Seq != 2 || events[1].Seq != 3 {
		t.Fatalf("sequences = %d,%d, want 2,3", events[0].Seq, events[1].Seq)
	}
	if events[0].BootID != "boot-a" || events[0].Type != "genui.artifact.patched" {
		t.Fatalf("event[0] = %+v, want the boot-a patched event", events[0])
	}
	if len(resets) != 0 {
		t.Fatalf("a single boot must not report a cursor reset (got %d)", len(resets))
	}
}

// TestSubscribeStreamRewindsOnBootChange covers a daemon restart: the boot id
// changes, the cursor is rewound to zero and the new boot's first events are
// delivered instead of being skipped as stale sequence numbers.
func TestSubscribeStreamRewindsOnBootChange(t *testing.T) {
	gateway := newFakeGateway(t, []map[string]any{
		eventOf(1, "boot-a", "genui.artifact.upserted"),
		eventOf(2, "boot-a", "genui.artifact.upserted"),
		eventOf(1, "boot-b", "genui.artifact.upserted"),
		eventOf(2, "boot-b", "genui.artifact.closed"),
	})
	link := gateway.link(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	resets := make(chan daemonlink.EventCursorReset, 4)
	stream := link.SubscribeStream(ctx, daemonlink.StreamOptions{
		OnCursorReset: func(reset daemonlink.EventCursorReset) { resets <- reset },
	})
	events := collect(t, stream, 4)
	if events[0].Seq != 1 || events[1].Seq != 2 || events[2].Seq != 1 || events[3].Seq != 2 {
		t.Fatalf("sequences = %d,%d,%d,%d, want 1,2,1,2", events[0].Seq, events[1].Seq, events[2].Seq, events[3].Seq)
	}
	if events[2].BootID != "boot-b" || events[3].Type != "genui.artifact.closed" {
		t.Fatalf("events[2..3] = %+v, want the boot-b events", events[2:4])
	}
	select {
	case reset := <-resets:
		if reset.PreviousBootID != "boot-a" || reset.BootID != "boot-b" {
			t.Fatalf("reset = %+v, want boot-a -> boot-b", reset)
		}
	case <-time.After(time.Second):
		t.Fatalf("a boot change must report exactly one cursor reset")
	}
	if len(resets) != 0 {
		t.Fatalf("a boot change must report one reset (got %d more)", len(resets))
	}
}

// TestSubscribeStreamKeepsCursorForLegacyDaemon covers a daemon that predates
// the bootId field: the missing field decodes to an empty string, the cursor is
// never rewound and every new sequence is delivered.
func TestSubscribeStreamKeepsCursorForLegacyDaemon(t *testing.T) {
	gateway := newFakeGateway(t, []map[string]any{
		eventOf(1, "", "genui.artifact.upserted"),
		eventOf(2, "", "genui.artifact.patched"),
		eventOf(3, "", "genui.action.resolved"),
	})
	link := gateway.link(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	resets := make(chan daemonlink.EventCursorReset, 4)
	stream := link.SubscribeStream(ctx, daemonlink.StreamOptions{
		OnCursorReset: func(reset daemonlink.EventCursorReset) { resets <- reset },
	})
	events := collect(t, stream, 3)
	for i, event := range events {
		if event.Seq != int64(i+1) {
			t.Fatalf("events[%d].Seq = %d, want %d", i, event.Seq, i+1)
		}
		if event.BootID != "" {
			t.Fatalf("events[%d].BootID = %q, want the empty legacy value", i, event.BootID)
		}
	}
	if len(resets) != 0 {
		t.Fatalf("a daemon without bootId must not report a cursor reset (got %d)", len(resets))
	}
}

// TestLinkGenUIRPCsRoundTrip drives the three GenUI JSON-RPC methods against
// the fake gateway and checks the params the daemon receives.
func TestLinkGenUIRPCsRoundTrip(t *testing.T) {
	gateway := newFakeGateway(t, nil)
	gateway.results[protocol.GenUIMethodSnapshot] = map[string]any{"bootId": "boot-a", "lastSeq": 7}
	gateway.results[protocol.GenUIMethodDispatchAction] = map[string]any{
		"requestId": "req_1", "status": "delivered", "updatedRevision": 3,
	}
	gateway.results[protocol.GenUIMethodCloseSurface] = map[string]any{"closed": true}
	link := gateway.link(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	snapshot, err := link.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{SessionID: "sess_1"})
	if err != nil {
		t.Fatalf("genui.snapshot: %v", err)
	}
	if snapshot.BootID != "boot-a" || snapshot.LastSeq != 7 {
		t.Fatalf("snapshot = %+v, want boot-a at seq 7", snapshot)
	}
	event := protocol.UIActionEvent{
		RequestID: "req_1", ArtifactID: "art_1", ArtifactVersion: 2,
		NodeID: "n_approve", ActionID: "act_approve",
		Target: protocol.UIActionTargetApprovalDecision,
		Values: map[string]string{"decision": "approved"},
		Actor:  "workbee", Timestamp: time.Unix(1700000000, 0).UTC(),
	}
	ack, err := link.DispatchGenUIAction(ctx, event)
	if err != nil {
		t.Fatalf("genui.dispatchAction: %v", err)
	}
	if ack.RequestID != "req_1" || ack.Status != protocol.UIActionAckDelivered || ack.UpdatedRevision != 3 {
		t.Fatalf("ack = %+v, want the delivered ack for req_1", ack)
	}
	closed, err := link.CloseGenUISurface(ctx, " art_1 ")
	if err != nil {
		t.Fatalf("genui.closeSurface: %v", err)
	}
	if !closed.Closed {
		t.Fatalf("closeSurface = %+v, want closed", closed)
	}

	gateway.mu.Lock()
	defer gateway.mu.Unlock()
	if len(gateway.calls) != 3 {
		t.Fatalf("rpc calls = %v, want one call per GenUI method", gateway.calls)
	}
	for i, method := range []string{protocol.GenUIMethodSnapshot, protocol.GenUIMethodDispatchAction, protocol.GenUIMethodCloseSurface} {
		if gateway.calls[i] != method {
			t.Fatalf("calls[%d] = %q, want %q", i, gateway.calls[i], method)
		}
	}
	var snapshotParams protocol.GenUISnapshotRequest
	if err := json.Unmarshal(gateway.params[protocol.GenUIMethodSnapshot], &snapshotParams); err != nil {
		t.Fatalf("decode snapshot params: %v", err)
	}
	if snapshotParams.SessionID != "sess_1" {
		t.Fatalf("snapshot params = %+v, want the session filter", snapshotParams)
	}
	var actionParams protocol.UIActionEvent
	if err := json.Unmarshal(gateway.params[protocol.GenUIMethodDispatchAction], &actionParams); err != nil {
		t.Fatalf("decode action params: %v", err)
	}
	if actionParams.RequestID != "req_1" || actionParams.Values["decision"] != "approved" {
		t.Fatalf("action params = %+v, want the sent event", actionParams)
	}
	var closeParams protocol.GenUICloseSurfaceRequest
	if err := json.Unmarshal(gateway.params[protocol.GenUIMethodCloseSurface], &closeParams); err != nil {
		t.Fatalf("decode close params: %v", err)
	}
	if closeParams.ArtifactID != "art_1" {
		t.Fatalf("close params = %+v, want the trimmed artifact id", closeParams)
	}
}

// TestLinkGenUIRPCsRejectInvalidInput keeps malformed calls off the wire.
func TestLinkGenUIRPCsRejectInvalidInput(t *testing.T) {
	gateway := newFakeGateway(t, nil)
	link := gateway.link(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := link.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{ProjectID: "<script>"}); err == nil {
		t.Fatalf("genui.snapshot with an unsafe project id must be rejected")
	}
	if _, err := link.DispatchGenUIAction(ctx, protocol.UIActionEvent{}); err == nil {
		t.Fatalf("genui.dispatchAction without an event payload must be rejected")
	}
	if _, err := link.CloseGenUISurface(ctx, "  "); err == nil {
		t.Fatalf("genui.closeSurface without an artifact id must be rejected")
	}
	gateway.mu.Lock()
	defer gateway.mu.Unlock()
	if len(gateway.calls) != 0 {
		t.Fatalf("invalid calls reached the daemon: %v", gateway.calls)
	}
}
