package remote

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Default reconnect schedule values.
const (
	defaultBackoffBase       = time.Second
	defaultBackoffMax        = time.Minute
	defaultBackoffMultiplier = 2.0
)

// Backoff describes the exponential reconnect schedule. The first attempt waits
// Base and every further attempt multiplies the delay by Multiplier up to Max.
type Backoff struct {
	// Base is the wait before the second consecutive open attempt.
	Base time.Duration
	// Max caps the wait between attempts.
	Max time.Duration
	// Multiplier grows the wait after every failed attempt.
	Multiplier float64
	// MaxAttempts stops the loop after this many consecutive attempts. Zero
	// keeps reconnecting until the context ends.
	MaxAttempts int
}

// normalized fills unset fields with the shipping defaults.
func (b Backoff) normalized() Backoff {
	if b.Base <= 0 {
		b.Base = defaultBackoffBase
	}
	if b.Max <= 0 {
		b.Max = defaultBackoffMax
	}
	if b.Max < b.Base {
		b.Max = b.Base
	}
	if b.Multiplier < 1 {
		b.Multiplier = defaultBackoffMultiplier
	}
	if b.MaxAttempts < 0 {
		b.MaxAttempts = 0
	}
	return b
}

// Delay returns the wait before the given consecutive attempt. Attempt numbers
// below one are treated as the first attempt, which waits Base.
func (b Backoff) Delay(attempt int) time.Duration {
	n := b.normalized()
	if attempt < 1 {
		attempt = 1
	}
	delay := float64(n.Base) * math.Pow(n.Multiplier, float64(attempt-1))
	if math.IsNaN(delay) || math.IsInf(delay, 0) || delay >= float64(n.Max) {
		return n.Max
	}
	return time.Duration(delay)
}

// ConnectionState is the observable state of the reconnect loop.
type ConnectionState string

// Reconnect loop states.
const (
	StateIdle       ConnectionState = "idle"
	StateConnecting ConnectionState = "connecting"
	StateConnected  ConnectionState = "connected"
	StateBackoff    ConnectionState = "backoff"
)

// EventHandler consumes one applied event. Returning an error ends the
// reconnect loop and surfaces the error to the caller of Run.
type EventHandler func(protocol.Event) error

// Stats is a snapshot of the reconnect loop counters.
type Stats struct {
	// LastSeq is the highest sequence number that was applied.
	LastSeq int64
	// Delivered counts events handed to the handler in sequence order.
	Delivered int64
	// Duplicates counts events dropped because their sequence number was
	// already applied.
	Duplicates int64
	// Rejected counts events dropped because they failed protocol validation.
	Rejected int64
	// Reconnects counts backoff cycles entered after a dropped stream.
	Reconnects int
	// BootResets counts broker boot changes that rewound the cursor to zero.
	BootResets int
	// BootID is the broker boot the loop last observed.
	BootID string
	// State is the current connection state.
	State ConnectionState
}

// Reconnector keeps one companion event stream alive. It resumes every
// reconnect from the last applied sequence number through the last_seq query
// parameter, drops events whose sequence number it already applied, and backs
// off exponentially between attempts.
type Reconnector struct {
	transport Transport
	endpoint  Endpoint
	token     AuthToken
	backoff   Backoff
	handler   EventHandler
	sleep     func(ctx context.Context, d time.Duration) error
	observer  func(ConnectionState)
	bootProbe BootProbe
	bootReset BootResetFunc

	mu           sync.Mutex
	state        ConnectionState
	lastSeq      int64
	delivered    int64
	duplicates   int64
	rejected     int64
	reconnects   int
	bootID       string
	bootResets   int
	pendingReset *BootReset
}

// Option configures a Reconnector.
type Option func(*Reconnector)

// WithBackoff overrides the reconnect schedule.
func WithBackoff(backoff Backoff) Option {
	return func(r *Reconnector) { r.backoff = backoff }
}

// WithHandler registers the event handler.
func WithHandler(handler EventHandler) Option {
	return func(r *Reconnector) { r.handler = handler }
}

// WithStateObserver registers a callback that receives every state transition.
// It is called without any internal lock held.
func WithStateObserver(observe func(ConnectionState)) Option {
	return func(r *Reconnector) { r.observer = observe }
}

// WithSleep overrides the wait primitive. Tests use it to make the backoff
// schedule deterministic without sleeping.
func WithSleep(sleep func(ctx context.Context, d time.Duration) error) Option {
	return func(r *Reconnector) { r.sleep = sleep }
}

// NewReconnector validates the transport and endpoint and returns a reconnect
// loop ready to run.
func NewReconnector(transport Transport, endpoint Endpoint, token AuthToken, opts ...Option) (*Reconnector, error) {
	if transport == nil {
		return nil, ErrNoTransport
	}
	if endpoint.IsZero() {
		return nil, fmt.Errorf("%w: endpoint is required", ErrInvalidEndpoint)
	}
	if !endpoint.Secure && !endpoint.Loopback {
		return nil, fmt.Errorf("%w: %q", ErrInsecureEndpoint, endpoint.String())
	}
	r := &Reconnector{
		transport: transport,
		endpoint:  endpoint,
		token:     token,
		backoff:   Backoff{}.normalized(),
		state:     StateIdle,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	r.backoff = r.backoff.normalized()
	if r.sleep == nil {
		r.sleep = sleepContext
	}
	return r, nil
}

// sleepContext waits for d or until ctx ends.
func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Run delivers events until ctx ends, the handler fails, or the configured
// number of consecutive attempts is exhausted. It returns nil when ctx ends.
func (r *Reconnector) Run(ctx context.Context) error {
	attempt := 0
	for {
		if ctx.Err() != nil {
			return nil
		}
		attempt++
		r.setState(StateConnecting)
		before := r.Stats().Delivered
		openErr := r.session(ctx)
		if errors.Is(openErr, ErrHandlerFailed) {
			return openErr
		}
		if ctx.Err() != nil {
			return nil
		}
		if r.Stats().Delivered > before {
			// The session made progress, so the backoff starts over.
			attempt = 0
		}
		if r.backoff.MaxAttempts > 0 && attempt >= r.backoff.MaxAttempts {
			return fmt.Errorf("remote: reconnect attempts exhausted after %d: %w", attempt, openErr)
		}
		delay := r.backoff.Delay(attempt)
		r.countReconnect()
		r.setState(StateBackoff)
		if err := r.sleep(ctx, delay); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("remote: reconnect wait: %w", err)
		}
	}
}

// session opens one stream and consumes it until it ends. The broker boot is
// probed first: sequence numbers restart on every boot, so a change rewinds the
// cursor to zero and the caller refetches its snapshots before the stream is
// opened again.
func (r *Reconnector) session(ctx context.Context) error {
	r.observeBoot(ctx)
	stream, err := r.transport.Open(ctx, StreamRequest{
		Endpoint: r.endpoint,
		LastSeq:  r.LastSeq(),
		Token:    r.token,
	})
	if err != nil {
		return fmt.Errorf("remote: open stream: %w", err)
	}
	return r.consume(ctx, stream)
}

// consume reads one stream until it fails or closes.
func (r *Reconnector) consume(ctx context.Context, stream Stream) error {
	defer func() { _ = stream.Close() }()
	r.setState(StateConnected)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		event, err := stream.Next(ctx)
		if err != nil {
			return fmt.Errorf("remote: stream ended: %w", err)
		}
		if err := r.apply(event); err != nil {
			return err
		}
	}
}

// apply de-duplicates one event by sequence number and hands it to the handler.
func (r *Reconnector) apply(event protocol.Event) error {
	if err := event.Validate(); err != nil {
		r.countRejected()
		return nil
	}
	if event.Seq <= r.LastSeq() {
		r.countDuplicate()
		return nil
	}
	if r.handler != nil {
		if err := r.handler(event); err != nil {
			return fmt.Errorf("%w: %w", ErrHandlerFailed, err)
		}
	}
	r.recordDelivered(event.Seq)
	return nil
}

// LastSeq returns the highest sequence number that was applied.
func (r *Reconnector) LastSeq() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastSeq
}

// State returns the current connection state.
func (r *Reconnector) State() ConnectionState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state
}

// Stats returns a snapshot of the reconnect counters.
func (r *Reconnector) Stats() Stats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return Stats{
		LastSeq:    r.lastSeq,
		Delivered:  r.delivered,
		Duplicates: r.duplicates,
		Rejected:   r.rejected,
		Reconnects: r.reconnects,
		BootResets: r.bootResets,
		BootID:     r.bootID,
		State:      r.state,
	}
}

// recordDelivered advances the applied sequence number.
func (r *Reconnector) recordDelivered(seq int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if seq > r.lastSeq {
		r.lastSeq = seq
	}
	r.delivered++
}

// countDuplicate records one dropped replay event.
func (r *Reconnector) countDuplicate() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.duplicates++
}

// countRejected records one dropped invalid event.
func (r *Reconnector) countRejected() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rejected++
}

// countReconnect records one backoff cycle.
func (r *Reconnector) countReconnect() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reconnects++
}

// setState updates the connection state and notifies the observer outside the
// lock.
func (r *Reconnector) setState(state ConnectionState) {
	r.mu.Lock()
	changed := r.state != state
	if changed {
		r.state = state
	}
	observe := r.observer
	r.mu.Unlock()
	if changed && observe != nil {
		observe(state)
	}
}
