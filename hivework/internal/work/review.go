package work

import (
	"context"
	"database/sql"
	"strings"
)

// ReviewInput carries one reviewer verdict.
type ReviewInput struct {
	WorkID          string
	ExpectedVersion int
	Reviewer        string
	Verdict         string
	Summary         string
	Evidence        []EvidenceInput
}

// ReviewResult reports the recorded verdict and the consecutive rejection
// streak it produced.
type ReviewResult struct {
	Work         Work     `json:"work"`
	Evidence     Evidence `json:"evidence"`
	Verdict      string   `json:"verdict"`
	RejectStreak int      `json:"reject_streak"`
	Escalated    bool     `json:"escalated"`
}

// CompleteInput closes out a reviewed work item.
type CompleteInput struct {
	WorkID            string
	ExpectedVersion   int
	Actor             string
	CompletedCommit   string
	Resolution        string
	AcceptanceResults []AcceptanceResult
}

// Review verdict values stored on the work item.
const (
	verdictApproved = "approved"
	verdictConcerns = "concerns"
	verdictRejected = "rejected"

	// reviewEscalationStreak is the number of consecutive rejections that
	// escalates a work item to a human decision.
	reviewEscalationStreak = 3
)

// ReviewWork records an independent reviewer verdict on a work item in the
// review state.
//
// The reviewer must not be the work owner: self review is rejected with
// SELF_REVIEW_FORBIDDEN. An approval keeps the work in review so CompleteWork
// can close it, concerns keeps it in review for another look, and a rejection
// sends it back to in_progress for rework while clearing the previous verdict.
// Three consecutive rejections emit a work.review_escalated event so a human
// picks the item up.
func (s *Service) ReviewWork(ctx context.Context, in ReviewInput) (ReviewResult, error) {
	if strings.TrimSpace(in.WorkID) == "" {
		return ReviewResult{}, newError(CodeInvalidArgument, "work id is required", nil)
	}
	if in.ExpectedVersion <= 0 {
		return ReviewResult{}, newError(CodeInvalidArgument, "expected_version must be at least 1", map[string]any{"expected_version": in.ExpectedVersion})
	}
	reviewer := strings.TrimSpace(in.Reviewer)
	if reviewer == "" {
		return ReviewResult{}, newError(CodeInvalidArgument, "reviewer is required", nil)
	}
	verdict := strings.ToLower(strings.TrimSpace(in.Verdict))
	switch verdict {
	case VerdictApprove, VerdictConcerns, VerdictReject:
	default:
		return ReviewResult{}, newError(CodeInvalidArgument, "unknown review verdict "+quote(in.Verdict), map[string]any{"verdict": in.Verdict})
	}

	var result ReviewResult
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
		if w.Status != StatusReview {
			return newError(CodeInvalidTransition, "a review can only be recorded while the work item is in review", map[string]any{
				"work_id": w.WorkID,
				"status":  string(w.Status),
			})
		}
		if strings.TrimSpace(w.Owner) != "" && reviewer == strings.TrimSpace(w.Owner) {
			return newError(CodeSelfReviewForbidden, "the work owner cannot review their own change", map[string]any{
				"work_id":  w.WorkID,
				"reviewer": reviewer,
				"owner":    w.Owner,
			})
		}

		if _, err := s.insertEvidenceInputs(ctx, tx, w, now, reviewer, in.Evidence, false); err != nil {
			return err
		}

		// The verdict is bound to the worktree state the reviewer looked at.
		// Completion compares this fingerprint with the current one, so a change
		// made after the approval cannot ride on it.
		fingerprint := ""
		if worktreePath := strings.TrimSpace(w.WorktreePath); worktreePath != "" {
			value, fingerprintErr := s.git.Fingerprint(ctx, worktreePath)
			if fingerprintErr != nil {
				return fingerprintErr
			}
			fingerprint = value
		}

		reviewEvidence := Evidence{
			ProjectID:    w.ProjectID,
			WorkID:       w.WorkID,
			Kind:         EvidenceReview,
			Actor:        reviewer,
			Summary:      strings.TrimSpace(in.Summary),
			WorktreeHash: fingerprint,
			Details: map[string]any{
				"verdict":          verdict,
				"reviewer":         reviewer,
				"reviewed_version": w.Version,
				"summary":          strings.TrimSpace(in.Summary),
				"worktree_hash":    fingerprint,
			},
			CreatedAt: now,
		}
		if err := s.insertEvidenceRow(ctx, tx, &reviewEvidence); err != nil {
			return err
		}

		evidence, err := listEvidence(ctx, tx, w.WorkID)
		if err != nil {
			return err
		}
		streak := rejectStreak(evidence)

		switch verdict {
		case VerdictApprove:
			w.ReviewVerdict = verdictApproved
		case VerdictConcerns:
			w.ReviewVerdict = verdictConcerns
		case VerdictReject:
			w.ReviewVerdict = verdictRejected
			if allowedTransition(w.Status, StatusInProgress) {
				w.Status = StatusInProgress
				leaseTill := now.Add(defaultLeaseTTL)
				w.LeaseExpiresAt = &leaseTill
				w.ReviewVerdict = verdictRejected
			}
		}
		w.ReviewedBy = reviewer
		w.ReviewedVersion = in.ExpectedVersion

		escalated := verdict == VerdictReject && streak >= reviewEscalationStreak

		w.Version++
		w.UpdatedAt = now
		w.UpdatedBy = reviewer

		if err := s.appendEvent(ctx, tx, w, EventWorkReviewRecorded, reviewer, w.WorkerSessionID, map[string]any{
			"verdict":          verdict,
			"reviewer":         reviewer,
			"summary":          strings.TrimSpace(in.Summary),
			"reject_streak":    streak,
			"reviewed_version": in.ExpectedVersion,
			"worktree_hash":    fingerprint,
			"evidence_id":      reviewEvidence.EvidenceID,
		}, now); err != nil {
			return err
		}
		if escalated {
			if err := s.appendEvent(ctx, tx, w, EventWorkReviewEscalated, reviewer, w.WorkerSessionID, map[string]any{
				"reject_streak": streak,
				"reviewed_by":   reviewer,
				"owner":         w.Owner,
				"reason":        "consecutive-rejections",
			}, now); err != nil {
				return err
			}
		}

		if err := updateWork(ctx, tx, w, in.ExpectedVersion); err != nil {
			return err
		}
		result = ReviewResult{
			Work:         *w,
			Evidence:     reviewEvidence,
			Verdict:      verdict,
			RejectStreak: streak,
			Escalated:    escalated,
		}
		return nil
	})
	if err != nil {
		return ReviewResult{}, err
	}
	return result, nil
}

// rejectStreak counts how many review verdicts at the tail of the evidence
// trail are rejections, so that a later approval resets the streak.
func rejectStreak(evidence []Evidence) int {
	streak := 0
	for i := len(evidence) - 1; i >= 0; i-- {
		item := evidence[i]
		if item.Kind != EvidenceReview {
			continue
		}
		if strings.ToLower(stringify(item.Details["verdict"])) == VerdictReject {
			streak++
			continue
		}
		break
	}
	return streak
}

// CompleteWork closes a reviewed work item out: the acceptance criteria must be
// satisfied, a passing server issued verification must exist for the current
// worktree fingerprint, the latest review must be an approval from someone
// other than the owner, and that approval must have been recorded against the
// worktree state being completed.
func (s *Service) CompleteWork(ctx context.Context, in CompleteInput) (Work, error) {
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
	if strings.TrimSpace(in.CompletedCommit) == "" {
		return Work{}, newError(CodeInvalidArgument, "completed_commit is required to complete a work item", map[string]any{"work_id": in.WorkID})
	}
	completedCommit, err := validateCommitSHA(completedCommitField, in.CompletedCommit)
	if err != nil {
		return Work{}, err
	}

	var result Work
	err = s.store.WithTx(ctx, func(tx *sql.Tx) error {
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
		if w.Status != StatusReview {
			return newError(CodeInvalidTransition, "completion requires the review state", map[string]any{
				"work_id": w.WorkID,
				"status":  string(w.Status),
			})
		}
		if strings.TrimSpace(w.ReviewedBy) == "" {
			return newError(CodeReviewRequired, "an independent review is required before completion", map[string]any{
				"work_id": w.WorkID,
			})
		}
		if w.ReviewedBy == w.Owner && strings.TrimSpace(w.Owner) != "" {
			return newError(CodeSelfReviewForbidden, "the work owner cannot approve their own change", map[string]any{
				"work_id":     w.WorkID,
				"reviewed_by": w.ReviewedBy,
			})
		}
		if w.ReviewVerdict != verdictApproved {
			return newError(CodeReviewNotApproved, "the latest review verdict is not an approval", map[string]any{
				"work_id":        w.WorkID,
				"review_verdict": w.ReviewVerdict,
				"reviewed_by":    w.ReviewedBy,
			})
		}

		results, err := resolveAcceptanceResults(w, in.AcceptanceResults)
		if err != nil {
			return err
		}
		w.AcceptanceResults = results

		worktreePath := strings.TrimSpace(w.WorktreePath)
		if worktreePath == "" {
			return newError(CodeInvalidArgument, "worktree_path is required to complete a work item", map[string]any{"work_id": w.WorkID})
		}
		fingerprint, err := s.git.Fingerprint(ctx, worktreePath)
		if err != nil {
			return err
		}
		evidence, err := listEvidence(ctx, tx, w.WorkID)
		if err != nil {
			return err
		}
		if !hasPassingVerification(evidence, fingerprint, nil) && !hasRuling(evidence, TopicContractOverride) {
			return newError(CodeContractVerificationRequired, "a passing server issued verification is required at the current worktree fingerprint", map[string]any{
				"work_id":       w.WorkID,
				"worktree_hash": fingerprint,
			})
		}
		if w.RequireRepro && !hasReproChain(evidence, fingerprint) && !hasRuling(evidence, TopicReproOverride) {
			return newError(CodeReproChainRequired, "require_repro needs a failing reproduction followed by a passing run on the fixed tree", map[string]any{
				"work_id":       w.WorkID,
				"worktree_hash": fingerprint,
			})
		}
		// The approval is bound to the worktree state the reviewer saw. A tree
		// that changed after the review needs a fresh verdict, even when a new
		// verification run passed on it.
		if reviewedHash := approvalWorktreeHash(evidence); reviewedHash != fingerprint {
			return newError(CodeReviewStale, "the approval was recorded for another worktree state; request a review of the current tree", map[string]any{
				"work_id":                w.WorkID,
				"reviewed_by":            w.ReviewedBy,
				"reviewed_worktree_hash": reviewedHash,
				"worktree_hash":          fingerprint,
			})
		}

		resolution := strings.TrimSpace(in.Resolution)
		if resolution == "" {
			resolution = "completed"
		}
		w.Status = StatusDone
		w.Resolution = resolution
		w.CompletedCommit = completedCommit
		w.LeaseExpiresAt = nil

		w.Version++
		w.UpdatedAt = now
		w.UpdatedBy = actor

		if err := s.appendEvent(ctx, tx, w, EventWorkCompleted, actor, w.WorkerSessionID, map[string]any{
			"resolution":       resolution,
			"completed_commit": completedCommit,
			"reviewed_by":      w.ReviewedBy,
			"worktree_hash":    fingerprint,
		}, now); err != nil {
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

// approvalWorktreeHash returns the worktree fingerprint the latest review
// verdict was recorded against, or the empty string when the latest review is
// not an approval or carries no fingerprint at all.
func approvalWorktreeHash(evidence []Evidence) string {
	for i := len(evidence) - 1; i >= 0; i-- {
		item := evidence[i]
		if item.Kind != EvidenceReview {
			continue
		}
		if strings.ToLower(stringify(item.Details["verdict"])) != VerdictApprove {
			return ""
		}
		if hash := strings.TrimSpace(item.WorktreeHash); hash != "" {
			return hash
		}
		return strings.TrimSpace(stringify(item.Details["worktree_hash"]))
	}
	return ""
}

// resolveAcceptanceResults merges the supplied acceptance results with the
// recorded ones and verifies that every acceptance criterion has a passing
// result. A work item without acceptance criteria completes with no results.
func resolveAcceptanceResults(w *Work, supplied []AcceptanceResult) ([]AcceptanceResult, error) {
	recorded := map[string]AcceptanceResult{}
	for _, item := range w.AcceptanceResults {
		recorded[strings.TrimSpace(item.Item)] = item
	}
	for _, item := range supplied {
		key := strings.TrimSpace(item.Item)
		if key == "" {
			return nil, newError(CodeInvalidArgument, "acceptance result is missing its item", map[string]any{"work_id": w.WorkID})
		}
		status := strings.ToLower(strings.TrimSpace(item.Status))
		switch status {
		case "passed", "failed", "pending":
		default:
			return nil, newError(CodeInvalidArgument, "unknown acceptance result status "+quote(item.Status), map[string]any{
				"item":   key,
				"status": item.Status,
			})
		}
		recorded[key] = AcceptanceResult{
			Item:       key,
			Status:     status,
			EvidenceID: item.EvidenceID,
			Note:       item.Note,
		}
	}

	results := make([]AcceptanceResult, 0, len(w.Acceptance))
	unsatisfied := make([]string, 0)
	for _, criterion := range w.Acceptance {
		key := strings.TrimSpace(criterion)
		if key == "" {
			continue
		}
		result, ok := recorded[key]
		if !ok || result.Status != "passed" {
			unsatisfied = append(unsatisfied, key)
		}
		results = append(results, AcceptanceResult{
			Item:       key,
			Status:     result.Status,
			EvidenceID: result.EvidenceID,
			Note:       result.Note,
		})
	}
	if len(unsatisfied) > 0 {
		return nil, newError(CodeAcceptanceUnsatisfied, "every acceptance criterion needs a passing result", map[string]any{
			"work_id":     w.WorkID,
			"unsatisfied": unsatisfied,
		})
	}
	return results, nil
}
