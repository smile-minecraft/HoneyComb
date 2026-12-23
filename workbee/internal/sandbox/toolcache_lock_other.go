//go:build !darwin && !linux && !windows

package sandbox

import (
	"errors"
	"fmt"
	"os"
)

const openNoFollowFlag = 0

func openToolCacheLockFile(path string) (*os.File, error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%w: lock %q is not a regular file", ErrToolCacheUnsafe, path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: stat tool cache lock %q: %v", ErrToolCacheUnsafe, path, err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("%w: open tool cache lock %q: %v", ErrToolCacheUnsafe, path, err)
	}
	return f, nil
}

func lockToolCacheShared(*os.File) error { return nil }

func tryLockToolCacheExclusive(*os.File) (bool, error) { return true, nil }

func unlockToolCache(*os.File) error { return nil }
