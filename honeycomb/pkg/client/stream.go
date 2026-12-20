package client

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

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
func pumpEvents(ctx context.Context, out chan<- Event, src wsSource, resume, observe *atomic.Int64, guard *cursorGuard, policy ReconnectPolicy) {
	attempt := 0
	for {
		if ctx.Err() != nil {
			return
		}
		if err := readStream(ctx, out, src, resume, observe, guard); err != nil && ctx.Err() != nil {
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
func readStream(ctx context.Context, out chan<- Event, src wsSource, resume, observe *atomic.Int64, guard *cursorGuard) error {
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
		if guard != nil {
			// A new boot id means the daemon restarted: its sequence numbers
			// start at 1 again, so the cursor of the previous boot is rewound
			// before the sequence check instead of skipping the new events.
			if reset, ok := guard.observe(ev.BootID); ok {
				rewind(resume, observe)
				guard.notify(reset)
			}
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
