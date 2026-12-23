//go:build windows

package sandboxtest

import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	lockfileFailImmediately = 0x00000001
	lockfileExclusiveLock   = 0x00000002

	windowsErrorSharingViolation = 32
	windowsErrorLockViolation    = 33
)

var (
	sandboxtestKernel32 = syscall.NewLazyDLL("kernel32.dll")
	procTestLockFileEx  = sandboxtestKernel32.NewProc("LockFileEx")
	procTestUnlockFile  = sandboxtestKernel32.NewProc("UnlockFileEx")
)

// LockHeld reports whether another open file description currently holds a
// lock on path. It probes with a non-blocking exclusive lock.
func LockHeld(path string) (bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var overlapped syscall.Overlapped
	r1, _, e1 := procTestLockFileEx.Call(
		f.Fd(),
		uintptr(lockfileExclusiveLock|lockfileFailImmediately),
		0,
		0xffffffff,
		0xffffffff,
		uintptr(unsafe.Pointer(&overlapped)),
	)
	runtime.KeepAlive(f)
	if r1 == 0 {
		if errors.Is(e1, syscall.Errno(windowsErrorLockViolation)) ||
			errors.Is(e1, syscall.Errno(windowsErrorSharingViolation)) {
			return true, nil
		}
		if e1 != nil && e1 != syscall.Errno(0) {
			return false, e1
		}
		return false, syscall.EINVAL
	}
	r1, _, e1 = procTestUnlockFile.Call(
		f.Fd(),
		0,
		0xffffffff,
		0xffffffff,
		uintptr(unsafe.Pointer(&overlapped)),
	)
	runtime.KeepAlive(f)
	if r1 == 0 {
		if e1 != nil && e1 != syscall.Errno(0) {
			return false, e1
		}
		return false, syscall.EINVAL
	}
	return false, nil
}
