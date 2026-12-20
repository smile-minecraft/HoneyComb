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

// intellectInterval is how often the Intellect bridge re-reads the daemon state
// when nothing else happened. The bridge evaluates one observation per tick, so
// the interval is the upper bound on how fast the engine can speak and the rules
// and their dedupe keep the event stream quiet in between.
const intellectInterval = 5 * time.Second

// intellectBridge connects the Intellect rule engine of one daemon boot to the
// daemon itself. It turns the daemon sources into one intellect.Observation per
// tick, evaluates the engine and appends every surviving directive to the
// gateway event log under protocol.GenUIEventIntellectDirective, which is the
// event stream GET /events and GET /ws serve.
//
// The bridge runs one goroutine, started by Start and awaited by Close, so no
// work outlives the daemon.
type intellectBridge struct {
	engine   *intellect.Engine
	events   *gateway.MemoryEventSource
	now      func() time.Time
	interval time.Duration
	collect  func(context.Context) (intellect.Observation, error)

	mu      sync.Mutex
	cancel  context.CancelFunc
	done    chan struct{}
	started bool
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

// newIntellectBridge builds the bridge of one daemon boot. The engine runs the
// default rules on the daemon clock with no Inferrer, which is the zero LLM
// setup; the collector is the daemon itself unless a test injects its own.
func newIntellectBridge(daemon *Daemon, opts ...intellectOption) *intellectBridge {
	now := daemon.now
	if now == nil {
		now = time.Now
	}
	tracker := newIntellectUsageTracker()
	b := &intellectBridge{
		engine:   intellect.New(intellect.WithClock(now)),
		events:   daemon.events,
		now:      now,
		interval: intellectInterval,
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
func (b *intellectBridge) evaluateOnce(ctx context.Context) []protocol.IntellectDirective {
	obs, err := b.collect(ctx)
	if err != nil {
		return nil
	}
	directives := b.engine.Evaluate(obs)
	for _, directive := range directives {
		b.publish(directive)
	}
	return directives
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
