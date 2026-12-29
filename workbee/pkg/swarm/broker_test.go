package swarm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/agent"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
)

func TestNewBrokerAppliesDefaults(t *testing.T) {
	broker, err := NewBroker(Config{
		LLMFactory: func(ctx context.Context, spec RunSpec) (llm.Client, error) {
			return &stubClient{answer: "ok"}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewBroker: %v", err)
	}
	t.Cleanup(func() { _ = broker.Close(context.Background()) })

	if got := broker.MaxConcurrentBees(); got != MaxConcurrentBees {
		t.Fatalf("MaxConcurrentBees = %d, want %d", got, MaxConcurrentBees)
	}
	if got := broker.HeavyExec().Capacity(); got != MaxHeavyExec {
		t.Fatalf("exec gate capacity = %d, want %d", got, MaxHeavyExec)
	}
	if got := broker.cfg.RAMLowWatermarkBytes; got != DefaultRAMLowWatermarkBytes {
		t.Fatalf("RAMLowWatermarkBytes = %d, want %d", got, DefaultRAMLowWatermarkBytes)
	}
	if got := broker.cfg.FinishedRunRetention; got != DefaultFinishedRunRetention {
		t.Fatalf("FinishedRunRetention = %d, want %d", got, DefaultFinishedRunRetention)
	}
	if got := broker.cfg.FinishedRunTTL; got != DefaultFinishedRunTTL {
		t.Fatalf("FinishedRunTTL = %s, want %s", got, DefaultFinishedRunTTL)
	}
	metrics := broker.Metrics()
	if metrics.MaxConcurrentBees != MaxConcurrentBees {
		t.Fatalf("metrics max concurrent bees = %d, want %d", metrics.MaxConcurrentBees, MaxConcurrentBees)
	}
	if metrics.ExecSemaphoreCapacity != MaxHeavyExec {
		t.Fatalf("metrics exec capacity = %d, want %d", metrics.ExecSemaphoreCapacity, MaxHeavyExec)
	}
	if metrics.ActiveBees != 0 || metrics.SpawnedTotal != 0 {
		t.Fatalf("fresh broker metrics = %+v, want zero counts", metrics)
	}
}

func TestBrokerRunCompletesAndRecordsObservability(t *testing.T) {
	client := &stubClient{answer: "the change is fine", usage: llm.Usage{InputTokens: 12, OutputTokens: 5}}
	telemetry := &telemetryRecorder{}
	events := &eventRecorder{}
	broker := newTestBroker(t, client, nil)

	spec := newTestSpec(t, "run-complete")
	spec.TelemetrySink = telemetry
	spec.EventSink = events

	handle, err := broker.Spawn(context.Background(), spec)
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	status, err := handle.Wait(context.Background())
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if status.State != StateCompleted {
		t.Fatalf("state = %q, want %q (error %q)", status.State, StateCompleted, status.Error)
	}
	if status.StopReason != agent.StopCompleted {
		t.Fatalf("stop reason = %q, want %q", status.StopReason, agent.StopCompleted)
	}
	if status.Steps < 1 {
		t.Fatalf("steps = %d, want at least 1", status.Steps)
	}
	if status.FinalMessage != "the change is fine" {
		t.Fatalf("final message = %q, want the model answer", status.FinalMessage)
	}
	if status.EndedAt == nil {
		t.Fatal("ended at is nil on a finished run")
	}
	if status.Role != protocol.RoleWorker || status.ProjectID != "project-1" || status.WorkID != "item-1" {
		t.Fatalf("status attribution = %+v, want the spec attribution", status)
	}
	if got := client.promptOf(); got != "summarise the change" {
		t.Fatalf("model instructions = %q, want the spec prompt", got)
	}

	record, ok := telemetry.byRun("run-complete")
	if !ok {
		t.Fatal("no telemetry record was recorded")
	}
	if record.Role != protocol.RunRoleWorker {
		t.Fatalf("telemetry role = %q, want %q", record.Role, protocol.RunRoleWorker)
	}
	if record.WorkID != "item-1" || record.ProjectID != "project-1" {
		t.Fatalf("telemetry attribution = %+v, want the spec attribution", record)
	}
	if record.InputTokens != 12 || record.OutputTokens != 5 {
		t.Fatalf("telemetry tokens = %d/%d, want 12/5", record.InputTokens, record.OutputTokens)
	}
	if record.Harness != Name || record.HarnessVersion != Version {
		t.Fatalf("telemetry harness = %q %q, want %q %q", record.Harness, record.HarnessVersion, Name, Version)
	}
	if record.BranchName != "feat/test-branch" {
		t.Fatalf("telemetry branch = %q, want the spec branch", record.BranchName)
	}

	if !events.hasKind("run-complete", agent.EventRunStarted) {
		t.Fatal("the run did not emit the started event")
	}
	if !events.hasKind("run-complete", agent.EventRunFinished) {
		t.Fatal("the run did not emit the finished event")
	}

	metrics := broker.Metrics()
	if metrics.SpawnedTotal != 1 || metrics.CompletedTotal != 1 {
		t.Fatalf("metrics counters = %+v, want one spawned and one completed bee", metrics)
	}
	if metrics.ActiveBees != 0 {
		t.Fatalf("active bees after completion = %d, want 0", metrics.ActiveBees)
	}
}

func TestBrokerCapsConcurrentBeesAt32(t *testing.T) {
	const bees = MaxConcurrentBees + 8
	gate := make(chan struct{})
	client := &stubClient{answer: "ok", gate: gate}
	broker := newTestBroker(t, client, nil)

	handles := make([]RunHandle, 0, bees)
	for i := 0; i < bees; i++ {
		spec := newTestSpec(t, "run-concurrent-"+string(rune('a'+i%26))+string(rune('0'+i/26)))
		handle, err := broker.Spawn(context.Background(), spec)
		if err != nil {
			t.Fatalf("Spawn %d: %v", i, err)
		}
		handles = append(handles, handle)
	}

	waitFor(t, 20*time.Second, func() bool {
		metrics := broker.Metrics()
		return metrics.ActiveBees == MaxConcurrentBees && metrics.QueuedBees == 8 &&
			client.peak.Load() == MaxConcurrentBees
	})
	if peak := client.peak.Load(); peak > MaxConcurrentBees {
		t.Fatalf("peak bees in the model client = %d, want at most %d", peak, MaxConcurrentBees)
	}
	if queued, err := broker.ListActive(context.Background()); err != nil {
		t.Fatalf("ListActive: %v", err)
	} else if len(queued) != bees {
		t.Fatalf("active runs = %d, want %d", len(queued), bees)
	}

	close(gate)
	for _, handle := range handles {
		status, err := handle.Wait(context.Background())
		if err != nil {
			t.Fatalf("Wait %s: %v", handle.RunID, err)
		}
		if status.State != StateCompleted {
			t.Fatalf("run %s state = %q, want completed", handle.RunID, status.State)
		}
	}
	if peak := client.peak.Load(); peak != MaxConcurrentBees {
		t.Fatalf("peak bees in the model client = %d, want exactly %d", peak, MaxConcurrentBees)
	}
	metrics := broker.Metrics()
	if metrics.CompletedTotal != bees {
		t.Fatalf("completed bees = %d, want %d", metrics.CompletedTotal, bees)
	}
	if metrics.QueuedBees != 0 || metrics.ActiveBees != 0 {
		t.Fatalf("metrics after drain = %+v, want no active or queued bee", metrics)
	}
}

func TestBrokerListActiveReportsQueuedAndRunningOnly(t *testing.T) {
	gate := make(chan struct{})
	broker := newTestBroker(t, &stubClient{answer: "ok", gate: gate}, nil)

	first, err := broker.Spawn(context.Background(), newTestSpec(t, "run-first"))
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	second, err := broker.Spawn(context.Background(), newTestSpec(t, "run-second"))
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	waitFor(t, 5*time.Second, func() bool {
		active, listErr := broker.ListActive(context.Background())
		return listErr == nil && len(active) == 2
	})

	active, err := broker.ListActive(context.Background())
	if err != nil {
		t.Fatalf("ListActive: %v", err)
	}
	ids := []string{active[0].RunID, active[1].RunID}
	sort.Strings(ids)
	if strings.Join(ids, ",") != "run-first,run-second" {
		t.Fatalf("active run ids = %v, want the two spawned runs", ids)
	}

	close(gate)
	if _, err := first.Wait(context.Background()); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if _, err := second.Wait(context.Background()); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	active, err = broker.ListActive(context.Background())
	if err != nil {
		t.Fatalf("ListActive: %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("active runs after completion = %d, want 0", len(active))
	}
}

func TestBrokerCancelStopsAnActiveBee(t *testing.T) {
	gate := make(chan struct{})
	defer close(gate)
	broker := newTestBroker(t, &stubClient{answer: "ok", gate: gate}, nil)

	handle, err := broker.Spawn(context.Background(), newTestSpec(t, "run-cancel"))
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	waitFor(t, 5*time.Second, func() bool {
		status, statusErr := broker.Status(context.Background(), "run-cancel")
		return statusErr == nil && status.State == StateRunning
	})

	if err := broker.Cancel(context.Background(), "run-cancel"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	status, err := handle.Wait(context.Background())
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if status.State != StateCanceled {
		t.Fatalf("state = %q, want %q (error %q)", status.State, StateCanceled, status.Error)
	}
	if status.StopReason != agent.StopCanceled {
		t.Fatalf("stop reason = %q, want %q", status.StopReason, agent.StopCanceled)
	}
	if metrics := broker.Metrics(); metrics.CanceledTotal != 1 {
		t.Fatalf("canceled total = %d, want 1", metrics.CanceledTotal)
	}
	if err := broker.Cancel(context.Background(), "run-cancel"); err != nil {
		t.Fatalf("second Cancel: %v", err)
	}
	if err := broker.Cancel(context.Background(), "run-missing"); !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("Cancel of an unknown run = %v, want ErrRunNotFound", err)
	}
}

func TestBrokerRAMThrottleHoldsBeeUntilRecovery(t *testing.T) {
	var available lockedUint64
	available.set(64 << 20)

	telemetry := &telemetryRecorder{}
	broker := newTestBroker(t, &stubClient{answer: "ok"}, func(cfg *Config) {
		cfg.MemoryProbe = func() (uint64, error) { return available.get(), nil }
		cfg.RAMLowWatermarkBytes = 512 << 20
		cfg.RAMPollInterval = 2 * time.Millisecond
	})

	spec := newTestSpec(t, "run-throttled")
	spec.TelemetrySink = telemetry
	handle, err := broker.Spawn(context.Background(), spec)
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	waitFor(t, 5*time.Second, func() bool { return broker.Metrics().RAMThrottleMs >= 20 })
	if status, err := broker.Status(context.Background(), "run-throttled"); err != nil {
		t.Fatalf("Status: %v", err)
	} else if status.State.Terminal() {
		t.Fatalf("throttled bee state = %q, want a non terminal state", status.State)
	}

	available.set(2 << 30)
	status, err := handle.Wait(context.Background())
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if status.State != StateCompleted {
		t.Fatalf("state after recovery = %q, want completed (error %q)", status.State, status.Error)
	}
	if status.RAMThrottleMs < 20 {
		t.Fatalf("run ram throttle = %dms, want at least 20ms", status.RAMThrottleMs)
	}
	record, ok := telemetry.byRun("run-throttled")
	if !ok {
		t.Fatal("no telemetry record was recorded")
	}
	if record.RAMThrottleMs < 20 {
		t.Fatalf("telemetry ram throttle = %dms, want at least 20ms", record.RAMThrottleMs)
	}
}

func TestBrokerExecQueueWaitReachesRunTelemetry(t *testing.T) {
	gate := make(chan struct{})
	telemetry := &telemetryRecorder{}
	broker := newTestBroker(t, &stubClient{answer: "ok", gate: gate}, func(cfg *Config) {
		cfg.MaxHeavyExec = 1
	})

	spec := newTestSpec(t, "run-exec")
	spec.TelemetrySink = telemetry
	handle, err := broker.Spawn(context.Background(), spec)
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	waitFor(t, 5*time.Second, func() bool {
		status, statusErr := broker.Status(context.Background(), "run-exec")
		return statusErr == nil && status.State == StateRunning
	})

	held, _, err := broker.HeavyExec().Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}

	runner, err := testRunnerFactory(t.TempDir())(context.Background(), spec)
	if err != nil {
		t.Fatalf("sandbox.NewRunner: %v", err)
	}
	type execOutcome struct {
		result sandbox.CommandResult
		err    error
	}
	done := make(chan execOutcome, 1)
	go func() {
		// The runner denies every preset, so the call reports a policy error
		// after the permit was granted. The queue wait is what the test reads.
		result, execErr := broker.ExecuteHeavy(context.Background(), "run-exec", HeavyExecRequest{
			Runner: runner,
			Args:   []string{"python3", "-c", "print(1)"},
		})
		done <- execOutcome{result: result, err: execErr}
	}()

	waitFor(t, 5*time.Second, func() bool { return broker.HeavyExec().Snapshot().Queued == 1 })
	time.Sleep(40 * time.Millisecond)
	held.Release()

	outcome := <-done
	if outcome.err == nil {
		t.Fatal("ExecuteHeavy of a denied preset succeeded, want a policy error")
	}

	status, err := broker.Status(context.Background(), "run-exec")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.ExecQueueWaitMs < 20 {
		t.Fatalf("run exec queue wait = %dms, want at least 20ms", status.ExecQueueWaitMs)
	}
	if metrics := broker.Metrics(); metrics.ExecQueueWaitMs < 20 {
		t.Fatalf("broker exec queue wait = %dms, want at least 20ms", metrics.ExecQueueWaitMs)
	}
	if metrics := broker.Metrics(); metrics.ExecSemaphoreCapacity != 1 {
		t.Fatalf("exec capacity = %d, want 1", metrics.ExecSemaphoreCapacity)
	}

	close(gate)
	if _, err := handle.Wait(context.Background()); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	record, ok := telemetry.byRun("run-exec")
	if !ok {
		t.Fatal("no telemetry record was recorded")
	}
	if record.ExecQueueWaitMs < 20 {
		t.Fatalf("telemetry exec queue wait = %dms, want at least 20ms", record.ExecQueueWaitMs)
	}
	if metrics := broker.Metrics(); metrics.ExecSemaphoreInUse != 0 {
		t.Fatalf("exec semaphore in use = %d, want 0 after release", metrics.ExecSemaphoreInUse)
	}
}

func TestBrokerStandaloneFileSinksInDataDir(t *testing.T) {
	dataDir := t.TempDir()
	broker := newTestBroker(t, &stubClient{answer: "standalone answer"}, func(cfg *Config) {
		cfg.DataDir = dataDir
	})

	handle, err := broker.Spawn(context.Background(), newTestSpec(t, "run-standalone"))
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if _, err := handle.Wait(context.Background()); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if err := broker.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}

	telemetryRaw, err := os.ReadFile(filepath.Join(dataDir, TelemetryFileName))
	if err != nil {
		t.Fatalf("read telemetry stream: %v", err)
	}
	lines := nonEmptyLines(string(telemetryRaw))
	if len(lines) != 1 {
		t.Fatalf("telemetry lines = %d, want 1 (%s)", len(lines), string(telemetryRaw))
	}
	if !strings.Contains(lines[0], "\"runId\":\"run-standalone\"") {
		t.Fatalf("telemetry line = %s, want the run id", lines[0])
	}

	transcriptPath := filepath.Join(dataDir, TranscriptDirName, "run-standalone.jsonl")
	transcriptRaw, err := os.ReadFile(transcriptPath)
	if err != nil {
		t.Fatalf("read transcript: %v", err)
	}
	transcript := string(transcriptRaw)
	if !strings.Contains(transcript, agent.EventRunStarted) || !strings.Contains(transcript, agent.EventRunFinished) {
		t.Fatalf("transcript = %s, want the run started and finished events", transcript)
	}
	if !strings.Contains(transcript, "\"workId\":\"item-1\"") {
		t.Fatalf("transcript = %s, want the run attribution", transcript)
	}
}

func TestBrokerSpawnValidation(t *testing.T) {
	broker := newTestBroker(t, &stubClient{answer: "ok"}, nil)

	valid := newTestSpec(t, "run-valid")
	cases := []struct {
		name   string
		mutate func(*RunSpec)
	}{
		{name: "missing prompt", mutate: func(s *RunSpec) { s.Prompt = "   " }},
		{name: "missing worktree", mutate: func(s *RunSpec) { s.WorktreePath = "" }},
		{name: "unknown role", mutate: func(s *RunSpec) { s.Role = protocol.SubagentRole("queen") }},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			spec := valid
			testCase.mutate(&spec)
			if _, err := broker.Spawn(context.Background(), spec); !errors.Is(err, ErrInvalidSpec) {
				t.Fatalf("Spawn error = %v, want ErrInvalidSpec", err)
			}
		})
	}

	generated := valid
	generated.RunID = ""
	handle, err := broker.Spawn(context.Background(), generated)
	if err != nil {
		t.Fatalf("Spawn without a run id: %v", err)
	}
	if handle.RunID == "" {
		t.Fatal("Spawn did not generate a run id")
	}
	if _, err := handle.Wait(context.Background()); err != nil {
		t.Fatalf("Wait: %v", err)
	}
}

func TestBrokerRejectsDuplicateRunID(t *testing.T) {
	gate := make(chan struct{})
	broker := newTestBroker(t, &stubClient{answer: "ok", gate: gate}, nil)

	if _, err := broker.Spawn(context.Background(), newTestSpec(t, "run-duplicate")); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if _, err := broker.Spawn(context.Background(), newTestSpec(t, "run-duplicate")); !errors.Is(err, ErrDuplicateRun) {
		t.Fatalf("second Spawn error = %v, want ErrDuplicateRun", err)
	}
	close(gate)
}

func TestBrokerStatusUnknownRun(t *testing.T) {
	broker := newTestBroker(t, &stubClient{answer: "ok"}, nil)
	if _, err := broker.Status(context.Background(), "run-unknown"); !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("Status error = %v, want ErrRunNotFound", err)
	}
	if _, err := broker.Status(context.Background(), ""); !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("Status of an empty run id = %v, want ErrRunNotFound", err)
	}
}

func TestBrokerCloseCancelsActiveBeesAndIsIdempotent(t *testing.T) {
	gate := make(chan struct{})
	defer close(gate)
	broker, err := NewBroker(Config{
		LLMFactory: func(ctx context.Context, spec RunSpec) (llm.Client, error) {
			return &stubClient{answer: "ok", gate: gate}, nil
		},
		RunnerFactory: testRunnerFactory(t.TempDir()),
		MemoryProbe:   func() (uint64, error) { return 1 << 40, nil },
	})
	if err != nil {
		t.Fatalf("NewBroker: %v", err)
	}

	handle, err := broker.Spawn(context.Background(), newTestSpec(t, "run-closing"))
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	waitFor(t, 5*time.Second, func() bool {
		status, statusErr := broker.Status(context.Background(), "run-closing")
		return statusErr == nil && status.State == StateRunning
	})

	if err := broker.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case <-handle.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the bee did not finish after Close")
	}
	if err := broker.Close(context.Background()); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := broker.Spawn(context.Background(), newTestSpec(t, "run-after-close")); !errors.Is(err, ErrBrokerClosed) {
		t.Fatalf("Spawn after Close error = %v, want ErrBrokerClosed", err)
	}
}

func TestBrokerRunnerFactoryErrorFailsTheBee(t *testing.T) {
	broker := newTestBroker(t, &stubClient{answer: "ok"}, func(cfg *Config) {
		cfg.RunnerFactory = func(ctx context.Context, spec RunSpec) (*sandbox.Runner, error) {
			return nil, errors.New("sandbox unavailable")
		}
	})
	handle, err := broker.Spawn(context.Background(), newTestSpec(t, "run-failed"))
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	status, err := handle.Wait(context.Background())
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if status.State != StateFailed {
		t.Fatalf("state = %q, want %q", status.State, StateFailed)
	}
	if !strings.Contains(status.Error, "sandbox unavailable") {
		t.Fatalf("status error = %q, want the runner factory error", status.Error)
	}
	if metrics := broker.Metrics(); metrics.FailedTotal != 1 {
		t.Fatalf("failed total = %d, want 1", metrics.FailedTotal)
	}
}

func TestBrokerConcurrentSpawnsAreSafe(t *testing.T) {
	broker := newTestBroker(t, &stubClient{answer: "ok"}, nil)

	var wg sync.WaitGroup
	results := make([]RunStatus, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			spec := newTestSpec(t, "run-parallel-"+string(rune('a'+index)))
			handle, err := broker.Spawn(context.Background(), spec)
			if err != nil {
				t.Errorf("Spawn %d: %v", index, err)
				return
			}
			status, waitErr := handle.Wait(context.Background())
			if waitErr != nil {
				t.Errorf("Wait %d: %v", index, waitErr)
				return
			}
			results[index] = status
		}(i)
	}
	wg.Wait()
	for index, status := range results {
		if status.State != StateCompleted {
			t.Fatalf("run %d state = %q, want completed", index, status.State)
		}
	}
	if metrics := broker.Metrics(); metrics.CompletedTotal != 16 {
		t.Fatalf("completed total = %d, want 16", metrics.CompletedTotal)
	}
}

// lockedUint64 is a race free counter used to drive the injected memory probe.
type lockedUint64 struct {
	mu    sync.Mutex
	value uint64
}

// set stores a new value.
func (c *lockedUint64) set(value uint64) {
	c.mu.Lock()
	c.value = value
	c.mu.Unlock()
}

// get reads the current value.
func (c *lockedUint64) get() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.value
}

// TestBrokerPrunesFinishedRunsPastRetention proves the run map stays bounded
// when a long lived broker spawns far more bees than its retention limit.
func TestBrokerPrunesFinishedRunsPastRetention(t *testing.T) {
	const (
		retention = 4
		total     = 40
	)
	broker := newTestBroker(t, &stubClient{answer: "ok"}, func(cfg *Config) {
		cfg.MaxConcurrentBees = 1
		cfg.FinishedRunRetention = retention
	})

	for index := 0; index < total; index++ {
		runID := fmt.Sprintf("run-retained-%02d", index)
		handle, err := broker.Spawn(context.Background(), newTestSpec(t, runID))
		if err != nil {
			t.Fatalf("Spawn %s: %v", runID, err)
		}
		status, err := handle.Wait(context.Background())
		if err != nil {
			t.Fatalf("Wait %s: %v", runID, err)
		}
		if status.State != StateCompleted {
			t.Fatalf("run %s state = %q, want completed", runID, status.State)
		}
		if held := retainedRuns(broker); held > retention {
			t.Fatalf("after %d finished runs the broker holds %d, want at most %d", index+1, held, retention)
		}
	}

	if held := retainedRuns(broker); held != retention {
		t.Fatalf("retained runs = %d, want %d", held, retention)
	}
	newest := fmt.Sprintf("run-retained-%02d", total-1)
	if _, err := broker.Status(context.Background(), newest); err != nil {
		t.Fatalf("Status of the newest run: %v", err)
	}
	if _, err := broker.Status(context.Background(), "run-retained-00"); !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("Status of the oldest run error = %v, want ErrRunNotFound", err)
	}
	if metrics := broker.Metrics(); metrics.CompletedTotal != total {
		t.Fatalf("completed total = %d, want %d", metrics.CompletedTotal, total)
	}
}

// TestBrokerRetentionKeepsActiveRunsAndExpiresByTTL covers the two eviction
// triggers of the retention policy against a bee that is still running.
func TestBrokerRetentionKeepsActiveRunsAndExpiresByTTL(t *testing.T) {
	t.Run("the count limit never prunes an active bee", func(t *testing.T) {
		broker, gate := activeRunBroker(t, func(cfg *Config) { cfg.FinishedRunRetention = 2 })
		defer close(gate)

		spawnActiveRun(t, broker)
		for index := 0; index < 6; index++ {
			spawnQuickRun(t, broker, fmt.Sprintf("run-quick-%d", index))
		}

		if held := retainedRuns(broker); held != 3 {
			t.Fatalf("retained runs = %d, want 2 finished plus the active bee", held)
		}
		status, err := broker.Status(context.Background(), activeRunID)
		if err != nil {
			t.Fatalf("the running bee was pruned: %v", err)
		}
		if status.State != StateRunning {
			t.Fatalf("active run state = %q, want running", status.State)
		}
	})

	t.Run("finished runs expire after the retention TTL", func(t *testing.T) {
		clock := &fakeClock{at: time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)}
		broker, gate := activeRunBroker(t, func(cfg *Config) {
			cfg.Now = clock.now
			cfg.FinishedRunTTL = time.Minute
		})
		defer close(gate)

		spawnActiveRun(t, broker)
		for index := 0; index < 3; index++ {
			spawnQuickRun(t, broker, fmt.Sprintf("run-quick-%d", index))
		}
		if held := retainedRuns(broker); held != 4 {
			t.Fatalf("retained runs = %d, want 3 finished plus the active bee", held)
		}
		if pruned := broker.Prune(); pruned != 0 {
			t.Fatalf("Prune before the TTL elapsed released %d runs, want 0", pruned)
		}

		clock.advance(10 * time.Minute)
		if pruned := broker.Prune(); pruned != 3 {
			t.Fatalf("Prune after the TTL released %d runs, want 3", pruned)
		}
		if held := retainedRuns(broker); held != 1 {
			t.Fatalf("retained runs = %d, want only the active bee", held)
		}
		if _, err := broker.Status(context.Background(), activeRunID); err != nil {
			t.Fatalf("the running bee was pruned: %v", err)
		}
		if _, err := broker.Status(context.Background(), "run-quick-0"); !errors.Is(err, ErrRunNotFound) {
			t.Fatalf("Status of an expired run error = %v, want ErrRunNotFound", err)
		}
	})
}

// TestBrokerCloseReleasesEveryRun proves the run map is empty after Close.
func TestBrokerCloseReleasesEveryRun(t *testing.T) {
	broker := newTestBroker(t, &stubClient{answer: "ok"}, func(cfg *Config) { cfg.MaxConcurrentBees = 1 })

	for index := 0; index < 3; index++ {
		spawnQuickRun(t, broker, fmt.Sprintf("run-closed-%d", index))
	}
	if held := retainedRuns(broker); held != 3 {
		t.Fatalf("retained runs = %d, want 3", held)
	}
	if err := broker.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if held := retainedRuns(broker); held != 0 {
		t.Fatalf("retained runs after Close = %d, want 0", held)
	}
	if _, err := broker.Status(context.Background(), "run-closed-0"); !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("Status after Close error = %v, want ErrRunNotFound", err)
	}
}

// activeRunID is the run id whose bee stays running while the other bees of the
// retention tests finish.
const activeRunID = "run-active"

// activeRunBroker builds a broker whose active bee is held open by a gate while
// every other bee finishes immediately.
func activeRunBroker(t *testing.T, mutate func(*Config)) (*LocalBroker, chan struct{}) {
	t.Helper()
	gate := make(chan struct{})
	cfg := Config{
		LLMFactory: func(ctx context.Context, spec RunSpec) (llm.Client, error) {
			if spec.RunID == activeRunID {
				return &stubClient{answer: "ok", gate: gate}, nil
			}
			return &stubClient{answer: "ok"}, nil
		},
		RunnerFactory: testRunnerFactory(t.TempDir()),
		MemoryProbe:   func() (uint64, error) { return 1 << 40, nil },
	}
	if mutate != nil {
		mutate(&cfg)
	}
	broker, err := NewBroker(cfg)
	if err != nil {
		t.Fatalf("NewBroker: %v", err)
	}
	t.Cleanup(func() { _ = broker.Close(context.Background()) })
	return broker, gate
}

// spawnActiveRun starts the gated bee and waits until it is running.
func spawnActiveRun(t *testing.T, broker *LocalBroker) {
	t.Helper()
	if _, err := broker.Spawn(context.Background(), newTestSpec(t, activeRunID)); err != nil {
		t.Fatalf("Spawn %s: %v", activeRunID, err)
	}
	waitFor(t, 5*time.Second, func() bool {
		status, err := broker.Status(context.Background(), activeRunID)
		return err == nil && status.State == StateRunning
	})
}

// spawnQuickRun runs one ungated bee to completion.
func spawnQuickRun(t *testing.T, broker *LocalBroker, runID string) RunStatus {
	t.Helper()
	handle, err := broker.Spawn(context.Background(), newTestSpec(t, runID))
	if err != nil {
		t.Fatalf("Spawn %s: %v", runID, err)
	}
	status, err := handle.Wait(context.Background())
	if err != nil {
		t.Fatalf("Wait %s: %v", runID, err)
	}
	if status.State != StateCompleted {
		t.Fatalf("run %s state = %q, want completed", runID, status.State)
	}
	return status
}

// retainedRuns reports how many runs the broker still holds in memory.
func retainedRuns(broker *LocalBroker) int {
	broker.mu.Lock()
	defer broker.mu.Unlock()
	return len(broker.runs)
}

// fakeClock is a manually advanced clock for the retention tests.
type fakeClock struct {
	mu sync.Mutex
	at time.Time
}

// now reports the current fake time.
func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

// advance moves the fake clock forward.
func (c *fakeClock) advance(delta time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(delta)
	c.mu.Unlock()
}

// nonEmptyLines splits text into its non blank lines.
func nonEmptyLines(text string) []string {
	lines := make([]string, 0, 4)
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
