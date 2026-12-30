//go:build windows

package swarm

import (
	"fmt"
	"syscall"
	"unsafe"
)

// memoryStatusExSize is the byte size of the MEMORYSTATUSEX structure: two
// DWORD fields followed by seven DWORDLONG fields.
const memoryStatusExSize = 64

// memoryStatusEx mirrors the MEMORYSTATUSEX structure that
// GlobalMemoryStatusEx fills in.
type memoryStatusEx struct {
	length               uint32
	memoryLoad           uint32
	totalPhys            uint64
	availPhys            uint64
	totalPageFile        uint64
	availPageFile        uint64
	totalVirtual         uint64
	availVirtual         uint64
	availExtendedVirtual uint64
}

var (
	memoryKernel32           = syscall.NewLazyDLL("kernel32.dll")
	procGlobalMemoryStatusEx = memoryKernel32.NewProc("GlobalMemoryStatusEx")
)

// defaultMemoryProbe reads the available physical memory reported by
// GlobalMemoryStatusEx, which needs no cgo dependency.
func defaultMemoryProbe() (uint64, error) {
	var status memoryStatusEx
	status.length = memoryStatusExSize

	ok, _, callErr := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&status)))
	if ok == 0 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return 0, fmt.Errorf("swarm: GlobalMemoryStatusEx: %w", callErr)
		}
		return 0, fmt.Errorf("swarm: GlobalMemoryStatusEx failed")
	}
	if status.availPhys == 0 {
		return 0, fmt.Errorf("swarm: GlobalMemoryStatusEx reported no available physical memory")
	}
	return status.availPhys, nil
}
