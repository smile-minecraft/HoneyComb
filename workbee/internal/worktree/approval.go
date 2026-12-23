package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// PublishCandidate is the exact content a publish is about to put on the remote
// branch, as handed to PublishRequest.Approve.
type PublishCandidate struct {
	// Tree is the git tree the published commit will carry. A publish that ends
	// up with any other tree is refused.
	Tree string
	// BaseBranch is the branch the pull request targets, and BaseCommit the
	// commit it is compared with, empty when the histories are unrelated.
	BaseBranch string
	BaseCommit string
	// Files lists every changed file and Allowed the waived artifact checks.
	Files   []PublishFile
	Allowed []AllowedFile
	// Diff is the whole change from BaseCommit to Tree. Unshown lists the paths
	// whose content it can not show because they are binary.
	Diff    string
	Unshown []string
}

// ApproveFunc decides about one candidate. An error refuses the publish before
// anything is staged, committed or pushed, and is returned as it is.
type ApproveFunc func(ctx context.Context, candidate PublishCandidate) error

// approveCandidate asks req.Approve about the exact tree the publish will carry
// and returns that tree. Without an Approve hook it returns an empty tree id,
// which leaves the publish as it was.
func approveCandidate(ctx context.Context, git GitRunner, probe *repoProbe, req PublishRequest, report guardReport) (string, error) {
	if req.Approve == nil {
		return "", nil
	}
	baseCommit, _, err := probe.baseTree(req.BaseBranch)
	if err != nil {
		return "", err
	}
	tree, err := candidateTree(ctx, git, probe.dir, report)
	if err != nil {
		return "", err
	}
	diff, unshown, err := candidateDiff(ctx, git, probe.dir, baseCommit, tree)
	if err != nil {
		return "", err
	}
	if err := req.Approve(ctx, PublishCandidate{
		Tree:       tree,
		BaseBranch: req.BaseBranch,
		BaseCommit: baseCommit,
		Files:      describeChanges(probe.dir, report.Changes),
		Allowed:    report.Allowed,
		Diff:       diff,
		Unshown:    unshown,
	}); err != nil {
		return "", err
	}
	// An approval that arrives after the caller gave up approves nothing.
	return tree, ctx.Err()
}

// candidateTree writes the tree of the commit candidate from a temporary copy
// of the index. Without a candidate the branch itself is what gets published.
func candidateTree(ctx context.Context, git GitRunner, dir string, report guardReport) (string, error) {
	if len(report.Working) == 0 {
		return treeOf(ctx, git, dir, "HEAD")
	}
	index, err := newCandidateIndex(ctx, git, dir)
	if err != nil {
		return "", err
	}
	defer index.remove()
	if err := index.stage(ctx, git, dir, report.Stage); err != nil {
		return "", err
	}
	return writeTree(ctx, git, dir, index.env())
}

// writeTree writes the tree of the index env selects and returns its id.
func writeTree(ctx context.Context, git GitRunner, dir string, env []string) (string, error) {
	res, err := gitWithEnv(ctx, git, dir, env, "write-tree")
	if err != nil {
		return "", fmt.Errorf("worktree: write the tree of the candidate: %w", err)
	}
	return nonEmptyID(res.Stdout, "git write-tree reported no tree")
}

// treeOf reports the tree of a commit.
func treeOf(ctx context.Context, git GitRunner, dir, commit string) (string, error) {
	res, err := git.Run(ctx, dir, "rev-parse", "--verify", commit+"^{tree}")
	if err != nil {
		return "", fmt.Errorf("worktree: read the tree of %s: %w", commit, err)
	}
	return nonEmptyID(res.Stdout, "git reported no tree for "+commit)
}

func nonEmptyID(output, missing string) (string, error) {
	if id := strings.TrimSpace(output); id != "" {
		return id, nil
	}
	return "", errors.New("worktree: " + missing)
}

// requireTree refuses content other than the approved one. An empty approved
// tree means nobody asked for an approval.
func requireTree(actual, approved string) error {
	if approved == "" || actual == approved {
		return nil
	}
	return fmt.Errorf("worktree: the content changed after it was approved (tree %s, approved %s); nothing was pushed, publish again to have the new content checked",
		shortSHA(actual), shortSHA(approved))
}

// requirePushedCommit refuses to push a branch that no longer points at the
// approved commit.
func requirePushedCommit(ctx context.Context, git GitRunner, dir, branch, commit, approved string) error {
	if approved == "" {
		return nil
	}
	res, err := git.Run(ctx, dir, "rev-parse", "--verify", "refs/heads/"+branch)
	if err != nil {
		return fmt.Errorf("worktree: read branch %s before the push: %w", branch, err)
	}
	if tip := strings.TrimSpace(res.Stdout); tip != commit {
		return fmt.Errorf("worktree: branch %s moved to %s after %s was approved; nothing was pushed", branch, shortSHA(tip), shortSHA(commit))
	}
	tree, err := treeOf(ctx, git, dir, commit)
	if err != nil {
		return err
	}
	return requireTree(tree, approved)
}

// diffArgs renders a change the way it is reviewed: in full, with no renames
// folded and no external program of the repository configuration.
var diffArgs = []string{"--literal-pathspecs", "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames"}

// candidateDiff renders the change from baseCommit to tree. A text file that a
// .gitattributes line declares binary is shown anyway, so a change can not hide
// itself from the one who approves it; a file that really is binary is listed.
func candidateDiff(ctx context.Context, git GitRunner, dir, baseCommit, tree string) (string, []string, error) {
	from := baseCommit
	if from == "" {
		res, err := git.Run(ctx, dir, "hash-object", "-t", "tree", "/dev/null")
		if err != nil {
			return "", nil, fmt.Errorf("worktree: name the empty tree: %w", err)
		}
		from = strings.TrimSpace(res.Stdout)
	}
	run := func(args ...string) (string, error) {
		res, err := git.Run(ctx, dir, append(append([]string(nil), diffArgs...), args...)...)
		if err != nil {
			return "", fmt.Errorf("worktree: read the change of the candidate: %w", err)
		}
		return res.Stdout, nil
	}
	stat, err := run("--numstat", "-z", from, tree)
	if err != nil {
		return "", nil, err
	}
	var disguised, unshown []string
	for _, record := range parseZList(stat) {
		path, binary := strings.CutPrefix(record, "-\t-\t")
		if !binary {
			continue
		}
		if looksLikeText(filepath.Join(dir, filepath.FromSlash(path))) {
			disguised = append(disguised, path)
		} else {
			unshown = append(unshown, path)
		}
	}
	diff, err := run(from, tree)
	if err != nil || len(disguised) == 0 {
		return diff, unshown, err
	}
	shown, err := run(append([]string{"--text", from, tree, "--"}, disguised...)...)
	return diff + shown, unshown, err
}

// looksLikeText reports whether a file on disk starts like a text file.
func looksLikeText(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	head := make([]byte, 8000)
	n, _ := file.Read(head)
	return !strings.Contains(string(head[:n]), "\x00")
}
