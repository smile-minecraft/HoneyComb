package sessionworktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// warmProbe reports whether the file system of root can clone a folder without
// copying its bytes, so a test on a file system that cannot tells a folder that
// was skipped for that reason apart from a clone that broke.
func warmProbe(t *testing.T, root string) bool {
	t.Helper()
	dir, err := os.MkdirTemp(root, ".warm-probe-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	from := filepath.Join(dir, "from")
	if err := os.MkdirAll(filepath.Join(from, "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(from, "inner", "probe.txt"), []byte("probe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = cloneTree(from, filepath.Join(dir, "to"))
	switch {
	case err == nil:
		return true
	case errors.Is(err, errCloneUnsupported):
		return false
	default:
		t.Fatalf("clone a probe folder in %s: %v", root, err)
		return false
	}
}

// warmContains reports whether list names folder.
func warmContains(list []string, folder string) bool {
	for _, name := range list {
		if name == folder {
			return true
		}
	}
	return false
}

// warmDeps writes a project folder with a node_modules and a .venv folder that
// git ignores, and returns the project folder and a fresh working copy of it.
func warmDeps(t *testing.T, files map[string]string) (Git, string, Copy) {
	t.Helper()
	git := testGit(t)
	repo := newRepo(t, map[string]string{
		".gitignore":   "node_modules/\n.venv/\n",
		"src/index.ts": "export const roses = 1\n",
	})
	writeFiles(t, repo, files)
	made := create(t, git, Request{
		Project:   repo,
		Folder:    filepath.Join(t.TempDir(), "copy"),
		Title:     "Roses",
		SessionID: "session-warm",
	})
	return git, repo, made
}

func TestWarmDependenciesClonesDependencyFolders(t *testing.T) {
	git, repo, made := warmDeps(t, map[string]string{
		"node_modules/roses/package.json": "{\"name\":\"roses\"}\n",
		"node_modules/roses/index.js":     "module.exports = 1\n",
		".venv/lib/roses.py":              "ROSES = 1\n",
	})
	ctx := context.Background()

	report, err := WarmDependencies(ctx, git, repo, made.Root, nil)
	if err != nil {
		t.Fatalf("WarmDependencies() error = %v", err)
	}
	if !warmContains(report.Cloned, "node_modules") {
		if !warmProbe(t, made.Root) {
			t.Skipf("the file system of %s cannot clone a folder without copying it: %+v", made.Root, report)
		}
		t.Fatalf("report = %+v, want node_modules cloned", report)
	}
	if !warmContains(report.Cloned, ".venv") {
		t.Fatalf("report = %+v, want .venv cloned", report)
	}
	if len(report.Skipped) != 0 {
		t.Errorf("skipped = %v, want nothing skipped", report.Skipped)
	}

	// The copy holds what the project folder holds, file for file.
	cloned := filepath.Join(made.Root, "node_modules", "roses", "index.js")
	if got := readFile(t, cloned); got != "module.exports = 1\n" {
		t.Errorf("cloned file = %q", got)
	}
	if got := readFile(t, filepath.Join(made.Root, ".venv", "lib", "roses.py")); got != "ROSES = 1\n" {
		t.Errorf("cloned file = %q", got)
	}

	// A clone is a copy-on-write clone: writing in the copy leaves the project
	// folder as it was.
	if err := os.WriteFile(cloned, []byte("module.exports = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, cloned); got != "module.exports = 2\n" {
		t.Errorf("changed file in the copy = %q", got)
	}
	if got := readFile(t, filepath.Join(repo, "node_modules", "roses", "index.js")); got != "module.exports = 1\n" {
		t.Errorf("the project folder changed with the copy: %q", got)
	}

	// The copy is as clean as git left it: a warm-up adds nothing git sees.
	if got := runGit(t, made.Root, "status", "--porcelain"); got != "" {
		t.Errorf("a warmed copy is dirty: %q", got)
	}
	verdict, err := Assess(ctx, git, made)
	if err != nil {
		t.Fatalf("Assess() error = %v", err)
	}
	if verdict.Dirty || verdict.Untracked {
		t.Errorf("verdict = %+v, want Dirty and Untracked false", verdict)
	}
}

func TestWarmDependenciesLeavesAFolderGitDoesNotIgnore(t *testing.T) {
	git, repo, made := warmDeps(t, map[string]string{
		"node_modules/roses/index.js": "module.exports = 1\n",
		"vendor/roses.go":             "package roses\n",
	})
	ctx := context.Background()

	report, err := WarmDependencies(ctx, git, repo, made.Root, []string{"vendor"})
	if err != nil {
		t.Fatalf("WarmDependencies() error = %v", err)
	}
	if len(report.Cloned) != 0 || !warmContains(report.Skipped, "vendor") {
		t.Fatalf("report = %+v, want vendor skipped", report)
	}
	if _, err := os.Lstat(filepath.Join(made.Root, "vendor")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy holds a folder git does not ignore: %v", err)
	}
	if got := runGit(t, made.Root, "status", "--porcelain"); got != "" {
		t.Errorf("the copy is dirty: %q", got)
	}
}

func TestWarmDependenciesLeavesALinkedFolder(t *testing.T) {
	git, repo, made := warmDeps(t, map[string]string{
		"node_modules/roses/index.js": "module.exports = 1\n",
	})
	// The project folder holds a link by the name of a dependency folder: what
	// it points at is not a folder of the project, so nothing of it may reach
	// the copy.
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	writeFiles(t, elsewhere, map[string]string{"roses/index.js": "module.exports = 9\n"})
	linked := filepath.Join(repo, "node_modules")
	if err := os.RemoveAll(linked); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, linked); err != nil {
		t.Skipf("this computer cannot make a link: %v", err)
	}

	report, err := WarmDependencies(context.Background(), git, repo, made.Root, []string{"node_modules"})
	if err != nil {
		t.Fatalf("WarmDependencies() error = %v", err)
	}
	if len(report.Cloned) != 0 || !warmContains(report.Skipped, "node_modules") {
		t.Fatalf("report = %+v, want node_modules skipped", report)
	}
	if _, err := os.Lstat(filepath.Join(made.Root, "node_modules")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy holds what a link points at: %v", err)
	}
}

func TestWarmDependenciesLeavesAFolderTheCopyAlreadyHas(t *testing.T) {
	git, repo, made := warmDeps(t, map[string]string{
		"node_modules/roses/index.js": "module.exports = 1\n",
	})
	installed := filepath.Join(made.Root, "node_modules")
	writeFiles(t, made.Root, map[string]string{"node_modules/roses/index.js": "module.exports = 7\n"})

	report, err := WarmDependencies(context.Background(), git, repo, made.Root, []string{"node_modules"})
	if err != nil {
		t.Fatalf("WarmDependencies() error = %v", err)
	}
	if len(report.Cloned) != 0 || !warmContains(report.Skipped, "node_modules") {
		t.Fatalf("report = %+v, want node_modules skipped", report)
	}
	// What the copy installed is its own: the warm-up did not write over it.
	if got := readFile(t, filepath.Join(installed, "roses", "index.js")); got != "module.exports = 7\n" {
		t.Errorf("the folder of the copy changed: %q", got)
	}
}

func TestWarmDependenciesLeavesAFolderTheProjectDoesNotHave(t *testing.T) {
	git, repo, made := warmDeps(t, map[string]string{
		"node_modules/roses/index.js": "module.exports = 1\n",
	})

	report, err := WarmDependencies(context.Background(), git, repo, made.Root, nil)
	if err != nil {
		t.Fatalf("WarmDependencies() error = %v", err)
	}
	if !warmContains(report.Skipped, ".venv") {
		t.Fatalf("report = %+v, want .venv skipped", report)
	}
	if _, err := os.Lstat(filepath.Join(made.Root, ".venv")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy holds a folder the project folder does not have: %v", err)
	}
}

func TestWarmDependenciesRefusesNamesThatLeaveTheTrees(t *testing.T) {
	git, repo, made := warmDeps(t, map[string]string{
		"node_modules/roses/index.js": "module.exports = 1\n",
	})
	outside := filepath.Join(t.TempDir(), "outside")
	writeFiles(t, outside, map[string]string{"secret.txt": "kept\n"})
	// A name of the list is data: one that climbs out of the trees names no
	// dependency folder of the project.
	names := []string{"", ".", "..", "../outside", "/etc", strings.Join([]string{"node_modules", "..", "..", "outside"}, "/")}

	report, err := WarmDependencies(context.Background(), git, repo, made.Root, names)
	if err != nil {
		t.Fatalf("WarmDependencies() error = %v", err)
	}
	if len(report.Cloned) != 0 {
		t.Fatalf("report = %+v, want nothing cloned", report)
	}
	for _, name := range names {
		if !warmContains(report.Skipped, strings.TrimSpace(name)) {
			t.Errorf("report = %+v, want %q skipped", report, name)
		}
	}
	if _, err := os.Lstat(filepath.Join(made.Root, "..", "outside")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the warm-up wrote outside the copy: %v", err)
	}
}
