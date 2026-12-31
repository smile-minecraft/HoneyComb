//go:build darwin || dragonfly || freebsd || linux || openbsd

package store

import "syscall"

// diskFreeBytes reports how many bytes are available to the current user on
// the file system that holds path. It only uses the standard library, so the
// store keeps building with CGO_ENABLED=0 on every platform.
func diskFreeBytes(path string) (uint64, error) {
	var stats syscall.Statfs_t
	if err := syscall.Statfs(path, &stats); err != nil {
		return 0, err
	}
	// Bavail is what an unprivileged writer may still use; Bfree also counts
	// the blocks reserved for root.
	return uint64(stats.Bavail) * uint64(stats.Bsize), nil
}
