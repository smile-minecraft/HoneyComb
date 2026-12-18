package orchestrator

import (
	"context"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
	bee "github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// stopReasonReviewSubmitted is the stop reason a reviewer bee reports after it
// submitted its structured review.
const stopReasonReviewSubmitted = "review_submitted"

// stopReasonLoopBreaker is the stop reason a bee reports after its loop breaker
// tripped.
const stopReasonLoopBreaker = "stalled"

// SwarmLauncher adapts a workbee swarm broker to SubagentLauncher, so the
// supervision tree drives real bees while the rest of the package depends only on
// the launcher interface.
type SwarmLauncher struct {
	broker bee.Broker
}

// NewSwarmLauncher builds the adapter of one broker.
func NewSwarmLauncher(broker bee.Broker) *SwarmLauncher {
	return &SwarmLauncher{broker: broker}
}

// Launch spawns one bee and returns the handle the L3 actor watches. The wait for
// the terminal status runs on one goroutine that ends with the run.
func (l *SwarmLauncher) Launch(ctx context.Context, spec SubagentSpec) (SubagentRun, error) {
	handle, err := l.broker.Spawn(ctx, RunSpecOf(spec))
	if err != nil {
		return nil, err
	}
	run := &swarmRun{
		broker: l.broker,
		spec:   spec,
		runID:  handle.RunID,
		done:   make(chan struct{}),
	}
	go run.wait(handle)
	return run, nil
}

// RunSpecOf converts one supervision spec into a broker run spec. It is exported
// so a host can price a run or log the exact spec the tree would hand to the
// broker without starting one.
func RunSpecOf(spec SubagentSpec) bee.RunSpec {
	return bee.RunSpec{
		RunID:          spec.RunID,
		ProjectID:      spec.ProjectID,
		WorkID:         spec.WorkID,
		Role:           spec.Role,
		Model:          spec.Model,
		Prompt:         spec.Prompt,
		WorktreePath:   spec.WorktreePath,
		BranchName:     spec.BranchName,
		ScopePaths:     append([]string(nil), spec.ScopePaths...),
		AllowedPresets: append([]string(nil), spec.AllowedPresets...),
		Budget: bee.BudgetSpec{
			MaxSteps:       spec.Budget.MaxSteps,
			TimeLimit:      spec.Budget.TimeLimit,
			MaxTotalTokens: spec.Budget.MaxTotalTokens,
			MaxCostUSD:     spec.Budget.MaxCostUSD,
		},
	}
}

// swarmRun is the handle of one bee run driven by an L3 actor.
type swarmRun struct {
	broker bee.Broker
	spec   SubagentSpec
	runID  string
	done   chan struct{}

	// result is written once, before done is closed, so a reader that waited for
	// done sees it without a lock.
	result SubagentResult
}

// RunID reports the broker run identifier.
func (r *swarmRun) RunID() string { return r.runID }

// Done closes once the run reached a terminal state.
func (r *swarmRun) Done() <-chan struct{} { return r.done }

// Result reports the terminal outcome of the run.
func (r *swarmRun) Result() SubagentResult { return r.result }

// Progress reports the in-flight counters the broker recorded so far.
func (r *swarmRun) Progress(ctx context.Context) SubagentProgress {
	status, err := r.broker.Status(ctx, r.runID)
	if err != nil {
		return SubagentProgress{}
	}
	return SubagentProgress{
		Steps:        status.Steps,
		InputTokens:  status.InputTokens,
		OutputTokens: status.OutputTokens,
		CostUSD:      status.EstimatedCostUSD,
	}
}

// Cancel stops the run. The broker leaves the worktree in place, so the actor's
// evidence survives a quota trip or a kill switch.
func (r *swarmRun) Cancel(ctx context.Context) error {
	return r.broker.Cancel(ctx, r.runID)
}

// wait blocks until the bee reached a terminal state, then publishes the result
// and closes done. The result is written before the close, so a reader that
// waited for done sees it without a lock.
func (r *swarmRun) wait(handle bee.RunHandle) {
	defer close(r.done)
	status, err := handle.Wait(context.Background())
	r.result = resultFromStatus(r.spec, r.runID, status, err)
}

// resultFromStatus converts one broker status into the terminal result of an L3
// run. The identity columns come from the spec, which is the only place that
// knows the instance the lead assigned.
func resultFromStatus(spec SubagentSpec, runID string, status bee.RunStatus, err error) SubagentResult {
	result := SubagentResult{
		RunID:         runID,
		ProjectID:     spec.ProjectID,
		WorkID:        spec.WorkID,
		Role:          spec.Role,
		Model:         firstNonEmpty(status.Model, spec.Model),
		Instance:      spec.Instance,
		Steps:         status.Steps,
		InputTokens:   status.InputTokens,
		OutputTokens:  status.OutputTokens,
		CostUSD:       status.EstimatedCostUSD,
		FinalMessage:  status.FinalMessage,
		ModifiedFiles: append([]string(nil), status.ModifiedFiles...),
		WorktreePath:  firstNonEmpty(status.WorktreePath, spec.WorktreePath),
		StopReason:    status.StopReason,
		StopDetail:    status.StopDetail,
		StartedAt:     status.StartedAt,
	}
	if status.EndedAt != nil {
		result.EndedAt = *status.EndedAt
	}
	if err != nil {
		result.State = RunFailed
		result.Error = err.Error()
		if result.StopReason == "" {
			result.StopReason = "wait_failed"
		}
		return result
	}
	result.State = stateFromSwarm(status.State)
	result.LoopBreaker = status.StopReason == stopReasonLoopBreaker
	result.Error = status.Error
	if result.Role == protocol.RoleReviewer {
		result.Verdict = verdictFromStatus(status)
	}
	return result
}

// stateFromSwarm maps one broker state onto the terminal state of an L3 run. A
// status that is not terminal, which a completed wait should never report, is
// reported as a failure so a run is never silently treated as successful.
func stateFromSwarm(state bee.RunState) RunState {
	switch state {
	case bee.StateCompleted:
		return RunCompleted
	case bee.StateCanceled:
		return RunCanceled
	default:
		return RunFailed
	}
}

// verdictFromStatus derives the review verdict of a reviewer run from the stop
// reason of the bee harness.
//
// A reviewer that ended without submitting a structured review never approves the
// change: only a submitted review approves, so a crashed, stalled or truncated
// reviewer run sends the work back instead of accepting it silently.
func verdictFromStatus(status bee.RunStatus) string {
	if status.State != bee.StateCompleted {
		return VerdictReject
	}
	if status.StopReason == stopReasonReviewSubmitted {
		return VerdictApprove
	}
	return VerdictReject
}
