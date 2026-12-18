package work

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// UpdateInput is a partially applied update of a work item. Pointer fields
// distinguish "not provided" from "set to the zero value", and every update
// must carry the expectedVersion the caller last observed.
//
// Owner is only honoured together with a transition into in_progress: the claim
// gate is the single place that decides who holds a work item, which is what
// makes exclusive claims and takeovers checkable.
type UpdateInput struct {
	WorkID          string
	ExpectedVersion int
	Actor           string

	Title             *string
	Objective         *string
	NonGoals          *[]string
	ContextRefs       *[]string
	ScopePaths        *[]string
	Acceptance        *[]string
	Risk              *string
	Priority          *string
	WorkType          *string
	RequireRepro      *bool
	MaxVerifyAttempts *int
	Status            *Status
	Resolution        *string
	Owner             *string
	WorktreePath      *string
	BranchName        *string
	WorkerSessionID   *string
	BaseCommit        *string
	LeaseTTL          *time.Duration

	Takeover          bool
	RefreshBaseCommit bool
	Evidence          []EvidenceInput
	AddDependsOn      []string
	RemoveDependsOn   []string
}

// RefreshBaseInput requests a base_commit refresh.
type RefreshBaseInput struct {
	WorkID          string
	ExpectedVersion int
	Actor           string
}

// DependencyInput adds or removes one dependency edge.
type DependencyInput struct {
	WorkID          string
	DependsOn       string
	ExpectedVersion int
	Actor           string
}

// UpdateWork applies a partial update under the optimistic lock, runs the gate
// for any requested status transition, and commits the row, its evidence and
// its events atomically. The returned work item carries the new version.
//
// Gates run against the state produced by the field patches of the same call,
// so a caller may attach a ruling or handoff evidence and change scope or
// status in one atomic request.
func (s *Service) UpdateWork(ctx context.Context, in UpdateInput) (Work, error) {
	if strings.TrimSpace(in.WorkID) == "" {
		return Work{}, newError(CodeInvalidArgument, "work id is required", nil)
	}
	if in.ExpectedVersion <= 0 {
		return Work{}, newError(CodeInvalidArgument, "expected_version must be at least 1", map[string]any{"expected_version": in.ExpectedVersion})
	}
	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		return Work{}, newError(CodeInvalidArgument, "actor is required", nil)
	}
	if err := validateUpdateInput(&in); err != nil {
		return Work{}, err
	}

	var result Work
	err := s.store.WithTx(ctx, func(tx *sql.Tx) error {
		now := s.now()
		w, err := loadWork(ctx, tx, in.WorkID)
		if err != nil {
			return err
		}
		if w.Version != in.ExpectedVersion {
			return newError(CodeVersionConflict, "expected version does not match the stored version", map[string]any{
				"work_id":          w.WorkID,
				"expected_version": in.ExpectedVersion,
				"current_version":  w.Version,
			})
		}

		// Evidence attached to this request is stored first so that the gates
		// below can honour rulings and handoffs carried by the same call.
		if _, err := s.insertEvidenceInputs(ctx, tx, w, now, actor, in.Evidence, false); err != nil {
			return err
		}
		evidence, err := listEvidence(ctx, tx, w.WorkID)
		if err != nil {
			return err
		}

		frozenBefore := w.AcceptanceFrozen
		if err := applyFieldPatches(w, in); err != nil {
			return err
		}
		if err := applyAcceptancePatch(w, in, frozenBefore, evidence); err != nil {
			return err
		}
		if err := s.applyDependencyEdges(ctx, tx, w, actor, now, in.AddDependsOn, in.RemoveDependsOn); err != nil {
			return err
		}
		previousBase := w.BaseCommit
		if in.RefreshBaseCommit {
			refreshed, err := s.refreshBase(ctx, w)
			if err != nil {
				return err
			}
			if refreshed {
				if err := s.appendEvent(ctx, tx, w, EventWorkBaseRefreshed, actor, "", map[string]any{
					"previous_base_commit": previousBase,
					"base_commit":          w.BaseCommit,
				}, now); err != nil {
					return err
				}
			}
		}

		w.Version++
		w.UpdatedAt = now
		w.UpdatedBy = actor

		if err := s.applyTransition(ctx, tx, w, in, actor, now, evidence); err != nil {
			return err
		}
		if err := updateWork(ctx, tx, w, in.ExpectedVersion); err != nil {
			return err
		}
		result = *w
		return nil
	})
	if err != nil {
		return Work{}, err
	}
	return result, nil
}

// RefreshBaseCommit moves base_commit to the upstream merge-base of the
// worktree, which is what a BASE_BEHIND_UPSTREAM rejection asks for.
func (s *Service) RefreshBaseCommit(ctx context.Context, in RefreshBaseInput) (Work, error) {
	return s.UpdateWork(ctx, UpdateInput{
		WorkID:            in.WorkID,
		ExpectedVersion:   in.ExpectedVersion,
		Actor:             in.Actor,
		RefreshBaseCommit: true,
	})
}

// AddDependency adds one dependency edge after checking that it does not close
// a cycle.
func (s *Service) AddDependency(ctx context.Context, in DependencyInput) (Work, error) {
	return s.UpdateWork(ctx, UpdateInput{
		WorkID:          in.WorkID,
		ExpectedVersion: in.ExpectedVersion,
		Actor:           in.Actor,
		AddDependsOn:    []string{in.DependsOn},
	})
}

// RemoveDependency drops one dependency edge.
func (s *Service) RemoveDependency(ctx context.Context, in DependencyInput) (Work, error) {
	return s.UpdateWork(ctx, UpdateInput{
		WorkID:          in.WorkID,
		ExpectedVersion: in.ExpectedVersion,
		Actor:           in.Actor,
		RemoveDependsOn: []string{in.DependsOn},
	})
}

// validateUpdateInput rejects malformed values before a transaction is opened.
func validateUpdateInput(in *UpdateInput) error {
	if in.Status != nil && !in.Status.Valid() {
		return newError(CodeInvalidArgument, "unknown work status "+quote(string(*in.Status)), map[string]any{"status": string(*in.Status)})
	}
	if in.LeaseTTL != nil && (*in.LeaseTTL < minLeaseTTL || *in.LeaseTTL > maxLeaseTTL) {
		return newError(CodeInvalidArgument, "lease ttl must be between 1s and 86400s", map[string]any{
			"lease_ttl_seconds": int(in.LeaseTTL.Seconds()),
		})
	}
	if in.MaxVerifyAttempts != nil && *in.MaxVerifyAttempts < 1 {
		return newError(CodeInvalidArgument, "max_verify_attempts must be at least 1", map[string]any{
			"max_verify_attempts": *in.MaxVerifyAttempts,
		})
	}
	if in.Title != nil && strings.TrimSpace(*in.Title) == "" {
		return newError(CodeInvalidArgument, "title cannot be empty", nil)
	}
	if in.Priority != nil && !validPriority(strings.TrimSpace(*in.Priority)) {
		return newError(CodeInvalidArgument, "unknown priority "+quote(*in.Priority), map[string]any{"priority": *in.Priority})
	}
	if in.WorkType != nil && !validWorkType(strings.TrimSpace(*in.WorkType)) {
		return newError(CodeInvalidArgument, "unknown work type "+quote(*in.WorkType), map[string]any{"work_type": *in.WorkType})
	}
	if in.Risk != nil && !validRisk(strings.ToLower(strings.TrimSpace(*in.Risk))) {
		return newError(CodeInvalidArgument, "unknown risk level "+quote(*in.Risk), map[string]any{"risk": *in.Risk})
	}
	return nil
}

// applyFieldPatches copies the provided scalar patches onto w.
func applyFieldPatches(w *Work, in UpdateInput) error {
	if in.Title != nil {
		w.Title = strings.TrimSpace(*in.Title)
	}
	if in.Objective != nil {
		w.Objective = *in.Objective
	}
	if in.NonGoals != nil {
		w.NonGoals = sortedUnique(*in.NonGoals)
	}
	if in.ContextRefs != nil {
		w.ContextRefs = sortedUnique(*in.ContextRefs)
	}
	if in.ScopePaths != nil {
		w.ScopePaths = sortedUnique(*in.ScopePaths)
	}
	if in.Risk != nil {
		w.Risk = strings.ToLower(strings.TrimSpace(*in.Risk))
	}
	if in.Priority != nil {
		w.Priority = strings.TrimSpace(*in.Priority)
	}
	if in.WorkType != nil {
		w.WorkType = strings.TrimSpace(*in.WorkType)
	}
	if in.RequireRepro != nil {
		w.RequireRepro = *in.RequireRepro
	}
	if in.MaxVerifyAttempts != nil {
		value := *in.MaxVerifyAttempts
		w.MaxVerifyAttempts = &value
	}
	if in.Resolution != nil {
		w.Resolution = strings.TrimSpace(*in.Resolution)
	}
	if in.WorktreePath != nil {
		w.WorktreePath = strings.TrimSpace(*in.WorktreePath)
	}
	if in.BranchName != nil {
		w.BranchName = strings.TrimSpace(*in.BranchName)
	}
	if in.WorkerSessionID != nil {
		w.WorkerSessionID = strings.TrimSpace(*in.WorkerSessionID)
	}
	if in.BaseCommit != nil {
		w.BaseCommit = strings.TrimSpace(*in.BaseCommit)
	}
	return nil
}

// applyAcceptancePatch enforces the acceptance freeze. Acceptance criteria are
// frozen as soon as the work leaves the open state; changing them afterwards
// requires a ruling evidence whose topic is acceptance-change, supplied either
// earlier or in the same request.
func applyAcceptancePatch(w *Work, in UpdateInput, frozenBefore bool, evidence []Evidence) error {
	if in.Acceptance == nil {
		return nil
	}
	requested := uniquePreservingOrder(*in.Acceptance)
	if equalStringSlices(w.Acceptance, requested) {
		w.Acceptance = requested
		return nil
	}
	if !frozenBefore {
		w.Acceptance = requested
		return nil
	}
	if !hasRuling(evidence, TopicAcceptanceChange) {
		return newError(CodeAcceptanceFrozen, "acceptance criteria are frozen after the claim; attach a ruling with topic acceptance-change", map[string]any{
			"work_id":      w.WorkID,
			"frozen":       true,
			"accepted_now": w.Acceptance,
			"requested":    requested,
		})
	}
	w.Acceptance = requested
	return nil
}

// refreshBase moves base_commit to the upstream merge-base of the worktree. It
// reports whether the value changed; a work item without a worktree path has
// nothing to refresh and is left untouched.
func (s *Service) refreshBase(ctx context.Context, w *Work) (bool, error) {
	if strings.TrimSpace(w.WorktreePath) == "" {
		return false, nil
	}
	base, err := s.git.UpstreamBase(ctx, w.WorktreePath)
	if err != nil {
		return false, err
	}
	base = strings.TrimSpace(base)
	if base == "" || base == w.BaseCommit {
		return false, nil
	}
	w.BaseCommit = base
	return true, nil
}

// applyDependencyEdges adds and removes dependency edges, rejecting edges that
// would close a cycle and edges that point at unknown work items.
func (s *Service) applyDependencyEdges(ctx context.Context, tx *sql.Tx, w *Work, actor string, now time.Time, add, remove []string) error {
	for _, raw := range add {
		dependsOn := strings.TrimSpace(raw)
		if dependsOn == "" {
			continue
		}
		if dependsOn == w.WorkID {
			return newError(CodeDependencyCycle, "a work item cannot depend on itself", map[string]any{"work_id": w.WorkID})
		}
		if _, err := loadWork(ctx, tx, dependsOn); err != nil {
			return err
		}
		if err := ensureNoCycle(ctx, tx, w.WorkID, dependsOn); err != nil {
			return err
		}
		exists, err := dependencyExists(ctx, tx, w.WorkID, dependsOn)
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO work_dependencies (work_id, depends_on_work_id, created_at) VALUES (?, ?, ?)",
			w.WorkID, dependsOn, formatStamp(now),
		); err != nil {
			return fmt.Errorf("work: insert dependency %q -> %q: %w", w.WorkID, dependsOn, err)
		}
		if err := s.appendEvent(ctx, tx, w, EventWorkDependencyAdded, actor, "", map[string]any{
			"depends_on": dependsOn,
		}, now); err != nil {
			return err
		}
	}
	for _, raw := range remove {
		dependsOn := strings.TrimSpace(raw)
		if dependsOn == "" {
			continue
		}
		result, err := tx.ExecContext(ctx,
			"DELETE FROM work_dependencies WHERE work_id = ? AND depends_on_work_id = ?",
			w.WorkID, dependsOn,
		)
		if err != nil {
			return fmt.Errorf("work: delete dependency %q -> %q: %w", w.WorkID, dependsOn, err)
		}
		if affected, err := result.RowsAffected(); err == nil && affected > 0 {
			if err := s.appendEvent(ctx, tx, w, EventWorkDependencyRemoved, actor, "", map[string]any{
				"depends_on": dependsOn,
			}, now); err != nil {
				return err
			}
		}
	}

	dependencies, err := loadDependencies(ctx, tx, w.WorkID)
	if err != nil {
		return err
	}
	w.DependsOn = dependencies
	return nil
}

// dependencyExists reports whether an edge already exists.
func dependencyExists(ctx context.Context, tx dbtx, workID, dependsOn string) (bool, error) {
	var marker int
	err := tx.QueryRowContext(ctx,
		"SELECT 1 FROM work_dependencies WHERE work_id = ? AND depends_on_work_id = ?",
		workID, dependsOn,
	).Scan(&marker)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	default:
		return false, fmt.Errorf("work: read dependency %q -> %q: %w", workID, dependsOn, err)
	}
}

// ensureNoCycle rejects adding workID -> newDependency when newDependency
// already depends on workID, directly or transitively.
func ensureNoCycle(ctx context.Context, tx dbtx, workID, newDependency string) error {
	visited := map[string]bool{}
	stack := []string{newDependency}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if current == workID {
			return newError(CodeDependencyCycle, "dependency would create a cycle", map[string]any{
				"work_id":    workID,
				"depends_on": newDependency,
			})
		}
		if visited[current] {
			continue
		}
		visited[current] = true
		dependencies, err := loadDependencies(ctx, tx, current)
		if err != nil {
			return err
		}
		stack = append(stack, dependencies...)
	}
	return nil
}
