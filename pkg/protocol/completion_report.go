package protocol

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// CompletionOutcome is how one dispatched run ended.
type CompletionOutcome string

const (
	// CompletionOutcomeSucceeded marks a run that delivered its change.
	CompletionOutcomeSucceeded CompletionOutcome = "succeeded"
	// CompletionOutcomeFailed marks a run that ended without a deliverable.
	CompletionOutcomeFailed CompletionOutcome = "failed"
	// CompletionOutcomeBlocked marks a run that stopped and said what it waits
	// for, so the lead can unblock it instead of re-dispatching it blind.
	CompletionOutcomeBlocked CompletionOutcome = "blocked"
	// CompletionOutcomeCancelled marks a run somebody stopped.
	CompletionOutcomeCancelled CompletionOutcome = "cancelled"
)

var completionOutcomes = newEnumSet("outcome",
	CompletionOutcomeSucceeded, CompletionOutcomeFailed,
	CompletionOutcomeBlocked, CompletionOutcomeCancelled)

// CompletionOutcomeValues returns every defined completion outcome.
func CompletionOutcomeValues() []CompletionOutcome { return completionOutcomes.Values() }

// IsValid reports whether o is a defined completion outcome.
func (o CompletionOutcome) IsValid() bool { return completionOutcomes.IsValid(o) }

// Validate returns a *ValidationError when o is not a defined outcome.
func (o CompletionOutcome) Validate() error { return completionOutcomes.Validate(o) }

// FileChangeKind is what a run did to one file.
type FileChangeKind string

const (
	// FileChangeAdded marks a file the run created.
	FileChangeAdded FileChangeKind = "added"
	// FileChangeModified marks a file the run changed.
	FileChangeModified FileChangeKind = "modified"
	// FileChangeDeleted marks a file the run removed.
	FileChangeDeleted FileChangeKind = "deleted"
	// FileChangeRenamed marks a file the run moved, with its old path kept.
	FileChangeRenamed FileChangeKind = "renamed"
)

var fileChangeKinds = newEnumSet("change",
	FileChangeAdded, FileChangeModified, FileChangeDeleted, FileChangeRenamed)

// FileChangeKindValues returns every defined file change kind.
func FileChangeKindValues() []FileChangeKind { return fileChangeKinds.Values() }

// IsValid reports whether k is a defined file change kind.
func (k FileChangeKind) IsValid() bool { return fileChangeKinds.IsValid(k) }

// Validate returns a *ValidationError when k is not a defined change kind.
func (k FileChangeKind) Validate() error { return fileChangeKinds.Validate(k) }

// ModifiedFile is one file a run changed, as the completion report lists it.
// Path is relative to the worktree root, so a report stays readable on another
// machine and never leaks where the worktree of this computer lives.
type ModifiedFile struct {
	// Path is the worktree relative path of the file.
	Path string `json:"path"`
	// Change is what happened to the file.
	Change FileChangeKind `json:"change"`
	// PreviousPath is the earlier path of a renamed file.
	PreviousPath string `json:"previousPath,omitempty"`
	// Additions and Deletions count the lines the run added and removed.
	Additions int `json:"additions"`
	Deletions int `json:"deletions"`
	// Binary reports a file whose line counts say nothing.
	Binary bool `json:"binary,omitempty"`
}

// Validate returns a *ValidationError describing every invalid file entry.
func (f ModifiedFile) Validate() error {
	var v ValidationError
	requireRelativePath(&v, "path", f.Path)
	v.absorb("change", f.Change.Validate())
	requireNonNegative(&v, "additions", f.Additions)
	requireNonNegative(&v, "deletions", f.Deletions)
	switch f.Change {
	case FileChangeRenamed:
		requireRelativePath(&v, "previousPath", f.PreviousPath)
	default:
		if f.PreviousPath != "" {
			v.add("previousPath", fmt.Sprintf("is only for a renamed file (got change %q)", f.Change))
		}
	}
	return v.err()
}

// requireRelativePath records a violation when path is empty, absolute, or
// climbs out of the worktree with a parent segment.
func requireRelativePath(v *ValidationError, field, path string) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		v.add(field, "is required")
		return
	}
	if trimmed != path {
		v.add(field, "must not have surrounding whitespace")
	}
	if strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "\\") {
		v.add(field, fmt.Sprintf("must be relative to the worktree root (got %q)", path))
		return
	}
	for _, segment := range strings.Split(strings.ReplaceAll(path, "\\", "/"), "/") {
		if segment == ".." {
			v.add(field, fmt.Sprintf("must not leave the worktree (got %q)", path))
			return
		}
	}
}

// VerifyRunReference ties a completion report to one verification run. The
// evidence identifier is what a reviewer follows to read the captured output,
// and ServerIssued says whether the server, rather than the run itself, signed
// the evidence.
type VerifyRunReference struct {
	// EvidenceID is the identifier of the verification evidence.
	EvidenceID string `json:"evidenceId"`
	// Runner is the runner that produced the evidence, for example script or
	// go-test.
	Runner string `json:"runner"`
	// Script is the verify script the runner executed, when the runner takes
	// one.
	Script string `json:"script,omitempty"`
	// Passed reports whether the run succeeded.
	Passed bool `json:"passed"`
	// ExitCode is the exit status of the run, when the runner reports one.
	ExitCode *int `json:"exitCode,omitempty"`
	// ServerIssued reports that the server signed the evidence, which is what
	// makes it admissible for a review.
	ServerIssued bool `json:"serverIssued"`
	// RecordedAt is when the evidence was recorded.
	RecordedAt time.Time `json:"recordedAt"`
}

// Validate returns a *ValidationError describing every invalid run reference.
func (r VerifyRunReference) Validate() error {
	var v ValidationError
	requireField(&v, "evidenceId", r.EvidenceID)
	requireField(&v, "runner", r.Runner)
	requireTime(&v, "recordedAt", r.RecordedAt)
	if r.Passed && r.ExitCode != nil && *r.ExitCode != 0 {
		v.add("exitCode", fmt.Sprintf("must be zero on a passed run (got %d)", *r.ExitCode))
	}
	if !r.Passed && r.ExitCode != nil && *r.ExitCode == 0 {
		v.add("exitCode", "must not be zero on a failed run")
	}
	return v.err()
}

// CompletionReport is the structured close-out a dispatched run posts when it
// stops, whatever the outcome. It answers the four questions the L2 lead asks:
// which dispatch and which task, what came of it, which files changed against
// the scope of the task, and which verification runs back the claim.
type CompletionReport struct {
	// ID is the identifier of this report.
	ID string `json:"id"`
	// DispatchID is the dispatch the run was opened for.
	DispatchID string `json:"dispatchId"`
	// WorkID is the work item the dispatch was opened for.
	WorkID string `json:"workId"`
	// ProjectID is the project the work item belongs to.
	ProjectID string `json:"projectId"`
	// PlanID is the plan the work item came from, when it came from one.
	PlanID string `json:"planId,omitempty"`
	// Tier is the tier of the run that reports: a subagent for a worker or a
	// reviewer.
	Tier AgentTier `json:"tier"`
	// Role says whether the run wrote code or read it.
	Role SubagentRole `json:"role"`
	// Worker is the agent that did the work.
	Worker string `json:"worker"`
	// SessionID is the provider session the run talked through.
	SessionID string `json:"sessionId,omitempty"`
	// Outcome is what came of the run.
	Outcome CompletionOutcome `json:"outcome"`
	// Summary is the one paragraph a reviewer reads first.
	Summary string `json:"summary"`
	// FilesModified lists every file the run changed, relative to the worktree
	// root.
	FilesModified []ModifiedFile `json:"filesModified,omitempty"`
	// ScopePaths is the scope the work item allowed, so a reader can check the
	// change against it without fetching the work item.
	ScopePaths []string `json:"scopePaths,omitempty"`
	// VerifyRuns lists the verification runs the report claims.
	VerifyRuns []VerifyRunReference `json:"verifyRuns,omitempty"`
	// BranchName, WorktreePath and HeadCommit name where the change lives.
	BranchName   string `json:"branchName,omitempty"`
	WorktreePath string `json:"worktreePath,omitempty"`
	HeadCommit   string `json:"headCommit,omitempty"`
	// PullRequestURL is the pull request of the change, when one was opened.
	PullRequestURL string `json:"pullRequestUrl,omitempty"`
	// FollowUps lists the work the run deliberately left for later.
	FollowUps []string `json:"followUps,omitempty"`
	// BlockedReason says what a blocked run waits for. It is required for a
	// blocked outcome and must be empty for every other outcome.
	BlockedReason string `json:"blockedReason,omitempty"`
	// CreatedAt is when the run posted the report.
	CreatedAt time.Time `json:"createdAt"`
}

// Validate returns a *ValidationError describing every invalid report field.
func (r CompletionReport) Validate() error {
	var v ValidationError
	requireField(&v, "id", r.ID)
	requireField(&v, "dispatchId", r.DispatchID)
	requireField(&v, "workId", r.WorkID)
	requireField(&v, "projectId", r.ProjectID)
	v.absorb("tier", r.Tier.Validate())
	v.absorb("role", r.Role.Validate())
	requireField(&v, "worker", r.Worker)
	v.absorb("outcome", r.Outcome.Validate())
	requireField(&v, "summary", r.Summary)
	searched := make(map[string]struct{}, len(r.FilesModified))
	for i, file := range r.FilesModified {
		prefix := fmt.Sprintf("filesModified[%d]", i)
		v.absorb(prefix, file.Validate())
		if _, duplicate := searched[file.Path]; duplicate {
			v.add(prefix+".path", fmt.Sprintf("duplicate file %q", file.Path))
			continue
		}
		searched[file.Path] = struct{}{}
	}
	requireEntries(&v, "scopePaths", r.ScopePaths, false)
	seenRuns := make(map[string]struct{}, len(r.VerifyRuns))
	for i, run := range r.VerifyRuns {
		prefix := fmt.Sprintf("verifyRuns[%d]", i)
		v.absorb(prefix, run.Validate())
		if _, duplicate := seenRuns[run.EvidenceID]; duplicate {
			v.add(prefix+".evidenceId", fmt.Sprintf("duplicate evidence %q", run.EvidenceID))
			continue
		}
		seenRuns[run.EvidenceID] = struct{}{}
	}
	if r.PullRequestURL != "" && !strings.HasPrefix(r.PullRequestURL, "https://") && !strings.HasPrefix(r.PullRequestURL, "http://") {
		v.add("pullRequestUrl", fmt.Sprintf("must be an http or https URL (got %q)", r.PullRequestURL))
	}
	if r.HeadCommit != "" && strings.ContainsAny(r.HeadCommit, " \t\r\n") {
		v.add("headCommit", "must not contain whitespace")
	}
	requireEntries(&v, "followUps", r.FollowUps, false)
	switch r.Outcome {
	case CompletionOutcomeBlocked:
		requireField(&v, "blockedReason", r.BlockedReason)
	default:
		if strings.TrimSpace(r.BlockedReason) != "" {
			v.add("blockedReason", fmt.Sprintf("must be empty unless the outcome is %q (got %q)", CompletionOutcomeBlocked, r.Outcome))
		}
	}
	requireTime(&v, "createdAt", r.CreatedAt)
	return v.err()
}

// ScopeViolations returns the sorted paths of the changed files that fall
// outside the scope the report carries, so a reviewer sees the runaway change
// before reading the diff.
func (r CompletionReport) ScopeViolations() []string {
	if len(r.ScopePaths) == 0 {
		return nil
	}
	var out []string
	for _, file := range r.FilesModified {
		if pathInScope(file.Path, r.ScopePaths) && (file.PreviousPath == "" || pathInScope(file.PreviousPath, r.ScopePaths)) {
			continue
		}
		out = append(out, file.Path)
	}
	sort.Strings(out)
	return out
}

// pathInScope reports whether a worktree relative path falls inside one of the
// scope paths. A scope path ending in "/**" covers the whole subtree; any other
// scope path covers the file or folder it names.
func pathInScope(path string, scopePaths []string) bool {
	cleaned := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(path), "\\", "/"), "./")
	if cleaned == "" {
		return false
	}
	for _, scope := range scopePaths {
		trimmed := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(scope), "\\", "/"), "./")
		if trimmed == "" {
			continue
		}
		if strings.HasSuffix(trimmed, "/**") {
			prefix := strings.TrimSuffix(trimmed, "/**")
			if cleaned == prefix || strings.HasPrefix(cleaned, prefix+"/") {
				return true
			}
			continue
		}
		trimmed = strings.TrimSuffix(trimmed, "/")
		if cleaned == trimmed || strings.HasPrefix(cleaned, trimmed+"/") {
			return true
		}
	}
	return false
}

// VerifyPassed reports whether the report carries at least one passed
// verification run the server signed, which is the evidence a review needs.
func (r CompletionReport) VerifyPassed() bool {
	for _, run := range r.VerifyRuns {
		if run.Passed && run.ServerIssued {
			return true
		}
	}
	return false
}
