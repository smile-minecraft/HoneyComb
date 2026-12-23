// Package dataroot derives the on-disk locations WorkBee writes from a single
// data root.
//
// WorkBee spills sandbox output, spills CodeMode output, caches the models.dev
// catalog and creates linked worktrees. With no data root configured every one
// of those lands on the system disk through the documented process defaults.
// When an embedder mounts a data volume, all of them are derived from that one
// root instead:
//
//	<data>/spill/sandbox              sandbox output spill files
//	<data>/spill/codemode             CodeMode output spill files
//	<data>/cache                      caches, e.g. the models.dev catalog
//	<data>/cache/toolchains           per-project sandbox toolchain caches
//	<data>/worktrees/<name>-<hash>    the linked worktree pool of one repository
//
// A Layout is a value: it reads no environment, keeps no global state and its
// zero value means "no data root configured", in which case every derived path
// is empty and callers keep their historical defaults.
package dataroot

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
)

// Directory names below a data root.
const (
	spillDirName      = "spill"
	sandboxDirName    = "sandbox"
	codemodeDirName   = "codemode"
	cacheDirName      = "cache"
	toolchainsDirName = "toolchains"
	worktreesDirName  = "worktrees"
)

// volumesRoot is the mount table of macOS: every external volume appears as
// /Volumes/<name>.
const volumesRoot = "/Volumes"

// poolHashBytes is how many hex digits of the repository path hash name a
// per repository worktree pool.
const poolHashBytes = 12

var (
	// ErrInvalidRoot reports a data root that cannot be derived from, such as a
	// filesystem root or a path carrying control characters.
	ErrInvalidRoot = errors.New("dataroot: invalid data root")
	// ErrInvalidRepo reports a repository path that cannot name a worktree pool.
	ErrInvalidRepo = errors.New("dataroot: invalid repository path")
	// ErrVolumeNotMounted reports a data root below /Volumes/<name> while that
	// volume is not mounted. Creating the tree would silently write to the
	// system disk instead of the volume.
	ErrVolumeNotMounted = errors.New("dataroot: data root volume is not mounted")
)

// Layout is the set of directories WorkBee writes below one data root. The
// zero value means "no data root configured": every derived path is empty and
// callers keep their documented defaults. A Layout is safe to share.
type Layout struct {
	root string
}

// Options tunes how ResolveWith inspects a data root. The zero value uses the
// host operating system and the real mount table.
type Options struct {
	// GOOS overrides runtime.GOOS when deciding whether the macOS /Volumes
	// guard applies, so a test can exercise the guard on any host.
	GOOS string
	// VolumeMounted reports whether the /Volumes/<name> directory is a mounted
	// volume. Nil compares its device id with the device id of /Volumes.
	VolumeMounted func(volumePath string) (bool, error)
}

// Resolve derives the layout of root. An empty root selects the zero Layout:
// no data root configured and no error, which keeps the historical defaults.
func Resolve(root string) (Layout, error) { return ResolveWith(root, Options{}) }

// ResolveWith derives the layout of root with opts applied.
//
// The root is resolved to an absolute path. A root below /Volumes/<name> on
// macOS is rejected with ErrVolumeNotMounted when that volume is not mounted,
// and nothing is created: an unmounted volume path resolves to a plain
// directory on the system disk, which is exactly what a data root must never
// write to.
func ResolveWith(root string, opts Options) (Layout, error) {
	trimmed := strings.TrimSpace(root)
	if trimmed == "" {
		return Layout{}, nil
	}
	if strings.ContainsAny(trimmed, "\x00\r\n") {
		return Layout{}, fmt.Errorf("%w: data root contains control characters", ErrInvalidRoot)
	}
	absolute, err := filepath.Abs(trimmed)
	if err != nil {
		return Layout{}, fmt.Errorf("%w: resolve data root %q: %v", ErrInvalidRoot, trimmed, err)
	}
	absolute = filepath.Clean(absolute)
	if absolute == string(filepath.Separator) || absolute == filepath.VolumeName(absolute)+string(filepath.Separator) {
		return Layout{}, fmt.Errorf("%w: data root must not be a filesystem root", ErrInvalidRoot)
	}
	if err := checkVolumeMounted(absolute, opts); err != nil {
		return Layout{}, err
	}
	return Layout{root: absolute}, nil
}

// Root reports the absolute data root, empty when none is configured.
func (l Layout) Root() string { return l.root }

// Configured reports whether a data root is set.
func (l Layout) Configured() bool { return l.root != "" }

// SpillDir reports <data>/spill, the parent of every spill directory.
func (l Layout) SpillDir() string { return l.below(spillDirName) }

// SandboxSpillDir reports <data>/spill/sandbox, the default spill directory of
// sandbox command output.
func (l Layout) SandboxSpillDir() string { return l.below(spillDirName, sandboxDirName) }

// CodemodeSpillDir reports <data>/spill/codemode, the default spill directory
// of CodeMode script output.
func (l Layout) CodemodeSpillDir() string { return l.below(spillDirName, codemodeDirName) }

// CacheDir reports <data>/cache, the directory of every on-disk cache, such as
// the models.dev catalog.
func (l Layout) CacheDir() string { return l.below(cacheDirName) }

// ToolchainCacheDir reports <data>/cache/toolchains, the per-project cache
// root of sandboxed toolchains (Go, npm, pip, cargo and similar caches).
func (l Layout) ToolchainCacheDir() string { return l.below(cacheDirName, toolchainsDirName) }

// WorktreesDir reports <data>/worktrees, the parent of every repository pool.
func (l Layout) WorktreesDir() string { return l.below(worktreesDirName) }

// WorktreePoolDir reports the linked worktree pool of repoRoot below the data
// root: <data>/worktrees/<repo name>-<hash>. The hash covers the absolute
// repository path, so two repositories sharing a base name never share a pool.
//
// An unconfigured layout reports an empty directory and no error, which leaves
// the caller's default pool location in place.
func (l Layout) WorktreePoolDir(repoRoot string) (string, error) {
	if !l.Configured() {
		return "", nil
	}
	trimmed := strings.TrimSpace(repoRoot)
	if trimmed == "" {
		return "", fmt.Errorf("%w: repository path is required", ErrInvalidRepo)
	}
	if strings.ContainsAny(trimmed, "\x00\r\n") {
		return "", fmt.Errorf("%w: repository path contains control characters", ErrInvalidRepo)
	}
	absolute, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: resolve repository path %q: %v", ErrInvalidRepo, trimmed, err)
	}
	return filepath.Join(l.WorktreesDir(), poolDirName(filepath.Clean(absolute))), nil
}

// below joins the path parts below the data root, reporting an empty string
// when the layout carries no root.
func (l Layout) below(parts ...string) string {
	if !l.Configured() {
		return ""
	}
	return filepath.Join(append([]string{l.root}, parts...)...)
}

// poolDirName builds the per repository pool directory name: the base name of
// the repository plus the first 12 hex digits of the SHA-256 of its absolute
// path.
func poolDirName(absolute string) string {
	sum := sha256.Sum256([]byte(absolute))
	name := filepath.Base(absolute)
	switch name {
	case "", ".", "..", string(filepath.Separator):
		name = "repo"
	}
	encoded := hex.EncodeToString(sum[:])
	return name + "-" + encoded[:poolHashBytes]
}

// checkVolumeMounted enforces the macOS fail-closed guard: a data root below
// /Volumes/<name> requires that volume to be mounted.
func checkVolumeMounted(absolute string, opts Options) error {
	goos := strings.TrimSpace(opts.GOOS)
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos != "darwin" {
		return nil
	}
	volume, ok := volumeRootOf(absolute)
	if !ok {
		return nil
	}
	mounted := opts.VolumeMounted
	if mounted == nil {
		mounted = defaultVolumeMounted
	}
	isMounted, err := mounted(volume)
	if err != nil {
		return fmt.Errorf("%w: check %s: %w", ErrVolumeNotMounted, volume, err)
	}
	if !isMounted {
		return fmt.Errorf("%w: %s is not a mounted volume; mount the volume or point the data root at another disk", ErrVolumeNotMounted, volume)
	}
	return nil
}

// volumeRootOf reports the /Volumes/<name> directory that contains absolute,
// and false when absolute is not below a named volume.
func volumeRootOf(absolute string) (string, bool) {
	rest, err := filepath.Rel(volumesRoot, absolute)
	if err != nil {
		return "", false
	}
	if rest == "." || rest == ".." || strings.HasPrefix(rest, ".."+string(filepath.Separator)) {
		return "", false
	}
	name := rest
	if index := strings.IndexByte(rest, filepath.Separator); index >= 0 {
		name = rest[:index]
	}
	if name == "" || name == "." || name == ".." {
		return "", false
	}
	return filepath.Join(volumesRoot, name), true
}
