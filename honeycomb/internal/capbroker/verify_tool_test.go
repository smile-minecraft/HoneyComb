package capbroker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/execgate"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The identifiers the verify tool tests build their world from.
const (
	verifyProjectID      = "proj-alpha"
	verifyOtherProjectID = "proj-beta"
	verifyWorkID         = "work-alpha-1"
	verifyForeignWorkID  = "work-beta-1"
	verifyWorktree       = "/tmp/honeycomb-verify/work-alpha-1"
	verifyForeignTree    = "/tmp/honeycomb-verify/work-beta-1"
)

// verifyStubEngine answers the two engine calls hivework_verify_run makes. The
// embedded interface covers the rest of engine.Engine, so an unexpected call
// fails loudly instead of answering a fake result.
type verifyStubEngine struct {
	engine.Engine

	mu       sync.Mutex
	works    map[string]engine.WorkDetail
	inputs   []engine.VerifyRunInput
	run      func(context.Context, engine.VerifyRunInput) (engine.VerifyRunResult, error)
	failWith error
}

func (s *verifyStubEngine) GetWork(_ context.Context, workID string) (engine.WorkDetail, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	detail, ok := s.works[workID]
	if !ok {
		return engine.WorkDetail{}, fmt.Errorf("verify stub: unknown work item %q", workID)
	}
	return detail, nil
}

func (s *verifyStubEngine) VerifyRun(ctx context.Context, in engine.VerifyRunInput) (engine.VerifyRunResult, error) {
	s.mu.Lock()
	s.inputs = append(s.inputs, in)
	run := s.run
	failWith := s.failWith
	s.mu.Unlock()
	if run != nil {
		return run(ctx, in)
	}
	if failWith != nil {
		return engine.VerifyRunResult{}, failWith
	}
	return engine.VerifyRunResult{
		Work:        engine.Work{WorkID: in.WorkID, ProjectID: verifyProjectID, WorktreePath: in.WorktreePath},
		Passed:      true,
		ContractIDs: []string{"unit"},
	}, nil
}

// verifyInputs returns the inputs the engine was asked to verify with.
func (s *verifyStubEngine) verifyInputs() []engine.VerifyRunInput {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]engine.VerifyRunInput(nil), s.inputs...)
}

// verifyHarness is the verify tool registered on a real firewall over a stub
// engine.
type verifyHarness struct {
	t        *testing.T
	engine   *verifyStubEngine
	firewall *Firewall
	handler  BuiltinHandler
}

// newVerifyHarness registers hivework_verify_run through RegisterVerifyTool and
// returns the handler the firewall installed.
func newVerifyHarness(t *testing.T, gate *execgate.Gate) *verifyHarness {
	t.Helper()
	stub := &verifyStubEngine{works: map[string]engine.WorkDetail{
		verifyWorkID: {Work: engine.Work{
			WorkID:       verifyWorkID,
			ProjectID:    verifyProjectID,
			WorktreePath: verifyWorktree,
		}},
		verifyForeignWorkID: {Work: engine.Work{
			WorkID:       verifyForeignWorkID,
			ProjectID:    verifyOtherProjectID,
			WorktreePath: verifyForeignTree,
		}},
	}}
	fw, err := NewFirewall(nil)
	if err != nil {
		t.Fatalf("NewFirewall() = %v", err)
	}
	if err := RegisterVerifyTool(fw, stub, gate); err != nil {
		t.Fatalf("RegisterVerifyTool() = %v", err)
	}
	fw.mu.RLock()
	handler := fw.handlers[HiveWorkToolVerifyRun]
	fw.mu.RUnlock()
	if handler == nil {
		t.Fatalf("RegisterVerifyTool did not install a handler for %q", HiveWorkToolVerifyRun)
	}
	return &verifyHarness{t: t, engine: stub, firewall: fw, handler: handler}
}

// verifySession builds the session of one project bound to the alpha work item.
func verifySession(role string) SessionContext {
	return SessionContext{
		Actor:     "lead-1",
		Role:      role,
		DomainID:  "domain-1",
		ProjectID: verifyProjectID,
		WorkID:    verifyWorkID,
	}
}

// call runs the registered handler the way the firewall would: the session
// identity is bound over the arguments before dispatch.
func (h *verifyHarness) call(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	if args == nil {
		args = map[string]any{}
	}
	return h.handler(ctx, sess, bindSessionContext(sess, args))
}

// callRaw runs the registered handler with the arguments exactly as given, the
// way a host that installs the handler without the firewall dispatch would. The
// handler has to refuse on its own, which is the defence in depth these tests
// cover.
func (h *verifyHarness) callRaw(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	if args == nil {
		args = map[string]any{}
	}
	return h.handler(ctx, sess, args)
}

func TestVerifyToolDeclaration(t *testing.T) {
	tool := VerifyTool()
	if tool.Name != HiveWorkToolVerifyRun || HiveWorkToolVerifyRun != "hivework_verify_run" {
		t.Fatalf("tool name = %q, want %q", tool.Name, HiveWorkToolVerifyRun)
	}
	if tool.ReadOnly {
		t.Fatal("hivework_verify_run is registered read-only, but it starts host commands")
	}
	if !tool.BindContext {
		t.Fatal("hivework_verify_run is not bound to the session context")
	}
	properties := schemaProperties(t, tool)
	if _, ok := properties["work_id"]; !ok {
		t.Fatalf("schema properties %v do not carry work_id", properties)
	}
	for _, identity := range []string{"actor", "project_id", "projectId"} {
		if _, ok := properties[identity]; ok {
			t.Fatalf("schema exposes the identity argument %q, which the session binding must supply", identity)
		}
	}
}

func TestRegisterVerifyToolRequiresFirewall(t *testing.T) {
	if err := RegisterVerifyTool(nil, &verifyStubEngine{}, nil); !errors.Is(err, ErrVerifyToolFirewallMissing) {
		t.Fatalf("RegisterVerifyTool(nil, ...) = %v, want ErrVerifyToolFirewallMissing", err)
	}
}

func TestVerifyToolFailsClosedWithoutEngine(t *testing.T) {
	fw, err := NewFirewall(nil)
	if err != nil {
		t.Fatalf("NewFirewall() = %v", err)
	}
	if err := RegisterVerifyTool(fw, nil, nil); err != nil {
		t.Fatalf("RegisterVerifyTool() = %v", err)
	}
	fw.mu.RLock()
	handler := fw.handlers[HiveWorkToolVerifyRun]
	fw.mu.RUnlock()
	if handler == nil {
		t.Fatalf("RegisterVerifyTool did not install a handler for %q", HiveWorkToolVerifyRun)
	}
	result, err := handler(context.Background(), verifySession(protocol.RunRoleLead), map[string]any{"work_id": verifyWorkID})
	if !errors.Is(err, ErrHiveWorkEngineMissing) {
		t.Fatalf("handler error = %v, want ErrHiveWorkEngineMissing", err)
	}
	if !result.IsError && len(result.Content) != 0 {
		t.Fatalf("handler result = %+v, want an empty result", result)
	}
}

func TestVerifyToolRunsWithoutGate(t *testing.T) {
	harness := newVerifyHarness(t, nil)
	sess := verifySession(protocol.RunRoleLead)

	result, err := harness.call(context.Background(), sess, map[string]any{
		"work_id":         verifyWorkID,
		"summary":         "unit suite",
		"contracts":       []any{"unit"},
		"timeout_seconds": float64(90),
		"actor":           "forged-actor",
		"project_id":      verifyOtherProjectID,
	})
	if err != nil {
		t.Fatalf("hivework_verify_run() = %v", err)
	}
	var decoded engine.VerifyRunResult
	decodeHiveWorkResult(t, result, &decoded)
	if !decoded.Passed {
		t.Fatalf("decoded result %+v is not passed", decoded)
	}

	inputs := harness.engine.verifyInputs()
	if len(inputs) != 1 {
		t.Fatalf("engine received %d verification runs, want 1", len(inputs))
	}
	input := inputs[0]
	if input.WorkID != verifyWorkID {
		t.Fatalf("input work id = %q, want %q", input.WorkID, verifyWorkID)
	}
	if input.Actor != sess.Actor {
		t.Fatalf("input actor = %q, want the session actor %q", input.Actor, sess.Actor)
	}
	if input.WorktreePath != verifyWorktree {
		t.Fatalf("input worktree = %q, want the registered worktree %q", input.WorktreePath, verifyWorktree)
	}
	if len(input.Contracts) != 1 || input.Contracts[0] != "unit" {
		t.Fatalf("input contracts = %v, want [unit]", input.Contracts)
	}
	if input.Timeout != 90*time.Second {
		t.Fatalf("input timeout = %v, want 90s", input.Timeout)
	}
}

func TestVerifyToolRejectsReadOnlyRoles(t *testing.T) {
	gate := execgate.New(2)
	harness := newVerifyHarness(t, gate)

	for _, role := range []string{protocol.RunRoleBot, protocol.RunRoleReviewer} {
		sess := verifySession(role)
		result, err := harness.call(context.Background(), sess, map[string]any{"work_id": verifyWorkID})
		if err == nil {
			t.Fatalf("role %q was allowed to run hivework_verify_run", role)
		}
		if !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("role %q error = %v, want ErrPolicyDenied", role, err)
		}
		var policyErr *PolicyError
		if !errors.As(err, &policyErr) {
			t.Fatalf("role %q error = %v, want a *PolicyError", role, err)
		}
		if policyErr.Tool != HiveWorkToolVerifyRun || policyErr.Server != BuiltinServer {
			t.Fatalf("role %q policy error = %+v, want tool %q on %q", role, policyErr, HiveWorkToolVerifyRun, BuiltinServer)
		}
		if len(result.Content) != 0 {
			t.Fatalf("role %q received a result payload %+v", role, result)
		}
	}
	if runs := harness.engine.verifyInputs(); len(runs) != 0 {
		t.Fatalf("a refused role reached the engine %d times", len(runs))
	}
	if snapshot := gate.Snapshot(); snapshot.Acquires != 0 {
		t.Fatalf("a refused role took %d heavy exec slots, want 0", snapshot.Acquires)
	}
}

func TestVerifyToolRejectsCrossProjectWork(t *testing.T) {
	gate := execgate.New(2)
	harness := newVerifyHarness(t, gate)
	sess := verifySession(protocol.RunRoleLead)

	// The session of proj-alpha names a work item that belongs to proj-beta.
	_, err := harness.callRaw(context.Background(), sess, map[string]any{"work_id": verifyForeignWorkID})
	if err == nil {
		t.Fatal("a work item of another project was verified")
	}
	if !errors.Is(err, ErrPolicyDenied) || !errors.Is(err, ErrHiveWorkScopeDenied) {
		t.Fatalf("cross-project error = %v, want a policy denial with ErrHiveWorkScopeDenied", err)
	}
	if runs := harness.engine.verifyInputs(); len(runs) != 0 {
		t.Fatalf("the engine ran %d verifications for a foreign work item", len(runs))
	}

	// A forged project id is refused before the engine is consulted as well.
	sess.WorkID = ""
	_, err = harness.callRaw(context.Background(), sess, map[string]any{
		"work_id":    verifyWorkID,
		"project_id": verifyOtherProjectID,
	})
	if !errors.Is(err, ErrHiveWorkScopeDenied) {
		t.Fatalf("forged project id error = %v, want ErrHiveWorkScopeDenied", err)
	}
	if runs := harness.engine.verifyInputs(); len(runs) != 0 {
		t.Fatalf("the engine ran %d verifications for a forged project id", len(runs))
	}
	if snapshot := gate.Snapshot(); snapshot.Acquires != 0 {
		t.Fatalf("a refused call took %d heavy exec slots, want 0", snapshot.Acquires)
	}

	// Through the firewall binding a foreign work id never reaches the engine:
	// the session work id is written over it, so the run verifies the work the
	// session is bound to.
	if _, err := harness.call(context.Background(), verifySession(protocol.RunRoleLead), map[string]any{"work_id": verifyForeignWorkID}); err != nil {
		t.Fatalf("hivework_verify_run() with a bound session = %v", err)
	}
	runs := harness.engine.verifyInputs()
	if len(runs) != 1 || runs[0].WorkID != verifyWorkID {
		t.Fatalf("the bound session verified %v, want the session work item %q", runs, verifyWorkID)
	}
}

func TestVerifyToolRejectsForeignWorktreePath(t *testing.T) {
	harness := newVerifyHarness(t, nil)
	sess := verifySession(protocol.RunRoleLead)

	_, err := harness.call(context.Background(), sess, map[string]any{
		"work_id":       verifyWorkID,
		"worktree_path": "/tmp/hivework-somewhere-else",
	})
	if !errors.Is(err, ErrHiveWorkScopeDenied) {
		t.Fatalf("foreign worktree error = %v, want ErrHiveWorkScopeDenied", err)
	}
	if runs := harness.engine.verifyInputs(); len(runs) != 0 {
		t.Fatalf("the engine ran %d verifications in a foreign worktree", len(runs))
	}

	// Naming the registered worktree is accepted.
	if _, err := harness.call(context.Background(), sess, map[string]any{
		"work_id":       verifyWorkID,
		"worktree_path": verifyWorktree,
	}); err != nil {
		t.Fatalf("hivework_verify_run() with the registered worktree = %v", err)
	}
	if runs := harness.engine.verifyInputs(); len(runs) != 1 {
		t.Fatalf("the engine ran %d verifications, want 1", len(runs))
	}
}

func TestVerifyToolRequiresWorkItem(t *testing.T) {
	harness := newVerifyHarness(t, nil)
	sess := verifySession(protocol.RunRoleLead)
	sess.WorkID = ""

	_, err := harness.call(context.Background(), sess, map[string]any{})
	if err == nil {
		t.Fatal("hivework_verify_run ran without a work item")
	}
	if errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("missing work item error = %v, want a plain argument error", err)
	}
	if runs := harness.engine.verifyInputs(); len(runs) != 0 {
		t.Fatalf("the engine ran %d verifications without a work item", len(runs))
	}
}

func TestVerifyToolPropagatesEngineFailure(t *testing.T) {
	harness := newVerifyHarness(t, nil)
	harness.engine.failWith = errors.New("verify stub: contract command failed")

	_, err := harness.call(context.Background(), verifySession(protocol.RunRoleLead), map[string]any{"work_id": verifyWorkID})
	if err == nil || !errors.Is(err, harness.engine.failWith) {
		t.Fatalf("engine failure error = %v, want the engine error", err)
	}
}

func TestVerifyToolHoldsGateSlotForTheRun(t *testing.T) {
	gate := execgate.New(1)
	harness := newVerifyHarness(t, gate)
	ctx := context.Background()
	sess := verifySession(protocol.RunRoleLead)

	// The test takes the only slot first, so the tool has to queue for one.
	held, err := gate.Acquire(ctx, "test-holder")
	if err != nil {
		t.Fatalf("gate.Acquire() = %v", err)
	}

	waitCtx, cancel := context.WithTimeout(ctx, 40*time.Millisecond)
	defer cancel()
	_, err = harness.call(waitCtx, sess, map[string]any{"work_id": verifyWorkID})
	if !errors.Is(err, execgate.ErrCanceled) {
		t.Fatalf("hivework_verify_run() while the gate is full = %v, want execgate.ErrCanceled", err)
	}
	if runs := harness.engine.verifyInputs(); len(runs) != 0 {
		t.Fatalf("the engine ran %d verifications without holding a slot", len(runs))
	}

	held()
	if _, err := harness.call(ctx, sess, map[string]any{"work_id": verifyWorkID}); err != nil {
		t.Fatalf("hivework_verify_run() after the slot was freed = %v", err)
	}
	if runs := harness.engine.verifyInputs(); len(runs) != 1 {
		t.Fatalf("the engine ran %d verifications after the slot was freed, want 1", len(runs))
	}
	if snapshot := gate.Snapshot(); snapshot.InUse != 0 {
		t.Fatalf("the slot was not released after the run: %+v", snapshot)
	}
}

func TestConcurrentVerifyRunsStayWithinGateCapacity(t *testing.T) {
	const (
		capacity = 2
		callers  = 8
		holdFor  = 15 * time.Millisecond
	)
	gate := execgate.New(capacity)
	harness := newVerifyHarness(t, gate)
	sess := verifySession(protocol.RunRoleLead)
	ctx := context.Background()

	var inFlight atomic.Int64
	var observedPeak atomic.Int64
	harness.engine.run = func(_ context.Context, in engine.VerifyRunInput) (engine.VerifyRunResult, error) {
		current := inFlight.Add(1)
		for {
			peak := observedPeak.Load()
			if current <= peak || observedPeak.CompareAndSwap(peak, current) {
				break
			}
		}
		time.Sleep(holdFor)
		inFlight.Add(-1)
		return engine.VerifyRunResult{
			Work:   engine.Work{WorkID: in.WorkID, ProjectID: verifyProjectID},
			Passed: true,
		}, nil
	}

	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			result, err := harness.call(ctx, sess, map[string]any{
				"work_id": verifyWorkID,
				"summary": fmt.Sprintf("caller %d", i),
			})
			if err != nil {
				errs <- err
				return
			}
			if result.IsError {
				errs <- fmt.Errorf("tool answered an error: %+v", result.Content)
			}
		}()
	}
	close(start)

	// The batch has to queue behind the two slots while it runs.
	deadline := time.Now().Add(3 * time.Second)
	for {
		if gate.Snapshot().Queued > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no caller ever queued behind the gate: %+v", gate.Snapshot())
		}
		time.Sleep(time.Millisecond)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("hivework_verify_run() = %v", err)
	}

	if peak := observedPeak.Load(); peak > capacity {
		t.Fatalf("observed concurrent verifications %d exceed the capacity %d", peak, capacity)
	}
	snapshot := gate.Snapshot()
	if snapshot.Peak > capacity {
		t.Fatalf("gate peak %d exceeds the capacity %d", snapshot.Peak, capacity)
	}
	if snapshot.Peak < 2 {
		t.Fatalf("gate peak %d never used the two slots in parallel", snapshot.Peak)
	}
	if snapshot.Acquires != callers {
		t.Fatalf("gate acquires = %d, want %d", snapshot.Acquires, callers)
	}
	if snapshot.InUse != 0 || snapshot.Queued != 0 {
		t.Fatalf("gate still busy after the batch: %+v", snapshot)
	}
	if runs := harness.engine.verifyInputs(); len(runs) != callers {
		t.Fatalf("the engine ran %d verifications, want %d", len(runs), callers)
	}
}

func TestConcurrentVerifyRunsAreThrottledByMemoryGuard(t *testing.T) {
	const (
		capacity = 4
		callers  = 5
	)
	gate := execgate.New(capacity)
	gate.SetMemoryCheck(func() bool { return true })
	harness := newVerifyHarness(t, gate)
	sess := verifySession(protocol.RunRoleLead)
	ctx := context.Background()

	var inFlight atomic.Int64
	var observedPeak atomic.Int64
	harness.engine.run = func(_ context.Context, in engine.VerifyRunInput) (engine.VerifyRunResult, error) {
		current := inFlight.Add(1)
		for {
			peak := observedPeak.Load()
			if current <= peak || observedPeak.CompareAndSwap(peak, current) {
				break
			}
		}
		time.Sleep(2 * time.Millisecond)
		inFlight.Add(-1)
		return engine.VerifyRunResult{
			Work:   engine.Work{WorkID: in.WorkID, ProjectID: verifyProjectID},
			Passed: true,
		}, nil
	}

	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := harness.call(ctx, sess, map[string]any{"work_id": verifyWorkID}); err != nil {
				t.Errorf("hivework_verify_run() = %v", err)
			}
		}()
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the memory guard deadlocked the verification: the baseline slot was never handed out")
	}

	if peak := observedPeak.Load(); peak != 1 {
		t.Fatalf("observed concurrent verifications under memory pressure = %d, want 1", peak)
	}
	snapshot := gate.Snapshot()
	if snapshot.MemoryThrottled == 0 {
		t.Fatalf("gate reports no throttled verification under memory pressure: %+v", snapshot)
	}
	if snapshot.Acquires != callers {
		t.Fatalf("gate acquires = %d, want %d", snapshot.Acquires, callers)
	}
}

func TestVerifyToolResultIsJSONDocument(t *testing.T) {
	harness := newVerifyHarness(t, nil)
	result, err := harness.call(context.Background(), verifySession(protocol.RunRoleLead), map[string]any{"work_id": verifyWorkID})
	if err != nil {
		t.Fatalf("hivework_verify_run() = %v", err)
	}
	if result.IsError {
		t.Fatalf("tool result is an error: %+v", result.Content)
	}
	if len(result.Content) != 1 || result.Content[0].Type != "text" {
		t.Fatalf("tool result content = %+v, want one text block", result.Content)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal([]byte(result.Content[0].Text), &document); err != nil {
		t.Fatalf("tool result is not a JSON document: %v", err)
	}
	for _, field := range []string{"work", "passed", "contractIds"} {
		if _, ok := document[field]; !ok {
			t.Fatalf("tool result %v is missing %q", document, field)
		}
	}
}
