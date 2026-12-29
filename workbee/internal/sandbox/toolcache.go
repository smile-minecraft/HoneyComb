package sandbox

import (
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// toolCacheTTL is how long an unused project toolchain cache is kept.
	toolCacheTTL = 7 * 24 * time.Hour
	// toolCacheMaxBytes bounds the total size of every project toolchain cache.
	toolCacheMaxBytes = int64(4) << 30
	toolCacheHashLen  = 12
	// toolCachePruneInterval is the minimum time between two prune scans.
	toolCachePruneInterval = time.Hour

	toolCacheMarkerName     = ".workbee-cache"
	toolCacheMarkerContent  = "workbee tool cache v1\n"
	toolCacheLastUsedName   = ".last-used"
	toolCacheTmpAliasName   = ".tmp-alias"
	toolCacheLocksDirName   = ".locks"
	toolCachePruneStateName = ".last-prune"
	toolCachePruneLockName  = "prune.lock"
	toolCachePendingPrefix  = ".deleting-"
)

// toolCacheLeafNames are the per-project cache directories in fixed order.
// Every leaf is a direct child of the project cache directory and is created
// as a real directory owned by the runner user.
var toolCacheLeafNames = []string{
	"gocache",
	"gotmp",
	"tmp",
	"xdg-cache",
	"npm",
	"pnpm-store",
	"pnpm-cache",
	"yarn",
	"bun",
	"pip",
	"uv",
	"ruff",
	"mypy",
	"pytest-cache",
	"cargo-target",
	"gradle",
}

type toolCacheIdentity struct {
	path string
	info os.FileInfo
}

// toolCache is the prepared per-project toolchain cache of one runner. The
// runner keeps a shared flock on the project lock so cleanup skips caches
// that are in use.
type toolCache struct {
	root       string
	projectDir string
	leaves     map[string]string
	tmpAlias   string
	identities []toolCacheIdentity

	lock      *os.File
	closeOnce sync.Once
}

// toolCacheProjectKey derives the cache directory name of a worktree. Linked
// git worktrees are normalized to the repository they belong to, so the main
// worktree and all of its linked worktrees share one project cache. The base
// name is sanitized to ASCII and the hash keeps paths unique even when two
// checkouts share a name or the data root contains spaces or shell
// metacharacters.
func toolCacheProjectKey(worktreeRoot string) string {
	identity := toolCacheRepoRoot(worktreeRoot)
	sum := sha256.Sum256([]byte(identity))
	base := filepath.Base(identity)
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

func canonicalToolCacheRoot(raw string, create bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: resolve tool cache root: %w", ErrInvalidPolicy, err)
	}
	clean := filepath.Clean(abs)
	if clean == string(filepath.Separator) || clean == filepath.VolumeName(clean)+string(filepath.Separator) {
		return "", fmt.Errorf("%w: tool cache root must not be a filesystem root", ErrInvalidPolicy)
	}
	if create {
		if err := os.MkdirAll(clean, 0o700); err != nil {
			return "", fmt.Errorf("%w: create tool cache root: %w", ErrInvalidPolicy, err)
		}
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", fmt.Errorf("%w: resolve tool cache root: %w", ErrInvalidPolicy, err)
	}
	resolved = filepath.Clean(resolved)
	info, err := os.Lstat(resolved)
	if err != nil {
		return "", fmt.Errorf("%w: stat tool cache root: %w", ErrInvalidPolicy, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", fmt.Errorf("%w: tool cache root %q is not a directory", ErrInvalidPolicy, resolved)
	}
	if resolved == string(filepath.Separator) || resolved == filepath.VolumeName(resolved)+string(filepath.Separator) {
		return "", fmt.Errorf("%w: tool cache root must not be a filesystem root", ErrInvalidPolicy)
	}
	return resolved, nil
}

// toolCacheOverlaps reports whether a cache root and worktree contain each
// other. A caller falls back to running without a project cache instead of
// treating an overlap as an error.
func toolCacheOverlaps(worktreeRoot, cacheRoot string) bool {
	if strings.TrimSpace(cacheRoot) == "" {
		return false
	}
	return isInsideDir(cacheRoot, worktreeRoot) || isInsideDir(worktreeRoot, cacheRoot)
}

func ensureToolCacheDoesNotOverlap(worktreeRoot, cacheRoot string) error {
	if cacheRoot == "" {
		return nil
	}
	if toolCacheOverlaps(worktreeRoot, cacheRoot) {
		return fmt.Errorf("%w: tool cache root %q overlaps worktree %q", ErrInvalidPolicy, cacheRoot, worktreeRoot)
	}
	return nil
}

func toolCachePaths(worktreeRoot, cacheRoot string) (string, map[string]string) {
	projectDir := filepath.Join(cacheRoot, toolCacheProjectKey(worktreeRoot))
	leaves := make(map[string]string, len(toolCacheLeafNames))
	for _, name := range toolCacheLeafNames {
		leaves[name] = filepath.Join(projectDir, name)
	}
	return projectDir, leaves
}

// ensureToolCacheSubdir creates a real directory below a verified cache
// directory and refuses symlinks, files and links that were swapped in.
func ensureToolCacheSubdir(parent, name string) (string, error) {
	path := filepath.Join(parent, name)
	if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("%w: create tool cache directory %q: %v", ErrInvalidPolicy, path, err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("%w: stat tool cache directory %q: %v", ErrToolCacheUnsafe, path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", fmt.Errorf("%w: %q is not a real directory", ErrToolCacheUnsafe, path)
	}
	return path, nil
}

func isToolCacheMarker(path string) bool {
	data, err := readToolCacheFile(path, 64)
	return err == nil && string(data) == toolCacheMarkerContent
}

// verifyToolCacheMarker requires an existing ownership marker. A directory
// that already exists without the marker is never adopted: another runner may
// have created it moments ago, so wait briefly for its marker before refusing
// the directory.
func verifyToolCacheMarker(projectDir string) error {
	marker := filepath.Join(projectDir, toolCacheMarkerName)
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		info, lerr := os.Lstat(marker)
		if lerr == nil {
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				return fmt.Errorf("%w: tool cache marker %q is not a regular file", ErrToolCacheUnsafe, marker)
			}
			data, rerr := readToolCacheFile(marker, 64)
			if rerr == nil && string(data) == toolCacheMarkerContent {
				return nil
			}
			if rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				return fmt.Errorf("%w: read tool cache marker %q: %v", ErrToolCacheUnsafe, marker, rerr)
			}
			// The runner that created the directory may still be writing
			// the marker; wait briefly before rejecting the content.
			if !time.Now().Before(deadline) {
				if rerr != nil {
					return fmt.Errorf("%w: read tool cache marker %q: %v", ErrToolCacheUnsafe, marker, rerr)
				}
				return fmt.Errorf("%w: tool cache marker %q has unexpected content", ErrToolCacheUnsafe, marker)
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if !errors.Is(lerr, os.ErrNotExist) {
			return fmt.Errorf("%w: stat tool cache marker %q: %v", ErrToolCacheUnsafe, marker, lerr)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: %q exists without a tool cache marker", ErrToolCacheUnsafe, projectDir)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// createToolCacheMarker writes the ownership marker of a project cache this
// runner has just created. If the marker already exists its content must
// match.
func createToolCacheMarker(projectDir string) error {
	marker := filepath.Join(projectDir, toolCacheMarkerName)
	f, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL|openNoFollowFlag, 0o600)
	if err == nil {
		_, writeErr := f.WriteString(toolCacheMarkerContent)
		closeErr := f.Close()
		if writeErr != nil {
			return writeErr
		}
		return closeErr
	}
	if errors.Is(err, os.ErrExist) {
		return verifyToolCacheMarker(projectDir)
	}
	return fmt.Errorf("%w: create tool cache marker %q: %v", ErrToolCacheUnsafe, marker, err)
}

func ensureToolCacheDirs(worktreeRoot, cacheRoot string) (string, map[string]string, error) {
	if err := ensureToolCacheDoesNotOverlap(worktreeRoot, cacheRoot); err != nil {
		return "", nil, err
	}
	if _, err := ensureToolCacheSubdir(cacheRoot, toolCacheLocksDirName); err != nil {
		return "", nil, err
	}
	projectDir := filepath.Join(cacheRoot, toolCacheProjectKey(worktreeRoot))
	mkdirErr := os.Mkdir(projectDir, 0o700)
	created := mkdirErr == nil
	if mkdirErr != nil && !errors.Is(mkdirErr, os.ErrExist) {
		return "", nil, fmt.Errorf("%w: create tool cache project directory %q: %v", ErrInvalidPolicy, projectDir, mkdirErr)
	}
	info, err := os.Lstat(projectDir)
	if err != nil {
		return "", nil, fmt.Errorf("%w: stat tool cache project directory %q: %v", ErrToolCacheUnsafe, projectDir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", nil, fmt.Errorf("%w: %q is not a real directory", ErrToolCacheUnsafe, projectDir)
	}
	if created {
		if err := createToolCacheMarker(projectDir); err != nil {
			return "", nil, err
		}
	} else if err := verifyToolCacheMarker(projectDir); err != nil {
		return "", nil, err
	}
	leaves := make(map[string]string, len(toolCacheLeafNames))
	for _, name := range toolCacheLeafNames {
		path, err := ensureToolCacheSubdir(projectDir, name)
		if err != nil {
			return "", nil, err
		}
		leaves[name] = path
	}
	return projectDir, leaves, nil
}

func orderedToolCacheLeaves(leaves map[string]string) []string {
	out := make([]string, 0, len(toolCacheLeafNames))
	for _, name := range toolCacheLeafNames {
		out = append(out, leaves[name])
	}
	return out
}

func collectToolCacheIdentities(root, projectDir string, leaves map[string]string) ([]toolCacheIdentity, error) {
	paths := []string{root, filepath.Join(root, toolCacheLocksDirName), projectDir}
	paths = append(paths, orderedToolCacheLeaves(leaves)...)
	identities := make([]toolCacheIdentity, 0, len(paths))
	for _, path := range paths {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, fmt.Errorf("%w: stat tool cache directory %q: %v", ErrToolCacheUnsafe, path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return nil, fmt.Errorf("%w: %q is not a real directory", ErrToolCacheUnsafe, path)
		}
		identities = append(identities, toolCacheIdentity{path: path, info: info})
	}
	return identities, nil
}

// prepareToolCache creates and verifies the per-project cache layout, takes
// the shared project lock, records the directory identities that every later
// Execute verifies and touches the last-used marker. A cache root overlapping
// the worktree is declined by returning a nil cache so the caller runs with
// the same environment as an empty ToolCacheRoot.
func prepareToolCache(worktreeRoot, rawCacheRoot string, now time.Time) (*toolCache, error) {
	if trimmed := strings.TrimSpace(rawCacheRoot); trimmed != "" {
		if abs, err := filepath.Abs(trimmed); err == nil {
			if toolCacheOverlaps(worktreeRoot, filepath.Clean(abs)) {
				return nil, nil
			}
		}
	}
	root, err := canonicalToolCacheRoot(rawCacheRoot, true)
	if err != nil {
		return nil, err
	}
	if toolCacheOverlaps(worktreeRoot, root) {
		return nil, nil
	}
	locksDir, err := ensureToolCacheSubdir(root, toolCacheLocksDirName)
	if err != nil {
		return nil, err
	}
	lockFile, err := openToolCacheLockFile(filepath.Join(locksDir, toolCacheProjectKey(worktreeRoot)+".lock"))
	if err != nil {
		return nil, err
	}
	if err := lockToolCacheShared(lockFile); err != nil {
		_ = lockFile.Close()
		return nil, fmt.Errorf("%w: lock tool cache: %v", ErrInvalidPolicy, err)
	}
	cache := &toolCache{root: root, lock: lockFile}
	ok := false
	defer func() {
		if !ok {
			cache.close()
		}
	}()

	projectDir, leaves, err := ensureToolCacheDirs(worktreeRoot, root)
	if err != nil {
		return nil, err
	}
	cache.projectDir = projectDir
	cache.leaves = leaves
	identities, err := collectToolCacheIdentities(root, projectDir, leaves)
	if err != nil {
		return nil, err
	}
	cache.identities = identities

	alias, err := prepareToolCacheTmpAlias(projectDir, leaves["tmp"])
	if err != nil {
		return nil, err
	}
	cache.tmpAlias = alias

	if err := cache.touch(now); err != nil {
		return nil, err
	}
	if err := cache.verify(); err != nil {
		return nil, err
	}
	ok = true
	return cache, nil
}

func (c *toolCache) close() {
	c.closeOnce.Do(func() {
		if c.lock == nil {
			return
		}
		_ = unlockToolCache(c.lock)
		if c.projectDir != "" {
			// Remove the short TMPDIR alias only when no other runner still
			// holds the project lock. An active runner keeps using it; the
			// last runner to close removes the alias and its record so a
			// normal run never leaves entries in /tmp.
			if locked, err := tryLockToolCacheExclusive(c.lock); err == nil && locked {
				cleanupToolCacheTmpAlias(c.projectDir)
				_ = unlockToolCache(c.lock)
			}
		}
		_ = c.lock.Close()
		c.lock = nil
	})
}

func (c *toolCache) leaf(name string) string {
	if c == nil {
		return ""
	}
	return c.leaves[name]
}

// verify rejects any cache directory that changed identity or turned into a
// symlink since the runner prepared it.
func (c *toolCache) verify() error {
	if c == nil {
		return nil
	}
	for _, id := range c.identities {
		info, err := os.Lstat(id.path)
		if err != nil {
			return fmt.Errorf("%w: stat tool cache directory %q: %v", ErrToolCacheUnsafe, id.path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || !os.SameFile(id.info, info) {
			return fmt.Errorf("%w: %q changed after the runner was created", ErrToolCacheUnsafe, id.path)
		}
	}
	if !isToolCacheMarker(filepath.Join(c.projectDir, toolCacheMarkerName)) {
		return fmt.Errorf("%w: %q lost its tool cache marker", ErrToolCacheUnsafe, c.projectDir)
	}
	if _, ok := readToolCacheLastUsed(c.projectDir); !ok {
		return fmt.Errorf("%w: %q has an invalid last-used marker", ErrToolCacheUnsafe, c.projectDir)
	}
	if !validToolCacheTmpAlias(c.projectDir, c.tmpAlias) {
		return fmt.Errorf("%w: %q has an invalid tmp alias", ErrToolCacheUnsafe, c.projectDir)
	}
	return nil
}

func (c *toolCache) touch(now time.Time) error {
	return c.touchWith(now, os.Rename, isTransientToolCacheReplaceError)
}

func (c *toolCache) touchWith(now time.Time, rename func(string, string) error, transient func(error) bool) error {
	path := filepath.Join(c.projectDir, toolCacheLastUsedName)
	validate := func() error {
		return validateToolCacheLastUsedFile(path)
	}
	return writeToolCacheFileAtomic(
		path,
		".last-used-*",
		now.UTC().Format(time.RFC3339Nano),
		rename,
		transient,
		validate,
		validate,
	)
}

func readToolCacheLastUsed(projectDir string) (time.Time, bool) {
	data, err := readToolCacheFile(filepath.Join(projectDir, toolCacheLastUsedName), 64)
	if err != nil {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data)))
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

// toolCacheEnv builds the default environment that points toolchains at the
// per-project cache. GOMODCACHE and CARGO_HOME are deliberately absent so
// read-only dependency caches stay where the host configured them.
func (c *toolCache) env() map[string]string {
	if c == nil {
		return nil
	}
	tmpDir := c.leaf("tmp")
	if c.tmpAlias != "" {
		tmpDir = c.tmpAlias
	}
	env := map[string]string{
		"GOCACHE":               c.leaf("gocache"),
		"GOTMPDIR":              c.leaf("gotmp"),
		"TMPDIR":                tmpDir,
		"XDG_CACHE_HOME":        c.leaf("xdg-cache"),
		"npm_config_cache":      c.leaf("npm"),
		"pnpm_config_store_dir": c.leaf("pnpm-store"),
		"pnpm_config_cache_dir": c.leaf("pnpm-cache"),
		"YARN_CACHE_FOLDER":     c.leaf("yarn"),
		"BUN_INSTALL_CACHE_DIR": c.leaf("bun"),
		"PIP_CACHE_DIR":         c.leaf("pip"),
		"UV_CACHE_DIR":          c.leaf("uv"),
		"RUFF_CACHE_DIR":        c.leaf("ruff"),
		"MYPY_CACHE_DIR":        c.leaf("mypy"),
		"PYTEST_ADDOPTS":        "-o cache_dir=" + shellQuote(c.leaf("pytest-cache")),
		"CARGO_TARGET_DIR":      c.leaf("cargo-target"),
		"GRADLE_USER_HOME":      c.leaf("gradle"),
	}
	if runtime.GOOS == "windows" {
		env["TEMP"] = tmpDir
		env["TMP"] = tmpDir
	}
	return env
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func toolCacheDirSize(root string) (int64, bool) {
	var total int64
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return infoErr
		}
		if info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	if err != nil {
		return 0, false
	}
	return total, true
}

// readToolCachePruneTime returns the recorded completion time of the last
// prune scan.
func readToolCachePruneTime(root string) (time.Time, bool) {
	data, err := readToolCacheFile(filepath.Join(root, toolCachePruneStateName), 64)
	if err != nil {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data)))
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

func writeToolCachePruneTime(root string, now time.Time) {
	path := filepath.Join(root, toolCachePruneStateName)
	validate := func() error {
		if _, ok := readToolCachePruneTime(root); !ok {
			return fmt.Errorf("%w: prune time %q is invalid", ErrToolCacheUnsafe, path)
		}
		return nil
	}
	_ = writeToolCacheFileAtomic(
		path,
		".last-prune-*",
		now.UTC().Format(time.RFC3339Nano),
		os.Rename,
		isTransientToolCacheReplaceError,
		validate,
		validate,
	)
}

// pruneToolCache removes project caches not used for maxAge and then the
// oldest caches until the total is at or below maxBytes. The scan is gated by
// a recorded completion time so it runs at most once per hour and by an
// exclusive prune lock so only one scan can run at a time. Only directories
// carrying this package's marker are considered, symlinks are never followed
// and caches whose shared lock is held are skipped.
func pruneToolCache(root string, now time.Time, maxAge time.Duration, maxBytes int64) {
	if root == "" {
		return
	}
	rootInfo, err := os.Lstat(root)
	if err != nil || rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return
	}
	locksDir := filepath.Join(root, toolCacheLocksDirName)
	locksInfo, err := os.Lstat(locksDir)
	if err != nil || locksInfo.Mode()&os.ModeSymlink != 0 || !locksInfo.IsDir() {
		return
	}
	lockFile, err := openToolCacheLockFile(filepath.Join(locksDir, toolCachePruneLockName))
	if err != nil {
		return
	}
	defer lockFile.Close()
	locked, err := tryLockToolCacheExclusive(lockFile)
	if err != nil || !locked {
		return
	}
	defer func() { _ = unlockToolCache(lockFile) }()

	if last, ok := readToolCachePruneTime(root); ok && now.Sub(last) < toolCachePruneInterval {
		return
	}
	pruneToolCacheLocked(root, now, maxAge, maxBytes)
	writeToolCachePruneTime(root, now)
}

func pruneToolCacheLocked(root string, now time.Time, maxAge time.Duration, maxBytes int64) {
	removeToolCachePendingDirs(root)
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	type candidate struct {
		name     string
		path     string
		lastUsed time.Time
		size     int64
	}
	var candidates []candidate
	for _, entry := range entries {
		name := entry.Name()
		if name == toolCacheLocksDirName || isToolCachePendingName(name) || strings.HasPrefix(name, ".") {
			continue
		}
		path := filepath.Join(root, name)
		info, lstatErr := os.Lstat(path)
		if lstatErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		if !isToolCacheMarker(filepath.Join(path, toolCacheMarkerName)) {
			continue
		}
		lastUsed, ok := readToolCacheLastUsed(path)
		if !ok {
			continue
		}
		size, ok := toolCacheDirSize(path)
		if !ok {
			continue
		}
		candidates = append(candidates, candidate{name: name, path: path, lastUsed: lastUsed, size: size})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if !candidates[i].lastUsed.Equal(candidates[j].lastUsed) {
			return candidates[i].lastUsed.Before(candidates[j].lastUsed)
		}
		return candidates[i].name < candidates[j].name
	})

	removed := make(map[string]bool, len(candidates))
	cutoff := now.Add(-maxAge)
	for _, item := range candidates {
		if item.lastUsed.Before(cutoff) && removeToolCacheProject(root, item.name, item.lastUsed) {
			removed[item.name] = true
		}
	}

	var total int64
	for _, item := range candidates {
		if !removed[item.name] {
			total += item.size
		}
	}
	if total <= maxBytes {
		return
	}
	for _, item := range candidates {
		if total <= maxBytes {
			break
		}
		if removed[item.name] {
			continue
		}
		if removeToolCacheProject(root, item.name, item.lastUsed) {
			removed[item.name] = true
			total -= item.size
		}
	}
}

func isToolCachePendingName(name string) bool {
	return strings.HasPrefix(name, toolCachePendingPrefix) && len(name) > len(toolCachePendingPrefix)
}

func removeToolCachePendingDirs(root string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !isToolCachePendingName(name) {
			continue
		}
		path := filepath.Join(root, name)
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		_ = os.RemoveAll(path)
	}
}

func newToolCachePendingName(projectName string) (string, error) {
	var buf [6]byte
	if _, err := crand.Read(buf[:]); err != nil {
		return "", err
	}
	return toolCachePendingPrefix + projectName + "-" + hex.EncodeToString(buf[:]), nil
}

func removeToolCacheProject(root, name string, expectedLastUsed time.Time) bool {
	locksDir := filepath.Join(root, toolCacheLocksDirName)
	locksInfo, err := os.Lstat(locksDir)
	if err != nil || locksInfo.Mode()&os.ModeSymlink != 0 || !locksInfo.IsDir() {
		return false
	}
	lockFile, err := openToolCacheLockFile(filepath.Join(locksDir, name+".lock"))
	if err != nil {
		return false
	}
	defer lockFile.Close()
	locked, err := tryLockToolCacheExclusive(lockFile)
	if err != nil || !locked {
		return false
	}
	defer func() { _ = unlockToolCache(lockFile) }()

	projectDir := filepath.Join(root, name)
	info, err := os.Lstat(projectDir)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false
	}
	if !isToolCacheMarker(filepath.Join(projectDir, toolCacheMarkerName)) {
		return false
	}
	lastUsed, ok := readToolCacheLastUsed(projectDir)
	if !ok || !lastUsed.Equal(expectedLastUsed) {
		return false
	}
	removeToolCacheTmpAlias(projectDir)

	// Rename the whole project directory before deleting it. If deletion is
	// interrupted, the pending name keeps the remaining tree discoverable by
	// the next prune scan; the live project name never becomes markerless.
	pendingName, err := newToolCachePendingName(name)
	if err != nil {
		return false
	}
	pendingPath := filepath.Join(root, pendingName)
	if err := os.Rename(projectDir, pendingPath); err != nil {
		return false
	}
	_ = os.RemoveAll(pendingPath)
	return true
}

// existingToolCacheLeafDirs verifies a prepared cache layout without creating
// anything and returns the leaf directories in fixed order.
func existingToolCacheLeafDirs(p Policy) ([]string, error) {
	if strings.TrimSpace(p.ToolCacheRoot) == "" {
		return nil, nil
	}
	worktreeRoot, err := canonicalRoot(p.WorktreeRoot)
	if err != nil {
		return nil, err
	}
	if toolCacheOverlaps(worktreeRoot, p.ToolCacheRoot) {
		return nil, nil
	}
	root, err := canonicalToolCacheRoot(p.ToolCacheRoot, false)
	if err != nil {
		return nil, err
	}
	if toolCacheOverlaps(worktreeRoot, root) {
		return nil, nil
	}
	locksInfo, err := os.Lstat(filepath.Join(root, toolCacheLocksDirName))
	if err != nil || locksInfo.Mode()&os.ModeSymlink != 0 || !locksInfo.IsDir() {
		return nil, fmt.Errorf("%w: %q is not a real directory", ErrToolCacheUnsafe, filepath.Join(root, toolCacheLocksDirName))
	}
	projectDir, leaves := toolCachePaths(worktreeRoot, root)
	info, err := os.Lstat(projectDir)
	if err != nil {
		return nil, fmt.Errorf("%w: stat tool cache project directory %q: %v", ErrToolCacheUnsafe, projectDir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, fmt.Errorf("%w: %q is not a real directory", ErrToolCacheUnsafe, projectDir)
	}
	if !isToolCacheMarker(filepath.Join(projectDir, toolCacheMarkerName)) {
		return nil, fmt.Errorf("%w: %q is missing its tool cache marker", ErrToolCacheUnsafe, projectDir)
	}
	if _, ok := readToolCacheLastUsed(projectDir); !ok {
		return nil, fmt.Errorf("%w: %q has an invalid last-used marker", ErrToolCacheUnsafe, projectDir)
	}
	ordered := orderedToolCacheLeaves(leaves)
	for _, leaf := range ordered {
		leafInfo, lerr := os.Lstat(leaf)
		if lerr != nil {
			return nil, fmt.Errorf("%w: stat tool cache directory %q: %v", ErrToolCacheUnsafe, leaf, lerr)
		}
		if leafInfo.Mode()&os.ModeSymlink != 0 || !leafInfo.IsDir() {
			return nil, fmt.Errorf("%w: %q is not a real directory", ErrToolCacheUnsafe, leaf)
		}
	}
	return ordered, nil
}
