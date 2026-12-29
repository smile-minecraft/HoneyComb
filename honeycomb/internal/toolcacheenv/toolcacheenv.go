// Package toolcacheenv builds the environment overlay that points every
// external ACP agent started by honeycombd at one shared, per-project toolchain
// cache and throttles the build parallelism of a single agent process.
//
// A Studio session runs in its own git worktree, so every agent would compile
// the same project into a cold cache of its own and would spawn as many
// compiler jobs as the machine has cores. Prepare derives one cache layout from
// the repository the worktree belongs to - the main checkout, found through
// WorkingDir/.git and its commondir - so every worktree of one repository
// shares the same GOCACHE, CARGO_TARGET_DIR and package manager caches, and
// every agent gets the same bounded number of build jobs.
//
// The package never writes into the working directory or the home directory of
// the user: everything it creates lives below CacheRoot. It never points a
// read-only dependency cache such as GOMODCACHE or CARGO_HOME anywhere else,
// because those stay where the host configured them.
package toolcacheenv

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// EnvOverlay is the set of environment variables an agent process receives on
// top of its own environment. It is a plain map so a caller can hand it to
// os/exec, a PTY or an ACP session without converting it.
type EnvOverlay = map[string]string

const (
	// dirMode is the permission of every directory this package creates. A
	// cache is only readable by the user that runs the agents.
	dirMode os.FileMode = 0o700

	markerName   = ".honeycomb-toolcache"
	markerBody   = "honeycomb toolcacheenv v1\n"
	lastUsedName = ".last-used"

	// repoKeyHashLen is how many hex characters of the repository path hash
	// name a shared cache, so two repositories with the same folder name never
	// share one cache.
	repoKeyHashLen = 12
	// repoKeyBaseMax bounds the readable part of a cache directory name.
	repoKeyBaseMax = 24
	// maxMetaBytes bounds the git metadata files this package reads.
	maxMetaBytes = 4096
)

var (
	// errUnsafeCache reports a cache directory that is a symlink, a file or
	// something else than the real directory this package created.
	errUnsafeCache = errors.New("toolcacheenv: unsafe cache directory")
	// errInvalidRoot reports a cache root that cannot be used at all.
	errInvalidRoot = errors.New("toolcacheenv: invalid cache root")
	// errNoRepoRoot reports a config that names neither a project root nor a
	// working directory, so no shared cache key can be derived.
	errNoRepoRoot = errors.New("toolcacheenv: no project root or working dir to derive a cache key")
)

// leaf is one cache directory below the shared project cache together with the
// variables that point toolchains at it. GOMODCACHE and CARGO_HOME are
// deliberately absent: those hold downloaded dependencies and stay where the
// host configured them, so this package never moves or overrides them.
type leaf struct {
	name string
	vars []string
}

// leaves are the per-project cache directories in a fixed order.
var leaves = []leaf{
	{name: "gocache", vars: []string{"GOCACHE"}},
	{name: "cargo-target", vars: []string{"CARGO_TARGET_DIR"}},
	{name: "xdg-cache", vars: []string{"XDG_CACHE_HOME"}},
	{name: "npm", vars: []string{"npm_config_cache"}},
	{name: "pnpm-store", vars: []string{"pnpm_config_store_dir"}},
	{name: "pnpm-cache", vars: []string{"pnpm_config_cache_dir"}},
	{name: "yarn", vars: []string{"YARN_CACHE_FOLDER"}},
	{name: "bun", vars: []string{"BUN_INSTALL_CACHE_DIR"}},
	{name: "pip", vars: []string{"PIP_CACHE_DIR"}},
	{name: "uv", vars: []string{"UV_CACHE_DIR"}},
	{name: "ruff", vars: []string{"RUFF_CACHE_DIR"}},
	{name: "mypy", vars: []string{"MYPY_CACHE_DIR"}},
	{name: "gradle", vars: []string{"GRADLE_USER_HOME"}},
}

// Config describes one agent launch.
type Config struct {
	// CacheRoot is the directory every shared project cache lives in. Empty
	// disables the cache overlay; only the thread throttle is returned.
	CacheRoot string
	// ProjectRoot is the checkout the session belongs to. When it is empty the
	// repository is derived from WorkingDir.
	ProjectRoot string
	// WorkingDir is the folder an agent runs in, usually a session worktree.
	WorkingDir string
	// MaxJobs bounds how many compiler jobs one agent process may run. Zero or
	// less leaves the parallelism of the machine untouched.
	MaxJobs int
	// ShareBuildCaches enables the shared cache overlay. False returns the
	// thread throttle alone.
	ShareBuildCaches bool
}

// Prepare creates the shared project cache below cfg.CacheRoot and returns the
// environment overlay that points every toolchain of an agent at it.
//
// The cache directory is derived from the repository of cfg.ProjectRoot or,
// when that is empty, from the repository cfg.WorkingDir belongs to, so the
// main checkout and every linked worktree of one repository get the same
// GOCACHE and CARGO_TARGET_DIR. A cache root that overlaps the working
// directory, the project root or the repository itself is skipped: the overlay
// then holds the thread throttle only and nothing is written into the checkout.
func Prepare(cfg Config) (EnvOverlay, error) {
	throttle := throttleOverlay(cfg.MaxJobs)
	if !cfg.ShareBuildCaches {
		return throttle, nil
	}
	rawCacheRoot := strings.TrimSpace(cfg.CacheRoot)
	if rawCacheRoot == "" {
		return throttle, nil
	}
	start := strings.TrimSpace(cfg.ProjectRoot)
	if start == "" {
		start = strings.TrimSpace(cfg.WorkingDir)
	}
	if start == "" {
		return nil, errNoRepoRoot
	}
	identity := repoIdentity(start)
	if identity == "" {
		return nil, errNoRepoRoot
	}
	absCacheRoot, err := filepath.Abs(rawCacheRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve %q: %v", errInvalidRoot, rawCacheRoot, err)
	}
	if cleanCacheRoot := filepath.Clean(absCacheRoot); isFilesystemRoot(cleanCacheRoot) {
		return nil, fmt.Errorf("%w: %q is a filesystem root", errInvalidRoot, cleanCacheRoot)
	}
	if overlapsAny(rawCacheRoot, cfg.WorkingDir, cfg.ProjectRoot, identity) {
		return throttle, nil
	}
	root, err := ensureCacheRoot(rawCacheRoot)
	if err != nil {
		return nil, err
	}
	projectDir, err := ensureProjectDir(root, repoKey(identity))
	if err != nil {
		return nil, err
	}
	overlay := make(EnvOverlay, len(leaves)+len(throttle))
	for _, item := range leaves {
		dir, dirErr := ensureLeaf(projectDir, item.name)
		if dirErr != nil {
			return nil, dirErr
		}
		for _, name := range item.vars {
			overlay[name] = dir
		}
	}
	if err := writeLastUsed(projectDir, time.Now()); err != nil {
		return nil, err
	}
	for name, value := range throttle {
		overlay[name] = value
	}
	return overlay, nil
}

// Apply merges an overlay into a base environment and returns a new map, so
// the caller keeps its own map untouched. A variable the caller already sets
// with a value of its own is never overwritten: an explicit setting of the
// user or of the agent wins over the shared cache.
func Apply(base map[string]string, overlay map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(overlay))
	for name, value := range base {
		out[name] = value
	}
	for name, value := range overlay {
		if current, ok := out[name]; ok && strings.TrimSpace(current) != "" {
			continue
		}
		out[name] = value
	}
	return out
}

// Prune reclaims shared project caches. A cache whose last use is older than
// maxAge is removed, and the oldest remaining caches are removed until the
// total is at or below maxBytes. A zero maxAge disables the age rule and a
// maxBytes of zero or less disables the size rule.
//
// Only directories that carry this package's marker are considered, symlinks
// are never followed and a cache root that does not exist yet is not an error.
func Prune(cacheRoot string, now time.Time, maxAge time.Duration, maxBytes int64) error {
	raw := strings.TrimSpace(cacheRoot)
	if raw == "" {
		return nil
	}
	if maxAge <= 0 && maxBytes <= 0 {
		return nil
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return fmt.Errorf("%w: resolve %q: %v", errInvalidRoot, raw, err)
	}
	root := filepath.Clean(abs)
	info, err := os.Lstat(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("%w: stat %q: %v", errInvalidRoot, root, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w: %q is not a real directory", errUnsafeCache, root)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return fmt.Errorf("%w: read %q: %v", errInvalidRoot, root, err)
	}

	type candidate struct {
		name     string
		path     string
		lastUsed time.Time
		size     int64
	}
	candidates := make([]candidate, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		path := filepath.Join(root, name)
		if requireRealDir(path) != nil {
			continue
		}
		if ok, markerErr := markerMatches(filepath.Join(path, markerName)); markerErr != nil || !ok {
			continue
		}
		lastUsed, ok := readLastUsed(path)
		if !ok {
			continue
		}
		size, ok := dirSize(path)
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

	var errs []error
	removed := make(map[string]bool, len(candidates))
	if maxAge > 0 {
		cutoff := now.Add(-maxAge)
		for _, item := range candidates {
			if !item.lastUsed.Before(cutoff) {
				continue
			}
			if removeErr := removeProjectDir(item.path); removeErr != nil {
				errs = append(errs, removeErr)
				continue
			}
			removed[item.name] = true
		}
	}
	if maxBytes > 0 {
		var total int64
		for _, item := range candidates {
			if !removed[item.name] {
				total += item.size
			}
		}
		for _, item := range candidates {
			if total <= maxBytes {
				break
			}
			if removed[item.name] {
				continue
			}
			if removeErr := removeProjectDir(item.path); removeErr != nil {
				errs = append(errs, removeErr)
				continue
			}
			removed[item.name] = true
			total -= item.size
		}
	}
	return errors.Join(errs...)
}

// throttleOverlay bounds the compiler parallelism of one agent process.
func throttleOverlay(maxJobs int) EnvOverlay {
	if maxJobs <= 0 {
		return nil
	}
	value := strconv.Itoa(maxJobs)
	return EnvOverlay{
		"GOMAXPROCS":                 value,
		"CARGO_BUILD_JOBS":           value,
		"CMAKE_BUILD_PARALLEL_LEVEL": value,
	}
}

// repoIdentity returns the absolute path that identifies the repository start
// belongs to: the main checkout of a linked worktree, or the folder itself when
// no git repository is found.
func repoIdentity(start string) string {
	abs, err := filepath.Abs(start)
	if err != nil {
		return ""
	}
	clean := filepath.Clean(abs)
	if root := resolveRepoRoot(clean); root != "" {
		return root
	}
	return clean
}

// resolveRepoRoot walks up from start until it finds the .git entry of a
// repository. A .git directory is a checkout of its own; a .git file points at
// the git directory of a linked worktree, whose commondir names the git
// directory shared with the main checkout. Both forms resolve to the folder of
// the main checkout, so every worktree of one repository gets one cache.
func resolveRepoRoot(start string) string {
	dir := start
	for {
		gitPath := filepath.Join(dir, ".git")
		info, err := os.Lstat(gitPath)
		switch {
		case err == nil:
			if info.Mode().IsRegular() {
				if common := commonDirFromGitFile(gitPath); common != "" {
					return rootFromCommonDir(common)
				}
			}
			return dir
		case !errors.Is(err, os.ErrNotExist):
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// commonDirFromGitFile reads a .git file of a linked worktree and returns the
// git directory shared with the main checkout.
func commonDirFromGitFile(gitFilePath string) string {
	data, err := readSmallFile(gitFilePath)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(data))
	const prefix = "gitdir:"
	if len(line) <= len(prefix) || !strings.EqualFold(line[:len(prefix)], prefix) {
		return ""
	}
	gitDir := strings.TrimSpace(line[len(prefix):])
	if gitDir == "" {
		return ""
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(filepath.Dir(gitFilePath), gitDir)
	}
	gitDir = filepath.Clean(gitDir)
	if data, err := readSmallFile(filepath.Join(gitDir, "commondir")); err == nil {
		common := strings.TrimSpace(string(data))
		if common != "" {
			if !filepath.IsAbs(common) {
				common = filepath.Join(gitDir, common)
			}
			return filepath.Clean(common)
		}
	}
	return gitDir
}

// rootFromCommonDir returns the checkout a shared git directory belongs to.
func rootFromCommonDir(commonDir string) string {
	clean := filepath.Clean(commonDir)
	parts := strings.Split(clean, string(filepath.Separator))
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i] != ".git" {
			continue
		}
		root := strings.Join(parts[:i], string(filepath.Separator))
		if root == "" {
			return string(filepath.Separator)
		}
		return root
	}
	return clean
}

// repoKey names the shared cache directory of one repository. The readable
// part keeps a cache easy to recognise and the hash keeps two repositories
// apart even when they share a folder name.
func repoKey(identity string) string {
	sum := sha256.Sum256([]byte(identity))
	base := filepath.Base(identity)
	var b strings.Builder
	for i := 0; i < len(base) && b.Len() < repoKeyBaseMax; i++ {
		c := base[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
			b.WriteByte(c)
		default:
			b.WriteByte('_')
		}
	}
	name := strings.Trim(b.String(), "_-")
	if name == "" {
		name = "repo"
	}
	return name + "-" + hex.EncodeToString(sum[:])[:repoKeyHashLen]
}

// ensureCacheRoot creates the cache root and returns its resolved path. A root
// that is a symlink or a filesystem root is refused, and the resolved path
// keeps every directory this package creates below a real path.
func ensureCacheRoot(raw string) (string, error) {
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("%w: resolve %q: %v", errInvalidRoot, raw, err)
	}
	clean := filepath.Clean(abs)
	if isFilesystemRoot(clean) {
		return "", fmt.Errorf("%w: %q is a filesystem root", errInvalidRoot, clean)
	}
	if err := os.MkdirAll(clean, dirMode); err != nil {
		return "", fmt.Errorf("%w: create %q: %v", errInvalidRoot, clean, err)
	}
	if err := requireRealDir(clean); err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", fmt.Errorf("%w: resolve %q: %v", errInvalidRoot, clean, err)
	}
	resolved = filepath.Clean(resolved)
	if err := requireRealDir(resolved); err != nil {
		return "", err
	}
	return resolved, nil
}

// ensureProjectDir creates the shared cache directory of one repository and
// makes sure it is a real directory owned by this package.
func ensureProjectDir(root, key string) (string, error) {
	dir := filepath.Join(root, key)
	mkErr := os.Mkdir(dir, dirMode)
	created := mkErr == nil
	if mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
		return "", fmt.Errorf("%w: create %q: %v", errInvalidRoot, dir, mkErr)
	}
	if err := requireRealDir(dir); err != nil {
		return "", err
	}
	if err := ensureMarker(dir, created); err != nil {
		return "", err
	}
	return dir, nil
}

// ensureMarker writes the ownership marker of a shared cache. A directory that
// already carries a valid marker is reused; a directory without one is only
// adopted while it is still empty, so a folder of somebody else is never
// turned into a cache.
func ensureMarker(dir string, created bool) error {
	path := filepath.Join(dir, markerName)
	ok, err := markerMatches(path)
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	if !created {
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			return fmt.Errorf("%w: read %q: %v", errUnsafeCache, dir, readErr)
		}
		if len(entries) > 0 {
			return fmt.Errorf("%w: %q exists without a valid tool cache marker", errUnsafeCache, dir)
		}
	}
	file, openErr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if openErr != nil {
		if errors.Is(openErr, os.ErrExist) {
			// Another agent created the marker while this one was writing it.
			existing, markerErr := markerMatches(path)
			if markerErr != nil {
				return markerErr
			}
			if existing {
				return nil
			}
			return fmt.Errorf("%w: tool cache marker %q has unexpected content", errUnsafeCache, path)
		}
		return fmt.Errorf("%w: create tool cache marker %q: %v", errUnsafeCache, path, openErr)
	}
	if _, writeErr := file.WriteString(markerBody); writeErr != nil {
		_ = file.Close()
		return fmt.Errorf("%w: write tool cache marker %q: %v", errUnsafeCache, path, writeErr)
	}
	if closeErr := file.Close(); closeErr != nil {
		return fmt.Errorf("%w: close tool cache marker %q: %v", errUnsafeCache, path, closeErr)
	}
	return nil
}

// markerMatches reports whether path is a regular file holding this package's
// marker. A symlink or any other kind of entry is an error, not a mismatch.
func markerMatches(path string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("%w: stat tool cache marker %q: %v", errUnsafeCache, path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return false, fmt.Errorf("%w: tool cache marker %q is not a regular file", errUnsafeCache, path)
	}
	data, err := readSmallFile(path)
	if err != nil {
		return false, fmt.Errorf("%w: read tool cache marker %q: %v", errUnsafeCache, path, err)
	}
	return string(data) == markerBody, nil
}

// ensureLeaf creates one cache directory below a shared project cache and
// refuses a symlink, a file or a link swapped in by somebody else.
func ensureLeaf(projectDir, name string) (string, error) {
	dir := filepath.Join(projectDir, name)
	if err := os.Mkdir(dir, dirMode); err != nil && !errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("%w: create %q: %v", errInvalidRoot, dir, err)
	}
	if err := requireRealDir(dir); err != nil {
		return "", err
	}
	return dir, nil
}

// requireRealDir refuses a symlink, a file or a missing directory.
func requireRealDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("%w: stat %q: %v", errUnsafeCache, path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w: %q is not a real directory", errUnsafeCache, path)
	}
	return nil
}

// writeLastUsed records when a shared cache was used last, which Prune reads to
// reclaim caches nobody touched for a while.
func writeLastUsed(projectDir string, now time.Time) error {
	path := filepath.Join(projectDir, lastUsedName)
	tmp, err := os.CreateTemp(projectDir, ".last-used-*")
	if err != nil {
		return fmt.Errorf("%w: create last-used file in %q: %v", errUnsafeCache, projectDir, err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(now.UTC().Format(time.RFC3339Nano)); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("%w: write last-used file in %q: %v", errUnsafeCache, projectDir, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("%w: close last-used file in %q: %v", errUnsafeCache, projectDir, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("%w: replace last-used file in %q: %v", errUnsafeCache, projectDir, err)
	}
	return nil
}

// readLastUsed returns the recorded last use of a shared cache.
func readLastUsed(projectDir string) (time.Time, bool) {
	data, err := readSmallFile(filepath.Join(projectDir, lastUsedName))
	if err != nil {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data)))
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

// removeProjectDir deletes one shared cache after checking it is still a real
// directory.
func removeProjectDir(path string) error {
	if err := requireRealDir(path); err != nil {
		return err
	}
	if err := os.RemoveAll(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: remove %q: %v", errInvalidRoot, path, err)
	}
	return nil
}

// dirSize totals the regular files of a shared cache without following a
// symlink.
func dirSize(root string) (int64, bool) {
	var total int64
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 || entry.IsDir() {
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

// overlapsAny reports whether the cache root and any of the given folders
// contain each other, comparing the resolved paths too so a worktree behind a
// symlink is still recognised.
func overlapsAny(cacheRoot string, others ...string) bool {
	cachePaths := pathVariants(cacheRoot)
	if len(cachePaths) == 0 {
		return false
	}
	for _, other := range others {
		if strings.TrimSpace(other) == "" {
			continue
		}
		for _, otherPath := range pathVariants(other) {
			for _, cachePath := range cachePaths {
				if within(cachePath, otherPath) || within(otherPath, cachePath) {
					return true
				}
			}
		}
	}
	return false
}

// pathVariants returns the absolute form of a path and, when it can be
// resolved, the form with every symlink of its ancestors replaced.
func pathVariants(raw string) []string {
	abs, err := filepath.Abs(strings.TrimSpace(raw))
	if err != nil {
		return nil
	}
	clean := filepath.Clean(abs)
	out := []string{clean}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		if resolved = filepath.Clean(resolved); resolved != clean {
			out = append(out, resolved)
		}
		return out
	}
	ancestor := clean
	for {
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return out
		}
		ancestor = parent
		if _, err := os.Lstat(ancestor); err != nil {
			continue
		}
		resolved, err := filepath.EvalSymlinks(ancestor)
		if err != nil {
			return out
		}
		rest, err := filepath.Rel(ancestor, clean)
		if err != nil {
			return out
		}
		candidate := filepath.Clean(filepath.Join(resolved, rest))
		if candidate != clean {
			out = append(out, candidate)
		}
		return out
	}
}

// within reports whether child is parent itself or lies below it.
func within(child, parent string) bool {
	if child == parent {
		return true
	}
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return !filepath.IsAbs(rel)
}

// isFilesystemRoot reports whether path is a volume root.
func isFilesystemRoot(path string) bool {
	if path == string(filepath.Separator) {
		return true
	}
	return path == filepath.VolumeName(path)+string(filepath.Separator)
}

// readSmallFile reads a git metadata file without trusting its size.
func readSmallFile(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxMetaBytes))
	if err != nil {
		return nil, err
	}
	return data, nil
}
