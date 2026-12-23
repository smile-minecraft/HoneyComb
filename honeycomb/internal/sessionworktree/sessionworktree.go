package sessionworktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"time"
)

// Reasons a project folder cannot give a session a working copy. Each one is a
// sentence a shell shows as it is.
var (
	// ErrNoGit reports a computer where git cannot be run.
	ErrNoGit = errors.New("git is not installed on this computer, so a working copy cannot be made")
	// ErrNotRepository reports a folder that is not a git repository.
	ErrNotRepository = errors.New("the project folder is not a git repository, so there is nothing to copy")
	// ErrBareRepository reports a repository without working files.
	ErrBareRepository = errors.New("the project folder is a bare repository, which has no working files to copy")
	// ErrNoCommits reports a repository with an empty history.
	ErrNoCommits = errors.New("the project has no commits yet, so a working copy has nothing to start from")
	// ErrMissingProject reports a project folder that is gone.
	ErrMissingProject = errors.New("the project folder is no longer there, so there is nothing to copy")
)

// Values of one copy the caller may set.
const (
	// maxSlugLength bounds the title part of a branch name, so no branch name
	// becomes a file name a file system refuses.
	maxSlugLength = 40
	// maxShortIDLength bounds the session part of a branch name.
	maxShortIDLength = 16
	// maxBranchTries is how many numbered names one title gets before the copy
	// gives up instead of picking a name nobody can read.
	maxBranchTries = 32
	// branchPrefix is what every branch of a working copy starts with.
	branchPrefix = "honeycomb/"
)

// Support says whether a project folder can give a session a working copy.
type Support struct {
	// OK reports that a copy can be made.
	OK bool
	// Reason is one sentence for the user: why not, when OK is false.
	Reason string
	// Root is the root of the repository the project folder belongs to.
	Root string
	// Relative is the project folder inside Root, so a copy of a project that
	// lives in a subdirectory starts in the matching subdirectory. "." when the
	// project folder is the root itself.
	Relative string
}

// InspectProject says whether a project folder can give a session a working
// copy. It only reads: no file, no index and no branch of the project changes.
func InspectProject(ctx context.Context, git Git, folder string) Support {
	folder = strings.TrimSpace(folder)
	if folder == "" {
		return Support{Reason: ErrMissingProject.Error()}
	}
	info, err := os.Stat(folder)
	if err != nil || !info.IsDir() {
		return Support{Reason: ErrMissingProject.Error()}
	}
	// git has to be there before anything can be asked of the folder, and a
	// computer without it says so instead of calling the folder no repository.
	if _, err := git.execPath(); err != nil {
		return Support{Reason: ErrNoGit.Error()}
	}
	bare, err := git.run(ctx, folder, "rev-parse", "--is-bare-repository")
	if err != nil {
		return Support{Reason: ErrNotRepository.Error()}
	}
	if strings.TrimSpace(bare) == "true" {
		return Support{Reason: ErrBareRepository.Error()}
	}
	root, err := git.run(ctx, folder, "rev-parse", "--show-toplevel")
	if err != nil || strings.TrimSpace(root) == "" {
		return Support{Reason: ErrNotRepository.Error()}
	}
	// A repository without a commit has no tree to check out, so a copy of it
	// would be an empty folder the agent cannot work in.
	if _, err := git.run(ctx, folder, "rev-parse", "--verify", "--end-of-options", "HEAD^{commit}"); err != nil {
		return Support{Reason: ErrNoCommits.Error()}
	}
	root = ResolvePath(filepath.FromSlash(strings.TrimSpace(root)))
	folder = ResolvePath(folder)
	relative := "."
	if rel, err := filepath.Rel(root, folder); err == nil && rel != "" {
		relative = rel
	}
	return Support{OK: true, Root: root, Relative: relative}
}

// Request is the working copy one session asks for.
type Request struct {
	// Project is the registered folder of the project.
	Project string
	// Folder is where the copy is made. It must not exist yet.
	Folder string
	// Title and SessionID name the branch of the copy.
	Title     string
	SessionID string
	// BaseRef is the commit the copy starts from, by branch, tag or hash. Empty
	// starts from HEAD.
	BaseRef string
}

// Copy is one working copy of a session.
type Copy struct {
	// Path is the folder the agent of the session works in: the copy itself, or
	// the project folder inside the copy.
	Path string `json:"path"`
	// Root is the root of the repository the copy is.
	Root string `json:"root"`
	// Branch is the branch checked out in the copy.
	Branch string `json:"branch,omitempty"`
	// BaseCommit is the commit the copy started from.
	BaseCommit string `json:"baseCommit,omitempty"`
	// Notice is one sentence about how the copy was made, when there is
	// something the user should know about it.
	Notice string `json:"notice,omitempty"`
}

// Create makes the working copy of a session: a worktree of the project on a
// new branch of its own, starting from BaseRef or from HEAD. The uncommitted
// changes of the project folder stay in the project folder. A failure leaves
// neither a folder nor a branch behind.
func Create(ctx context.Context, git Git, request Request) (Copy, error) {
	support := InspectProject(ctx, git, request.Project)
	if !support.OK {
		return Copy{}, errors.New(support.Reason)
	}
	folder := filepath.Clean(strings.TrimSpace(request.Folder))
	if folder == "" || folder == "." || folder == string(filepath.Separator) {
		return Copy{}, errors.New("the working copy needs a folder of its own")
	}
	if _, err := os.Lstat(folder); err == nil {
		return Copy{}, fmt.Errorf("the folder %s is already there, so it was left alone", folder)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Copy{}, fmt.Errorf("look at %s: %w", folder, err)
	}
	base := strings.TrimSpace(request.BaseRef)
	if base == "" {
		base = "HEAD"
	}
	// --end-of-options keeps a base that looks like a flag a base, and the
	// ^{commit} suffix insists on a commit instead of a tree or a blob.
	commit, err := git.run(ctx, request.Project, "rev-parse", "--verify", "--end-of-options", base+"^{commit}")
	if err != nil {
		if gaveUp := ctx.Err(); gaveUp != nil {
			return Copy{}, fmt.Errorf("making the working copy was cancelled: %w", gaveUp)
		}
		return Copy{}, fmt.Errorf("the project has no commit %q to start a working copy from", base)
	}
	commit = firstLine(commit)
	notice := ""
	if changed, err := hasChanges(ctx, git, request.Project); err != nil {
		return Copy{}, err
	} else if changed {
		notice = "The project folder has uncommitted changes. The copy starts from commit " + shortCommit(commit) +
			" without them, and the project folder keeps them."
	}
	if err := os.MkdirAll(filepath.Dir(folder), 0o750); err != nil {
		return Copy{}, fmt.Errorf("create the folder for working copies: %w", err)
	}
	branch, err := branchFor(ctx, git, request.Project, request.Title, request.SessionID)
	if err != nil {
		if gaveUp := ctx.Err(); gaveUp != nil {
			return Copy{}, fmt.Errorf("making the working copy was cancelled: %w", gaveUp)
		}
		return Copy{}, err
	}
	// Only what this call makes may be taken back below: the folder was checked
	// to be absent above and branchFor hands out a name no branch has, so both
	// belong to this call and to nothing older.
	//
	// --no-track: the branch belongs to this copy, not to the branch it starts
	// from. --end-of-options: the folder and the commit are data, not flags.
	// The budget is the one of a checkout, not of a look at a folder.
	if _, err := git.runFor(ctx, git.addTimeout(), request.Project, "worktree", "add", "--no-track", "-b", branch, "--end-of-options", folder, commit); err != nil {
		return Copy{}, failCreate(ctx, git, request.Project, folder, branch, fmt.Errorf("make the working copy: %w", err))
	}
	made := Copy{Path: folder, Root: folder, Branch: branch, BaseCommit: commit, Notice: notice}
	if support.Relative != "" && support.Relative != "." {
		made.Path = filepath.Join(folder, support.Relative)
		// A project folder git does not follow yet - an empty one, for one - has
		// no folder in the copy, so the copy gets one for it.
		if err := os.MkdirAll(made.Path, 0o750); err != nil {
			return Copy{}, failCreate(ctx, git, request.Project, folder, branch,
				fmt.Errorf("create the project folder inside the working copy: %w", err))
		}
	}
	return made, nil
}

// cleanupTimeout bounds taking back what a failed Create made. The caller that
// asked for the copy may be gone - a client that hung up cancels its call - so
// the work of taking it back runs on a context of its own.
const cleanupTimeout = 30 * time.Second

// failCreate takes back what a failed Create made and reports what, if
// anything, it could not take back, so the caller learns what is left in the
// project folder instead of finding it later.
func failCreate(ctx context.Context, git Git, project, folder, branch string, cause error) error {
	if left := takeBack(ctx, git, project, folder, branch); left != "" {
		return fmt.Errorf("%w; the copy was taken back except for %s", cause, left)
	}
	return cause
}

// takeBack removes what a copy that failed left: the registration of the
// worktree, the folder and the branch. Only what this call made is touched,
// because the caller checked the folder and the branch to be absent before it
// asked for the copy. It reports what it could not remove as one sentence, or
// an empty string when nothing was left.
//
// A git that was ended in the middle of `worktree add` leaves its registration
// locked, and git refuses to remove a locked worktree, so the unlock comes
// first. The folder an unfinished add wrote has to go as well: it is a folder
// inside the data directory that no session knows, and a later add of the same
// session would refuse it.
func takeBack(ctx context.Context, git Git, project, folder, branch string) string {
	cleaning, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	var left []string
	// The unlock of a worktree that is not locked, or not a worktree at all,
	// fails without changing anything, so its answer says nothing worth an
	// error of its own.
	_, _ = git.runFor(cleaning, cleanupTimeout, project, "worktree", "unlock", "--", folder)
	_, _ = git.runFor(cleaning, cleanupTimeout, project, "worktree", "remove", "--force", "--", folder)
	if _, err := os.Lstat(folder); err == nil {
		// The folder is the one this call named inside the data directory and it
		// was absent before: os.RemoveAll removes a link without following it,
		// so nothing outside that folder can be reached through it.
		if err := removeFolder(cleaning, folder); err != nil {
			left = append(left, "the folder "+folder)
		}
	}
	if branch != "" {
		_, _ = git.runFor(cleaning, cleanupTimeout, project, "update-ref", "-d", "refs/heads/"+branch)
		if _, err := git.runFor(cleaning, cleanupTimeout, project, "rev-parse", "--verify", "--end-of-options", "refs/heads/"+branch); err == nil {
			left = append(left, "the branch "+branch)
		}
	}
	// A registration of a folder that is gone is dropped by a prune, which is
	// what tells a copy that failed from one a later call would trip over.
	if listed, err := git.runFor(cleaning, cleanupTimeout, project, "worktree", "list", "--porcelain"); err == nil && listsWorktree(listed, folder) {
		_, _ = git.runFor(cleaning, cleanupTimeout, project, "worktree", "prune")
		if after, err := git.runFor(cleaning, cleanupTimeout, project, "worktree", "list", "--porcelain"); err != nil || listsWorktree(after, folder) {
			left = append(left, "the registration of "+folder+" in the project")
		}
	}
	return englishList(left)
}

// removeFolder removes a folder whose last writers were just ended. Windows
// gives up the files of a process a moment after the process, so a folder that
// is still held is tried again for a few seconds.
func removeFolder(ctx context.Context, folder string) error {
	const tries, pause = 20, 250 * time.Millisecond
	for try := 1; ; try++ {
		err := os.RemoveAll(folder)
		if err == nil || try == tries {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(pause):
		}
	}
}

// Verdict is what deleting the working copy of a session would lose.
type Verdict struct {
	// Removable reports that the copy holds nothing that deleting it would lose:
	// no uncommitted change, no untracked file, no ignored file and no commit
	// that no remote branch holds.
	Removable bool
	// Gone reports a copy whose folder is already missing.
	Gone bool
	// Dirty reports changes in the copy that no commit holds.
	Dirty bool
	// Untracked reports files the copy added that git does not follow.
	Untracked bool
	// Ignored reports ignored files of the copy - a .env, for one - that no
	// commit holds: deleting the copy takes them with it, so they ask first.
	Ignored bool
	// IgnoredFiles names those files, for the sentence the user reads.
	IgnoredFiles []string
	// IgnoredFolders names the ignored folders of the copy, such as the
	// node_modules or dist a package manager filled. Deleting the copy removes
	// them too, but they are only mentioned in the Reason: asking about every
	// one of them would mean a question on every project with a package
	// manager.
	IgnoredFolders []string
	// Unpushed reports commits of the copy that no remote-tracking branch
	// holds, so no other machine can bring them back.
	Unpushed bool
	// BranchCommit is the commit the branch of the copy pointed at while the
	// copy was judged, empty when the branch is gone or was renamed. It is what
	// a caller hands to Remove, so a branch is only dropped while it still holds
	// the work that was judged safe.
	BranchCommit string
	// Reason is one sentence about the copy, for the user.
	Reason string
}

// Assess reports what deleting a copy would lose, by looking at the copy where
// it lies. Nothing is written, here or in the project folder.
func Assess(ctx context.Context, git Git, copy Copy) (Verdict, error) {
	root := strings.TrimSpace(copy.Root)
	if root == "" {
		return Verdict{}, errors.New("the working copy holds no repository")
	}
	if _, err := os.Lstat(root); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Verdict{Removable: true, Gone: true, Reason: "the working copy is already gone"}, nil
		}
		return Verdict{}, fmt.Errorf("look at the working copy: %w", err)
	}
	// --untracked-files=all and -z: every file the copy added counts, and no
	// name is quoted or escaped in a way a reader has to undo. --ignored brings
	// the files and folders git was told to forget, which deleting the copy
	// would take without a word; =matching keeps an ignored folder as the one
	// entry it is, where the traditional form lists every file inside it.
	status, err := git.run(ctx, root, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignored=matching")
	if err != nil {
		return Verdict{}, err
	}
	verdict := Verdict{}
	var ignoredFiles, ignoredFolders []string
	for _, entry := range strings.Split(status, "\x00") {
		if strings.TrimSpace(entry) == "" {
			continue
		}
		switch {
		case strings.HasPrefix(entry, "??"):
			verdict.Untracked = true
		case strings.HasPrefix(entry, "!!"):
			name := strings.TrimSpace(strings.TrimPrefix(entry, "!!"))
			if name == "" {
				continue
			}
			// git reports an ignored folder as one entry ending in a slash and
			// an ignored file as its name: the two are told apart, so a project
			// with a node_modules folder does not ask a question.
			if strings.HasSuffix(name, "/") {
				ignoredFolders = append(ignoredFolders, name)
			} else {
				ignoredFiles = append(ignoredFiles, name)
			}
		default:
			verdict.Dirty = true
		}
	}
	verdict.IgnoredFiles, verdict.IgnoredFolders = ignoredFiles, ignoredFolders
	verdict.Ignored = len(ignoredFiles) > 0
	if base := strings.TrimSpace(copy.BaseCommit); base != "" {
		if branch := strings.TrimSpace(copy.Branch); branch != "" {
			// An agent may have moved the copy off its branch: the branch then
			// holds commits the copy no longer shows, which removing the copy
			// would lose just as much, so both are looked at.
			if oid, err := git.run(ctx, root, "rev-parse", "--verify", "--end-of-options", "refs/heads/"+branch+"^{commit}"); err == nil {
				verdict.BranchCommit = firstLine(oid)
			}
		}
		heads := []string{"HEAD"}
		if verdict.BranchCommit != "" {
			head, err := git.run(ctx, root, "rev-parse", "HEAD")
			if err != nil {
				return Verdict{}, err
			}
			if firstLine(head) != verdict.BranchCommit {
				heads = append(heads, verdict.BranchCommit)
			}
		}
		for _, head := range heads {
			unpushed, err := hasUnpushedCommits(ctx, git, root, base, head)
			if err != nil {
				return Verdict{}, err
			}
			if unpushed {
				verdict.Unpushed = true
				break
			}
		}
	}
	verdict.Removable = !verdict.Dirty && !verdict.Untracked && !verdict.Ignored && !verdict.Unpushed
	verdict.Reason = assessReason(verdict)
	return verdict, nil
}

// assessReason writes the one sentence a user reads about a copy.
func assessReason(verdict Verdict) string {
	reason := "the working copy has no uncommitted change and no commit that no remote branch holds"
	if !verdict.Removable {
		parts := make([]string, 0, 4)
		if verdict.Dirty {
			parts = append(parts, "uncommitted changes")
		}
		if verdict.Untracked {
			parts = append(parts, "untracked files")
		}
		if verdict.Ignored {
			parts = append(parts, "ignored files ("+nameList(verdict.IgnoredFiles)+")")
		}
		if verdict.Unpushed {
			parts = append(parts, "commits that no remote branch holds")
		}
		reason = "the working copy has " + englishList(parts) + ", which deleting it would lose"
	}
	if folders := nameList(verdict.IgnoredFolders); folders != "" {
		reason += "; the ignored folders " + folders + " go with it"
	}
	return reason
}

// hasUnpushedCommits reports whether head holds a commit after base that no
// remote-tracking branch holds, so deleting it would lose work no other machine
// can bring back.
func hasUnpushedCommits(ctx context.Context, git Git, root, base, head string) (bool, error) {
	count, err := git.run(ctx, root, "rev-list", "--count", base+".."+head)
	if err != nil {
		return false, err
	}
	commits, err := strconv.Atoi(strings.TrimSpace(count))
	if err != nil || commits == 0 {
		return false, nil
	}
	// A commit some remote-tracking branch holds is saved elsewhere, so losing
	// the branch of the copy would not lose the work.
	held, err := git.run(ctx, root, "branch", "--remotes", "--contains", head)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(held) == "", nil
}

// nameList names a few entries of a list the way a sentence does, and counts
// the rest instead of listing all of them.
func nameList(names []string) string {
	const shown = 3
	if len(names) == 0 {
		return ""
	}
	if len(names) <= shown {
		return englishList(names)
	}
	return englishList(names[:shown]) + fmt.Sprintf(" and %d more", len(names)-shown)
}

// BranchRemoval says what may happen to the branch a copy owns when the copy
// goes away. The branch is the only thing of a copy that outlives its folder,
// so it is dropped on terms of its own.
type BranchRemoval struct {
	// Name is the branch of the copy. Empty leaves every branch alone.
	Name string
	// At is the commit the branch has to still point at to be dropped: the one
	// judged safe when the copy was assessed. A branch that moved since then
	// holds work nobody judged, so it is kept.
	At string
	// Whatever drops the branch wherever it points: a copy the user confirmed
	// away, and a copy that never worked.
	Whatever bool
}

// Removed says what removing a copy did.
type Removed struct {
	// Branch is the branch that was dropped with the copy, empty when the
	// branch was kept or was already gone.
	Branch string
	// Notice is one sentence about what the removal left in the project folder,
	// empty when it left nothing worth saying.
	Notice string
}

// Remove deletes a copy with git worktree remove --force and drops the branch
// it owns under the terms the caller names. It refuses a folder git does not
// list as a worktree of the repository, so a folder that is not a copy is never
// deleted, and it never runs git inside the project folder of the user.
func Remove(ctx context.Context, git Git, copy Copy, branch BranchRemoval) (Removed, error) {
	root := filepath.Clean(strings.TrimSpace(copy.Root))
	if root == "" || root == "." || root == string(filepath.Separator) {
		return Removed{}, errors.New("the working copy holds no repository to remove")
	}
	if _, err := os.Lstat(root); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Removed{}, fmt.Errorf("the working copy %s is already gone", root)
		}
		return Removed{}, fmt.Errorf("look at the working copy: %w", err)
	}
	listed, err := git.run(ctx, root, "worktree", "list", "--porcelain")
	if err != nil {
		return Removed{}, err
	}
	if !listsWorktree(listed, root) {
		return Removed{}, fmt.Errorf("%s is not a worktree of its repository, so nothing was deleted", root)
	}
	common, err := git.run(ctx, root, "rev-parse", "--git-common-dir")
	if err != nil {
		return Removed{}, err
	}
	common = strings.TrimSpace(common)
	if common == "" {
		return Removed{}, errors.New("the repository of the working copy does not say where it keeps its data")
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(root, filepath.FromSlash(common))
	}
	// The removal runs from the folder of the copies, named by its data
	// directory as one argument: git then has no working directory inside the
	// folder it deletes, which Windows would refuse, and the project folder is
	// never the folder git runs in.
	outside := filepath.Dir(root)
	gitDir := "--git-dir=" + filepath.Clean(common)
	// A removal that started is finished: half of a copy is neither a worktree
	// git still removes nor a folder anybody can work in, so a caller that hangs
	// up does not stop it, and a large copy gets the time a large copy takes.
	ctx = context.WithoutCancel(ctx)
	if _, err := git.runFor(ctx, git.addTimeout(), outside, gitDir, "worktree", "remove", "--force", "--", root); err != nil {
		return Removed{}, err
	}
	return dropBranch(ctx, git, outside, gitDir, strings.TrimSpace(copy.BaseCommit), branch)
}

// dropBranch drops the branch a copy owned, on the terms the caller named, and
// reports what the copy left in the project folder.
func dropBranch(ctx context.Context, git Git, dir, gitDir, base string, branch BranchRemoval) (Removed, error) {
	name := strings.TrimSpace(branch.Name)
	if name == "" {
		return Removed{}, nil
	}
	ref := "refs/heads/" + name
	removed := Removed{}
	oid, err := git.run(ctx, dir, gitDir, "rev-parse", "--verify", "--end-of-options", ref)
	if err != nil {
		// The branch is gone - an agent renamed or deleted it, or somebody
		// else took it away - so there is nothing left to drop and nothing to
		// complain about: the copy itself is already removed.
		return noticeAboutOthers(ctx, git, dir, gitDir, base, name)
	}
	oid = firstLine(oid)
	kept := ""
	switch {
	case branch.Whatever:
		// The caller confirmed the copy away, so the branch goes with it
		// wherever it points.
		if _, err := git.run(ctx, dir, gitDir, "update-ref", "-d", ref); err != nil {
			return Removed{}, fmt.Errorf("drop the branch %s of the working copy: %w", name, err)
		}
		removed.Branch = name
	case branch.At == "" || oid != branch.At:
		// The branch moved after it was judged, or nobody judged it: what it
		// holds now is not the work that was weighed, so it stays.
		kept = fmt.Sprintf("the branch %s of the working copy points at a commit nobody judged safe, so it was kept", name)
	default:
		// The old value is named, so the delete happens only while the branch
		// still points where it was judged: a commit that landed in between
		// makes git refuse instead of losing it.
		if _, err := git.run(ctx, dir, gitDir, "update-ref", "-d", ref, oid); err != nil {
			kept = fmt.Sprintf("the branch %s of the working copy changed while it was being removed, so it was kept", name)
		} else {
			removed.Branch = name
		}
	}
	others, err := noticeAboutOthers(ctx, git, dir, gitDir, base, name)
	if err != nil {
		return Removed{}, err
	}
	switch {
	case kept != "" && others.Notice != "":
		removed.Notice = kept + "; " + others.Notice
	case kept != "":
		removed.Notice = kept
	default:
		removed.Notice = others.Notice
	}
	return removed, nil
}

// noticeAboutOthers names the branches the repository still holds besides the
// one the copy owned, so the caller can say that work an agent left in another
// branch is still in the project. A branch is named when it holds a commit
// after the base of the copy, which is the mark of work made in a copy.
func noticeAboutOthers(ctx context.Context, git Git, dir, gitDir, base, skip string) (Removed, error) {
	if strings.TrimSpace(base) == "" {
		return Removed{}, nil
	}
	listed, err := git.run(ctx, dir, gitDir, "for-each-ref", "--format=%(refname:short)", "refs/heads")
	if err != nil {
		return Removed{}, err
	}
	var names []string
	for _, line := range strings.Split(listed, "\n") {
		name := strings.TrimSpace(line)
		if name == "" || name == skip {
			continue
		}
		count, err := git.run(ctx, dir, gitDir, "rev-list", "--count", base+".."+name)
		if err != nil {
			// A branch the base cannot reach, or one that is gone in between,
			// says nothing about this copy.
			continue
		}
		if commits, err := strconv.Atoi(strings.TrimSpace(count)); err == nil && commits > 0 {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return Removed{}, nil
	}
	return Removed{Notice: "branches the working copy left in the project: " + nameList(names)}, nil
}

// SamePath reports whether two paths name the same folder, following links, so
// a copy reached through a link compares with the path git prints for it, also
// when the copy itself is gone.
func SamePath(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if equalPath(filepath.Clean(a), filepath.Clean(b)) {
		return true
	}
	return equalPath(ResolvePath(a), ResolvePath(b))
}

// ResolvePath is the path with every link above it followed, so two folders of
// one repository nest and compare the same way. The part of a path that does
// not exist is kept as it is below the folder that does.
func ResolvePath(path string) string {
	clean := filepath.Clean(path)
	missing := ""
	for existing := clean; ; {
		if resolved, err := filepath.EvalSymlinks(existing); err == nil {
			return filepath.Join(resolved, missing)
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return clean
		}
		missing = filepath.Join(filepath.Base(existing), missing)
		existing = parent
	}
}

// equalPath compares two paths the way the platform does.
func equalPath(a, b string) bool {
	if goruntime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// listsWorktree reports whether git worktree list, in its porcelain shape,
// names root as one of its worktrees.
func listsWorktree(listed, root string) bool {
	for _, line := range strings.Split(listed, "\n") {
		path, ok := strings.CutPrefix(strings.TrimSpace(line), "worktree ")
		if !ok {
			continue
		}
		if SamePath(filepath.FromSlash(path), root) {
			return true
		}
	}
	return false
}

// hasChanges reports whether a repository folder holds work no commit has:
// changes it tracks, changes it stages, or files it does not follow yet.
func hasChanges(ctx context.Context, git Git, dir string) (bool, error) {
	out, err := git.run(ctx, dir, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(strings.ReplaceAll(out, "\x00", "")) != "", nil
}

// branchFor names the branch of a copy: the readable part of the title, then
// the short id of the session. A taken name gets a number, so two sessions with
// one title never fight over a branch.
func branchFor(ctx context.Context, git Git, project, title, sessionID string) (string, error) {
	base := branchPrefix + slug(title) + "-" + shortID(sessionID)
	for try := 1; try <= maxBranchTries; try++ {
		name := base
		if try > 1 {
			name = fmt.Sprintf("%s-%d", base, try)
		}
		if _, err := git.run(ctx, project, "check-ref-format", "--branch", name); err != nil {
			continue
		}
		// show-ref --verify --quiet says nothing and fails for a branch nobody
		// made, which is exactly the answer that lets the name be used.
		if _, err := git.run(ctx, project, "show-ref", "--verify", "--quiet", "refs/heads/"+name); err == nil {
			continue
		}
		return name, nil
	}
	return "", fmt.Errorf("no free branch name near %q", base)
}

// slug turns a session title into the readable part of a branch name. Only
// ASCII letters and digits survive: a branch is a file name on two systems, and
// a title of Chinese, Japanese or an emoji would make a name a shell cannot
// read back. A title with no ASCII letter at all becomes "session".
func slug(title string) string {
	var name strings.Builder
	dashed := true
	for _, r := range strings.ToLower(title) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			name.WriteRune(r)
			dashed = false
		case r == ' ' || r == '-' || r == '_' || r == '.' || r == '/' || r == ',' || r == ':' ||
			r == ';' || r == '(' || r == ')' || r == '[' || r == ']' || r == '+' || r == '&' || r == '\'':
			if !dashed {
				name.WriteByte('-')
				dashed = true
			}
		default:
			// Punctuation and letters of other scripts do not belong in a branch name.
		}
		if name.Len() >= maxSlugLength {
			break
		}
	}
	out := strings.Trim(name.String(), "-")
	if out == "" {
		return "session"
	}
	return out
}

// shortID turns a session id into the short second half of a branch name.
func shortID(sessionID string) string {
	id := strings.TrimPrefix(strings.TrimSpace(sessionID), "session-")
	var name strings.Builder
	for _, r := range strings.ToLower(id) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			name.WriteRune(r)
		}
	}
	out := strings.Trim(name.String(), "-")
	if len(out) > maxShortIDLength {
		out = strings.Trim(out[:maxShortIDLength], "-")
	}
	if out == "" {
		return "new"
	}
	return out
}

// shortCommit is the commit a user recognizes in a sentence.
func shortCommit(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}

// englishList joins parts the way a sentence does: "a", "a and b", "a, b and c".
func englishList(parts []string) string {
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}
