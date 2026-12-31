package orchestrator

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The orchestration state machine is the named home of the three layers of a
// HoneyComb project: the L2 project lead opens a dispatch and admits a merge,
// the L3 subagent run works, verifies and is reviewed, and every phase change
// passes the decision gates that belong to it. It does not invent a transition
// table of its own: it drives protocol.DispatchRun and
// protocol.DecisionGateSet, so a run, its progress checkpoints and its
// completion report all quote the same dispatch identifier.
var (
	// ErrDispatchNotFound reports a dispatch identifier no run was opened for.
	ErrDispatchNotFound = errors.New("orchestrator: dispatch not found")
	// ErrGateRefused reports a decision gate the change did not pass.
	ErrGateRefused = errors.New("orchestrator: decision gate refused the change")
	// ErrTierNotAllowed reports a phase change a layer may not drive.
	ErrTierNotAllowed = errors.New("orchestrator: the tier may not drive this phase")
	// ErrCompletionRefused reports a completion report that does not match its run.
	ErrCompletionRefused = errors.New("orchestrator: completion report refused")
)

// DispatchRequest opens one L3 run for one work item.
type DispatchRequest struct {
	DispatchID   string
	WorkID       string
	ProjectID    string
	PlanID       string
	Role         protocol.SubagentRole
	SessionID    string
	WorktreePath string
	BranchName   string
	BaseCommit   string
}

type dispatchState struct {
	run        protocol.DispatchRun
	gates      protocol.DecisionGateSet
	completion *protocol.CompletionReport
}

// Workflow is the orchestration state machine of one daemon: the dispatch runs
// it opened and the decision gates answered for them.
type Workflow struct {
	mu    sync.Mutex
	clock Clock
	runs  map[string]*dispatchState
	order []string
}

// NewWorkflow builds an empty state machine. A nil clock reads the wall clock.
func NewWorkflow(clock Clock) *Workflow {
	if clock == nil {
		clock = time.Now
	}
	return &Workflow{clock: clock, runs: map[string]*dispatchState{}}
}

func (w *Workflow) now() time.Time {
	if w == nil || w.clock == nil {
		return time.Now().UTC()
	}
	return w.clock().UTC()
}

// TierForPhase names the layer that drives a phase change: the L2 lead opens,
// claims and admits a merge, the L3 run works, verifies and is reviewed.
func TierForPhase(to protocol.OrchestrationPhase) protocol.AgentTier {
	switch to {
	case protocol.OrchestrationPhaseWorking, protocol.OrchestrationPhaseVerifying, protocol.OrchestrationPhaseReviewing, protocol.OrchestrationPhaseFailed:
		return protocol.TierSubagent
	default:
		return protocol.TierLead
	}
}

// OpenDispatch opens a queued L3 run for one work item. The L2 lead owns the
// opening, which the first transition of the run records.
func (w *Workflow) OpenDispatch(req DispatchRequest) (protocol.DispatchRun, error) {
	if w == nil {
		return protocol.DispatchRun{}, errors.New("orchestrator: nil workflow")
	}
	at := w.now()
	run, err := protocol.NewDispatchRun(req.DispatchID, req.WorkID, req.ProjectID, req.Role, at)
	if err != nil {
		return protocol.DispatchRun{}, err
	}
	run.PlanID = strings.TrimSpace(req.PlanID)
	run.SessionID = strings.TrimSpace(req.SessionID)
	run.WorktreePath = strings.TrimSpace(req.WorktreePath)
	run.BranchName = strings.TrimSpace(req.BranchName)
	run.BaseCommit = strings.TrimSpace(req.BaseCommit)
	if err := run.Validate(); err != nil {
		return protocol.DispatchRun{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, exists := w.runs[run.DispatchID]; exists {
		return protocol.DispatchRun{}, fmt.Errorf("orchestrator: dispatch %q was already opened", run.DispatchID)
	}
	w.runs[run.DispatchID] = &dispatchState{
		run:   run,
		gates: protocol.DecisionGateSet{DispatchID: run.DispatchID},
	}
	w.order = append(w.order, run.DispatchID)
	return cloneRun(run), nil
}

// AdvancePhase moves one run to the next phase. The change has to be allowed by
// the transition table, its layer has to drive it and every decision gate the
// target phase requires has to be passed or waived.
func (w *Workflow) AdvancePhase(dispatchID string, to protocol.OrchestrationPhase, tier protocol.AgentTier, actor, reason string) (protocol.DispatchRun, error) {
	if w == nil {
		return protocol.DispatchRun{}, errors.New("orchestrator: nil workflow")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	state, ok := w.runs[strings.TrimSpace(dispatchID)]
	if !ok {
		return protocol.DispatchRun{}, fmt.Errorf("%w: %s", ErrDispatchNotFound, dispatchID)
	}
	if to != protocol.OrchestrationPhaseBlocked && to != protocol.OrchestrationPhaseCancelled {
		if want := TierForPhase(to); tier != want {
			return protocol.DispatchRun{}, fmt.Errorf("%w: %q belongs to tier %s, not %s", ErrTierNotAllowed, to, want, tier)
		}
	}
	if err := state.gates.Admit(state.run.Phase, to); err != nil {
		return protocol.DispatchRun{}, fmt.Errorf("%w: %v", ErrGateRefused, err)
	}
	next, err := state.run.Advance(to, tier, actor, reason, w.now())
	if err != nil {
		return protocol.DispatchRun{}, err
	}
	state.run = next
	return cloneRun(next), nil
}

// RecordDecision answers one decision gate of one run. The lead and a person
// may waive a gate; a subagent never approves the review or merge gate of its
// own run, so a run can never wave itself through.
func (w *Workflow) RecordDecision(decision protocol.DecisionGateDecision) (protocol.DecisionGateSet, error) {
	if w == nil {
		return protocol.DecisionGateSet{}, errors.New("orchestrator: nil workflow")
	}
	dispatchID := strings.TrimSpace(decision.DispatchID)
	if dispatchID == "" {
		return protocol.DecisionGateSet{}, fmt.Errorf("%w: dispatchId is required", ErrGateRefused)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	state, ok := w.runs[dispatchID]
	if !ok {
		return protocol.DecisionGateSet{}, fmt.Errorf("%w: %s", ErrDispatchNotFound, dispatchID)
	}
	if decision.Outcome == "" {
		decision.Outcome = protocol.DecisionGatePending
	}
	if decision.Outcome != protocol.DecisionGatePending && decision.DecidedAt == nil {
		at := w.now()
		decision.DecidedAt = &at
	}
	switch decision.Outcome {
	case protocol.DecisionGateWaived:
		if decision.Tier == protocol.TierSubagent {
			return protocol.DecisionGateSet{}, fmt.Errorf("%w: a waiver names the lead or a person", ErrGateRefused)
		}
	case protocol.DecisionGatePassed:
		if decision.Tier == protocol.TierSubagent && (decision.Gate == protocol.DecisionGateReview || decision.Gate == protocol.DecisionGateMerge) {
			return protocol.DecisionGateSet{}, fmt.Errorf("%w: a subagent never approves its own %s gate", ErrGateRefused, decision.Gate)
		}
	}
	gates, err := state.gates.Decide(decision)
	if err != nil {
		return protocol.DecisionGateSet{}, fmt.Errorf("%w: %v", ErrGateRefused, err)
	}
	state.gates = gates
	return cloneGates(gates), nil
}

// RecordCompletion attaches the structured completion report of a run and moves
// it to completed. The report has to belong to the run (same dispatch, work,
// project, tier and role), has to validate and, when the run succeeded, has to
// carry server issued verification evidence.
func (w *Workflow) RecordCompletion(dispatchID string, report protocol.CompletionReport) (protocol.DispatchRun, error) {
	if w == nil {
		return protocol.DispatchRun{}, errors.New("orchestrator: nil workflow")
	}
	dispatchID = strings.TrimSpace(dispatchID)
	if report.DispatchID != dispatchID {
		return protocol.DispatchRun{}, fmt.Errorf("%w: report names dispatch %q, not %q", ErrCompletionRefused, report.DispatchID, dispatchID)
	}
	if err := report.Validate(); err != nil {
		return protocol.DispatchRun{}, fmt.Errorf("%w: %v", ErrCompletionRefused, err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	state, ok := w.runs[dispatchID]
	if !ok {
		return protocol.DispatchRun{}, fmt.Errorf("%w: %s", ErrDispatchNotFound, dispatchID)
	}
	run := state.run
	if report.WorkID != run.WorkID {
		return protocol.DispatchRun{}, fmt.Errorf("%w: report names work %q, the run belongs to %q", ErrCompletionRefused, report.WorkID, run.WorkID)
	}
	if report.ProjectID != run.ProjectID {
		return protocol.DispatchRun{}, fmt.Errorf("%w: report names project %q, the run belongs to %q", ErrCompletionRefused, report.ProjectID, run.ProjectID)
	}
	if report.Tier != run.Tier {
		return protocol.DispatchRun{}, fmt.Errorf("%w: report names tier %s, the run is %s", ErrCompletionRefused, report.Tier, run.Tier)
	}
	if report.Role != run.Role {
		return protocol.DispatchRun{}, fmt.Errorf("%w: report names role %s, the run is %s", ErrCompletionRefused, report.Role, run.Role)
	}
	if report.Outcome == protocol.CompletionOutcomeSucceeded && !report.VerifyPassed() {
		return protocol.DispatchRun{}, fmt.Errorf("%w: a succeeded run needs a passed server issued verification", ErrCompletionRefused)
	}
	if err := state.gates.Admit(run.Phase, protocol.OrchestrationPhaseCompleted); err != nil {
		return protocol.DispatchRun{}, fmt.Errorf("%w: %v", ErrGateRefused, err)
	}
	next, err := run.Advance(protocol.OrchestrationPhaseCompleted, protocol.TierLead, report.Worker, report.Summary, w.now())
	if err != nil {
		return protocol.DispatchRun{}, err
	}
	stored := report
	state.run = next
	state.completion = &stored
	return cloneRun(next), nil
}

// Run returns the run and the gates of one dispatch, copied so a caller cannot
// change the recorded history.
func (w *Workflow) Run(dispatchID string) (protocol.DispatchRun, protocol.DecisionGateSet, bool) {
	if w == nil {
		return protocol.DispatchRun{}, protocol.DecisionGateSet{}, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	state, ok := w.runs[strings.TrimSpace(dispatchID)]
	if !ok {
		return protocol.DispatchRun{}, protocol.DecisionGateSet{}, false
	}
	return cloneRun(state.run), cloneGates(state.gates), true
}

// Completion returns the completion report recorded for one dispatch.
func (w *Workflow) Completion(dispatchID string) (protocol.CompletionReport, bool) {
	if w == nil {
		return protocol.CompletionReport{}, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	state, ok := w.runs[strings.TrimSpace(dispatchID)]
	if !ok || state.completion == nil {
		return protocol.CompletionReport{}, false
	}
	return cloneReport(*state.completion), true
}

// DispatchIDs returns the dispatch identifiers in the order they were opened.
func (w *Workflow) DispatchIDs() []string {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.order...)
}

func cloneRun(run protocol.DispatchRun) protocol.DispatchRun {
	out := run
	out.History = append([]protocol.OrchestrationTransition(nil), run.History...)
	return out
}

func cloneGates(gates protocol.DecisionGateSet) protocol.DecisionGateSet {
	out := protocol.DecisionGateSet{DispatchID: gates.DispatchID}
	out.Decisions = append([]protocol.DecisionGateDecision(nil), gates.Decisions...)
	return out
}

func cloneReport(report protocol.CompletionReport) protocol.CompletionReport {
	out := report
	out.FilesModified = append([]protocol.ModifiedFile(nil), report.FilesModified...)
	out.ScopePaths = append([]string(nil), report.ScopePaths...)
	out.VerifyRuns = append([]protocol.VerifyRunReference(nil), report.VerifyRuns...)
	out.FollowUps = append([]string(nil), report.FollowUps...)
	return out
}
