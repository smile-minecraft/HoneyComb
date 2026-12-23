package worktree

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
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
	CandidateChange
}

// CandidateChange is what a reader of a candidate can and can not see.
type CandidateChange struct {
	// Diff is the whole change from the base commit, with every mode change and
	// link target.
	Diff string
	// Unreadable lists the files that bring in content the diff does not show.
	Unreadable []UnreadableFile
	// Removed lists the deleted paths whose old content the diff does not show.
	Removed []string
}

// UnreadableFile is a changed path with the reason why its content is not in
// the diff.
type UnreadableFile struct {
	Path   string
	Reason string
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
	candidate, err := describeCandidate(ctx, git, probe, req, report)
	if err != nil {
		return "", err
	}
	if err := req.Approve(ctx, *candidate); err != nil {
		return "", err
	}
	// An approval that arrives after the caller gave up approves nothing.
	return candidate.Tree, ctx.Err()
}

// describeCandidate builds what req.Approve gets to see.
func describeCandidate(ctx context.Context, git GitRunner, probe *repoProbe, req PublishRequest, report guardReport) (*PublishCandidate, error) {
	baseCommit, _, err := probe.baseTree(req.BaseBranch)
	if err != nil {
		return nil, err
	}
	tree, err := candidateTree(ctx, git, probe.dir, report)
	if err != nil {
		return nil, err
	}
	change, err := candidateDiff(ctx, git, probe.dir, baseCommit, tree)
	if err != nil {
		return nil, err
	}
	return &PublishCandidate{
		Tree:            tree,
		BaseBranch:      req.BaseBranch,
		BaseCommit:      baseCommit,
		Files:           describeChanges(probe.dir, report.Changes),
		Allowed:         report.Allowed,
		CandidateChange: change,
	}, nil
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
// folded, no external program and no submodule left out by a configuration the
// repository or the change itself brings along.
var diffArgs = []string{
	"--literal-pathspecs", "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames",
	"--submodule=short", "--ignore-submodules=none",
}

// deletedMode is the mode git reports for a path that is gone.
const deletedMode = "000000"

// lfsPointer matches the change of a file that Git LFS stores elsewhere.
var lfsPointer = regexp.MustCompile(`(?m)^[ +]version https://git-lfs\.github\.com/spec/[^\n]*\n(?:[^\n]*\n)*?\+oid sha256:`)

// candidateDiff renders the change from baseCommit to tree and names every path
// whose content the text does not carry. Only the content decides about that: a
// .gitattributes line can neither hide a text file nor pass a binary one off as
// text.
func candidateDiff(ctx context.Context, git GitRunner, dir, baseCommit, tree string) (CandidateChange, error) {
	var change CandidateChange
	from := baseCommit
	if from == "" {
		res, err := git.Run(ctx, dir, "hash-object", "-t", "tree", "/dev/null")
		if err != nil {
			return change, fmt.Errorf("worktree: name the empty tree: %w", err)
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
	raw, err := run("--raw", "-z", from, tree)
	if err != nil {
		return change, err
	}
	stat, err := run("--numstat", "-z", from, tree)
	if err != nil {
		return change, err
	}
	binary := map[string]bool{}
	for _, record := range parseZList(stat) {
		if path, ok := strings.CutPrefix(record, "-\t-\t"); ok {
			binary[path] = true
		}
	}
	if change.Diff, err = run(from, tree); err != nil {
		return change, err
	}
	// The files are only looked at one by one when something is off.
	clean := readableText(change.Diff) && !lfsPointer.MatchString(change.Diff)
	records := parseZList(raw)
	for i := 0; i+1 < len(records); i += 2 {
		modes, path := strings.Fields(strings.TrimPrefix(records[i], ":")), records[i+1]
		if len(modes) < 2 {
			return change, fmt.Errorf("worktree: git described the change of %q as %q", path, records[i])
		}
		reason := ""
		switch {
		case modes[1] == gitlinkMode || modes[0] == gitlinkMode && modes[1] == deletedMode:
			reason = "a submodule, of which only the commit id shows"
		case binary[path]:
			patch, err := run("--text", from, tree, "--", path)
			if err != nil {
				return change, err
			}
			if reason = unreadableReason(patch); reason == "" {
				change.Diff += patch
			}
		case !clean:
			patch, err := run(from, tree, "--", path)
			if err != nil {
				return change, err
			}
			reason = unreadableReason(patch)
		}
		switch {
		case reason == "":
		case modes[1] == deletedMode:
			change.Removed = append(change.Removed, path)
		default:
			change.Unreadable = append(change.Unreadable, UnreadableFile{Path: path, Reason: reason})
		}
	}
	return change, nil
}

// readableText reports whether a text reaches a reader as it is.
func readableText(text string) bool {
	return utf8.ValidString(text) && !strings.Contains(text, "\x00")
}

// unreadableReason says why the patch of one file does not show its content.
func unreadableReason(patch string) string {
	switch {
	case strings.Contains(patch, "\x00"):
		return "binary"
	case !utf8.ValidString(patch):
		return "binary or text that is not UTF-8"
	case lfsPointer.MatchString(patch):
		return "stored in Git LFS, of which only the checksum shows"
	}
	return ""
}
