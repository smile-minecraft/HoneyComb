package client

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// wsSource opens one websocket connection to the daemon event stream.
type wsSource struct {
	httpClient *http.Client
	url        string
	header     http.Header
}

// dial opens one event stream connection that resumes after lastSeq.
func (s wsSource) dial(ctx context.Context, lastSeq int64) (*websocket.Conn, error) {
	opts := &websocket.DialOptions{HTTPClient: s.httpClient, HTTPHeader: s.header}
	conn, _, err := websocket.Dial(ctx, s.url+"?last_seq="+strconv.FormatInt(lastSeq, 10), opts)
	if err != nil {
		return nil, err
	}
	return conn, nil
}

// pumpEvents streams events from src until ctx is cancelled. resume is the
// per-subscription cursor: it starts at the afterSeq the caller asked for and is
// raised to every delivered sequence number, so a reconnect carries the highest
// delivered sequence as last_seq and the daemon replays exactly what was missed.
// observe, when set, receives every delivered sequence number so the client can
// report its monotonic LastSeq.
func pumpEvents(ctx context.Context, out chan<- Event, src wsSource, resume, observe *atomic.Int64, policy ReconnectPolicy) {
	attempt := 0
	for {
		if ctx.Err() != nil {
			return
		}
		if err := readStream(ctx, out, src, resume, observe); err != nil && ctx.Err() != nil {
			return
		}
		attempt++
		if policy.exhausted(attempt) {
			return
		}
		timer := time.NewTimer(policy.delay(attempt))
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return
		}
	}
}

// readStream reads one connection until it closes or ctx is done. It reports the
// transport error, or nil when the stream ended cleanly.
func readStream(ctx context.Context, out chan<- Event, src wsSource, resume, observe *atomic.Int64) error {
	conn, err := src.dial(ctx, resume.Load())
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()
	conn.SetReadLimit(maxResponseBytes)
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var ev Event
		if jerr := json.Unmarshal(data, &ev); jerr != nil {
			continue
		}
		if ev.Seq <= resume.Load() {
			continue
		}
		resume.Store(ev.Seq)
		if observe != nil {
			advanceSeq(observe, ev.Seq)
		}
		if !sendEvent(ctx, out, ev) {
			return nil
		}
	}
}

// advanceSeq raises a sequence cursor to seq and never lowers it, which is what
// keeps a client resume point monotonic across transports.
func advanceSeq(cursor *atomic.Int64, seq int64) {
	for {
		current := cursor.Load()
		if seq <= current {
			return
		}
		if cursor.CompareAndSwap(current, seq) {
			return
		}
	}
}
