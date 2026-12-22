package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrDataDirInUse reports a data directory another honeycombd process holds. One
// data directory holds one settings file, one database and one plugin root, so a
// second daemon in the same directory would race with the one already serving
// it.
var ErrDataDirInUse = errors.New("honeycombd: data directory is already in use by another daemon")

// dataLockFileName is the lock file inside the data directory. The lock is an
// operating-system lock on the file, not the file itself: the kernel drops it
// when the process ends, so a daemon killed with SIGKILL never blocks the next
// start. The file stays on disk because removing it would let two processes lock
// two different files of the same path.
const dataLockFileName = "honeycombd.lock"

// dataDirLock is the exclusive hold of one daemon on its data directory.
type dataDirLock struct {
	file *os.File
}

// acquireDataDirLock takes the exclusive lock of dataDir without waiting. A lock
// another process holds is reported as ErrDataDirInUse.
func acquireDataDirLock(dataDir string) (*dataDirLock, error) {
	path := filepath.Join(dataDir, dataLockFileName)
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("honeycombd: open the data directory lock %s: %w", path, err)
	}
	if err := lockFile(file); err != nil {
		_ = file.Close()
		if errors.Is(err, errLockHeld) {
			return nil, fmt.Errorf("%w: %s", ErrDataDirInUse, dataDir)
		}
		return nil, fmt.Errorf("honeycombd: lock the data directory %s: %w", dataDir, err)
	}
	return &dataDirLock{file: file}, nil
}

// release drops the lock and closes the lock file. It is safe on a nil lock, so
// a daemon that never took one closes cleanly.
func (l *dataDirLock) release() error {
	if l == nil || l.file == nil {
		return nil
	}
	file := l.file
	l.file = nil
	unlockErr := unlockFile(file)
	closeErr := file.Close()
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}
