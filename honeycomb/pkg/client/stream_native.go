//go:build !js

package client

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"github.com/coder/websocket"
)

// dial opens one event stream connection that resumes after lastSeq. A refused
// handshake is reported as ErrUnauthorized, so a caller can tell a credential
// the daemon no longer accepts from a connection that merely failed and may
// work on the next attempt.
//
// A native client authenticates the connection with the Authorization header of
// the dial, which is the header the gateway demands from every device that does
// not ask for the browser handshake.
func (s wsSource) dial(ctx context.Context, lastSeq int64) (*websocket.Conn, error) {
	opts := &websocket.DialOptions{HTTPClient: s.httpClient, HTTPHeader: s.header}
	conn, resp, err := websocket.Dial(ctx, s.url+"?last_seq="+strconv.FormatInt(lastSeq, 10), opts)
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return nil, fmt.Errorf("%w: the daemon refused the event stream (status %d)", ErrUnauthorized, resp.StatusCode)
		}
		return nil, err
	}
	return conn, nil
}

// dialPTY opens the stream of one terminal. It authenticates the same way the
// event stream does, with the Authorization header of the dial, and it refuses
// nothing on its own: the daemon answers 404 for a terminal it does not serve
// this device, which is reported as an ordinary refusal.
func (s wsSource) dialPTY(ctx context.Context, id string) (*websocket.Conn, error) {
	target, err := ptyStreamURL(s.url, id)
	if err != nil {
		return nil, err
	}
	opts := &websocket.DialOptions{HTTPClient: s.httpClient, HTTPHeader: s.header}
	conn, resp, err := websocket.Dial(ctx, target, opts)
	if err != nil {
		if resp != nil {
			switch resp.StatusCode {
			case http.StatusUnauthorized, http.StatusForbidden:
				return nil, fmt.Errorf("%w: the daemon refused the terminal stream (status %d)", ErrUnauthorized, resp.StatusCode)
			case http.StatusNotFound:
				return nil, fmt.Errorf("client: the daemon serves no terminal %q to this device (status 404)", id)
			}
		}
		return nil, err
	}
	return conn, nil
}
