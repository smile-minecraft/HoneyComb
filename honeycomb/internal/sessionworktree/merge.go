package sessionworktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Reasons the branch of a copy is not merged. Whichever it is, the project
// folder and the copy are as they were before the call.
var (
	// ErrProjectChanged reports a project folder with changes no commit holds.
	ErrProjectChanged = errors.New("the project folder has uncommitted changes, so nothing was merged; commit or put them aside first")
	// ErrCopyChanged reports a copy with work no commit holds.
	ErrCopyChanged = errors.New("the working copy has uncommitted or untracked files, so nothing was merged; commit them in the working copy first")
	// ErrNoTarget reports a project folder that is on no branch.
	ErrNoTarget = errors.New("the project folder is not on a branch, so there is nothing to merge into; check out the branch first")
	// ErrDetachedCopy reports a copy that is on no branch.
	ErrDetachedCopy = errors.New("the working copy is not on a branch, so there is nothing to merge; check out its branch first")
)

// ConflictError reports a merge that was taken back because both sides changed
// the same lines.
type ConflictError struct {
	// Branch is the branch of the copy and Target the branch it did not merge into.
	Branch, Target string
	// Files are the files both sides changed.
	Files []string
}

// Error names the files the merge stopped at.
func (e *ConflictError) Error() string {
	where := ""
	if files := nameList(e.Files); files != "" {
		where = " in " + files
	}
	return fmt.Sprintf("%s and %s conflict%s, so the merge was taken back and nothing changed; merge %s into the working copy, resolve it there and try again",
		e.Branch, e.Target, where, e.Target)
}

// Target is the branch of a project that the copies of its sessions merge into:
// the one the project folder is on.
type Target struct {
	// Root is the root of the repository of the project folder.
	Root string
	// Branch is the short name of the branch and Commit what it points at.
	Branch string
	Commit string
}

// Standing is where the branch of a copy stands next to the target.
type Standing struct {
	// Branch is the branch the copy is on now, empty for a detached one.
	Branch string
	// Ahead counts the commits of the copy the target does not hold, and Behind
	// the commits of the target the copy does not hold.
	Ahead, Behind int
}

// Merged says what MergeCopy did.
type Merged struct {
	// Branch was merged into Target.
	Branch, Target string
	// Commit is what Target points at now.
	Commit string
	// Commits is how many commits of the copy Target gained. Zero means the
	// target held all of them before, and nothing changed.
	Commits int
}

// ManagedBranch reports whether a branch is one that Create names. Only such a
// branch is ever dropped with a copy nobody keeps a record of.
func ManagedBranch(name string) bool {
	rest, ok := strings.CutPrefix(name, branchPrefix)
	return ok && rest != ""
}

// FindTarget reports the branch the copies of a project merge into. It only
// reads.
func FindTarget(ctx context.Context, git Git, project string) (Target, error) {
	support := InspectProject(ctx, git, project)
	if !support.OK {
		return Target{}, errors.New(support.Reason)
	}
	branch, err := currentBranch(ctx, git, support.Root)
	if err != nil {
		return Target{}, err
	}
	if branch == "" {
		return Target{}, ErrNoTarget
	}
	commit, err := Head(ctx, git, support.Root)
	if err != nil {
		return Target{}, err
	}
	return Target{Root: support.Root, Branch: branch, Commit: commit}, nil
}

// CompareCopy reports where a copy stands next to the target. It only reads.
func CompareCopy(ctx context.Context, git Git, copy Copy, target Target) (Standing, error) {
	branch, err := currentBranch(ctx, git, copy.Root)
	if err != nil {
		return Standing{}, err
	}
	counts, err := git.run(ctx, copy.Root, "rev-list", "--left-right", "--count", target.Commit+"...HEAD")
	if err != nil {
		return Standing{}, err
	}
	sides := strings.Fields(counts)
	if len(sides) != 2 {
		return Standing{}, fmt.Errorf("git counted the commits of the working copy as %q", counts)
	}
	behind, behindErr := strconv.Atoi(sides[0])
	ahead, aheadErr := strconv.Atoi(sides[1])
	if err := errors.Join(behindErr, aheadErr); err != nil {
		return Standing{}, err
	}
	return Standing{Branch: branch, Ahead: ahead, Behind: behind}, nil
}

// FindCopy describes the copy in folder when it is a worktree of the repository
// of target, for a copy whose session is gone. ok is false for anything else.
// The branch is only named when it is one Create makes.
func FindCopy(ctx context.Context, git Git, folder string, target Target) (found Copy, ok bool) {
	registered, err := registrationOf(folder, folder)
	if err != nil {
		return Copy{}, false
	}
	common, err := git.run(ctx, target.Root, "rev-parse", "--git-common-dir")
	if err != nil || !SamePath(pathFrom(target.Root, common), registered.common) {
		return Copy{}, false
	}
	found = Copy{Path: folder, Root: folder}
	if branch, err := currentBranch(ctx, git, folder); err == nil && ManagedBranch(branch) {
		found.Branch = branch
	}
	if base, err := git.run(ctx, folder, "merge-base", target.Commit, "HEAD"); err == nil {
		found.BaseCommit = firstLine(base)
	} else {
		// Without a shared commit every commit of the copy is its own, which
		// Assess counts from the base: the empty tree has no commits before it.
		if root, err := git.run(ctx, folder, "rev-list", "--max-parents=0", "HEAD"); err == nil {
			found.BaseCommit = firstLine(root)
		}
	}
	return found, true
}

// mergeMu lets one merge run at a time, so taking back one never takes back
// another.
var mergeMu sync.Mutex

// MergeCopy merges the branch a copy is on into the branch the project folder is
// on. expected is the target the user agreed to; another branch in the project
// folder by now is refused. Anything that could cost work is refused before the
// merge starts, and a merge that stops is taken back, so the call either merges
// or changes nothing. The copy and its branch stay.
func MergeCopy(ctx context.Context, git Git, project string, copy Copy, expected string) (Merged, error) {
	mergeMu.Lock()
	defer mergeMu.Unlock()
	target, err := FindTarget(ctx, git, project)
	if err != nil {
		return Merged{}, err
	}
	if expected != "" && expected != target.Branch {
		return Merged{}, fmt.Errorf("the project folder is on %s now, not on %s, so nothing was merged", target.Branch, expected)
	}
	branch, commit, err := mergeableCopy(ctx, git, copy)
	if err != nil {
		return Merged{}, err
	}
	if branch == target.Branch {
		return Merged{}, fmt.Errorf("the working copy and the project folder are both on %s, so there is nothing to merge", branch)
	}
	merged := Merged{Branch: branch, Target: target.Branch, Commit: target.Commit}
	count, err := git.run(ctx, target.Root, "rev-list", "--count", target.Commit+".."+commit)
	if err != nil {
		return Merged{}, err
	}
	if merged.Commits, err = strconv.Atoi(count); err != nil {
		return Merged{}, fmt.Errorf("git counted the commits of %s as %q", branch, count)
	}
	if merged.Commits == 0 {
		return merged, nil
	}
	if err := checkStart(ctx, git, copy, target, commit); err != nil {
		return Merged{}, err
	}
	if err := checkProjectReady(ctx, git, target, commit); err != nil {
		return Merged{}, err
	}
	if err := ctx.Err(); err != nil {
		return Merged{}, fmt.Errorf("the merge was cancelled: %w", err)
	}
	// A merge that started is finished or taken back: a caller that hangs up
	// does not leave the project folder half merged.
	ctx = context.WithoutCancel(ctx)
	message := fmt.Sprintf("Merge branch '%s' into %s", branch, target.Branch)
	if _, err := git.runFor(ctx, git.addTimeout(), target.Root, "-c", "merge.autoStash=false",
		"merge", "--no-ff", "--commit", "--no-squash", "--no-edit", "-m", message, commit); err != nil {
		return Merged{}, takeBackMerge(ctx, git, target, branch, err)
	}
	if merged.Commit, err = Head(ctx, git, target.Root); err != nil {
		return Merged{}, err
	}
	return merged, nil
}

// mergeableCopy is the branch and the commit of a copy that holds all its work
// in commits of one branch.
func mergeableCopy(ctx context.Context, git Git, copy Copy) (branch, commit string, err error) {
	changed, err := hasChanges(ctx, git, copy.Root)
	if err != nil {
		return "", "", err
	}
	if changed {
		return "", "", ErrCopyChanged
	}
	if err := checkNothingUnderWay(ctx, git, copy.Root, "the working copy"); err != nil {
		return "", "", err
	}
	if branch, err = currentBranch(ctx, git, copy.Root); err != nil {
		return "", "", err
	}
	if branch == "" {
		return "", "", ErrDetachedCopy
	}
	if commit, err = Head(ctx, git, copy.Root); err != nil {
		return "", "", err
	}
	// An agent may have moved on to another branch. What it left on the one the
	// copy was made with would be missing from the merge without a word.
	if copy.Branch != "" && copy.Branch != branch {
		if made, err := git.run(ctx, copy.Root, "rev-parse", "--verify", "--quiet", "--end-of-options", "refs/heads/"+copy.Branch+"^{commit}"); err == nil {
			held, err := isAncestor(ctx, git, copy.Root, firstLine(made), commit)
			if err != nil {
				return "", "", err
			}
			if !held {
				return "", "", fmt.Errorf("the working copy is on %s, but %s holds commits that %s does not, so nothing was merged", branch, copy.Branch, branch)
			}
		}
	}
	return branch, commit, nil
}

// checkStart refuses a target that does not hold the commit the copy was made
// from: the merge would bring along the commits of the branch the copy started
// on, which nobody asked for.
func checkStart(ctx context.Context, git Git, copy Copy, target Target, commit string) error {
	base := strings.TrimSpace(copy.BaseCommit)
	if base == "" {
		return nil
	}
	inCopy, err := isAncestor(ctx, git, target.Root, base, commit)
	if err != nil || !inCopy {
		// A copy that was rebased no longer starts there.
		return err
	}
	inTarget, err := isAncestor(ctx, git, target.Root, base, target.Commit)
	if err != nil || inTarget {
		return err
	}
	return fmt.Errorf("the working copy started from commit %s, which %s does not hold, so nothing was merged; check out the branch the working copy started from",
		shortCommit(base), target.Branch)
}

// checkProjectReady refuses a project folder a merge could take work from, or
// whose own merge a failed one would take back.
func checkProjectReady(ctx context.Context, git Git, target Target, commit string) error {
	if err := checkNothingUnderWay(ctx, git, target.Root, "the project folder"); err != nil {
		return err
	}
	changed, err := git.run(ctx, target.Root, "status", "--porcelain=v1", "-z", "--untracked-files=no")
	if err != nil {
		return err
	}
	if changed != "" {
		return ErrProjectChanged
	}
	return checkNothingCovered(ctx, git, target, commit)
}

// checkNothingUnderWay refuses a folder in the middle of a merge, a cherry-pick
// or a revert.
func checkNothingUnderWay(ctx context.Context, git Git, folder, name string) error {
	for _, ref := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD"} {
		if _, err := git.run(ctx, folder, "rev-parse", "--verify", "--quiet", ref); err == nil {
			return fmt.Errorf("%s is in the middle of a merge, a cherry-pick or a revert, so nothing was merged; finish it first", name)
		}
	}
	return ctx.Err()
}

// checkNothingCovered refuses a merge that would write over a file of the
// project folder git does not follow. git itself only minds the untracked ones:
// it replaces an ignored file, a .env for one, without a word.
func checkNothingCovered(ctx context.Context, git Git, target Target, commit string) error {
	added, err := git.run(ctx, target.Root, "diff", "--no-renames", "--name-only", "--diff-filter=A", "-z", target.Commit, commit, "--")
	if err != nil {
		return err
	}
	if added == "" {
		return nil
	}
	listed, err := git.run(ctx, target.Root, "ls-files", "-z")
	if err != nil {
		return err
	}
	followed := map[string]bool{}
	for _, name := range strings.Split(listed, "\x00") {
		followed[name] = true
	}
	var covered []string
	for _, name := range strings.Split(added, "\x00") {
		if name == "" {
			continue
		}
		if at := fileInTheWay(target.Root, name, followed); at != "" {
			covered = append(covered, at)
		}
	}
	if len(covered) > 0 {
		return fmt.Errorf("the merge would write over files of the project folder that no commit holds (%s), so nothing was merged; move them away first", nameList(covered))
	}
	return nil
}

// fileInTheWay names what lies where name is going to be written, or above it,
// that git does not follow.
func fileInTheWay(root, name string, followed map[string]bool) string {
	steps := strings.Split(name, "/")
	for i := range steps {
		at := strings.Join(steps[:i+1], "/")
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(at)))
		if err != nil {
			return ""
		}
		if info.IsDir() && i < len(steps)-1 {
			continue
		}
		if followed[at] {
			return ""
		}
		return at
	}
	return ""
}

// takeBackMerge returns the project folder to where it was before a merge that
// stopped, and says why it stopped.
func takeBackMerge(ctx context.Context, git Git, target Target, branch string, cause error) error {
	conflict := &ConflictError{Branch: branch, Target: target.Branch}
	if names, err := git.run(ctx, target.Root, "diff", "--name-only", "--diff-filter=U", "-z"); err == nil {
		for _, name := range strings.Split(names, "\x00") {
			if name != "" {
				conflict.Files = append(conflict.Files, name)
			}
		}
	}
	if _, err := git.run(ctx, target.Root, "rev-parse", "--verify", "--quiet", "MERGE_HEAD"); err == nil {
		if _, err := git.runFor(ctx, git.addTimeout(), target.Root, "merge", "--abort"); err != nil {
			return fmt.Errorf("the merge of %s into %s stopped and could not be taken back; run git merge --abort in %s: %w", branch, target.Branch, target.Root, errors.Join(cause, err))
		}
	}
	head, headErr := Head(ctx, git, target.Root)
	changed, statusErr := git.run(ctx, target.Root, "status", "--porcelain=v1", "-z", "--untracked-files=no")
	if err := errors.Join(headErr, statusErr); err != nil {
		return fmt.Errorf("the merge of %s into %s stopped, and the project folder %s could not be looked at afterwards: %w", branch, target.Branch, target.Root, errors.Join(cause, err))
	}
	if head != target.Commit || changed != "" {
		return fmt.Errorf("the merge of %s into %s stopped and left changes in %s; look at it before going on: %w", branch, target.Branch, target.Root, cause)
	}
	if len(conflict.Files) > 0 {
		return conflict
	}
	return fmt.Errorf("the merge of %s into %s failed and nothing changed: %w", branch, target.Branch, cause)
}

// currentBranch is the branch a folder is on, empty for a detached HEAD.
func currentBranch(ctx context.Context, git Git, folder string) (string, error) {
	ref, err := git.run(ctx, folder, "rev-parse", "--symbolic-full-name", "HEAD")
	if err != nil {
		return "", err
	}
	branch, ok := strings.CutPrefix(firstLine(ref), "refs/heads/")
	if !ok {
		return "", nil
	}
	return branch, nil
}

// isAncestor reports whether the history of commit holds earlier.
func isAncestor(ctx context.Context, git Git, dir, earlier, commit string) (bool, error) {
	missing, err := git.run(ctx, dir, "rev-list", "--count", commit+".."+earlier)
	if err != nil {
		return false, err
	}
	return missing == "0", nil
}
