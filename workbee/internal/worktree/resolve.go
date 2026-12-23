package worktree

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// remoteDefaultBranchName reports the default branch of remote using the
// remote tracking HEAD first and ls-remote as a fallback. An unreachable
// remote, an unconfigured remote or an unknown default is an error so callers
// never silently fall back to a guessed base branch.
func remoteDefaultBranchName(ctx context.Context, git GitRunner, dir, remote string) (string, error) {
	probe := newRepoProbe(ctx, git, dir, remote)
	return probe.remoteDefaultBranch()
}

// ResolveBaseBranch returns requested when it is set. Otherwise it resolves
// the remote default branch. It never falls back to main: an unresolvable
// default branch is an error that names the reason.
func ResolveBaseBranch(ctx context.Context, git GitRunner, dir, remote, requested string) (string, error) {
	if branch := strings.TrimSpace(requested); branch != "" {
		return branch, nil
	}
	return remoteDefaultBranchName(ctx, git, dir, remote)
}

// CurrentBranch returns the branch checked out in dir. A detached HEAD is an
// error because there is nothing meaningful to publish.
func CurrentBranch(ctx context.Context, git GitRunner, dir string) (string, error) {
	res, err := git.Run(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", fmt.Errorf("worktree: inspect branch in %s: %w", dir, err)
	}
	branch := strings.TrimSpace(res.Stdout)
	if branch == "" || branch == "HEAD" {
		return "", fmt.Errorf("worktree: %s has a detached HEAD", dir)
	}
	return branch, nil
}

// MergeInProgress reports whether dir has an unfinished merge.
func MergeInProgress(ctx context.Context, git GitRunner, dir string) (bool, error) {
	res, err := git.Run(ctx, dir, "rev-parse", "--verify", "--quiet", "MERGE_HEAD")
	if err == nil {
		return strings.TrimSpace(res.Stdout) != "", nil
	}
	var cmdErr *GitCommandError
	if errors.As(err, &cmdErr) && cmdErr.Result.ExitCode == 1 {
		return false, nil
	}
	return false, fmt.Errorf("worktree: inspect merge state in %s: %w", dir, err)
}
