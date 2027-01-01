package client

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// LocalConfig configures a LocalClient. Exactly one of SocketPath and Address
// must be set.
type LocalConfig struct {
	// SocketPath is the unix socket honeycombd listens on.
	SocketPath string
	// Address is a loopback address such as 127.0.0.1:7727. Any other host is
	// rejected, so the local client never dials a public plaintext port.
	Address string
	// Token is an optional device token, for a daemon that requires auth even
	// on loopback.
	Token string
	// Timeout bounds one request. Zero selects DefaultTimeout.
	Timeout time.Duration
	// HTTPClient overrides the built client, for tests that inject a transport.
	HTTPClient *http.Client
	// Reconnect controls the event stream retry policy.
	Reconnect ReconnectPolicy
	// CallerScope is the local surface this client is: local-studio for the
	// desktop app, local-cli for the command line and local-lead-agent for the
	// lead agent of a project. The daemon resolves the scope of every call from
	// it, so each surface is authorised as itself while several of them are
	// connected to one daemon at the same time. An empty value declares nothing
	// and the daemon resolves the client to local-studio.
	CallerScope protocol.CallerScope
	// ClientID names this client instance, and SessionID names the session it
	// acts in. Both are reported to the daemon so the clients of one daemon can
	// be told apart; empty values leave the daemon to name them.
	ClientID  string
	SessionID string
}

// MethodClientsList reports every client one daemon serves right now - the
// local surfaces of this computer and any paired device - with the caller scope
// each of them was resolved to. It is served on the trusted local socket alone:
// a paired device never enumerates the clients of the computer it paired with.
const MethodClientsList = "clients.list"

// The headers a local client declares itself with. They are the names the
// gateway reads; the client package spells them out because it is a public
// package and the gateway is internal.
const (
	HeaderCallerScope = "X-Honeycomb-Caller-Scope"
	HeaderClientID    = "X-Honeycomb-Client-Id"
	HeaderSessionID   = "X-Honeycomb-Session-Id"
)

// callerScopeHeaders are the headers cfg declares its caller with. A client
// that declares no scope sends none, which is what every client did before
// caller scopes existed and what a local surface defaults to.
func callerScopeHeaders(scope protocol.CallerScope, clientID, sessionID string) http.Header {
	header := http.Header{}
	if scope != "" {
		header.Set(HeaderCallerScope, string(scope))
	}
	if id := strings.TrimSpace(clientID); id != "" {
		header.Set(HeaderClientID, id)
	}
	if id := strings.TrimSpace(sessionID); id != "" {
		header.Set(HeaderSessionID, id)
	}
	return header
}

// LocalClient is the client of a honeycombd on this machine, reached over the
// daemon unix socket or a loopback address.
type LocalClient struct {
	rpcBase
	httpClient *http.Client
	ws         wsSource
	stream     eventStream
	endpoint   string
	lastSeq    atomic.Int64
	guard      cursorGuard
	link       connectionGuard
	wake       chan struct{}
	policy     ReconnectPolicy
	ownsClient bool
	closed     atomic.Bool
}

// NewLocalClient validates cfg and builds a local client.
func NewLocalClient(cfg LocalConfig) (*LocalClient, error) {
	hasSocket := cfg.SocketPath != ""
	hasAddress := cfg.Address != ""
	if hasSocket && hasAddress {
		return nil, fmt.Errorf("%w: set either a socket path or an address, not both", ErrInvalidConfig)
	}
	if !hasSocket && !hasAddress {
		return nil, fmt.Errorf("%w: a socket path or an address is required", ErrInvalidConfig)
	}

	var (
		base       string
		httpClient *http.Client
		endpoint   string
		ownsClient = true
	)
	if hasSocket {
		path, err := validateSocketPath(cfg.SocketPath)
		if err != nil {
			return nil, err
		}
		base = "http://honeycomb.local"
		endpoint = "unix://" + path
		if cfg.HTTPClient != nil {
			httpClient = cfg.HTTPClient
			ownsClient = false
		} else {
			dialer := &net.Dialer{Timeout: 5 * time.Second}
			httpClient = &http.Client{
				Transport: &http.Transport{
					DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
						return dialer.DialContext(ctx, "unix", path)
					},
				},
				Timeout: requestTimeout(cfg.Timeout),
			}
		}
	} else {
		normalised, err := httpBaseFromAddress(cfg.Address)
		if err != nil {
			return nil, err
		}
		base = normalised
		endpoint = base
		if cfg.HTTPClient != nil {
			httpClient = cfg.HTTPClient
			ownsClient = false
		} else {
			httpClient = httpClientFor(nil, cfg.Timeout)
		}
	}

	wsBase, err := wsBaseFromHTTP(base)
	if err != nil {
		return nil, err
	}
	header := http.Header{}
	if cfg.Token != "" {
		header.Set("Authorization", "Bearer "+cfg.Token)
	}
	callerHeaders := callerScopeHeaders(cfg.CallerScope, cfg.ClientID, cfg.SessionID)
	for name, values := range callerHeaders {
		header[name] = values
	}

	client := &LocalClient{
		httpClient: httpClient,
		ws:         wsSource{httpClient: httpClient, url: wsBase, header: header, token: cfg.Token},
		endpoint:   endpoint,
		policy:     cfg.Reconnect,
		wake:       make(chan struct{}, 1),
		ownsClient: ownsClient,
	}
	// Every call of this client declares the surface it is, so the daemon
	// resolves the caller scope once and every handler sees the same caller.
	transport := newRPCTransportWithHeaders(httpClient, base+"/rpc", cfg.Token, callerHeaders)
	client.rpcBase.call = transport.call
	client.ws.bootID = func(ctx context.Context) (string, error) {
		return eventBootID(ctx, client.Call)
	}
	return client, nil
}

// requestTimeout applies the default request timeout.
func requestTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return DefaultTimeout
	}
	return timeout
}

// Endpoint describes the target the client publishes to.
func (c *LocalClient) Endpoint() string { return c.endpoint }

// LastSeq reports the highest event sequence the client has delivered.
func (c *LocalClient) LastSeq() int64 { return c.lastSeq.Load() }

// BootID reports the daemon boot the client's event cursor belongs to, or an
// empty string before the client received any event.
func (c *LocalClient) BootID() string { return c.guard.BootID() }

// SetCursorResetHandler installs the callback told about every daemon restart
// the stream notices. The cursor has already been rewound when it runs. Nil
// removes the callback.
func (c *LocalClient) SetCursorResetHandler(fn func(CursorReset)) { c.guard.setHandler(fn) }

// SetConnectionHandler installs the callback told whenever the event stream
// gains or loses its connection. It runs only on a change. Nil removes the
// callback.
func (c *LocalClient) SetConnectionHandler(fn func(connected bool)) { c.link.setHandler(fn) }

// RetryNow wakes the event stream out of its reconnect backoff so a caller
// returning to the foreground dials at once instead of waiting out the delay.
func (c *LocalClient) RetryNow() {
	if c.closed.Load() {
		return
	}
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// ListEvents returns every event after afterSeq.
func (c *LocalClient) ListEvents(ctx context.Context, afterSeq int64) ([]Event, error) {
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

// Subscribe streams every event after afterSeq over the websocket event stream,
// resuming from the highest delivered sequence number when the connection drops.
func (c *LocalClient) Subscribe(ctx context.Context, afterSeq int64) (<-chan Event, error) {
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
func (c *LocalClient) Close() error {
	if c.closed.Swap(true) {
		return nil
	}
	c.stream.stop()
	if c.ownsClient && c.httpClient != nil {
		c.httpClient.CloseIdleConnections()
	}
	return nil
}

// compile check that the client satisfies the public contract.
var _ HoneyCombClient = (*LocalClient)(nil)
