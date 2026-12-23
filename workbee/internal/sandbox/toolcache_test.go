package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func envValues(t *testing.T, env []string) map[string]string {
	t.Helper()
	values := make(map[string]string, len(env))
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			values[key] = value
		}
	}
	return values
}

func TestToolCacheEnvDefaults(t *testing.T) {
	t.Setenv("GOMODCACHE", "/host/go/pkg/mod")
	t.Setenv("CARGO_HOME", "/host/cargo-home")
	base := t.TempDir()
	cacheRoot := filepath.Join(base, "data root $x & (cache) it's")
	if err := os.MkdirAll(cacheRoot, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	root := t.TempDir()
	h := newTestHarness(t, func(p *Policy) {
		p.WorktreeRoot = root
		p.ToolCacheRoot = cacheRoot
	})
	t.Cleanup(func() { _ = h.runner.Close() })

	canonicalRootPath, err := canonicalRoot(root)
	if err != nil {
		t.Fatalf("canonicalRoot: %v", err)
	}
	canonicalCacheRoot, err := canonicalToolCacheRoot(cacheRoot, false)
	if err != nil {
		t.Fatalf("canonicalToolCacheRoot: %v", err)
	}
	projectDir, leaves := toolCachePaths(canonicalRootPath, canonicalCacheRoot)
	if h.runner.cache == nil || h.runner.cache.projectDir != projectDir {
		t.Fatalf("cache project dir = %v, want %s", h.runner.cache, projectDir)
	}
	env := envValues(t, h.runner.buildEnv(nil))

	wantLeaves := map[string]string{
		"GOCACHE":               "gocache",
		"GOTMPDIR":              "gotmp",
		"XDG_CACHE_HOME":        "xdg-cache",
		"npm_config_cache":      "npm",
		"pnpm_config_store_dir": "pnpm-store",
		"pnpm_config_cache_dir": "pnpm-cache",
		"YARN_CACHE_FOLDER":     "yarn",
		"BUN_INSTALL_CACHE_DIR": "bun",
		"PIP_CACHE_DIR":         "pip",
		"UV_CACHE_DIR":          "uv",
		"RUFF_CACHE_DIR":        "ruff",
		"MYPY_CACHE_DIR":        "mypy",
		"CARGO_TARGET_DIR":      "cargo-target",
		"GRADLE_USER_HOME":      "gradle",
	}
	for key, name := range wantLeaves {
		if env[key] != leaves[name] {
			t.Errorf("%s = %q, want %q", key, env[key], leaves[name])
		}
	}
	if runtime.GOOS != "darwin" && env["TMPDIR"] != leaves["tmp"] {
		t.Errorf("TMPDIR = %q, want %q", env["TMPDIR"], leaves["tmp"])
	}
	wantPytest := "-o cache_dir=" + shellQuote(leaves["pytest-cache"])
	if env["PYTEST_ADDOPTS"] != wantPytest {
		t.Errorf("PYTEST_ADDOPTS = %q, want %q", env["PYTEST_ADDOPTS"], wantPytest)
	}
	if !strings.Contains(env["PYTEST_ADDOPTS"], `'\''`) {
		t.Errorf("PYTEST_ADDOPTS should shell-quote the apostrophe in %q: %q", cacheRoot, env["PYTEST_ADDOPTS"])
	}
	if env["GOMODCACHE"] != "/host/go/pkg/mod" {
		t.Errorf("GOMODCACHE = %q, want unchanged read-only source", env["GOMODCACHE"])
	}
	if env["CARGO_HOME"] != "/host/cargo-home" {
		t.Errorf("CARGO_HOME = %q, want unchanged", env["CARGO_HOME"])
	}
}

func TestToolCacheEnvCallerOverrides(t *testing.T) {
	base := t.TempDir()
	cacheRoot := filepath.Join(base, "cache")
	root := t.TempDir()
	h := newTestHarness(t, func(p *Policy) {
		p.WorktreeRoot = root
		p.ToolCacheRoot = cacheRoot
	})
	t.Cleanup(func() { _ = h.runner.Close() })
	env := envValues(t, h.runner.buildEnv(map[string]string{
		"GOCACHE":        filepath.Join(root, "custom-gocache"),
		"TMPDIR":         filepath.Join(root, "custom-tmp"),
		"OPENAI_API_KEY": "secret-value",
		"PATH":           "/only-this",
		"GOMODCACHE":     filepath.Join(root, "custom-modcache"),
	}))
	if env["GOCACHE"] != filepath.Join(root, "custom-gocache") {
		t.Errorf("GOCACHE = %q, want caller override", env["GOCACHE"])
	}
	if env["TMPDIR"] != filepath.Join(root, "custom-tmp") {
		t.Errorf("TMPDIR = %q, want caller override", env["TMPDIR"])
	}
	if env["GOMODCACHE"] != filepath.Join(root, "custom-modcache") {
		t.Errorf("GOMODCACHE = %q, want caller override", env["GOMODCACHE"])
	}
	if _, ok := env["OPENAI_API_KEY"]; ok {
		t.Errorf("secret override must be filtered from the sandbox environment")
	}
	if env["PATH"] == "/only-this" {
		t.Errorf("PATH override must be filtered from the sandbox environment")
	}
}

func TestToolCacheOverlapFallsBackAndInvalidRootsRejected(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "cache")
	runner, err := NewRunner(Config{Policy: Policy{
		WorktreeRoot:   root,
		ToolCacheRoot:  inside,
		MaxOutputBytes: DefaultMaxOutputBytes,
		DefaultTimeout: time.Second,
	}})
	if err != nil {
		t.Fatalf("cache inside worktree error = %v, want fallback", err)
	}
	if runner.cache != nil || runner.Policy().ToolCacheRoot != "" {
		t.Errorf("overlapping cache root should disable the project cache: cache=%v root=%q", runner.cache != nil, runner.Policy().ToolCacheRoot)
	}
	if _, err := os.Stat(inside); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("overlapping cache root should not be created, stat err = %v", err)
	}
	leaves, err := existingToolCacheLeafDirs(Policy{WorktreeRoot: root, ToolCacheRoot: inside})
	if err != nil || leaves != nil {
		t.Errorf("existingToolCacheLeafDirs(overlap) = %v, %v; want nil, nil", leaves, err)
	}
	if err := runner.Close(); err != nil {
		t.Fatalf("Close fallback runner: %v", err)
	}

	parent := t.TempDir()
	child := filepath.Join(parent, "worktree")
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	runner, err = NewRunner(Config{Policy: Policy{
		WorktreeRoot:   child,
		ToolCacheRoot:  parent,
		MaxOutputBytes: DefaultMaxOutputBytes,
		DefaultTimeout: time.Second,
	}})
	if err != nil {
		t.Fatalf("worktree inside cache root error = %v, want fallback", err)
	}
	if runner.cache != nil || runner.Policy().ToolCacheRoot != "" {
		t.Errorf("overlapping parent cache root should disable the project cache: cache=%v root=%q", runner.cache != nil, runner.Policy().ToolCacheRoot)
	}
	if _, err := os.Stat(filepath.Join(parent, toolCacheLocksDirName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("overlapping parent cache root should not gain cache directories, stat err = %v", err)
	}
	leaves, err = existingToolCacheLeafDirs(Policy{WorktreeRoot: child, ToolCacheRoot: parent})
	if err != nil || leaves != nil {
		t.Errorf("existingToolCacheLeafDirs(parent overlap) = %v, %v; want nil, nil", leaves, err)
	}
	if err := runner.Close(); err != nil {
		t.Fatalf("Close parent fallback runner: %v", err)
	}

	for _, bad := range []string{string(filepath.Separator), "/tmp/bad\ncache"} {
		p := Policy{WorktreeRoot: root, ToolCacheRoot: bad, MaxOutputBytes: DefaultMaxOutputBytes, DefaultTimeout: time.Second}
		if err := p.Validate(); !errors.Is(err, ErrInvalidPolicy) {
			t.Errorf("Validate(ToolCacheRoot=%q) = %v, want ErrInvalidPolicy", bad, err)
		}
	}
}

func TestToolCacheRejectsSymlinksAndTampering(t *testing.T) {
	outside := t.TempDir()
	root := t.TempDir()
	cacheRoot := t.TempDir()
	policy := Policy{
		WorktreeRoot:   root,
		ToolCacheRoot:  cacheRoot,
		MaxOutputBytes: DefaultMaxOutputBytes,
		DefaultTimeout: 5 * time.Second,
		AllowedPresets: []string{"echo"},
	}

	t.Run("precreated project without marker", func(t *testing.T) {
		cr := t.TempDir()
		keyRoot := root
		projectDir := filepath.Join(cr, toolCacheProjectKey(func() string {
			canonical, err := canonicalRoot(keyRoot)
			if err != nil {
				t.Fatal(err)
			}
			return canonical
		}()))
		if err := os.Mkdir(projectDir, 0o700); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		_, err := NewRunner(Config{Policy: Policy{WorktreeRoot: root, ToolCacheRoot: cr, MaxOutputBytes: DefaultMaxOutputBytes, DefaultTimeout: time.Second}})
		if !errors.Is(err, ErrToolCacheUnsafe) {
			t.Fatalf("error = %v, want ErrToolCacheUnsafe", err)
		}
		if time.Since(start) > 3*time.Second {
			t.Errorf("marker wait took too long: %v", time.Since(start))
		}
	})

	t.Run("locks directory symlink", func(t *testing.T) {
		cr := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(cr, toolCacheLocksDirName)); err != nil {
			t.Fatal(err)
		}
		_, err := NewRunner(Config{Policy: Policy{WorktreeRoot: root, ToolCacheRoot: cr, MaxOutputBytes: DefaultMaxOutputBytes, DefaultTimeout: time.Second}})
		if !errors.Is(err, ErrToolCacheUnsafe) {
			t.Fatalf("error = %v, want ErrToolCacheUnsafe", err)
		}
	})

	runner, err := NewRunner(Config{Policy: policy})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	t.Cleanup(func() { _ = runner.Close() })
	canonicalRootPath, _ := canonicalRoot(root)
	canonicalCacheRoot, _ := canonicalToolCacheRoot(cacheRoot, false)
	projectDir, leaves := toolCachePaths(canonicalRootPath, canonicalCacheRoot)

	t.Run("leaf replaced by symlink", func(t *testing.T) {
		backup := leaves["gocache"] + ".backup"
		if err := os.Rename(leaves["gocache"], backup); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = os.Remove(leaves["gocache"])
			_ = os.Rename(backup, leaves["gocache"])
		})
		if err := os.Symlink(outside, leaves["gocache"]); err != nil {
			t.Fatal(err)
		}
		result, err := runner.Execute(context.Background(), []string{"echo", "must-not-run"}, nil, "")
		if !errors.Is(err, ErrToolCacheUnsafe) {
			t.Fatalf("Execute error = %v, want ErrToolCacheUnsafe", err)
		}
		if result.Stdout != "" {
			t.Errorf("command ran despite unsafe cache: %q", result.Stdout)
		}
		if err := runner.cache.verify(); !errors.Is(err, ErrToolCacheUnsafe) {
			t.Errorf("verify error = %v, want ErrToolCacheUnsafe", err)
		}
	})

	t.Run("project directory replaced by symlink", func(t *testing.T) {
		backup := projectDir + ".backup"
		if err := os.Rename(projectDir, backup); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = os.Remove(projectDir)
			_ = os.Rename(backup, projectDir)
		})
		if err := os.Symlink(outside, projectDir); err != nil {
			t.Fatal(err)
		}
		if _, err := runner.Execute(context.Background(), []string{"echo", "must-not-run"}, nil, ""); !errors.Is(err, ErrToolCacheUnsafe) {
			t.Fatalf("Execute error = %v, want ErrToolCacheUnsafe", err)
		}
	})

	t.Run("last used replaced by symlink", func(t *testing.T) {
		victim := filepath.Join(outside, "victim-last-used")
		if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(projectDir, toolCacheLastUsedName)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, path); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(path) })
		if _, err := runner.Execute(context.Background(), []string{"echo", "must-not-run"}, nil, ""); !errors.Is(err, ErrToolCacheUnsafe) {
			t.Fatalf("Execute error = %v, want ErrToolCacheUnsafe", err)
		}
		if data, err := os.ReadFile(victim); err != nil || string(data) != "keep" {
			t.Fatalf("victim changed: %q, %v", string(data), err)
		}
	})
}

func seedToolCacheProject(t *testing.T, cacheRoot, worktree string, lastUsed time.Time, payloadBytes int64) string {
	t.Helper()
	canonicalCacheRoot, err := canonicalToolCacheRoot(cacheRoot, true)
	if err != nil {
		t.Fatal(err)
	}
	projectDir, leaves, err := ensureToolCacheDirs(worktree, canonicalCacheRoot)
	if err != nil {
		t.Fatal(err)
	}
	lastPath := filepath.Join(projectDir, toolCacheLastUsedName)
	if err := os.WriteFile(lastPath, []byte(lastUsed.UTC().Format(time.RFC3339Nano)), 0o600); err != nil {
		t.Fatal(err)
	}
	if payloadBytes > 0 {
		blob := filepath.Join(leaves["gocache"], "blob")
		f, err := os.Create(blob)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(payloadBytes); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return projectDir
}

func TestToolCacheLimitsAndPrune(t *testing.T) {
	if toolCacheTTL != 7*24*time.Hour {
		t.Errorf("toolCacheTTL = %v, want 7 days", toolCacheTTL)
	}
	if toolCacheMaxBytes != int64(4)<<30 {
		t.Errorf("toolCacheMaxBytes = %d, want 4 GiB", toolCacheMaxBytes)
	}
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

	t.Run("age", func(t *testing.T) {
		cacheRoot := t.TempDir()
		worktrees := t.TempDir()
		oldDir := seedToolCacheProject(t, cacheRoot, filepath.Join(worktrees, "old"), now.Add(-8*24*time.Hour), 0)
		freshDir := seedToolCacheProject(t, cacheRoot, filepath.Join(worktrees, "fresh"), now.Add(-6*24*time.Hour), 0)
		foreign := filepath.Join(cacheRoot, "foreign-dir")
		if err := os.Mkdir(foreign, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(foreign, toolCacheLastUsedName), []byte(now.Add(-30*24*time.Hour).Format(time.RFC3339Nano)), 0o600); err != nil {
			t.Fatal(err)
		}
		symlinkProject := filepath.Join(cacheRoot, "linked-project")
		if err := os.Symlink(foreign, symlinkProject); err != nil {
			t.Fatal(err)
		}

		pruneToolCache(cacheRoot, now, 7*24*time.Hour, toolCacheMaxBytes)
		if _, err := os.Stat(oldDir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("old project should be removed, stat err = %v", err)
		}
		if _, err := os.Stat(freshDir); err != nil {
			t.Errorf("fresh project should remain: %v", err)
		}
		if _, err := os.Stat(foreign); err != nil {
			t.Errorf("foreign directory without marker should remain: %v", err)
		}
		if _, err := os.Lstat(symlinkProject); err != nil {
			t.Errorf("symlink project entry should remain untouched: %v", err)
		}
	})

	t.Run("total size oldest first", func(t *testing.T) {
		cacheRoot := t.TempDir()
		worktrees := t.TempDir()
		const blobSize = int64(4) << 20
		var dirs []string
		for i := 0; i < 4; i++ {
			worktree := filepath.Join(worktrees, fmt.Sprintf("p%d", i))
			dirs = append(dirs, seedToolCacheProject(t, cacheRoot, worktree, now.Add(-time.Duration(4-i)*time.Hour), blobSize))
		}
		// Four 4 MiB projects exceed a 10 MiB limit; the two oldest go first.
		pruneToolCache(cacheRoot, now, 7*24*time.Hour, 10<<20)
		for i, dir := range dirs {
			_, err := os.Stat(dir)
			removed := errors.Is(err, os.ErrNotExist)
			wantRemoved := i < 2
			if removed != wantRemoved {
				t.Errorf("project %d removed=%v, want %v (err=%v)", i, removed, wantRemoved, err)
			}
		}
	})

	t.Run("locked project is skipped", func(t *testing.T) {
		if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
			t.Skip("flock is only implemented on darwin and linux")
		}
		cacheRoot := t.TempDir()
		worktrees := t.TempDir()
		oldDir := seedToolCacheProject(t, cacheRoot, filepath.Join(worktrees, "locked"), now.Add(-30*24*time.Hour), 0)
		canonicalCacheRoot, _ := canonicalToolCacheRoot(cacheRoot, false)
		lockPath := filepath.Join(canonicalCacheRoot, toolCacheLocksDirName, toolCacheProjectKey(filepath.Join(worktrees, "locked"))+".lock")
		lock, err := openToolCacheLockFile(lockPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := lockToolCacheShared(lock); err != nil {
			t.Fatal(err)
		}
		pruneToolCache(canonicalCacheRoot, now, 7*24*time.Hour, toolCacheMaxBytes)
		if _, err := os.Stat(oldDir); err != nil {
			t.Fatalf("locked project must not be removed: %v", err)
		}
		if err := unlockToolCache(lock); err != nil {
			t.Fatal(err)
		}
		_ = lock.Close()
		pruneToolCache(canonicalCacheRoot, now.Add(toolCachePruneInterval+time.Minute), 7*24*time.Hour, toolCacheMaxBytes)
		if _, err := os.Stat(oldDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unlocked old project should be removed, stat err = %v", err)
		}
	})

	t.Run("does not follow links inside removed cache", func(t *testing.T) {
		cacheRoot := t.TempDir()
		worktrees := t.TempDir()
		oldDir := seedToolCacheProject(t, cacheRoot, filepath.Join(worktrees, "withlink"), now.Add(-30*24*time.Hour), 0)
		victimDir := t.TempDir()
		victimFile := filepath.Join(victimDir, "keep.txt")
		if err := os.WriteFile(victimFile, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victimDir, filepath.Join(oldDir, "gocache", "link-out")); err != nil {
			t.Fatal(err)
		}
		pruneToolCache(cacheRoot, now, 7*24*time.Hour, toolCacheMaxBytes)
		if _, err := os.Stat(oldDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("old project should be removed: %v", err)
		}
		if data, err := os.ReadFile(victimFile); err != nil || string(data) != "keep" {
			t.Fatalf("symlink target was modified: %q, %v", string(data), err)
		}
	})
}

func mustCanonicalRoot(t *testing.T, path string) string {
	t.Helper()
	resolved, err := canonicalRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func TestToolCacheConcurrentRunnersSameProject(t *testing.T) {
	cacheRoot := t.TempDir()
	root := t.TempDir()
	const workers = 8
	errs := make(chan error, workers)
	runners := make(chan *Runner, workers)
	for i := 0; i < workers; i++ {
		go func() {
			runner, err := NewRunner(Config{Policy: Policy{
				WorktreeRoot:   root,
				ToolCacheRoot:  cacheRoot,
				MaxOutputBytes: DefaultMaxOutputBytes,
				DefaultTimeout: time.Second,
				AllowedPresets: []string{"echo"},
			}})
			if err != nil {
				errs <- err
				return
			}
			runners <- runner
			errs <- nil
		}()
	}
	var live []*Runner
	for i := 0; i < workers; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent NewRunner error: %v", err)
		}
	}
	close(runners)
	for runner := range runners {
		live = append(live, runner)
	}
	if len(live) != workers {
		t.Fatalf("got %d runners, want %d", len(live), workers)
	}
	canonicalCacheRoot, _ := canonicalToolCacheRoot(cacheRoot, false)
	projectDir, _ := toolCachePaths(mustCanonicalRoot(t, root), canonicalCacheRoot)
	if _, err := os.Stat(projectDir); err != nil {
		t.Fatalf("shared project cache missing: %v", err)
	}
	// While the runners hold their shared locks the old project cache is in
	// use and cleanup must leave it alone even when its age is expired.
	if err := os.WriteFile(filepath.Join(projectDir, toolCacheLastUsedName), []byte(time.Now().Add(-30*24*time.Hour).UTC().Format(time.RFC3339Nano)), 0o600); err != nil {
		t.Fatal(err)
	}
	pruneNow := time.Now().Add(2 * time.Hour)
	pruneToolCache(canonicalCacheRoot, pruneNow, toolCacheTTL, toolCacheMaxBytes)
	if _, err := os.Stat(projectDir); err != nil {
		t.Fatalf("in-use cache removed: %v", err)
	}
	for _, runner := range live {
		if err := runner.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}
	pruneToolCache(canonicalCacheRoot, pruneNow.Add(toolCachePruneInterval+time.Minute), toolCacheTTL, toolCacheMaxBytes)
	if _, err := os.Stat(projectDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unused cache should be removed after Close: %v", err)
	}
}

func TestToolCachePruneIsThrottled(t *testing.T) {
	cacheRoot := t.TempDir()
	worktrees := t.TempDir()
	canonicalCacheRoot, err := canonicalToolCacheRoot(cacheRoot, false)
	if err != nil {
		t.Fatalf("canonicalToolCacheRoot: %v", err)
	}
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	first := seedToolCacheProject(t, cacheRoot, filepath.Join(worktrees, "first"), now.Add(-30*24*time.Hour), 0)
	pruneToolCache(canonicalCacheRoot, now, toolCacheTTL, toolCacheMaxBytes)
	if _, err := os.Lstat(first); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("first old project should be removed: %v", err)
	}
	recorded, ok := readToolCachePruneTime(canonicalCacheRoot)
	if !ok || !recorded.Equal(now) {
		t.Fatalf("prune time = %v (ok=%v), want %v", recorded, ok, now)
	}

	second := seedToolCacheProject(t, cacheRoot, filepath.Join(worktrees, "second"), now.Add(-30*24*time.Hour), 0)
	pruneToolCache(canonicalCacheRoot, now.Add(toolCachePruneInterval-time.Minute), toolCacheTTL, toolCacheMaxBytes)
	if _, err := os.Lstat(second); err != nil {
		t.Fatalf("prune within one hour should be skipped: %v", err)
	}
	pruneToolCache(canonicalCacheRoot, now.Add(toolCachePruneInterval+time.Minute), toolCacheTTL, toolCacheMaxBytes)
	if _, err := os.Lstat(second); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("prune after one hour should remove old project: %v", err)
	}
}

func TestToolCachePruneUsesExclusiveLock(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("tool cache lock is only implemented on darwin, linux and windows")
	}
	cacheRoot := t.TempDir()
	worktrees := t.TempDir()
	canonicalCacheRoot, err := canonicalToolCacheRoot(cacheRoot, false)
	if err != nil {
		t.Fatalf("canonicalToolCacheRoot: %v", err)
	}
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	oldDir := seedToolCacheProject(t, cacheRoot, filepath.Join(worktrees, "old"), now.Add(-30*24*time.Hour), 0)

	lock, err := openToolCacheLockFile(filepath.Join(canonicalCacheRoot, toolCacheLocksDirName, toolCachePruneLockName))
	if err != nil {
		t.Fatalf("open prune lock: %v", err)
	}
	locked, err := tryLockToolCacheExclusive(lock)
	if err != nil || !locked {
		_ = lock.Close()
		t.Fatalf("lock prune lock = %v, %v", locked, err)
	}
	pruneToolCache(canonicalCacheRoot, now, toolCacheTTL, toolCacheMaxBytes)
	if _, err := os.Lstat(oldDir); err != nil {
		t.Fatalf("prune must be skipped while the prune lock is held: %v", err)
	}
	if _, ok := readToolCachePruneTime(canonicalCacheRoot); ok {
		t.Fatal("prune time must not advance while another prune holds the lock")
	}
	if err := unlockToolCache(lock); err != nil {
		t.Fatalf("unlock prune lock: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatalf("close prune lock: %v", err)
	}
	pruneToolCache(canonicalCacheRoot, now, toolCacheTTL, toolCacheMaxBytes)
	if _, err := os.Lstat(oldDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("prune after releasing the lock should remove old project: %v", err)
	}
}

func TestToolCachePruneRunsAtRunnerClose(t *testing.T) {
	cacheRoot := t.TempDir()
	worktrees := t.TempDir()
	oldDir := seedToolCacheProject(t, cacheRoot, filepath.Join(worktrees, "old"), time.Now().Add(-30*24*time.Hour), 0)
	root := filepath.Join(worktrees, "active")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	runner, err := NewRunner(Config{Policy: Policy{
		WorktreeRoot:   root,
		ToolCacheRoot:  cacheRoot,
		MaxOutputBytes: DefaultMaxOutputBytes,
		DefaultTimeout: time.Second,
	}})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	if _, err := os.Lstat(oldDir); err != nil {
		t.Fatalf("NewRunner must not block on pruning: %v", err)
	}
	canonicalCacheRoot, err := canonicalToolCacheRoot(cacheRoot, false)
	if err != nil {
		t.Fatalf("canonicalToolCacheRoot: %v", err)
	}
	if _, ok := readToolCachePruneTime(canonicalCacheRoot); ok {
		t.Fatal("NewRunner recorded a prune time before a prune ran")
	}
	if err := runner.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Lstat(oldDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("runner Close should prune old project: %v", err)
	}
}

func TestToolCachePendingRemovalResumes(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

	t.Run("markerless pending directory", func(t *testing.T) {
		cacheRoot := t.TempDir()
		worktrees := t.TempDir()
		canonicalCacheRoot, err := canonicalToolCacheRoot(cacheRoot, false)
		if err != nil {
			t.Fatalf("canonicalToolCacheRoot: %v", err)
		}
		oldDir := seedToolCacheProject(t, cacheRoot, filepath.Join(worktrees, "crashed"), now.Add(-30*24*time.Hour), 0)
		pending := filepath.Join(canonicalCacheRoot, toolCachePendingPrefix+filepath.Base(oldDir)+"-crashed")
		if err := os.Rename(oldDir, pending); err != nil {
			t.Fatalf("rename to pending: %v", err)
		}
		if err := os.Remove(filepath.Join(pending, toolCacheMarkerName)); err != nil {
			t.Fatalf("remove marker: %v", err)
		}
		if err := os.WriteFile(filepath.Join(pending, "leftover"), []byte("partial"), 0o600); err != nil {
			t.Fatalf("write leftover: %v", err)
		}
		pruneToolCache(canonicalCacheRoot, now, toolCacheTTL, toolCacheMaxBytes)
		if _, err := os.Lstat(pending); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("markerless pending directory should be removed: %v", err)
		}
	})

	t.Run("interrupted delete renames before removing", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("permission-based interruption is POSIX-specific")
		}
		if os.Geteuid() == 0 {
			t.Skip("root bypasses directory permissions")
		}
		cacheRoot := t.TempDir()
		worktrees := t.TempDir()
		canonicalCacheRoot, err := canonicalToolCacheRoot(cacheRoot, false)
		if err != nil {
			t.Fatalf("canonicalToolCacheRoot: %v", err)
		}
		oldDir := seedToolCacheProject(t, cacheRoot, filepath.Join(worktrees, "interrupted"), now.Add(-30*24*time.Hour), 0)
		blocked := filepath.Join(oldDir, "gocache", "blocked")
		if err := os.Mkdir(blocked, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(blocked, "keep"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(blocked, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = os.Chmod(blocked, 0o700)
			entries, _ := os.ReadDir(canonicalCacheRoot)
			for _, entry := range entries {
				if isToolCachePendingName(entry.Name()) {
					_ = os.Chmod(filepath.Join(canonicalCacheRoot, entry.Name(), "gocache", "blocked"), 0o700)
					_ = os.RemoveAll(filepath.Join(canonicalCacheRoot, entry.Name()))
				}
			}
		})

		pruneToolCache(canonicalCacheRoot, now, toolCacheTTL, toolCacheMaxBytes)
		if _, err := os.Lstat(oldDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("removed project should be renamed away before deletion: %v", err)
		}
		pending := ""
		entries, err := os.ReadDir(canonicalCacheRoot)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if isToolCachePendingName(entry.Name()) {
				pending = filepath.Join(canonicalCacheRoot, entry.Name())
			}
		}
		if pending == "" {
			t.Fatal("interrupted delete left no pending directory")
		}
		if err := os.Chmod(filepath.Join(pending, "gocache", "blocked"), 0o700); err != nil {
			t.Fatalf("restore blocked directory: %v", err)
		}
		pruneToolCache(canonicalCacheRoot, now.Add(toolCachePruneInterval+time.Minute), toolCacheTTL, toolCacheMaxBytes)
		if _, err := os.Lstat(pending); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("next prune should finish deleting pending directory: %v", err)
		}
	})
}

func TestToolCacheTouchRetriesTransientReplaceConflict(t *testing.T) {
	cacheRoot := t.TempDir()
	root := t.TempDir()
	runner, err := NewRunner(Config{Policy: Policy{
		WorktreeRoot:   root,
		ToolCacheRoot:  cacheRoot,
		MaxOutputBytes: DefaultMaxOutputBytes,
		DefaultTimeout: time.Second,
	}})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	t.Cleanup(func() { _ = runner.Close() })
	path := filepath.Join(runner.cache.projectDir, toolCacheLastUsedName)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	next := time.Now().UTC().Add(time.Hour)
	fakeConflict := errors.New("fake sharing violation")
	transient := func(err error) bool { return errors.Is(err, fakeConflict) }
	calls := 0
	rename := func(oldPath, newPath string) error {
		calls++
		if calls <= 3 {
			return &os.LinkError{Op: "rename", Old: oldPath, New: newPath, Err: fakeConflict}
		}
		return os.Rename(oldPath, newPath)
	}
	if err := runner.cache.touchWith(next, rename, transient); err != nil {
		t.Fatalf("touchWith retry: %v", err)
	}
	if calls != 4 {
		t.Fatalf("rename calls = %d, want 4", calls)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) == string(before) {
		t.Fatal("last-used marker was not updated after retry")
	}
	if strings.TrimSpace(string(after)) != next.Format(time.RFC3339Nano) {
		t.Fatalf("last-used = %q, want %q", string(after), next.Format(time.RFC3339Nano))
	}
}

func TestToolCacheTouchSkipsPersistentTransientConflict(t *testing.T) {
	cacheRoot := t.TempDir()
	root := t.TempDir()
	runner, err := NewRunner(Config{Policy: Policy{
		WorktreeRoot:   root,
		ToolCacheRoot:  cacheRoot,
		MaxOutputBytes: DefaultMaxOutputBytes,
		DefaultTimeout: time.Second,
	}})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	t.Cleanup(func() { _ = runner.Close() })
	cache := runner.cache
	path := filepath.Join(cache.projectDir, toolCacheLastUsedName)
	initial, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fakeConflict := errors.New("fake sharing violation")
	transient := func(err error) bool { return errors.Is(err, fakeConflict) }
	alwaysConflict := func(oldPath, newPath string) error {
		return &os.LinkError{Op: "rename", Old: oldPath, New: newPath, Err: fakeConflict}
	}
	if err := cache.touchWith(time.Now().Add(time.Hour), alwaysConflict, transient); err != nil {
		t.Fatalf("persistent conflict with valid marker = %v, want nil", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(initial) {
		t.Fatalf("marker changed despite skipped update: %q, want %q", string(after), string(initial))
	}
	leftovers, err := filepath.Glob(filepath.Join(cache.projectDir, ".last-used-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("temporary last-used files left behind: %v", leftovers)
	}

	if err := os.WriteFile(path, []byte("not-a-time"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cache.touchWith(time.Now().Add(time.Hour), alwaysConflict, transient); !errors.Is(err, ErrToolCacheUnsafe) {
		t.Fatalf("persistent conflict with invalid marker = %v, want ErrToolCacheUnsafe", err)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := cache.touchWith(time.Now().Add(time.Hour), alwaysConflict, transient); !errors.Is(err, ErrToolCacheUnsafe) {
		t.Fatalf("persistent conflict with missing marker = %v, want ErrToolCacheUnsafe", err)
	}
	if err := os.WriteFile(path, initial, 0o600); err != nil {
		t.Fatal(err)
	}

	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	replaced := false
	replaceWithLink := func(oldPath, newPath string) error {
		if !replaced {
			replaced = true
			if err := os.Remove(newPath); err != nil {
				return err
			}
			if err := os.Symlink(victim, newPath); err != nil {
				return err
			}
		}
		return &os.LinkError{Op: "rename", Old: oldPath, New: newPath, Err: fakeConflict}
	}
	if err := cache.touchWith(time.Now().Add(time.Hour), replaceWithLink, transient); !errors.Is(err, ErrToolCacheUnsafe) {
		t.Fatalf("marker replaced by symlink during touch = %v, want ErrToolCacheUnsafe", err)
	}
	if data, err := os.ReadFile(victim); err != nil || string(data) != "keep" {
		t.Fatalf("symlink victim changed: %q, %v", string(data), err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := cache.touchWith(time.Now().Add(time.Hour), alwaysConflict, transient); !errors.Is(err, ErrToolCacheUnsafe) {
		t.Fatalf("marker replaced by directory = %v, want ErrToolCacheUnsafe", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, initial, 0o600); err != nil {
		t.Fatal(err)
	}

	calls := 0
	nonTransient := func(oldPath, newPath string) error {
		calls++
		return &os.LinkError{Op: "rename", Old: oldPath, New: newPath, Err: errors.New("disk full")}
	}
	if err := cache.touchWith(time.Now().Add(time.Hour), nonTransient, transient); !errors.Is(err, ErrToolCacheUnsafe) {
		t.Fatalf("non-transient replace error = %v, want ErrToolCacheUnsafe", err)
	}
	if calls != 1 {
		t.Fatalf("non-transient rename attempts = %d, want 1", calls)
	}
}

func TestToolCacheAliasRecordReplaceRetries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, toolCacheTmpAliasName)
	fakeConflict := errors.New("fake sharing violation")
	transient := func(err error) bool { return errors.Is(err, fakeConflict) }
	callConflict := func(oldPath, newPath string) error {
		return &os.LinkError{Op: "rename", Old: oldPath, New: newPath, Err: fakeConflict}
	}

	calls := 0
	rename := func(oldPath, newPath string) error {
		calls++
		if calls <= 2 {
			return &os.LinkError{Op: "rename", Old: oldPath, New: newPath, Err: fakeConflict}
		}
		return os.Rename(oldPath, newPath)
	}
	if err := writeToolCacheAliasFileWith(path, "/tmp/alias\n", rename, transient); err != nil {
		t.Fatalf("alias write retry: %v", err)
	}
	if calls != 3 {
		t.Fatalf("alias rename calls = %d, want 3", calls)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "/tmp/alias\n" {
		t.Fatalf("alias record = %q, %v", string(data), err)
	}
	if err := writeToolCacheAliasFileWith(path, "/tmp/alias\n", callConflict, transient); err != nil {
		t.Fatalf("persistent conflict with identical alias record = %v, want nil", err)
	}
	if err := writeToolCacheAliasFileWith(path, "/tmp/other\n", callConflict, transient); !errors.Is(err, ErrToolCacheUnsafe) {
		t.Fatalf("persistent conflict with different alias record = %v, want ErrToolCacheUnsafe", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := writeToolCacheAliasFileWith(path, "/tmp/alias\n", callConflict, transient); !errors.Is(err, ErrToolCacheUnsafe) {
		t.Fatalf("persistent conflict with missing alias record = %v, want ErrToolCacheUnsafe", err)
	}
}

func TestToolCacheReadRetriesTransientConflict(t *testing.T) {
	fakeConflict := errors.New("fake sharing violation")
	transient := func(err error) bool { return errors.Is(err, fakeConflict) }
	calls := 0
	data, err := readToolCacheFileUsing("ignored", 64, transient, func(string, int64) ([]byte, error) {
		calls++
		if calls <= 2 {
			return nil, &os.PathError{Op: "open", Path: "ignored", Err: fakeConflict}
		}
		return []byte("ok"), nil
	})
	if err != nil {
		t.Fatalf("read retry: %v", err)
	}
	if calls != 3 || string(data) != "ok" {
		t.Fatalf("read = %q after %d calls, want ok after 3", string(data), calls)
	}
	calls = 0
	_, err = readToolCacheFileUsing("ignored", 64, transient, func(string, int64) ([]byte, error) {
		calls++
		return nil, errors.New("not transient")
	})
	if err == nil {
		t.Fatal("non-transient read error = nil")
	}
	if calls != 1 {
		t.Fatalf("non-transient read attempts = %d, want 1", calls)
	}
}

func TestLocalIPCPlatformGate(t *testing.T) {
	for _, goos := range []string{"linux", "windows", "freebsd"} {
		if err := validateLocalIPC(goos, true); !errors.Is(err, ErrLocalIPCUnsupported) {
			t.Errorf("validateLocalIPC(%q, true) = %v, want ErrLocalIPCUnsupported", goos, err)
		}
		if err := validateLocalIPC(goos, false); err != nil {
			t.Errorf("validateLocalIPC(%q, false) = %v, want nil", goos, err)
		}
	}
	if err := validateLocalIPC("darwin", true); err != nil {
		t.Errorf("validateLocalIPC(darwin, true) = %v, want nil", err)
	}
	if runtime.GOOS != "darwin" {
		p := Policy{WorktreeRoot: t.TempDir(), LocalIPC: true, MaxOutputBytes: DefaultMaxOutputBytes, DefaultTimeout: time.Second}
		if err := p.Validate(); !errors.Is(err, ErrLocalIPCUnsupported) {
			t.Errorf("Policy.Validate LocalIPC on %s = %v, want ErrLocalIPCUnsupported", runtime.GOOS, err)
		}
	}
}

func TestExecuteUsesToolCacheWithSpecialPath(t *testing.T) {
	requireExecutableSandbox(t)
	base := t.TempDir()
	cacheRoot := filepath.Join(base, "data root $x & (cache) it's")
	if err := os.MkdirAll(cacheRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	h := newTestHarness(t, func(p *Policy) {
		p.WorktreeRoot = root
		p.ToolCacheRoot = cacheRoot
		p.AllowedPresets = append(p.AllowedPresets, "touch")
	})
	t.Cleanup(func() { _ = h.runner.Close() })
	result, err := h.runner.Execute(context.Background(), []string{"printenv", "GOCACHE"}, nil, "")
	if err != nil {
		t.Fatalf("Execute error: %v (stderr=%q)", err, result.Stderr)
	}
	if result.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, stderr=%q", result.ExitCode, result.Stderr)
	}
	want := h.runner.cache.leaves["gocache"]
	if strings.TrimSpace(result.Stdout) != want {
		t.Fatalf("GOCACHE = %q, want %q", strings.TrimSpace(result.Stdout), want)
	}
	if res, err := h.runner.Execute(context.Background(), []string{"touch", filepath.Join(want, "out")}, nil, ""); err != nil || res.ExitCode != 0 {
		t.Fatalf("touch cache leaf: exit=%d err=%v stderr=%q", res.ExitCode, err, res.Stderr)
	}
	if _, err := os.Stat(filepath.Join(want, "out")); err != nil {
		t.Fatalf("command did not write inside cache leaf: %v", err)
	}

	override := filepath.Join(root, "override-cache")
	if err := os.MkdirAll(override, 0o700); err != nil {
		t.Fatal(err)
	}
	overridden, err := h.runner.Execute(context.Background(), []string{"touch", filepath.Join(override, "out")}, map[string]string{"GOCACHE": override}, "")
	if err != nil {
		t.Fatalf("override Execute error: %v", err)
	}
	if overridden.ExitCode != 0 {
		t.Fatalf("override ExitCode = %d, stderr=%q", overridden.ExitCode, overridden.Stderr)
	}
	if _, err := os.Stat(filepath.Join(override, "out")); err != nil {
		t.Fatalf("caller override did not take effect: %v", err)
	}
}

func TestLocalIPCBlockedDetection(t *testing.T) {
	positives := []string{
		"listen: listen tcp 127.0.0.1:0: bind: operation not permitted\n",
		"dial: dial tcp 198.51.100.1:80: connect: operation not permitted\n",
		"listen unix /tmp/x/s.sock: bind: operation not permitted\n",
		"Error: listen EPERM: operation not permitted 127.0.0.1:3000\n",
		"open /dev/ptmx: operation not permitted\n",
		"fork/exec /bin/sh: open /dev/ttys000: operation not permitted\n",
		"start: pty: start \"/bin/sh\": operation not permitted\n",
		"OSError: out of pty devices\n",
		"Traceback (most recent call last):\n  File \"/opt/homebrew/lib/python3.15/socket.py\", line 833, in bind\nPermissionError: [Errno 1] Operation not permitted\n",
		"Traceback (most recent call last):\n  File \"x.py\", line 2, in <module>\n    pty.openpty()\nOSError: [Errno 1] Operation not permitted\n",
	}
	for _, output := range positives {
		if !looksLikeSandboxBlockedIPC(output) {
			t.Errorf("expected sandbox IPC detection for %q", output)
		}
	}
	negatives := []string{
		"touch: socket.txt: Operation not permitted\n",
		"touch: /private/var/folders/x/socket.txt: Operation not permitted\n",
		"touch: /private/var/folders/x/bind: Operation not permitted\n",
		"cat: /etc/shadow: Permission denied\n",
		"touch: /outside/file.txt: Operation not permitted\n",
		"start \"/bin/sh\": operation not permitted\n",
		"pty: start \"/bin/sh\": exec format error\n",
		"bash: line 1: socket: command not found\n",
		"PermissionError: [Errno 1] Operation not permitted\n",
		"OSError: [Errno 1] Operation not permitted\n",
		"--- FAIL: TestThing (0.00s)\n    thing_test.go:10: want 1, got 2\n",
	}
	for _, output := range negatives {
		if looksLikeSandboxBlockedIPC(output) {
			t.Errorf("false positive sandbox IPC detection for %q", output)
		}
	}
}
