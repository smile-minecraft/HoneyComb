package daemonlink

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// DefaultTimeout bounds one RPC round trip.
const DefaultTimeout = 5 * time.Second

// maxResponseBytes bounds one RPC answer.
const maxResponseBytes = 16 << 20

// ErrUnavailable reports that honeycombd could not be reached.
var ErrUnavailable = errors.New("honeycombd does not answer")

// RPCError is a JSON-RPC error answer.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Error implements error. The daemon words its answers for people, so the
// message stands alone; the code is for the helpers below.
func (e *RPCError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("honeycombd refused the request (%d)", e.Code)
	}
	return e.Message
}

// IsMethodNotFound reports whether err is a method-not-found answer, which an
// older daemon gives for a read model it does not serve yet.
func IsMethodNotFound(err error) bool {
	var rpcErr *RPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == CodeMethodNotFound
}

// IsNotFound reports whether err is a not-found answer.
func IsNotFound(err error) bool {
	var rpcErr *RPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == CodeNotFound
}

// Link is one connection to a local honeycombd over its unix socket or a
// loopback address. It is safe for concurrent use.
type Link struct {
	endpoint app.Endpoint
	base     string
	http     *http.Client
	stream   *http.Client
	timeout  time.Duration
	nextID   atomic.Uint64

	// closing holds the terminals whose process the daemon is still being
	// told to end. closingDone is closed when the set becomes empty, so a
	// window that leaves waits for the closes it started.
	closeMu     sync.Mutex
	closing     map[*PTY]struct{}
	closingDone chan struct{}

	// cache tracks Snapshot sections invalidated by an active SubscribeStream
	// or local mutating RPCs so Load skips unchanged sections such as
	// paginated work.list.
	cache snapshotCache
}

// Dial builds a link to endpoint. It does not contact the daemon; Health does.
func Dial(endpoint app.Endpoint, timeout time.Duration) (*Link, error) {
	network, address, err := endpoint.Network()
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	dialer := &net.Dialer{Timeout: timeout}
	transport := &http.Transport{MaxIdleConns: 4, MaxIdleConnsPerHost: 4, IdleConnTimeout: 30 * time.Second}
	base := "http://honeycombd"
	if network == "unix" {
		socket := address
		transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socket)
		}
	} else {
		base = "http://" + address
	}
	// The timeout bounds dialing and each call that sets no deadline of its
	// own (see roundTrip). A call that brings its own deadline, such as a
	// removal that waits on what still runs in the account, is given the time
	// it asked for instead of being cut short here.
	return &Link{
		endpoint: endpoint,
		base:     base,
		http:     &http.Client{Transport: transport},
		stream:   &http.Client{Transport: transport},
		timeout:  timeout,
	}, nil
}

// Endpoint describes where the link points.
func (l *Link) Endpoint() string { return l.endpoint.String() }

// Address is where the link points, to dial it again.
func (l *Link) Address() app.Endpoint { return l.endpoint }

// Shutdown asks the daemon to end. It returns once the daemon said yes, not
// once it is gone.
func (l *Link) Shutdown(ctx context.Context) error {
	return l.Call(ctx, MethodSystemShutdown, nil, nil)
}

// Close releases idle connections.
func (l *Link) Close() error {
	l.http.CloseIdleConnections()
	return nil
}

// Call sends one JSON-RPC request and decodes its result into out, which may
// be nil to discard it.
func (l *Link) Call(ctx context.Context, method string, params any, out any) error {
	result, err := l.roundTrip(ctx, method, params)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if len(result) == 0 || string(result) == "null" {
		return fmt.Errorf("daemonlink: %s answered an empty result", method)
	}
	if err := json.Unmarshal(result, out); err != nil {
		return fmt.Errorf("daemonlink: decode %s result: %w", method, err)
	}
	return nil
}

// roundTrip sends one JSON-RPC request and returns the raw result, which is
// empty when the daemon answered null. Callers that tolerate a wrapped or
// absent result read it directly instead of going through Call.
func (l *Link) roundTrip(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, l.timeout)
		defer cancel()
	}
	request := map[string]any{"jsonrpc": "2.0", "id": l.nextID.Add(1), "method": method}
	if params != nil {
		request["params"] = params
	}
	body, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("daemonlink: encode %s: %w", method, err)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, l.base+"/rpc", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("daemonlink: build %s: %w", method, err)
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	response, err := l.http.Do(httpRequest)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("daemonlink: read %s: %w", method, err)
	}
	var decoded struct {
		Result json.RawMessage `json:"result"`
		Error  *RPCError       `json:"error"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return nil, fmt.Errorf("daemonlink: decode %s (HTTP %d): %w", method, response.StatusCode, err)
	}
	if decoded.Error != nil {
		return nil, decoded.Error
	}
	if mask := mutationMaskForMethod(method); mask != 0 {
		l.cache.invalidate(mask)
	}
	return decoded.Result, nil
}

// Health reports the daemon health summary.
func (l *Link) Health(ctx context.Context) (Health, error) {
	var health Health
	err := l.Call(ctx, MethodHealth, nil, &health)
	return health, err
}

// websocketDial opens a websocket on path through the link's transport.
func (l *Link) websocketDial(ctx context.Context, path string) (*websocket.Conn, error) {
	target := strings.Replace(l.base, "http://", "ws://", 1) + path
	conn, _, err := websocket.Dial(ctx, target, &websocket.DialOptions{HTTPClient: l.stream})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	conn.SetReadLimit(maxResponseBytes)
	return conn, nil
}

// Subscribe follows the gateway event stream from afterSeq. The stream
// reconnects with a growing back-off and resumes after the last delivered
// sequence, so no event is lost or repeated across a daemon restart. The
// channel closes when ctx ends.
func (l *Link) Subscribe(ctx context.Context, afterSeq int64) <-chan Event {
	return l.SubscribeStream(ctx, StreamOptions{AfterSeq: afterSeq})
}

// SubscribeStream follows the gateway event stream with a resumable cursor and
// reports daemon boot changes. The cursor keeps its last sequence across
// reconnects, and is rewound to zero whenever protocol.ShouldResetEventCursor
// reports that the emitting boot differs from the one the cursor was built
// against, so a restarted daemon never causes events to be skipped. A daemon
// that omits bootId (older builds) keeps the cursor unchanged.
//
// Before every (re)connect the stream aligns its cursor with the boot the
// daemon is running by asking for genui.snapshot, whose result carries the boot
// id and the last sequence the host emitted. That catches a restart which
// happened while the stream was down, before any event is read. A daemon that
// does not serve genui.snapshot answers method-not-found, and the stream falls
// back to learning about restarts from the bootId carried by events.
//
// A cursor older than the daemon's event log is answered with an event of type
// protocol.EventLogTruncatedType, which is passed on: events are missing, so
// the host reads its state again.
//
// OnCursorReset runs synchronously on the stream goroutine: the stream stops
// reading until it returns, so a host must hand the reset off instead of doing
// blocking work inside the callback.
func (l *Link) SubscribeStream(ctx context.Context, opts StreamOptions) <-chan Event {
	out := make(chan Event, 64)
	go func() {
		defer close(out)
		last := opts.AfterSeq
		bootID := ""
		backoff := 100 * time.Millisecond
		notify := func(reset EventCursorReset) {
			if opts.OnCursorReset != nil {
				opts.OnCursorReset(reset)
			}
		}
		told, connected := false, false
		tell := func(now bool) {
			if opts.OnConnected == nil || ctx.Err() != nil || (told && connected == now) {
				return
			}
			told, connected = true, now
			opts.OnConnected(now)
		}
		streamUp := false
		setStreamUp := func(up bool) {
			if streamUp == up {
				return
			}
			streamUp = up
			if up {
				l.cache.streamConnected()
			} else {
				l.cache.streamDisconnected()
			}
		}
		defer setStreamUp(false)
		for ctx.Err() == nil {
			l.alignCursor(ctx, &bootID, &last, notify)
			conn, err := l.websocketDial(ctx, "/ws?last_seq="+strconv.FormatInt(last, 10))
			if err == nil {
				backoff = 100 * time.Millisecond
				setStreamUp(true)
				tell(true)
				for {
					_, data, rerr := conn.Read(ctx)
					if rerr != nil {
						break
					}
					var ev Event
					if json.Unmarshal(data, &ev) != nil {
						continue
					}
					if protocol.ShouldResetEventCursor(bootID, ev.BootID) {
						reset := EventCursorReset{PreviousBootID: bootID, BootID: ev.BootID}
						bootID = ev.BootID
						last = 0
						l.cache.invalidate(SectionAll)
						notify(reset)
					} else if ev.BootID != "" {
						bootID = ev.BootID
					}
					switch {
					case ev.Type == protocol.EventLogTruncatedType:
						// The notice carries the cursor it answers, so it is
						// never newer than the last event.
					case ev.Seq <= last:
						continue
					default:
						last = ev.Seq
					}
					l.cache.invalidate(RefreshMaskForEvent(ev))
					select {
					case out <- ev:
					case <-ctx.Done():
						_ = conn.CloseNow()
						return
					}
				}
				_ = conn.CloseNow()
			}
			setStreamUp(false)
			tell(false)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 3*time.Second {
				backoff *= 2
			}
		}
	}()
	return out
}

// alignCursor syncs the stream cursor with the boot the daemon is running,
// before a socket is opened. The boot id genui.snapshot reports is the
// authority: a boot the cursor was not built against rewinds the cursor to zero
// and reports the reset, while the same boot leaves the cursor where the stream
// left it, because advancing it here would skip the events the host emitted
// while the stream was down. A cursor that reaches past the last sequence the
// host has emitted is clamped back to it, so the stream resumes instead of
// waiting for sequence numbers the current boot will never emit.
//
// A daemon that does not serve genui.snapshot (method not found) or answers
// anything unusable leaves the cursor untouched, which is exactly the previous
// behaviour: restarts are then noticed from the bootId carried by events.
func (l *Link) alignCursor(ctx context.Context, bootID *string, last *int64, notify func(EventCursorReset)) {
	probeCtx, cancel := context.WithTimeout(ctx, l.timeout)
	defer cancel()
	snapshot, err := l.GenUISnapshot(probeCtx, protocol.GenUISnapshotRequest{})
	if err != nil {
		return
	}
	if protocol.ShouldResetEventCursor(*bootID, snapshot.BootID) {
		l.cache.invalidate(SectionAll)
		notify(EventCursorReset{PreviousBootID: *bootID, BootID: snapshot.BootID})
		*bootID = snapshot.BootID
		*last = 0
		return
	}
	if snapshot.BootID != "" {
		*bootID = snapshot.BootID
	}
	if snapshot.LastSeq < *last {
		l.cache.invalidate(SectionAll)
		*last = snapshot.LastSeq
	}
}

// LastSeq reports the newest event sequence the daemon holds.
func (l *Link) LastSeq(ctx context.Context) (int64, error) {
	var events []Event
	if err := l.Call(ctx, MethodListEvents, map[string]int64{"lastSeq": 0}, &events); err != nil {
		return 0, err
	}
	var last int64
	for _, ev := range events {
		if ev.Seq > last {
			last = ev.Seq
		}
	}
	return last, nil
}

// PTY is one pseudo-terminal streamed over the gateway /pty/{id} socket:
// binary frames carry bytes both ways and text frames carry resize, title and
// exit control messages.
type PTY struct {
	id     string
	link   *Link
	conn   *websocket.Conn
	ctx    context.Context
	stop   context.CancelFunc
	once   sync.Once
	closed chan struct{}
}

// ptyCloseTimeout bounds how long closing a terminal waits for the daemon to
// end its process. A window closes terminals as it leaves, so a daemon that
// does not answer must not hold it.
const ptyCloseTimeout = 2 * time.Second

// PTYHandlers receive what the terminal streams back. They run on the PTY's
// read goroutine.
type PTYHandlers struct {
	Output func([]byte)
	Title  func(string)
	Exit   func(code int)
}

// StartPTY asks the daemon for a new pseudo-terminal and attaches to it.
func (l *Link) StartPTY(ctx context.Context, start PTYStart, handlers PTYHandlers) (*PTY, PTYSession, error) {
	var session PTYSession
	if err := l.Call(ctx, MethodPTYStart, start, &session); err != nil {
		return nil, session, err
	}
	pty, err := l.AttachPTY(session.ID, handlers)
	if err != nil {
		_ = l.Call(ctx, MethodPTYClose, map[string]string{"id": session.ID}, nil)
		return nil, session, err
	}
	return pty, session, nil
}

// AttachPTY attaches to an existing pseudo-terminal by id.
func (l *Link) AttachPTY(id string, handlers PTYHandlers) (*PTY, error) {
	ctx, cancel := context.WithCancel(context.Background())
	dialCtx, dialCancel := context.WithTimeout(ctx, l.timeout)
	defer dialCancel()
	conn, err := l.websocketDial(dialCtx, "/pty/"+url.PathEscape(id))
	if err != nil {
		cancel()
		return nil, err
	}
	p := &PTY{id: id, link: l, conn: conn, ctx: ctx, stop: cancel, closed: make(chan struct{})}
	go p.read(handlers)
	return p, nil
}

// ID reports the daemon's id of the terminal.
func (p *PTY) ID() string { return p.id }

// read pumps frames from the daemon into the handlers until the socket ends.
func (p *PTY) read(handlers PTYHandlers) {
	defer p.stop()
	for {
		typ, data, err := p.conn.Read(p.ctx)
		if err != nil {
			return
		}
		if typ == websocket.MessageBinary {
			if handlers.Output != nil {
				handlers.Output(data)
			}
			continue
		}
		var control struct {
			Type     string `json:"type"`
			Title    string `json:"title"`
			ExitCode int    `json:"exitCode"`
		}
		if json.Unmarshal(data, &control) != nil {
			continue
		}
		switch control.Type {
		case "title":
			if handlers.Title != nil {
				handlers.Title(control.Title)
			}
		case "exit":
			if handlers.Exit != nil {
				handlers.Exit(control.ExitCode)
			}
			return
		}
	}
}

// Write sends input bytes to the terminal.
func (p *PTY) Write(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(p.ctx, DefaultTimeout)
	defer cancel()
	return p.conn.Write(ctx, websocket.MessageBinary, data)
}

// Resize tells the terminal its new size in cells.
func (p *PTY) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 || cols > 1000 || rows > 1000 {
		return fmt.Errorf("daemonlink: terminal size %dx%d is out of range", cols, rows)
	}
	raw, _ := json.Marshal(map[string]any{"type": "resize", "cols": cols, "rows": rows})
	ctx, cancel := context.WithTimeout(p.ctx, DefaultTimeout)
	defer cancel()
	return p.conn.Write(ctx, websocket.MessageText, raw)
}

// WaitClosed waits until the daemon was told to end the terminal's process,
// or until ctx ends. It reports whether the close finished.
func (p *PTY) WaitClosed(ctx context.Context) bool {
	select {
	case <-p.closed:
		return true
	case <-ctx.Done():
		return false
	}
}

// beginPTYClose keeps one terminal among the closes the link waits for.
func (l *Link) beginPTYClose(p *PTY) {
	l.closeMu.Lock()
	if l.closing == nil {
		l.closing = map[*PTY]struct{}{}
	}
	if l.closingDone == nil {
		l.closingDone = make(chan struct{})
	}
	l.closing[p] = struct{}{}
	l.closeMu.Unlock()
}

// endPTYClose takes one finished close out and wakes waiters when the last
// one is done.
func (l *Link) endPTYClose(p *PTY) {
	l.closeMu.Lock()
	delete(l.closing, p)
	var done chan struct{}
	if len(l.closing) == 0 && l.closingDone != nil {
		done = l.closingDone
		l.closingDone = nil
	}
	l.closeMu.Unlock()
	if done != nil {
		close(done)
	}
}

// WaitPTYCloses waits until every terminal close this link started is done,
// or until ctx ends. It reports whether the closes finished.
func (l *Link) WaitPTYCloses(ctx context.Context) bool {
	for {
		l.closeMu.Lock()
		done := l.closingDone
		l.closeMu.Unlock()
		if done == nil {
			return true
		}
		select {
		case <-done:
		case <-ctx.Done():
			return false
		}
	}
}

// Close detaches from the terminal and ends its process on the daemon. The
// daemon keeps a terminal nobody is attached to, so only detaching would leave
// the shell, or a sign-in and the account it holds, running unseen. A process
// that ended by itself is not an error.
//
// Close returns once the terminal is detached: telling the daemon to end the
// process happens on its own, so closing a terminal or leaving a window does
// not wait on a daemon that answers slowly. WaitClosed tells when the daemon
// was told.
func (p *PTY) Close() error {
	p.once.Do(func() {
		p.stop()
		p.link.beginPTYClose(p)
		go func() {
			defer close(p.closed)
			defer p.link.endPTYClose(p)
			ctx, cancel := context.WithTimeout(context.Background(), ptyCloseTimeout)
			defer cancel()
			_ = p.link.Call(ctx, MethodPTYClose, map[string]string{"id": p.id}, nil)
			_ = p.conn.Close(websocket.StatusNormalClosure, "")
		}()
	})
	return nil
}
