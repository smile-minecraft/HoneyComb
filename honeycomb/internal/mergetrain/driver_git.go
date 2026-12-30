package mergetrain

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// commitIdentity is the author and committer the train uses for the merge
// commits it creates inside an integration worktree. It is set on the command
// line so the train never depends on, or rewrites, the operator's git config.
var commitIdentity = []string{
	"-c", "user.name=honeycomb mergetrain",
	"-c", "user.email=mergetrain@honeycomb.invalid",
	"-c", "commit.gpgsign=false",
}

// GitCLIDriver is the default GitDriver: it shells out to the git CLI.
type GitCLIDriver struct {
	gitPath string
	env     []string
}

// NewGitCLIDriver returns a driver that runs the git on PATH.
//
// The environment is the process environment plus GIT_TERMINAL_PROMPT=0, so a
// command that would ask for credentials fails instead of hanging the daemon,
// and LC_ALL=C, so the messages the driver reads back do not change with the
// operator's locale.
func NewGitCLIDriver() *GitCLIDriver {
	return &GitCLIDriver{
		gitPath: "git",
		env:     append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"),
	}
}

// WithGitPath returns a copy of the driver that runs another git binary.
func (d *GitCLIDriver) WithGitPath(path string) *GitCLIDriver {
	clone := *d
	clone.gitPath = path
	return &clone
}

// WithEnv returns a copy of the driver that runs git with env instead of the
// process environment. Tests use it to keep git away from the real home
// directory.
func (d *GitCLIDriver) WithEnv(env []string) *GitCLIDriver {
	clone := *d
	clone.env = append([]string(nil), env...)
	return &clone
}

// run runs one git command in dir and returns its trimmed standard output.
func (d *GitCLIDriver) run(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, d.gitPath, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = d.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		return stdout.String(), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, detail)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// FetchBase refreshes the remote tracking ref of the base branch.
func (d *GitCLIDriver) FetchBase(ctx context.Context, repoDir string, remote string, baseBranch string) (string, error) {
	if err := validatePath("repository directory", repoDir); err != nil {
		return "", err
	}
	remoteName, err := validateRemote(remote)
	if err != nil {
		return "", err
	}
	if err := validateName("base branch", baseBranch); err != nil {
		return "", err
	}
	tracking := fmt.Sprintf("refs/remotes/%s/%s", remoteName, baseBranch)
	refspec := fmt.Sprintf("+refs/heads/%s:%s", baseBranch, tracking)
	if _, err := d.run(ctx, repoDir, "fetch", "--no-tags", "--", remoteName, refspec); err != nil {
		return "", err
	}
	// rev-parse reads a revision, not a path, so it takes no "--"; the ref name
	// is validated above and can never be read as an option.
	sha, err := d.run(ctx, repoDir, "rev-parse", "--verify", tracking+"^{commit}")
	if err != nil {
		return "", err
	}
	return sha, nil
}

// FetchRef fetches one remote ref into a local ref.
func (d *GitCLIDriver) FetchRef(ctx context.Context, repoDir string, remote string, remoteRef string, localRef string) (string, error) {
	if err := validatePath("repository directory", repoDir); err != nil {
		return "", err
	}
	remoteName, err := validateRemote(remote)
	if err != nil {
		return "", err
	}
	if err := validateName("remote ref", remoteRef); err != nil {
		return "", err
	}
	if err := validateName("local ref", localRef); err != nil {
		return "", err
	}
	refspec := fmt.Sprintf("+%s:%s", remoteRef, localRef)
	if _, err := d.run(ctx, repoDir, "fetch", "--no-tags", "--", remoteName, refspec); err != nil {
		return "", err
	}
	sha, err := d.run(ctx, repoDir, "rev-parse", "--verify", localRef+"^{commit}")
	if err != nil {
		return "", err
	}
	return sha, nil
}

// WorktreeAdd creates an isolated worktree on a new branch at rev.
func (d *GitCLIDriver) WorktreeAdd(ctx context.Context, repoDir string, path string, branch string, rev string) error {
	if err := validatePath("repository directory", repoDir); err != nil {
		return err
	}
	if err := validatePath("worktree path", path); err != nil {
		return err
	}
	if err := validateName("worktree branch", branch); err != nil {
		return err
	}
	if _, err := validateSHA(rev); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), queueDirMode); err != nil {
		return fmt.Errorf("mergetrain: worktree add: create %s: %v", filepath.Dir(path), err)
	}
	// A branch left behind by a crashed run must not stop the new worktree.
	if _, err := d.run(ctx, repoDir, "branch", "-D", "--", branch); err != nil {
		// Nothing to delete is the normal case.
		_ = err
	}
	if _, err := d.run(ctx, repoDir, "worktree", "add", "-b", branch, "--", path, rev); err != nil {
		return err
	}
	return nil
}

// WorktreeRemove deletes a worktree, discarding whatever it holds.
func (d *GitCLIDriver) WorktreeRemove(ctx context.Context, repoDir string, path string) error {
	if path == "" {
		return nil
	}
	if err := validatePath("repository directory", repoDir); err != nil {
		return err
	}
	if err := validatePath("worktree path", path); err != nil {
		return err
	}
	if _, err := d.run(ctx, repoDir, "worktree", "remove", "--force", "--", path); err != nil {
		// A worktree that is already gone is not a failure worth reporting, but
		// the directory still has to be cleaned up so the next run starts fresh.
		if removeErr := os.RemoveAll(path); removeErr != nil {
			return err
		}
	}
	_, _ = d.run(ctx, repoDir, "worktree", "prune")
	return nil
}

// MergeIntoWorktree merges rev into the worktree at path.
//
// A conflict is an answer, not an error: the merge is aborted and the unmerged
// paths are returned so the caller can tell the author exactly what clashed.
// The train never resolves a conflict on its own.
func (d *GitCLIDriver) MergeIntoWorktree(ctx context.Context, worktree string, rev string) (MergeResult, error) {
	if err := validatePath("worktree path", worktree); err != nil {
		return MergeResult{}, err
	}
	if _, err := validateSHA(rev); err != nil {
		return MergeResult{}, err
	}
	args := append([]string{}, commitIdentity...)
	args = append(args, "merge", "--no-ff", "--no-edit", "-m", "mergetrain: integrate "+shortSHA(rev), "--", rev)
	if _, err := d.run(ctx, worktree, args...); err != nil {
		conflicts, listErr := d.run(ctx, worktree, "diff", "--name-only", "--diff-filter=U")
		var paths []string
		if listErr == nil {
			for _, line := range strings.Split(conflicts, "\n") {
				if trimmed := strings.TrimSpace(line); trimmed != "" {
					paths = append(paths, trimmed)
				}
			}
		}
		// Put the worktree back the way it was, so the next pull request in the
		// batch merges into a clean tree.
		_, _ = d.run(ctx, worktree, "merge", "--abort")
		if len(paths) > 0 {
			return MergeResult{Merged: false, Conflicts: paths}, nil
		}
		return MergeResult{}, err
	}
	commit, err := d.run(ctx, worktree, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return MergeResult{}, err
	}
	return MergeResult{Merged: true, Commit: commit}, nil
}

// PushBranch pushes refspec from dir to remote.
func (d *GitCLIDriver) PushBranch(ctx context.Context, dir string, remote string, refspec string) error {
	if err := validatePath("push directory", dir); err != nil {
		return err
	}
	remoteName, err := validateRemote(remote)
	if err != nil {
		return err
	}
	clean, err := validateRefspec(refspec)
	if err != nil {
		return err
	}
	_, err = d.run(ctx, dir, "push", "--", remoteName, clean)
	return err
}

// DeleteRemoteBranch deletes branch on remote.
//
// The branch is named by its full ref name and the command carries "--", so a
// branch called "--force" is a branch and not an option, and only a branch can
// be deleted: a tag or a ref outside refs/heads is out of reach.
func (d *GitCLIDriver) DeleteRemoteBranch(ctx context.Context, repoDir string, remote string, branch string) error {
	trimmed := strings.TrimSpace(branch)
	if trimmed == "" {
		return nil
	}
	if err := validatePath("repository directory", repoDir); err != nil {
		return err
	}
	remoteName, err := validateRemote(remote)
	if err != nil {
		return err
	}
	trimmed = strings.TrimPrefix(trimmed, "refs/heads/")
	if err := validateName("branch", trimmed); err != nil {
		return err
	}
	_, err = d.run(ctx, repoDir, "push", "--delete", "--", remoteName, "refs/heads/"+trimmed)
	return err
}

// DeleteLocalBranch deletes branch in repoDir. A branch that is already gone is
// not an error.
func (d *GitCLIDriver) DeleteLocalBranch(ctx context.Context, repoDir string, branch string) error {
	trimmed := strings.TrimSpace(branch)
	if trimmed == "" {
		return nil
	}
	if err := validatePath("repository directory", repoDir); err != nil {
		return err
	}
	if err := validateName("branch", trimmed); err != nil {
		return err
	}
	_, err := d.run(ctx, repoDir, "branch", "-D", "--", trimmed)
	var exitErr *exec.ExitError
	if err != nil && errors.As(err, &exitErr) && strings.Contains(err.Error(), "not found") {
		return nil
	}
	return err
}
