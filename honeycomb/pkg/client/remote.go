package client

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"
)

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
