//go:build js && wasm

package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/coder/websocket"
)

// A browser WebSocket can set no request header, and a device token in a URL
// would end up in history, in logs and in the Referer of every later request.
// A browser stream therefore authenticates with the first frame it sends: it
// dials /ws?auth=frame, which asks the gateway to hold the connection open but
// silent until that frame carried a valid device token.
const (
	// authFrameParam is the query parameter that asks the gateway for the
	// first-frame handshake. It carries no credential of its own.
	authFrameParam = "auth"
	// authFrameValue is the value of authFrameParam a browser client sends.
	authFrameValue = "frame"
	// authFrameType names the first-frame handshake in both directions.
	authFrameType = "auth"
	// authFrameCloseCode is the close code the gateway ends a stream with when
	// its first frame carried no valid device token. It is an application code
	// in the 4000-4999 range, which is what lets a browser tell a refused
	// credential from a connection that merely dropped.
	authFrameCloseCode = websocket.StatusCode(4401)
	// authFrameTimeout bounds the handshake of one connection. The gateway
	// holds the same bound from its side.
	authFrameTimeout = 5 * time.Second
)

// authFrame is the first message of a browser stream. It is the only place the
// device token travels: never in a URL and never in a header a browser cannot
// set.
type authFrame struct {
	Type  string `json:"type"`
	Token string `json:"token"`
}

// authAck is the answer of the gateway to a valid first frame. The stream
// carries no event before it.
type authAck struct {
	Type string `json:"type"`
	OK   bool   `json:"ok"`
}

// dial opens one browser event stream connection that resumes after lastSeq and
// authenticates it with its first frame. A refused credential is reported as
// ErrUnauthorized, so the stream ends instead of retrying a token the gateway
// will refuse again.
func (s wsSource) dial(ctx context.Context, lastSeq int64) (*websocket.Conn, error) {
	if s.token == "" {
		return nil, fmt.Errorf("%w: the daemon refused the event stream (no device token)", ErrUnauthorized)
	}
	target := s.url + "?" + authFrameParam + "=" + authFrameValue +
		"&last_seq=" + strconv.FormatInt(lastSeq, 10)
	conn, _, err := websocket.Dial(ctx, target, nil)
	if err != nil {
		return nil, err
	}
	if err := s.authenticate(ctx, conn); err != nil {
		conn.CloseNow()
		return nil, err
	}
	return conn, nil
}

// dialPTY refuses to open a terminal stream. A browser WebSocket can set no
// request header, and the terminal stream authenticates with the Authorization
// header alone, so a browser has no way to reach it. The refusal is explicit
// instead of a connection the daemon would reject anyway.
func (s wsSource) dialPTY(ctx context.Context, id string) (*websocket.Conn, error) {
	return nil, fmt.Errorf("%w: a browser can not open the terminal stream of %q", ErrNotSupported, id)
}

// authenticate sends the first frame carrying the device token and waits for
// the gateway to confirm it. Nothing is read from the connection before that
// confirmation, so an event of the stream is never mistaken for the handshake.
func (s wsSource) authenticate(ctx context.Context, conn *websocket.Conn) error {
	frame, err := json.Marshal(authFrame{Type: authFrameType, Token: s.token})
	if err != nil {
		return fmt.Errorf("%w: encode the authentication frame: %v", ErrInvalidConfig, err)
	}
	handshakeCtx, cancel := context.WithTimeout(ctx, authFrameTimeout)
	defer cancel()
	if err := conn.Write(handshakeCtx, websocket.MessageText, frame); err != nil {
		return authHandshakeFailure(ctx, err)
	}
	conn.SetReadLimit(MaxResponseBytes)
	_, data, err := conn.Read(handshakeCtx)
	if err != nil {
		return authHandshakeFailure(ctx, err)
	}
	var ack authAck
	if err := json.Unmarshal(data, &ack); err != nil || ack.Type != authFrameType || !ack.OK {
		return fmt.Errorf("%w: the daemon refused the event stream", ErrUnauthorized)
	}
	return nil
}

// authHandshakeFailure turns a handshake that did not complete into the error
// the stream acts on: a credential the gateway refused is ErrUnauthorized,
// which ends the stream, while a connection that merely failed or ran out of
// time stays an ordinary transport error the stream retries.
func authHandshakeFailure(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if websocket.CloseStatus(err) == authFrameCloseCode {
		return fmt.Errorf("%w: the daemon refused the event stream", ErrUnauthorized)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("client: the daemon did not answer the authentication frame: %w", err)
	}
	return err
}
