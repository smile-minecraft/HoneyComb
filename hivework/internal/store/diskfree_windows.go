//go:build windows

package store

import (
	"syscall"
	"unsafe"
)

// kernel32DiskFreeSpace is resolved lazily so a build without a call to
// diskFreeBytes never loads kernel32 for it.
var kernel32DiskFreeSpace = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

// diskFreeBytes reports how many bytes are available to the current user on
// the volume that holds path.
func diskFreeBytes(path string) (uint64, error) {
	dir, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var available, total, totalFree uint64
	ok, _, callErr := kernel32DiskFreeSpace.Call(
		uintptr(unsafe.Pointer(dir)),
		uintptr(unsafe.Pointer(&available)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&totalFree)),
	)
	if ok == 0 {
		return 0, callErr
	}
	return available, nil
}
