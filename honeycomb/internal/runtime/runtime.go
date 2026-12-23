package runtime

import (
	"context"
	"fmt"
	"sync"
	"time"

	hive "github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
	bee "github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// Summary reports the integrated HoneyComb control-plane modules.
type Summary struct {
	Protocol string
	HiveWork string
	WorkBee  string
}

// Inspect verifies in-process wiring between HiveWork and WorkBee.
func Inspect() Summary {
	return Summary{
		Protocol: protocol.Version,
		HiveWork: hive.Describe().Name,
		WorkBee:  bee.Describe().Name,
	}
}

// EngineOpener opens the HiveWork engine of a runtime. hive.Open is the default;
// a test injects its own opener to keep the assembly offline.
type EngineOpener func(ctx context.Context, dbPath string, opts ...hive.Option) (hive.Engine, error)

// BrokerBuilder builds the swarm broker of a runtime out of the broker config the
// runtime assembled. bee.NewBroker is the default; a test injects a stub broker so
// a run is driven without a provider CLI or a network connection.
type BrokerBuilder func(cfg bee.Config) (bee.Broker, error)

// SupervisorConfig configures the supervision tree of one runtime.
//
// The runtime fills in the work store, the event sink, the launcher and the
// clock itself, so a host only names the bots and the limits it cares about and can
// never wire a second store or a second event path behind the runtime.
type SupervisorConfig struct {
	// Bots are the persistent L1 domain bots the runtime starts.
	Bots []orchestrator.BotConfig
	// Hosts builds the ACP session hosts of those bots. Required when Bots is not
	// empty.
	Hosts orchestrator.SessionHostFactory
	// DefaultProjectID is the project a bot escalates to when it names none.
	DefaultProjectID string
	// WorktreeRoot is the directory the lead derives a task worktree below.
	WorktreeRoot string
	// MaxSessionFailures, MaxReviewRejects, IdleTimeout, MaxParallelRuns and
	// QuotaPollInterval tune the tree. A zero value selects the tree default.
	MaxSessionFailures int
	MaxReviewRejects   int
	IdleTimeout        time.Duration
	MaxParallelRuns    int
	QuotaPollInterval  time.Duration
	// WorkerModels and ReviewerModels are the model pools of the L3 runs. The
	// reviewer pool must hold a model that differs from the worker pool, so a model
	// never reviews its own change.
	WorkerModels   []string
	ReviewerModels []string
	// TaskBudget bounds one L3 run.
	TaskBudget orchestrator.RunBudget
	// TaskQuota, ProjectQuota and WorkspaceQuota bound a task, a project and the
	// whole workspace.
	TaskQuota      orchestrator.QuotaLimits
	ProjectQuota   orchestrator.QuotaLimits
	WorkspaceQuota orchestrator.QuotaLimits
	// Actor is the name the tree signs its records with.
	Actor string
}

// Config configures one in-process runtime.
type Config struct {
	// DBPath is the HiveWork database file. Required.
	DBPath string
	// EngineOptions are forwarded to the engine opener.
	EngineOptions []hive.Option
	// DataDir is the broker data directory. Empty keeps the broker free of file
	// sinks, which is the point of the runtime: telemetry and events go straight
	// into HiveWork instead of a relay file.
	DataDir string
	// MaxConcurrentBees and MaxHeavyExec bound the broker. A zero value selects the
	// broker default.
	MaxConcurrentBees int
	MaxHeavyExec      int
	// Now reports the current time. Nil selects time.Now and is also handed to the
	// engine and the supervision tree.
	Now func() time.Time
	// Matrix lists the ACP providers the runtime knows. Nil selects
	// acp.DefaultMatrix().
	Matrix *acp.Matrix
	// Firewall and VirtualMCP are the optional capability broker pieces the
	// runtime carries for the host.
	Firewall   *capbroker.Firewall
	VirtualMCP *capbroker.VirtualMCP
	// Supervisor configures the supervision tree the runtime assembles.
	Supervisor SupervisorConfig
	// EngineOpener overrides engine opening. Nil selects hive.Open.
	EngineOpener EngineOpener
	// BrokerBuilder overrides broker construction. Nil selects bee.NewBroker.
	BrokerBuilder BrokerBuilder
}

// normalized applies the documented defaults and rejects an unusable config.
func (c Config) normalized() (Config, error) {
	out := c
	if out.DBPath == "" {
		return Config{}, fmt.Errorf("%w: a HiveWork database path is required", ErrInvalidConfig)
	}
	if out.Now == nil {
		out.Now = time.Now
	}
	if out.Matrix == nil {
		out.Matrix = acp.DefaultMatrix()
	}
	if out.EngineOpener == nil {
		out.EngineOpener = hive.Open
	}
	if out.BrokerBuilder == nil {
		out.BrokerBuilder = func(cfg bee.Config) (bee.Broker, error) { return bee.NewBroker(cfg) }
	}
	return out, nil
}

// Runtime assembles the HoneyComb control plane in one process.
//
// It opens the HiveWork engine, builds the swarm broker, injects two direct-write
// sinks into that broker and starts the three-tier supervision tree on top of both,
// so a bee run and its supervision share one process, one store and one event path
// with no relay file and no poll loop in between.
type Runtime struct {
	cfg Config
	now func() time.Time

	mu       sync.Mutex
	opening  bool
	openDone chan struct{}
	opened   bool
	closed   bool
	// closeDone closes once the one shutdown of the runtime finished and
	// closeErr holds the first error it met, so every Close call waits for the
	// same shutdown instead of reporting a stop that is still in flight.
	closeDone chan struct{}
	closeErr  error

	engine     hive.Engine
	broker     bee.Broker
	launcher   *orchestrator.SwarmLauncher
	sup        *orchestrator.Supervisor
	telemetry  *engineTelemetrySink
	events     *engineEventSink
	baseCtx    context.Context
	baseCancel context.CancelFunc
}

// New validates cfg and builds the runtime without opening anything yet, so a
// host can inspect a configuration error before it touches disk. Call Open to
// assemble the engine, the broker and the supervision tree.
func New(cfg Config) (*Runtime, error) {
	normalized, err := cfg.normalized()
	if err != nil {
		return nil, err
	}
	return &Runtime{cfg: normalized, now: normalized.Now}, nil
}

// Open assembles and opens a runtime in one call: New followed by Open.
func Open(ctx context.Context, cfg Config) (*Runtime, error) {
	rt, err := New(cfg)
	if err != nil {
		return nil, err
	}
	if err := rt.Open(ctx); err != nil {
		return nil, err
	}
	return rt, nil
}

// Open opens the HiveWork engine, builds the swarm broker with the direct-write
// sinks and starts the supervision tree.
//
// Opening an open runtime reports nil. A failure at any step closes what the
// earlier steps opened, so a failed assembly leaves neither a database handle nor a
// goroutine behind.
func (r *Runtime) Open(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	for r.opening {
		done := r.openDone
		r.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
		r.mu.Lock()
	}
	if r.closed {
		r.mu.Unlock()
		return ErrClosed
	}
	if r.opened {
		r.mu.Unlock()
		return nil
	}
	r.opening = true
	openDone := make(chan struct{})
	r.openDone = openDone
	r.mu.Unlock()

	finishOpen := func() {
		r.mu.Lock()
		r.opening = false
		r.openDone = nil
		close(openDone)
		r.mu.Unlock()
	}

	engine, err := r.cfg.EngineOpener(ctx, r.cfg.DBPath, r.engineOptions()...)
	if err != nil {
		finishOpen()
		return fmt.Errorf("runtime: open HiveWork: %w", err)
	}
	telemetry := newEngineTelemetrySink(engine, r.now)
	events := newEngineEventSink(engine, r.now)

	broker, err := r.cfg.BrokerBuilder(bee.Config{
		DataDir:           r.cfg.DataDir,
		MaxConcurrentBees: r.cfg.MaxConcurrentBees,
		MaxHeavyExec:      r.cfg.MaxHeavyExec,
		Now:               r.now,
		TelemetrySink:     telemetry,
		EventSink:         events,
	})
	if err != nil {
		_ = engine.Close()
		finishOpen()
		return fmt.Errorf("runtime: build swarm broker: %w", err)
	}

	baseCtx, baseCancel := context.WithCancel(ctx)
	launcher := orchestrator.NewSwarmLauncher(broker)
	private := r.cfg.Supervisor
	sup, err := orchestrator.NewSupervisor(baseCtx, orchestrator.Config{
		Work:               engine,
		Events:             events,
		Launcher:           launcher,
		Hosts:              private.Hosts,
		Now:                r.now,
		Bots:               private.Bots,
		DefaultProjectID:   private.DefaultProjectID,
		WorktreeRoot:       private.WorktreeRoot,
		MaxSessionFailures: private.MaxSessionFailures,
		MaxReviewRejects:   private.MaxReviewRejects,
		IdleTimeout:        private.IdleTimeout,
		MaxParallelRuns:    private.MaxParallelRuns,
		QuotaPollInterval:  private.QuotaPollInterval,
		WorkerModels:       private.WorkerModels,
		ReviewerModels:     private.ReviewerModels,
		TaskBudget:         private.TaskBudget,
		TaskQuota:          private.TaskQuota,
		ProjectQuota:       private.ProjectQuota,
		WorkspaceQuota:     private.WorkspaceQuota,
		Actor:              private.Actor,
	})
	if err != nil {
		baseCancel()
		_ = broker.Close(ctx)
		_ = engine.Close()
		finishOpen()
		return fmt.Errorf("runtime: start supervision tree: %w", err)
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		baseCancel()
		// The Close that beat this Open runs its own shutdown once Open is no
		// longer in flight, so this branch only has to stop what Open assembled,
		// and stop it with a context that cannot expire before the actors left:
		// closing the store under an actor is what keeps the database busy.
		_ = sup.Close(context.Background())
		_ = broker.Close(context.Background())
		telemetry.close()
		events.close()
		_ = engine.Close()
		finishOpen()
		return ErrClosed
	}
	r.engine = engine
	r.broker = broker
	r.launcher = launcher
	r.telemetry = telemetry
	r.events = events
	r.sup = sup
	r.baseCtx = baseCtx
	r.baseCancel = baseCancel
	r.opened = true
	r.opening = false
	r.openDone = nil
	close(openDone)
	r.mu.Unlock()
	return nil
}

// engineOptions reports the options the engine opener receives. An injected clock
// is forwarded, so the store and the supervision tree agree on the current time.
func (r *Runtime) engineOptions() []hive.Option {
	opts := append([]hive.Option(nil), r.cfg.EngineOptions...)
	if r.now != nil {
		opts = append(opts, hive.WithClock(clockFunc(r.now)))
	}
	return opts
}

// clockFunc adapts a clock function to the HiveWork Clock interface.
type clockFunc func() time.Time

// Now implements hive.Clock.
func (f clockFunc) Now() time.Time { return f() }

// Close stops the runtime in the order that keeps every in-flight run observable:
// the supervision tree stops dispatching and joins its actors, the broker stops
// every active bee, the sinks stop accepting writes and only then the HiveWork
// store closes.
//
// Close is idempotent: every call waits for the one shutdown of the runtime and
// reports its first error, while the shutdown still closed everything else.
//
// The shutdown deliberately does not run on the context of the caller. A caller
// whose context ends before the actors left gets the error of the context, and
// the shutdown keeps going: an actor of the tree is joined before the broker
// stops every bee, a waiter that records the end of a run is joined before the
// sinks stop accepting writes, and only then the HiveWork store closes. A caller
// that comes back later waits for that same shutdown. A cancel of the context the
// runtime was opened with stops the same actors, but only Close waits for them.
func (r *Runtime) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	done := r.closeDone
	if done == nil {
		done = make(chan struct{})
		r.closeDone = done
		r.closed = true
		plan := shutdownPlan{
			openDone:  r.openDone,
			opened:    r.opened,
			sup:       r.sup,
			broker:    r.broker,
			launcher:  r.launcher,
			telemetry: r.telemetry,
			events:    r.events,
			engine:    r.engine,
			cancel:    r.baseCancel,
		}
		r.opened = false
		r.mu.Unlock()
		go r.shutdown(done, plan)
	} else {
		r.mu.Unlock()
	}
	select {
	case <-done:
		r.mu.Lock()
		err := r.closeErr
		r.mu.Unlock()
		return err
	case <-ctx.Done():
		return fmt.Errorf("runtime: close did not finish: %w", ctx.Err())
	}
}

// treeGrace is how long the actors get to stop their own bees. After that the
// broker stops every bee, which also frees an actor that hangs on one, and the
// tree is joined then.
const treeGrace = 3 * time.Second

// shutdownPlan is what the first Close captured to stop the runtime.
type shutdownPlan struct {
	openDone  chan struct{}
	opened    bool
	sup       *orchestrator.Supervisor
	broker    bee.Broker
	launcher  *orchestrator.SwarmLauncher
	telemetry *engineTelemetrySink
	events    *engineEventSink
	engine    hive.Engine
	cancel    context.CancelFunc
}

// shutdown runs the one shutdown of a runtime and closes done when it finished.
// It waits for an Open in flight, stops the tree and the broker, and joins every
// actor and the run waiters of the launcher before the sinks stop and the store
// closes, so nothing writes into a closed database.
func (r *Runtime) shutdown(done chan struct{}, plan shutdownPlan) {
	var firstErr error
	record := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if plan.openDone != nil {
		<-plan.openDone
	}
	if plan.cancel != nil {
		plan.cancel()
	}
	if plan.opened {
		if plan.sup != nil {
			grace, stop := context.WithTimeout(context.Background(), treeGrace)
			_ = plan.sup.Close(grace)
			stop()
		}
		if plan.broker != nil {
			record(plan.broker.Close(context.Background()))
		}
		if plan.sup != nil {
			record(plan.sup.Close(context.Background()))
		}
		if plan.launcher != nil {
			record(plan.launcher.Wait(context.Background()))
		}
		if plan.telemetry != nil {
			plan.telemetry.close()
		}
		if plan.events != nil {
			plan.events.close()
		}
		if plan.engine != nil {
			record(plan.engine.Close())
		}
	}
	r.mu.Lock()
	r.closeErr = firstErr
	r.mu.Unlock()
	close(done)
}

// Engine reports the opened HiveWork engine, or nil before Open.
func (r *Runtime) Engine() hive.Engine {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.engine
}

// Broker reports the assembled swarm broker, or nil before Open.
func (r *Runtime) Broker() bee.Broker {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.broker
}

// Supervisor reports the supervision tree, or nil before Open.
func (r *Runtime) Supervisor() *orchestrator.Supervisor {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sup
}

// WorktreeRoot reports the directory the lead derives a task worktree below. An
// empty root leaves the derivation to the work item, which then works only in a
// checkout it names itself.
func (r *Runtime) WorktreeRoot() string { return r.cfg.Supervisor.WorktreeRoot }

// Matrix reports the ACP provider matrix the runtime knows.
func (r *Runtime) Matrix() *acp.Matrix { return r.cfg.Matrix }

// Firewall reports the capability broker firewall the runtime carries, if any.
func (r *Runtime) Firewall() *capbroker.Firewall { return r.cfg.Firewall }

// VirtualMCP reports the capability broker virtual MCP server the runtime carries,
// if any.
func (r *Runtime) VirtualMCP() *capbroker.VirtualMCP { return r.cfg.VirtualMCP }

// TelemetrySink reports the direct-write telemetry sink the broker was given. It
// is the same value that sits in the broker config, so a host can compare it or
// hand it to a bee it spawns itself.
func (r *Runtime) TelemetrySink() protocol.TelemetrySink {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.telemetry == nil {
		return nil
	}
	return r.telemetry
}

// EventSink reports the direct-write event sink the broker was given.
func (r *Runtime) EventSink() protocol.EventSink {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.events == nil {
		return nil
	}
	return r.events
}

// SubscribeEvents returns the in-process event stream of the runtime and the
// function that leaves it. The receive happens in the goroutine that emitted the
// event, so an observer sees a bee event without a file and without a poll loop.
//
// The returned cancel is idempotent. The channel is closed when the cancel runs or
// when the runtime closes, so a reader knows no further event will arrive.
func (r *Runtime) SubscribeEvents(buffer int) (<-chan protocol.Event, func(), error) {
	r.mu.Lock()
	sink := r.events
	closed := r.closed
	r.mu.Unlock()
	if closed || sink == nil {
		return nil, nil, ErrClosed
	}
	return sink.subscribe(buffer)
}

// Stats reports the counters of the two direct-write sinks.
func (r *Runtime) Stats() SinkStats {
	r.mu.Lock()
	telemetry, events := r.telemetry, r.events
	r.mu.Unlock()

	var out SinkStats
	if telemetry != nil {
		out = telemetry.stats()
	}
	if events != nil {
		eventStats := events.stats()
		out.EventWrites = eventStats.EventWrites
		out.EventFailures = eventStats.EventFailures
		out.EventMaxWriteMicros = eventStats.EventMaxWriteMicros
		out.Subscribers = eventStats.Subscribers
		out.Dropped = eventStats.Dropped
		if out.LastError == "" {
			out.LastError = eventStats.LastError
		}
	}
	return out
}
