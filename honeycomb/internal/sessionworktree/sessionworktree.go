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
		return Copy{}, err
	}
	// --no-track: the branch belongs to this copy, not to the branch it starts
	// from. --end-of-options: the folder and the commit are data, not flags.
	if _, err := git.run(ctx, request.Project, "worktree", "add", "--no-track", "-b", branch, "--end-of-options", folder, commit); err != nil {
		return Copy{}, fmt.Errorf("make the working copy: %w", err)
	}
	made := Copy{Path: folder, Root: folder, Branch: branch, BaseCommit: commit, Notice: notice}
	if support.Relative != "" && support.Relative != "." {
		made.Path = filepath.Join(folder, support.Relative)
		// A project folder git does not follow yet - an empty one, for one - has
		// no folder in the copy, so the copy gets one for it.
		if err := os.MkdirAll(made.Path, 0o750); err != nil {
			taken := Remove(context.WithoutCancel(ctx), git, made)
			return Copy{}, errors.Join(fmt.Errorf("create the project folder inside the working copy: %w", err), taken)
		}
	}
	return made, nil
}

// Verdict is what deleting the working copy of a session would lose.
type Verdict struct {
	// Removable reports that the copy holds nothing that deleting it would lose:
	// no uncommitted change, no untracked file and no commit that no remote
	// branch holds.
	Removable bool
	// Gone reports a copy whose folder is already missing.
	Gone bool
	// Dirty reports changes in the copy that no commit holds.
	Dirty bool
	// Untracked reports files the copy added that git does not follow.
	Untracked bool
	// Unpushed reports commits of the copy that no remote-tracking branch
	// holds, so no other machine can bring them back.
	Unpushed bool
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
	// name is quoted or escaped in a way a reader has to undo.
	status, err := git.run(ctx, root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return Verdict{}, err
	}
	verdict := Verdict{}
	for _, entry := range strings.Split(status, "\x00") {
		if strings.TrimSpace(entry) == "" {
			continue
		}
		if strings.HasPrefix(entry, "??") {
			verdict.Untracked = true
			continue
		}
		verdict.Dirty = true
	}
	if base := strings.TrimSpace(copy.BaseCommit); base != "" {
		count, err := git.run(ctx, root, "rev-list", "--count", base+"..HEAD")
		if err != nil {
			return Verdict{}, err
		}
		if commits, err := strconv.Atoi(strings.TrimSpace(count)); err == nil && commits > 0 {
			// A commit some remote-tracking branch holds is saved elsewhere, so
			// losing the branch of the copy would not lose the work.
			held, err := git.run(ctx, root, "branch", "--remotes", "--contains", "HEAD")
			if err != nil {
				return Verdict{}, err
			}
			verdict.Unpushed = strings.TrimSpace(held) == ""
		}
	}
	verdict.Removable = !verdict.Dirty && !verdict.Untracked && !verdict.Unpushed
	if verdict.Removable {
		verdict.Reason = "the working copy has no uncommitted change and no commit that no remote branch holds"
		return verdict, nil
	}
	parts := make([]string, 0, 3)
	if verdict.Dirty {
		parts = append(parts, "uncommitted changes")
	}
	if verdict.Untracked {
		parts = append(parts, "untracked files")
	}
	if verdict.Unpushed {
		parts = append(parts, "commits that no remote branch holds")
	}
	verdict.Reason = "the working copy has " + englishList(parts) + ", which deleting it would lose"
	return verdict, nil
}

// Remove deletes a copy with git worktree remove --force and drops the branch
// that was checked out in it. It refuses a folder git does not list as a
// worktree of the repository, so a folder that is not a copy is never deleted,
// and it never runs git inside the project folder of the user.
func Remove(ctx context.Context, git Git, copy Copy) error {
	root := filepath.Clean(strings.TrimSpace(copy.Root))
	if root == "" || root == "." || root == string(filepath.Separator) {
		return errors.New("the working copy holds no repository to remove")
	}
	if _, err := os.Lstat(root); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("the working copy %s is already gone", root)
		}
		return fmt.Errorf("look at the working copy: %w", err)
	}
	listed, err := git.run(ctx, root, "worktree", "list", "--porcelain")
	if err != nil {
		return err
	}
	if !listsWorktree(listed, root) {
		return fmt.Errorf("%s is not a worktree of its repository, so nothing was deleted", root)
	}
	common, err := git.run(ctx, root, "rev-parse", "--git-common-dir")
	if err != nil {
		return err
	}
	common = strings.TrimSpace(common)
	if common == "" {
		return errors.New("the repository of the working copy does not say where it keeps its data")
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(root, filepath.FromSlash(common))
	}
	// The removal runs from the folder of the copies, named by its data
	// directory: git then has no working directory inside the folder it deletes,
	// which Windows would refuse, and the project folder is never the folder git
	// runs in.
	outside := filepath.Dir(root)
	if _, err := git.run(ctx, outside, "--git-dir", filepath.Clean(common), "worktree", "remove", "--force", "--", root); err != nil {
		return err
	}
	branch := strings.TrimSpace(copy.Branch)
	if branch == "" {
		return nil
	}
	if _, err := git.run(ctx, outside, "--git-dir", filepath.Clean(common), "branch", "-D", "--", branch); err != nil {
		return err
	}
	return nil
}

// SamePath reports whether two paths name the same folder, following links, so
// a copy reached through a link compares with the path git prints for it.
func SamePath(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if equalPath(filepath.Clean(a), filepath.Clean(b)) {
		return true
	}
	resolvedA, errA := filepath.EvalSymlinks(a)
	resolvedB, errB := filepath.EvalSymlinks(b)
	if errA != nil || errB != nil {
		return false
	}
	return equalPath(resolvedA, resolvedB)
}

// ResolvePath is the path with every link above it followed, so two folders of
// one repository nest and compare the same way. A path that cannot be resolved
// stays as it is.
func ResolvePath(path string) string {
	clean := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	return clean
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
