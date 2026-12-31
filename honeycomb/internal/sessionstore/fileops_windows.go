//go:build windows

package sessionstore

import (
	"errors"
	"os"
	"syscall"
	"time"
)

// replaceFile renames a transcript or a legacy file over its destination.
// Windows refuses the rename while the destination or the file that was just
// written is still held by an antivirus scan or the indexer, so a refusal that
// says "not now" is retried for about a second instead of failing the write.
func replaceFile(tmp, path string) error {
	return retryFileOp(func() error { return os.Rename(tmp, path) })
}

// removeFile deletes a transcript of a retired legacy file with the same
// patience: an open handle held by another goroutine or a scanner clears in a
// moment.
func removeFile(path string) error {
	return retryFileOp(func() error { return os.Remove(path) })
}

// retryFileOp runs op until it succeeds, the file is gone or the error is one
// waiting cannot fix. The delays double up to a short ceiling.
func retryFileOp(op func() error) error {
	const attempts = 8
	delay := 10 * time.Millisecond
	var err error
	for attempt := 0; attempt < attempts; attempt++ {
		err = op()
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return err
		}
		if !retryableFileError(err) {
			return err
		}
		if attempt == attempts-1 {
			break
		}
		time.Sleep(delay)
		if delay < 200*time.Millisecond {
			delay *= 2
		}
	}
	return err
}

// retryableFileError reports the Windows errors a transient holder produces:
// access denied, a sharing violation or a lock violation. Only access denied
// has a name in the syscall package, so the other two are spelled as their
// Windows error numbers.
func retryableFileError(err error) bool {
	const (
		errorSharingViolation = syscall.Errno(32)
		errorLockViolation    = syscall.Errno(33)
	)
	return errors.Is(err, syscall.ERROR_ACCESS_DENIED) ||
		errors.Is(err, errorSharingViolation) ||
		errors.Is(err, errorLockViolation)
}
