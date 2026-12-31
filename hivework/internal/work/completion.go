package work

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// CompletionInput is the structured completion report a dispatched run posts
// for one work item. It is checked against the work item, the scope it allows
// and the server issued verification evidence the report quotes before the
// server records it as evidence of its own.
type CompletionInput struct {
	WorkID          string
	ExpectedVersion int
	Actor           string
	Report          protocol.CompletionReport
}

// CompletionResult is what the server recorded for one completion report.
type CompletionResult struct {
	Work     Work                      `json:"work"`
	Evidence Evidence                  `json:"evidence"`
	Report   protocol.CompletionReport `json:"report"`
}

// Event returns the reported report of one completion, so a caller can hand it
// to the orchestrator without reading the work item again.
func (r CompletionResult) Event() protocol.CompletionReport { return r.Report }

// ReportCompletion records the structured completion report of a dispatched run
// as server issued evidence of the work item. The evidence the report quotes
// has to exist on the same work item and has to be server issued, the files it
// names have to stay inside the scope of the work item unless an owner ruling
// waives the scope gate, and a succeeded report has to carry a passed
// verification run. Recording the report never moves the work item: the review
// gate of the workflow decides that.
func (s *Service) ReportCompletion(ctx context.Context, in CompletionInput) (CompletionResult, error) {
	workID := strings.TrimSpace(in.WorkID)
	if workID == "" {
		return CompletionResult{}, newError(CodeInvalidArgument, "work id is required", nil)
	}
	if in.ExpectedVersion < 0 {
		return CompletionResult{}, newError(CodeInvalidArgument, "expected_version must not be negative", map[string]any{"expected_version": in.ExpectedVersion})
	}
	report := in.Report
	if err := report.Validate(); err != nil {
		return CompletionResult{}, newError(CodeInvalidArgument, err.Error(), map[string]any{"work_id": workID})
	}
	if report.WorkID != workID {
		return CompletionResult{}, newError(CodeInvalidArgument, "the completion report names another work item", map[string]any{
			"work_id":     workID,
			"report_work": report.WorkID,
		})
	}
	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		actor = strings.TrimSpace(report.Worker)
	}

	var result CompletionResult
	err := s.store.WithTx(ctx, func(tx *sql.Tx) error {
		now := s.now()
		current, err := loadWork(ctx, tx, workID)
		if err != nil {
			return err
		}
		if in.ExpectedVersion > 0 && current.Version != in.ExpectedVersion {
			return newError(CodeVersionConflict, "expected version does not match the stored version", map[string]any{
				"work_id":          current.WorkID,
				"expected_version": in.ExpectedVersion,
				"current_version":  current.Version,
			})
		}
		if current.ProjectID != report.ProjectID {
			return newError(CodeInvalidArgument, "the completion report names another project", map[string]any{
				"project_id":        current.ProjectID,
				"report_project_id": report.ProjectID,
			})
		}
		evidence, err := listEvidence(ctx, tx, workID)
		if err != nil {
			return err
		}
		if err := checkCompletionVerifyRuns(report, evidence); err != nil {
			return err
		}
		outOfScope := reportFilesOutOfScope(report, current.ScopePaths)
		if len(outOfScope) > 0 && !hasRuling(evidence, TopicScopeOverride) {
			return newError(CodeScopeViolation, "the completion report changes paths outside scope_paths; attach a ruling with topic scope-override", map[string]any{
				"work_id":      workID,
				"out_of_scope": outOfScope,
				"scope_paths":  current.ScopePaths,
			})
		}
		row := Evidence{
			ProjectID:    current.ProjectID,
			WorkID:       current.WorkID,
			Kind:         EvidenceCompletion,
			Actor:        actor,
			Summary:      report.Summary,
			ServerIssued: true,
			Details: map[string]any{
				"report_id":      report.ID,
				"dispatch_id":    report.DispatchID,
				"outcome":        string(report.Outcome),
				"tier":           string(report.Tier),
				"role":           string(report.Role),
				"branch_name":    report.BranchName,
				"head_commit":    report.HeadCommit,
				"pull_request":   report.PullRequestURL,
				"scope_override": len(outOfScope) > 0,
				"files_modified": len(report.FilesModified),
				"verify_runs":    len(report.VerifyRuns),
				"verify_passed":  report.VerifyPassed(),
				"blocked_reason": report.BlockedReason,
			},
			CreatedAt: now,
		}
		if err := s.insertEvidenceRow(ctx, tx, &row); err != nil {
			return err
		}
		expected := in.ExpectedVersion
		if expected <= 0 {
			expected = current.Version
		}
		current.Version++
		current.UpdatedAt = now
		current.UpdatedBy = actor
		if err := s.appendEvent(ctx, tx, current, EventWorkCompletionReported, actor, current.WorkerSessionID, map[string]any{
			"report_id":     report.ID,
			"dispatch_id":   report.DispatchID,
			"outcome":       string(report.Outcome),
			"evidence_id":   row.EvidenceID,
			"verify_passed": report.VerifyPassed(),
		}, now); err != nil {
			return err
		}
		if err := updateWork(ctx, tx, current, expected); err != nil {
			return err
		}
		result = CompletionResult{Work: *current, Evidence: row, Report: report}
		return nil
	})
	if err != nil {
		return CompletionResult{}, err
	}
	return result, nil
}

// checkCompletionVerifyRuns keeps the evidence a report quotes honest: every
// quoted verification run has to exist on the same work item, has to agree on
// whether the server issued it, and a run the report claims as passed has to be
// a passed server issued run.
func checkCompletionVerifyRuns(report protocol.CompletionReport, evidence []Evidence) error {
	index := make(map[string]Evidence, len(evidence))
	for _, row := range evidence {
		index[row.EvidenceID] = row
	}
	for i, ref := range report.VerifyRuns {
		row, ok := index[ref.EvidenceID]
		if !ok {
			return newError(CodeInvalidArgument, "the completion report quotes verification evidence that does not exist", map[string]any{
				"evidence_id": ref.EvidenceID,
				"index":       i,
			})
		}
		if row.ServerIssued != ref.ServerIssued {
			return newError(CodeInvalidArgument, "the completion report disagrees with the server on who issued the evidence", map[string]any{
				"evidence_id": ref.EvidenceID,
				"report":      ref.ServerIssued,
				"stored":      row.ServerIssued,
			})
		}
		if !ref.Passed {
			continue
		}
		passed, _ := row.Details["passed"].(bool)
		if !row.ServerIssued || !passed || (row.ExitCode != nil && *row.ExitCode != 0) {
			return newError(CodeInvalidArgument, "the completion report claims a verification run passed that the server did not record as passed", map[string]any{
				"evidence_id": ref.EvidenceID,
			})
		}
	}
	return nil
}

// reportFilesOutOfScope lists the files a completion report changes that the
// scope of its work item does not cover.
func reportFilesOutOfScope(report protocol.CompletionReport, scope []string) []string {
	if len(scope) == 0 {
		return nil
	}
	var out []string
	for _, file := range report.FilesModified {
		if file.Path == "" {
			continue
		}
		if !completionPathInScope(file.Path, scope) {
			out = append(out, file.Path)
		}
	}
	return out
}

// completionPathInScope reports whether one worktree relative path stays inside
// at least one scope entry. An entry ending in /** covers the directory below
// it, any other entry covers itself and, when it names a directory, the tree
// below it.
func completionPathInScope(path string, scope []string) bool {
	clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(path)), "./")
	for _, entry := range scope {
		pattern := strings.TrimSpace(filepath.ToSlash(entry))
		pattern = strings.TrimPrefix(pattern, "./")
		if pattern == "" {
			continue
		}
		if strings.HasSuffix(pattern, "/**") {
			prefix := strings.TrimSuffix(pattern, "/**")
			if clean == prefix || strings.HasPrefix(clean, prefix+"/") {
				return true
			}
			continue
		}
		if strings.ContainsAny(pattern, "*?[") {
			if matched, err := filepath.Match(pattern, clean); err == nil && matched {
				return true
			}
			continue
		}
		if clean == pattern || strings.HasPrefix(clean, pattern+"/") {
			return true
		}
	}
	return false
}
