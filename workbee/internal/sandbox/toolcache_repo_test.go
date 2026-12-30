package sandbox

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// legacyToolCacheProjectKey reproduces the cache directory name that a plain
// directory produced before linked worktrees were normalized. Tests pin it so
// a main repository and every non-git directory keep their existing cache.
func legacyToolCacheProjectKey(worktreeRoot string) string {
	sum := sha256.Sum256([]byte(worktreeRoot))
	base := filepath.Base(worktreeRoot)
	var b strings.Builder
	for i := 0; i < len(base) && b.Len() < 24; i++ {
		c := base[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	name := strings.Trim(b.String(), "._-")
	if name == "" {
		name = "project"
	}
	return name + "-" + hex.EncodeToString(sum[:])[:toolCacheHashLen]
}

// toolCacheTestGitEnv keeps the git invocations of these tests hermetic: they
// ignore the host git configuration and never touch the network.
func toolCacheTestGitEnv(t *testing.T) []string {
	t.Helper()
	home := t.TempDir()
	configPath := filepath.Join(home, "gitconfig")
	config := "[init]\n\tdefaultBranch = main\n[user]\n\tname = Test Author\n\temail = author@example.com\n[commit]\n\tgpgsign = false\n"
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatalf("write test git config: %v", err)
	}
	return []string{
		"HOME=" + home,
		"GIT_CONFIG_GLOBAL=" + configPath,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
	}
}

func runToolCacheTestGit(t *testing.T, env []string, dir string, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is required to create linked worktrees: %v", err)
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// toolCacheTestRepo is a real git repository with one commit, used to create
// linked worktrees the same way the pool does.
type toolCacheTestRepo struct {
	main   string
	gitEnv []string
}

func newToolCacheTestRepo(t *testing.T) toolCacheTestRepo {
	t.Helper()
	env := toolCacheTestGitEnv(t)
	main := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(main, 0o750); err != nil {
		t.Fatalf("create repository directory: %v", err)
	}
	runToolCacheTestGit(t, env, main, "init", "--initial-branch=main", ".")
	if err := os.WriteFile(filepath.Join(main, "README.md"), []byte("# demo\n"), 0o600); err != nil {
		t.Fatalf("write seed file: %v", err)
	}
	runToolCacheTestGit(t, env, main, "add", "--", "README.md")
	runToolCacheTestGit(t, env, main, "commit", "-m", "chore: seed repository")
	return toolCacheTestRepo{main: main, gitEnv: env}
}

func (r toolCacheTestRepo) addWorktree(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	runToolCacheTestGit(t, r.gitEnv, r.main, "worktree", "add", "--detach", path, "HEAD")
	return path
}

func newToolCacheRepoRunner(t *testing.T, worktree, cacheRoot string) *Runner {
	t.Helper()
	runner, err := NewRunner(Config{Policy: Policy{
		Role:           RoleWorker,
		WorktreeRoot:   worktree,
		ToolCacheRoot:  cacheRoot,
		ScopePaths:     []string{"**"},
		AllowedPresets: []string{"echo"},
		MaxOutputBytes: DefaultMaxOutputBytes,
		SpillDir:       t.TempDir(),
		DefaultTimeout: 5 * time.Second,
	}})
	if err != nil {
		t.Fatalf("NewRunner(%s): %v", worktree, err)
	}
	return runner
}

func mustCanonicalToolCacheRoot(t *testing.T, cacheRoot string) string {
	t.Helper()
	canonical, err := canonicalToolCacheRoot(cacheRoot, false)
	if err != nil {
		t.Fatalf("canonicalToolCacheRoot: %v", err)
	}
	return canonical
}

// TestToolCacheSharedAcrossLinkedWorktrees pins the shared compile cache: the
// main worktree and every linked worktree of one repository must resolve to the
// same project cache directory, so GOCACHE, CARGO_TARGET_DIR and the package
// caches are shared instead of duplicated.
func TestToolCacheSharedAcrossLinkedWorktrees(t *testing.T) {
	t.Setenv("GOMODCACHE", "/host/go/pkg/mod")
	t.Setenv("CARGO_HOME", "/host/cargo-home")
	repo := newToolCacheTestRepo(t)
	wtOne := repo.addWorktree(t, "wt-one")
	wtTwo := repo.addWorktree(t, "wt-two")
	cacheRoot := t.TempDir()

	roots := []string{repo.main, wtOne, wtTwo}
	runners := make([]*Runner, 0, len(roots))
	for _, root := range roots {
		runner := newToolCacheRepoRunner(t, root, cacheRoot)
		t.Cleanup(func() { _ = runner.Close() })
		runners = append(runners, runner)
	}

	canonicalMain, err := canonicalRoot(repo.main)
	if err != nil {
		t.Fatalf("canonicalRoot: %v", err)
	}
	canonicalCacheRoot := mustCanonicalToolCacheRoot(t, cacheRoot)
	// The main worktree keeps the cache directory name it had before, so an
	// existing warm cache is reused by every linked worktree.
	wantProjectDir := filepath.Join(canonicalCacheRoot, legacyToolCacheProjectKey(canonicalMain))

	var wantGocache, wantCargo, wantBun, wantUV string
	for i, runner := range runners {
		if runner.cache == nil {
			t.Fatalf("runner %d has no tool cache", i)
		}
		if runner.cache.projectDir != wantProjectDir {
			t.Errorf("runner %d project dir = %s, want shared %s", i, runner.cache.projectDir, wantProjectDir)
		}
		env := envValues(t, runner.buildEnv(nil))
		if i == 0 {
			wantGocache = env["GOCACHE"]
			wantCargo = env["CARGO_TARGET_DIR"]
			wantBun = env["BUN_INSTALL_CACHE_DIR"]
			wantUV = env["UV_CACHE_DIR"]
			continue
		}
		if env["GOCACHE"] != wantGocache {
			t.Errorf("runner %d GOCACHE = %q, want shared %q", i, env["GOCACHE"], wantGocache)
		}
		if env["CARGO_TARGET_DIR"] != wantCargo {
			t.Errorf("runner %d CARGO_TARGET_DIR = %q, want shared %q", i, env["CARGO_TARGET_DIR"], wantCargo)
		}
		if env["BUN_INSTALL_CACHE_DIR"] != wantBun {
			t.Errorf("runner %d BUN_INSTALL_CACHE_DIR = %q, want shared %q", i, env["BUN_INSTALL_CACHE_DIR"], wantBun)
		}
		if env["UV_CACHE_DIR"] != wantUV {
			t.Errorf("runner %d UV_CACHE_DIR = %q, want shared %q", i, env["UV_CACHE_DIR"], wantUV)
		}
		if env["GOMODCACHE"] != "/host/go/pkg/mod" {
			t.Errorf("runner %d GOMODCACHE = %q, want unchanged read-only source", i, env["GOMODCACHE"])
		}
		if env["CARGO_HOME"] != "/host/cargo-home" {
			t.Errorf("runner %d CARGO_HOME = %q, want unchanged", i, env["CARGO_HOME"])
		}
	}
}

// TestToolCacheLinkedWorktreeWithoutCommondirFile checks the layout fallback:
// when the worktree git directory has no commondir file, the shared key is
// still derived from <commonGitDir>/worktrees/<name>.
func TestToolCacheLinkedWorktreeWithoutCommondirFile(t *testing.T) {
	repo := newToolCacheTestRepo(t)
	wt := repo.addWorktree(t, "wt-no-commondir")
	cacheRoot := t.TempDir()

	gitDir, ok := toolCacheTestLinkedGitDir(t, wt)
	if !ok {
		t.Fatalf("%s/.git does not point at a worktree git directory", wt)
	}
	if err := os.Remove(filepath.Join(gitDir, "commondir")); err != nil {
		t.Fatalf("remove commondir: %v", err)
	}

	mainRunner := newToolCacheRepoRunner(t, repo.main, cacheRoot)
	t.Cleanup(func() { _ = mainRunner.Close() })
	wtRunner := newToolCacheRepoRunner(t, wt, cacheRoot)
	t.Cleanup(func() { _ = wtRunner.Close() })

	if wtRunner.cache.projectDir != mainRunner.cache.projectDir {
		t.Fatalf("linked worktree project dir = %s, want shared %s", wtRunner.cache.projectDir, mainRunner.cache.projectDir)
	}
	mainEnv := envValues(t, mainRunner.buildEnv(nil))
	wtEnv := envValues(t, wtRunner.buildEnv(nil))
	if wtEnv["GOCACHE"] != mainEnv["GOCACHE"] {
		t.Errorf("GOCACHE = %q, want shared %q", wtEnv["GOCACHE"], mainEnv["GOCACHE"])
	}
}

func toolCacheTestLinkedGitDir(t *testing.T, worktree string) (string, bool) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(worktree, ".git"))
	if err != nil {
		return "", false
	}
	line := strings.TrimSpace(string(data))
	if i := strings.IndexAny(line, "\r\n"); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	target, ok := strings.CutPrefix(line, "gitdir:")
	if !ok {
		return "", false
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return "", false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(worktree, target)
	}
	return filepath.Clean(target), true
}

// TestToolCacheSharedLockProtectsLinkedWorktreeCache covers the shared flock:
// two live linked worktree runners hold the same project lock, so closing one
// of them must not let a prune delete the cache the other still uses.
func TestToolCacheSharedLockProtectsLinkedWorktreeCache(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("flock is only implemented on darwin and linux")
	}
	repo := newToolCacheTestRepo(t)
	wtOne := repo.addWorktree(t, "wt-lock-one")
	wtTwo := repo.addWorktree(t, "wt-lock-two")
	cacheRoot := t.TempDir()

	runnerA := newToolCacheRepoRunner(t, wtOne, cacheRoot)
	runnerB := newToolCacheRepoRunner(t, wtTwo, cacheRoot)
	t.Cleanup(func() {
		_ = runnerA.Close()
		_ = runnerB.Close()
	})
	if runnerA.cache == nil || runnerB.cache == nil {
		t.Fatal("linked worktree runners must prepare a tool cache")
	}
	projectDir := runnerA.cache.projectDir
	if runnerB.cache.projectDir != projectDir {
		t.Fatalf("second linked worktree project dir = %s, want shared %s", runnerB.cache.projectDir, projectDir)
	}

	canonicalCacheRoot := mustCanonicalToolCacheRoot(t, cacheRoot)
	now := time.Now()
	// Age the shared cache so the next prune scan considers it stale.
	lastUsed := now.Add(-30 * 24 * time.Hour).UTC().Format(time.RFC3339Nano)
	if err := os.WriteFile(filepath.Join(projectDir, toolCacheLastUsedName), []byte(lastUsed), 0o600); err != nil {
		t.Fatalf("age shared cache: %v", err)
	}
	pruneToolCache(canonicalCacheRoot, now, toolCacheTTL, toolCacheMaxBytes)
	if _, err := os.Stat(projectDir); err != nil {
		t.Fatalf("shared cache removed while two linked worktrees hold the lock: %v", err)
	}

	if err := runnerA.Close(); err != nil {
		t.Fatalf("close first runner: %v", err)
	}
	if err := runnerB.cache.verify(); err != nil {
		t.Fatalf("remaining runner lost its cache after the first closed: %v", err)
	}
	pruneToolCache(canonicalCacheRoot, now.Add(toolCachePruneInterval+time.Minute), toolCacheTTL, toolCacheMaxBytes)
	if _, err := os.Stat(projectDir); err != nil {
		t.Fatalf("shared cache removed while one linked worktree still holds the lock: %v", err)
	}

	if err := runnerB.Close(); err != nil {
		t.Fatalf("close last runner: %v", err)
	}
	pruneToolCache(canonicalCacheRoot, now.Add(2*toolCachePruneInterval+2*time.Minute), toolCacheTTL, toolCacheMaxBytes)
	if _, err := os.Stat(projectDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale shared cache should be pruned once no worktree holds the lock, stat err = %v", err)
	}
}

// TestToolCacheUnsafeGitFileFallsBackToIndependentKey keeps a corrupt or
// hostile .git pointer from collapsing a directory onto another repository's
// cache: every case must fall back to its own key and leave the worktree alone.
func TestToolCacheUnsafeGitFileFallsBackToIndependentKey(t *testing.T) {
	repo := newToolCacheTestRepo(t)
	cacheRoot := t.TempDir()
	canonicalCacheRoot := mustCanonicalToolCacheRoot(t, cacheRoot)

	mainRunner := newToolCacheRepoRunner(t, repo.main, cacheRoot)
	t.Cleanup(func() { _ = mainRunner.Close() })
	mainProjectDir := mainRunner.cache.projectDir

	notADir := filepath.Join(t.TempDir(), "plain-file")
	if err := os.WriteFile(notADir, []byte("not a directory\n"), 0o600); err != nil {
		t.Fatalf("write plain file: %v", err)
	}
	outsideDir := t.TempDir()

	cases := []struct {
		name    string
		content string
	}{
		{name: "garbage", content: "not a gitdir pointer\n"},
		{name: "empty", content: ""},
		{name: "missing target", content: "gitdir: " + filepath.Join(t.TempDir(), "gone") + "\n"},
		{name: "target is a file", content: "gitdir: " + notADir + "\n"},
		{name: "target is a plain git directory", content: "gitdir: " + filepath.Join(repo.main, ".git") + "\n"},
		{name: "filesystem root", content: "gitdir: " + string(filepath.Separator) + "\n"},
		{name: "outside directory", content: "gitdir: " + outsideDir + "\n"},
		{name: "oversized", content: "gitdir: " + strings.Repeat("a", 16<<10) + "\n"},
		{name: "nul byte", content: "gitdir: " + repo.main + "\x00/.git\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			worktree := filepath.Join(t.TempDir(), "wt")
			if err := os.MkdirAll(worktree, 0o750); err != nil {
				t.Fatalf("create worktree: %v", err)
			}
			gitPath := filepath.Join(worktree, ".git")
			if err := os.WriteFile(gitPath, []byte(tc.content), 0o600); err != nil {
				t.Fatalf("write .git: %v", err)
			}

			runner := newToolCacheRepoRunner(t, worktree, cacheRoot)
			t.Cleanup(func() { _ = runner.Close() })

			canonicalWorktree, err := canonicalRoot(worktree)
			if err != nil {
				t.Fatalf("canonicalRoot: %v", err)
			}
			wantDir := filepath.Join(canonicalCacheRoot, legacyToolCacheProjectKey(canonicalWorktree))
			if runner.cache.projectDir != wantDir {
				t.Errorf("project dir = %s, want independent fallback %s", runner.cache.projectDir, wantDir)
			}
			if runner.cache.projectDir == mainProjectDir {
				t.Errorf("hostile .git adopted the main repository cache %s", mainProjectDir)
			}
			entries, err := os.ReadDir(worktree)
			if err != nil {
				t.Fatalf("read worktree: %v", err)
			}
			if len(entries) != 1 || entries[0].Name() != ".git" {
				t.Errorf("worktree entries = %v, want only .git", entries)
			}
		})
	}

	t.Run("symlinked git file", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "real-git-file")
		if err := os.WriteFile(target, []byte("gitdir: "+filepath.Join(repo.main, ".git")+"\n"), 0o600); err != nil {
			t.Fatalf("write symlink target: %v", err)
		}
		worktree := filepath.Join(t.TempDir(), "wt")
		if err := os.MkdirAll(worktree, 0o750); err != nil {
			t.Fatalf("create worktree: %v", err)
		}
		if err := os.Symlink(target, filepath.Join(worktree, ".git")); err != nil {
			t.Skipf("symlinks are unavailable: %v", err)
		}

		runner := newToolCacheRepoRunner(t, worktree, cacheRoot)
		t.Cleanup(func() { _ = runner.Close() })

		canonicalWorktree, err := canonicalRoot(worktree)
		if err != nil {
			t.Fatalf("canonicalRoot: %v", err)
		}
		wantDir := filepath.Join(canonicalCacheRoot, legacyToolCacheProjectKey(canonicalWorktree))
		if runner.cache.projectDir != wantDir {
			t.Errorf("project dir = %s, want independent fallback %s", runner.cache.projectDir, wantDir)
		}
	})
}

// TestToolCacheNonGitDirectoryKeepsLegacyKey pins the backward compatibility
// for plain directories that are not git worktrees.
func TestToolCacheNonGitDirectoryKeepsLegacyKey(t *testing.T) {
	cacheRoot := t.TempDir()
	worktree := t.TempDir()
	runner := newToolCacheRepoRunner(t, worktree, cacheRoot)
	t.Cleanup(func() { _ = runner.Close() })

	canonicalWorktree, err := canonicalRoot(worktree)
	if err != nil {
		t.Fatalf("canonicalRoot: %v", err)
	}
	want := filepath.Join(mustCanonicalToolCacheRoot(t, cacheRoot), legacyToolCacheProjectKey(canonicalWorktree))
	if runner.cache.projectDir != want {
		t.Fatalf("project dir = %s, want %s", runner.cache.projectDir, want)
	}
}
