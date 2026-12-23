package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// candidateIndexPrefix names the temporary index files that carry the commit
// candidate. They live next to the repository index and are always removed.
const candidateIndexPrefix = "workbee-candidate-index-"

// gitlinkMode is the index mode git uses for a submodule commit entry.
const gitlinkMode = "160000"

// stagePlan lists the paths a publish writes into the real index once every
// guardrail passed. Forced holds the paths the caller listed explicitly, which
// are staged with git add -f so an ignored file can be published on purpose.
type stagePlan struct {
	Forced  []string
	Pending []string
}

// candidatePlan is the exact change set a commit would carry, computed on a
// temporary copy of the repository index.
type candidatePlan struct {
	// Changes lists the changes git would commit, with no net zero path.
	Changes []FileChange
	// Stage lists the paths that produce those changes.
	Stage stagePlan
	// Nested lists nested git repositories found in the worktree.
	Nested []string
	// StagedOnly lists paths whose staged content the candidate does not carry
	// because the worktree is back at HEAD. Staging the candidate for real would
	// replace that content, and committing around it would publish it unseen.
	StagedOnly []string
}

// planCandidateCommit copies the repository index into a temporary index file,
// stages the worktree changes and the caller listed paths into that copy, and
// reads back the changes git would really commit. The repository index is never
// modified, so a preview can never change what the user has staged, and the
// candidate is the only source of the worktree changes a publish reports.
func planCandidateCommit(ctx context.Context, git GitRunner, dir string, listed []string, basePaths map[string]struct{}) (candidatePlan, error) {
	var plan candidatePlan
	if dir == "" {
		return plan, nil
	}
	// Only the status of each entry matters here; newness is decided later
	// from the base commit tree and the staged candidate diff.
	status, err := worktreeChanges(ctx, git, dir, nil)
	if err != nil {
		return plan, err
	}
	nested := map[string]struct{}{}
	for _, change := range status {
		if !isNestedRepository(dir, change) {
			continue
		}
		path := strings.TrimSuffix(change.Path, "/")
		if path == "" {
			continue
		}
		nested[path] = struct{}{}
		plan.Nested = append(plan.Nested, path)
	}
	forced, err := stageableListedPaths(ctx, git, dir, listed, nested)
	if err != nil {
		return plan, err
	}
	forcedSet := make(map[string]struct{}, len(forced))
	for _, path := range forced {
		forcedSet[path] = struct{}{}
	}
	var pending []string
	for _, change := range status {
		if _, skip := nested[strings.TrimSuffix(change.Path, "/")]; skip {
			continue
		}
		if _, forced := forcedSet[change.Path]; forced {
			continue
		}
		if !hasUnstagedWorktreeChange(change.Status) {
			continue
		}
		pending = append(pending, change.Path)
	}
	plan.Stage = stagePlan{Forced: forced, Pending: pending}
	index, err := newCandidateIndex(ctx, git, dir)
	if err != nil {
		return plan, err
	}
	defer index.remove()
	if err := index.stage(ctx, git, dir, plan.Stage); err != nil {
		return plan, err
	}
	changes, err := index.changes(ctx, git, dir, basePaths)
	if err != nil {
		return plan, err
	}
	plan.Changes = changes
	plan.StagedOnly = stagedOnlyPaths(status, changes)
	return plan, nil
}

// stagedOnlyPaths returns the paths with staged content that the candidate
// changes leave out. It is empty when the candidate is empty, because nothing
// is staged or committed then.
func stagedOnlyPaths(status, candidate []FileChange) []string {
	if len(candidate) == 0 {
		return nil
	}
	carried := make(map[string]struct{}, len(candidate))
	for _, change := range candidate {
		carried[change.Path] = struct{}{}
	}
	var paths []string
	for _, change := range status {
		if len(change.Status) != 2 || strings.ContainsAny(change.Status[:1], " ?!U") {
			continue
		}
		if _, ok := carried[change.Path]; !ok {
			paths = append(paths, change.Path)
		}
	}
	return paths
}

// isNestedRepository reports whether an untracked status entry is a nested git
// repository. git reports such a directory with a trailing separator, and a
// directory that holds a .git entry is never something a publish should turn
// into a gitlink silently.
func isNestedRepository(dir string, change FileChange) bool {
	if !strings.HasPrefix(change.Status, "??") {
		return false
	}
	if path := strings.TrimSuffix(change.Path, "/"); path != change.Path {
		return true
	}
	if dir == "" || change.Path == "" {
		return false
	}
	_, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(change.Path), ".git"))
	return err == nil
}

// stageableListedPaths keeps the caller listed paths git add can stage. A path
// that names nothing would make git add fail, and one that names a plain
// directory would stage a tree nobody listed.
func stageableListedPaths(ctx context.Context, git GitRunner, dir string, listed []string, nested map[string]struct{}) ([]string, error) {
	if len(listed) == 0 {
		return nil, nil
	}
	modes, err := indexModes(ctx, git, dir, listed)
	if err != nil {
		return nil, err
	}
	forced := make([]string, 0, len(listed))
	seen := map[string]struct{}{}
	for _, path := range listed {
		if path == "" {
			continue
		}
		if _, skip := nested[path]; skip {
			continue
		}
		if _, dup := seen[path]; dup {
			continue
		}
		if !stageablePath(dir, path, modes) {
			continue
		}
		seen[path] = struct{}{}
		forced = append(forced, path)
	}
	return forced, nil
}

// stageablePath reports whether path names something git add can stage: an
// existing file, symlink or gitlink directory, or a tracked path that was
// removed from the worktree.
func stageablePath(dir, path string, modes map[string]string) bool {
	info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(path)))
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return false
		}
		_, tracked := modes[path]
		return tracked
	}
	if info.IsDir() {
		return modes[path] == gitlinkMode
	}
	return true
}

// indexModes returns the index mode of each path that the index tracks.
func indexModes(ctx context.Context, git GitRunner, dir string, paths []string) (map[string]string, error) {
	args := append([]string{"--literal-pathspecs", "ls-files", "-s", "-z", "--"}, paths...)
	res, err := git.Run(ctx, dir, args...)
	if err != nil {
		return nil, fmt.Errorf("worktree: inspect the index entries of the listed files: %w", err)
	}
	modes := map[string]string{}
	for _, record := range strings.Split(res.Stdout, "\x00") {
		tab := strings.IndexByte(record, '\t')
		if tab < 0 {
			continue
		}
		fields := strings.Fields(record[:tab])
		if len(fields) < 3 {
			continue
		}
		modes[record[tab+1:]] = fields[0]
	}
	return modes, nil
}

// candidateIndex is a temporary copy of the repository index.
type candidateIndex struct {
	path string
}

// newCandidateIndex copies the repository index to a temporary file inside the
// git directory so the candidate can be staged without touching the index.
func newCandidateIndex(ctx context.Context, git GitRunner, dir string) (*candidateIndex, error) {
	indexPath, err := repositoryIndexPath(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	original, err := os.ReadFile(indexPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("worktree: read the repository index: %w", err)
	}
	file, err := os.CreateTemp(filepath.Dir(indexPath), candidateIndexPrefix+"*")
	if err != nil {
		return nil, fmt.Errorf("worktree: create the candidate index: %w", err)
	}
	name := file.Name()
	if len(original) == 0 {
		// git treats a missing index file as an empty index, but an empty file
		// is not a valid index, so the file is removed for git to recreate.
		file.Close()
		if err := os.Remove(name); err != nil {
			return nil, fmt.Errorf("worktree: prepare the candidate index: %w", err)
		}
		return &candidateIndex{path: name}, nil
	}
	if _, err := file.Write(original); err != nil {
		file.Close()
		os.Remove(name)
		return nil, fmt.Errorf("worktree: copy the repository index into the candidate index: %w", err)
	}
	if err := file.Close(); err != nil {
		os.Remove(name)
		return nil, fmt.Errorf("worktree: close the candidate index: %w", err)
	}
	return &candidateIndex{path: name}, nil
}

// remove deletes the temporary index file.
func (c *candidateIndex) remove() {
	if c == nil || c.path == "" {
		return
	}
	_ = os.Remove(c.path)
}

// env renders the environment that points git at the candidate index.
func (c *candidateIndex) env() []string {
	return []string{"GIT_INDEX_FILE=" + c.path}
}

// stage writes the planned paths into the candidate index.
func (c *candidateIndex) stage(ctx context.Context, git GitRunner, dir string, plan stagePlan) error {
	if err := addToIndex(ctx, git, dir, plan.Forced, true, c.env()); err != nil {
		return fmt.Errorf("worktree: stage the listed files in the candidate index: %w", err)
	}
	if err := addToIndex(ctx, git, dir, plan.Pending, false, c.env()); err != nil {
		return fmt.Errorf("worktree: stage the worktree changes in the candidate index: %w", err)
	}
	return nil
}

// changes reports the changes the candidate index would commit.
func (c *candidateIndex) changes(ctx context.Context, git GitRunner, dir string, basePaths map[string]struct{}) ([]FileChange, error) {
	return stagedCandidateChanges(ctx, git, dir, c.env(), basePaths)
}

// repositoryIndexPath reports the absolute path of the repository index that
// belongs to dir.
func repositoryIndexPath(ctx context.Context, git GitRunner, dir string) (string, error) {
	res, err := git.Run(ctx, dir, "rev-parse", "--git-path", "index")
	if err != nil {
		return "", fmt.Errorf("worktree: locate the index of %s: %w", dir, err)
	}
	indexPath := strings.TrimSpace(res.Stdout)
	if indexPath == "" {
		return "", fmt.Errorf("worktree: locate the index of %s: git reported no index path", dir)
	}
	if !filepath.IsAbs(indexPath) {
		indexPath = filepath.Join(dir, filepath.FromSlash(indexPath))
	}
	return indexPath, nil
}

// addToIndex stages paths with literal pathspecs, optionally forcing the add
// and optionally targeting an alternate index file.
func addToIndex(ctx context.Context, git GitRunner, dir string, paths []string, force bool, env []string) error {
	if len(paths) == 0 {
		return nil
	}
	args := []string{"--literal-pathspecs", "add"}
	if force {
		args = append(args, "-f")
	}
	args = append(args, "--")
	args = append(args, paths...)
	_, err := gitWithEnv(ctx, git, dir, env, args...)
	return err
}

// stagedCandidateChanges reads the staged changes of the index selected by env
// and marks every path that the base commit does not track as new.
func stagedCandidateChanges(ctx context.Context, git GitRunner, dir string, env []string, basePaths map[string]struct{}) ([]FileChange, error) {
	res, err := gitWithEnv(ctx, git, dir, env, "diff", "--cached", "--no-renames", "--name-status", "-z", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("worktree: inspect the staged changes: %w", err)
	}
	changes, err := parseNameStatusChanges(res.Stdout)
	if err != nil {
		return nil, err
	}
	for index := range changes {
		changes[index].New = !deletionStatus(changes[index].Status) && !baseTreeHas(basePaths, changes[index].Path)
	}
	return changes, nil
}

// parseNameStatusChanges decodes git diff --name-status -z output. A rename or
// copy status is an error rather than something to unwrap quietly, so every
// scan runs with --no-renames and neither side of a rename is hidden.
func parseNameStatusChanges(output string) ([]FileChange, error) {
	records := strings.Split(output, "\x00")
	changes := make([]FileChange, 0, len(records)/2)
	for position := 0; position+1 < len(records); position += 2 {
		status := strings.TrimSpace(records[position])
		path := records[position+1]
		if status == "" || path == "" {
			continue
		}
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			return nil, fmt.Errorf("worktree: unexpected rename or copy status %q for %q; git diff must run with --no-renames", status, path)
		}
		changes = append(changes, FileChange{Path: path, Status: status[:1]})
	}
	return changes, nil
}

// indexSnapshot keeps the bytes of the repository index so a failed publish can
// put the index back exactly as it was.
type indexSnapshot struct {
	path     string
	existed  bool
	mode     os.FileMode
	contents []byte
}

// captureIndex reads the repository index before a publish mutates it.
func captureIndex(ctx context.Context, git GitRunner, dir string) (*indexSnapshot, error) {
	indexPath, err := repositoryIndexPath(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(indexPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &indexSnapshot{path: indexPath}, nil
		}
		return nil, fmt.Errorf("worktree: inspect the repository index: %w", err)
	}
	contents, err := os.ReadFile(indexPath)
	if err != nil {
		return nil, fmt.Errorf("worktree: read the repository index: %w", err)
	}
	return &indexSnapshot{path: indexPath, existed: true, mode: info.Mode().Perm(), contents: contents}, nil
}

// restore writes back the captured index.
func (s *indexSnapshot) restore() error {
	if s == nil || s.path == "" {
		return nil
	}
	if !s.existed {
		if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	mode := s.mode
	if mode == 0 {
		mode = 0o600
	}
	if err := os.WriteFile(s.path, s.contents, mode); err != nil {
		return fmt.Errorf("worktree: restore the repository index: %w", err)
	}
	return nil
}

// stageCandidate writes the checked candidate into the repository index and
// verifies the index now holds exactly those changes.
func stageCandidate(ctx context.Context, git GitRunner, dir string, plan stagePlan, candidate []FileChange) ([]string, error) {
	if err := addToIndex(ctx, git, dir, plan.Forced, true, nil); err != nil {
		return nil, fmt.Errorf("worktree: stage the listed files: %w", err)
	}
	if err := addToIndex(ctx, git, dir, plan.Pending, false, nil); err != nil {
		return nil, fmt.Errorf("worktree: stage the worktree changes: %w", err)
	}
	staged, err := stagedCandidateChanges(ctx, git, dir, nil, nil)
	if err != nil {
		return nil, err
	}
	if !sameChangePaths(staged, candidate) {
		return nil, fmt.Errorf("worktree: the staged changes %v do not match the checked changes %v", changePaths(staged), changePaths(candidate))
	}
	return changePaths(staged), nil
}

// commitChanges lists the files a commit actually changed.
func commitChanges(ctx context.Context, git GitRunner, dir, sha string) ([]FileChange, error) {
	res, err := git.Run(ctx, dir, "diff-tree", "--no-commit-id", "--root", "-r", "--no-renames", "--name-status", "-z", sha)
	if err != nil {
		return nil, fmt.Errorf("worktree: inspect commit %s: %w", sha, err)
	}
	return parseNameStatusChanges(res.Stdout)
}

// sameChangePaths reports whether two change lists name the same paths.
func sameChangePaths(current, expected []FileChange) bool {
	if len(current) != len(expected) {
		return false
	}
	want := make(map[string]struct{}, len(expected))
	for _, change := range expected {
		want[change.Path] = struct{}{}
	}
	for _, change := range current {
		if _, ok := want[change.Path]; !ok {
			return false
		}
	}
	return true
}

// commitCandidate writes the checked candidate into the repository index,
// commits it with the resolved identity and verifies the commit carries exactly
// the candidate files. Any failure before the commit completes restores the
// index, so a refused publish leaves the staged state unchanged. A non-empty
// approvedTree is the only content the commit may carry.
func commitCandidate(ctx context.Context, git GitRunner, dir string, plan stagePlan, candidate []FileChange, identityArgs []string, message, approvedTree string) (string, error) {
	snapshot, err := captureIndex(ctx, git, dir)
	if err != nil {
		return "", err
	}
	fail := func(cause error) (string, error) {
		if restoreErr := snapshot.restore(); restoreErr != nil {
			return "", fmt.Errorf("%w; %v", cause, restoreErr)
		}
		return "", cause
	}
	if _, err := stageCandidate(ctx, git, dir, plan, candidate); err != nil {
		return fail(err)
	}
	if approvedTree != "" {
		tree, err := writeTree(ctx, git, dir, nil)
		if err == nil {
			err = requireTree(tree, approvedTree)
		}
		if err != nil {
			return fail(err)
		}
	}
	commitArgs := append(append([]string(nil), identityArgs...), "commit", "--no-verify", "-m", message)
	if _, err := git.Run(ctx, dir, commitArgs...); err != nil {
		return fail(fmt.Errorf("worktree: commit changes: %w", err))
	}
	sha, err := headCommit(ctx, git, dir)
	if err != nil {
		return "", err
	}
	committed, err := commitChanges(ctx, git, dir, sha)
	if err != nil {
		return "", err
	}
	if !sameChangePaths(committed, candidate) {
		return "", fmt.Errorf("worktree: commit %s changed %v, but the checked changes were %v; nothing was pushed", shortSHA(sha), changePaths(committed), changePaths(candidate))
	}
	return sha, nil
}

// shortSHA renders at most 12 characters of a commit id for messages.
func shortSHA(sha string) string {
	if len(sha) < 12 {
		return sha
	}
	return sha[:12]
}
