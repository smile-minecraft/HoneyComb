package orchestrator

import (
	"errors"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// fixedTestClock keeps the state machine tests on one instant.
func fixedTestClock(at time.Time) Clock {
	return func() time.Time { return at }
}

func openTestDispatch(t *testing.T, w *Workflow) protocol.DispatchRun {
	t.Helper()
	run, err := w.OpenDispatch(DispatchRequest{
		DispatchID:   "dispatch-1",
		WorkID:       "work-1",
		ProjectID:    "project-1",
		Role:         protocol.RoleWorker,
		SessionID:    "session-1",
		WorktreePath: "/tmp/worktrees/work-1",
		BranchName:   "feat/work-1",
	})
	if err != nil {
		t.Fatalf("OpenDispatch() = %v", err)
	}
	return run
}

func passGate(t *testing.T, w *Workflow, gate protocol.DecisionGate, tier protocol.AgentTier, by string) {
	t.Helper()
	if _, err := w.RecordDecision(protocol.DecisionGateDecision{
		Gate:       gate,
		DispatchID: "dispatch-1",
		Outcome:    protocol.DecisionGatePassed,
		Summary:    "satisfied",
		Tier:       tier,
		DecidedBy:  by,
	}); err != nil {
		t.Fatalf("RecordDecision(%s) = %v", gate, err)
	}
}

func TestWorkflowOpensQueuedDispatchAtTheLeadLayer(t *testing.T) {
	now := time.Date(2027, 4, 1, 9, 0, 0, 0, time.UTC)
	w := NewWorkflow(fixedTestClock(now))
	run := openTestDispatch(t, w)
	if run.Phase != protocol.OrchestrationPhaseQueued || run.Tier != protocol.TierSubagent {
		t.Fatalf("run = %+v, want a queued subagent run", run)
	}
	if len(run.History) != 1 || run.History[0].Tier != protocol.TierLead {
		t.Fatalf("history = %+v, want the lead opening the run", run.History)
	}
	if _, err := w.OpenDispatch(DispatchRequest{DispatchID: "dispatch-1", WorkID: "work-1", ProjectID: "project-1", Role: protocol.RoleWorker}); err == nil {
		t.Fatal("opening the same dispatch twice must fail")
	}
	if ids := w.DispatchIDs(); len(ids) != 1 || ids[0] != "dispatch-1" {
		t.Fatalf("dispatch ids = %v, want [dispatch-1]", ids)
	}
}

func TestWorkflowAdvancesByLayerAndAdmitsThroughDecisionGates(t *testing.T) {
	now := time.Date(2027, 4, 1, 9, 0, 0, 0, time.UTC)
	w := NewWorkflow(fixedTestClock(now))
	openTestDispatch(t, w)

	if _, err := w.AdvancePhase("dispatch-1", protocol.OrchestrationPhaseClaimed, protocol.TierLead, "lead", "claiming the work"); err != nil {
		t.Fatalf("lead claim = %v", err)
	}
	if _, err := w.AdvancePhase("dispatch-1", protocol.OrchestrationPhaseWorking, protocol.TierLead, "lead", "wrong layer"); !errors.Is(err, ErrTierNotAllowed) {
		t.Fatalf("lead may not drive working: %v", err)
	}
	if _, err := w.AdvancePhase("dispatch-1", protocol.OrchestrationPhaseWorking, protocol.TierSubagent, "worker", "starting"); err != nil {
		t.Fatalf("worker start = %v", err)
	}
	if _, err := w.AdvancePhase("dispatch-1", protocol.OrchestrationPhaseVerifying, protocol.TierSubagent, "worker", "running checks"); err != nil {
		t.Fatalf("worker verify = %v", err)
	}
	if _, err := w.AdvancePhase("dispatch-1", protocol.OrchestrationPhaseReviewing, protocol.TierSubagent, "worker", "skipping gates"); !errors.Is(err, ErrGateRefused) {
		t.Fatalf("entering review without the scope and verify gates must be refused: %v", err)
	}
	passGate(t, w, protocol.DecisionGateScope, protocol.TierSubagent, "worker")
	passGate(t, w, protocol.DecisionGateVerify, protocol.TierSubagent, "worker")
	if _, err := w.AdvancePhase("dispatch-1", protocol.OrchestrationPhaseReviewing, protocol.TierSubagent, "worker", "checks passed"); err != nil {
		t.Fatalf("entering review after the gates passed = %v", err)
	}
	if _, err := w.AdvancePhase("dispatch-1", protocol.OrchestrationPhaseMerging, protocol.TierLead, "lead", "no approval yet"); !errors.Is(err, ErrGateRefused) {
		t.Fatalf("merging without review and merge gates must be refused: %v", err)
	}
	passGate(t, w, protocol.DecisionGateReview, protocol.TierLead, "reviewer")
	passGate(t, w, protocol.DecisionGateMerge, protocol.TierLead, "lead")
	if _, err := w.AdvancePhase("dispatch-1", protocol.OrchestrationPhaseMerging, protocol.TierLead, "lead", "approved"); err != nil {
		t.Fatalf("merging after approval = %v", err)
	}
	run, gates, ok := w.Run("dispatch-1")
	if !ok {
		t.Fatal("Run() must find the dispatch")
	}
	if run.Phase != protocol.OrchestrationPhaseMerging {
		t.Fatalf("phase = %q, want merging", run.Phase)
	}
	if gates.Outcome(protocol.DecisionGateReview) != protocol.DecisionGatePassed {
		t.Fatalf("review gate = %q, want passed", gates.Outcome(protocol.DecisionGateReview))
	}
}

func TestWorkflowRefusesSelfApprovalAndWaiversFromASubagent(t *testing.T) {
	now := time.Date(2027, 4, 1, 9, 0, 0, 0, time.UTC)
	w := NewWorkflow(fixedTestClock(now))
	openTestDispatch(t, w)
	if _, err := w.RecordDecision(protocol.DecisionGateDecision{
		Gate: protocol.DecisionGateReview, DispatchID: "dispatch-1",
		Outcome: protocol.DecisionGatePassed, Tier: protocol.TierSubagent, DecidedBy: "worker",
	}); !errors.Is(err, ErrGateRefused) {
		t.Fatalf("a subagent approving a review must be refused: %v", err)
	}
	if _, err := w.RecordDecision(protocol.DecisionGateDecision{
		Gate: protocol.DecisionGateScope, DispatchID: "dispatch-1",
		Outcome: protocol.DecisionGateWaived, Tier: protocol.TierSubagent, DecidedBy: "worker",
	}); !errors.Is(err, ErrGateRefused) {
		t.Fatalf("a subagent waiving a gate must be refused: %v", err)
	}
	if _, err := w.RecordDecision(protocol.DecisionGateDecision{
		Gate: protocol.DecisionGateScope, DispatchID: "dispatch-1",
		Outcome: protocol.DecisionGateWaived, Tier: protocol.TierLead, DecidedBy: "lead",
	}); err != nil {
		t.Fatalf("the lead may waive a gate: %v", err)
	}
	if _, err := w.RecordDecision(protocol.DecisionGateDecision{
		Gate: protocol.DecisionGateScope, DispatchID: "missing", Outcome: protocol.DecisionGatePassed,
	}); !errors.Is(err, ErrDispatchNotFound) {
		t.Fatalf("a decision for an unknown dispatch = %v", err)
	}
}

func completionReportFor(run protocol.DispatchRun, passed bool) protocol.CompletionReport {
	report := protocol.CompletionReport{
		ID:         "report-1",
		DispatchID: run.DispatchID,
		WorkID:     run.WorkID,
		ProjectID:  run.ProjectID,
		Tier:       run.Tier,
		Role:       run.Role,
		Worker:     "worker",
		Outcome:    protocol.CompletionOutcomeSucceeded,
		Summary:    "delivered the change",
		VerifyRuns: []protocol.VerifyRunReference{{
			EvidenceID:   "verify-1",
			Runner:       "script",
			Script:       "check",
			Passed:       passed,
			ServerIssued: passed,
			RecordedAt:   time.Date(2027, 4, 1, 9, 30, 0, 0, time.UTC),
		}},
		CreatedAt: time.Date(2027, 4, 1, 9, 35, 0, 0, time.UTC),
	}
	return report
}

func TestWorkflowRecordCompletionRequiresVerifiedEvidenceAndTheMergeGate(t *testing.T) {
	now := time.Date(2027, 4, 1, 9, 0, 0, 0, time.UTC)
	w := NewWorkflow(fixedTestClock(now))
	run := openTestDispatch(t, w)
	for _, step := range []struct {
		to   protocol.OrchestrationPhase
		tier protocol.AgentTier
	}{
		{protocol.OrchestrationPhaseClaimed, protocol.TierLead},
		{protocol.OrchestrationPhaseWorking, protocol.TierSubagent},
		{protocol.OrchestrationPhaseVerifying, protocol.TierSubagent},
	} {
		if _, err := w.AdvancePhase("dispatch-1", step.to, step.tier, "actor", "step"); err != nil {
			t.Fatalf("advance to %s = %v", step.to, err)
		}
	}
	unverified := completionReportFor(run, false)
	if _, err := w.RecordCompletion("dispatch-1", unverified); !errors.Is(err, ErrCompletionRefused) {
		t.Fatalf("a succeeded report without passed evidence = %v", err)
	}
	passGate(t, w, protocol.DecisionGateScope, protocol.TierSubagent, "worker")
	passGate(t, w, protocol.DecisionGateVerify, protocol.TierSubagent, "worker")
	if _, err := w.AdvancePhase("dispatch-1", protocol.OrchestrationPhaseReviewing, protocol.TierSubagent, "worker", "checks passed"); err != nil {
		t.Fatalf("entering review = %v", err)
	}
	verified := completionReportFor(run, true)
	if _, err := w.RecordCompletion("dispatch-1", verified); !errors.Is(err, ErrGateRefused) {
		t.Fatalf("completing before the merge gate = %v", err)
	}
	passGate(t, w, protocol.DecisionGateReview, protocol.TierLead, "reviewer")
	passGate(t, w, protocol.DecisionGateMerge, protocol.TierLead, "lead")
	if _, err := w.AdvancePhase("dispatch-1", protocol.OrchestrationPhaseMerging, protocol.TierLead, "lead", "approved"); err != nil {
		t.Fatalf("merging = %v", err)
	}
	wrongDispatch := verified
	wrongDispatch.DispatchID = "dispatch-2"
	if _, err := w.RecordCompletion("dispatch-1", wrongDispatch); !errors.Is(err, ErrCompletionRefused) {
		t.Fatalf("a report of another dispatch = %v", err)
	}
	completed, err := w.RecordCompletion("dispatch-1", verified)
	if err != nil {
		t.Fatalf("RecordCompletion() = %v", err)
	}
	if completed.Phase != protocol.OrchestrationPhaseCompleted {
		t.Fatalf("phase = %q, want completed", completed.Phase)
	}
	stored, ok := w.Completion("dispatch-1")
	if !ok || stored.ID != "report-1" || !stored.VerifyPassed() {
		t.Fatalf("stored completion = %+v, want the verified report", stored)
	}
	if len(stored.VerifyRuns) != 1 || len(completed.History) == 0 {
		t.Fatalf("completion was not kept intact: %+v", stored)
	}
}
