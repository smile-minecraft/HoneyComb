package engine

import (
	"context"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/work"
)

// CreateWork inserts a work item in the open state at version 1.
func (e *engine) CreateWork(ctx context.Context, in CreateWorkInput) (Work, error) {
	created, err := e.work.CreateWork(ctx, work.CreateInput{
		WorkID:            in.WorkID,
		ProjectID:         in.ProjectID,
		Kind:              in.Kind,
		WorkType:          in.WorkType,
		Title:             in.Title,
		Objective:         in.Objective,
		NonGoals:          in.NonGoals,
		ContextRefs:       in.ContextRefs,
		ScopePaths:        in.ScopePaths,
		Acceptance:        in.Acceptance,
		Risk:              in.Risk,
		Priority:          in.Priority,
		ParentID:          in.ParentID,
		RequireRepro:      in.RequireRepro,
		MaxVerifyAttempts: in.MaxVerifyAttempts,
		BaseCommit:        in.BaseCommit,
		DependsOn:         in.DependsOn,
		Actor:             in.Actor,
	})
	if err != nil {
		return Work{}, err
	}
	return workFromService(created), nil
}

// GetWork loads one work item with its dependency edges and evidence.
func (e *engine) GetWork(ctx context.Context, workID string) (WorkDetail, error) {
	detail, err := e.work.GetWork(ctx, workID)
	if err != nil {
		return WorkDetail{}, err
	}
	evidence := make([]Evidence, 0, len(detail.Evidence))
	for _, item := range detail.Evidence {
		evidence = append(evidence, evidenceFromWork(item))
	}
	return WorkDetail{
		Work:       workFromService(detail.Work),
		DependsOn:  nonNilStrings(detail.DependsOn),
		Dependents: nonNilStrings(detail.Dependents),
		Evidence:   evidence,
	}, nil
}

// ListWork returns the work items matching the filter, ordered by creation
// time then id.
func (e *engine) ListWork(ctx context.Context, in ListWorkInput) ([]Work, error) {
	statuses := make([]work.Status, 0, len(in.Statuses))
	for _, raw := range in.Statuses {
		status, err := work.ParseStatus(raw)
		if err != nil {
			return nil, err
		}
		statuses = append(statuses, status)
	}
	items, err := e.work.ListWork(ctx, work.ListInput{
		Offset:    in.Offset,
		ProjectID: in.ProjectID,
		ParentID:  in.ParentID,
		Owner:     in.Owner,
		Statuses:  statuses,
		Limit:     in.Limit,
	})
	if err != nil {
		return nil, err
	}
	return worksFromService(items), nil
}

// UpdateWork applies a partial update under the optimistic lock, runs the gate
// for any requested status transition and commits the row, its evidence and
// its events atomically.
func (e *engine) UpdateWork(ctx context.Context, in UpdateWorkInput) (Work, error) {
	input := work.UpdateInput{
		WorkID:            in.WorkID,
		ExpectedVersion:   in.ExpectedVersion,
		Actor:             in.Actor,
		Title:             in.Title,
		Objective:         in.Objective,
		NonGoals:          in.NonGoals,
		ContextRefs:       in.ContextRefs,
		ScopePaths:        in.ScopePaths,
		Acceptance:        in.Acceptance,
		Risk:              in.Risk,
		Priority:          in.Priority,
		WorkType:          in.WorkType,
		RequireRepro:      in.RequireRepro,
		MaxVerifyAttempts: in.MaxVerifyAttempts,
		Resolution:        in.Resolution,
		Owner:             in.Owner,
		WorktreePath:      in.WorktreePath,
		BranchName:        in.BranchName,
		WorkerSessionID:   in.WorkerSessionID,
		Takeover:          in.Takeover,
		RefreshBaseCommit: in.RefreshBaseCommit,
		Evidence:          evidenceInputsToWork(in.Evidence),
		AddDependsOn:      in.AddDependsOn,
		RemoveDependsOn:   in.RemoveDependsOn,
	}
	if in.Status != nil {
		status, err := work.ParseStatus(*in.Status)
		if err != nil {
			return Work{}, err
		}
		input.Status = &status
	}
	if in.LeaseTTLSeconds != nil {
		ttl := time.Duration(*in.LeaseTTLSeconds) * time.Second
		input.LeaseTTL = &ttl
	}
	updated, err := e.work.UpdateWork(ctx, input)
	if err != nil {
		return Work{}, err
	}
	return workFromService(updated), nil
}

// RefreshBaseCommit recomputes the work item's base commit from the upstream
// merge-base.
func (e *engine) RefreshBaseCommit(ctx context.Context, in RefreshBaseInput) (Work, error) {
	updated, err := e.work.RefreshBaseCommit(ctx, work.RefreshBaseInput{
		WorkID:          in.WorkID,
		ExpectedVersion: in.ExpectedVersion,
		Actor:           in.Actor,
	})
	if err != nil {
		return Work{}, err
	}
	return workFromService(updated), nil
}

// ReadyWork reports the work items whose dependencies are all done, the greedy
// disjoint batch a dispatcher may run in parallel, the withheld candidates,
// the expired leases and any dependency cycles.
func (e *engine) ReadyWork(ctx context.Context, in ReadyWorkInput) (ReadyResult, error) {
	result, err := e.work.ReadyWork(ctx, work.ReadyInput{
		ProjectID:          in.ProjectID,
		ParentID:           in.ParentID,
		Limit:              in.Limit,
		ExcludeConflicting: in.ExcludeConflicting,
		DisjointBatch:      in.DisjointBatch,
	})
	if err != nil {
		return ReadyResult{}, err
	}
	return readyResultFromService(result), nil
}

// readyResultFromService converts a ready work result.
func readyResultFromService(result work.ReadyResult) ReadyResult {
	converted := ReadyResult{
		Ready:         worksFromService(result.Ready),
		Batch:         worksFromService(result.Batch),
		Excluded:      make([]ExcludedWork, 0, len(result.Excluded)),
		ExpiredLeases: make([]LeaseRef, 0, len(result.ExpiredLeases)),
		Cycles:        result.Cycles,
	}
	if converted.Cycles == nil {
		converted.Cycles = [][]string{}
	}
	for _, item := range result.Excluded {
		converted.Excluded = append(converted.Excluded, ExcludedWork{
			WorkID:            item.WorkID,
			Reason:            item.Reason,
			ConflictingWorkID: item.ConflictingWorkID,
			ConflictingOwner:  item.ConflictingOwner,
			ScopePattern:      item.ScopePattern,
			ConflictPattern:   item.ConflictPattern,
			Cycle:             item.Cycle,
		})
	}
	for _, lease := range result.ExpiredLeases {
		converted.ExpiredLeases = append(converted.ExpiredLeases, LeaseRef{
			WorkID:         lease.WorkID,
			Owner:          lease.Owner,
			LeaseExpiresAt: lease.LeaseExpiresAt,
		})
	}
	return converted
}

// VerifyRun executes the verification contracts in the worktree and records a
// server issued evidence row stamped with the worktree fingerprint.
func (e *engine) VerifyRun(ctx context.Context, in VerifyRunInput) (VerifyRunResult, error) {
	result, err := e.work.VerifyRun(ctx, work.VerifyInput{
		WorkID:          in.WorkID,
		ExpectedVersion: in.ExpectedVersion,
		Actor:           in.Actor,
		Kind:            in.Kind,
		Summary:         in.Summary,
		Contracts:       in.Contracts,
		Timeout:         in.Timeout,
		WorktreePath:    in.WorktreePath,
	})
	if err != nil {
		return VerifyRunResult{}, err
	}
	outcomes := make([]ContractOutcome, 0, len(result.Outcomes))
	for _, outcome := range result.Outcomes {
		outcomes = append(outcomes, ContractOutcome{
			ID:       outcome.ID,
			Command:  outcome.Command,
			ExitCode: outcome.ExitCode,
			Duration: outcome.Duration,
			TimedOut: outcome.TimedOut,
		})
	}
	return VerifyRunResult{
		Work:               workFromService(result.Work),
		Evidence:           evidenceFromWork(result.Evidence),
		ContractIDs:        nonNilStrings(result.ContractIDs),
		WorktreeHash:       result.WorktreeHash,
		Passed:             result.Passed,
		ExitCode:           result.ExitCode,
		LoopBreakerTripped: result.LoopBreakerTripped,
		Outcomes:           outcomes,
	}, nil
}

// ReportCompletion records the structured completion report of a dispatched run
// as server issued evidence of its work item. The report is checked against the
// work item, the scope it allows and the server issued verification evidence it
// quotes before the server stores it and emits work.completion_reported.
func (e *engine) ReportCompletion(ctx context.Context, in ReportCompletionInput) (ReportCompletionResult, error) {
	result, err := e.work.ReportCompletion(ctx, work.CompletionInput{
		WorkID:          in.WorkID,
		ExpectedVersion: in.ExpectedVersion,
		Actor:           in.Actor,
		Report:          in.Report,
	})
	if err != nil {
		return ReportCompletionResult{}, err
	}
	return ReportCompletionResult{
		Work:     workFromService(result.Work),
		Evidence: evidenceFromWork(result.Evidence),
		Report:   result.Report,
	}, nil
}

// ReviewWork records an independent reviewer verdict on a work item in the
// review state.
func (e *engine) ReviewWork(ctx context.Context, in ReviewWorkInput) (ReviewResult, error) {
	result, err := e.work.ReviewWork(ctx, work.ReviewInput{
		WorkID:          in.WorkID,
		ExpectedVersion: in.ExpectedVersion,
		Reviewer:        in.Reviewer,
		Verdict:         in.Verdict,
		Summary:         in.Summary,
		Evidence:        evidenceInputsToWork(in.Evidence),
	})
	if err != nil {
		return ReviewResult{}, err
	}
	return ReviewResult{
		Work:         workFromService(result.Work),
		Evidence:     evidenceFromWork(result.Evidence),
		Verdict:      result.Verdict,
		RejectStreak: result.RejectStreak,
		Escalated:    result.Escalated,
	}, nil
}

// CompleteWork closes out a reviewed work item.
func (e *engine) CompleteWork(ctx context.Context, in CompleteWorkInput) (Work, error) {
	completed, err := e.work.CompleteWork(ctx, work.CompleteInput{
		WorkID:            in.WorkID,
		ExpectedVersion:   in.ExpectedVersion,
		Actor:             in.Actor,
		CompletedCommit:   in.CompletedCommit,
		Resolution:        in.Resolution,
		AcceptanceResults: acceptanceToWork(in.AcceptanceResults),
	})
	if err != nil {
		return Work{}, err
	}
	return workFromService(completed), nil
}
