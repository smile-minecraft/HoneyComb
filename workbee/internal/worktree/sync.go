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
	// default branch, then main.
	BaseBranch string
	// HeadBranch optionally asserts the branch that must be checked out.
	HeadBranch string
	// ScopePaths lists the glob patterns the dirty commit may include.
	ScopePaths []string
	// CommitMessage is required when the worktree has uncommitted changes. The
	// dirty changes are checked with the publish guardrails and committed
	// before the merge.
	CommitMessage string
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
	// ConflictFiles lists conflicted files, or files that still carry conflict
	// markers when finish is requested.
	ConflictFiles []string
}

// SyncBase fetches the base branch and merges it into the current branch. Dirty
// worktrees are committed first after the publish guardrails pass. It never
// stashes, rebases, resets or forces a push.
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
	base := ResolveBaseBranch(ctx, git, dir, req.Remote, req.BaseBranch)
	result := &SyncBaseResult{Action: action, Branch: branch, BaseBranch: base, Remote: req.Remote}

	switch action {
	case SyncActionAbort:
		return abortSyncBase(ctx, git, dir, result)
	case SyncActionFinish:
		return finishSyncBase(ctx, git, dir, req, result)
	case SyncActionMerge:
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

func mergeSyncBase(ctx context.Context, git GitRunner, dir string, req SyncBaseRequest, result *SyncBaseResult) (*SyncBaseResult, error) {
	inMerge, err := MergeInProgress(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	if inMerge {
		return nil, errors.New("worktree: a merge is already in progress; resolve it and call syncBase with action finish or abort first")
	}
	working, err := worktreeChanges(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	if len(working) > 0 {
		if strings.TrimSpace(req.CommitMessage) == "" {
			return nil, errors.New("worktree: the worktree has uncommitted changes; provide commitMessage so they can be committed before merging")
		}
		preq := PublishRequest{
			RepoRoot:        dir,
			WorktreePath:    dir,
			Remote:          req.Remote,
			BaseBranch:      result.BaseBranch,
			HeadBranch:      result.Branch,
			ScopePaths:      req.ScopePaths,
			CommitMessage:   req.CommitMessage,
			AuthorName:      req.AuthorName,
			AuthorEmail:     req.AuthorEmail,
			AllowFiles:      req.AllowFiles,
			MaxNewFileBytes: req.MaxNewFileBytes,
			MaxNewFiles:     req.MaxNewFiles,
			Git:             git,
		}
		if err := ValidateCommitRequest(ctx, preq); err != nil {
			return nil, err
		}
		staged, err := stageChanges(ctx, git, dir, changePaths(working))
		if err != nil {
			return nil, err
		}
		identityArgs, err := commitIdentityArgs(ctx, git, dir, preq)
		if err != nil {
			return nil, err
		}
		commitArgs := append(identityArgs, "commit", "--no-verify", "-m", req.CommitMessage)
		if _, err := git.Run(ctx, dir, commitArgs...); err != nil {
			return nil, fmt.Errorf("worktree: commit dirty changes before syncing: %w", err)
		}
		result.CommitCreated = true
		result.StagedFiles = staged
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
	if _, err := git.Run(ctx, dir, "merge", "--no-edit", "--no-verify", mergeRef); err != nil {
		conflicts, conflictErr := conflictFiles(ctx, git, dir)
		if conflictErr == nil && len(conflicts) > 0 {
			result.Result = SyncResultConflicts
			result.ConflictFiles = conflicts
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

func finishSyncBase(ctx context.Context, git GitRunner, dir string, req SyncBaseRequest, result *SyncBaseResult) (*SyncBaseResult, error) {
	inMerge, err := MergeInProgress(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	if !inMerge {
		return nil, errors.New("worktree: no merge is in progress to finish")
	}
	unmerged, err := conflictFiles(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	if len(unmerged) > 0 {
		result.Result = SyncResultConflicts
		result.ConflictFiles = unmerged
		return result, nil
	}
	markers, err := conflictMarkerFiles(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	if len(markers) > 0 {
		result.Result = SyncResultConflicts
		result.ConflictFiles = markers
		return result, nil
	}
	identityArgs, err := commitIdentityArgs(ctx, git, dir, PublishRequest{AuthorName: req.AuthorName, AuthorEmail: req.AuthorEmail})
	if err != nil {
		return nil, err
	}
	commitArgs := append(identityArgs, "commit", "--no-edit", "--no-verify")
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

// conflictMarkerFiles returns files that still contain merge conflict markers.
func conflictMarkerFiles(ctx context.Context, git GitRunner, dir string) ([]string, error) {
	res, err := git.Run(ctx, dir, "diff", "--name-only", "-z", "HEAD", "--")
	if err != nil {
		return nil, fmt.Errorf("worktree: list merge changes in %s: %w", dir, err)
	}
	var marked []string
	for _, path := range parseZList(res.Stdout) {
		fullPath := filepath.Join(dir, filepath.FromSlash(path))
		info, statErr := os.Lstat(fullPath)
		if statErr != nil || info.IsDir() || !info.Mode().IsRegular() {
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
	return marked, nil
}

// fileHasConflictMarkers reports whether a file contains a git conflict marker
// at the start of a line.
func fileHasConflictMarkers(fullPath string) (bool, error) {
	file, err := os.Open(fullPath)
	if err != nil {
		return false, fmt.Errorf("worktree: read %s for conflict markers: %w", fullPath, err)
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	for {
		line, readErr := reader.ReadString('\n')
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "=======" || strings.HasPrefix(trimmed, "<<<<<<<") || strings.HasPrefix(trimmed, ">>>>>>>") {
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
