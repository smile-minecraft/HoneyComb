package sessionworkspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// project is a git repository a test works on.
type project struct {
	t    *testing.T
	root string
}

func newProject(t *testing.T) project {
	t.Helper()
	// The settings of the machine running the tests must not decide them.
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Setenv("GIT_CONFIG_SYSTEM", filepath.Join(t.TempDir(), "system"))
	t.Setenv("HOME", t.TempDir())
	p := project{t: t, root: filepath.Join(t.TempDir(), "garden")}
	if err := os.MkdirAll(p.root, 0o755); err != nil {
		t.Fatal(err)
	}
	p.git("init", "--quiet")
	p.git("config", "user.name", "Tester")
	p.git("config", "user.email", "tester@example.com")
	p.write("main.go", "package main\n\nfunc main() {}\n")
	p.write("docs/guide.md", "guide\n")
	p.write("old.txt", "going away\n")
	p.write("run.sh", "#!/bin/sh\n")
	p.write(".gitignore", "ignored/\n*.secret\n")
	p.git("add", "-A")
	p.git("commit", "--quiet", "-m", "first")
	return p
}

func (p project) git(args ...string) string {
	p.t.Helper()
	return gitIn(p.t, p.root, args...)
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (p project) write(path, content string) { writeIn(p.t, p.root, path, content) }

func writeIn(t *testing.T, root, path, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readIn(t *testing.T, root, path string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func removeIn(t *testing.T, root, path string) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(root, filepath.FromSlash(path))); err != nil {
		t.Fatal(err)
	}
}

// files fingerprints everything below root except the git directory.
func files(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		relative, _ := filepath.Rel(root, path)
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			out[relative] = "link " + link
		case info.Mode().IsRegular():
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			out[relative] = fmt.Sprintf("%v %x", info.Mode().Perm(), sha256.Sum256(raw))
		case d.IsDir():
			out[relative] = "dir"
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameFiles(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	for path, value := range want {
		if got[path] != value {
			t.Errorf("%s: %s = %q, want %q", what, path, got[path], value)
		}
	}
	for path, value := range got {
		if _, ok := want[path]; !ok {
			t.Errorf("%s: unexpected %s (%s)", what, path, value)
		}
	}
}

// gitState is everything of the project's own git state a session must leave
// alone.
func (p project) gitState() string {
	p.t.Helper()
	index, err := os.ReadFile(filepath.Join(p.root, ".git", "index"))
	if err != nil {
		p.t.Fatal(err)
	}
	return fmt.Sprintf("%s\n%s\n%s\n%x", p.git("rev-parse", "HEAD"), p.git("symbolic-ref", "HEAD"),
		p.git("for-each-ref"), sha256.Sum256(index))
}

func newManager(t *testing.T) *Manager {
	t.Helper()
	m, err := NewManager(filepath.Join(t.TempDir(), "workspaces"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func open(t *testing.T, m *Manager, p project) Workspace {
	t.Helper()
	ws, err := m.Open(t.Context(), "session-1", p.root)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return ws
}

func changes(t *testing.T, m *Manager) Changes {
	t.Helper()
	got, err := m.Changes(t.Context(), "session-1")
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}
	return got
}

func TestOpenCopiesWhatTheUserSees(t *testing.T) {
	p := newProject(t)
	p.write("main.go", "package main // edited\n")
	p.write("staged.txt", "staged\n")
	p.git("add", "staged.txt")
	p.write("untracked.txt", "untracked\n")
	removeIn(t, p.root, "old.txt")
	p.write("ignored/cache", "cache\n")
	p.write("api.secret", "do not copy\n")
	before, state := files(t, p.root), p.gitState()

	m := newManager(t)
	ws := open(t, m, p)
	want := files(t, p.root)
	for _, private := range []string{"ignored", filepath.Join("ignored", "cache"), "api.secret"} {
		delete(want, private)
	}
	sameFiles(t, "copy", files(t, ws.Path), want)
	sameFiles(t, "project", files(t, p.root), before)
	if got := p.gitState(); got != state {
		t.Errorf("git state changed:\n%s\nwant\n%s", got, state)
	}
	if filepath.Base(ws.Path) != "garden" {
		t.Errorf("copy is named %q, want the name of the project", filepath.Base(ws.Path))
	}
	if got := changes(t, m); got.Digest != "" || len(got.Files) != 0 {
		t.Errorf("a fresh copy reports changes: %+v", got)
	}
	// The agent's own git sees the user's uncommitted work as uncommitted.
	if status := gitIn(t, ws.Path, "status", "--porcelain"); !strings.Contains(status, "M main.go") {
		t.Errorf("git status in the copy = %q", status)
	}
}

// editEverything makes one change of every kind in the copy.
func editEverything(t *testing.T, root string) {
	t.Helper()
	writeIn(t, root, "main.go", "package main\n\nfunc main() { run() }\n")
	writeIn(t, root, "pkg/run.go", "package pkg\n")
	writeIn(t, root, "名字 with space.txt", "unicode\n")
	removeIn(t, root, "old.txt")
	writeIn(t, root, "logo.png", "\x89PNG\x00\x01\x02")
	if runtime.GOOS != "windows" {
		if err := os.Chmod(filepath.Join(root, "run.sh"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("main.go", filepath.Join(root, "link")); err != nil {
			t.Fatal(err)
		}
		// A directory takes the place of a file and the other way round.
		removeIn(t, root, "docs")
		writeIn(t, root, "docs", "now a file\n")
	}
}

func TestApplyBringsEveryKindOfChange(t *testing.T) {
	p := newProject(t)
	p.write("wip.txt", "the user's own work\n")
	p.write("ignored/cache", "cache\n")
	before, state := files(t, p.root), p.gitState()
	m := newManager(t)
	ws := open(t, m, p)
	editEverything(t, ws.Path)

	got := changes(t, m)
	kinds := map[string]FileChange{}
	for _, file := range got.Files {
		kinds[file.Path] = file
	}
	want := map[string]FileChange{
		"main.go":           {Path: "main.go", Status: StatusModified, Additions: 1, Deletions: 1},
		"pkg/run.go":        {Path: "pkg/run.go", Status: StatusAdded, Additions: 1},
		"名字 with space.txt": {Path: "名字 with space.txt", Status: StatusAdded, Additions: 1},
		"old.txt":           {Path: "old.txt", Status: StatusDeleted, Deletions: 1},
		"logo.png":          {Path: "logo.png", Status: StatusAdded, Binary: true},
	}
	if runtime.GOOS != "windows" {
		want["run.sh"] = FileChange{Path: "run.sh", Status: StatusModified}
		want["link"] = FileChange{Path: "link", Status: StatusAdded, Additions: 1}
		want["docs"] = FileChange{Path: "docs", Status: StatusAdded, Additions: 1}
		want["docs/guide.md"] = FileChange{Path: "docs/guide.md", Status: StatusDeleted, Deletions: 1}
	}
	for path, file := range want {
		if kinds[path] != file {
			t.Errorf("change %s = %+v, want %+v", path, kinds[path], file)
		}
	}
	if len(kinds) != len(want) {
		t.Errorf("got %d changes, want %d: %+v", len(kinds), len(want), got.Files)
	}
	if n := strings.Count(got.Diff, "diff --git "); n != len(got.Files) {
		t.Errorf("the diff covers %d files, the list %d", n, len(got.Files))
	}
	sameFiles(t, "project before approval", files(t, p.root), before)

	if err := m.Apply(t.Context(), "session-1", got.Digest); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	after := files(t, p.root)
	for _, own := range []string{"ignored", filepath.Join("ignored", "cache")} {
		if after[own] != before[own] {
			t.Errorf("%s changed", own)
		}
		delete(after, own)
	}
	sameFiles(t, "project after approval", after, files(t, ws.Path))
	if got := p.gitState(); got != state {
		t.Errorf("applying changed the git state of the project")
	}
	if left := changes(t, m); left.Digest != "" {
		t.Errorf("changes are still pending after approval: %+v", left.Files)
	}
	if err := m.Apply(t.Context(), "session-1", got.Digest); !errors.Is(err, ErrNoChanges) {
		t.Errorf("second Apply = %v, want ErrNoChanges", err)
	}
}

func TestApplyKeepsEditsTheUserMadeMeanwhile(t *testing.T) {
	p := newProject(t)
	m := newManager(t)
	ws := open(t, m, p)
	writeIn(t, ws.Path, "main.go", "agent\n")
	p.write("docs/guide.md", "user\n")
	p.write("notes.txt", "user\n")
	if err := m.Apply(t.Context(), "session-1", changes(t, m).Digest); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"main.go": "agent\n", "docs/guide.md": "user\n", "notes.txt": "user\n"} {
		if got := readIn(t, p.root, path); got != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
	}
	// The next turn sees the user's edits.
	if changed, err := m.Refresh(t.Context(), "session-1"); err != nil || !changed {
		t.Fatalf("Refresh = %t, %v", changed, err)
	}
	if got := readIn(t, ws.Path, "notes.txt"); got != "user\n" {
		t.Errorf("copy misses the user's file: %q", got)
	}
	if got := changes(t, m); got.Digest != "" {
		t.Errorf("a refreshed copy reports changes: %+v", got.Files)
	}
}

func TestConflictLeavesEveryFileAlone(t *testing.T) {
	cases := map[string]func(t *testing.T, p project){
		"edited": func(t *testing.T, p project) { p.write("main.go", "user\n") },
		"deleted": func(t *testing.T, p project) {
			removeIn(t, p.root, "main.go")
		},
		"created": func(t *testing.T, p project) { p.write("new/file.txt", "user\n") },
		// Git ignores these, so no snapshot shows them.
		"ignored file in the way":      func(t *testing.T, p project) { p.write("api.secret", "user\n") },
		"ignored directory in the way": func(t *testing.T, p project) { p.write("api.secret/x", "user\n") },
		"file where a directory goes":  func(t *testing.T, p project) { p.write("new", "user\n") },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			p := newProject(t)
			m := newManager(t)
			ws := open(t, m, p)
			writeIn(t, ws.Path, "a-first.txt", "agent\n")
			writeIn(t, ws.Path, "main.go", "agent\n")
			writeIn(t, ws.Path, "new/file.txt", "agent\n")
			// The agent stops ignoring the file and writes one of its own.
			writeIn(t, ws.Path, ".gitignore", "ignored/\n")
			writeIn(t, ws.Path, "api.secret", "agent\n")
			digest := changes(t, m).Digest
			edit(t, p)
			before := files(t, p.root)
			err := m.Apply(t.Context(), "session-1", digest)
			if !errors.Is(err, ErrConflict) {
				t.Fatalf("Apply = %v, want ErrConflict", err)
			}
			sameFiles(t, "project", files(t, p.root), before)
			if got := changes(t, m).Digest; got != digest {
				t.Error("the refused changes are gone from the copy")
			}
		})
	}
}

func TestLinksNeverCarryAWriteOutOfTheProject(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a privilege on Windows")
	}
	p := newProject(t)
	m := newManager(t)
	ws := open(t, m, p)
	writeIn(t, ws.Path, "out/file.txt", "agent\n")
	digest := changes(t, m).Digest
	outside := t.TempDir()
	// The user's ignore rules hide the link, so only the disk shows it.
	writeIn(t, filepath.Join(p.root, ".git"), "info/exclude", "out\n")
	if err := os.Symlink(outside, filepath.Join(p.root, "out")); err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(t.Context(), "session-1", digest); !errors.Is(err, ErrConflict) {
		t.Fatalf("Apply = %v, want ErrConflict", err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("the change was written outside the project: %v", entries)
	}
}

func TestDecisionsNeedTheReviewedDigest(t *testing.T) {
	p := newProject(t)
	m := newManager(t)
	ws := open(t, m, p)
	writeIn(t, ws.Path, "main.go", "first\n")
	reviewed := changes(t, m).Digest
	writeIn(t, ws.Path, "main.go", "second\n")
	project, agent := files(t, p.root), files(t, ws.Path)
	for name, decide := range map[string]func(context.Context, string, string) error{"Apply": m.Apply, "Discard": m.Discard} {
		for _, digest := range []string{reviewed, "", "made up"} {
			if err := decide(t.Context(), "session-1", digest); !errors.Is(err, ErrStale) {
				t.Errorf("%s(%q) = %v, want ErrStale", name, digest, err)
			}
		}
	}
	sameFiles(t, "project", files(t, p.root), project)
	sameFiles(t, "copy", files(t, ws.Path), agent)
}

func TestDiscardReturnsToTheSnapshot(t *testing.T) {
	p := newProject(t)
	p.write("wip.txt", "uncommitted\n")
	m := newManager(t)
	ws := open(t, m, p)
	fresh := files(t, ws.Path)
	editEverything(t, ws.Path)
	// A commit in the copy hides nothing.
	gitIn(t, ws.Path, "add", "-A")
	gitIn(t, ws.Path, "commit", "--quiet", "-m", "agent commit")
	got := changes(t, m)
	if len(got.Files) == 0 {
		t.Fatal("committed changes are not reported")
	}
	if err := m.Discard(t.Context(), "session-1", got.Digest); err != nil {
		t.Fatal(err)
	}
	sameFiles(t, "copy", files(t, ws.Path), fresh)
	if err := m.Discard(t.Context(), "session-1", got.Digest); !errors.Is(err, ErrNoChanges) {
		t.Errorf("second Discard = %v, want ErrNoChanges", err)
	}
}

func TestRefreshNeverReplacesPendingChanges(t *testing.T) {
	p := newProject(t)
	m := newManager(t)
	ws := open(t, m, p)
	if changed, err := m.Refresh(t.Context(), "session-1"); err != nil || changed {
		t.Fatalf("Refresh of an unchanged project = %t, %v", changed, err)
	}
	writeIn(t, ws.Path, "main.go", "agent\n")
	p.write("docs/guide.md", "user\n")
	if changed, err := m.Refresh(t.Context(), "session-1"); err != nil || changed {
		t.Fatalf("Refresh with pending changes = %t, %v", changed, err)
	}
	if got := readIn(t, ws.Path, "main.go"); got != "agent\n" {
		t.Errorf("pending work was replaced by %q", got)
	}
}

func TestRefreshFollowsACommit(t *testing.T) {
	p := newProject(t)
	p.write("wip.txt", "wip\n")
	m := newManager(t)
	ws := open(t, m, p)
	p.git("add", "-A")
	p.git("commit", "--quiet", "-m", "second")
	if changed, err := m.Refresh(t.Context(), "session-1"); err != nil || changed {
		t.Fatalf("Refresh = %t, %v; the files are the same", changed, err)
	}
	if got, want := gitIn(t, ws.Path, "rev-parse", "HEAD"), p.git("rev-parse", "HEAD"); got != want {
		t.Errorf("copy is at %s, want %s", got, want)
	}
	if status := gitIn(t, ws.Path, "status", "--porcelain"); status != "" {
		t.Errorf("copy is not clean after the commit: %q", status)
	}
}

func TestCopySurvivesARestartAndPruning(t *testing.T) {
	p := newProject(t)
	p.write("tracked.secret", "tracked\n")
	p.git("add", "--force", "tracked.secret")
	p.git("commit", "--quiet", "-m", "tracked although ignored")
	root := filepath.Join(t.TempDir(), "workspaces")
	first, err := NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := first.Open(t.Context(), "session-1", p.root)
	if err != nil {
		t.Fatal(err)
	}
	writeIn(t, ws.Path, "main.go", "agent\n")
	// A tracked file git would ignore must not get lost with the index.
	writeIn(t, ws.Path, "old.secret", "ignored\n")
	// Git trusts its index only for files older than the index, so an old
	// time makes the pruned content matter.
	hourAgo := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(ws.Path, "main.go"), hourAgo, hourAgo); err != nil {
		t.Fatal(err)
	}
	digest := changes(t, first).Digest
	p.git("worktree", "prune", "--expire=now")
	p.git("gc", "--quiet", "--prune=now")

	second, err := NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	again, err := second.Open(t.Context(), "session-1", p.root)
	if err != nil {
		t.Fatal(err)
	}
	if again != ws {
		t.Errorf("reopened %+v, want %+v", again, ws)
	}
	if got := changes(t, second).Digest; got != digest {
		t.Errorf("digest after the restart = %q, want %q", got, digest)
	}
	if err := second.Apply(t.Context(), "session-1", digest); err != nil {
		t.Fatal(err)
	}
}

func TestInterruptedApplyIsCompletedByTheNextOne(t *testing.T) {
	p := newProject(t)
	m := newManager(t)
	ws := open(t, m, p)
	writeIn(t, ws.Path, "main.go", "agent\n")
	writeIn(t, ws.Path, "pkg/run.go", "agent\n")
	removeIn(t, ws.Path, "old.txt")
	digest := changes(t, m).Digest
	// What a daemon that died half way leaves behind.
	p.write("main.go", "agent\n")
	removeIn(t, p.root, "old.txt")
	if err := m.Apply(t.Context(), "session-1", digest); err != nil {
		t.Fatal(err)
	}
	sameFiles(t, "project", files(t, p.root), files(t, ws.Path))
}

func TestFailedApplyPutsEverythingBack(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs directory permissions that bind")
	}
	p := newProject(t)
	p.write("sealed/keep.txt", "keep\n")
	m := newManager(t)
	ws := open(t, m, p)
	writeIn(t, ws.Path, "main.go", "agent\n")
	removeIn(t, ws.Path, "old.txt")
	writeIn(t, ws.Path, "added/new.txt", "agent\n")
	writeIn(t, ws.Path, "sealed/keep.txt", "agent\n")
	digest := changes(t, m).Digest
	sealed := filepath.Join(p.root, "sealed")
	if err := os.Chmod(sealed, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sealed, 0o755) })
	before := files(t, p.root)
	if err := m.Apply(t.Context(), "session-1", digest); err == nil {
		t.Fatal("Apply wrote into a read-only directory")
	}
	sameFiles(t, "project", files(t, p.root), before)
	if err := os.Chmod(sealed, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(t.Context(), "session-1", digest); err != nil {
		t.Fatalf("Apply after the directory opened: %v", err)
	}
}

func TestHooksNeverRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hooks are shell scripts")
	}
	p := newProject(t)
	marker := filepath.Join(t.TempDir(), "hook-ran")
	for _, hook := range []string{"post-checkout", "post-index-change", "reference-transaction", "pre-commit"} {
		path := filepath.Join(p.root, ".git", "hooks", hook)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\necho "+hook+" >> '"+marker+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m := newManager(t)
	ws := open(t, m, p)
	writeIn(t, ws.Path, "main.go", "agent\n")
	if err := m.Apply(t.Context(), "session-1", changes(t, m).Digest); err != nil {
		t.Fatal(err)
	}
	p.write("notes.txt", "user\n")
	if _, err := m.Refresh(t.Context(), "session-1"); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(t.Context(), "session-1"); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(marker); err == nil {
		t.Errorf("hooks ran: %s", raw)
	}
}

func TestProjectsThatCannotHaveACopy(t *testing.T) {
	p := newProject(t)
	m := newManager(t)
	plain := t.TempDir()
	if _, err := m.Open(t.Context(), "session-1", plain); !errors.Is(err, ErrNotRepository) {
		t.Errorf("plain directory: %v, want ErrNotRepository", err)
	}
	empty := t.TempDir()
	gitIn(t, empty, "init", "--quiet")
	if _, err := m.Open(t.Context(), "session-1", empty); !errors.Is(err, ErrNoCommits) {
		t.Errorf("repository without a commit: %v, want ErrNoCommits", err)
	}
	if _, err := m.Open(t.Context(), "session-1", filepath.Join(plain, "gone")); err == nil {
		t.Error("a missing directory has a copy")
	}
	if _, err := m.Open(t.Context(), "", p.root); err == nil {
		t.Error("an empty session id has a copy")
	}
	if _, err := m.Changes(t.Context(), "session-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Changes without a copy = %v, want ErrNotFound", err)
	}
}

func TestProjectInsideALargerRepository(t *testing.T) {
	p := newProject(t)
	p.write("apps/web/index.html", "<p>\n")
	m := newManager(t)
	ws, err := m.Open(t.Context(), "session-1", filepath.Join(p.root, "apps", "web"))
	if err != nil {
		t.Fatal(err)
	}
	writeIn(t, ws.Path, "index.html", "<h1>\n")
	got := changes(t, m)
	if len(got.Files) != 1 || got.Files[0].Path != "apps/web/index.html" {
		t.Fatalf("changes = %+v", got.Files)
	}
	if err := m.Apply(t.Context(), "session-1", got.Digest); err != nil {
		t.Fatal(err)
	}
	if got := readIn(t, p.root, "apps/web/index.html"); got != "<h1>\n" {
		t.Errorf("project file = %q", got)
	}
}

func TestNestedRepositories(t *testing.T) {
	p := newProject(t)
	// One the user has, with and without a commit: neither blocks a session.
	for _, name := range []string{"vendor/full", "vendor/empty"} {
		p.write(name+"/readme", "nested\n")
		gitIn(t, filepath.Join(p.root, name), "init", "--quiet")
	}
	full := filepath.Join(p.root, "vendor", "full")
	gitIn(t, full, "add", "-A")
	gitIn(t, full, "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "--quiet", "-m", "x")
	m := newManager(t)
	ws := open(t, m, p)
	if got := changes(t, m); got.Digest != "" {
		t.Fatalf("a nested repository shows up as a change: %+v", got.Files)
	}
	writeIn(t, ws.Path, "main.go", "agent\n")
	if err := m.Apply(t.Context(), "session-1", changes(t, m).Digest); err != nil {
		t.Fatal(err)
	}
	// One the agent makes cannot be reviewed, and the message says where it is.
	writeIn(t, ws.Path, "tool/x", "x\n")
	gitIn(t, filepath.Join(ws.Path, "tool"), "init", "--quiet")
	refusedThenDiscarded(t, m, p, ws, "tool")
}

// refusedThenDiscarded checks a change git cannot carry: the review names it,
// Apply refuses all of the changes and Discard gets rid of it.
func refusedThenDiscarded(t *testing.T, m *Manager, p project, ws Workspace, path string) {
	t.Helper()
	got := changes(t, m)
	if len(got.Files) != 1 || got.Files[0] != (FileChange{Path: path, Status: StatusNested}) {
		t.Fatalf("files = %+v, want only %s as nested", got.Files, path)
	}
	writeIn(t, ws.Path, "main.go", "next to it\n")
	got = changes(t, m)
	before := files(t, p.root)
	err := m.Apply(t.Context(), "session-1", got.Digest)
	if !errors.Is(err, ErrNestedRepository) || !strings.Contains(err.Error(), path) {
		t.Errorf("Apply = %v, want ErrNestedRepository naming %s", err, path)
	}
	sameFiles(t, "project", files(t, p.root), before)
	if moved, err := m.Refresh(t.Context(), "session-1"); moved || err != nil {
		t.Errorf("Refresh = %v, %v, want the pending changes kept", moved, err)
	}
	if err := m.Discard(t.Context(), "session-1", got.Digest); err != nil {
		t.Fatalf("Discard: %v", err)
	}
	if got := changes(t, m); got.Digest != "" {
		t.Errorf("left after Discard: %+v", got.Files)
	}
}

func TestNestedRepositoryWithACommitCanBeDiscarded(t *testing.T) {
	p := newProject(t)
	m := newManager(t)
	ws := open(t, m, p)
	fresh := files(t, ws.Path)
	tool := filepath.Join(ws.Path, "tool")
	writeIn(t, tool, "x", "x\n")
	gitIn(t, tool, "init", "--quiet")
	gitIn(t, tool, "add", "-A")
	gitIn(t, tool, "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "--quiet", "-m", "x")
	refusedThenDiscarded(t, m, p, ws, "tool")
	sameFiles(t, "copy", files(t, ws.Path), fresh)
}

func TestFilesInsideASubmoduleAreReported(t *testing.T) {
	library := newProject(t)
	p := newProject(t)
	p.git("-c", "protocol.file.allow=always", "submodule", "--quiet", "add", library.root, "sub")
	p.git("commit", "--quiet", "-m", "submodule")
	m := newManager(t)
	ws := open(t, m, p)
	if got := changes(t, m); got.Digest != "" {
		t.Fatalf("an untouched submodule is a change: %+v", got.Files)
	}
	fresh := files(t, ws.Path)
	writeIn(t, ws.Path, "sub/agent.txt", "agent\n")
	refusedThenDiscarded(t, m, p, ws, "sub")
	sameFiles(t, "copy", files(t, ws.Path), fresh)

	// Checking the submodule out is no work; editing it is.
	gitIn(t, ws.Path, "-c", "protocol.file.allow=always", "submodule", "--quiet", "update", "--init")
	if got := changes(t, m); got.Digest != "" {
		t.Fatalf("a checked out submodule is a change: %+v", got.Files)
	}
	writeIn(t, ws.Path, "sub/main.go", "agent\n")
	refusedThenDiscarded(t, m, p, ws, "sub")
}

func TestEditsHiddenFromGitAreSeenAndKept(t *testing.T) {
	for _, mark := range []string{"--skip-worktree", "--assume-unchanged"} {
		t.Run(mark, func(t *testing.T) {
			p := newProject(t)
			p.git("update-index", mark, "docs/guide.md")
			p.write("docs/guide.md", "mine\n")
			state := p.gitState()
			m := newManager(t)
			ws := open(t, m, p)
			if got := readIn(t, ws.Path, "docs/guide.md"); got != "mine\n" {
				t.Fatalf("copy = %q, want the user's edit", got)
			}
			// An edit made after the snapshot is a conflict like any other.
			p.write("docs/guide.md", "mine, later\n")
			writeIn(t, ws.Path, "docs/guide.md", "agent\n")
			if err := m.Apply(t.Context(), "session-1", changes(t, m).Digest); !errors.Is(err, ErrConflict) {
				t.Errorf("Apply = %v, want ErrConflict", err)
			}
			if got := readIn(t, p.root, "docs/guide.md"); got != "mine, later\n" {
				t.Errorf("project = %q, the user's edit is lost", got)
			}
			if got := p.gitState(); got != state {
				t.Error("the marks of the project changed")
			}
		})
	}
}

func TestSparseCheckout(t *testing.T) {
	for _, sparseIndex := range []string{"--no-sparse-index", "--sparse-index"} {
		t.Run(sparseIndex, func(t *testing.T) {
			p := newProject(t)
			p.write("web/index.html", "<p>\n")
			p.git("add", "-A")
			p.git("commit", "--quiet", "-m", "web")
			p.git("sparse-checkout", "set", "--cone", sparseIndex, "web")
			if _, err := os.Stat(filepath.Join(p.root, "docs")); err == nil {
				t.Fatal("docs is still checked out")
			}
			m := newManager(t)
			ws := open(t, m, p)
			if got := changes(t, m); got.Digest != "" {
				t.Fatalf("a fresh copy reports changes: %+v", got.Files)
			}
			if got := readIn(t, ws.Path, "docs/guide.md"); got != "guide\n" {
				t.Errorf("copy = %q, want the whole repository", got)
			}
			writeIn(t, ws.Path, "docs/guide.md", "agent\n")
			writeIn(t, ws.Path, "web/index.html", "<h1>\n")
			if err := m.Apply(t.Context(), "session-1", changes(t, m).Digest); err != nil {
				t.Fatal(err)
			}
			for path, want := range map[string]string{"docs/guide.md": "agent\n", "web/index.html": "<h1>\n"} {
				if got := readIn(t, p.root, path); got != want {
					t.Errorf("%s = %q, want %q", path, got, want)
				}
			}
			if got := changes(t, m); got.Digest != "" {
				t.Errorf("changes after Apply: %+v", got.Files)
			}
			if moved, err := m.Refresh(t.Context(), "session-1"); moved || err != nil {
				t.Errorf("Refresh = %v, %v, want nothing to do", moved, err)
			}
		})
	}
}

func TestLineEndingsArriveAsWritten(t *testing.T) {
	for name, prepare := range map[string]func(p project, copyRoot string){
		"attributes of the project": func(p project, _ string) {},
		"attributes of the agent": func(_ project, root string) {
			writeIn(t, root, ".gitattributes", "*.txt text eol=crlf\n")
		},
		"settings of the user": func(p project, _ string) { p.git("config", "core.autocrlf", "true") },
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t)
			if name == "attributes of the project" {
				p.write(".gitattributes", "*.txt text eol=crlf\n")
				p.git("add", "-A")
				p.git("commit", "--quiet", "-m", "attributes")
			}
			m := newManager(t)
			ws := open(t, m, p)
			prepare(p, ws.Path)
			writeIn(t, ws.Path, "old.txt", "one\nthree\n")
			writeIn(t, ws.Path, "new.txt", "a\nb\n")
			writeIn(t, ws.Path, "windows.txt", "a\r\nb\r\n")
			if err := m.Apply(t.Context(), "session-1", changes(t, m).Digest); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{"old.txt", "new.txt", "windows.txt"} {
				if got, want := readIn(t, p.root, path), readIn(t, ws.Path, path); got != want {
					t.Errorf("%s = %q, want %q as in the copy", path, got, want)
				}
			}
		})
	}
}

func TestRenameInCaseOnly(t *testing.T) {
	p := newProject(t)
	m := newManager(t)
	ws := open(t, m, p)
	for _, step := range [][2]string{{"main.go", "Main.go"}, {"docs", "Docs"}} {
		if err := os.Rename(filepath.Join(ws.Path, step[0]), filepath.Join(ws.Path, step[1])); err != nil {
			t.Fatal(err)
		}
	}
	got := changes(t, m)
	var list []string
	for _, file := range got.Files {
		list = append(list, string(file.Status)+" "+file.Path)
	}
	slices.Sort(list)
	want := []string{"added Docs/guide.md", "added Main.go", "deleted docs/guide.md", "deleted main.go"}
	if !slices.Equal(list, want) {
		t.Fatalf("files = %v, want %v", list, want)
	}
	if err := m.Apply(t.Context(), "session-1", got.Digest); err != nil {
		t.Fatal(err)
	}
	sameFiles(t, "project", files(t, p.root), files(t, ws.Path))
	if moved, err := m.Refresh(t.Context(), "session-1"); moved || err != nil {
		t.Errorf("Refresh = %v, %v, want nothing to do", moved, err)
	}
	if got := changes(t, m); got.Digest != "" {
		t.Errorf("changes after Apply: %+v", got.Files)
	}
}

func TestInterruptedOpenIsRepeatedAtOnce(t *testing.T) {
	p := newProject(t)
	m := newManager(t)
	ws := open(t, m, p)
	home := filepath.Dir(ws.Path)
	// What a daemon leaves that died before it wrote the state.
	if err := os.Remove(filepath.Join(home, stateFile)); err != nil {
		t.Fatal(err)
	}
	open(t, m, p)
	// The same, after somebody deleted the directory.
	if err := os.RemoveAll(home); err != nil {
		t.Fatal(err)
	}
	open(t, m, p)
	if got := strings.Count(p.git("worktree", "list"), "\n"); got != 1 {
		t.Errorf("the project knows %d copies, want 1", got)
	}
}

func TestCancelledCallsLeaveNothingHalfDone(t *testing.T) {
	p := newProject(t)
	m := newManager(t)
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.Open(stopped, "session-1", p.root); !errors.Is(err, context.Canceled) {
		t.Fatalf("Open = %v, want context.Canceled", err)
	}
	ws := open(t, m, p)
	writeIn(t, ws.Path, "main.go", "agent\n")
	digest, before := changes(t, m).Digest, files(t, p.root)
	if err := m.Apply(stopped, "session-1", digest); !errors.Is(err, context.Canceled) {
		t.Errorf("Apply = %v, want context.Canceled", err)
	}
	sameFiles(t, "project", files(t, p.root), before)
	if err := m.Apply(t.Context(), "session-1", digest); err != nil {
		t.Errorf("Apply after a cancelled one: %v", err)
	}
}

func TestSessionsOfOneProjectWorkAtTheSameTime(t *testing.T) {
	p := newProject(t)
	m := newManager(t)
	const sessions = 4
	var group sync.WaitGroup
	for i := range sessions {
		group.Go(func() {
			id, path := fmt.Sprintf("session-%d", i), fmt.Sprintf("from-%d.txt", i)
			ws, err := m.Open(t.Context(), id, p.root)
			if err != nil {
				t.Errorf("Open %s: %v", id, err)
				return
			}
			if err := os.WriteFile(filepath.Join(ws.Path, path), []byte(id), 0o644); err != nil {
				t.Error(err)
				return
			}
			got, err := m.Changes(t.Context(), id)
			if err != nil {
				t.Errorf("Changes %s: %v", id, err)
				return
			}
			if err := m.Apply(t.Context(), id, got.Digest); err != nil {
				t.Errorf("Apply %s: %v", id, err)
			}
		})
	}
	group.Wait()
	for i := range sessions {
		if got, want := readIn(t, p.root, fmt.Sprintf("from-%d.txt", i)), fmt.Sprintf("session-%d", i); got != want {
			t.Errorf("file of %s = %q", want, got)
		}
	}
}

func TestLongDiffIsCutButTheListIsComplete(t *testing.T) {
	p := newProject(t)
	m := newManager(t)
	ws := open(t, m, p)
	writeIn(t, ws.Path, "big.txt", strings.Repeat("蜂巢 line\n", 60_000))
	writeIn(t, ws.Path, "zz-last.txt", "last\n")
	got := changes(t, m)
	if !got.Truncated || len(got.Diff) > maxDiffBytes || !strings.HasSuffix(got.Diff, "\n") {
		t.Errorf("diff of %d bytes, truncated %t", len(got.Diff), got.Truncated)
	}
	if len(got.Files) != 2 || got.Files[1].Path != "zz-last.txt" {
		t.Errorf("files = %+v", got.Files)
	}
	if err := m.Apply(t.Context(), "session-1", got.Digest); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal([]byte(readIn(t, p.root, "big.txt")), []byte(readIn(t, ws.Path, "big.txt"))) {
		t.Error("the long file was not applied in full")
	}
}

func TestDisplaySettingsOfTheUserDoNotReachTheDiff(t *testing.T) {
	p := newProject(t)
	for key, value := range map[string]string{
		"color.ui": "always", "diff.noprefix": "true", "diff.external": "false", "diff.mnemonicPrefix": "true",
		"core.quotePath": "true", "core.splitIndex": "true", "status.showUntrackedFiles": "no",
	} {
		p.git("config", key, value)
	}
	m := newManager(t)
	ws := open(t, m, p)
	writeIn(t, ws.Path, "名.txt", "x\n")
	got := changes(t, m)
	if !strings.HasPrefix(got.Diff, "diff --git a/名.txt b/名.txt\n") {
		t.Errorf("diff = %q", got.Diff)
	}
}

func TestInheritedGitVariablesDoNotRedirectASnapshot(t *testing.T) {
	p, other := newProject(t), newProject(t)
	m := newManager(t)
	t.Setenv("GIT_DIR", filepath.Join(other.root, ".git"))
	t.Setenv("GIT_WORK_TREE", other.root)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other.root, ".git", "index"))
	p.write("only-here.txt", "x\n")
	ws := open(t, m, p)
	if got := readIn(t, ws.Path, "only-here.txt"); got != "x\n" {
		t.Errorf("the copy comes from another repository: %q", got)
	}
}

func TestRemoveLeavesNothingBehind(t *testing.T) {
	p := newProject(t)
	m := newManager(t)
	ws := open(t, m, p)
	if err := m.Remove(t.Context(), "session-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ws.Path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the copy is still there: %v", err)
	}
	if list := p.git("worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 1 {
		t.Errorf("git still lists the copy: %s", list)
	}
	if err := m.Remove(t.Context(), "session-1"); err != nil {
		t.Errorf("second Remove = %v", err)
	}
}

func TestSessionIDsStayInsideTheRoot(t *testing.T) {
	p := newProject(t)
	m := newManager(t)
	for _, id := range []string{"../escape", "a/b", "..", hooksDir, strings.Repeat("x", 200), "會話"} {
		ws, err := m.Open(t.Context(), id, p.root)
		if err != nil {
			t.Fatalf("Open(%q): %v", id, err)
		}
		relative, err := filepath.Rel(m.root, ws.Path)
		if err != nil || strings.HasPrefix(relative, "..") {
			t.Errorf("Open(%q) works in %s, outside %s", id, ws.Path, m.root)
		}
		if err := m.Remove(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(m.git.hooks); err != nil {
		t.Errorf("the empty hooks directory is gone: %v", err)
	}
}

// entryNames lists the names in the root of a project as the disk spells them.
func entryNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestFailedApplyRestoresTheSpellingOfNames(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs directory permissions that bind")
	}
	p := newProject(t)
	p.write("sealed/keep.txt", "keep\n")
	m := newManager(t)
	ws := open(t, m, p)
	for _, step := range [][2]string{{"main.go", "Main.go"}, {"docs", "Docs"}} {
		if err := os.Rename(filepath.Join(ws.Path, step[0]), filepath.Join(ws.Path, step[1])); err != nil {
			t.Fatal(err)
		}
	}
	writeIn(t, ws.Path, "sealed/keep.txt", "agent\n")
	digest := changes(t, m).Digest
	sealed := filepath.Join(p.root, "sealed")
	if err := os.Chmod(sealed, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sealed, 0o755) })
	names, before := entryNames(t, p.root), files(t, p.root)
	err := m.Apply(t.Context(), "session-1", digest)
	if err == nil {
		t.Fatal("Apply wrote into a read-only directory")
	}
	if strings.Contains(err.Error(), "could not be put back") {
		t.Errorf("Apply = %v, but everything was put back", err)
	}
	if got := entryNames(t, p.root); !slices.Equal(got, names) {
		t.Errorf("project = %v, want %v", got, names)
	}
	sameFiles(t, "project", files(t, p.root), before)
}

func TestDeletionsOutsideASparseCheckoutAreRefused(t *testing.T) {
	for name, edit := range map[string]func(t *testing.T, root string){
		"deleted": func(t *testing.T, root string) { removeIn(t, root, "docs/guide.md") },
		"renamed": func(t *testing.T, root string) {
			if err := os.Rename(filepath.Join(root, "docs", "guide.md"), filepath.Join(root, "docs", "manual.md")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t)
			p.write("web/index.html", "<p>\n")
			p.git("add", "-A")
			p.git("commit", "--quiet", "-m", "web")
			p.git("sparse-checkout", "set", "--cone", "web")
			m := newManager(t)
			ws := open(t, m, p)
			edit(t, ws.Path)
			writeIn(t, ws.Path, "web/index.html", "<h1>\n")
			got := changes(t, m)
			before := files(t, p.root)
			err := m.Apply(t.Context(), "session-1", got.Digest)
			if !errors.Is(err, ErrOutsideCheckout) || !strings.Contains(err.Error(), "docs/guide.md") {
				t.Fatalf("Apply = %v, want ErrOutsideCheckout naming docs/guide.md", err)
			}
			sameFiles(t, "project", files(t, p.root), before)
			// The way out the message names.
			p.git("sparse-checkout", "add", "docs")
			if err := m.Apply(t.Context(), "session-1", got.Digest); err != nil {
				t.Fatal(err)
			}
			if moved, err := m.Refresh(t.Context(), "session-1"); moved || err != nil {
				t.Errorf("Refresh = %v, %v, want nothing to do", moved, err)
			}
			if _, err := os.Lstat(filepath.Join(ws.Path, "docs", "guide.md")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the deleted file came back: %v", err)
			}
		})
	}
}

// What reaches the project is checked itself: the copy can change between any
// two looks at it, and change back.
func TestStagedFilesAreTheReviewedOnes(t *testing.T) {
	p := newProject(t)
	p.write(".gitattributes", "*.txt text eol=crlf\n")
	m := newManager(t)
	ws := open(t, m, p)
	writeIn(t, ws.Path, "big.bin", "A\x00")
	writeIn(t, ws.Path, "old.txt", "reviewed\n")
	if err := os.Chmod(filepath.Join(ws.Path, "main.go"), 0o755); err != nil {
		t.Fatal(err)
	}
	home, st, err := m.load("session-1")
	if err != nil {
		t.Fatal(err)
	}
	now, err := m.snapshotCopy(t.Context(), home, st)
	if err != nil {
		t.Fatal(err)
	}
	deltas, err := m.compare(t.Context(), st.Tree, st.Base, now.tree)
	if err != nil {
		t.Fatal(err)
	}
	stage := func() error {
		scratch := t.TempDir()
		return m.stage(t.Context(), scratch, filepath.Join(scratch, "staged"), st, now.tree, deltas)
	}
	if err := stage(); err != nil {
		t.Fatalf("the reviewed files: %v", err)
	}
	for path, content := range map[string]string{"big.bin": "B\x00", "old.txt": "unread\n"} {
		reviewed := readIn(t, ws.Path, path)
		writeIn(t, ws.Path, path, content)
		if err := stage(); !errors.Is(err, ErrStale) {
			t.Errorf("%s changed after the review: %v, want ErrStale", path, err)
		}
		writeIn(t, ws.Path, path, reviewed)
	}
}

func TestALockOfAKilledGitDoesNotBlockTheSession(t *testing.T) {
	p := newProject(t)
	m := newManager(t)
	ws := open(t, m, p)
	home, _, err := m.load("session-1")
	if err != nil {
		t.Fatal(err)
	}
	lock := func() { writeIn(t, home, indexFile+".lock", "") }
	writeIn(t, ws.Path, "main.go", "agent\n")
	lock()
	digest := changes(t, m).Digest
	lock()
	if err := m.Discard(t.Context(), "session-1", digest); err != nil {
		t.Fatalf("Discard: %v", err)
	}
	p.write("main.go", "user\n")
	lock()
	if moved, err := m.Refresh(t.Context(), "session-1"); !moved || err != nil {
		t.Fatalf("Refresh = %v, %v", moved, err)
	}
	writeIn(t, ws.Path, "main.go", "agent\n")
	digest = changes(t, m).Digest
	lock()
	if err := m.Apply(t.Context(), "session-1", digest); err != nil {
		t.Fatalf("Apply: %v", err)
	}
}

func TestLeftoversOfADeadDaemonAreSwept(t *testing.T) {
	p := newProject(t)
	m := newManager(t)
	ws := open(t, m, p)
	home, _, err := m.load("session-1")
	if err != nil {
		t.Fatal(err)
	}
	writeIn(t, home, snapshotPrefix+"1/index", "x")
	writeIn(t, home, applyPrefix+"1/staged/main.go", "x")
	open(t, m, p)
	for _, name := range entryNames(t, home) {
		if strings.HasPrefix(name, snapshotPrefix) || strings.HasPrefix(name, applyPrefix) {
			t.Errorf("%s is still there", name)
		}
	}
	writeIn(t, ws.Path, "docs/guide.md", "agent\n")
	digest := changes(t, m).Digest
	p.write("docs/"+scratchPrefix+"1/new", "half\n")
	if err := m.Apply(t.Context(), "session-1", digest); err != nil {
		t.Fatal(err)
	}
	if got := entryNames(t, filepath.Join(p.root, "docs")); !slices.Equal(got, []string{"guide.md"}) {
		t.Errorf("docs = %v, want only the guide", got)
	}
}

func TestNestedRepositoryWithALineBreakInItsName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("such names do not exist here")
	}
	p := newProject(t)
	m := newManager(t)
	ws := open(t, m, p)
	name := "line\nerror: break"
	writeIn(t, ws.Path, name+"/x", "x\n")
	gitIn(t, filepath.Join(ws.Path, name), "init", "--quiet")
	refusedThenDiscarded(t, m, p, ws, name)
}

func TestLinksWhoseNamesDifferInCaseAreTwoFiles(t *testing.T) {
	p := newProject(t)
	m := newManager(t)
	ws := open(t, m, p)
	if err := os.Link(filepath.Join(ws.Path, "main.go"), filepath.Join(ws.Path, "Main.go")); err != nil {
		t.Skipf("the file system has one name for both: %v", err)
	}
	got := changes(t, m)
	if len(got.Files) != 1 || got.Files[0].Path != "Main.go" || got.Files[0].Status != StatusAdded {
		t.Fatalf("files = %+v, want Main.go added", got.Files)
	}
	if err := m.Apply(t.Context(), "session-1", got.Digest); err != nil {
		t.Fatal(err)
	}
	sameFiles(t, "project", files(t, p.root), files(t, ws.Path))
}
