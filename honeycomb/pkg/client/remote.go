package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// ptyWriteTimeout bounds one frame a client sends to a terminal of the daemon,
// so a stream whose socket died cannot hang the caller that types into it.
const ptyWriteTimeout = 10 * time.Second

// RemotePairedDeviceMethods returns the complete method surface a paired device
// may call over its device token: the allow-list of PairedDeviceMethods, the
// steering group of session.steer and the read-only group of the merge train.
//
// The merge train writes - pr.train.enqueue, pr.train.cancel and
// pr.train.policy.set - are deliberately absent. A paired device reads the train
// of the computer it paired with and the policy that governs it; landing a pull
// request on a shared branch or rewriting that policy stays on the trusted local
// transport, where the person at this computer is. Steering a session is the one
// write the group adds, and it is the same say a paired device already has when
// it posts a message of its own user or stops the turn it runs.
//
// The list is deduplicated, so a method that the allow-list itself already names
// appears once and the answer stays the closed list a gateway is configured
// with.
func RemotePairedDeviceMethods() []string {
	groups := [][]string{
		PairedDeviceMethods(),
		SteerPairedDeviceMethods(),
		MergeTrainReadOnlyMethods(),
	}
	methods := make([]string, 0, len(groups[0])+2)
	seen := make(map[string]bool, len(groups[0])+2)
	for _, group := range groups {
		for _, method := range group {
			if seen[method] {
				continue
			}
			seen[method] = true
			methods = append(methods, method)
		}
	}
	return methods
}

// RemoteConfig configures a RemoteClient. A remote daemon is reached over TLS
// with a device bearer token, which is how a phone reaches a honeycombd across
// a Tailscale network.
type RemoteConfig struct {
	// BaseURL is the daemon origin, https://host[:port].
	BaseURL string
	// Token is the device bearer token honeycombd issued during pairing.
	Token string
	// AllowInsecureLoopback permits an http:// loopback origin, for tests and a
	// local daemon. It never permits a plaintext public host.
	AllowInsecureLoopback bool
	// Timeout bounds one request. Zero selects DefaultTimeout.
	Timeout time.Duration
	// HTTPClient overrides the built client, for tests that inject a transport.
	HTTPClient *http.Client
	// Reconnect controls the event stream retry policy.
	Reconnect ReconnectPolicy
}

// RemoteClient is the client of a honeycombd reached over HTTPS and WSS. Every
// request carries the device bearer token, and every event stream connection
// resumes from last_seq so a dropped phone connection loses nothing.
type RemoteClient struct {
	rpcBase
	httpClient *http.Client
	ws         wsSource
	stream     eventStream
	endpoint   string
	policy     ReconnectPolicy
	lastSeq    atomic.Int64
	guard      cursorGuard
	link       connectionGuard
	wake       chan struct{}
	ownsClient bool
	closed     atomic.Bool
}

// NewRemoteClient validates cfg and builds a remote client.
func NewRemoteClient(cfg RemoteConfig) (*RemoteClient, error) {
	base, err := remoteBaseFromURL(cfg.BaseURL, cfg.AllowInsecureLoopback)
	if err != nil {
		return nil, err
	}
	if cfg.Token == "" {
		return nil, fmt.Errorf("%w: a device token is required", ErrInvalidConfig)
	}
	wsBase, err := wsBaseFromHTTP(base)
	if err != nil {
		return nil, err
	}
	httpClient := cfg.HTTPClient
	owns := false
	if httpClient == nil {
		httpClient = httpClientFor(nil, cfg.Timeout)
		owns = true
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+cfg.Token)

	client := &RemoteClient{
		httpClient: httpClient,
		ws:         wsSource{httpClient: httpClient, url: wsBase, header: header, token: cfg.Token},
		endpoint:   base,
		policy:     cfg.Reconnect,
		wake:       make(chan struct{}, 1),
		ownsClient: owns,
	}
	transport := newRPCTransport(httpClient, base+"/rpc", cfg.Token)
	client.rpcBase.call = transport.call
	client.ws.bootID = func(ctx context.Context) (string, error) {
		return eventBootID(ctx, client.Call)
	}
	return client, nil
}

// Endpoint describes the origin the client publishes to.
func (c *RemoteClient) Endpoint() string { return c.endpoint }

// LastSeq reports the highest event sequence the client has delivered.
func (c *RemoteClient) LastSeq() int64 { return c.lastSeq.Load() }

// BootID reports the daemon boot the client's event cursor belongs to, or an
// empty string before the client received any event.
func (c *RemoteClient) BootID() string { return c.guard.BootID() }

// SetCursorResetHandler installs the callback told about every daemon restart
// the stream notices. The cursor has already been rewound when it runs. Nil
// removes the callback.
func (c *RemoteClient) SetCursorResetHandler(fn func(CursorReset)) { c.guard.setHandler(fn) }

// SetConnectionHandler installs the callback told whenever the event stream
// gains or loses its connection. It runs only on a change, so a dial that
// keeps failing reports one loss and then one reconnect. Nil removes the
// callback.
func (c *RemoteClient) SetConnectionHandler(fn func(connected bool)) { c.link.setHandler(fn) }

// RetryNow wakes the event stream out of its reconnect backoff so a caller
// returning to the foreground dials at once instead of waiting out the delay.
func (c *RemoteClient) RetryNow() {
	if c.closed.Load() {
		return
	}
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// ListEvents returns every event after afterSeq.
func (c *RemoteClient) ListEvents(ctx context.Context, afterSeq int64) ([]Event, error) {
	if c.closed.Load() {
		return nil, ErrClosed
	}
	if afterSeq < 0 {
		return nil, fmt.Errorf("%w: afterSeq must not be negative", ErrInvalidConfig)
	}
	raw, err := c.Call(ctx, MethodListEvents, map[string]int64{"lastSeq": afterSeq})
	if err != nil {
		return nil, err
	}
	var events []Event
	if err := decodeResult(raw, &events); err != nil {
		return nil, err
	}
	for _, ev := range events {
		advanceSeq(&c.lastSeq, ev.Seq)
	}
	return events, nil
}

// Subscribe streams every event after afterSeq over WSS. A dropped connection is
// retried with the highest delivered sequence number, so the daemon replays
// what was missed and the caller sees every event exactly once.
func (c *RemoteClient) Subscribe(ctx context.Context, afterSeq int64) (<-chan Event, error) {
	if c.closed.Load() {
		return nil, ErrClosed
	}
	if afterSeq < 0 {
		return nil, fmt.Errorf("%w: afterSeq must not be negative", ErrInvalidConfig)
	}
	advanceSeq(&c.lastSeq, afterSeq)
	resume := &atomic.Int64{}
	resume.Store(afterSeq)
	return c.stream.start(ctx, 64, func(streamCtx context.Context, out chan<- Event) {
		pumpEvents(streamCtx, out, c.ws, resume, &c.lastSeq, &c.guard, &c.link, c.wake, c.policy)
	}), nil
}

// DialPTY opens the stream of one pseudo-terminal of the daemon: the socket a
// paired device reads the output of its terminal from and types into it. The
// terminal must be one the daemon started for this device, otherwise the daemon
// refuses the connection and DialPTY reports an error instead of a stream.
func (c *RemoteClient) DialPTY(ctx context.Context, id string) (*PTYStream, error) {
	if c.closed.Load() {
		return nil, ErrClosed
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("%w: a terminal id is required", ErrInvalidConfig)
	}
	conn, err := c.ws.dialPTY(ctx, id)
	if err != nil {
		return nil, err
	}
	return newPTYStream(id, conn), nil
}

// OpenPTY starts a pseudo-terminal with start and returns its stream together
// with the session the daemon answered. A stream that cannot be opened closes
// the terminal again, so a caller never leaves a shell behind that nothing can
// reach.
func (c *RemoteClient) OpenPTY(ctx context.Context, start PTYStart) (*PTYStream, PTYSession, error) {
	session, err := c.StartPTY(ctx, start)
	if err != nil {
		return nil, PTYSession{}, err
	}
	stream, err := c.DialPTY(ctx, session.ID)
	if err != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), ptyWriteTimeout)
		defer cancel()
		_ = c.ClosePTY(closeCtx, session.ID)
		return nil, session, err
	}
	return stream, session, nil
}

// ptyStreamURL builds the address of the terminal stream of one terminal from
// the websocket address of the event stream of the same daemon.
func ptyStreamURL(wsBase, id string) (string, error) {
	parsed, err := url.Parse(wsBase)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("%w: %q names no websocket origin", ErrInvalidConfig, wsBase)
	}
	return parsed.Scheme + "://" + parsed.Host + "/pty/" + url.PathEscape(id), nil
}

// PTYEventKind names what a control frame of a terminal stream carries.
type PTYEventKind string

// The control frames of the /pty/{id} protocol. Output bytes are not among them:
// they travel through Read of PTYStream.
const (
	// PTYEventTitle is the title the program in the terminal asked its
	// terminal emulator to show.
	PTYEventTitle PTYEventKind = "title"
	// PTYEventExit is the end of the program. No output follows it.
	PTYEventExit PTYEventKind = "exit"
)

// PTYEvent is one control frame of a terminal stream.
type PTYEvent struct {
	Kind PTYEventKind
	// Title is the title of a PTYEventTitle.
	Title string
	// ExitCode is the exit code of a PTYEventExit.
	ExitCode int
}

// ptyTextFrame is the shape of every text frame of the /pty/{id} protocol. It
// is also the shape of a resize frame, which is the one control frame a client
// sends.
type ptyTextFrame struct {
	Type     string `json:"type"`
	Title    string `json:"title,omitempty"`
	ExitCode int    `json:"exitCode,omitempty"`
	Cols     uint16 `json:"cols,omitempty"`
	Rows     uint16 `json:"rows,omitempty"`
}

// PTYStream is the stream of one pseudo-terminal of the daemon. Read takes the
// output the shell wrote, Write sends it what the user typed, Resize moves its
// window and Events reports the title it set and the end of the program.
//
// One goroutine is the only reader of the socket and hands the frames on, so
// Read may be called from one goroutine at a time while Write, Resize and Close
// are safe to call from any goroutine.
type PTYStream struct {
	id     string
	conn   *websocket.Conn
	cancel context.CancelFunc
	// writeMu serialises the frames sent to the socket: a resize and an input
	// frame never interleave.
	writeMu sync.Mutex
	output  chan []byte
	events  chan PTYEvent
	done    chan struct{}
	// pending is the part of the last output frame Read has not handed out yet.
	pending []byte
	closed  atomic.Bool
}

// newPTYStream wraps an open connection and starts reading it.
func newPTYStream(id string, conn *websocket.Conn) *PTYStream {
	ctx, cancel := context.WithCancel(context.Background())
	stream := &PTYStream{
		id:     id,
		conn:   conn,
		cancel: cancel,
		output: make(chan []byte, 32),
		events: make(chan PTYEvent, 16),
		done:   make(chan struct{}),
	}
	go stream.read(ctx)
	return stream
}

// ID reports the terminal the stream belongs to.
func (s *PTYStream) ID() string { return s.id }

// read turns the frames of the socket into output and control events until the
// daemon closes the connection or the stream is closed.
func (s *PTYStream) read(ctx context.Context) {
	defer close(s.done)
	defer close(s.output)
	defer close(s.events)
	for {
		typ, data, err := s.conn.Read(ctx)
		if err != nil {
			return
		}
		switch typ {
		case websocket.MessageBinary:
			frame := append([]byte(nil), data...)
			select {
			case s.output <- frame:
			case <-ctx.Done():
				return
			}
		case websocket.MessageText:
			var frame ptyTextFrame
			if err := json.Unmarshal(data, &frame); err != nil {
				continue
			}
			switch frame.Type {
			case string(PTYEventTitle):
				// Drop the oldest queued title if the caller is not draining
				// Events(), so title updates never stall terminal output reads.
				s.enqueueEvent(PTYEvent{Kind: PTYEventTitle, Title: frame.Title})
			case string(PTYEventExit):
				s.enqueueEvent(PTYEvent{Kind: PTYEventExit, ExitCode: frame.ExitCode})
				return
			}
		}
	}
}

// enqueueEvent delivers one control event without letting an undrained Events
// channel block the socket reader. When the buffer is full, the oldest event is
// dropped to keep the latest state (and always preserve exit).
func (s *PTYStream) enqueueEvent(ev PTYEvent) {
	select {
	case s.events <- ev:
		return
	default:
	}
	select {
	case <-s.events:
	default:
	}
	select {
	case s.events <- ev:
	default:
	}
}

// Read takes the next bytes the shell wrote. It returns io.EOF once the daemon
// closed the terminal or the stream was closed.
func (s *PTYStream) Read(p []byte) (int, error) {
	for {
		if len(s.pending) > 0 {
			n := copy(p, s.pending)
			s.pending = s.pending[n:]
			return n, nil
		}
		frame, ok := <-s.output
		if !ok {
			return 0, io.EOF
		}
		s.pending = frame
	}
}

// Write sends the bytes a user typed to the shell of the terminal.
func (s *PTYStream) Write(p []byte) error {
	if s.closed.Load() {
		return ErrClosed
	}
	return s.send(websocket.MessageBinary, p)
}

// Resize asks the daemon to move the window of the terminal.
func (s *PTYStream) Resize(cols, rows uint16) error {
	if s.closed.Load() {
		return ErrClosed
	}
	frame, err := json.Marshal(ptyTextFrame{Type: "resize", Cols: cols, Rows: rows})
	if err != nil {
		return fmt.Errorf("%w: encode the resize frame: %v", ErrInvalidConfig, err)
	}
	return s.send(websocket.MessageText, frame)
}

// send writes one frame to the socket under the write lock, bounded by
// ptyWriteTimeout so a dead connection cannot block the caller for ever.
func (s *PTYStream) send(typ websocket.MessageType, payload []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), ptyWriteTimeout)
	defer cancel()
	return s.conn.Write(ctx, typ, payload)
}

// Events reports the control frames of the terminal: the title it set and the
// end of the program. The channel closes when the stream ends.
func (s *PTYStream) Events() <-chan PTYEvent { return s.events }

// Close ends the stream and the socket under it. The terminal of the daemon
// keeps running: pty.close is what ends the shell, so a caller that wants it
// gone calls ClosePTY as well.
func (s *PTYStream) Close() error {
	if s.closed.Swap(true) {
		return nil
	}
	s.cancel()
	<-s.done
	_ = s.conn.Close(websocket.StatusNormalClosure, "")
	return nil
}

// Close stops the event stream and releases the HTTP transport.
func (c *RemoteClient) Close() error {
	if c.closed.Swap(true) {
		return nil
	}
	c.stream.stop()
	if c.ownsClient && c.httpClient != nil {
		c.httpClient.CloseIdleConnections()
	}
	return nil
}

var _ HoneyCombClient = (*RemoteClient)(nil)
