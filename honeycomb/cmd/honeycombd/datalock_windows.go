//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// errLockHeld reports a lock another process holds.
var errLockHeld = errors.New("the lock is held by another process")

// lockFile takes the exclusive, non-blocking lock of the first byte of file.
// Windows releases it when the handle closes, including after the process ends,
// so a killed daemon never leaves its data directory locked.
func lockFile(file *os.File) error {
	overlapped := new(windows.Overlapped)
	err := windows.LockFileEx(
		windows.Handle(file.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0,
		1,
		0,
		overlapped,
	)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, windows.ERROR_LOCK_VIOLATION):
		return errLockHeld
	default:
		return fmt.Errorf("LockFileEx %s: %w", file.Name(), err)
	}
}

// unlockFile releases the lock of the first byte of file.
func unlockFile(file *os.File) error {
	overlapped := new(windows.Overlapped)
	if err := windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, overlapped); err != nil {
		return fmt.Errorf("UnlockFileEx %s: %w", file.Name(), err)
	}
	return nil
}
