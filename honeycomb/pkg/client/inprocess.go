package client

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// InProcessConfig wires a client straight to a gateway that lives in the same
// process, with no socket and no port.
type InProcessConfig struct {
	// Server is the gateway the client calls. Either Server or Handler must be
	// set.
	Server *gateway.Server
	// Handler serves the JSON-RPC endpoint of a custom gateway.
	Handler http.Handler
	// Events is the event source the client lists and streams from. It is
	// required: an in-process client does not fall back to a socket.
	Events gateway.EventSource
	// Timeout bounds one request. Zero selects DefaultTimeout.
	Timeout time.Duration
}

// InProcessClient is the client of a gateway in the same process. Requests go
// straight into the gateway handler and events come straight out of the event
// source, which is what an embedding host uses.
type InProcessClient struct {
	rpcBase
	events  gateway.EventSource
	stream  eventStream
	lastSeq atomic.Int64
	guard   cursorGuard
	closed  atomic.Bool
}

// handlerTransport serves HTTP requests directly into an http.Handler.
type handlerTransport struct {
	handler http.Handler
}

// RoundTrip implements http.RoundTripper without touching the network.
func (t handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("%w: nil request", ErrInvalidConfig)
	}
	recorder := httptest.NewRecorder()
	t.handler.ServeHTTP(recorder, req)
	return recorder.Result(), nil
}

// NewInProcessClient validates cfg and builds an in-process client.
func NewInProcessClient(cfg InProcessConfig) (*InProcessClient, error) {
	handler := cfg.Handler
	if handler == nil && cfg.Server != nil {
		handler = cfg.Server.Handler()
	}
	if handler == nil {
		return nil, fmt.Errorf("%w: a gateway server or handler is required", ErrInvalidConfig)
	}
	if cfg.Events == nil {
		return nil, fmt.Errorf("%w: an event source is required", ErrInvalidConfig)
	}
	httpClient := &http.Client{
		Transport: handlerTransport{handler: handler},
		Timeout:   requestTimeout(cfg.Timeout),
	}
	client := &InProcessClient{events: cfg.Events}
	client.rpcBase.call = newRPCTransport(httpClient, "http://honeycomb.local/rpc", "").call
	return client, nil
}

// LastSeq reports the highest event sequence the client has delivered.
func (c *InProcessClient) LastSeq() int64 { return c.lastSeq.Load() }

// BootID reports the boot the client's event cursor belongs to, or an empty
// string before the client received any event.
func (c *InProcessClient) BootID() string { return c.guard.BootID() }

// SetCursorResetHandler installs the callback told about every boot change the
// stream notices. The cursor has already been rewound when it runs. Nil removes
// the callback.
func (c *InProcessClient) SetCursorResetHandler(fn func(CursorReset)) { c.guard.setHandler(fn) }

// observeBoot rewinds the cursors and tells the caller when one event belongs to
// a different boot than the one the cursor was built against.
func (c *InProcessClient) observeBoot(bootID string, resume *atomic.Int64) {
	if reset, ok := c.guard.observe(bootID); ok {
		rewind(resume, &c.lastSeq)
		c.guard.notify(reset)
	}
}

// ListEvents returns every event after afterSeq straight from the event source.
func (c *InProcessClient) ListEvents(ctx context.Context, afterSeq int64) ([]Event, error) {
	if c.closed.Load() {
		return nil, ErrClosed
	}
	if afterSeq < 0 {
		return nil, fmt.Errorf("%w: afterSeq must not be negative", ErrInvalidConfig)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	events, err := c.events.ListAfter(ctx, afterSeq)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	out := make([]Event, 0, len(events))
	// A backlog may span a restart in-process: every event carries the boot it
	// belongs to, so the cursor is rewound when the source changed boots.
	resume := &atomic.Int64{}
	resume.Store(afterSeq)
	for _, ev := range events {
		c.observeBoot(ev.BootID, resume)
		out = append(out, eventFromGateway(ev))
		resume.Store(ev.Seq)
		advanceSeq(&c.lastSeq, ev.Seq)
	}
	return out, nil
}

// Subscribe streams every event after afterSeq straight from the event source.
func (c *InProcessClient) Subscribe(ctx context.Context, afterSeq int64) (<-chan Event, error) {
	if c.closed.Load() {
		return nil, ErrClosed
	}
	if afterSeq < 0 {
		return nil, fmt.Errorf("%w: afterSeq must not be negative", ErrInvalidConfig)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	advanceSeq(&c.lastSeq, afterSeq)
	cursor := &atomic.Int64{}
	cursor.Store(afterSeq)
	subCtx, subCancel := context.WithCancel(ctx)
	source, err := c.events.Subscribe(subCtx, afterSeq)
	if err != nil {
		subCancel()
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return c.stream.start(ctx, 64, func(streamCtx context.Context, out chan<- Event) {
		defer subCancel()
		for {
			select {
			case ev, ok := <-source:
				if !ok {
					// The stream fell too far behind and ended. The cursor
					// picks up what it missed.
					if subCtx.Err() != nil || streamCtx.Err() != nil {
						return
					}
					if source, err = c.events.Subscribe(subCtx, cursor.Load()); err != nil {
						return
					}
					continue
				}
				c.observeBoot(ev.BootID, cursor)
				if ev.Type == protocol.EventLogTruncatedType {
					if !sendEvent(streamCtx, out, eventFromGateway(ev)) {
						return
					}
					continue
				}
				if ev.Seq <= cursor.Load() {
					continue
				}
				cursor.Store(ev.Seq)
				advanceSeq(&c.lastSeq, ev.Seq)
				if !sendEvent(streamCtx, out, eventFromGateway(ev)) {
					return
				}
			case <-streamCtx.Done():
				return
			}
		}
	}), nil
}

// Close stops the event stream.
func (c *InProcessClient) Close() error {
	c.closed.Store(true)
	c.stream.stop()
	return nil
}

// eventFromGateway maps one gateway event onto the public event type.
func eventFromGateway(ev gateway.GatewayEvent) Event {
	return Event{
		Seq:       ev.Seq,
		BootID:    ev.BootID,
		Type:      ev.Type,
		Payload:   ev.Payload,
		Timestamp: ev.Timestamp,
	}
}

var _ HoneyCombClient = (*InProcessClient)(nil)
