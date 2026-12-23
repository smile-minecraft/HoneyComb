//go:build windows

package sandbox

import (
	"errors"
	"os"
	"syscall"
)

const (
	windowsErrorSharingViolation syscall.Errno = 32
	windowsErrorLockViolation    syscall.Errno = 33
)

// isTransientToolCacheReplaceError reports Windows sharing and access-denied
// failures caused by another runner reading or replacing the same small cache
// record at the same time.
func isTransientToolCacheReplaceError(err error) bool {
	return errors.Is(err, os.ErrPermission) ||
		errors.Is(err, syscall.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windowsErrorSharingViolation) ||
		errors.Is(err, windowsErrorLockViolation)
}

// isTransientToolCacheReadError reports failures a reader can see while
// another runner replaces a cache record on Windows.
func isTransientToolCacheReadError(err error) bool {
	return isTransientToolCacheReplaceError(err)
}
