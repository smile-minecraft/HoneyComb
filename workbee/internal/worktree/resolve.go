package worktree

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// remoteDefaultBranchName reports the default branch of remote using the
// remote tracking HEAD first and ls-remote as a fallback. It returns an empty
// string when the default branch cannot be determined.
func remoteDefaultBranchName(ctx context.Context, git GitRunner, dir, remote string) string {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		remote = defaultRemote
	}
	if res, err := git.Run(ctx, dir, "symbolic-ref", "--quiet", "--short", "refs/remotes/"+remote+"/HEAD"); err == nil {
		value := strings.TrimSpace(res.Stdout)
		prefix := remote + "/"
		if strings.HasPrefix(value, prefix) && len(value) > len(prefix) {
			return strings.TrimPrefix(value, prefix)
		}
	}
	if res, err := git.Run(ctx, dir, "ls-remote", "--symref", remote, "HEAD"); err == nil {
		for _, line := range strings.Split(res.Stdout, "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 3 && fields[0] == "ref" && fields[2] == "HEAD" && strings.HasPrefix(fields[1], "refs/heads/") {
				return strings.TrimPrefix(fields[1], "refs/heads/")
			}
		}
	}
	return ""
}

// ResolveBaseBranch returns requested when it is set. Otherwise it returns the
// remote default branch and finally falls back to main.
func ResolveBaseBranch(ctx context.Context, git GitRunner, dir, remote, requested string) string {
	if branch := strings.TrimSpace(requested); branch != "" {
		return branch
	}
	if branch := remoteDefaultBranchName(ctx, git, dir, remote); branch != "" {
		return branch
	}
	return defaultBaseBranch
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

// currentBaseBranchRef returns the ref that best represents the current base
// branch. When both the local branch and the remote tracking branch exist it
// picks the descendant of the two so newly fetched base commits are inspected
// while an unpushed local base branch still wins. It falls back to the base
// branch name when neither exists.
func currentBaseBranchRef(ctx context.Context, git GitRunner, dir, remote, base string) string {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		remote = defaultRemote
	}
	base = strings.TrimSpace(base)
	if base == "" {
		base = defaultBaseBranch
	}
	local := "refs/heads/" + base
	tracking := "refs/remotes/" + remote + "/" + base
	localExists := refExists(ctx, git, dir, local)
	trackingExists := refExists(ctx, git, dir, tracking)
	switch {
	case localExists && trackingExists:
		if isAncestorCommit(ctx, git, dir, local, tracking) {
			return tracking
		}
		return local
	case trackingExists:
		return tracking
	case localExists:
		return local
	default:
		return base
	}
}

// refExists reports whether ref resolves to a commit.
func refExists(ctx context.Context, git GitRunner, dir, ref string) bool {
	res, err := git.Run(ctx, dir, "rev-parse", "--verify", "--quiet", ref)
	return err == nil && strings.TrimSpace(res.Stdout) != ""
}

// isAncestorCommit reports whether ancestor is reachable from descendant.
func isAncestorCommit(ctx context.Context, git GitRunner, dir, ancestor, descendant string) bool {
	_, err := git.Run(ctx, dir, "merge-base", "--is-ancestor", ancestor, descendant)
	return err == nil
}

// baseBranchRef prefers the remote tracking branch when it exists and falls
// back to the local branch.
func baseBranchRef(ctx context.Context, git GitRunner, dir, remote, base string) string {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		remote = defaultRemote
	}
	base = strings.TrimSpace(base)
	if base == "" {
		base = defaultBaseBranch
	}
	candidate := "refs/remotes/" + remote + "/" + base
	if res, err := git.Run(ctx, dir, "rev-parse", "--verify", "--quiet", candidate); err == nil && strings.TrimSpace(res.Stdout) != "" {
		return candidate
	}
	return base
}

// mergeBaseCommit reports the merge base of baseRef and HEAD. It returns an
// empty string when the two refs share no history.
func mergeBaseCommit(ctx context.Context, git GitRunner, dir, baseRef string) (string, error) {
	res, err := git.Run(ctx, dir, "merge-base", baseRef, "HEAD")
	if err != nil {
		var cmdErr *GitCommandError
		if errors.As(err, &cmdErr) && cmdErr.Result.ExitCode == 1 {
			return "", nil
		}
		return "", fmt.Errorf("worktree: find merge base of %s and HEAD: %w", baseRef, err)
	}
	return strings.TrimSpace(res.Stdout), nil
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
