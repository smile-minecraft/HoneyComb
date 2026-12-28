package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// A browser cannot set a request header on a WebSocket, and a device token in a
// URL query would end up in the browser history, in the access log and in the
// Referer of every later request. A browser stream therefore asks for a
// handshake instead of presenting a header: it dials /ws?auth=frame, the gateway
// accepts the upgrade but stays silent, and the very first message of the
// connection has to carry the device token as a JSON authentication frame.
// Until that frame was accepted the connection is subscribed to nothing and no
// event is written to it.
const (
	// frameAuthParam is the query parameter that asks the gateway for the
	// first-frame handshake. It carries no credential of its own.
	frameAuthParam = "auth"
	// frameAuthValue is the value of frameAuthParam that asks for it.
	frameAuthValue = "frame"
	// frameAuthType names the handshake frame in both directions.
	frameAuthType = "auth"
	// frameAuthMaxBytes bounds the first frame of one connection. A device
	// token is far shorter than this, and a connection that has not
	// authenticated yet must not be able to make the gateway read more.
	frameAuthMaxBytes = 4 << 10
)

// frameAuthTimeout bounds how long a connection that asked for the handshake
// may take to send its first frame. It is a variable so a test can hold the
// bound short instead of waiting the real one out.
var frameAuthTimeout = 5 * time.Second

// Close codes of a stream that asked for the first-frame handshake. They are
// application codes of the 4000-4999 range, which is what lets a browser client
// tell a refused credential from a connection that merely dropped.
const (
	// frameAuthRefusedCode ends a connection whose first frame carried no valid
	// device token, arrived malformed or was not an authentication frame.
	frameAuthRefusedCode = websocket.StatusCode(4401)
	// frameAuthTimeoutCode ends a connection that sent no first frame in time.
	frameAuthTimeoutCode = websocket.StatusCode(4408)
)

// Reasons of those closes. They name no token and no device, so a peer learns
// nothing from them that it did not already know.
const (
	frameAuthRefusedReason = "authentication refused"
	frameAuthTimeoutReason = "authentication timeout"
)

// wsAuthFrame is the first message of a connection that asked for the
// first-frame handshake. The token travels in the frame body and nowhere else.
type wsAuthFrame struct {
	Type  string `json:"type"`
	Token string `json:"token"`
}

// wsAuthAck is the answer to a first frame the gateway accepted. The stream
// carries no event before it.
type wsAuthAck struct {
	Type string `json:"type"`
	OK   bool   `json:"ok"`
}

// The outcomes of a first-frame handshake that did not succeed.
var (
	// errFrameAuthRefused reports a first frame that carried no valid device
	// token: a malformed frame, another frame type, an unknown token or one
	// whose device was revoked.
	errFrameAuthRefused = errors.New("gateway: the stream's first frame carried no valid device token")
	// errFrameAuthTimeout reports a stream that sent no first frame in time.
	errFrameAuthTimeout = errors.New("gateway: the stream's first frame did not arrive in time")
	// errFrameAuthGone reports a stream that ended before its first frame.
	errFrameAuthGone = errors.New("gateway: the stream ended before its first frame")
)

// wantsFrameAuth reports whether the request asked for the first-frame
// handshake instead of presenting its token in a header.
func wantsFrameAuth(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	return r.URL.Query().Get(frameAuthParam) == frameAuthValue
}

// authenticateFrame reads the first message of an accepted stream and reports
// the device its token belongs to. The read is bounded in size and in time, so
// a connection that never authenticates cannot hold the gateway open or make it
// read without end. Every failure reports the same refusal: which part of the
// frame was wrong is not something an unauthenticated peer needs to know.
func (s *Server) authenticateFrame(ctx context.Context, conn *websocket.Conn) (Identity, error) {
	conn.SetReadLimit(frameAuthMaxBytes)
	// The websocket library closes a connection itself when the context of a
	// read ends, which would leave the peer no close code to read. The bound is
	// therefore a timer that ends the stream with the timeout code, so a client
	// that never sends its first frame still learns why it was dropped.
	var timedOut atomic.Bool
	timeout := time.AfterFunc(frameAuthTimeout, func() {
		timedOut.Store(true)
		_ = conn.Close(frameAuthTimeoutCode, frameAuthTimeoutReason)
	})
	defer timeout.Stop()
	typ, data, err := conn.Read(ctx)
	if err != nil {
		if timedOut.Load() {
			return Identity{}, errFrameAuthTimeout
		}
		return Identity{}, fmt.Errorf("%w: %v", errFrameAuthGone, err)
	}
	if typ != websocket.MessageText {
		return Identity{}, errFrameAuthRefused
	}
	var frame wsAuthFrame
	if err := json.Unmarshal(data, &frame); err != nil {
		return Identity{}, errFrameAuthRefused
	}
	if frame.Type != frameAuthType {
		return Identity{}, errFrameAuthRefused
	}
	token := strings.TrimSpace(frame.Token)
	if token == "" {
		return Identity{}, errFrameAuthRefused
	}
	device, err := s.pairing.Authenticate(token)
	if err != nil {
		return Identity{}, errFrameAuthRefused
	}
	return DeviceIdentity(device.ID, device.Name), nil
}

// ackFrameAuth tells a browser client that its first frame was accepted, which
// is what lets it start reading the stream. It goes out before the connection
// is subscribed, so no event of the stream can arrive ahead of it.
func ackFrameAuth(ctx context.Context, conn *websocket.Conn) error {
	raw, err := json.Marshal(wsAuthAck{Type: frameAuthType, OK: true})
	if err != nil {
		return err
	}
	writeCtx, cancel := context.WithTimeout(ctx, frameAuthTimeout)
	defer cancel()
	return conn.Write(writeCtx, websocket.MessageText, raw)
}

// closeFrameAuth ends a stream whose first-frame handshake did not succeed. A
// connection that is already gone is left alone: there is no peer left to tell
// and nothing to clean up.
func closeFrameAuth(conn *websocket.Conn, err error) {
	switch {
	case errors.Is(err, errFrameAuthTimeout):
		_ = conn.Close(frameAuthTimeoutCode, frameAuthTimeoutReason)
	case errors.Is(err, errFrameAuthRefused):
		_ = conn.Close(frameAuthRefusedCode, frameAuthRefusedReason)
	default:
		conn.CloseNow()
	}
}

// deviceStillPaired reports whether a device that authenticated a moment ago is
// still paired. A revocation recorded between the handshake and the tracking of
// the stream did not see this stream, so it ends here instead of streaming to a
// device that was revoked while its first frame was being read.
func (s *Server) deviceStillPaired(deviceID string) bool {
	if s.pairing == nil || deviceID == "" {
		return false
	}
	for _, device := range s.pairing.ListDevices() {
		if device.ID == deviceID {
			return !device.Revoked
		}
	}
	return false
}
