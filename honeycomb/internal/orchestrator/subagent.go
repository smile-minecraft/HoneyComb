package orchestrator

import (
	"context"
	"fmt"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// defaultCancelGrace bounds how long a canceled run may keep running before the
// actor stops waiting for it. A run that outlives the grace period is reported as
// canceled from the spec, so the actor never reads a result that is still being
// written.
const defaultCancelGrace = 5 * time.Second

// subagent is one task-scoped L3 actor. It owns exactly one run: it starts the
// run, measures it against the quota buckets it belongs to, cancels it when a
// bucket trips, and reports the terminal outcome to the lead that started it.
// The actor ends with the run, so no goroutine outlives its task.
type subagent struct {
	sup     *Supervisor
	spec    SubagentSpec
	buckets []*QuotaBucket

	startedAt    time.Time
	quotaStopped bool
	cancelGrace  time.Duration
}

// execute runs the actor from launch to terminal outcome.
func (a *subagent) execute(ctx context.Context) SubagentResult {
	launcher := a.sup.cfg.Launcher
	if launcher == nil {
		return a.failed(fmt.Errorf("%w: no subagent launcher is configured", ErrLaunchFailed))
	}
	run, err := launcher.Launch(ctx, a.spec)
	if err != nil {
		return a.failed(fmt.Errorf("%w: %w", ErrLaunchFailed, err))
	}

	a.startedAt = a.sup.now()
	for _, bucket := range a.buckets {
		bucket.Begin(a.spec.RunID)
	}

	poll := a.sup.cfg.QuotaPollInterval
	if poll <= 0 {
		poll = DefaultQuotaPollInterval
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()

	// The poll interval is coarse on purpose, because every measurement reads the
	// counters of the run through the shared broker. The first measurement
	// therefore runs before the ticker instead of after a full interval, so a run
	// that is already over its budget is stopped at once.
	if result, over := a.stopOverQuota(ctx, run); over {
		return result
	}

	for {
		select {
		case <-run.Done():
			result := a.collect(run, true)
			a.settle(result)
			return result
		case <-ctx.Done():
			finished := a.cancelRun(run)
			result := a.collect(run, finished)
			a.settle(result)
			if a.quotaStopped {
				result.QuotaExceeded = true
			} else {
				result.State = RunCanceled
				result.StopReason = firstNonEmpty(result.StopReason, "canceled")
				result.StopDetail = firstNonEmpty(result.StopDetail, "the supervision tree stopped the run")
			}
			return result
		case <-ticker.C:
			if result, over := a.stopOverQuota(ctx, run); over {
				return result
			}
		}
	}
}

// stopOverQuota measures the run against its quota buckets and, when a bucket is
// over a limit, alerts, cancels the run and reports the terminal result it
// settles. It reports false while every bucket is still inside its limits.
func (a *subagent) stopOverQuota(ctx context.Context, run SubagentRun) (SubagentResult, bool) {
	bucket, dimension, over := a.measure(ctx, run)
	if !over {
		return SubagentResult{}, false
	}
	a.quotaStopped = true
	a.sup.alertQuota(ctx, bucket, dimension, a.spec)
	finished := a.cancelRun(run)
	result := a.collect(run, finished)
	result.QuotaExceeded = true
	a.settle(result)
	return result, true
}

// measure folds the in-flight counters of the run into every quota bucket it
// belongs to and reports the first bucket that is over a limit.
func (a *subagent) measure(ctx context.Context, run SubagentRun) (*QuotaBucket, QuotaDimension, bool) {
	progress := run.Progress(ctx)
	pending := QuotaUsage{Tokens: progress.TotalTokens(), CostUSD: progress.CostUSD}
	for _, bucket := range a.buckets {
		if _, dimension, over := bucket.Observe(pending); over {
			return bucket, dimension, true
		}
	}
	return nil, QuotaDimensionNone, false
}

// cancelRun stops one run and waits for its terminal state, so the worktree the
// run leaves behind is no longer being written by anything. The run is canceled
// with a context that is not itself canceled: a canceled caller must still stop
// its run.
func (a *subagent) cancelRun(run SubagentRun) bool {
	_ = run.Cancel(context.Background())
	grace := a.cancelGrace
	if grace <= 0 {
		grace = defaultCancelGrace
	}
	return awaitDone(run, grace)
}

// awaitDone waits for a run to reach a terminal state, at most for grace.
func awaitDone(run SubagentRun, grace time.Duration) bool {
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-run.Done():
		return true
	case <-timer.C:
		return false
	}
}

// collect builds the terminal result of the run. A run that did not reach a
// terminal state is reported from the spec alone, so nothing reads a result that
// is still being written.
func (a *subagent) collect(run SubagentRun, finished bool) SubagentResult {
	var result SubagentResult
	if finished {
		result = run.Result()
	} else {
		result = SubagentResult{State: RunCanceled, StopReason: "canceled", StopDetail: "the run outlived the cancel grace period"}
	}
	result.RunID = a.spec.RunID
	result.ProjectID = a.spec.ProjectID
	result.WorkID = a.spec.WorkID
	result.Role = a.spec.Role
	result.Model = a.spec.Model
	result.Instance = a.spec.Instance
	if result.WorktreePath == "" {
		result.WorktreePath = a.spec.WorktreePath
	}
	if result.StartedAt.IsZero() {
		result.StartedAt = a.startedAt
	}
	if result.EndedAt.IsZero() {
		result.EndedAt = a.sup.now()
	}
	if a.quotaStopped {
		result.QuotaExceeded = true
	}
	return result
}

// settle releases the in-flight markers of the finished run and charges its
// measured tokens, cost and duration into every bucket it belongs to.
func (a *subagent) settle(result SubagentResult) {
	measured := a.sup.now().Sub(a.startedAt)
	if measured < 0 {
		measured = 0
	}
	tokens := result.InputTokens + result.OutputTokens
	for _, bucket := range a.buckets {
		bucket.End(a.spec.RunID, measured)
		bucket.Charge(tokens, result.CostUSD)
	}
}

// failed builds the terminal result of a run that never started.
func (a *subagent) failed(cause error) SubagentResult {
	now := a.sup.now()
	return SubagentResult{
		RunID:        a.spec.RunID,
		ProjectID:    a.spec.ProjectID,
		WorkID:       a.spec.WorkID,
		Role:         a.spec.Role,
		Model:        a.spec.Model,
		Instance:     a.spec.Instance,
		State:        RunFailed,
		StopReason:   "launch_failed",
		StopDetail:   cause.Error(),
		Error:        cause.Error(),
		WorktreePath: a.spec.WorktreePath,
		StartedAt:    now,
		EndedAt:      now,
	}
}

// roleLabel renders the role of a spec for an alert payload.
func roleLabel(role protocol.SubagentRole) string { return string(role) }
