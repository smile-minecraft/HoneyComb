package worktree

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// syncBase actions accepted by SyncBase.
const (
	SyncActionMerge  = "merge"
	SyncActionFinish = "finish"
	SyncActionAbort  = "abort"
)

// SyncBaseResult.Action values.
const (
	SyncResultMerged    = "merged"
	SyncResultUpToDate  = "up_to_date"
	SyncResultConflicts = "conflicts"
	SyncResultFinished  = "finished"
	SyncResultAborted   = "aborted"
)

// SyncBaseRequest describes one fetch and merge of the base branch into the
// current branch.
type SyncBaseRequest struct {
	// RepoRoot is the repository that owns the worktree.
	RepoRoot string
	// WorktreePath is the directory whose branch is synced. Defaults to RepoRoot.
	WorktreePath string
	// Remote is the git remote holding the base branch. Defaults to origin.
	Remote string
	// BaseBranch is the branch to fetch and merge. Defaults to the remote
	// default branch; an unresolvable default is an error, never main.
	BaseBranch string
	// HeadBranch optionally asserts the branch that must be checked out.
	HeadBranch string
	// ScopePaths lists the glob patterns the worker may edit. Conflicted paths
	// outside them cannot be resolved by the worker.
	ScopePaths []string
	// CommitMessage is required when the worktree has uncommitted changes. The
	// dirty changes are checked with the publish guardrails and committed
	// before the merge.
	CommitMessage string
	// ResolvedFiles lists every conflicted path the worker resolved on disk.
	// The finish action requires all unmerged paths and stages them itself,
	// because the worker cannot run git add. Modify/delete and binary
	// conflicts have no markers and count as resolved only when listed here.
	ResolvedFiles []string
	// AuthorName and AuthorEmail override the commit identity.
	AuthorName  string
	AuthorEmail string
	// AllowFiles waives the new file guardrails for dirty commits.
	AllowFiles []AllowedFile
	// MaxNewFileBytes and MaxNewFiles override the defaults during checks.
	MaxNewFileBytes int64
	MaxNewFiles     int
	// Action is merge (default), finish or abort.
	Action string
	// Git overrides the git CLI runner. Nil uses CLIGit.
	Git GitRunner
}

// SyncBaseResult reports what SyncBase did.
type SyncBaseResult struct {
	// Action is the requested action: merge, finish or abort.
	Action string
	// Result is one of the SyncResult constants.
	Result string
	// Branch is the current branch.
	Branch string
	// BaseBranch is the fetched and merged base branch.
	BaseBranch string
	// Remote is the remote the base branch was fetched from.
	Remote string
	// CommitSHA is HEAD after the operation.
	CommitSHA string
	// CommitCreated reports whether the dirty worktree commit was created.
	CommitCreated bool
	// Merged reports whether the base branch was merged into HEAD.
	Merged bool
	// StagedFiles lists the files committed before the merge.
	StagedFiles []string
	// ConflictFiles lists conflicted paths inside the scope, or files that
	// still carry conflict markers when finish is requested.
	ConflictFiles []string
	// OutOfScopeConflictFiles lists conflicted paths outside ScopePaths. The
	// worker cannot edit them, so only abort and a report are possible.
	OutOfScopeConflictFiles []string
	// ResolvedFiles lists the paths finish accepted as resolved and staged
	// for the merge commit.
	ResolvedFiles []string
	// UnlistedChanges lists working tree changes that were left out of the
	// merge commit.
	UnlistedChanges []string
}

// SyncBase fetches the base branch and merges it into the current branch. Dirty
// worktrees are committed first after the publish guardrails pass. Conflicts
// keep the merge open; finish stages the resolved paths itself and abort runs
// git merge --abort. It never stashes, rebases, resets or forces a push.
func SyncBase(ctx context.Context, req SyncBaseRequest) (*SyncBaseResult, error) {
	req = req.normalized()
	git := gitOrCLI(req.Git)
	dir := req.workDir()
	if dir == "" {
		return nil, errors.New("worktree: syncBase requires WorktreePath or RepoRoot")
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = SyncActionMerge
	}
	branch, err := CurrentBranch(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	if req.HeadBranch != "" && req.HeadBranch != branch {
		return nil, fmt.Errorf("worktree: %s is on branch %q, not %q", dir, branch, req.HeadBranch)
	}
	result := &SyncBaseResult{Action: action, Branch: branch, Remote: req.Remote}
	switch action {
	case SyncActionAbort:
		return abortSyncBase(ctx, git, dir, result)
	case SyncActionFinish:
		result.BaseBranch = req.BaseBranch
		return finishSyncBase(ctx, git, dir, req, result)
	case SyncActionMerge:
		if violations := validateBaseBranchName(req.BaseBranch); len(violations) > 0 {
			return nil, &GuardError{Violations: violations}
		}
		base, baseErr := ResolveBaseBranch(ctx, git, dir, req.Remote, req.BaseBranch)
		if baseErr != nil {
			return nil, baseErr
		}
		result.BaseBranch = base
		return mergeSyncBase(ctx, git, dir, req, result)
	default:
		return nil, fmt.Errorf("worktree: unknown syncBase action %q (use merge, finish or abort)", req.Action)
	}
}

// normalized applies the documented defaults.
func (req SyncBaseRequest) normalized() SyncBaseRequest {
	if strings.TrimSpace(req.Remote) == "" {
		req.Remote = defaultRemote
	}
	req.Remote = strings.TrimSpace(req.Remote)
	req.BaseBranch = strings.TrimSpace(req.BaseBranch)
	req.HeadBranch = strings.TrimSpace(req.HeadBranch)
	return req
}

// workDir returns the directory whose branch is synced.
func (req SyncBaseRequest) workDir() string {
	if dir := strings.TrimSpace(req.WorktreePath); dir != "" {
		return dir
	}
	return strings.TrimSpace(req.RepoRoot)
}

// publishRequest renders the publish fields of the dirty commit so the commit
// guardrails run with the same rules as publishPr.
func (req SyncBaseRequest) publishRequest(dir, base, branch string, git GitRunner) PublishRequest {
	return PublishRequest{
		RepoRoot:        dir,
		WorktreePath:    dir,
		Remote:          req.Remote,
		BaseBranch:      base,
		HeadBranch:      branch,
		ScopePaths:      req.ScopePaths,
		CommitMessage:   req.CommitMessage,
		AuthorName:      req.AuthorName,
		AuthorEmail:     req.AuthorEmail,
		AllowFiles:      req.AllowFiles,
		MaxNewFileBytes: req.MaxNewFileBytes,
		MaxNewFiles:     req.MaxNewFiles,
		Git:             git,
	}
}

// errUncommittedWithoutMessage asks for the message of the commit that has to
// come before the merge.
var errUncommittedWithoutMessage = errors.New("worktree: the worktree has uncommitted changes; provide commitMessage so they can be committed before merging")

// onlyNoChanges reports whether a guard refused a request for having nothing to
// commit and for no other reason.
func onlyNoChanges(err error) bool {
	var guard *GuardError
	if !errors.As(err, &guard) || len(guard.Violations) == 0 {
		return false
	}
	for _, violation := range guard.Violations {
		if violation.Code != CodeNoChanges {
			return false
		}
	}
	return true
}

func mergeSyncBase(ctx context.Context, git GitRunner, dir string, req SyncBaseRequest, result *SyncBaseResult) (*SyncBaseResult, error) {
	inMerge, err := MergeInProgress(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	if inMerge {
		return nil, errors.New("worktree: a merge is already in progress; resolve it and call syncBase with action finish or abort first")
	}
	// The commit identity is resolved before anything is written so a missing
	// identity never leaves a half applied sync behind.
	identityArgs, err := commitIdentityArgs(ctx, git, dir, PublishRequest{AuthorName: req.AuthorName, AuthorEmail: req.AuthorEmail})
	if err != nil {
		return nil, err
	}
	preq := req.publishRequest(dir, result.BaseBranch, result.Branch, git)
	// Building the candidate writes the changed files into the object store, so
	// files a commit may never carry are looked for first. Without the base tree
	// this only decides when to ask early; ValidateCommitRequest gives the answer.
	scopes := normalizeScopePaths(preq.ScopePaths)
	allowed, _ := resolveAllowFiles(dir, preq.AllowFiles, scopes)
	checker := newArtifactChecker(dir, preq.MaxNewFileBytes, preq.MaxNewFiles, nil)
	suspect, err := refusedUntracked(ctx, git, dir, checker, scopes, allowed, nil)
	if err != nil {
		return nil, err
	}
	if len(suspect) > 0 {
		if strings.TrimSpace(req.CommitMessage) == "" {
			return nil, errUncommittedWithoutMessage
		}
		if err := ValidateCommitRequest(ctx, preq); err != nil && !onlyNoChanges(err) {
			return nil, err
		}
	}
	// The commit candidate is the same one a publish uses, so a net zero
	// worktree state never turns into an empty commit that fails the sync.
	// ValidateCommitRequest below judges newness against the base commit.
	plan, err := planCandidateCommit(ctx, git, dir, nil, nil)
	if err != nil {
		return nil, err
	}
	if len(plan.Changes) > 0 {
		if strings.TrimSpace(req.CommitMessage) == "" {
			return nil, errUncommittedWithoutMessage
		}
		if err := ValidateCommitRequest(ctx, preq); err != nil {
			return nil, err
		}
		if _, err := commitCandidate(ctx, git, dir, plan.Stage, plan.Changes, identityArgs, req.CommitMessage, ""); err != nil {
			return nil, err
		}
		result.CommitCreated = true
		result.StagedFiles = changePaths(plan.Changes)
	}
	beforeMerge, err := headCommit(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	result.CommitSHA = beforeMerge
	refspec := fmt.Sprintf("+refs/heads/%s:refs/remotes/%s/%s", result.BaseBranch, req.Remote, result.BaseBranch)
	if _, err := git.Run(ctx, dir, "fetch", "--no-tags", req.Remote, refspec); err != nil {
		return result, fmt.Errorf("worktree: fetch %s/%s: %w", req.Remote, result.BaseBranch, err)
	}
	mergeRef := "refs/remotes/" + req.Remote + "/" + result.BaseBranch
	// The merge commit carries the same identity as the dirty commit, so a
	// repository without user.name and user.email still merges.
	mergeArgs := append(append([]string(nil), identityArgs...), "merge", "--no-edit", "--no-verify", mergeRef)
	if _, err := git.Run(ctx, dir, mergeArgs...); err != nil {
		conflicts, conflictErr := conflictFiles(ctx, git, dir)
		if conflictErr == nil && len(conflicts) > 0 {
			inScope, outOfScope := partitionConflictPaths(dir, req.ScopePaths, conflicts)
			result.Result = SyncResultConflicts
			result.ConflictFiles = inScope
			result.OutOfScopeConflictFiles = outOfScope
			return result, nil
		}
		return result, fmt.Errorf("worktree: merge %s into %s: %w", result.BaseBranch, result.Branch, err)
	}
	afterMerge, err := headCommit(ctx, git, dir)
	if err != nil {
		return result, err
	}
	result.CommitSHA = afterMerge
	if afterMerge == beforeMerge {
		result.Result = SyncResultUpToDate
		return result, nil
	}
	result.Result = SyncResultMerged
	result.Merged = true
	return result, nil
}

// finishSyncBase completes a conflicted merge. Every unmerged path must be
// listed in ResolvedFiles: SyncBase stages them itself because the worker
// cannot run git add. Files with conflict markers, unlisted paths and files
// that were never resolved keep the merge open.
func finishSyncBase(ctx context.Context, git GitRunner, dir string, req SyncBaseRequest, result *SyncBaseResult) (*SyncBaseResult, error) {
	inMerge, err := MergeInProgress(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	if !inMerge {
		return nil, errors.New("worktree: no merge is in progress to finish")
	}
	// The identity is resolved before the index changes so a missing identity
	// never leaves a half resolved merge behind.
	identityArgs, err := commitIdentityArgs(ctx, git, dir, PublishRequest{AuthorName: req.AuthorName, AuthorEmail: req.AuthorEmail})
	if err != nil {
		return nil, err
	}
	unmerged, err := conflictFiles(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	// A binary or modify/delete conflict carries no markers, so listing it is
	// enough to accept whatever is on disk. Paths outside the scope must never
	// be settled that way.
	if inScope, outOfScope := partitionConflictPaths(dir, req.ScopePaths, unmerged); len(outOfScope) > 0 {
		result.Result = SyncResultConflicts
		result.ConflictFiles = inScope
		result.OutOfScopeConflictFiles = outOfScope
		return result, nil
	}
	resolved := normalizePaths(req.ResolvedFiles)
	resolvedSet := make(map[string]struct{}, len(resolved))
	for _, path := range resolved {
		resolvedSet[path] = struct{}{}
	}
	var missing []string
	for _, path := range unmerged {
		if _, ok := resolvedSet[path]; !ok {
			missing = append(missing, path)
		}
	}
	if len(missing) > 0 {
		result.Result = SyncResultConflicts
		result.ConflictFiles = missing
		return result, nil
	}
	// Only paths that are really unmerged are staged: a listed path that the
	// merge never conflicted on must not drag other work into the merge commit.
	accepted := append([]string(nil), unmerged...)
	var marked []string
	for _, path := range accepted {
		fullPath := filepath.Join(dir, filepath.FromSlash(path))
		info, statErr := os.Lstat(fullPath)
		if statErr != nil || info.IsDir() || !info.Mode().IsRegular() {
			// A resolved deletion, a symlink or a gitlink has no text markers;
			// listing the path is the resolution.
			continue
		}
		hasMarkers, scanErr := fileHasConflictMarkers(fullPath)
		if scanErr != nil {
			return nil, scanErr
		}
		if hasMarkers {
			marked = append(marked, path)
		}
	}
	if len(marked) > 0 {
		result.Result = SyncResultConflicts
		result.ConflictFiles = marked
		return result, nil
	}
	if len(accepted) > 0 {
		stageArgs := append([]string{"--literal-pathspecs", "add", "--"}, accepted...)
		if _, err := git.Run(ctx, dir, stageArgs...); err != nil {
			return nil, fmt.Errorf("worktree: stage resolved files: %w", err)
		}
	}
	remaining, err := conflictFiles(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	if len(remaining) > 0 {
		inScope, outOfScope := partitionConflictPaths(dir, req.ScopePaths, remaining)
		result.Result = SyncResultConflicts
		result.ConflictFiles = inScope
		result.OutOfScopeConflictFiles = outOfScope
		return result, nil
	}
	working, err := worktreeChanges(ctx, git, dir, nil)
	if err != nil {
		return nil, err
	}
	// Only the staged conflict resolutions are part of the merge commit, so
	// every other dirty path is reported as left out, including a path the
	// caller listed in resolvedFiles that never conflicted.
	staged := make(map[string]struct{}, len(accepted))
	for _, path := range accepted {
		staged[path] = struct{}{}
	}
	unlisted := unlistedWorkingChanges(working, staged)
	commitArgs := append(append([]string(nil), identityArgs...), "commit", "--no-edit", "--no-verify")
	if _, err := git.Run(ctx, dir, commitArgs...); err != nil {
		return nil, fmt.Errorf("worktree: finish merge commit: %w", err)
	}
	sha, err := headCommit(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	result.CommitSHA = sha
	result.Result = SyncResultFinished
	result.Merged = true
	result.ResolvedFiles = accepted
	result.UnlistedChanges = unlisted
	return result, nil
}

func abortSyncBase(ctx context.Context, git GitRunner, dir string, result *SyncBaseResult) (*SyncBaseResult, error) {
	inMerge, err := MergeInProgress(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	if !inMerge {
		return nil, errors.New("worktree: no merge is in progress to abort")
	}
	if _, err := git.Run(ctx, dir, "merge", "--abort"); err != nil {
		return nil, fmt.Errorf("worktree: abort merge: %w", err)
	}
	sha, err := headCommit(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	result.CommitSHA = sha
	result.Result = SyncResultAborted
	result.Merged = false
	return result, nil
}

// partitionConflictPaths splits conflicted paths into the ones inside the
// declared scope and the ones outside it. An empty scope list restricts
// nothing.
func partitionConflictPaths(root string, scopes, paths []string) (inScope, outOfScope []string) {
	normalized := normalizeScopePaths(scopes)
	for _, path := range paths {
		if len(normalized) == 0 || pathInScope(root, normalized, path) {
			inScope = append(inScope, path)
			continue
		}
		outOfScope = append(outOfScope, path)
	}
	return inScope, outOfScope
}

// unlistedWorkingChanges lists the worktree changes that stay out of a merge
// commit: untracked files and edits that were never staged, except for the
// paths that were staged as conflict resolutions. Merge content sits in the
// index with a clean worktree column, so it is not listed.
func unlistedWorkingChanges(changes []FileChange, resolved map[string]struct{}) []string {
	var paths []string
	for _, change := range changes {
		if _, ok := resolved[change.Path]; ok {
			continue
		}
		if change.Status == "??" {
			paths = append(paths, change.Path)
			continue
		}
		if len(change.Status) == 2 && change.Status[1] != ' ' {
			paths = append(paths, change.Path)
		}
	}
	return paths
}

// conflictMarkerLine reports whether line starts with the seven character
// marker followed by a space or the end of the line.
func conflictMarkerLine(line, marker string) bool {
	if !strings.HasPrefix(line, marker) {
		return false
	}
	rest := line[len(marker):]
	return rest == "" || strings.HasPrefix(rest, " ")
}

// fileHasConflictMarkers reports whether a file carries a complete pair of
// conflict markers: an opening "<<<<<<<" line and a later closing ">>>>>>>"
// line. A lone "=======" such as a Markdown heading underline and an unpaired
// marker are not conflicts.
func fileHasConflictMarkers(fullPath string) (bool, error) {
	file, err := os.Open(fullPath)
	if err != nil {
		return false, fmt.Errorf("worktree: read %s for conflict markers: %w", fullPath, err)
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	opened := false
	for {
		line, readErr := reader.ReadString('\n')
		trimmed := strings.TrimRight(line, "\r\n")
		switch {
		case !opened && conflictMarkerLine(trimmed, "<<<<<<<"):
			opened = true
		case opened && conflictMarkerLine(trimmed, ">>>>>>>"):
			return true, nil
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return false, fmt.Errorf("worktree: read %s for conflict markers: %w", fullPath, readErr)
		}
	}
	return false, nil
}
