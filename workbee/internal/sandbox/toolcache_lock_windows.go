//go:build windows

package sandbox

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

const openNoFollowFlag = 0

const (
	lockfileFailImmediately = 0x00000001
	lockfileExclusiveLock   = 0x00000002
)

var (
	toolCacheKernel32 = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx    = toolCacheKernel32.NewProc("LockFileEx")
	procUnlockFileEx  = toolCacheKernel32.NewProc("UnlockFileEx")
)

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

func callLockFileEx(f *os.File, flags uint32) error {
	var overlapped syscall.Overlapped
	r1, _, e1 := procLockFileEx.Call(
		f.Fd(),
		uintptr(flags),
		0,
		0xffffffff,
		0xffffffff,
		uintptr(unsafe.Pointer(&overlapped)),
	)
	runtime.KeepAlive(f)
	if r1 == 0 {
		if e1 != nil && e1 != syscall.Errno(0) {
			return e1
		}
		return syscall.EINVAL
	}
	return nil
}

func lockToolCacheShared(f *os.File) error {
	for {
		err := callLockFileEx(f, 0)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		return err
	}
}

func tryLockToolCacheExclusive(f *os.File) (bool, error) {
	for {
		err := callLockFileEx(f, lockfileExclusiveLock|lockfileFailImmediately)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if errors.Is(err, syscall.Errno(windowsErrorLockViolation)) ||
			errors.Is(err, syscall.Errno(windowsErrorSharingViolation)) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return true, nil
	}
}

func unlockToolCache(f *os.File) error {
	var overlapped syscall.Overlapped
	r1, _, e1 := procUnlockFileEx.Call(
		f.Fd(),
		0,
		0xffffffff,
		0xffffffff,
		uintptr(unsafe.Pointer(&overlapped)),
	)
	runtime.KeepAlive(f)
	if r1 == 0 {
		if e1 != nil && e1 != syscall.Errno(0) {
			return e1
		}
		return syscall.EINVAL
	}
	return nil
}
