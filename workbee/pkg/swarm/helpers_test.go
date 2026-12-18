package swarm

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
)

// testModel is the model identifier used by the tests.
const testModel = "claude-sonnet-4-5"

// stubClient is an llm.Client that replays one plain answer per request. A gate
// channel holds every stream open until the test releases it, so the tests can
// observe bee concurrency without a real provider.
type stubClient struct {
	answer string
	usage  llm.Usage
	gate   <-chan struct{}

	mu       sync.Mutex
	requests []llm.StreamRequest

	inFlight atomic.Int64
	peak     atomic.Int64
}

// Provider implements llm.Client.
func (c *stubClient) Provider() llm.Provider { return llm.ProviderAnthropic }

// Stream implements llm.Client.
func (c *stubClient) Stream(ctx context.Context, req llm.StreamRequest) (<-chan llm.StreamEvent, error) {
	c.mu.Lock()
	c.requests = append(c.requests, req)
	c.mu.Unlock()

	current := c.inFlight.Add(1)
	for {
		peak := c.peak.Load()
		if current <= peak || c.peak.CompareAndSwap(peak, current) {
			break
		}
	}

	events := make(chan llm.StreamEvent)
	go func() {
		defer close(events)
		defer c.inFlight.Add(-1)
		if c.gate != nil {
			select {
			case <-c.gate:
			case <-ctx.Done():
				return
			}
		}
		send := func(event llm.StreamEvent) bool {
			select {
			case events <- event:
				return true
			case <-ctx.Done():
				return false
			}
		}
		usage := c.usage
		if c.answer != "" && !send(llm.StreamEvent{Kind: llm.EventTextDelta, Text: c.answer}) {
			return
		}
		if !send(llm.StreamEvent{Kind: llm.EventUsage, Usage: &usage}) {
			return
		}
		send(llm.StreamEvent{Kind: llm.EventDone, Usage: &usage, StopReason: llm.StopEndTurn})
	}()
	return events, nil
}

// promptOf reports the instructions of the first model request.
func (c *stubClient) promptOf() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.requests) == 0 {
		return ""
	}
	for _, message := range c.requests[0].Messages {
		if text := message.Text(); text != "" {
			return text
		}
	}
	return ""
}

// telemetryRecorder captures every recorded run record.
type telemetryRecorder struct {
	mu      sync.Mutex
	records []protocol.RunTelemetry
	fail    error
}

// RecordTelemetry implements protocol.TelemetrySink.
func (r *telemetryRecorder) RecordTelemetry(ctx context.Context, rec protocol.RunTelemetry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail != nil {
		return r.fail
	}
	r.records = append(r.records, rec)
	return nil
}

// count reports how many records were captured.
func (r *telemetryRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.records)
}

// byRun returns the captured record of one run.
func (r *telemetryRecorder) byRun(runID string) (protocol.RunTelemetry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range r.records {
		if rec.RunID == runID {
			return rec, true
		}
	}
	return protocol.RunTelemetry{}, false
}

// eventRecorder captures every emitted run event.
type eventRecorder struct {
	mu     sync.Mutex
	events []protocol.Event
}

// EmitEvent implements protocol.EventSink.
func (r *eventRecorder) EmitEvent(ctx context.Context, ev protocol.Event) error {
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()
	return nil
}

// kinds reports the kinds of the captured events of one session in order.
func (r *eventRecorder) kinds(sessionID string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	kinds := make([]string, 0, len(r.events))
	for _, ev := range r.events {
		if sessionID == "" || ev.SessionID == sessionID {
			kinds = append(kinds, ev.Kind)
		}
	}
	return kinds
}

// hasKind reports whether a session emitted one event kind.
func (r *eventRecorder) hasKind(sessionID, kind string) bool {
	for _, observed := range r.kinds(sessionID) {
		if observed == kind {
			return true
		}
	}
	return false
}

// testRunnerFactory builds sandbox runners whose spill directory lives under a
// temporary directory, so the tests never touch a shared location.
func testRunnerFactory(spillDir string) RunnerFactory {
	return func(ctx context.Context, spec RunSpec) (*sandbox.Runner, error) {
		role := sandbox.RoleWorker
		if spec.Role == protocol.RoleReviewer {
			role = sandbox.RoleReviewer
		}
		return sandbox.NewRunner(sandbox.Config{Policy: sandbox.Policy{
			Role:           role,
			WorktreeRoot:   spec.WorktreePath,
			ScopePaths:     append([]string(nil), spec.ScopePaths...),
			AllowedPresets: append([]string(nil), spec.AllowedPresets...),
			SpillDir:       filepath.Join(spillDir, "spill"),
		}})
	}
}

// newTestBroker builds a broker with an injected client factory and a memory
// probe that reports plenty of free memory, and closes it when the test ends.
func newTestBroker(t *testing.T, client llm.Client, mutate func(*Config)) *LocalBroker {
	t.Helper()
	cfg := Config{
		LLMFactory: func(ctx context.Context, spec RunSpec) (llm.Client, error) {
			return client, nil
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
	t.Cleanup(func() {
		_ = broker.Close(context.Background())
	})
	return broker
}

// newTestSpec builds a valid worker spec for one run.
func newTestSpec(t *testing.T, runID string) RunSpec {
	t.Helper()
	return RunSpec{
		RunID:        runID,
		ProjectID:    "project-1",
		WorkID:       "item-1",
		Role:         protocol.RoleWorker,
		Model:        testModel,
		Prompt:       "summarise the change",
		WorktreePath: t.TempDir(),
		BranchName:   "feat/test-branch",
		ScopePaths:   []string{"workbee/**"},
	}
}

// waitFor polls condition until it holds or the timeout expires.
func waitFor(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if condition() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("condition did not hold within %s", timeout)
		}
		time.Sleep(time.Millisecond)
	}
}
