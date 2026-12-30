package swarm

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/agent"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/codemode"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/worktree"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/dataroot"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/mcpclient"
)

// DefaultFinishedRunRetention is how many finished runs one broker keeps in
// memory for late Status queries when Config.FinishedRunRetention is zero.
const DefaultFinishedRunRetention = 128

// DefaultFinishedRunTTL is how long a finished run stays in memory when
// Config.FinishedRunTTL is zero.
const DefaultFinishedRunTTL = 30 * time.Minute

// Broker is the WorkBee 2.0 execution engine. It spawns worker and reviewer
// bees, reports their status, cancels them, lists the active bees and publishes
// its resource metrics. HoneyComb embeds it in process; the standalone CLI, ACP
// server and MCP server drive the same interface over stdio.
type Broker interface {
	// Spawn starts one bee and returns its handle without waiting for it.
	Spawn(ctx context.Context, spec RunSpec) (RunHandle, error)
	// Status reports the state of one run.
	Status(ctx context.Context, runID string) (RunStatus, error)
	// Cancel stops one active run. Unknown run ids report ErrRunNotFound.
	Cancel(ctx context.Context, runID string) error
	// Steer queues a steering instruction for an active run without
	// interrupting the step that is executing: the instruction reaches the
	// model after the tool results of the current step, so the run keeps every
	// result it already has and only changes direction. Unknown run ids report
	// ErrRunNotFound and a run that is not executing a session right now
	// reports ErrRunNotSteerable.
	Steer(ctx context.Context, runID string, text string) error
	// ListActive lists the runs that are queued or running.
	ListActive(ctx context.Context) ([]RunStatus, error)
	// Metrics reports the broker wide resource counters.
	Metrics() BrokerMetrics
	// Close cancels every active run, waits for them and releases the sinks.
	Close(ctx context.Context) error
}

// LLMFactory builds the model client of one bee.
type LLMFactory func(ctx context.Context, spec RunSpec) (llm.Client, error)

// RunnerFactory builds the sandbox runner of one bee. The runner enforces the
// path scope, the command presets and the read-only reviewer policy.
type RunnerFactory func(ctx context.Context, spec RunSpec) (*sandbox.Runner, error)

// MCPFactory connects and initializes one MCP server of a bee.
type MCPFactory func(ctx context.Context, spec protocol.MCPServerSpec) (*mcpclient.Client, error)

// Config configures a broker. Every zero value selects a documented default.
type Config struct {
	// MaxConcurrentBees is how many bees may execute at once. Zero selects
	// MaxConcurrentBees.
	MaxConcurrentBees int
	// MaxHeavyExec is how many heavy commands may execute at once. Zero selects
	// MaxHeavyExec.
	MaxHeavyExec int
	// DataDir enables the standalone file sinks: telemetry is appended to
	// <DataDir>/telemetry.jsonl and transcripts to <DataDir>/transcripts. Empty
	// disables them and records go to TelemetrySink and EventSink instead.
	//
	// A non-empty DataDir is also the data root of every bee the broker spawns:
	// unless a factory or CodemodeConfig overrides it, sandbox spills go to
	// <DataDir>/spill/sandbox and CodeMode spills to <DataDir>/spill/codemode.
	// A DataDir below an unmounted /Volumes/<name> volume is rejected by
	// NewBroker instead of writing to the system disk.
	DataDir string
	// TelemetrySink and EventSink are the default sinks of a run whose RunSpec
	// carries none. When they are nil and DataDir is set, the file sinks of
	// DataDir are used; when both are nil the records are dropped.
	TelemetrySink protocol.TelemetrySink
	EventSink     protocol.EventSink
	// MemoryProbe reports the free host memory. Nil selects DefaultMemoryProbe.
	MemoryProbe MemoryProbe
	// RAMLowWatermarkBytes is the free memory below which new bees are held
	// back. Zero selects DefaultRAMLowWatermarkBytes. A probe that reports an
	// error disables throttling instead of stalling the bee.
	RAMLowWatermarkBytes uint64
	// RAMPollInterval is how often the probe is re-read while a bee is held
	// back. Zero selects DefaultRAMPollInterval.
	RAMPollInterval time.Duration
	// FinishedRunRetention bounds how many finished runs the broker keeps in
	// memory for late Status queries. Every finished run pins its spec, its
	// final status and its transcript message, so a map without a bound grows
	// with every spawn of a long lived daemon. Zero selects
	// DefaultFinishedRunRetention and a negative value keeps every finished
	// run. Runs that are still queued or running are never pruned.
	FinishedRunRetention int
	// FinishedRunTTL bounds how long a finished run stays in memory. Zero
	// selects DefaultFinishedRunTTL and a negative value disables the age
	// based pruning.
	FinishedRunTTL time.Duration
	// LLMFactory builds the model client of a bee. Nil selects the environment
	// driven provider factory.
	LLMFactory LLMFactory
	// RunnerFactory builds the sandbox runner of a bee. Nil selects the default
	// sandbox policy factory.
	RunnerFactory RunnerFactory
	// MCPFactory connects an MCP server of a bee. Nil selects the stdio and HTTP
	// client of the mcpclient package.
	MCPFactory MCPFactory
	// CodemodeConfig bounds the CodeMode scripts of a bee. An empty SpillDir
	// falls back to <DataDir>/spill/codemode when DataDir is set and to the
	// codemode package default otherwise.
	CodemodeConfig codemode.Config
	// Now returns the current time. Nil selects time.Now.
	Now func() time.Time
}

// normalized applies the documented defaults.
func (c Config) normalized() Config {
	out := c
	if out.MaxConcurrentBees <= 0 {
		out.MaxConcurrentBees = MaxConcurrentBees
	}
	if out.MaxHeavyExec <= 0 {
		out.MaxHeavyExec = MaxHeavyExec
	}
	if out.MemoryProbe == nil {
		out.MemoryProbe = DefaultMemoryProbe()
	}
	if out.RAMLowWatermarkBytes == 0 {
		out.RAMLowWatermarkBytes = DefaultRAMLowWatermarkBytes
	}
	if out.RAMPollInterval <= 0 {
		out.RAMPollInterval = DefaultRAMPollInterval
	}
	if out.FinishedRunRetention == 0 {
		out.FinishedRunRetention = DefaultFinishedRunRetention
	}
	if out.FinishedRunTTL == 0 {
		out.FinishedRunTTL = DefaultFinishedRunTTL
	}
	if out.LLMFactory == nil {
		out.LLMFactory = defaultLLMFactory
	}
	// RunnerFactory stays nil here: NewBroker resolves the data root first and
	// then picks the default runner factory that spills below it.
	if out.MCPFactory == nil {
		out.MCPFactory = defaultMCPFactory
	}
	if out.Now == nil {
		out.Now = time.Now
	}
	out.DataDir = strings.TrimSpace(out.DataDir)
	return out
}

// HeavyExecRequest describes one heavy command routed through the broker exec
// semaphore.
type HeavyExecRequest struct {
	// Runner executes the command under its sandbox policy. It is required.
	Runner *sandbox.Runner
	// Args is the command and its arguments.
	Args []string
	// Env holds extra environment variables of the command.
	Env map[string]string
	// Dir is the working directory inside the sandbox worktree.
	Dir string
}

// LocalBroker is the in-process Broker implementation. It runs every bee in its
// own goroutine, bounds the concurrent bees by a slot semaphore, bounds the
// concurrent heavy commands by an ExecGate and holds new bees back while the
// free memory sits below the low watermark.
//
// LocalBroker is safe for concurrent use.
type LocalBroker struct {
	cfg Config
	now func() time.Time

	baseCtx   context.Context
	cancelAll context.CancelFunc

	beeSlots chan struct{}
	exec     *ExecGate

	telemetrySink protocol.TelemetrySink
	eventSink     protocol.EventSink
	ownedSinks    *FileSinks

	mu     sync.Mutex
	runs   map[string]*runState
	closed bool

	wg sync.WaitGroup

	startedAt time.Time

	activeBees     atomic.Int64
	queuedBees     atomic.Int64
	ramThrottleNs  atomic.Int64
	spawnedTotal   atomic.Int64
	completedTotal atomic.Int64
	failedTotal    atomic.Int64

	canceledTotal atomic.Int64
}

// NewBroker builds a broker from cfg. It resolves the data root before it
// creates anything, so a data root on an unmounted volume fails here instead of
// scattering files over the system disk.
func NewBroker(cfg Config) (*LocalBroker, error) {
	normalized := cfg.normalized()
	layout, err := dataroot.Resolve(normalized.DataDir)
	if err != nil {
		return nil, err
	}
	if normalized.RunnerFactory == nil {
		normalized.RunnerFactory = runnerFactoryFor(layout)
	}
	if spill := layout.CodemodeSpillDir(); spill != "" && strings.TrimSpace(normalized.CodemodeConfig.SpillDir) == "" {
		normalized.CodemodeConfig.SpillDir = spill
	}
	baseCtx, cancel := context.WithCancel(context.Background())

	local := &LocalBroker{
		cfg:           normalized,
		now:           normalized.Now,
		baseCtx:       baseCtx,
		cancelAll:     cancel,
		beeSlots:      make(chan struct{}, normalized.MaxConcurrentBees),
		exec:          NewExecGate(normalized.MaxHeavyExec),
		telemetrySink: normalized.TelemetrySink,
		eventSink:     normalized.EventSink,
		runs:          make(map[string]*runState),
		startedAt:     normalized.Now(),
	}

	if normalized.DataDir != "" && (local.telemetrySink == nil || local.eventSink == nil) {
		sinks, err := NewFileSinks(normalized.DataDir)
		if err != nil {
			cancel()
			return nil, err
		}
		local.ownedSinks = sinks
		if local.telemetrySink == nil {
			local.telemetrySink = sinks
		}
		if local.eventSink == nil {
			local.eventSink = sinks
		}
	}
	return local, nil
}

// DataDir reports the standalone data directory of the broker.
func (b *LocalBroker) DataDir() string { return b.cfg.DataDir }

// HeavyExec reports the heavy exec gate of the broker.
func (b *LocalBroker) HeavyExec() *ExecGate { return b.exec }

// MaxConcurrentBees reports the configured bee concurrency cap.
func (b *LocalBroker) MaxConcurrentBees() int { return b.cfg.MaxConcurrentBees }

// Spawn implements Broker. The bee runs asynchronously; use the returned handle
// to wait for it.
func (b *LocalBroker) Spawn(ctx context.Context, spec RunSpec) (RunHandle, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return RunHandle{}, err
		}
	}
	normalized, err := spec.normalized()
	if err != nil {
		return RunHandle{}, err
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return RunHandle{}, ErrBrokerClosed
	}
	if _, exists := b.runs[normalized.RunID]; exists {
		b.mu.Unlock()
		return RunHandle{}, fmt.Errorf("%w: %s", ErrDuplicateRun, normalized.RunID)
	}
	started := b.now()
	run := &runState{
		spec: normalized,
		done: make(chan struct{}),
		status: RunStatus{
			RunID:        normalized.RunID,
			ProjectID:    normalized.ProjectID,
			WorkID:       normalized.WorkID,
			Role:         normalized.Role,
			Model:        normalized.Model,
			State:        StateQueued,
			WorktreePath: normalized.WorktreePath,
			BranchName:   normalized.BranchName,
			StartedAt:    started,
		},
	}
	runCtx, cancel := context.WithCancel(b.baseCtx)
	run.cancel = cancel
	b.runs[normalized.RunID] = run
	b.spawnedTotal.Add(1)
	b.wg.Add(1)
	b.mu.Unlock()

	go b.execute(runCtx, run)

	return RunHandle{
		RunID:     normalized.RunID,
		State:     StateQueued,
		StartedAt: started,
		done:      run.done,
		broker:    b,
	}, nil
}

// Status implements Broker.
func (b *LocalBroker) Status(ctx context.Context, runID string) (RunStatus, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return RunStatus{}, err
		}
	}
	run, err := b.lookup(runID)
	if err != nil {
		return RunStatus{}, err
	}
	return run.snapshot(), nil
}

// Cancel implements Broker. Canceling a finished run is a no-op.
func (b *LocalBroker) Cancel(ctx context.Context, runID string) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	run, err := b.lookup(runID)
	if err != nil {
		return err
	}
	run.mu.Lock()
	terminal := run.status.State.Terminal()
	cancel := run.cancel
	run.mu.Unlock()
	if terminal || cancel == nil {
		return nil
	}
	cancel()
	return nil
}

// Steer implements Broker.
func (b *LocalBroker) Steer(ctx context.Context, runID string, text string) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	run, err := b.lookup(runID)
	if err != nil {
		return err
	}
	session := run.activeSession()
	if session == nil {
		return fmt.Errorf("%w: %s", ErrRunNotSteerable, runID)
	}
	if err := session.Steer(text); err != nil {
		return fmt.Errorf("swarm: steer run %s: %w", runID, err)
	}
	return nil
}

// ListActive implements Broker. The runs are ordered by start time and run id.
func (b *LocalBroker) ListActive(ctx context.Context) ([]RunStatus, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	b.mu.Lock()
	runs := make([]*runState, 0, len(b.runs))
	for _, run := range b.runs {
		runs = append(runs, run)
	}
	b.mu.Unlock()

	active := make([]RunStatus, 0, len(runs))
	for _, run := range runs {
		status := run.snapshot()
		if status.State.Terminal() {
			continue
		}
		active = append(active, status)
	}
	sort.Slice(active, func(i, j int) bool {
		if active[i].StartedAt.Equal(active[j].StartedAt) {
			return active[i].RunID < active[j].RunID
		}
		return active[i].StartedAt.Before(active[j].StartedAt)
	})
	return active, nil
}

// Metrics implements Broker.
func (b *LocalBroker) Metrics() BrokerMetrics {
	gate := b.exec.Snapshot()
	return BrokerMetrics{
		ActiveBees:               int(b.activeBees.Load()),
		QueuedBees:               int(b.queuedBees.Load()),
		MaxConcurrentBees:        b.cfg.MaxConcurrentBees,
		ExecSemaphoreInUse:       gate.InUse,
		ExecSemaphoreCapacity:    gate.Capacity,
		ExecSemaphoreQueued:      gate.Queued,
		ExecSemaphoreUtilization: gate.Utilization,
		ExecSemaphorePeak:        gate.Peak,
		ExecAcquires:             gate.Acquires,
		ExecQueueWaitMs:          gate.QueueWaitMs,
		ExecMaxQueueWaitMs:       gate.MaxQueueWaitMs,
		RAMThrottleMs:            b.ramThrottleNs.Load() / int64(time.Millisecond),
		RAMLowWatermark:          b.cfg.RAMLowWatermarkBytes,
		SpawnedTotal:             b.spawnedTotal.Load(),
		CompletedTotal:           b.completedTotal.Load(),
		FailedTotal:              b.failedTotal.Load(),
		CanceledTotal:            b.canceledTotal.Load(),
		UptimeMs:                 b.now().Sub(b.startedAt).Milliseconds(),
	}
}

// Close implements Broker. It cancels every active bee, waits for them until
// ctx is done and releases the file sinks. It is idempotent.
func (b *LocalBroker) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	b.mu.Unlock()

	b.cancelAll()

	done := make(chan struct{})
	go func() {
		b.wg.Wait()
		close(done)
	}()

	var waitErr error
	select {
	case <-done:
	case <-ctx.Done():
		waitErr = ctx.Err()
	}

	// Forget every run, finished or still unwinding: the broker is closed and
	// no caller can observe them anymore. The map is replaced instead of
	// emptied key by key so the old buckets are collected in one step.
	b.mu.Lock()
	b.runs = make(map[string]*runState)
	b.mu.Unlock()

	if b.ownedSinks != nil {
		if err := b.ownedSinks.Close(); err != nil && waitErr == nil {
			waitErr = err
		}
	}
	return waitErr
}

// Prune drops the finished runs that exceed the retention policy and reports
// how many runs it released. Queued and running bees are never pruned, so an
// active run stays observable through Status, Cancel and ListActive. Every bee
// that reaches its terminal state runs the same policy, so a long lived broker
// keeps a bounded run map even when nobody calls Prune.
func (b *LocalBroker) Prune() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pruneLocked()
}

// finishedRun is one pruning candidate: a finished run and the moment it ended.
type finishedRun struct {
	runID   string
	endedAt time.Time
}

// pruneLocked applies the retention policy to the run map. The caller holds
// b.mu.
func (b *LocalBroker) pruneLocked() int {
	if len(b.runs) == 0 {
		return 0
	}
	now := b.now()
	retention := b.cfg.FinishedRunRetention
	ttl := b.cfg.FinishedRunTTL

	pruned := 0
	finished := make([]finishedRun, 0, len(b.runs))
	for runID, run := range b.runs {
		endedAt, done := run.finished()
		if !done {
			// A queued or running bee is never pruned.
			continue
		}
		if ttl > 0 && !endedAt.IsZero() && now.Sub(endedAt) > ttl {
			delete(b.runs, runID)
			pruned++
			continue
		}
		finished = append(finished, finishedRun{runID: runID, endedAt: endedAt})
	}
	if retention < 0 || len(finished) <= retention {
		return pruned
	}
	// The oldest verdicts go first, ties broken by run id so the outcome is
	// stable across map iterations.
	sort.Slice(finished, func(i, j int) bool {
		if finished[i].endedAt.Equal(finished[j].endedAt) {
			return finished[i].runID < finished[j].runID
		}
		return finished[i].endedAt.Before(finished[j].endedAt)
	})
	for _, candidate := range finished[:len(finished)-retention] {
		delete(b.runs, candidate.runID)
		pruned++
	}
	return pruned
}

// ExecuteHeavy runs one heavy command under the shared exec semaphore. The
// queue wait is attributed to runID and counted in the broker metrics.
func (b *LocalBroker) ExecuteHeavy(ctx context.Context, runID string, req HeavyExecRequest) (sandbox.CommandResult, error) {
	if req.Runner == nil {
		return sandbox.CommandResult{}, fmt.Errorf("%w: runner is required", ErrInvalidSpec)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	permit, waited, err := b.exec.Acquire(ctx)
	if err != nil {
		return sandbox.CommandResult{}, err
	}
	defer permit.Release()
	b.recordExecWait(runID, waited)
	return req.Runner.Execute(ctx, req.Args, req.Env, req.Dir)
}

// recordExecWait attributes one permit queue wait to a run.
func (b *LocalBroker) recordExecWait(runID string, waited time.Duration) {
	if waited <= 0 {
		return
	}
	run, err := b.lookup(runID)
	if err != nil {
		return
	}
	run.execWaitNs.Add(waited.Nanoseconds())
}

// lookup resolves one run by id.
func (b *LocalBroker) lookup(runID string) (*runState, error) {
	trimmed := strings.TrimSpace(runID)
	if trimmed == "" {
		return nil, ErrRunNotFound
	}
	b.mu.Lock()
	run, ok := b.runs[trimmed]
	b.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrRunNotFound, trimmed)
	}
	return run, nil
}

// execute is the goroutine of one bee.
func (b *LocalBroker) execute(ctx context.Context, run *runState) {
	defer b.wg.Done()
	defer close(run.done)
	defer func() {
		if cancel := run.cancel; cancel != nil {
			cancel()
		}
	}()

	outcome, runErr := b.runBee(ctx, run)
	status := b.applyOutcome(run, outcome, runErr)
	// A bee that just reached its terminal state is the one event that grows
	// the run map, so the retention policy runs here.
	b.Prune()
	switch status.State {
	case StateCanceled:
		b.canceledTotal.Add(1)
	case StateFailed:
		b.failedTotal.Add(1)
	default:
		b.completedTotal.Add(1)
	}
}

// runBee holds one bee until it finished or ctx is done.
func (b *LocalBroker) runBee(ctx context.Context, run *runState) (*agent.Outcome, error) {
	if err := b.acquireBeeSlot(ctx, run); err != nil {
		return nil, err
	}
	defer b.releaseBeeSlot()

	if err := b.awaitMemory(ctx, run); err != nil {
		return nil, err
	}

	spec := run.spec
	run.setState(StateRunning)

	client, err := b.cfg.LLMFactory(ctx, spec)
	if err != nil {
		return nil, fmt.Errorf("swarm: build model client: %w", err)
	}
	runner, err := b.cfg.RunnerFactory(ctx, spec)
	if err != nil {
		if runner != nil {
			_ = runner.Close()
		}
		return nil, fmt.Errorf("swarm: build sandbox runner: %w", err)
	}
	if runner == nil {
		return nil, fmt.Errorf("swarm: build sandbox runner: factory returned nil runner")
	}
	defer func() { _ = runner.Close() }()
	mcpClients, err := b.connectMCP(ctx, spec)
	if err != nil {
		return nil, err
	}
	defer closeMCPClients(mcpClients)

	session, err := agent.NewSession(ctx, b.sessionConfig(run, beeDeps{
		client:     client,
		runner:     runner,
		mcpClients: mcpClients,
	}))
	if err != nil {
		return nil, fmt.Errorf("swarm: start bee session: %w", err)
	}
	// The live session is the handle Steer reaches through. It is dropped
	// before the session closes, so no steering reaches a closed session.
	run.setSession(session)
	defer func() {
		run.setSession(nil)
		_ = session.Close()
	}()
	outcome, err := session.Run(ctx)
	if err != nil {
		return outcome, fmt.Errorf("swarm: bee run failed: %w", err)
	}
	return outcome, nil
}

// beeDeps are the collaborators a bee session runs with.
type beeDeps struct {
	client     llm.Client
	runner     *sandbox.Runner
	mcpClients []*mcpclient.Client
}

// sessionConfig builds the agent configuration of one bee from its spec, the
// collaborators its factories built and the broker defaults. The CodeMode
// configuration carries the spill directory NewBroker derived from the data
// root, so a bee keeps its script spills next to the sandbox spills.
func (b *LocalBroker) sessionConfig(run *runState, deps beeDeps) agent.Config {
	spec := run.spec
	ctx := context.Background()
	git := worktree.CLIGit{}
	remote := "origin"
	dir := strings.TrimSpace(spec.WorktreePath)
	branch := strings.TrimSpace(spec.BranchName)
	// The base branch stays empty here: resolving it can reach the network
	// (git ls-remote), which must not happen while a worker starts. The
	// publishPr and syncBase tools resolve it with their own context when
	// they really need it, and an unresolvable default is reported instead
	// of being guessed as main.
	base := ""
	if dir != "" && branch == "" {
		if current, err := worktree.CurrentBranch(ctx, git, dir); err == nil {
			branch = current
		}
	}
	return agent.Config{
		Role:            spec.Role,
		Model:           spec.Model,
		LLM:             deps.client,
		Sandbox:         deps.runner,
		CodemodeConfig:  b.cfg.CodemodeConfig,
		RunID:           spec.RunID,
		SessionID:       spec.RunID,
		ProjectID:       spec.ProjectID,
		WorkID:          spec.WorkID,
		Harness:         Name,
		HarnessVersion:  Version,
		RepoRoot:        dir,
		WorktreePath:    spec.WorktreePath,
		Remote:          remote,
		BaseBranch:      base,
		HeadBranch:      branch,
		Git:             git,
		PRClient:        worktree.GhCLIClient{Dir: dir, Remote: remote, Git: git},
		ScopePaths:      append([]string(nil), spec.ScopePaths...),
		Goal:            goalOf(spec.Prompt),
		Instructions:    spec.Prompt,
		InitialMessages: append([]llm.Message(nil), spec.InitialMessages...),
		OnCheckpoint:    spec.OnCheckpoint,
		Careful:         agent.CarefulConfig{Enabled: spec.Careful},
		Limits: agent.Limits{
			MaxSteps:       spec.Budget.MaxSteps,
			TimeLimit:      spec.Budget.TimeLimit,
			MaxTotalTokens: spec.Budget.MaxTotalTokens,
			MaxCostUSD:     spec.Budget.MaxCostUSD,
		},
		Telemetry: &runTelemetrySink{broker: b, run: run, next: b.telemetryFor(spec)},
		Events:    b.eventsFor(spec),
		MCP:       deps.mcpClients,
		Now:       b.cfg.Now,
	}
}

// acquireBeeSlot waits for a free bee slot and marks the run as running.
func (b *LocalBroker) acquireBeeSlot(ctx context.Context, run *runState) error {
	select {
	case b.beeSlots <- struct{}{}:
		b.activeBees.Add(1)
		return nil
	default:
	}

	b.queuedBees.Add(1)
	defer b.queuedBees.Add(-1)

	select {
	case b.beeSlots <- struct{}{}:
		b.activeBees.Add(1)
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// releaseBeeSlot returns the bee slot of a finished run.
func (b *LocalBroker) releaseBeeSlot() {
	<-b.beeSlots
	b.activeBees.Add(-1)
}

// awaitMemory holds the bee back while the free memory sits below the low
// watermark. Every millisecond spent waiting is counted as ram throttle time.
func (b *LocalBroker) awaitMemory(ctx context.Context, run *runState) error {
	watermark := b.cfg.RAMLowWatermarkBytes
	if watermark == 0 || b.cfg.MemoryProbe == nil {
		return nil
	}
	for {
		available, err := b.cfg.MemoryProbe()
		if err != nil {
			// A probe that cannot report disables throttling instead of
			// stalling the bee.
			return nil
		}
		if available >= watermark {
			return nil
		}
		started := time.Now()
		select {
		case <-ctx.Done():
			b.recordRAMThrottle(run, started)
			return ctx.Err()
		case <-time.After(b.cfg.RAMPollInterval):
		}
		b.recordRAMThrottle(run, started)
	}
}

// recordRAMThrottle adds the elapsed throttle time to the run and the broker.
func (b *LocalBroker) recordRAMThrottle(run *runState, started time.Time) {
	if started.IsZero() {
		return
	}
	waited := time.Since(started)
	if waited <= 0 {
		return
	}
	b.ramThrottleNs.Add(waited.Nanoseconds())
	if run != nil {
		run.ramThrottleNs.Add(waited.Nanoseconds())
	}
}

// applyOutcome folds the agent outcome into the run status.
func (b *LocalBroker) applyOutcome(run *runState, outcome *agent.Outcome, runErr error) RunStatus {
	status := run.snapshot()
	ended := b.now()
	status.EndedAt = &ended
	status.DurationMs = ended.Sub(status.StartedAt).Milliseconds()
	if status.DurationMs < 0 {
		status.DurationMs = 0
	}
	if outcome != nil {
		status.StopReason = outcome.StopReason
		status.StopDetail = outcome.StopDetail
		status.Steps = outcome.Steps
		status.FinalMessage = outcome.FinalMessage
		status.ModifiedFiles = append([]string(nil), outcome.ModifiedFiles...)
		status.InputTokens = outcome.Telemetry.InputTokens
		status.OutputTokens = outcome.Telemetry.OutputTokens
		status.EstimatedCostUSD = outcome.Telemetry.EstimatedCostUSD
	}

	switch {
	case runErr != nil && errors.Is(runErr, context.Canceled):
		status.State = StateCanceled
		status.Error = runErr.Error()
	case runErr != nil:
		status.State = StateFailed
		status.Error = runErr.Error()
	case outcome != nil && outcome.StopReason == agent.StopCanceled:
		status.State = StateCanceled
	case outcome != nil && outcome.StopReason == agent.StopError:
		status.State = StateFailed
		if status.Error == "" {
			status.Error = outcome.StopDetail
		}
	default:
		status.State = StateCompleted
	}

	run.finish(status)
	return status
}

// telemetryFor resolves the telemetry sink of one run.
func (b *LocalBroker) telemetryFor(spec RunSpec) protocol.TelemetrySink {
	if spec.TelemetrySink != nil {
		return spec.TelemetrySink
	}
	return b.telemetrySink
}

// eventsFor resolves the event sink of one run.
func (b *LocalBroker) eventsFor(spec RunSpec) protocol.EventSink {
	if spec.EventSink != nil {
		return spec.EventSink
	}
	return b.eventSink
}

// connectMCP connects every MCP server the bee may call.
func (b *LocalBroker) connectMCP(ctx context.Context, spec RunSpec) ([]*mcpclient.Client, error) {
	if len(spec.MCPServers) == 0 {
		return nil, nil
	}
	clients := make([]*mcpclient.Client, 0, len(spec.MCPServers))
	for _, serverSpec := range spec.MCPServers {
		client, err := b.cfg.MCPFactory(ctx, serverSpec)
		if err != nil {
			closeMCPClients(clients)
			return nil, fmt.Errorf("swarm: connect MCP server %q: %w", serverSpec.Name, err)
		}
		clients = append(clients, client)
	}
	return clients, nil
}

// closeMCPClients releases every connected MCP client.
func closeMCPClients(clients []*mcpclient.Client) {
	for _, client := range clients {
		if client != nil {
			_ = client.Close()
		}
	}
}

// goalOf reduces a prompt to the short task statement kept in compaction
// summaries.
func goalOf(prompt string) string {
	const maxGoalBytes = 200
	firstLine := strings.TrimSpace(prompt)
	if index := strings.IndexAny(firstLine, "\r\n"); index >= 0 {
		firstLine = strings.TrimSpace(firstLine[:index])
	}
	if len(firstLine) > maxGoalBytes {
		return firstLine[:maxGoalBytes]
	}
	return firstLine
}

// runState is the mutable state of one bee.
type runState struct {
	spec RunSpec

	mu         sync.Mutex
	status     RunStatus
	finishedAt time.Time
	cancel     context.CancelFunc
	// session is the live agent session of the run, the handle Steer reaches
	// through. It is nil while the run is queued and once the bee finished.
	session *agent.Session

	done chan struct{}

	execWaitNs    atomic.Int64
	ramThrottleNs atomic.Int64
	telemetry     *protocol.RunTelemetry
}

// snapshot returns the current status with the live broker counters applied.
func (r *runState) snapshot() RunStatus {
	r.mu.Lock()
	status := r.status
	if status.ModifiedFiles != nil {
		status.ModifiedFiles = append([]string(nil), status.ModifiedFiles...)
	}
	r.mu.Unlock()
	status.ExecQueueWaitMs = r.execWaitMs()
	status.RAMThrottleMs = r.ramThrottleMs()
	return status
}

// setSession stores the live session of the run. It is called with nil once
// the session ended, so a later Steer reports the run as not steerable.
func (r *runState) setSession(session *agent.Session) {
	r.mu.Lock()
	r.session = session
	r.mu.Unlock()
}

// activeSession reports the live session of the run, or nil when the run is not
// executing one right now.
func (r *runState) activeSession() *agent.Session {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status.State.Terminal() {
		return nil
	}
	return r.session
}

// setState moves the run to a new lifecycle state.
func (r *runState) setState(state RunState) {
	r.mu.Lock()
	if !r.status.State.Terminal() {
		r.status.State = state
	}
	r.mu.Unlock()
}

// finish stores the terminal status of the run.
func (r *runState) finish(status RunStatus) {
	r.mu.Lock()
	status.ExecQueueWaitMs = r.execWaitNs.Load() / int64(time.Millisecond)
	status.RAMThrottleMs = r.ramThrottleNs.Load() / int64(time.Millisecond)
	r.status = status
	if status.EndedAt != nil {
		r.finishedAt = *status.EndedAt
	}
	r.mu.Unlock()
}

// finished reports the moment the run reached its terminal state. It reports
// false while the bee is still queued or running.
func (r *runState) finished() (time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.status.State.Terminal() {
		return time.Time{}, false
	}
	if r.finishedAt.IsZero() && r.status.EndedAt != nil {
		return *r.status.EndedAt, true
	}
	return r.finishedAt, true
}

// setTelemetry stores the final run record once.
func (r *runState) setTelemetry(rec protocol.RunTelemetry) {
	copied := rec
	r.mu.Lock()
	if r.telemetry == nil {
		r.telemetry = &copied
	}
	r.mu.Unlock()
}

// Telemetry reports the final run record, when one was recorded.
func (r *runState) Telemetry() *protocol.RunTelemetry {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.telemetry == nil {
		return nil
	}
	copied := *r.telemetry
	return &copied
}

// execWaitMs reports the heavy exec queue wait of the run in milliseconds.
func (r *runState) execWaitMs() int64 { return r.execWaitNs.Load() / int64(time.Millisecond) }

// ramThrottleMs reports the memory throttle wait of the run in milliseconds.
func (r *runState) ramThrottleMs() int64 { return r.ramThrottleNs.Load() / int64(time.Millisecond) }

// runTelemetrySink merges the broker side counters of a run into the record the
// agent produced and forwards it to the configured sink.
type runTelemetrySink struct {
	broker *LocalBroker
	run    *runState
	next   protocol.TelemetrySink
}

// RecordTelemetry implements protocol.TelemetrySink.
func (s *runTelemetrySink) RecordTelemetry(ctx context.Context, rec protocol.RunTelemetry) error {
	rec.ExecQueueWaitMs += s.run.execWaitMs()
	rec.RAMThrottleMs += s.run.ramThrottleMs()
	if s.next != nil {
		if err := s.next.RecordTelemetry(ctx, rec); err != nil {
			return err
		}
	}
	s.run.setTelemetry(rec)
	return nil
}
