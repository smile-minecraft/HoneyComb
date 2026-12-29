package toolcacheenv

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// resolvedTempDir returns a temporary directory with every symlink of its
// ancestors replaced, so a path comparison in a test compares real paths.
func resolvedTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("resolve temp dir %q: %v", dir, err)
	}
	return resolved
}

// gitRepo builds a main checkout with two linked worktrees, the way git lays
// one out: the worktrees carry a .git file that points at the git directory of
// the main checkout, whose commondir names the shared git directory.
func gitRepo(t *testing.T, root string) (main, wtA, wtB string) {
	t.Helper()
	main = filepath.Join(root, "repo-main")
	gitDir := filepath.Join(main, ".git")
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		t.Fatalf("create git dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatalf("write HEAD: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(main, "honeycomb", "internal"), 0o700); err != nil {
		t.Fatalf("create checkout folders: %v", err)
	}
	for _, name := range []string{"wt-a", "wt-b"} {
		adminDir := filepath.Join(gitDir, "worktrees", name)
		if err := os.MkdirAll(adminDir, 0o700); err != nil {
			t.Fatalf("create worktree admin dir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(adminDir, "commondir"), []byte("../..\n"), 0o600); err != nil {
			t.Fatalf("write commondir: %v", err)
		}
		worktree := filepath.Join(root, name)
		if err := os.MkdirAll(worktree, 0o700); err != nil {
			t.Fatalf("create worktree: %v", err)
		}
		body := "gitdir: " + adminDir + "\n"
		if err := os.WriteFile(filepath.Join(worktree, ".git"), []byte(body), 0o600); err != nil {
			t.Fatalf("write worktree .git file: %v", err)
		}
		if name == "wt-a" {
			wtA = worktree
		} else {
			wtB = worktree
		}
	}
	return main, wtA, wtB
}

func mustPrepare(t *testing.T, cfg Config) EnvOverlay {
	t.Helper()
	overlay, err := Prepare(cfg)
	if err != nil {
		t.Fatalf("Prepare(%+v) returned error: %v", cfg, err)
	}
	if len(overlay) == 0 {
		t.Fatalf("Prepare(%+v) returned an empty overlay", cfg)
	}
	return overlay
}

func projectDirOf(t *testing.T, overlay EnvOverlay) string {
	t.Helper()
	gocache, ok := overlay["GOCACHE"]
	if !ok {
		t.Fatalf("overlay has no GOCACHE: %v", overlay)
	}
	return filepath.Dir(gocache)
}

func TestPrepareSharesCachesAcrossWorktrees(t *testing.T) {
	root := resolvedTempDir(t)
	main, wtA, wtB := gitRepo(t, root)
	cacheRoot := filepath.Join(root, "cache")

	mainOverlay := mustPrepare(t, Config{CacheRoot: cacheRoot, WorkingDir: main, ShareBuildCaches: true})
	wtAOverlay := mustPrepare(t, Config{CacheRoot: cacheRoot, WorkingDir: wtA, ShareBuildCaches: true})
	wtBOverlay := mustPrepare(t, Config{CacheRoot: cacheRoot, WorkingDir: wtB, ShareBuildCaches: true})

	shared := []string{
		"GOCACHE",
		"CARGO_TARGET_DIR",
		"XDG_CACHE_HOME",
		"npm_config_cache",
		"pnpm_config_store_dir",
		"pnpm_config_cache_dir",
		"YARN_CACHE_FOLDER",
		"BUN_INSTALL_CACHE_DIR",
		"PIP_CACHE_DIR",
		"UV_CACHE_DIR",
		"RUFF_CACHE_DIR",
		"MYPY_CACHE_DIR",
		"GRADLE_USER_HOME",
	}
	for _, name := range shared {
		value, ok := mainOverlay[name]
		if !ok || value == "" {
			t.Fatalf("main checkout overlay has no %s: %v", name, mainOverlay)
		}
		if wtAOverlay[name] != value {
			t.Fatalf("%s of worktree a = %q, want %q of the main checkout", name, wtAOverlay[name], value)
		}
		if wtBOverlay[name] != value {
			t.Fatalf("%s of worktree b = %q, want %q of the main checkout", name, wtBOverlay[name], value)
		}
		if !strings.HasPrefix(value, cacheRoot+string(filepath.Separator)) {
			t.Fatalf("%s = %q, want a path below %q", name, value, cacheRoot)
		}
		if info, err := os.Lstat(value); err != nil || !info.IsDir() {
			t.Fatalf("%s directory %q was not created: %v", name, value, err)
		}
	}
	projectDir := projectDirOf(t, mainOverlay)
	if got, want := projectDir, filepath.Join(cacheRoot, repoKey(main)); got != want {
		t.Fatalf("shared project cache = %q, want %q", got, want)
	}
	if gocache := mainOverlay["GOCACHE"]; gocache != filepath.Join(projectDir, "gocache") {
		t.Fatalf("GOCACHE = %q, want the gocache leaf of %q", gocache, projectDir)
	}
	if cargo := mainOverlay["CARGO_TARGET_DIR"]; cargo != filepath.Join(projectDir, "cargo-target") {
		t.Fatalf("CARGO_TARGET_DIR = %q, want the cargo-target leaf of %q", cargo, projectDir)
	}
}

func TestPrepareDerivesRepositoryFromProjectRoot(t *testing.T) {
	root := resolvedTempDir(t)
	main, wtA, _ := gitRepo(t, root)
	cacheRoot := filepath.Join(root, "cache")

	fromMain := mustPrepare(t, Config{CacheRoot: cacheRoot, WorkingDir: main, ShareBuildCaches: true})
	// A session worktree with the project root of the main checkout named
	// explicitly still resolves to the same shared cache.
	fromProjectRoot := mustPrepare(t, Config{
		CacheRoot:        cacheRoot,
		ProjectRoot:      main,
		WorkingDir:       wtA,
		ShareBuildCaches: true,
	})
	// A subdirectory of a checkout belongs to the same repository.
	fromSubdir := mustPrepare(t, Config{
		CacheRoot:        cacheRoot,
		WorkingDir:       filepath.Join(main, "honeycomb", "internal"),
		ShareBuildCaches: true,
	})
	for _, name := range []string{"GOCACHE", "CARGO_TARGET_DIR", "npm_config_cache"} {
		if fromProjectRoot[name] != fromMain[name] {
			t.Fatalf("%s from the project root = %q, want %q", name, fromProjectRoot[name], fromMain[name])
		}
		if fromSubdir[name] != fromMain[name] {
			t.Fatalf("%s from a subdirectory = %q, want %q", name, fromSubdir[name], fromMain[name])
		}
	}
}

func TestPrepareNeverOverridesDependencyCaches(t *testing.T) {
	root := resolvedTempDir(t)
	main, _, _ := gitRepo(t, root)
	overlay := mustPrepare(t, Config{
		CacheRoot:        filepath.Join(root, "cache"),
		WorkingDir:       main,
		MaxJobs:          4,
		ShareBuildCaches: true,
	})
	for _, name := range []string{"GOMODCACHE", "CARGO_HOME"} {
		if value, ok := overlay[name]; ok {
			t.Fatalf("overlay must not set %s, got %q", name, value)
		}
	}
}

func TestPrepareCreatesPrivateDirectories(t *testing.T) {
	root := resolvedTempDir(t)
	main, _, _ := gitRepo(t, root)
	overlay := mustPrepare(t, Config{
		CacheRoot:        filepath.Join(root, "cache"),
		WorkingDir:       main,
		ShareBuildCaches: true,
	})
	projectDir := projectDirOf(t, overlay)
	paths := []string{projectDir, filepath.Join(projectDir, markerName)}
	for _, item := range leaves {
		paths = append(paths, filepath.Join(projectDir, item.name))
	}
	for _, path := range paths {
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatalf("stat %q: %v", path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("%q is a symlink", path)
		}
		if runtime.GOOS != "windows" && info.IsDir() && info.Mode().Perm() != dirMode {
			t.Fatalf("permission of %q = %v, want %v", path, info.Mode().Perm(), dirMode)
		}
	}
	if data, err := os.ReadFile(filepath.Join(projectDir, markerName)); err != nil {
		t.Fatalf("read marker: %v", err)
	} else if string(data) != markerBody {
		t.Fatalf("marker content = %q, want %q", data, markerBody)
	}
	if _, ok := readLastUsed(projectDir); !ok {
		t.Fatalf("%q has no valid last-used record", projectDir)
	}
	// A second Prepare reuses the cache instead of refusing it.
	again := mustPrepare(t, Config{
		CacheRoot:        filepath.Join(root, "cache"),
		WorkingDir:       main,
		ShareBuildCaches: true,
	})
	if again["GOCACHE"] != overlay["GOCACHE"] {
		t.Fatalf("second Prepare returned GOCACHE %q, want %q", again["GOCACHE"], overlay["GOCACHE"])
	}
}

func TestPrepareThrottlesBuildJobs(t *testing.T) {
	root := resolvedTempDir(t)
	main, _, _ := gitRepo(t, root)
	overlay := mustPrepare(t, Config{
		CacheRoot:        filepath.Join(root, "cache"),
		WorkingDir:       main,
		MaxJobs:          3,
		ShareBuildCaches: true,
	})
	for _, name := range []string{"GOMAXPROCS", "CARGO_BUILD_JOBS", "CMAKE_BUILD_PARALLEL_LEVEL"} {
		if overlay[name] != "3" {
			t.Fatalf("%s = %q, want %q", name, overlay[name], "3")
		}
	}

	unthrottled := mustPrepare(t, Config{
		CacheRoot:        filepath.Join(root, "cache"),
		WorkingDir:       main,
		ShareBuildCaches: true,
	})
	for _, name := range []string{"GOMAXPROCS", "CARGO_BUILD_JOBS", "CMAKE_BUILD_PARALLEL_LEVEL"} {
		if value, ok := unthrottled[name]; ok {
			t.Fatalf("overlay without MaxJobs must not set %s, got %q", name, value)
		}
	}
}

func TestPrepareWithoutSharedCachesOnlyThrottles(t *testing.T) {
	root := resolvedTempDir(t)
	main, _, _ := gitRepo(t, root)
	cacheRoot := filepath.Join(root, "cache")

	overlay := mustPrepare(t, Config{CacheRoot: cacheRoot, WorkingDir: main, MaxJobs: 2})
	if len(overlay) != 3 {
		t.Fatalf("overlay = %v, want the three throttle variables only", overlay)
	}
	if overlay["GOMAXPROCS"] != "2" {
		t.Fatalf("GOMAXPROCS = %q, want %q", overlay["GOMAXPROCS"], "2")
	}
	if _, err := os.Lstat(cacheRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cache root %q was created although sharing is disabled: %v", cacheRoot, err)
	}

	if overlay, err := Prepare(Config{WorkingDir: main, ShareBuildCaches: true}); err != nil || len(overlay) != 0 {
		t.Fatalf("Prepare without a cache root = %v, %v; want no overlay and no error", overlay, err)
	}
}

func TestPrepareRequiresRepositoryIdentity(t *testing.T) {
	if _, err := Prepare(Config{CacheRoot: t.TempDir(), ShareBuildCaches: true}); !errors.Is(err, errNoRepoRoot) {
		t.Fatalf("Prepare without a project root or working dir returned %v, want %v", err, errNoRepoRoot)
	}
}

func TestPrepareSkipsOverlappingCacheRoot(t *testing.T) {
	root := resolvedTempDir(t)
	main, _, _ := gitRepo(t, root)

	for _, cacheRoot := range []string{
		filepath.Join(main, ".tool-cache"),
		filepath.Join(main, "honeycomb", "internal", ".tool-cache"),
	} {
		overlay, err := Prepare(Config{
			CacheRoot:        cacheRoot,
			WorkingDir:       main,
			MaxJobs:          2,
			ShareBuildCaches: true,
		})
		if err != nil {
			t.Fatalf("Prepare with cache root %q returned error: %v", cacheRoot, err)
		}
		if _, ok := overlay["GOCACHE"]; ok {
			t.Fatalf("overlay = %v, want no cache variables for a cache root inside the working dir", overlay)
		}
		if overlay["GOMAXPROCS"] != "2" {
			t.Fatalf("GOMAXPROCS = %q, want the throttle to survive the skip", overlay["GOMAXPROCS"])
		}
		if _, err := os.Lstat(cacheRoot); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("cache root %q was created inside the working dir: %v", cacheRoot, err)
		}
	}

	// A working directory inside the cache root overlaps it as well.
	cacheRoot := filepath.Join(root, "cache")
	if err := os.MkdirAll(cacheRoot, 0o700); err != nil {
		t.Fatalf("create cache root: %v", err)
	}
	overlay, err := Prepare(Config{CacheRoot: cacheRoot, WorkingDir: cacheRoot, ShareBuildCaches: true})
	if err != nil {
		t.Fatalf("Prepare with a working dir inside the cache root returned error: %v", err)
	}
	if len(overlay) != 0 {
		t.Fatalf("overlay = %v, want nothing when the working dir is inside the cache root", overlay)
	}
}

func TestPrepareRefusesSymlinkedCache(t *testing.T) {
	root := resolvedTempDir(t)
	main, _, _ := gitRepo(t, root)
	cacheRoot := filepath.Join(root, "cache")
	if err := os.MkdirAll(cacheRoot, 0o700); err != nil {
		t.Fatalf("create cache root: %v", err)
	}
	foreign := filepath.Join(root, "foreign")
	if err := os.MkdirAll(foreign, 0o700); err != nil {
		t.Fatalf("create foreign dir: %v", err)
	}
	link := filepath.Join(cacheRoot, repoKey(main))
	if err := os.Symlink(foreign, link); err != nil {
		t.Skipf("symlink is unavailable: %v", err)
	}
	overlay, err := Prepare(Config{CacheRoot: cacheRoot, WorkingDir: main, ShareBuildCaches: true})
	if err == nil {
		t.Fatalf("Prepare accepted a symlinked project cache and returned %v", overlay)
	}
	if !errors.Is(err, errUnsafeCache) {
		t.Fatalf("Prepare error = %v, want %v", err, errUnsafeCache)
	}
	if entries, readErr := os.ReadDir(foreign); readErr != nil || len(entries) != 0 {
		t.Fatalf("foreign directory was written to: %v, %v", entries, readErr)
	}
}

func TestPrepareRefusesSymlinkedCacheRoot(t *testing.T) {
	root := resolvedTempDir(t)
	main, _, _ := gitRepo(t, root)
	target := filepath.Join(root, "cache-target")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatalf("create cache target: %v", err)
	}
	cacheRoot := filepath.Join(root, "cache-link")
	if err := os.Symlink(target, cacheRoot); err != nil {
		t.Skipf("symlink is unavailable: %v", err)
	}
	if _, err := Prepare(Config{CacheRoot: cacheRoot, WorkingDir: main, ShareBuildCaches: true}); !errors.Is(err, errUnsafeCache) {
		t.Fatalf("Prepare with a symlinked cache root returned %v, want %v", err, errUnsafeCache)
	}
}

func TestPrepareRefusesLeafSymlink(t *testing.T) {
	root := resolvedTempDir(t)
	main, _, _ := gitRepo(t, root)
	cacheRoot := filepath.Join(root, "cache")
	mustPrepare(t, Config{CacheRoot: cacheRoot, WorkingDir: main, ShareBuildCaches: true})

	projectDir := filepath.Join(cacheRoot, repoKey(main))
	leafPath := filepath.Join(projectDir, "npm")
	if err := os.RemoveAll(leafPath); err != nil {
		t.Fatalf("remove npm leaf: %v", err)
	}
	foreign := filepath.Join(root, "foreign-npm")
	if err := os.MkdirAll(foreign, 0o700); err != nil {
		t.Fatalf("create foreign dir: %v", err)
	}
	if err := os.Symlink(foreign, leafPath); err != nil {
		t.Skipf("symlink is unavailable: %v", err)
	}
	if _, err := Prepare(Config{CacheRoot: cacheRoot, WorkingDir: main, ShareBuildCaches: true}); !errors.Is(err, errUnsafeCache) {
		t.Fatalf("Prepare with a symlinked leaf returned %v, want %v", err, errUnsafeCache)
	}
}

func TestPrepareRefusesForeignProjectDirectory(t *testing.T) {
	root := resolvedTempDir(t)
	main, _, _ := gitRepo(t, root)
	cacheRoot := filepath.Join(root, "cache")
	projectDir := filepath.Join(cacheRoot, repoKey(main))
	if err := os.MkdirAll(projectDir, 0o700); err != nil {
		t.Fatalf("create foreign project dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "keep.txt"), []byte("someone else\n"), 0o600); err != nil {
		t.Fatalf("write foreign file: %v", err)
	}
	if _, err := Prepare(Config{CacheRoot: cacheRoot, WorkingDir: main, ShareBuildCaches: true}); !errors.Is(err, errUnsafeCache) {
		t.Fatalf("Prepare adopted a foreign directory: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(projectDir, "keep.txt")); err != nil {
		t.Fatalf("foreign file was removed: %v", err)
	}
}

func TestApplyKeepsCallerValues(t *testing.T) {
	base := map[string]string{
		"GOCACHE":          "/custom/gocache",
		"npm_config_cache": "/custom/npm",
		"PATH":             "/usr/bin",
		"EMPTY":            "",
	}
	overlay := map[string]string{
		"GOCACHE":          "/shared/gocache",
		"npm_config_cache": "/shared/npm",
		"CARGO_TARGET_DIR": "/shared/cargo",
		"GOMAXPROCS":       "4",
	}
	merged := Apply(base, overlay)

	if merged["GOCACHE"] != "/custom/gocache" {
		t.Fatalf("GOCACHE = %q, want the caller value", merged["GOCACHE"])
	}
	if merged["npm_config_cache"] != "/custom/npm" {
		t.Fatalf("npm_config_cache = %q, want the caller value", merged["npm_config_cache"])
	}
	if merged["CARGO_TARGET_DIR"] != "/shared/cargo" {
		t.Fatalf("CARGO_TARGET_DIR = %q, want the overlay value", merged["CARGO_TARGET_DIR"])
	}
	if merged["GOMAXPROCS"] != "4" {
		t.Fatalf("GOMAXPROCS = %q, want %q", merged["GOMAXPROCS"], "4")
	}
	if merged["PATH"] != "/usr/bin" {
		t.Fatalf("PATH = %q, want the caller value", merged["PATH"])
	}
	if merged["EMPTY"] != "" {
		t.Fatalf("EMPTY = %q, want an empty value", merged["EMPTY"])
	}
	if _, ok := base["CARGO_TARGET_DIR"]; ok {
		t.Fatalf("Apply changed the base map: %v", base)
	}
	if len(base) != 4 {
		t.Fatalf("base = %v, want it untouched", base)
	}
}

func TestApplyFillsEmptyAndMissingValues(t *testing.T) {
	merged := Apply(map[string]string{"GOCACHE": "  "}, map[string]string{"GOCACHE": "/shared/gocache"})
	if merged["GOCACHE"] != "/shared/gocache" {
		t.Fatalf("GOCACHE = %q, want the overlay value", merged["GOCACHE"])
	}
	if merged := Apply(nil, map[string]string{"GOMAXPROCS": "2"}); merged["GOMAXPROCS"] != "2" {
		t.Fatalf("GOMAXPROCS = %q, want %q", merged["GOMAXPROCS"], "2")
	}
	if merged := Apply(nil, nil); merged == nil || len(merged) != 0 {
		t.Fatalf("Apply(nil, nil) = %v, want an empty map", merged)
	}
	if merged := Apply(map[string]string{"PATH": "/usr/bin"}, nil); merged["PATH"] != "/usr/bin" {
		t.Fatalf("PATH = %q, want the caller value", merged["PATH"])
	}
}

func TestPruneRemovesExpiredCaches(t *testing.T) {
	root := resolvedTempDir(t)
	main, wtA, _ := gitRepo(t, root)
	second, _, _ := gitRepo(t, filepath.Join(root, "second"))
	cacheRoot := filepath.Join(root, "cache")
	now := time.Now()

	mainOverlay := mustPrepare(t, Config{CacheRoot: cacheRoot, WorkingDir: main, ShareBuildCaches: true})
	worktreeOverlay := mustPrepare(t, Config{CacheRoot: cacheRoot, WorkingDir: wtA, ShareBuildCaches: true})
	secondOverlay := mustPrepare(t, Config{CacheRoot: cacheRoot, WorkingDir: second, ShareBuildCaches: true})

	mainDir := projectDirOf(t, mainOverlay)
	secondDir := projectDirOf(t, secondOverlay)
	if mainDir == secondDir {
		t.Fatalf("two repositories share one cache directory %q", mainDir)
	}
	if worktreeDir := projectDirOf(t, worktreeOverlay); worktreeDir != mainDir {
		t.Fatalf("worktree cache = %q, want %q", worktreeDir, mainDir)
	}
	if err := writeLastUsed(mainDir, now.Add(-72*time.Hour)); err != nil {
		t.Fatalf("age the main cache: %v", err)
	}
	if err := writeLastUsed(secondDir, now.Add(-time.Hour)); err != nil {
		t.Fatalf("age the second cache: %v", err)
	}

	if err := Prune(cacheRoot, now, 24*time.Hour, 0); err != nil {
		t.Fatalf("Prune returned error: %v", err)
	}
	if _, err := os.Lstat(mainDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired cache %q survived Prune: %v", mainDir, err)
	}
	if info, err := os.Lstat(secondDir); err != nil || !info.IsDir() {
		t.Fatalf("fresh cache %q was removed: %v", secondDir, err)
	}
}

func TestPruneTrimsOldestUntilUnderMaxBytes(t *testing.T) {
	root := resolvedTempDir(t)
	cacheRoot := filepath.Join(root, "cache")
	now := time.Now()

	type repoCache struct {
		dir      string
		lastUsed time.Time
	}
	var caches []repoCache
	for index, name := range []string{"oldest", "middle", "newest"} {
		repoRoot := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Join(repoRoot, ".git"), 0o700); err != nil {
			t.Fatalf("create repo %q: %v", name, err)
		}
		overlay := mustPrepare(t, Config{CacheRoot: cacheRoot, WorkingDir: repoRoot, ShareBuildCaches: true})
		dir := projectDirOf(t, overlay)
		blob := make([]byte, 512<<10)
		if err := os.WriteFile(filepath.Join(dir, "gocache", "blob"), blob, 0o600); err != nil {
			t.Fatalf("write cache blob: %v", err)
		}
		// oldest is three hours old, newest one hour old.
		lastUsed := now.Add(-time.Duration(3-index) * time.Hour)
		if err := writeLastUsed(dir, lastUsed); err != nil {
			t.Fatalf("age cache %q: %v", name, err)
		}
		caches = append(caches, repoCache{dir: dir, lastUsed: lastUsed})
	}

	// Three caches of roughly half a megabyte each. A budget of 1 MiB plus
	// some slack fits two of them, so the oldest one is the only one removed.
	const maxBytes = int64(1<<20) + 64<<10
	if err := Prune(cacheRoot, now, 0, maxBytes); err != nil {
		t.Fatalf("Prune returned error: %v", err)
	}
	if _, err := os.Lstat(caches[0].dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("oldest cache %q survived Prune: %v", caches[0].dir, err)
	}
	var total int64
	for _, kept := range caches[1:] {
		if info, err := os.Lstat(kept.dir); err != nil || !info.IsDir() {
			t.Fatalf("recent cache %q was removed: %v", kept.dir, err)
		}
		size, ok := dirSize(kept.dir)
		if !ok {
			t.Fatalf("size of %q is unknown", kept.dir)
		}
		total += size
	}
	if total > maxBytes {
		t.Fatalf("kept caches total %d bytes, want at most %d", total, maxBytes)
	}
}

func TestPruneSkipsSymlinksAndForeignDirectories(t *testing.T) {
	root := resolvedTempDir(t)
	main, _, _ := gitRepo(t, root)
	cacheRoot := filepath.Join(root, "cache")
	now := time.Now()

	overlay := mustPrepare(t, Config{CacheRoot: cacheRoot, WorkingDir: main, ShareBuildCaches: true})
	dir := projectDirOf(t, overlay)
	if err := writeLastUsed(dir, now.Add(-90*24*time.Hour)); err != nil {
		t.Fatalf("age the cache: %v", err)
	}

	foreign := filepath.Join(root, "foreign")
	if err := os.MkdirAll(foreign, 0o700); err != nil {
		t.Fatalf("create foreign dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(foreign, "keep.txt"), []byte("keep\n"), 0o600); err != nil {
		t.Fatalf("write foreign file: %v", err)
	}
	// A foreign cache that carries our marker but is reached through a symlink
	// must never be followed.
	linkedTarget := filepath.Join(root, "linked-target")
	if err := os.MkdirAll(linkedTarget, 0o700); err != nil {
		t.Fatalf("create linked target: %v", err)
	}
	if err := os.WriteFile(filepath.Join(linkedTarget, markerName), []byte(markerBody), 0o600); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	if err := os.WriteFile(filepath.Join(linkedTarget, lastUsedName), []byte(now.Add(-90*24*time.Hour).UTC().Format(time.RFC3339Nano)), 0o600); err != nil {
		t.Fatalf("write last-used: %v", err)
	}
	if err := os.WriteFile(filepath.Join(linkedTarget, "keep.txt"), []byte("keep\n"), 0o600); err != nil {
		t.Fatalf("write linked target file: %v", err)
	}
	linkPath := filepath.Join(cacheRoot, "linked-cache")
	if err := os.Symlink(linkedTarget, linkPath); err != nil {
		t.Skipf("symlink is unavailable: %v", err)
	}
	// A plain directory without our marker is not a cache of this package.
	foreignCache := filepath.Join(cacheRoot, "not-our-cache")
	if err := os.MkdirAll(foreignCache, 0o700); err != nil {
		t.Fatalf("create foreign cache: %v", err)
	}
	if err := os.WriteFile(filepath.Join(foreignCache, "keep.txt"), []byte("keep\n"), 0o600); err != nil {
		t.Fatalf("write foreign cache file: %v", err)
	}

	if err := Prune(cacheRoot, now, 24*time.Hour, 0); err != nil {
		t.Fatalf("Prune returned error: %v", err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired cache %q survived Prune: %v", dir, err)
	}
	for _, kept := range []string{filepath.Join(linkedTarget, "keep.txt"), filepath.Join(foreignCache, "keep.txt"), filepath.Join(foreign, "keep.txt")} {
		if _, err := os.Lstat(kept); err != nil {
			t.Fatalf("%q was removed by Prune: %v", kept, err)
		}
	}
	if info, err := os.Lstat(linkPath); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink %q was removed: %v", linkPath, err)
	}
}

func TestPruneEdgeCases(t *testing.T) {
	root := resolvedTempDir(t)
	now := time.Now()

	if err := Prune("", now, 24*time.Hour, 1<<20); err != nil {
		t.Fatalf("Prune with an empty root returned error: %v", err)
	}
	missing := filepath.Join(root, "missing")
	if err := Prune(missing, now, 24*time.Hour, 1<<20); err != nil {
		t.Fatalf("Prune of a missing root returned error: %v", err)
	}
	if _, err := os.Lstat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Prune created the missing root %q: %v", missing, err)
	}
	cacheRoot := filepath.Join(root, "cache")
	if err := os.MkdirAll(cacheRoot, 0o700); err != nil {
		t.Fatalf("create cache root: %v", err)
	}
	if err := Prune(cacheRoot, now, 0, 0); err != nil {
		t.Fatalf("Prune without a rule returned error: %v", err)
	}
	target := filepath.Join(root, "target")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatalf("create target: %v", err)
	}
	link := filepath.Join(root, "cache-link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink is unavailable: %v", err)
	}
	if err := Prune(link, now, 24*time.Hour, 0); !errors.Is(err, errUnsafeCache) {
		t.Fatalf("Prune of a symlinked cache root returned %v, want %v", err, errUnsafeCache)
	}
}

func TestRepoKeyIsStableAndUnique(t *testing.T) {
	first := repoKey(filepath.Join("/repos", "alpha", "checkout"))
	if first != repoKey(filepath.Join("/repos", "alpha", "checkout")) {
		t.Fatalf("repoKey is not stable: %q", first)
	}
	if first == repoKey(filepath.Join("/repos", "beta", "checkout")) {
		t.Fatalf("two repositories with the same folder name share the key %q", first)
	}
	if strings.ContainsAny(first, string(filepath.Separator)+" \t\n") {
		t.Fatalf("repoKey %q contains a path separator or whitespace", first)
	}
	odd := repoKey(filepath.Join("/repos", "with space", "and:colon"))
	if strings.ContainsAny(odd, " :") {
		t.Fatalf("repoKey %q keeps characters that do not belong in a directory name", odd)
	}
	if got := repoKey(string(filepath.Separator)); !strings.HasPrefix(got, "repo-") {
		t.Fatalf("repoKey of the filesystem root = %q, want a repo- prefix", got)
	}
}

func TestResolveRepoRootFallbacks(t *testing.T) {
	root := resolvedTempDir(t)
	plain := filepath.Join(root, "no-git")
	if err := os.MkdirAll(plain, 0o700); err != nil {
		t.Fatalf("create plain dir: %v", err)
	}
	if got := repoIdentity(plain); got != plain {
		t.Fatalf("repoIdentity(%q) = %q, want the folder itself", plain, got)
	}

	// A worktree whose git directory has no commondir file still resolves to
	// the main checkout through the .git path of the git directory.
	main, _, _ := gitRepo(t, root)
	gitDir := filepath.Join(main, ".git")
	wt := filepath.Join(root, "wt-no-commondir")
	adminDir := filepath.Join(gitDir, "worktrees", "wt-no-commondir")
	if err := os.MkdirAll(adminDir, 0o700); err != nil {
		t.Fatalf("create admin dir: %v", err)
	}
	if err := os.MkdirAll(wt, 0o700); err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+adminDir+"\n"), 0o600); err != nil {
		t.Fatalf("write .git file: %v", err)
	}
	if got := repoIdentity(wt); got != main {
		t.Fatalf("repoIdentity(%q) = %q, want %q", wt, got, main)
	}

	// A relative gitdir is resolved against the worktree.
	relWT := filepath.Join(root, "wt-relative")
	if err := os.MkdirAll(relWT, 0o700); err != nil {
		t.Fatalf("create relative worktree: %v", err)
	}
	relAdmin := filepath.Join(main, ".git", "worktrees", "wt-relative")
	if err := os.MkdirAll(relAdmin, 0o700); err != nil {
		t.Fatalf("create relative admin dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(relAdmin, "commondir"), []byte("../..\n"), 0o600); err != nil {
		t.Fatalf("write commondir: %v", err)
	}
	relGitDir, err := filepath.Rel(relWT, relAdmin)
	if err != nil {
		t.Fatalf("relative git dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(relWT, ".git"), []byte("gitdir: "+relGitDir+"\n"), 0o600); err != nil {
		t.Fatalf("write relative .git file: %v", err)
	}
	if got := repoIdentity(relWT); got != main {
		t.Fatalf("repoIdentity(%q) = %q, want %q", relWT, got, main)
	}
}

func TestPrepareRejectsFilesystemRootCacheRoot(t *testing.T) {
	root := resolvedTempDir(t)
	main, _, _ := gitRepo(t, root)
	volumeRoot := filepath.VolumeName(root) + string(filepath.Separator)
	if _, err := Prepare(Config{CacheRoot: volumeRoot, WorkingDir: main, ShareBuildCaches: true}); !errors.Is(err, errInvalidRoot) {
		t.Fatalf("Prepare with a filesystem root returned %v, want %v", err, errInvalidRoot)
	}
}

func TestWithin(t *testing.T) {
	cases := []struct {
		child  string
		parent string
		want   bool
	}{
		{filepath.Join("/a", "b"), "/a", true},
		{"/a", "/a", true},
		{filepath.Join("/a", "b", "c"), "/a", true},
		{"/ab", "/a", false},
		{"/a", filepath.Join("/a", "b"), false},
		{filepath.Join("/a", "..b"), "/a", true},
	}
	for _, tc := range cases {
		if got := within(tc.child, tc.parent); got != tc.want {
			t.Fatalf("within(%q, %q) = %v, want %v", tc.child, tc.parent, got, tc.want)
		}
	}
}
