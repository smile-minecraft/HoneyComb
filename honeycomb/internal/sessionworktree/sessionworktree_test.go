package sessionworktree

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// requireGit names what these tests need: a real git, because a working copy is
// a thing git makes.
func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("these tests drive a real git: %v", err)
	}
}

// runGit runs git for the test itself, with the environment rules of the
// package and the hooks of the machine switched off.
func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	requireGit(t)
	argv := append([]string{"-c", "core.hooksPath=" + filepath.Join(os.TempDir(), "sessionworktree-test-no-hooks")}, args...)
	cmd := exec.Command("git", argv...)
	cmd.Dir = dir
	cmd.Env = gitEnv(os.Environ())
	var out, complaint bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &complaint
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v in %s: %v: %s", args, dir, err, complaint.String())
	}
	return strings.TrimSpace(out.String())
}

// runHooks runs git the way the machine does, hooks of the repository and all,
// so a test can show that a hook it wrote runs at all.
func runHooks(t *testing.T, dir string, args ...string) string {
	t.Helper()
	requireGit(t)
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv(os.Environ())
	var out, complaint bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &complaint
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v in %s: %v: %s", args, dir, err, complaint.String())
	}
	return strings.TrimSpace(out.String())
}

// commit adds a commit with a fixed author, so a repository of the machine
// cannot change what a test sees.
func commit(t *testing.T, dir, message string) {
	t.Helper()
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "-c", "user.name=HoneyComb", "-c", "user.email=honeycomb@example.com",
		"-c", "commit.gpgsign=false", "commit", "-q", "-m", message)
}

// writeFiles writes files below dir, creating the folders they need.
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// newRepo makes a repository with one commit and returns its root.
func newRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	requireGit(t)
	root := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "init", "-q")
	runGit(t, root, "symbolic-ref", "HEAD", "refs/heads/main")
	// Windows writes CRLF into a working folder by default, which would make a
	// test read a letter the commit never held.
	runGit(t, root, "config", "core.autocrlf", "false")
	if len(files) == 0 {
		files = map[string]string{"roses.txt": "red\n"}
	}
	writeFiles(t, root, files)
	commit(t, root, "first")
	return root
}

// testGit is the git of a test: the real executable, a folder of its own for the
// hooks it must never run, and a timeout that a loaded machine still meets.
func testGit(t *testing.T) Git {
	t.Helper()
	return Git{Binary: "git", NoHooks: filepath.Join(t.TempDir(), "no-hooks"), Timeout: 2 * time.Minute}
}

// create makes a copy for a test and fails when it cannot.
func create(t *testing.T, git Git, request Request) Copy {
	t.Helper()
	made, err := Create(context.Background(), git, request)
	if err != nil {
		t.Fatalf("Create(%+v) error = %v", request, err)
	}
	return made
}

// readFile reads one file of a copy.
func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

func TestInspectProjectSaysWhetherACopyIsPossible(t *testing.T) {
	git := testGit(t)
	ctx := context.Background()
	repo := newRepo(t, map[string]string{"roses.txt": "red\n", "sub/deep/garden.txt": "green\n"})

	t.Run("repository", func(t *testing.T) {
		support := InspectProject(ctx, git, repo)
		if !support.OK || support.Reason != "" {
			t.Fatalf("support of a repository = %+v", support)
		}
		if !SamePath(support.Root, repo) || support.Relative != "." {
			t.Fatalf("root %q relative %q of %q", support.Root, support.Relative, repo)
		}
	})

	t.Run("project in a subdirectory", func(t *testing.T) {
		support := InspectProject(ctx, git, filepath.Join(repo, "sub", "deep"))
		if !support.OK {
			t.Fatalf("support of a subdirectory = %+v", support)
		}
		if support.Relative != filepath.Join("sub", "deep") {
			t.Fatalf("relative = %q, want sub/deep", support.Relative)
		}
		if !SamePath(support.Root, repo) {
			t.Fatalf("root = %q, want %q", support.Root, repo)
		}
	})

	t.Run("no git", func(t *testing.T) {
		noGit := Git{LookPath: func(string) (string, error) { return "", errors.New("no git here") }}
		support := InspectProject(ctx, noGit, repo)
		if support.OK || support.Reason != ErrNoGit.Error() {
			t.Fatalf("support without git = %+v", support)
		}
	})

	t.Run("not a repository", func(t *testing.T) {
		plain := t.TempDir()
		support := InspectProject(ctx, git, plain)
		if support.OK || support.Reason != ErrNotRepository.Error() {
			t.Fatalf("support of a plain folder = %+v", support)
		}
	})

	t.Run("bare repository", func(t *testing.T) {
		bare := filepath.Join(t.TempDir(), "bare.git")
		runGit(t, t.TempDir(), "init", "-q", "--bare", bare)
		support := InspectProject(ctx, git, bare)
		if support.OK || support.Reason != ErrBareRepository.Error() {
			t.Fatalf("support of a bare repository = %+v", support)
		}
	})

	t.Run("no commit yet", func(t *testing.T) {
		empty := filepath.Join(t.TempDir(), "empty")
		if err := os.MkdirAll(empty, 0o755); err != nil {
			t.Fatal(err)
		}
		runGit(t, empty, "init", "-q")
		support := InspectProject(ctx, git, empty)
		if support.OK || support.Reason != ErrNoCommits.Error() {
			t.Fatalf("support of an empty repository = %+v", support)
		}
	})

	t.Run("missing folder", func(t *testing.T) {
		support := InspectProject(ctx, git, filepath.Join(t.TempDir(), "gone"))
		if support.OK || support.Reason != ErrMissingProject.Error() {
			t.Fatalf("support of a missing folder = %+v", support)
		}
	})
}

// TestInspectProjectKeepsTheSubfolderOfAnAliasedPath proves a project in a
// subfolder never starts in the root of the copy because its registered path
// names the volume another way. macOS has such a name for every folder of its
// data volume; elsewhere the folder answers to its own name.
func TestInspectProjectKeepsTheSubfolderOfAnAliasedPath(t *testing.T) {
	git := testGit(t)
	repo := ResolvePath(newRepo(t, map[string]string{"sub/deep/garden.txt": "green\n"}))
	project := filepath.Join(repo, "sub", "deep")
	if alias := filepath.Join("/System/Volumes/Data", project); SamePath(alias, project) {
		t.Fatalf("%q reads as %q already, so it says nothing about aliases", alias, project)
	} else if _, err := os.Stat(alias); err == nil {
		project = alias
	}
	support := InspectProject(context.Background(), git, project)
	if want := filepath.Join("sub", "deep"); !support.OK || support.Relative != want {
		t.Fatalf("support of %q = %+v, want it to start in %q", project, support, want)
	}
	folder := filepath.Join(t.TempDir(), "copy")
	made := create(t, git, Request{Project: project, Folder: folder, Title: "Roses", SessionID: "roses"})
	if _, err := os.Stat(filepath.Join(made.Path, "garden.txt")); err != nil {
		t.Errorf("the copy works in %q, which is not the project folder: %v", made.Path, err)
	}
}

// TestRelativeFolderRefusesAFolderOutsideTheRoot proves a folder that does not
// sit below the root is an error and never read as the root.
func TestRelativeFolderRefusesAFolderOutsideTheRoot(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	if got, err := relativeFolder(root, other); err == nil {
		t.Errorf("relative of a folder elsewhere = %q, want an error", got)
	}
	if got, err := relativeFolder(root, root); err != nil || got != "." {
		t.Errorf("relative of the root = %q, %v, want .", got, err)
	}
}

// TestInspectProjectFindsTheProjectFolderByWhatTheDiskHolds proves a registered
// folder is matched to its repository by the identity of the folders, not by
// the spelling of their names. A file system that tells cases apart keeps a
// folder named in another case a folder of its own.
func TestInspectProjectFindsTheProjectFolderByWhatTheDiskHolds(t *testing.T) {
	git := testGit(t)
	ctx := context.Background()
	repo := newRepo(t, map[string]string{"sub/deep/garden.txt": "green\n"})

	probe := filepath.Join(t.TempDir(), "CaseProbe")
	if err := os.Mkdir(probe, 0o755); err != nil {
		t.Fatal(err)
	}
	probeInfo, err := os.Stat(probe)
	if err != nil {
		t.Fatal(err)
	}
	caseInsensitive := false
	if other, err := os.Stat(filepath.Join(filepath.Dir(probe), "caseprobe")); err == nil {
		caseInsensitive = os.SameFile(probeInfo, other)
	}
	if caseInsensitive {
		wrong := filepath.Join(strings.ToUpper(repo), "SUB", "DEEP")
		support := InspectProject(ctx, git, wrong)
		if !support.OK {
			t.Fatalf("support of a folder spelled in another case = %+v", support)
		}
		want := filepath.Join("sub", "deep")
		if support.Relative != want {
			t.Fatalf("relative = %q, want %q", support.Relative, want)
		}
		if !SamePath(support.Root, repo) {
			t.Errorf("root = %q, want %q", support.Root, repo)
		}
		folder := filepath.Join(t.TempDir(), "copy")
		made := create(t, git, Request{Project: wrong, Folder: folder, Title: "Roses", SessionID: "roses"})
		wantPath := filepath.Join(folder, "sub", "deep")
		madeInfo, err := os.Stat(made.Path)
		if err != nil {
			t.Fatalf("the folder of the copy %q: %v", made.Path, err)
		}
		wantInfo, err := os.Stat(wantPath)
		if err != nil {
			t.Fatalf("the folder the copy should work in %q: %v", wantPath, err)
		}
		if !os.SameFile(madeInfo, wantInfo) {
			t.Errorf("the copy works in %q, want %q", made.Path, wantPath)
		}
		return
	}

	// This file system tells cases apart: the project in "sub" is another
	// folder than the one in "Sub".
	other := filepath.Join(repo, "Sub", "deep")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "dry.txt"), []byte("dry\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lower := InspectProject(ctx, git, filepath.Join(repo, "sub", "deep"))
	upper := InspectProject(ctx, git, other)
	if !lower.OK || !upper.OK {
		t.Fatalf("support = %+v and %+v", lower, upper)
	}
	if lower.Relative != filepath.Join("sub", "deep") {
		t.Errorf("the folder in sub = %q, want sub/deep", lower.Relative)
	}
	if upper.Relative != filepath.Join("Sub", "deep") {
		t.Errorf("the folder in Sub = %q, want Sub/deep", upper.Relative)
	}
	if lower.Relative == upper.Relative {
		t.Error("two folders that differ only in case were taken for one")
	}
}

func TestCreateMakesACopyOnABranchOfItsOwn(t *testing.T) {
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	head := runGit(t, repo, "rev-parse", "HEAD")
	index := readFile(t, filepath.Join(repo, ".git", "index"))
	folder := filepath.Join(t.TempDir(), "copy")

	made := create(t, git, Request{Project: repo, Folder: folder, Title: "Roses", SessionID: "session-1"})
	if !SamePath(made.Root, folder) || !SamePath(made.Path, folder) {
		t.Fatalf("copy = %+v, want the folder %s", made, folder)
	}
	if made.BaseCommit != head {
		t.Errorf("base commit = %q, want %q", made.BaseCommit, head)
	}
	if !strings.HasPrefix(made.Branch, "honeycomb/roses-session-1") && !strings.HasPrefix(made.Branch, "honeycomb/roses-1") {
		t.Errorf("branch = %q", made.Branch)
	}
	if got := runGit(t, folder, "rev-parse", "--abbrev-ref", "HEAD"); got != made.Branch {
		t.Errorf("checked out branch = %q, want %q", got, made.Branch)
	}
	if got := readFile(t, filepath.Join(folder, "roses.txt")); got != "red\n" {
		t.Errorf("copied file = %q", got)
	}
	if got := runGit(t, folder, "status", "--porcelain"); got != "" {
		t.Errorf("a fresh copy is dirty: %q", got)
	}
	// The project is as it was: same branch, same commit, a clean index and a
	// clean working folder.
	if got := runGit(t, repo, "rev-parse", "--abbrev-ref", "HEAD"); got != "main" {
		t.Errorf("project branch = %q", got)
	}
	if got := runGit(t, repo, "rev-parse", "HEAD"); got != head {
		t.Errorf("project commit = %q, want %q", got, head)
	}
	if got := runGit(t, repo, "status", "--porcelain"); got != "" {
		t.Errorf("the project folder changed: %q", got)
	}
	// The index of the project is the user's, byte for byte.
	if got := readFile(t, filepath.Join(repo, ".git", "index")); got != index {
		t.Error("the index of the project was rewritten")
	}

	if _, err := Remove(context.Background(), git, made, BranchRemoval{Name: made.Branch, Whatever: true}); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if _, err := os.Lstat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy is still there: %v", err)
	}
	if branches := runGit(t, repo, "branch", "--list", made.Branch); branches != "" {
		t.Errorf("the branch of the copy is still there: %q", branches)
	}
	if got := runGit(t, repo, "status", "--porcelain"); got != "" {
		t.Errorf("removing the copy changed the project folder: %q", got)
	}
}

// TestCreateInAProjectThatIsALinkedWorktree covers a project a user checked out
// as a linked worktree of another repository.
func TestCreateInAProjectThatIsALinkedWorktree(t *testing.T) {
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	linked := filepath.Join(t.TempDir(), "linked")
	runGit(t, repo, "worktree", "add", "--no-track", "-b", "garden", linked, "HEAD")

	support := InspectProject(context.Background(), git, linked)
	if !support.OK || support.Relative != "." {
		t.Fatalf("support of a linked worktree = %+v", support)
	}
	if !SamePath(support.Root, linked) {
		t.Errorf("root of a linked worktree = %q, want %q", support.Root, linked)
	}
	made := create(t, git, Request{
		Project: linked, Folder: filepath.Join(t.TempDir(), "copy"), Title: "Roses", SessionID: "session-linked",
	})
	if got := readFile(t, filepath.Join(made.Path, "roses.txt")); got != "red\n" {
		t.Errorf("the copy of a linked worktree = %q", got)
	}
	if got := runGit(t, made.Path, "status", "--porcelain"); got != "" {
		t.Errorf("a fresh copy is dirty: %q", got)
	}
	if got := runGit(t, linked, "status", "--porcelain"); got != "" {
		t.Errorf("the linked worktree of the user changed: %q", got)
	}
	if _, err := Remove(context.Background(), git, made, BranchRemoval{Name: made.Branch, Whatever: true}); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if _, err := os.Lstat(linked); err != nil {
		t.Errorf("the linked worktree of the user is gone: %v", err)
	}
}

func TestCreateKeepsUncommittedChangesInTheProject(t *testing.T) {
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	writeFiles(t, repo, map[string]string{"roses.txt": "white\n", "notes.txt": "draft\n"})

	made := create(t, git, Request{Project: repo, Folder: filepath.Join(t.TempDir(), "copy"), Title: "Roses", SessionID: "session-2"})
	if made.Notice == "" || !strings.Contains(made.Notice, "uncommitted changes") {
		t.Errorf("notice = %q, want a sentence about the changes that stayed behind", made.Notice)
	}
	if got := readFile(t, filepath.Join(made.Path, "roses.txt")); got != "red\n" {
		t.Errorf("the copy carries the uncommitted change: %q", got)
	}
	if _, err := os.Lstat(filepath.Join(made.Path, "notes.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy carries an untracked file: %v", err)
	}
	if got := runGit(t, made.Path, "status", "--porcelain"); got != "" {
		t.Errorf("a fresh copy is dirty: %q", got)
	}
	if got := readFile(t, filepath.Join(repo, "roses.txt")); got != "white\n" {
		t.Errorf("the project lost its change: %q", got)
	}
	status := runGit(t, repo, "status", "--porcelain")
	if !strings.Contains(status, "roses.txt") || !strings.Contains(status, "notes.txt") {
		t.Errorf("the project status = %q, want both changes kept", status)
	}
}

func TestCreateStartsFromABaseRef(t *testing.T) {
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	first := runGit(t, repo, "rev-parse", "HEAD")
	writeFiles(t, repo, map[string]string{"roses.txt": "white\n"})
	commit(t, repo, "second")

	t.Run("commit hash", func(t *testing.T) {
		made := create(t, git, Request{
			Project: repo, Folder: filepath.Join(t.TempDir(), "copy"), Title: "Roses", SessionID: "session-3", BaseRef: first,
		})
		if made.BaseCommit != first {
			t.Errorf("base commit = %q, want %q", made.BaseCommit, first)
		}
		if got := readFile(t, filepath.Join(made.Path, "roses.txt")); got != "red\n" {
			t.Errorf("the copy starts from the wrong commit: %q", got)
		}
		if got := runGit(t, repo, "rev-parse", "HEAD"); got == first {
			t.Error("the project moved backwards")
		}
	})

	t.Run("branch name", func(t *testing.T) {
		made := create(t, git, Request{
			Project: repo, Folder: filepath.Join(t.TempDir(), "copy"), Title: "Roses", SessionID: "session-4", BaseRef: "main",
		})
		if got := readFile(t, filepath.Join(made.Path, "roses.txt")); got != "white\n" {
			t.Errorf("the copy of main = %q", got)
		}
	})

	t.Run("nothing to start from", func(t *testing.T) {
		branchesBefore := runGit(t, repo, "branch", "--list", "honeycomb/roses-5")
		worktreesBefore := runGit(t, repo, "worktree", "list", "--porcelain")
		folder := filepath.Join(t.TempDir(), "copy")
		_, err := Create(context.Background(), git, Request{
			Project: repo, Folder: folder, Title: "Roses", SessionID: "session-5", BaseRef: "--upload-pack=evil",
		})
		if err == nil {
			t.Fatal("a base that is a flag made a copy")
		}
		if _, statErr := os.Lstat(folder); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("a failed copy left a folder: %v", statErr)
		}
		if branches := runGit(t, repo, "branch", "--list", "honeycomb/roses-5"); branches != branchesBefore {
			t.Errorf("a failed copy left a branch: %q", branches)
		}
		if list := runGit(t, repo, "worktree", "list", "--porcelain"); list != worktreesBefore {
			t.Errorf("a failed copy left a worktree: %q", list)
		}
	})
}

func TestCreateNamesBranchesThatSurviveAnyTitle(t *testing.T) {
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	ctx := context.Background()

	made := create(t, git, Request{
		Project: repo, Folder: filepath.Join(t.TempDir(), "copy"), Title: "修正玫瑰的顏色", SessionID: "session-6",
	})
	if made.Branch != "honeycomb/session-6" {
		t.Errorf("branch of a Chinese title = %q, want honeycomb/session-6", made.Branch)
	}
	if got := runGit(t, repo, "check-ref-format", "--branch", made.Branch); got != made.Branch {
		t.Errorf("git reads the branch as %q", got)
	}

	punctuated := create(t, git, Request{
		Project: repo, Folder: filepath.Join(t.TempDir(), "copy"), Title: "Fix: the roses, please!", SessionID: "session-7",
	})
	if punctuated.Branch != "honeycomb/fix-the-roses-please-7" {
		t.Errorf("branch of a punctuated title = %q", punctuated.Branch)
	}

	long := create(t, git, Request{
		Project: repo, Folder: filepath.Join(t.TempDir(), "copy"),
		Title: strings.Repeat("very long title ", 8), SessionID: "session-8",
	})
	if len(long.Branch) > len("honeycomb/")+maxSlugLength+maxShortIDLength+3 {
		t.Errorf("branch of a long title = %q", long.Branch)
	}

	// A branch that is already there is never overwritten.
	taken := "honeycomb/roses-9"
	runGit(t, repo, "branch", taken)
	again := create(t, git, Request{Project: repo, Folder: filepath.Join(t.TempDir(), "copy"), Title: "Roses", SessionID: "session-9"})
	if again.Branch != taken+"-2" {
		t.Errorf("branch next to a taken name = %q, want %q", again.Branch, taken+"-2")
	}
	if _, err := Remove(ctx, git, again, BranchRemoval{Name: again.Branch, Whatever: true}); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
}

func TestCreateRunsNoHookOfTheRepository(t *testing.T) {
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	marker := filepath.Join(t.TempDir(), "hook-ran")
	hooks := filepath.Join(repo, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	// The hook is a shell script: it takes the path of the marker with slashes
	// and in quotes, so the same script runs where the machine is Windows.
	quoted := "'" + filepath.ToSlash(marker) + "'"
	for _, name := range []string{"post-checkout", "post-commit"} {
		script := "#!/bin/sh\ntouch " + quoted + "\n"
		path := filepath.Join(hooks, name)
		if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	// The hook is real: a git that runs the hooks of the repository leaves the
	// marker behind, so the check below is not the check of a hook nobody wrote.
	runHooks(t, repo, "checkout", "-q", "-b", "control")
	if _, err := os.Lstat(marker); err != nil {
		t.Fatalf("the hook of the repository never ran, so this test proves nothing: %v", err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	runHooks(t, repo, "checkout", "-q", "main")
	if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}

	made := create(t, git, Request{Project: repo, Folder: filepath.Join(t.TempDir(), "copy"), Title: "Roses", SessionID: "session-10"})
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a hook of the repository ran while the copy was made: %v", err)
	}
	if _, err := Remove(context.Background(), git, made, BranchRemoval{Name: made.Branch, Whatever: true}); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
}

func TestAssessSaysWhatDeletingTheCopyWouldLose(t *testing.T) {
	git := testGit(t)
	ctx := context.Background()
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	made := create(t, git, Request{Project: repo, Folder: filepath.Join(t.TempDir(), "copy"), Title: "Roses", SessionID: "session-11"})

	verdict, err := Assess(ctx, git, made)
	if err != nil {
		t.Fatalf("Assess() error = %v", err)
	}
	if !verdict.Removable || verdict.Dirty || verdict.Untracked || verdict.Unpushed {
		t.Fatalf("a fresh copy is not removable: %+v", verdict)
	}

	writeFiles(t, made.Path, map[string]string{"notes.txt": "draft\n"})
	verdict, err = Assess(ctx, git, made)
	if err != nil {
		t.Fatalf("Assess() error = %v", err)
	}
	if verdict.Removable || !verdict.Untracked || verdict.Dirty {
		t.Fatalf("an untracked file does not keep the copy: %+v", verdict)
	}
	if !strings.Contains(verdict.Reason, "untracked files") {
		t.Errorf("reason = %q", verdict.Reason)
	}

	writeFiles(t, made.Path, map[string]string{"roses.txt": "white\n"})
	verdict, err = Assess(ctx, git, made)
	if err != nil {
		t.Fatalf("Assess() error = %v", err)
	}
	if verdict.Removable || !verdict.Dirty {
		t.Fatalf("an uncommitted change does not keep the copy: %+v", verdict)
	}

	commit(t, made.Path, "white roses")
	verdict, err = Assess(ctx, git, made)
	if err != nil {
		t.Fatalf("Assess() error = %v", err)
	}
	if verdict.Removable || !verdict.Unpushed || verdict.Dirty || verdict.Untracked {
		t.Fatalf("an unpushed commit does not keep the copy: %+v", verdict)
	}
	if !strings.Contains(verdict.Reason, "no remote branch holds") {
		t.Errorf("reason = %q", verdict.Reason)
	}

	// A branch some remote-tracking branch holds is saved elsewhere.
	remote := filepath.Join(t.TempDir(), "origin.git")
	runGit(t, t.TempDir(), "init", "-q", "--bare", remote)
	runGit(t, made.Path, "remote", "add", "origin", remote)
	runGit(t, made.Path, "push", "-q", "origin", made.Branch)
	runGit(t, made.Path, "fetch", "-q", "origin")
	verdict, err = Assess(ctx, git, made)
	if err != nil {
		t.Fatalf("Assess() error = %v", err)
	}
	if !verdict.Removable || verdict.Unpushed {
		t.Fatalf("a pushed commit keeps the copy: %+v", verdict)
	}

	if _, err := Remove(ctx, git, made, BranchRemoval{Name: made.Branch, Whatever: true}); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if _, err := os.Lstat(made.Root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy is still there: %v", err)
	}
	verdict, err = Assess(ctx, git, made)
	if err != nil {
		t.Fatalf("Assess() of a gone copy error = %v", err)
	}
	if !verdict.Gone || !verdict.Removable {
		t.Fatalf("a copy that is gone = %+v", verdict)
	}
	if _, err := Remove(ctx, git, made, BranchRemoval{Name: made.Branch, Whatever: true}); err == nil {
		t.Error("removing a copy that is gone was reported as done")
	}
}

func TestRemoveRefusesAFolderThatIsNotACopy(t *testing.T) {
	git := testGit(t)
	ctx := context.Background()
	plain := t.TempDir()
	writeFiles(t, plain, map[string]string{"notes.txt": "keep me\n"})

	if _, err := Remove(ctx, git, Copy{Root: plain, Path: plain}, BranchRemoval{}); err == nil {
		t.Fatal("a plain folder was removed")
	}
	if got := readFile(t, filepath.Join(plain, "notes.txt")); got != "keep me\n" {
		t.Errorf("the plain folder lost its file: %q", got)
	}

	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	if _, err := Remove(ctx, git, Copy{Root: repo, Path: repo}, BranchRemoval{}); err == nil {
		t.Fatal("the project folder itself was removed")
	}
	if got := readFile(t, filepath.Join(repo, "roses.txt")); got != "red\n" {
		t.Errorf("the project folder lost its file: %q", got)
	}
}

func TestSlugAndShortIDKeepBranchNamesReadable(t *testing.T) {
	titles := map[string]string{
		"Roses":                  "roses",
		"Fix the Roses!":         "fix-the-roses",
		"  spaced   out  ":       "spaced-out",
		"修正玫瑰的顏色":                "session",
		"":                       "session",
		"a/b\\c":                 "a-bc",
		"feat: add--dashes_here": "feat-add-dashes-here",
	}
	for title, want := range titles {
		if got := slug(title); got != want {
			t.Errorf("slug(%q) = %q, want %q", title, got, want)
		}
	}
	if got := slug(strings.Repeat("a", 200)); len(got) != maxSlugLength {
		t.Errorf("slug of a long title = %d characters, want %d", len(got), maxSlugLength)
	}

	ids := map[string]string{
		"session-12": "12",
		"abc-def":    "abc-def",
		"":           "new",
		"a b/c":      "abc",
	}
	for id, want := range ids {
		if got := shortID(id); got != want {
			t.Errorf("shortID(%q) = %q, want %q", id, got, want)
		}
	}
}

// TestAssessSaysACopyIsGoneWhenItLeavesDuringTheLook covers a copy that is
// taken away from outside while git looks at it: the failed look says gone,
// and a look that fails with the copy in place stays an error.
func TestAssessSaysACopyIsGoneWhenItLeavesDuringTheLook(t *testing.T) {
	git := testGit(t)
	found, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	for _, leaves := range []bool{true, false} {
		folder := filepath.Join(t.TempDir(), "copy")
		made := create(t, git, Request{Project: newRepo(t, map[string]string{"garden.txt": "green\n"}), Folder: folder, Title: "Roses", SessionID: "roses"})
		watched := git
		// The lookup of the program is the last step before git starts.
		watched.LookPath = func(string) (string, error) {
			if leaves {
				return found, os.RemoveAll(made.Root)
			}
			return filepath.Join(folder, "no-such-git"), nil
		}
		verdict, err := Assess(context.Background(), watched, made)
		if leaves && (err != nil || !verdict.Gone) {
			t.Errorf("Assess of a copy that left = %+v, %v, want it gone", verdict, err)
		}
		if !leaves && err == nil {
			t.Errorf("Assess with a git that does not start = %+v, want an error", verdict)
		}
	}
}
