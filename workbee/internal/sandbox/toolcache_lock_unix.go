//go:build darwin || linux

package sandbox

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

const openNoFollowFlag = syscall.O_NOFOLLOW

func openToolCacheLockFile(path string) (*os.File, error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%w: lock %q is not a regular file", ErrToolCacheUnsafe, path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: stat tool cache lock %q: %v", ErrToolCacheUnsafe, path, err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|openNoFollowFlag, 0o600)
	if err != nil {
		return nil, fmt.Errorf("%w: open tool cache lock %q: %v", ErrToolCacheUnsafe, path, err)
	}
	return f, nil
}

func lockToolCacheShared(f *os.File) error {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		return err
	}
}

func tryLockToolCacheExclusive(f *os.File) (bool, error) {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return true, nil
	}
}

func unlockToolCache(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
