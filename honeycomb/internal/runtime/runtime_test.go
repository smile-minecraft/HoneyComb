package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// testTimeout bounds every wait of the suite.
const testTimeout = 5 * time.Second

// testContext builds the bounded context of one test call.
func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	t.Cleanup(cancel)
	return ctx
}

// recordingEngine wraps a real HiveWork engine and records the writes the direct
// sinks hand it, so a test can prove that the write happened in the calling
// goroutine instead of through a relay file or a poll loop.
type recordingEngine struct {
	engine.Engine

	mu        sync.Mutex
	telemetry []protocol.RunTelemetry
	summaries []engine.IngestSummary
	chunks    []protocol.TranscriptChunk
	ctxErrs   []error
}

// IngestTelemetry records the run record and forwards it to the real engine.
func (e *recordingEngine) IngestTelemetry(ctx context.Context, rec protocol.RunTelemetry) (engine.IngestSummary, error) {
	summary, err := e.Engine.IngestTelemetry(ctx, rec)

	e.mu.Lock()
	e.telemetry = append(e.telemetry, rec)
	e.summaries = append(e.summaries, summary)
	e.ctxErrs = append(e.ctxErrs, ctx.Err())
	e.mu.Unlock()
	return summary, err
}

// AppendTranscript records the chunk and forwards it to the real engine.
func (e *recordingEngine) AppendTranscript(ctx context.Context, chunk protocol.TranscriptChunk) error {
	err := e.Engine.AppendTranscript(ctx, chunk)

	e.mu.Lock()
	e.chunks = append(e.chunks, chunk)
	e.ctxErrs = append(e.ctxErrs, ctx.Err())
	e.mu.Unlock()
	return err
}

// records reports the recorded run telemetry and transcript chunks.
func (e *recordingEngine) records() ([]protocol.RunTelemetry, []protocol.TranscriptChunk) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]protocol.RunTelemetry(nil), e.telemetry...), append([]protocol.TranscriptChunk(nil), e.chunks...)
}

// summariesOf reports the ingest summaries of the recorded runs.
func (e *recordingEngine) summariesOf() []engine.IngestSummary {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]engine.IngestSummary(nil), e.summaries...)
}

// contextErrors reports the state of the context each write carried.
func (e *recordingEngine) contextErrors() []error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]error(nil), e.ctxErrs...)
}

// stubBroker is an injectable swarm broker. It records the configuration the
// runtime built it with and, on Spawn, reports through exactly the sinks a real
// bee uses.
type stubBroker struct {
	cfg swarm.Config

	mu      sync.Mutex
	spawned []swarm.RunSpec
	closed  int
}

// Spawn reports one step event and one telemetry record through the sinks of the
// broker configuration and returns the handle of the run.
func (b *stubBroker) Spawn(ctx context.Context, spec swarm.RunSpec) (swarm.RunHandle, error) {
	b.mu.Lock()
	b.spawned = append(b.spawned, spec)
	b.mu.Unlock()

	payload, err := json.Marshal(map[string]any{"runId": spec.RunID, "step": 1, "text": "reading the work item"})
	if err != nil {
		return swarm.RunHandle{}, err
	}
	if err := b.cfg.EventSink.EmitEvent(ctx, protocol.Event{
		EventID:   spec.RunID + "-step-1",
		ProjectID: spec.ProjectID,
		WorkID:    spec.WorkID,
		SessionID: spec.RunID,
		Kind:      "bee.step",
		Actor:     string(spec.Role),
		Payload:   payload,
		CreatedAt: b.cfg.Now().UTC(),
	}); err != nil {
		return swarm.RunHandle{}, err
	}
	ended := b.cfg.Now().UTC()
	if err := b.cfg.TelemetrySink.RecordTelemetry(ctx, protocol.RunTelemetry{
		RunID:            spec.RunID,
		SessionID:        spec.RunID,
		ProjectID:        spec.ProjectID,
		WorkID:           spec.WorkID,
		WorktreePath:     spec.WorktreePath,
		Model:            spec.Model,
		Role:             string(spec.Role),
		StartedAt:        ended,
		EndedAt:          &ended,
		StopReason:       "end_turn",
		Steps:            1,
		MaxSteps:         spec.Budget.MaxSteps,
		InputTokens:      1200,
		OutputTokens:     300,
		EstimatedCostUSD: 0.02,
	}); err != nil {
		return swarm.RunHandle{}, err
	}
	return swarm.RunHandle{RunID: spec.RunID, State: swarm.StateCompleted, StartedAt: ended}, nil
}

// Status reports the state of a spawned run.
func (b *stubBroker) Status(ctx context.Context, runID string) (swarm.RunStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, spec := range b.spawned {
		if spec.RunID == runID {
			return swarm.RunStatus{RunID: runID, State: swarm.StateCompleted}, nil
		}
	}
	return swarm.RunStatus{}, swarm.ErrRunNotFound
}

// Cancel stops one run.
func (b *stubBroker) Cancel(ctx context.Context, runID string) error      { return nil }
func (b *stubBroker) Steer(ctx context.Context, runID, text string) error { return nil }

// ListActive reports the runs that are still active.
func (b *stubBroker) ListActive(ctx context.Context) ([]swarm.RunStatus, error) { return nil, nil }

// Metrics reports the broker counters.
func (b *stubBroker) Metrics() swarm.BrokerMetrics { return swarm.BrokerMetrics{} }

// Close reports the broker as closed.
func (b *stubBroker) Close(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed++
	return nil
}

// spawns reports the specs the broker was asked to run.
func (b *stubBroker) spawns() []swarm.RunSpec {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]swarm.RunSpec(nil), b.spawned...)
}

// baseSpec is the run specification the tests spawn.
func baseSpec(worktree string) swarm.RunSpec {
	return swarm.RunSpec{
		RunID:        "run-1",
		ProjectID:    "proj-1",
		WorkID:       "work-1",
		Role:         protocol.RoleWorker,
		Model:        "claude-sonnet-4-5",
		Prompt:       "implement the work item",
		WorktreePath: worktree,
		ScopePaths:   []string{"honeycomb/internal/runtime/**"},
		Budget:       swarm.BudgetSpec{MaxSteps: 40},
	}
}

// TestInspectReportsTheIntegratedModules pins the library description the host
// prints: the compatible Summary and the modules the runtime assembles.
func TestInspectReportsTheIntegratedModules(t *testing.T) {
	summary := Inspect()
	if summary.Protocol != protocol.Version {
		t.Errorf("Protocol = %q, want %q", summary.Protocol, protocol.Version)
	}
	if summary.HiveWork != engine.Describe().Name {
		t.Errorf("HiveWork = %q, want %q", summary.HiveWork, engine.Describe().Name)
	}
	if summary.WorkBee != swarm.Describe().Name {
		t.Errorf("WorkBee = %q, want %q", summary.WorkBee, swarm.Describe().Name)
	}
	if summary.Protocol == "" || summary.HiveWork == "" || summary.WorkBee == "" {
		t.Errorf("Summary = %+v, want the three assembled modules named", summary)
	}
}

// TestNewRejectsAMissingDatabasePath pins that a runtime without a store path is
// refused before it touches disk.
func TestNewRejectsAMissingDatabasePath(t *testing.T) {
	if _, err := New(Config{}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("New() error = %v, want %v", err, ErrInvalidConfig)
	}
	if _, err := Open(testContext(t), Config{EngineOptions: nil}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("Open() error = %v, want %v", err, ErrInvalidConfig)
	}
}

// TestOpenAssemblesEngineBrokerAndSupervisorInProcess pins the in-process
// assembly: one HiveWork store, one swarm broker and one supervision tree in the
// same process, with no relay file left on disk.
func TestOpenAssemblesEngineBrokerAndSupervisorInProcess(t *testing.T) {
	ctx := testContext(t)
	root := t.TempDir()
	dbPath := filepath.Join(root, "hivework.db")
	dataDir := filepath.Join(root, "broker")
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		t.Fatalf("MkdirAll() = %v", err)
	}

	rt, err := Open(ctx, Config{
		DBPath:  dbPath,
		DataDir: dataDir,
		Supervisor: SupervisorConfig{
			DefaultProjectID: "proj-1",
			WorktreeRoot:     filepath.Join(root, "worktrees"),
		},
	})
	if err != nil {
		t.Fatalf("Open() = %v", err)
	}
	t.Cleanup(func() { _ = rt.Close(context.Background()) })

	if rt.Engine() == nil {
		t.Fatal("Engine() is nil, want the HiveWork store")
	}
	if rt.Broker() == nil {
		t.Fatal("Broker() is nil, want the swarm broker")
	}
	if _, ok := rt.Broker().(*swarm.LocalBroker); !ok {
		t.Errorf("Broker() = %T, want the local in-process broker", rt.Broker())
	}
	if rt.Supervisor() == nil {
		t.Fatal("Supervisor() is nil, want the supervision tree")
	}
	if rt.Matrix() == nil || rt.Matrix().Len() == 0 {
		t.Error("Matrix() is empty, want the ACP provider matrix")
	}
	if rt.TelemetrySink() == nil || rt.EventSink() == nil {
		t.Fatal("the runtime did not expose its direct write sinks")
	}
	if rt.Stats().TelemetryWrites != 0 || rt.Stats().EventWrites != 0 {
		t.Errorf("Stats() = %+v, want a fresh runtime with no writes", rt.Stats())
	}

	// The engine assembles HiveWork in the same process: a domain can be created
	// through the engine the runtime opened.
	if _, err := rt.Engine().EnsureDomain(ctx, engine.EnsureDomainInput{Slug: "work", Name: "Work"}); err != nil {
		t.Fatalf("EnsureDomain() = %v", err)
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("stat the database: %v", err)
	}

	// The broker keeps no relay file: its data directory stays empty because the
	// runtime injected its own sinks.
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		t.Fatalf("ReadDir() = %v", err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Errorf("data directory holds %v, want no relay file", names)
	}

	// Opening twice keeps the assembled pieces.
	engineBefore := rt.Engine()
	if err := rt.Open(ctx); err != nil {
		t.Fatalf("second Open() = %v", err)
	}
	if rt.Engine() != engineBefore {
		t.Error("second Open() replaced the engine, want the assembled one")
	}
}

// TestDirectSinksWriteIntoHiveWorkWithoutARelayFile pins the zero latency path:
// the record and the event a bee reports are in HiveWork before the call that
// reported them returns, and a live subscriber receives the event in the same
// goroutine.
func TestDirectSinksWriteIntoHiveWorkWithoutARelayFile(t *testing.T) {
	ctx := testContext(t)
	root := t.TempDir()
	dbPath := filepath.Join(root, "hivework.db")

	var recording *recordingEngine
	opener := func(ctx context.Context, path string, opts ...engine.Option) (engine.Engine, error) {
		opened, err := engine.Open(ctx, path, opts...)
		if err != nil {
			return nil, err
		}
		recording = &recordingEngine{Engine: opened}
		return recording, nil
	}
	var captured swarm.Config
	broker := &stubBroker{}
	builder := func(cfg swarm.Config) (swarm.Broker, error) {
		captured = cfg
		broker.cfg = cfg
		return broker, nil
	}

	now := time.Date(2025, 3, 1, 9, 0, 0, 0, time.UTC)
	rt, err := Open(ctx, Config{
		DBPath:        dbPath,
		Now:           func() time.Time { return now },
		EngineOpener:  opener,
		BrokerBuilder: builder,
		Supervisor:    SupervisorConfig{DefaultProjectID: "proj-1"},
	})
	if err != nil {
		t.Fatalf("Open() = %v", err)
	}
	t.Cleanup(func() { _ = rt.Close(context.Background()) })

	if captured.TelemetrySink == nil || captured.EventSink == nil {
		t.Fatal("the broker was built without the direct write sinks")
	}
	if captured.TelemetrySink != rt.TelemetrySink() {
		t.Error("the broker got a telemetry sink the runtime does not own")
	}
	if captured.EventSink != rt.EventSink() {
		t.Error("the broker got an event sink the runtime does not own")
	}
	if captured.DataDir != "" {
		t.Errorf("broker DataDir = %q, want the empty default so no relay file is built", captured.DataDir)
	}

	events, unsubscribe, err := rt.SubscribeEvents(4)
	if err != nil {
		t.Fatalf("SubscribeEvents() = %v", err)
	}
	defer unsubscribe()

	// Telemetry goes straight into the store: no sleep and no poll loop.
	ended := now
	record := protocol.RunTelemetry{
		RunID:            "run-1",
		SessionID:        "sess-1",
		ProjectID:        "proj-1",
		WorkID:           "work-1",
		Model:            "claude-sonnet-4-5",
		Role:             protocol.RunRoleWorker,
		StartedAt:        now,
		EndedAt:          &ended,
		StopReason:       "end_turn",
		Steps:            3,
		MaxSteps:         40,
		InputTokens:      1200,
		OutputTokens:     300,
		EstimatedCostUSD: 0.02,
	}
	if err := rt.TelemetrySink().RecordTelemetry(ctx, record); err != nil {
		t.Fatalf("RecordTelemetry() = %v", err)
	}
	telemetry, chunks := recording.records()
	if len(telemetry) != 1 {
		t.Fatalf("the engine received %d run records right after the write, want 1", len(telemetry))
	}
	if telemetry[0].RunID != "run-1" || telemetry[0].InputTokens != 1200 {
		t.Errorf("recorded = %+v, want the reported run", telemetry[0])
	}
	summaries := recording.summariesOf()
	if len(summaries) != 1 || !summaries[0].Created {
		t.Errorf("ingest summaries = %+v, want the run created in HiveWork", summaries)
	}
	if len(chunks) != 0 {
		t.Errorf("the telemetry write appended %d transcript chunks, want none", len(chunks))
	}

	// An event is mirrored into the transcript store and handed to the live
	// subscriber before EmitEvent returns.
	payload, err := json.Marshal(map[string]any{"runId": "run-1", "step": 2})
	if err != nil {
		t.Fatalf("Marshal() = %v", err)
	}
	event := protocol.Event{
		EventID:   "run-1-step-2",
		ProjectID: "proj-1",
		WorkID:    "work-1",
		SessionID: "sess-1",
		Kind:      "bee.step",
		Actor:     protocol.RunRoleWorker,
		Payload:   payload,
		CreatedAt: now,
	}
	if err := rt.EventSink().EmitEvent(ctx, event); err != nil {
		t.Fatalf("EmitEvent() = %v", err)
	}

	select {
	case got := <-events:
		if got.EventID != "run-1-step-2" {
			t.Errorf("subscriber received %+v, want the emitted event", got)
		}
	default:
		t.Fatal("the subscriber did not receive the event before EmitEvent returned")
	}

	stored, err := rt.Engine().ListTranscripts(ctx, engine.TranscriptListInput{SessionID: "sess-1", Limit: 10})
	if err != nil {
		t.Fatalf("ListTranscripts() = %v", err)
	}
	if len(stored) != 1 {
		t.Fatalf("stored transcripts = %d, want the mirrored event", len(stored))
	}
	row := stored[0]
	if row.Source != "bee.step" || row.Role != protocol.RunRoleWorker {
		t.Errorf("row = %+v, want the event kind and actor", row)
	}
	if row.Content != string(payload) {
		t.Errorf("row.Content = %q, want the event payload", row.Content)
	}
	if row.WorkID != "work-1" || row.ProjectID != "proj-1" {
		t.Errorf("row = %+v, want the event attribution", row)
	}

	stats := rt.Stats()
	if stats.TelemetryWrites != 1 || stats.EventWrites != 1 {
		t.Errorf("Stats() = %+v, want one telemetry and one event write", stats)
	}
	if stats.TelemetryFailures != 0 || stats.EventFailures != 0 || stats.LastError != "" {
		t.Errorf("Stats() = %+v, want a clean write record", stats)
	}
	if stats.Subscribers != 1 || stats.Dropped != 0 {
		t.Errorf("Stats() = %+v, want the live subscriber served without a drop", stats)
	}

	// The mirror is detached from the caller context, so a cancel in the
	// publishing goroutine cannot drop an event the store still has to see.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := rt.EventSink().EmitEvent(canceled, protocol.Event{
		EventID:   "run-1-step-3",
		ProjectID: "proj-1",
		SessionID: "sess-1",
		Kind:      "bee.step",
		Actor:     protocol.RunRoleWorker,
		Payload:   json.RawMessage(`{"step":3}`),
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("EmitEvent() with a canceled context = %v", err)
	}
	for i, ctxErr := range recording.contextErrors() {
		if ctxErr != nil {
			t.Errorf("write %d reached the engine with ctx error %v, want a detached context", i, ctxErr)
		}
	}
	if got := rt.Stats().EventWrites; got != 2 {
		t.Errorf("EventWrites = %d, want the canceled caller to still be stored", got)
	}
}

// TestSpawnReportsStraightIntoHiveWork pins the assembled data path end to end:
// a run spawned on the runtime broker reports its step event and its run record,
// and both are in HiveWork before the spawn call returns, with a live subscriber
// already holding the event.
func TestSpawnReportsStraightIntoHiveWork(t *testing.T) {
	ctx := testContext(t)
	root := t.TempDir()
	dbPath := filepath.Join(root, "hivework.db")
	worktree := filepath.Join(root, "worktree")

	var recording *recordingEngine
	opener := func(ctx context.Context, path string, opts ...engine.Option) (engine.Engine, error) {
		opened, err := engine.Open(ctx, path, opts...)
		if err != nil {
			return nil, err
		}
		recording = &recordingEngine{Engine: opened}
		return recording, nil
	}
	broker := &stubBroker{}
	now := time.Date(2025, 3, 1, 9, 0, 0, 0, time.UTC)

	rt, err := Open(ctx, Config{
		DBPath:       dbPath,
		Now:          func() time.Time { return now },
		EngineOpener: opener,
		BrokerBuilder: func(cfg swarm.Config) (swarm.Broker, error) {
			broker.cfg = cfg
			return broker, nil
		},
		Supervisor: SupervisorConfig{DefaultProjectID: "proj-1"},
	})
	if err != nil {
		t.Fatalf("Open() = %v", err)
	}
	t.Cleanup(func() { _ = rt.Close(context.Background()) })

	events, unsubscribe, err := rt.SubscribeEvents(8)
	if err != nil {
		t.Fatalf("SubscribeEvents() = %v", err)
	}
	defer unsubscribe()

	handle, err := rt.Broker().Spawn(ctx, baseSpec(worktree))
	if err != nil {
		t.Fatalf("Spawn() = %v", err)
	}
	if handle.RunID != "run-1" {
		t.Fatalf("Spawn() run id = %q, want run-1", handle.RunID)
	}
	if spawns := broker.spawns(); len(spawns) != 1 || spawns[0].WorktreePath != worktree {
		t.Errorf("broker received %+v, want the run spec", spawns)
	}

	// The run record is queryable in HiveWork the moment Spawn returns.
	telemetry, chunks := recording.records()
	if len(telemetry) != 1 {
		t.Fatalf("run records = %d, want the finished run", len(telemetry))
	}
	if telemetry[0].RunID != "run-1" || telemetry[0].Role != protocol.RunRoleWorker {
		t.Errorf("record = %+v, want the spawned run", telemetry[0])
	}
	if telemetry[0].WorktreePath != worktree {
		t.Errorf("record worktree = %q, want %q", telemetry[0].WorktreePath, worktree)
	}
	if len(chunks) != 1 {
		t.Fatalf("transcript chunks = %d, want the mirrored step event", len(chunks))
	}
	if chunks[0].Source != "bee.step" || !strings.Contains(chunks[0].Content, "reading the work item") {
		t.Errorf("chunk = %+v, want the step event", chunks[0])
	}

	select {
	case got := <-events:
		if got.EventID != "run-1-step-1" || got.Kind != "bee.step" {
			t.Errorf("subscriber received %+v, want the step event", got)
		}
	default:
		t.Fatal("the subscriber did not receive the step event")
	}

	rows, err := rt.Engine().ListTranscripts(ctx, engine.TranscriptListInput{SessionID: "run-1", Limit: 10})
	if err != nil {
		t.Fatalf("ListTranscripts() = %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("stored transcripts = %d, want the mirrored step event", len(rows))
	}

	stats := rt.Stats()
	if stats.TelemetryWrites != 1 || stats.EventWrites != 1 || stats.TelemetryFailures != 0 || stats.EventFailures != 0 {
		t.Errorf("Stats() = %+v, want one clean telemetry and event write", stats)
	}
}

// TestCloseStopsTheTreeBrokerAndSinksInOrder pins the shutdown contract: Close is
// idempotent, it stops the supervision tree, the broker and the sinks, and a
// closed runtime refuses further writes.
func TestCloseStopsTheTreeBrokerAndSinksInOrder(t *testing.T) {
	ctx := testContext(t)
	root := t.TempDir()
	dbPath := filepath.Join(root, "hivework.db")

	broker := &stubBroker{}
	rt, err := Open(ctx, Config{
		DBPath: dbPath,
		EngineOpener: func(ctx context.Context, path string, opts ...engine.Option) (engine.Engine, error) {
			return &recordingEngine{Engine: mustOpenEngine(t, ctx, path, opts...)}, nil
		},
		BrokerBuilder: func(cfg swarm.Config) (swarm.Broker, error) {
			broker.cfg = cfg
			return broker, nil
		},
		Supervisor: SupervisorConfig{DefaultProjectID: "proj-1"},
	})
	if err != nil {
		t.Fatalf("Open() = %v", err)
	}

	if err := rt.Close(ctx); err != nil {
		t.Fatalf("Close() = %v", err)
	}
	if err := rt.Close(ctx); err != nil {
		t.Fatalf("second Close() = %v", err)
	}
	broker.mu.Lock()
	closed := broker.closed
	broker.mu.Unlock()
	if closed != 1 {
		t.Errorf("the broker was closed %d times, want once", closed)
	}
	if err := rt.TelemetrySink().RecordTelemetry(ctx, protocol.RunTelemetry{RunID: "run-late"}); !errors.Is(err, ErrClosed) {
		t.Errorf("RecordTelemetry() after Close() = %v, want %v", err, ErrClosed)
	}
	if err := rt.EventSink().EmitEvent(ctx, protocol.Event{EventID: "late", Kind: "bee.step"}); !errors.Is(err, ErrClosed) {
		t.Errorf("EmitEvent() after Close() = %v, want %v", err, ErrClosed)
	}
	if _, unsubscribe, err := rt.SubscribeEvents(1); !errors.Is(err, ErrClosed) {
		if unsubscribe != nil {
			unsubscribe()
		}
		t.Errorf("SubscribeEvents() after Close() = %v, want %v", err, ErrClosed)
	}
	if err := rt.Open(ctx); !errors.Is(err, ErrClosed) {
		t.Errorf("Open() after Close() = %v, want %v", err, ErrClosed)
	}
}

type closeTrackingEngine struct {
	engine.Engine
	closed chan struct{}
}

func (e *closeTrackingEngine) Close() error {
	select {
	case <-e.closed:
	default:
		close(e.closed)
	}
	return e.Engine.Close()
}

func TestRuntimeCloseDuringOpenCleansUpAndReportsClosed(t *testing.T) {
	ctx := testContext(t)
	dbPath := filepath.Join(t.TempDir(), "hivework.db")
	entered := make(chan struct{})
	release := make(chan struct{})
	engineClosed := make(chan struct{})
	broker := &stubBroker{}

	rt, err := New(Config{
		DBPath: dbPath,
		EngineOpener: func(ctx context.Context, path string, opts ...engine.Option) (engine.Engine, error) {
			close(entered)
			<-release
			base, err := engine.Open(ctx, path, opts...)
			if err != nil {
				return nil, err
			}
			return &closeTrackingEngine{Engine: base, closed: engineClosed}, nil
		},
		BrokerBuilder: func(cfg swarm.Config) (swarm.Broker, error) {
			broker.cfg = cfg
			return broker, nil
		},
		Supervisor: SupervisorConfig{DefaultProjectID: "proj-1"},
	})
	if err != nil {
		t.Fatalf("New() = %v", err)
	}

	openErr := make(chan error, 1)
	go func() { openErr <- rt.Open(ctx) }()

	<-entered
	closeDone := make(chan error, 1)
	go func() { closeDone <- rt.Close(context.Background()) }()

	time.Sleep(20 * time.Millisecond)
	close(release)

	if err := <-openErr; !errors.Is(err, ErrClosed) {
		t.Fatalf("Open() during Close() = %v, want %v", err, ErrClosed)
	}
	if err := <-closeDone; err != nil {
		t.Fatalf("Close() during Open() = %v", err)
	}
	select {
	case <-engineClosed:
	default:
		t.Fatal("engine was not closed when Close raced with Open")
	}
	broker.mu.Lock()
	closed := broker.closed
	broker.mu.Unlock()
	if closed != 1 {
		t.Fatalf("broker closed %d times, want 1", closed)
	}
}

// TestLeadDerivesTaskWorktreesBelowTheConfiguredWorktreeRoot pins the wiring a
// host relies on to keep worker checkouts off the system disk: the root in the
// runtime config is the root the lead derives a task worktree below, so the run
// spec a bee receives names a checkout inside it.
func TestLeadDerivesTaskWorktreesBelowTheConfiguredWorktreeRoot(t *testing.T) {
	ctx := testContext(t)
	root := t.TempDir()
	worktreeRoot := filepath.Join(root, "worktrees")
	repoDir := t.TempDir()
	broker := &stubBroker{}

	rt, err := Open(ctx, Config{
		DBPath:  filepath.Join(root, "hivework.db"),
		DataDir: filepath.Join(root, "broker"),
		BrokerBuilder: func(cfg swarm.Config) (swarm.Broker, error) {
			broker.cfg = cfg
			return broker, nil
		},
		Supervisor: SupervisorConfig{
			DefaultProjectID: "proj-1",
			WorktreeRoot:     worktreeRoot,
		},
	})
	if err != nil {
		t.Fatalf("Open() = %v", err)
	}
	t.Cleanup(func() {
		if err := rt.Close(context.Background()); err != nil {
			t.Errorf("Close() in cleanup = %v", err)
		}
	})

	if got := rt.WorktreeRoot(); got != worktreeRoot {
		t.Fatalf("WorktreeRoot() = %q, want %q", got, worktreeRoot)
	}

	if _, err := rt.Engine().EnsureDomain(ctx, engine.EnsureDomainInput{DomainID: "work", Slug: "work", Name: "Work"}); err != nil {
		t.Fatalf("EnsureDomain() = %v", err)
	}
	if _, err := rt.Engine().RegisterProject(ctx, engine.RegisterProjectInput{
		ProjectID: "proj-1", DomainID: "work", Name: "Project 1", CommonDir: repoDir, RootPath: repoDir,
	}); err != nil {
		t.Fatalf("RegisterProject() = %v", err)
	}
	created, err := rt.Engine().CreateWork(ctx, engine.CreateWorkInput{
		ProjectID: "proj-1", Kind: "task", Title: "Worktree below the data directory", Risk: "low", Actor: "lead",
		BaseCommit: "1111111111111111111111111111111111111111",
	})
	if err != nil {
		t.Fatalf("CreateWork() = %v", err)
	}

	lead, err := rt.Supervisor().ProjectLead("proj-1", "work")
	if err != nil {
		t.Fatalf("ProjectLead() = %v", err)
	}
	if _, err := lead.Dispatch(ctx); err != nil {
		t.Fatalf("Dispatch() = %v", err)
	}

	deadline := time.Now().Add(testTimeout)
	for len(broker.spawns()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the lead never handed a run to the broker")
		}
		time.Sleep(10 * time.Millisecond)
	}

	spec := broker.spawns()[0]
	want := filepath.Join(worktreeRoot, "proj-1", created.WorkID)
	if spec.WorktreePath != want {
		t.Fatalf("spawned worktree = %q, want %q", spec.WorktreePath, want)
	}
	if !strings.HasPrefix(spec.WorktreePath, worktreeRoot+string(filepath.Separator)) {
		t.Errorf("spawned worktree %q is outside the configured root %q", spec.WorktreePath, worktreeRoot)
	}
}

// blockingBroker holds the first spawn in flight until the test releases it, so
// a Close can be tried while a run is still starting. Everything else behaves
// like the stub broker.
type blockingBroker struct {
	*stubBroker
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

// Spawn reports that a run is in flight, waits for the release of the test and
// then behaves like the stub broker.
func (b *blockingBroker) Spawn(ctx context.Context, spec swarm.RunSpec) (swarm.RunHandle, error) {
	first := false
	b.once.Do(func() { first = true })
	if first {
		close(b.entered)
		<-b.release
	}
	return b.stubBroker.Spawn(ctx, spec)
}

// freeingBroker is a broker whose Close frees the spawn that hangs.
type freeingBroker struct {
	*blockingBroker
	closed sync.Once
}

func (b *freeingBroker) Close(ctx context.Context) error {
	b.closed.Do(func() { close(b.release) })
	return b.stubBroker.Close(ctx)
}

// openWithARunInFlight opens a runtime on broker and dispatches one work item
// whose spawn the broker holds.
func openWithARunInFlight(t *testing.T, ctx context.Context, root string, broker interface {
	swarm.Broker
	inFlight() (*stubBroker, <-chan struct{})
}) *Runtime {
	t.Helper()
	stub, entered := broker.inFlight()
	rt, err := Open(ctx, Config{
		DBPath:  filepath.Join(root, "hivework.db"),
		DataDir: filepath.Join(root, "broker"),
		BrokerBuilder: func(cfg swarm.Config) (swarm.Broker, error) {
			stub.cfg = cfg
			return broker, nil
		},
		Supervisor: SupervisorConfig{
			DefaultProjectID: "proj-1",
			WorktreeRoot:     filepath.Join(root, "worktrees"),
		},
	})
	if err != nil {
		t.Fatalf("Open() = %v", err)
	}
	if _, err := rt.Engine().EnsureDomain(ctx, engine.EnsureDomainInput{DomainID: "work", Slug: "work", Name: "Work"}); err != nil {
		t.Fatalf("EnsureDomain() = %v", err)
	}
	if _, err := rt.Engine().RegisterProject(ctx, engine.RegisterProjectInput{
		ProjectID: "proj-1", DomainID: "work", Name: "Project 1", CommonDir: root, RootPath: root,
	}); err != nil {
		t.Fatalf("RegisterProject() = %v", err)
	}
	if _, err := rt.Engine().CreateWork(ctx, engine.CreateWorkInput{
		ProjectID: "proj-1", Kind: "task", Title: "Close waits for the run in flight", Risk: "low", Actor: "lead",
		BaseCommit: "1111111111111111111111111111111111111111",
	}); err != nil {
		t.Fatalf("CreateWork() = %v", err)
	}
	lead, err := rt.Supervisor().ProjectLead("proj-1", "work")
	if err != nil {
		t.Fatalf("ProjectLead() = %v", err)
	}
	if _, err := lead.Dispatch(ctx); err != nil {
		t.Fatalf("Dispatch() = %v", err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("the lead never handed a run to the broker")
	}
	return rt
}

func (b *blockingBroker) inFlight() (*stubBroker, <-chan struct{}) { return b.stubBroker, b.entered }

// TestCloseFreesAnActorThatHangsOnABee covers a tree that can not stop on its
// own: the broker is closed anyway, and the join ends after that.
func TestCloseFreesAnActorThatHangsOnABee(t *testing.T) {
	// Shutting down waits out the grace the actors get to stop their bees and
	// can take longer than the bound the suite keeps for its own steps on a
	// slow runner. Give this one test a longer wait without touching the grace
	// the runtime itself uses.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	held := &blockingBroker{stubBroker: &stubBroker{}, entered: make(chan struct{}), release: make(chan struct{})}
	rt := openWithARunInFlight(t, ctx, t.TempDir(), &freeingBroker{blockingBroker: held})
	if err := rt.Close(ctx); err != nil {
		t.Fatalf("Close() = %v", err)
	}
}

// TestCloseWaitsForARunInFlightBeforeItClosesTheStore pins the shutdown order a
// host relies on: a run that is still starting outlives a Close whose deadline
// ends first, that Close reports the deadline and leaves the store open, because
// closing the database under an actor that still queries it is what keeps
// hivework.db busy on Windows. Once the run ended, Close finishes the shutdown
// and only then refuses queries.
func TestCloseWaitsForARunInFlightBeforeItClosesTheStore(t *testing.T) {
	ctx := testContext(t)
	root := t.TempDir()
	stub := &stubBroker{}
	broker := &blockingBroker{stubBroker: stub, entered: make(chan struct{}), release: make(chan struct{})}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(broker.release) }) }

	rt := openWithARunInFlight(t, ctx, root, broker)
	t.Cleanup(func() {
		release()
		if err := rt.Close(context.Background()); err != nil {
			t.Errorf("Close() in cleanup = %v", err)
		}
	})

	// The broker holds the run, so a Close whose deadline ends first must report
	// the deadline instead of closing the store under the actor still running.
	shortCtx, cancelShort := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancelShort()
	if err := rt.Close(shortCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Close() with a short deadline = %v, want %v", err, context.DeadlineExceeded)
	}
	if _, err := rt.Engine().ListDomains(ctx); err != nil {
		t.Fatalf("ListDomains() after a Close that could not join = %v, want the store still open", err)
	}

	release()
	if err := rt.Close(ctx); err != nil {
		t.Fatalf("Close() after the run ended = %v", err)
	}
	if _, err := rt.Engine().ListDomains(ctx); err == nil {
		t.Fatal("ListDomains() after Close() succeeded, want the store closed")
	}
	if err := rt.Close(ctx); err != nil {
		t.Fatalf("second Close() = %v", err)
	}
}

// mustOpenEngine opens a HiveWork store for the tests and closes it when the
// test ends.
func mustOpenEngine(t *testing.T, ctx context.Context, path string, opts ...engine.Option) engine.Engine {
	t.Helper()
	opened, err := engine.Open(ctx, path, opts...)
	if err != nil {
		t.Fatalf("engine.Open() = %v", err)
	}
	t.Cleanup(func() { _ = opened.Close() })
	return opened
}
