package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// errStreamBootChanged reports a connection whose boot id changed under the
// cursor of another boot. The caller drops that connection and dials again with
// last_seq=0, so the events the new boot already published are replayed instead
// of being skipped as events of the previous cursor.
var errStreamBootChanged = errors.New("client: the daemon event stream changed boot")

// CursorReset reports that the daemon answered with a different boot id than the
// boot the client's event cursor belonged to. Sequence numbers restart at 1 on
// every boot, so the client rewound its cursor to zero and re-reads the new boot
// from the start instead of skipping events that reuse sequence numbers.
type CursorReset struct {
	// PreviousBootID is the boot the cursor belonged to before the restart.
	PreviousBootID string
	// BootID is the boot the events now belong to.
	BootID string
}

// cursorGuard follows the boot id of the events one client receives, and is what
// turns a daemon restart into a rewind instead of a silent gap in the stream.
type cursorGuard struct {
	mu      sync.Mutex
	bootID  string
	handler func(CursorReset)
}

// setHandler installs the callback told about every boot change. It replaces the
// previous callback; nil removes it.
func (g *cursorGuard) setHandler(fn func(CursorReset)) {
	g.mu.Lock()
	g.handler = fn
	g.mu.Unlock()
}

// BootID reports the boot id the client's cursor belongs to, or an empty string
// when the client has not seen one yet.
func (g *cursorGuard) BootID() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.bootID
}

// observe records the boot id of one event. It reports a reset only when the
// client already followed another boot: the first boot it sees has no cursor to
// rewind. protocol.ShouldResetEventCursor decides, so an unknown boot id on
// either side keeps the cursor.
func (g *cursorGuard) observe(bootID string) (CursorReset, bool) {
	if bootID == "" {
		return CursorReset{}, false
	}
	g.mu.Lock()
	previous := g.bootID
	if previous == bootID {
		g.mu.Unlock()
		return CursorReset{}, false
	}
	g.bootID = bootID
	g.mu.Unlock()
	if !protocol.ShouldResetEventCursor(previous, bootID) {
		return CursorReset{}, false
	}
	return CursorReset{PreviousBootID: previous, BootID: bootID}, true
}

// notify tells the installed handler about one reset.
func (g *cursorGuard) notify(reset CursorReset) {
	g.mu.Lock()
	handler := g.handler
	g.mu.Unlock()
	if handler != nil {
		handler(reset)
	}
}

// follow records the boot id the daemon reported before a connection is dialled.
// A cursor that belongs to another boot is rewound before the connection carries
// it, so the new boot replays from its first event instead of resuming at a
// sequence number the previous boot reached.
func (g *cursorGuard) follow(bootID string, resume, observe *atomic.Int64) {
	reset, ok := g.observe(bootID)
	if !ok {
		return
	}
	rewind(resume, observe)
	g.notify(reset)
}

// connectionGuard follows whether the event stream holds a connection and
// reports every change to the installed callback. A dial that keeps failing
// leaves the state disconnected, so a caller hears one loss and then the one
// reconnect, not every retry in between.
type connectionGuard struct {
	mu        sync.Mutex
	connected bool
	handler   func(bool)
}

// setHandler installs the callback told about connection changes. It replaces
// the previous callback; nil removes it.
func (g *connectionGuard) setHandler(fn func(bool)) {
	g.mu.Lock()
	g.handler = fn
	g.mu.Unlock()
}

// set records the current connection state and notifies the handler only when
// the state changed.
func (g *connectionGuard) set(connected bool) {
	g.mu.Lock()
	if g.connected == connected {
		g.mu.Unlock()
		return
	}
	g.connected = connected
	handler := g.handler
	g.mu.Unlock()
	if handler != nil {
		handler(connected)
	}
}

// rewind applies one reset to the cursors of a subscription and of the client:
// the resume cursor restarts at zero so the daemon replays the new boot, and the
// reported LastSeq drops back with it.
func rewind(resume, observe *atomic.Int64) {
	if resume != nil {
		resume.Store(0)
	}
	if observe != nil {
		observe.Store(0)
	}
}

// wsSource opens one websocket connection to the daemon event stream.
type wsSource struct {
	httpClient *http.Client
	url        string
	header     http.Header
	// bootID asks the daemon which boot its event sequence numbers belong to. It
	// is what lets a stream that is about to resume a cursor of the previous boot
	// notice the restart before the new boot's first events are skipped. Nil
	// leaves the decision to the events on the connection.
	bootID func(ctx context.Context) (string, error)
}

// probeBootID asks the daemon for its boot id. A probe that fails, or a source
// without one, reports an empty boot id: the dial then carries the cursor as it
// is and the events of the connection decide, which keeps a flaky ping from
// stalling the stream.
func (s wsSource) probeBootID(ctx context.Context) string {
	if s.bootID == nil {
		return ""
	}
	bootID, err := s.bootID(ctx)
	if err != nil {
		return ""
	}
	return bootID
}

// eventBootID reads the boot id out of the daemon liveness probe.
func eventBootID(ctx context.Context, call func(context.Context, string, any) (json.RawMessage, error)) (string, error) {
	raw, err := call(ctx, MethodPing, nil)
	if err != nil {
		return "", err
	}
	var ping struct {
		BootID string `json:"bootId"`
	}
	if err := decodeResult(raw, &ping); err != nil {
		return "", err
	}
	return ping.BootID, nil
}

// dial opens one event stream connection that resumes after lastSeq. A refused
// handshake is reported as ErrUnauthorized, so a caller can tell a credential
// the daemon no longer accepts from a connection that merely failed and may
// work on the next attempt.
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

// pumpEvents streams events from src until ctx is cancelled. resume is the
// per-subscription cursor: it starts at the afterSeq the caller asked for and is
// raised to every delivered sequence number, so a reconnect carries the highest
// delivered sequence as last_seq and the daemon replays exactly what was missed.
// observe, when set, receives every delivered sequence number so the client can
// report its monotonic LastSeq.
func pumpEvents(ctx context.Context, out chan<- Event, src wsSource, resume, observe *atomic.Int64, guard *cursorGuard, link *connectionGuard, wake <-chan struct{}, policy ReconnectPolicy) {
	attempt := 0
	for {
		if ctx.Err() != nil {
			return
		}
		received, err := readStream(ctx, out, src, resume, observe, guard, link)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, ErrUnauthorized) {
			// A refused credential is not a connection that failed: the same
			// token would be refused again, so the stream ends and the caller
			// learns from its next call that the phone has to pair again.
			return
		}
		if errors.Is(err, errStreamBootChanged) {
			// The connection carried the cursor of a boot that is gone: dial
			// again at once with the rewound cursor instead of waiting out the
			// backoff a failing connection earns.
			attempt = 0
			continue
		}
		if received {
			// The connection worked. What ended it is a new problem, not one more
			// failure of the last one.
			attempt = 0
		}
		attempt++
		if policy.exhausted(attempt) {
			return
		}
		timer := time.NewTimer(policy.delay(attempt))
		select {
		case <-timer.C:
		case <-wake:
			// A caller returning to the foreground does not have to wait out
			// the backoff of an outage that may already be over.
			timer.Stop()
			attempt = 0
		case <-ctx.Done():
			timer.Stop()
			return
		}
	}
}

// readStream reads one connection until it closes or ctx is done. It reports the
// transport error, errStreamBootChanged when the daemon answered with another
// boot than the cursor belongs to, or nil when the stream ended cleanly. received
// tells whether the connection delivered anything.
func readStream(ctx context.Context, out chan<- Event, src wsSource, resume, observe *atomic.Int64, guard *cursorGuard, link *connectionGuard) (received bool, err error) {
	if guard != nil && resume.Load() > 0 {
		// A cursor of a previous boot must not be handed to a restarted daemon:
		// its sequence numbers start at 1 again, so last_seq of the old boot
		// would skip every event the new boot has published so far. Asking for
		// the boot id first turns that gap into a replay from zero.
		if bootID := src.probeBootID(ctx); bootID != "" {
			guard.follow(bootID, resume, observe)
		}
	}
	conn, err := src.dial(ctx, resume.Load())
	if err != nil {
		return false, err
	}
	if link != nil {
		link.set(true)
		defer link.set(false)
	}
	// The connection is dropped, not closed politely: a graceful close waits for
	// the peer to answer the closing handshake, and a stream that is being
	// re-dialled from zero must not wait for a daemon that is already gone.
	defer conn.CloseNow()
	conn.SetReadLimit(MaxResponseBytes)
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return received, err
		}
		received = true
		var ev Event
		if jerr := json.Unmarshal(data, &ev); jerr != nil {
			continue
		}
		if guard != nil {
			// A new boot id means the daemon restarted: its sequence numbers
			// start at 1 again, so the connection is dropped and re-dialled with
			// last_seq=0. This event is not handed over here; the replay of the
			// new boot delivers it as its first event, together with whatever
			// else it published.
			if reset, ok := guard.observe(ev.BootID); ok {
				rewind(resume, observe)
				guard.notify(reset)
				return received, errStreamBootChanged
			}
		}
		if ev.Type == protocol.EventLogTruncatedType {
			// It carries the cursor it answers, which is not a repetition.
			if !sendEvent(ctx, out, ev) {
				return received, nil
			}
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
			return received, nil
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
