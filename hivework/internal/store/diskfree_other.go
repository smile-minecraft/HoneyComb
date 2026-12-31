//go:build !darwin && !dragonfly && !freebsd && !linux && !openbsd && !windows

package store

import "errors"

// ErrDiskFreeUnsupported reports a platform the free-space probe does not
// cover. The store treats it as "cannot prove there is room" and skips the
// rebuild instead of failing.
var ErrDiskFreeUnsupported = errors.New("store: free disk space is not available on this platform")

// diskFreeBytes reports that this platform cannot measure free space.
func diskFreeBytes(string) (uint64, error) {
	return 0, ErrDiskFreeUnsupported
}
