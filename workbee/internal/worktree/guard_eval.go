package worktree

import (
	"context"
	"fmt"
	"strings"
)

// guardReport is the complete outcome of evaluating one publish or commit
// request: every violation, the accepted allowFiles entries and the files the
// request would touch.
type guardReport struct {
	Violations []GuardViolation
	Allowed    []AllowedFile
	Changes    []FileChange
	// Working holds the commit candidate: the exact worktree changes a commit
	// would carry. Ahead holds the files changed by commits already on the
	// branch. Both are the lookups behind Changes so callers reuse them instead
	// of running the same git commands again.
	Working []FileChange
	Ahead   []FileChange
	// Stage lists the paths that produce the candidate changes once the request
	// is allowed to write the repository index.
	Stage stagePlan
	// Nested lists nested git repositories found while planning the candidate.
	Nested []string
}

// evaluatePublishRequest checks every guardrail of a publish request.
func evaluatePublishRequest(ctx context.Context, req PublishRequest) guardReport {
	return evaluateRequest(ctx, req, true, nil)
}

// evaluateCommitRequest checks the file and commit message guardrails without
// the pull request fields.
func evaluateCommitRequest(ctx context.Context, req PublishRequest) []GuardViolation {
	return evaluateRequest(ctx, req, false, nil).Violations
}

// evaluateRequest runs every guardrail of one request. A non-nil probe shares
// the read-only git lookups with the caller that already resolved the branches.
func evaluateRequest(ctx context.Context, req PublishRequest, publish bool, probe *repoProbe) guardReport {
	var report guardReport
	git := gitOrCLI(req.Git)
	dir := req.workDir()
	remote := strings.TrimSpace(req.Remote)
	if remote == "" {
		remote = defaultRemote
	}
	if probe == nil {
		probe = newRepoProbe(ctx, git, dir, remote)
	}
	branch := strings.TrimSpace(req.HeadBranch)
	base := strings.TrimSpace(req.BaseBranch)
	report.Violations = append(report.Violations, validateBaseBranchName(base)...)
	defaultBranch, defaultErr := "", error(nil)
	if dir != "" {
		if base == "" {
			defaultBranch, defaultErr = probe.remoteDefaultBranch()
			if defaultErr != nil {
				report.Violations = append(report.Violations, GuardViolation{Code: CodeGitFailure, Message: defaultErr.Error()})
			} else {
				base = defaultBranch
			}
		} else if known, ok := probe.knownRemoteDefaultBranch(); ok {
			// A caller that names the base branch already knows where the pull
			// request goes, so the remote is not queried for its default. The
			// local tracking HEAD still guards a differently named default.
			defaultBranch = known
		} else if cached, err, ok := probe.cachedRemoteDefaultBranch(); ok {
			// The request started with an empty base branch, so resolved()
			// already learned the remote default over ls-remote. Reuse that
			// answer instead of failing because refs/remotes/<remote>/HEAD is
			// missing locally.
			defaultBranch, defaultErr = cached, err
		} else {
			defaultErr = probe.missingRemoteDefaultReason()
		}
	}

	if publish {
		report.Violations = append(report.Violations, validateHeadBranch(branch)...)
		report.Violations = append(report.Violations, validateBranchPair(branch, base)...)
		report.Violations = append(report.Violations,
			validateProtectedRemoteBranch(probe, dir, branch, defaultBranch, defaultErr)...)
	}
	report.Violations = append(report.Violations, validateContent(FieldCommitMessage, req.CommitMessage)...)
	if publish {
		report.Violations = append(report.Violations, validateContent(FieldPRTitle, req.PRTitle)...)
		report.Violations = append(report.Violations, validateContent(FieldPRBody, req.PRBody)...)
	}
	report.Violations = append(report.Violations,
		validateConventionalCommits(probe, base, req.CommitMessage, titleForConvention(req, publish))...)

	fileReport := evaluateFileGuardrails(ctx, req, git, probe, dir, remote, base)
	report.Violations = append(report.Violations, fileReport.Violations...)
	report.Allowed = append(report.Allowed, fileReport.Allowed...)
	report.Changes = fileReport.Changes
	report.Working = fileReport.Working
	report.Ahead = fileReport.Ahead
	report.Stage = fileReport.Stage
	report.Nested = fileReport.Nested
	return report
}

func titleForConvention(req PublishRequest, publish bool) string {
	if !publish {
		return ""
	}
	return req.PRTitle
}

// validateProtectedRemoteBranch rejects a push onto the remote default branch
// even when it is neither main nor master. When the remote default branch
// cannot be resolved the check fails closed and explains why, instead of
// assuming main.
func validateProtectedRemoteBranch(probe *repoProbe, dir, branch, defaultBranch string, defaultErr error) []GuardViolation {
	if dir == "" || branch == "" {
		return nil
	}
	if defaultErr != nil {
		return []GuardViolation{{
			Code:    CodeGitFailure,
			Message: fmt.Sprintf("cannot verify that branch %q is not the remote default branch: %v", branch, defaultErr),
		}}
	}
	if defaultBranch == "" {
		return []GuardViolation{{
			Code:    CodeGitFailure,
			Message: fmt.Sprintf("cannot verify that branch %q is not the remote default branch because remote %q reports no default branch", branch, probe.remote),
		}}
	}
	if strings.EqualFold(normalizeBranchName(branch), normalizeBranchName(defaultBranch)) {
		for _, protected := range protectedBranches {
			if strings.EqualFold(normalizeBranchName(branch), protected) {
				return nil
			}
		}
		return []GuardViolation{{
			Code:    CodeProtectedBranch,
			Field:   FieldHeadBranch,
			Message: fmt.Sprintf("branch %q is the remote default branch and must never be published to", branch),
		}}
	}
	return nil
}

func normalizeBranchName(branch string) string {
	trimmed := strings.TrimSpace(branch)
	trimmed = strings.TrimPrefix(trimmed, "refs/heads/")
	return trimmed
}

// evaluateFileGuardrails collects the changed files, checks scope and
// forbidden paths, and runs the new file checks on untracked or added files.
func evaluateFileGuardrails(ctx context.Context, req PublishRequest, git GitRunner, probe *repoProbe, dir, remote, base string) guardReport {
	var report guardReport
	if dir == "" {
		report.Violations = append(report.Violations, GuardViolation{
			Code:    CodeGitFailure,
			Message: "publish request requires WorktreePath or RepoRoot",
		})
		return report
	}
	if inMerge, err := MergeInProgress(ctx, git, dir); err != nil {
		report.Violations = append(report.Violations, GuardViolation{Code: CodeGitFailure, Message: err.Error()})
	} else if inMerge {
		report.Violations = append(report.Violations, GuardViolation{
			Code:    CodeMergeInProgress,
			Message: "a merge is in progress; finish or abort it with syncBase before publishing",
		})
	} else if conflicts, err := conflictFiles(ctx, git, dir); err != nil {
		report.Violations = append(report.Violations, GuardViolation{Code: CodeGitFailure, Message: err.Error()})
	} else {
		// A stopped cherry-pick, revert or stash pop leaves conflicts without a
		// merge, and staging such a file would publish its conflict markers.
		for _, path := range conflicts {
			report.Violations = append(report.Violations, GuardViolation{
				Code:    CodeMergeInProgress,
				Path:    path,
				Message: fmt.Sprintf("%q still has unresolved conflicts from a cherry-pick, revert or stash; resolve them and run git add on it before publishing", path),
			})
		}
	}
	// One base commit tree decides newness for worktree, ahead and explicitly
	// listed paths, and the artifact checks reuse it for tracked directories.
	baseCommit, basePaths, err := probe.baseTree(base)
	if err != nil {
		report.Violations = append(report.Violations, GuardViolation{Code: CodeGitFailure, Message: err.Error()})
		return report
	}
	ahead, err := aheadChanges(ctx, git, dir, probe, base, baseCommit, basePaths)
	if err != nil {
		report.Violations = append(report.Violations, GuardViolation{Code: CodeGitFailure, Message: err.Error()})
		return report
	}
	listed := make([]string, 0, len(req.Files))
	for _, raw := range req.Files {
		requested, reason := cleanRequestedPath(raw)
		if reason != "" {
			report.Violations = append(report.Violations, GuardViolation{
				Code:    CodeInvalidPath,
				Field:   FieldFiles,
				Path:    raw,
				Message: reason,
			})
			continue
		}
		listed = append(listed, requested)
	}
	// The commit candidate is the only worktree change set: every guardrail,
	// the reported files and the staged files come from it, so a path that
	// would not reach the commit, such as an ignored file or a change whose
	// worktree content is back at HEAD, never appears in a result.
	//
	// Staging writes every file into the object store, so untracked files that
	// are refused by name, scope, size or number stop the request before that: a
	// forgotten dependency folder or secret file is reported, not copied into the
	// repository.
	checker := newArtifactChecker(dir, req.MaxNewFileBytes, req.MaxNewFiles, basePaths)
	scopes := normalizeScopePaths(req.ScopePaths)
	allowed, allowViolations := resolveAllowFiles(dir, req.AllowFiles, scopes)
	untracked, err := refusedUntracked(ctx, git, dir, checker, scopes, allowed, basePaths)
	if err != nil {
		report.Violations = append(report.Violations, GuardViolation{Code: CodeGitFailure, Message: err.Error()})
		return report
	}
	plan := candidatePlan{Changes: untracked}
	if len(untracked) == 0 {
		plan, err = planCandidateCommit(ctx, git, dir, listed, basePaths)
	}
	if err != nil {
		report.Nested = plan.Nested
		report.Violations = append(report.Violations, GuardViolation{Code: CodeGitFailure, Message: err.Error()})
		return report
	}
	for _, path := range plan.Nested {
		report.Violations = append(report.Violations, GuardViolation{
			Code:    CodeNestedRepository,
			Path:    path,
			Message: fmt.Sprintf("%q is a nested git repository inside the worktree; remove it, add it to .gitignore, or register it as a submodule before publishing", path),
		})
	}
	for _, path := range plan.StagedOnly {
		report.Violations = append(report.Violations, GuardViolation{
			Code:    CodeStagedContent,
			Path:    path,
			Message: fmt.Sprintf("%q has a staged change that the worktree no longer shows, and publishing would drop it; make the same change in the worktree or unstage it with git restore --staged before publishing", path),
		})
	}
	report.Working = plan.Changes
	report.Ahead = ahead
	report.Stage = plan.Stage
	changes := mergeChanges(dir, plan.Changes, ahead)
	report.Changes = changes
	if len(changes) == 0 {
		report.Violations = append(report.Violations, GuardViolation{
			Code:    CodeNoChanges,
			Message: "the worktree has no staged, unstaged or untracked changes and the branch is not ahead of the base branch",
		})
		return report
	}
	if len(scopes) == 0 {
		report.Violations = append(report.Violations, GuardViolation{
			Code:    CodeMissingScope,
			Message: "the publish request must declare at least one scope path",
		})
		return report
	}
	report.Violations = append(report.Violations, allowViolations...)
	applied := make([]AllowedFile, 0, len(allowed))
	appliedSeen := map[string]struct{}{}
	for _, change := range changes {
		path := change.Path
		if reason := forbiddenPathReason(path); reason != "" {
			report.Violations = append(report.Violations, GuardViolation{Code: CodeForbiddenFile, Path: path, Message: reason})
			continue
		}
		if !pathInScope(dir, scopes, path) {
			report.Violations = append(report.Violations, GuardViolation{
				Code:    CodeOutOfScope,
				Path:    path,
				Message: "path is outside the declared scope paths",
			})
		}
		if !change.New {
			continue
		}
		key := normalizePath(path)
		if reason, ok := allowed[key]; ok {
			if _, seen := appliedSeen[key]; !seen {
				appliedSeen[key] = struct{}{}
				applied = append(applied, AllowedFile{Path: path, Reason: reason})
			}
			continue
		}
		report.Violations = append(report.Violations, checker.check(change)...)
	}
	newCount := 0
	for _, change := range changes {
		if change.New {
			newCount++
		}
	}
	if limit := checker.maxFiles; limit > 0 && newCount > limit {
		report.Violations = append(report.Violations, GuardViolation{
			Code:    CodeTooManyFiles,
			Message: fmt.Sprintf("%d new files exceed the limit of %d files per change; remove generated files or add them to .gitignore", newCount, limit),
		})
	}
	report.Allowed = applied
	return report
}

// refusedUntracked returns the untracked files, and every other worktree change
// beside them, when at least one untracked file is forbidden, outside the scope
// or refused by the artifact checks, or there are more of them than one change
// may add. It returns nothing when the files may be staged to find out what a
// commit would carry.
func refusedUntracked(ctx context.Context, git GitRunner, dir string, checker *artifactChecker, scopes []string, allowed map[string]string, basePaths map[string]struct{}) ([]FileChange, error) {
	if dir == "" {
		return nil, nil
	}
	changes, err := worktreeChanges(ctx, git, dir, basePaths)
	if err != nil {
		return nil, err
	}
	refused, count := false, 0
	for _, change := range changes {
		// A file the base commit already holds is not new, and a nested
		// repository is reported by the candidate with a reason of its own.
		if !change.New || !strings.HasPrefix(change.Status, "??") || isNestedRepository(dir, change) {
			continue
		}
		count++
		if forbiddenPathReason(change.Path) != "" || !pathInScope(dir, scopes, change.Path) {
			refused = true
			continue
		}
		if _, ok := allowed[normalizePath(change.Path)]; !ok && len(checker.check(change)) > 0 {
			refused = true
		}
	}
	if refused || (checker.maxFiles > 0 && count > checker.maxFiles) {
		return changes, nil
	}
	return nil, nil
}

// resolveAllowFiles validates allowFiles entries. Sensitive files, forbidden
// directories and paths outside the declared scope can never be allowed.
func resolveAllowFiles(root string, entries []AllowedFile, scopes []string) (map[string]string, []GuardViolation) {
	allowed := map[string]string{}
	var violations []GuardViolation
	for _, entry := range entries {
		path := normalizePath(entry.Path)
		if path == "" {
			violations = append(violations, GuardViolation{
				Code:    CodeEmptyField,
				Field:   FieldAllowFiles,
				Message: "allowFiles entries need a path",
			})
			continue
		}
		if reason := forbiddenPathReason(path); reason != "" {
			violations = append(violations, GuardViolation{
				Code:    CodeForbiddenFile,
				Path:    path,
				Message: "allowFiles cannot override " + reason,
			})
			continue
		}
		if !pathInScope(root, scopes, path) {
			violations = append(violations, GuardViolation{
				Code:    CodeOutOfScope,
				Path:    path,
				Message: "allowFiles cannot allow a path outside the declared scope paths",
			})
			continue
		}
		reason := strings.TrimSpace(entry.Reason)
		if reason == "" {
			violations = append(violations, GuardViolation{
				Code:    CodeEmptyField,
				Field:   FieldAllowFiles,
				Path:    path,
				Message: "allowFiles entries must explain why the file is needed",
			})
			continue
		}
		allowed[path] = reason
	}
	return allowed, violations
}
