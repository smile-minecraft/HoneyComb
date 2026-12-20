package main

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/intellect"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// intellectInterval is how often the Intellect bridge looks at the daemon
// state. The bridge evaluates one observation per tick, so the interval is the
// upper bound on how fast the engine can speak and the rules and their dedupe
// keep the event stream quiet in between.
const intellectInterval = 5 * time.Second

// intellectIdleRefresh is how long the bridge trusts its last observation while
// the gateway event log did not move. Reading one observation costs a bounded
// work listing with a dependency query per item plus a detail read, and a daemon
// nobody touches would otherwise pay it every tick for the same answer. As soon
// as an event arrives the next tick evaluates again; a quiet daemon is re-read
// once per idle window. A non positive window evaluates every tick.
const intellectIdleRefresh = 60 * time.Second

// intellectBridge connects the Intellect rule engine of one daemon boot to the
// daemon itself. It turns the daemon sources into one intellect.Observation per
// tick, evaluates the engine and appends every surviving directive to the
// gateway event log under protocol.GenUIEventIntellectDirective, which is the
// event stream GET /events and GET /ws serve.
//
// The bridge runs one goroutine, started by Start and awaited by Close, so no
// work outlives the daemon.
type intellectBridge struct {
	engine      *intellect.Engine
	events      *gateway.MemoryEventSource
	now         func() time.Time
	interval    time.Duration
	idleRefresh time.Duration
	collect     func(context.Context) (intellect.Observation, error)

	mu      sync.Mutex
	cancel  context.CancelFunc
	done    chan struct{}
	started bool

	// stateMu guards the throttle of the observation source: lastSeq is the
	// event log sequence the last observation was taken at, and lastEval the
	// instant it was taken.
	stateMu  sync.Mutex
	lastSeq  int64
	lastEval time.Time
}

// intellectOption configures one bridge. Tests use it to drive the bridge from
// a fake collector and a shared engine.
type intellectOption func(*intellectBridge)

// withIntellectCollector replaces the observation source of the bridge.
func withIntellectCollector(collect func(context.Context) (intellect.Observation, error)) intellectOption {
	return func(b *intellectBridge) {
		if collect != nil {
			b.collect = collect
		}
	}
}

// withIntellectEngine replaces the engine of the bridge.
func withIntellectEngine(engine *intellect.Engine) intellectOption {
	return func(b *intellectBridge) {
		if engine != nil {
			b.engine = engine
		}
	}
}

// withIntellectInterval replaces the tick interval of the bridge.
func withIntellectInterval(interval time.Duration) intellectOption {
	return func(b *intellectBridge) {
		if interval > 0 {
			b.interval = interval
		}
	}
}

// withIntellectIdleRefresh replaces the idle window of the observation source.
// A zero window turns the gate off, so every evaluateOnce call re-reads the
// daemon; a test that drives the bridge by hand uses it to keep every call
// meaningful.
func withIntellectIdleRefresh(window time.Duration) intellectOption {
	return func(b *intellectBridge) {
		b.idleRefresh = window
	}
}

// newIntellectBridge builds the bridge of one daemon boot. The engine runs the
// default rules on the daemon clock with no Inferrer, which is the zero LLM
// setup; the collector is the daemon itself unless a test injects its own.
func newIntellectBridge(daemon *Daemon, opts ...intellectOption) *intellectBridge {
	now := daemon.now
	if now == nil {
		now = time.Now
	}
	tracker := newIntellectEventTracker()
	b := &intellectBridge{
		engine:      intellect.New(intellect.WithClock(now)),
		events:      daemon.events,
		now:         now,
		interval:    intellectInterval,
		idleRefresh: intellectIdleRefresh,
		collect: func(ctx context.Context) (intellect.Observation, error) {
			return daemon.intellectObservation(ctx, tracker)
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(b)
		}
	}
	return b
}

// Start runs the evaluation loop. It is idempotent, so a second call leaves the
// running loop alone, and it matches Start of the daemon: the loop owns its own
// context, so a caller context that ends with the caller cannot stop the bridge
// while the daemon still serves.
func (b *intellectBridge) Start() {
	b.mu.Lock()
	if b.started {
		b.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	b.cancel, b.done, b.started = cancel, done, true
	b.mu.Unlock()
	go b.loop(ctx, done)
}

// loop evaluates one observation per tick until the context ends.
func (b *intellectBridge) loop(ctx context.Context, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(b.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.evaluateOnce(ctx)
		}
	}
}

// Close stops the evaluation loop and waits for it to finish. It is idempotent
// and bounded by ctx, so a collector that hangs cannot hang the daemon shutdown.
func (b *intellectBridge) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	b.mu.Lock()
	cancel, done := b.cancel, b.done
	b.cancel, b.done, b.started = nil, nil, false
	b.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// evaluateOnce collects one observation, evaluates the engine and publishes the
// directives that survived dedupe, throttling and expiry. It reports what it
// published, so a test asserts on the same values the event log carries.
//
// While the event log did not move and the last observation is younger than the
// idle window the call returns without reading the daemon, which is what keeps a
// quiet daemon from paying for the same observation on every tick. A failed
// collection is charged against the same window, so a broken source is retried
// at the idle rate instead of every tick, and an event that arrives in the
// meantime triggers the next tick again.
func (b *intellectBridge) evaluateOnce(ctx context.Context) []protocol.IntellectDirective {
	seq := b.eventSeq()
	if b.quiet(seq) {
		return nil
	}
	obs, err := b.collect(ctx)
	b.markObserved(seq)
	if err != nil {
		return nil
	}
	directives := b.engine.Evaluate(obs)
	for _, directive := range directives {
		b.publish(directive)
	}
	return directives
}

// eventSeq reports the newest sequence of the gateway event log, or zero when
// the bridge has no log to watch.
func (b *intellectBridge) eventSeq() int64 {
	if b.events == nil {
		return 0
	}
	return b.events.LastSeq()
}

// quiet reports whether the observation of the last evaluation is still fresh
// enough to reuse: the event log did not move since and the idle window has not
// passed yet.
func (b *intellectBridge) quiet(seq int64) bool {
	if b.idleRefresh <= 0 {
		return false
	}
	b.stateMu.Lock()
	defer b.stateMu.Unlock()
	if b.lastEval.IsZero() || b.lastSeq != seq {
		return false
	}
	return b.now().Sub(b.lastEval) < b.idleRefresh
}

// markObserved records the event log sequence and the instant one observation
// was taken at.
func (b *intellectBridge) markObserved(seq int64) {
	b.stateMu.Lock()
	defer b.stateMu.Unlock()
	b.lastSeq, b.lastEval = seq, b.now()
}

// publish appends one directive to the gateway event log under the protocol
// event type, so a client can switch on protocol.GenUIEventIntellectDirective.
// The append ignores the caller context on purpose: the event log is the durable
// record of what the engine already decided, and an abandoned caller must not be
// able to swallow it.
func (b *intellectBridge) publish(directive protocol.IntellectDirective) {
	if b.events == nil {
		return
	}
	payload, err := json.Marshal(directive)
	if err != nil {
		return
	}
	b.events.Append(gateway.GatewayEvent{
		Type:      string(protocol.GenUIEventIntellectDirective),
		Payload:   payload,
		Timestamp: b.now().UTC(),
	})
}
