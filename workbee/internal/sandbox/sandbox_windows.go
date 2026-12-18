//go:build windows

package sandbox

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

const (
	jobObjectExtendedLimitClass  = 9
	jobObjectLimitProcessMemory  = 0x00000100
	jobObjectLimitJobMemory      = 0x00000200
	jobObjectLimitKillOnJobClose = 0x00002000

	processSetQuota    = 0x0100
	processTerminate   = 0x0001
	tokenAssignPrimary = 0x0001
	tokenDuplicate     = 0x0002
	tokenQuery         = 0x0008
	disableMaxPriv     = 0x0001

	statusQuotaExceeded   = 0xC0000044
	statusNoMemory        = 0xC0000017
	statusCommitmentLimit = 0xC000012D
)

var (
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")

	procCreateJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject       = kernel32.NewProc("TerminateJobObject")
	procOpenProcess              = kernel32.NewProc("OpenProcess")
	procGetCurrentProcess        = kernel32.NewProc("GetCurrentProcess")
	procCreateRestrictedToken    = advapi32.NewProc("CreateRestrictedToken")
)

type jobObjectBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectExtendedLimitInformation struct {
	BasicLimitInformation jobObjectBasicLimitInformation
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

func windowsError(err error) error {
	if err == nil {
		return fmt.Errorf("windows api call failed")
	}
	if errno, ok := err.(syscall.Errno); ok && errno == 0 {
		return fmt.Errorf("windows api call failed")
	}
	return err
}

// Probe reports whether Windows Job Objects can be created.
func Probe() error {
	job, _, callErr := procCreateJobObjectW.Call(0, 0)
	if job == 0 {
		return fmt.Errorf("sandbox: create job object: %w", windowsError(callErr))
	}
	_ = syscall.CloseHandle(syscall.Handle(job))
	return nil
}

type windowsIsolation struct {
	policy Policy
	job    syscall.Handle
	token  syscall.Handle
}

func newPlatformIsolation(p Policy, program string, argv []string) (platformIsolation, error) {
	return &windowsIsolation{policy: p}, nil
}

func (w *windowsIsolation) wrap(cmd *exec.Cmd) error {
	current, _, _ := procGetCurrentProcess.Call()
	var base syscall.Token
	access := uint32(tokenAssignPrimary | tokenDuplicate | tokenQuery)
	if err := syscall.OpenProcessToken(syscall.Handle(current), access, &base); err != nil {
		return fmt.Errorf("sandbox: open process token: %w", err)
	}
	var restricted syscall.Token
	ok, _, callErr := procCreateRestrictedToken.Call(
		uintptr(base),
		disableMaxPriv,
		0, 0,
		0, 0,
		0, 0,
		uintptr(unsafe.Pointer(&restricted)),
	)
	_ = syscall.CloseHandle(syscall.Handle(base))
	if ok == 0 {
		return fmt.Errorf("sandbox: create restricted token: %w", windowsError(callErr))
	}
	w.token = syscall.Handle(restricted)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
		Token:         restricted,
	}
	return nil
}

func (w *windowsIsolation) afterStart(cmd *exec.Cmd) error {
	job, _, callErr := procCreateJobObjectW.Call(0, 0)
	if job == 0 {
		return fmt.Errorf("sandbox: create job object: %w", windowsError(callErr))
	}
	w.job = syscall.Handle(job)

	info := jobObjectExtendedLimitInformation{}
	flags := uint32(jobObjectLimitKillOnJobClose)
	if w.policy.MaxMemoryBytes > 0 {
		flags |= jobObjectLimitProcessMemory | jobObjectLimitJobMemory
		info.ProcessMemoryLimit = uintptr(w.policy.MaxMemoryBytes)
		info.JobMemoryLimit = uintptr(w.policy.MaxMemoryBytes)
	}
	info.BasicLimitInformation.LimitFlags = flags
	ok, _, callErr := procSetInformationJobObject.Call(
		job,
		jobObjectExtendedLimitClass,
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	)
	if ok == 0 {
		return fmt.Errorf("sandbox: configure job object: %w", windowsError(callErr))
	}

	processHandle, _, callErr := procOpenProcess.Call(
		processSetQuota|processTerminate,
		0,
		uintptr(cmd.Process.Pid),
	)
	if processHandle == 0 {
		return fmt.Errorf("sandbox: open process for job assignment: %w", windowsError(callErr))
	}
	ok, _, callErr = procAssignProcessToJobObject.Call(job, processHandle)
	_ = syscall.CloseHandle(syscall.Handle(processHandle))
	if ok == 0 {
		return fmt.Errorf("sandbox: assign process to job object: %w", windowsError(callErr))
	}
	return nil
}

func (w *windowsIsolation) terminate(cmd *exec.Cmd) {
	if w.job != 0 {
		_, _, _ = procTerminateJobObject.Call(uintptr(w.job), 1)
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func (w *windowsIsolation) cleanup() {
	if w.job != 0 {
		_ = syscall.CloseHandle(w.job)
		w.job = 0
	}
	if w.token != 0 {
		_ = syscall.CloseHandle(w.token)
		w.token = 0
	}
}

func detectOOM(ps *os.ProcessState) bool {
	if ps == nil {
		return false
	}
	switch uint32(ps.ExitCode()) {
	case statusQuotaExceeded, statusNoMemory, statusCommitmentLimit:
		return true
	}
	return false
}
