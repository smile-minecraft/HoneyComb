//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// errLockHeld reports a lock another process holds.
var errLockHeld = errors.New("the lock is held by another process")

// lockFile takes the exclusive, non-blocking flock of file. The kernel releases
// it when the process ends, including after SIGKILL, so a killed daemon never
// leaves its data directory locked.
func lockFile(file *os.File) error {
	err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, syscall.EWOULDBLOCK), errors.Is(err, syscall.EAGAIN), errors.Is(err, syscall.EACCES):
		return errLockHeld
	default:
		return fmt.Errorf("flock %s: %w", file.Name(), err)
	}
}

// unlockFile releases the flock of file.
func unlockFile(file *os.File) error {
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_UN); err != nil {
		return fmt.Errorf("unlock %s: %w", file.Name(), err)
	}
	return nil
}
