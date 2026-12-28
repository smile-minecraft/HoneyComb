package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// frameAuthGateway is one authenticated gateway of a paired device, with an
// event log that already holds events.
type frameAuthGateway struct {
	pairing *PairingManager
	events  *MemoryEventSource
	server  *httptest.Server
	token   string
	device  Device
}

// newFrameAuthGateway builds the gateway and pairs one device with it.
func newFrameAuthGateway(t *testing.T) *frameAuthGateway {
	t.Helper()
	pm := NewPairingManager()
	src := NewMemoryEventSource()
	srv, err := NewServer(ServerConfig{Events: src, Pairing: pm, RequireAuth: true})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	code, _, err := pm.CreatePairingCode("phone")
	if err != nil {
		t.Fatalf("create pairing code: %v", err)
	}
	token, device, err := pm.Exchange(code, "phone")
	if err != nil {
		t.Fatalf("exchange pairing code: %v", err)
	}
	seedEvents(t, src)
	return &frameAuthGateway{pairing: pm, events: src, server: ts, token: token, device: device}
}

// streamURL reports the event stream address of the gateway.
func (g *frameAuthGateway) streamURL(query string) string {
	url := "ws" + strings.TrimPrefix(g.server.URL, "http") + "/ws"
	if query == "" {
		return url
	}
	return url + "?" + query
}

// frameAuthToken builds the first frame a browser client sends for one token.
func frameAuthToken(token string) string {
	raw, _ := json.Marshal(wsAuthFrame{Type: frameAuthType, Token: token})
	return string(raw)
}

// dialFrameAuth opens one stream that asked for the first-frame handshake and
// sends frame as its first message. An empty frame sends nothing at all.
func dialFrameAuth(t *testing.T, ctx context.Context, url, frame string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("dial %s: %v", url, err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	if frame != "" {
		if err := conn.Write(ctx, websocket.MessageText, []byte(frame)); err != nil {
			t.Fatalf("write the first frame: %v", err)
		}
	}
	return conn
}

// readFrameAuthAck reads the acknowledgement of a handshake that succeeded.
func readFrameAuthAck(t *testing.T, ctx context.Context, conn *websocket.Conn) {
	t.Helper()
	typ, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read the handshake acknowledgement: %v", err)
	}
	if typ != websocket.MessageText {
		t.Fatalf("handshake acknowledgement type = %v, want text", typ)
	}
	var ack wsAuthAck
	if err := json.Unmarshal(data, &ack); err != nil {
		t.Fatalf("decode the handshake acknowledgement %q: %v", data, err)
	}
	if ack.Type != frameAuthType || !ack.OK {
		t.Fatalf("handshake acknowledgement = %+v, want an ok auth frame", ack)
	}
}

// readEvent reads one event of the stream.
func readEvent(t *testing.T, ctx context.Context, conn *websocket.Conn) GatewayEvent {
	t.Helper()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read an event: %v", err)
	}
	var ev GatewayEvent
	if err := json.Unmarshal(data, &ev); err != nil {
		t.Fatalf("decode the event %q: %v", data, err)
	}
	return ev
}

// requireClosedWithCode asserts that a stream ended with the given close code
// and that the failure names no credential.
func requireClosedWithCode(t *testing.T, ctx context.Context, conn *websocket.Conn, code websocket.StatusCode, token string) {
	t.Helper()
	_, data, err := conn.Read(ctx)
	if err == nil {
		t.Fatalf("the stream delivered %q instead of closing", data)
	}
	if ctx.Err() != nil {
		t.Fatalf("the stream neither closed nor refused within the test timeout: %v", err)
	}
	if got := websocket.CloseStatus(err); got != code {
		t.Fatalf("close code = %d (%v), want %d", got, err, code)
	}
	if token != "" && strings.Contains(err.Error(), token) {
		t.Fatalf("the close reason %q carries the device token", err.Error())
	}
}

func TestFrameAuthStreamsEventsAfterAValidFirstFrame(t *testing.T) {
	g := newFrameAuthGateway(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn := dialFrameAuth(t, ctx, g.streamURL("auth=frame&last_seq=0"), frameAuthToken(g.token))
	readFrameAuthAck(t, ctx, conn)
	for seq := int64(1); seq <= 3; seq++ {
		ev := readEvent(t, ctx, conn)
		if ev.Seq != seq || ev.Type != "test.event" {
			t.Fatalf("event %d = %+v, want seq %d of test.event", seq, ev, seq)
		}
	}
	// Live events keep flowing on the same connection after the backlog.
	g.events.Append(GatewayEvent{Type: "test.live"})
	if ev := readEvent(t, ctx, conn); ev.Seq != 4 || ev.Type != "test.live" {
		t.Fatalf("live event = %+v, want seq 4 of test.live", ev)
	}
}

func TestFrameAuthResumesAfterLastSeq(t *testing.T) {
	g := newFrameAuthGateway(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn := dialFrameAuth(t, ctx, g.streamURL("auth=frame&last_seq=2"), frameAuthToken(g.token))
	readFrameAuthAck(t, ctx, conn)
	if ev := readEvent(t, ctx, conn); ev.Seq != 3 {
		t.Fatalf("first replayed seq = %d, want 3", ev.Seq)
	}
}

func TestFrameAuthRefusesACredentialItCannotAccept(t *testing.T) {
	cases := []struct {
		name  string
		frame func(g *frameAuthGateway) string
	}{
		{
			name:  "unknown token",
			frame: func(*frameAuthGateway) string { return frameAuthToken("not-a-device-token") },
		},
		{
			name:  "empty token",
			frame: func(*frameAuthGateway) string { return frameAuthToken("   ") },
		},
		{
			name:  "no token field",
			frame: func(*frameAuthGateway) string { return `{"type":"auth"}` },
		},
		{
			name: "another frame type",
			frame: func(g *frameAuthGateway) string {
				return `{"type":"event","token":"` + g.token + `"}`
			},
		},
		{
			name:  "malformed frame",
			frame: func(*frameAuthGateway) string { return "not json at all" },
		},
		{
			name:  "empty frame",
			frame: func(*frameAuthGateway) string { return "{}" },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := newFrameAuthGateway(t)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			conn := dialFrameAuth(t, ctx, g.streamURL("auth=frame"), tc.frame(g))
			// The stream never delivers an event, not even one of the backlog.
			requireClosedWithCode(t, ctx, conn, frameAuthRefusedCode, g.token)
		})
	}
}

func TestFrameAuthRefusesARevokedDevice(t *testing.T) {
	g := newFrameAuthGateway(t)
	if err := g.pairing.Revoke(g.device.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn := dialFrameAuth(t, ctx, g.streamURL("auth=frame"), frameAuthToken(g.token))
	requireClosedWithCode(t, ctx, conn, frameAuthRefusedCode, g.token)
}

func TestFrameAuthClosesAStreamThatNeverAuthenticates(t *testing.T) {
	restore := frameAuthTimeout
	frameAuthTimeout = 150 * time.Millisecond
	t.Cleanup(func() { frameAuthTimeout = restore })

	g := newFrameAuthGateway(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// The connection is accepted but stays silent: the backlog of the event log
	// is never written to a stream that has not authenticated yet.
	conn := dialFrameAuth(t, ctx, g.streamURL("auth=frame"), "")
	requireClosedWithCode(t, ctx, conn, frameAuthTimeoutCode, g.token)
}

func TestEventStreamStillRefusesARequestWithoutACredential(t *testing.T) {
	g := newFrameAuthGateway(t)
	// No Authorization header and no ?auth=frame: the gateway refuses the
	// request before it upgrades anything, exactly as it did before the browser
	// handshake existed.
	resp, err := http.Get(g.server.URL + "/ws")
	if err != nil {
		t.Fatalf("get /ws: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status of an unauthenticated /ws = %d, want 401", resp.StatusCode)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, handshake, err := websocket.Dial(ctx, g.streamURL("last_seq=0"), nil)
	if err == nil {
		t.Fatalf("an unauthenticated stream was accepted")
	}
	if handshake == nil || handshake.StatusCode != http.StatusUnauthorized {
		t.Fatalf("handshake response = %+v, want 401", handshake)
	}
}

func TestEventStreamKeepsTheHeaderHandshake(t *testing.T) {
	g := newFrameAuthGateway(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	header := http.Header{}
	header.Set("Authorization", "Bearer "+g.token)
	conn, _, err := websocket.Dial(ctx, g.streamURL("last_seq=0"), &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatalf("dial with a bearer header: %v", err)
	}
	defer conn.CloseNow()
	// A header connection is authenticated by its handshake and gets no
	// authentication frame ahead of its events.
	if ev := readEvent(t, ctx, conn); ev.Seq != 1 {
		t.Fatalf("first event of a header stream = %+v, want seq 1", ev)
	}
}

func TestFrameAuthFrameCarriesNoTokenInTheURL(t *testing.T) {
	g := newFrameAuthGateway(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// The URL of a browser stream names the handshake and nothing else, so a
	// token never reaches a log, a history entry or a Referer.
	url := g.streamURL("auth=frame")
	if strings.Contains(url, g.token) {
		t.Fatalf("the stream URL %q carries the device token", url)
	}
	conn := dialFrameAuth(t, ctx, url, frameAuthToken(g.token))
	readFrameAuthAck(t, ctx, conn)
}
