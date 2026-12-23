package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testGit returns a git runner that ignores the host git configuration, so the
// tests stay hermetic and never touch a real repository or the network.
func testGit(t *testing.T) GitRunner {
	t.Helper()
	home := t.TempDir()
	configPath := filepath.Join(home, "gitconfig")
	if err := os.WriteFile(configPath, []byte("[init]\n\tdefaultBranch = main\n"), 0o600); err != nil {
		t.Fatalf("write test git config: %v", err)
	}
	return CLIGit{Env: []string{
		"HOME=" + home,
		"GIT_CONFIG_GLOBAL=" + configPath,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
	}}
}

// mustGit runs git and fails the test when the command exits non-zero.
func mustGit(t *testing.T, git GitRunner, dir string, args ...string) string {
	t.Helper()
	res, err := git.Run(context.Background(), dir, args...)
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(res.Stdout)
}

// tryGit runs git and reports the failure to the caller.
func tryGit(t *testing.T, git GitRunner, dir string, args ...string) (string, error) {
	t.Helper()
	res, err := git.Run(context.Background(), dir, args...)
	return strings.TrimSpace(res.Stdout), err
}

// writeFile writes a test fixture file and creates parent directories.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("create directory for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// dirExists reports whether path is an existing directory.
func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// testRepo is a working clone with one commit pushed to a local bare remote.
type testRepo struct {
	work string
	bare string
	git  GitRunner
}

// newTestRepo creates a bare remote plus a clone that carries one seeded
// commit. Everything lives under t.TempDir().
func newTestRepo(t *testing.T) testRepo {
	t.Helper()
	git := testGit(t)
	base := t.TempDir()

	bare := filepath.Join(base, "remote.git")
	if err := os.MkdirAll(bare, 0o750); err != nil {
		t.Fatalf("create bare remote directory: %v", err)
	}
	mustGit(t, git, bare, "init", "--bare", "--initial-branch=main", ".")

	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o750); err != nil {
		t.Fatalf("create work directory: %v", err)
	}
	mustGit(t, git, work, "init", "--initial-branch=main", ".")
	mustGit(t, git, work, "config", "user.name", "Test Author")
	mustGit(t, git, work, "config", "user.email", "author@example.com")
	mustGit(t, git, work, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(work, "README.md"), "# demo\n")
	mustGit(t, git, work, "add", "--", "README.md")
	mustGit(t, git, work, "commit", "-m", "chore: seed repository")
	mustGit(t, git, work, "remote", "add", "origin", bare)
	mustGit(t, git, work, "push", "--set-upstream", "origin", "main")
	// A clone records the remote default branch in refs/remotes/<remote>/HEAD,
	// so publishing with an explicit base branch can protect that default
	// without asking the remote.
	mustGit(t, git, work, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")

	return testRepo{work: work, bare: bare, git: git}
}

// head reports the commit a checkout currently points at.
func (r testRepo) head(t *testing.T, dir string) string {
	t.Helper()
	return mustGit(t, r.git, dir, "rev-parse", "HEAD")
}

// branch reports the branch a checkout currently has checked out.
func (r testRepo) branch(t *testing.T, dir string) string {
	t.Helper()
	return mustGit(t, r.git, dir, "rev-parse", "--abbrev-ref", "HEAD")
}

// remoteRef reports the commit a ref points at in the bare remote, or an empty
// string when the ref does not exist.
func (r testRepo) remoteRef(t *testing.T, ref string) string {
	t.Helper()
	out, err := tryGit(t, r.git, r.bare, "rev-parse", "--verify", ref)
	if err != nil {
		return ""
	}
	return out
}
