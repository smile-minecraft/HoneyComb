package work

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// GitInspector supplies the repository facts the gates depend on. It exists as
// an interface so that tests can drive fingerprints, diffs and upstream state
// deterministically without a real git repository.
type GitInspector interface {
	// UpstreamBase returns the commit a fresh branch should be based on: the
	// merge-base of HEAD with the repository's upstream ref.
	UpstreamBase(ctx context.Context, worktreePath string) (string, error)
	// Fingerprint returns a stable hash of the worktree state, covering HEAD,
	// the tracked diff and every untracked file's content. Any edit after a
	// verification run changes the fingerprint and invalidates its evidence.
	Fingerprint(ctx context.Context, worktreePath string) (string, error)
	// Diff returns a unified diff of the worktree against baseCommit,
	// including untracked files rendered as new files. An empty baseCommit
	// diffs against HEAD.
	Diff(ctx context.Context, worktreePath, baseCommit string) (string, error)
	// IsAncestor reports whether ancestor is reachable from descendant.
	IsAncestor(ctx context.Context, worktreePath, ancestor, descendant string) (bool, error)
}

// gitClient is the production GitInspector built on git plumbing commands.
type gitClient struct {
	runner CommandRunner
}

// upstreamCandidates are the refs tried, in order, when resolving the upstream
// base of a worktree.
var upstreamCandidates = []string{"@{upstream}", "origin/HEAD", "origin/main", "origin/master", "main", "master"}

// UpstreamBase resolves the first upstream ref that exists in the worktree and
// returns its merge-base with HEAD.
func (g gitClient) UpstreamBase(ctx context.Context, worktreePath string) (string, error) {
	if strings.TrimSpace(worktreePath) == "" {
		return "", newError(CodeInvalidArgument, "worktree path is required to resolve the upstream base", nil)
	}
	for _, candidate := range upstreamCandidates {
		if _, err := g.git(ctx, worktreePath, "rev-parse", "--verify", "--quiet", candidate+"^{commit}"); err != nil {
			continue
		}
		base, err := g.git(ctx, worktreePath, "merge-base", "HEAD", candidate)
		if err != nil {
			continue
		}
		base = strings.TrimSpace(base)
		if base != "" {
			return base, nil
		}
	}
	return "", newError(CodeFingerprintUnavailable, "no upstream ref found for worktree", map[string]any{"worktree_path": worktreePath})
}

// Fingerprint hashes HEAD, the porcelain status, the binary diff of tracked
// changes and the content of every untracked file.
func (g gitClient) Fingerprint(ctx context.Context, worktreePath string) (string, error) {
	if strings.TrimSpace(worktreePath) == "" {
		return "", newError(CodeFingerprintUnavailable, "worktree path is required to fingerprint", nil)
	}
	head, err := g.git(ctx, worktreePath, "rev-parse", "HEAD")
	if err != nil {
		return "", newError(CodeFingerprintUnavailable, "cannot read HEAD of worktree", map[string]any{"worktree_path": worktreePath})
	}
	status, err := g.git(ctx, worktreePath, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return "", newError(CodeFingerprintUnavailable, "cannot read worktree status", map[string]any{"worktree_path": worktreePath})
	}
	tracked, err := g.git(ctx, worktreePath, "diff", "--binary", "--no-ext-diff", "HEAD")
	if err != nil {
		return "", newError(CodeFingerprintUnavailable, "cannot diff worktree against HEAD", map[string]any{"worktree_path": worktreePath})
	}

	digest := sha256.New()
	writeFingerprintField(digest, "head", strings.TrimSpace(head))
	writeFingerprintField(digest, "status", status)
	writeFingerprintField(digest, "diff", tracked)

	untracked, err := g.untrackedFiles(ctx, worktreePath)
	if err != nil {
		return "", err
	}
	for _, rel := range untracked {
		writeFingerprintField(digest, "untracked-path", rel)
		content, readErr := os.ReadFile(filepath.Join(worktreePath, filepath.FromSlash(rel)))
		if readErr != nil {
			writeFingerprintField(digest, "untracked-error", readErr.Error())
			continue
		}
		writeFingerprintField(digest, "untracked-content", string(content))
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// Diff renders the tracked diff against baseCommit plus synthetic new-file
// diffs for untracked files, so that hygiene and scope checks see new files.
func (g gitClient) Diff(ctx context.Context, worktreePath, baseCommit string) (string, error) {
	if strings.TrimSpace(worktreePath) == "" {
		return "", newError(CodeFingerprintUnavailable, "worktree path is required to diff", nil)
	}
	args := []string{"diff", "--no-color", "--no-ext-diff", "--find-renames"}
	if strings.TrimSpace(baseCommit) != "" {
		args = append(args, baseCommit)
	}
	diff, err := g.git(ctx, worktreePath, args...)
	if err != nil && strings.TrimSpace(baseCommit) != "" {
		return "", newError(CodeFingerprintUnavailable, "cannot diff worktree against base commit", map[string]any{"base_commit": baseCommit})
	}

	untracked, err := g.untrackedFiles(ctx, worktreePath)
	if err != nil {
		return "", err
	}
	var builder strings.Builder
	builder.WriteString(diff)
	for _, rel := range untracked {
		builder.WriteString(renderNewFileDiff(worktreePath, rel))
	}
	return builder.String(), nil
}

// IsAncestor wraps git merge-base --is-ancestor: exit code 0 means ancestor is
// reachable from descendant, exit code 1 means it is not.
func (g gitClient) IsAncestor(ctx context.Context, worktreePath, ancestor, descendant string) (bool, error) {
	if strings.TrimSpace(worktreePath) == "" {
		return false, newError(CodeInvalidArgument, "worktree path is required to query ancestry", nil)
	}
	if strings.TrimSpace(ancestor) == "" || strings.TrimSpace(descendant) == "" {
		return false, newError(CodeInvalidArgument, "both commits are required to query ancestry", nil)
	}
	result, err := g.runner.Run(ctx, "git", []string{"merge-base", "--is-ancestor", ancestor, descendant}, worktreePath)
	if err != nil {
		return false, newError(CodeFingerprintUnavailable, "cannot query git ancestry", map[string]any{"error": err.Error()})
	}
	switch result.ExitCode {
	case 0:
		return true, nil
	case 1:
		return false, nil
	default:
		return false, newError(CodeFingerprintUnavailable, "git merge-base --is-ancestor failed", map[string]any{"exit_code": result.ExitCode})
	}
}

// git runs one git plumbing command and returns its stdout.
func (g gitClient) git(ctx context.Context, worktreePath string, args ...string) (string, error) {
	result, err := g.runner.Run(ctx, "git", args, worktreePath)
	if err != nil {
		return "", err
	}
	if result.ExitCode != 0 {
		return "", fmt.Errorf("work: git %s exited %d: %s", strings.Join(args, " "), result.ExitCode, strings.TrimSpace(result.Combined()))
	}
	return result.Stdout, nil
}

// untrackedFiles lists untracked, non-ignored files relative to the worktree.
func (g gitClient) untrackedFiles(ctx context.Context, worktreePath string) ([]string, error) {
	out, err := g.git(ctx, worktreePath, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, newError(CodeFingerprintUnavailable, "cannot list untracked files", map[string]any{"worktree_path": worktreePath})
	}
	entries := strings.Split(out, "\x00")
	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		files = append(files, trimmed)
	}
	sort.Strings(files)
	return files, nil
}

// renderNewFileDiff renders an untracked file as a unified diff whose added
// lines start with "+", which is the shape the hygiene scanner parses.
func renderNewFileDiff(worktreePath, rel string) string {
	content, err := os.ReadFile(filepath.Join(worktreePath, filepath.FromSlash(rel)))
	if err != nil {
		return ""
	}
	lines := strings.Split(string(content), "\n")
	var builder strings.Builder
	builder.WriteString("diff --git a/" + rel + " b/" + rel + "\n")
	builder.WriteString("--- /dev/null\n")
	builder.WriteString("+++ b/" + rel + "\n")
	builder.WriteString("@@ -0,0 +1," + strconv.Itoa(len(lines)) + " @@\n")
	for _, line := range lines {
		if line == "" && len(lines) > 1 {
			continue
		}
		builder.WriteString("+" + line + "\n")
	}
	return builder.String()
}

// writeFingerprintField feeds one labelled field into the fingerprint digest
// with a length prefix so that adjacent fields cannot collide.
func writeFingerprintField(digest interface{ Write([]byte) (int, error) }, label, value string) {
	field := label + ":" + strconv.Itoa(len(value)) + ":" + value + "\n"
	if _, err := digest.Write([]byte(field)); err != nil {
		return
	}
}

// newFingerprintInspector returns the default GitInspector for a runner.
func newFingerprintInspector(runner CommandRunner) GitInspector {
	if runner == nil {
		runner = execRunner{}
	}
	return gitClient{runner: runner}
}

// errMissingFile reports whether err is a not-exist filesystem error.
func errMissingFile(err error) bool {
	return err != nil && errors.Is(err, os.ErrNotExist)
}
