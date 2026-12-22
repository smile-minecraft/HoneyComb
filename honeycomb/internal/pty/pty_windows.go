//go:build windows

package pty

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

// Pure-Go ConPTY binding over kernel32. No cgo and no third-party packages:
// every call goes through syscall.LazyDLL / LazyProc so the package builds
// with CGO_ENABLED=0 for windows/amd64.

var (
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procCreatePipe              = kernel32.NewProc("CreatePipe")
	procCreatePseudoConsole     = kernel32.NewProc("CreatePseudoConsole")
	procResizePseudoConsole     = kernel32.NewProc("ResizePseudoConsole")
	procClosePseudoConsole      = kernel32.NewProc("ClosePseudoConsole")
	procCreateProcessW          = kernel32.NewProc("CreateProcessW")
	procInitializeAttributeList = kernel32.NewProc("InitializeProcThreadAttributeList")
	procUpdateAttribute         = kernel32.NewProc("UpdateProcThreadAttribute")
	procDeleteAttributeList     = kernel32.NewProc("DeleteProcThreadAttributeList")
	procWaitForSingleObject     = kernel32.NewProc("WaitForSingleObject")
	procGetExitCodeProcess      = kernel32.NewProc("GetExitCodeProcess")
	procTerminateProcess        = kernel32.NewProc("TerminateProcess")
	procCloseHandle             = kernel32.NewProc("CloseHandle")
)

const (
	procThreadAttributePseudoConsole = 0x00020016
	extendedStartupInfoPresent       = 0x00080000
	createUnicodeEnvironment         = 0x00000400
	startfUseStdHandles              = 0x00000100
	waitInfinite                     = 0xFFFFFFFF
	stillActive                      = 259
)

type coord struct {
	X int16
	Y int16
}

type startupInfoW struct {
	Cb              uint32
	LpReserved      *uint16
	LpDesktop       *uint16
	LpTitle         *uint16
	DwX             uint32
	DwY             uint32
	DwXSize         uint32
	DwYSize         uint32
	DwXCountChars   uint32
	DwYCountChars   uint32
	DwFillAttribute uint32
	DwFlags         uint32
	WShowWindow     uint16
	CbReserved2     uint16
	LpReserved2     *byte
	HStdInput       syscall.Handle
	HStdOutput      syscall.Handle
	HStdError       syscall.Handle
}

// startupInfoExW matches STARTUPINFOEXW: the extended startup info is the base
// STARTUPINFOW followed directly by the attribute list pointer. Cb carries the
// full struct size when EXTENDED_STARTUPINFO_PRESENT is set.
type startupInfoExW struct {
	StartupInfo   startupInfoW
	AttributeList uintptr
}

// coordValue packs a COORD into the low 32 bits of a syscall argument.
func coordValue(c coord) uintptr {
	return uintptr(*(*uint32)(unsafe.Pointer(&c)))
}

type processInformation struct {
	HProcess    syscall.Handle
	HThread     syscall.Handle
	DwProcessID uint32
	DwThreadID  uint32
}

type conptyHandle struct {
	mu       sync.Mutex
	hPC      syscall.Handle
	inWrite  *os.File
	outRead  *os.File
	hProcess syscall.Handle
	pcClosed bool
	closed   bool
}

func (h *conptyHandle) Read(p []byte) (int, error)  { return h.outRead.Read(p) }
func (h *conptyHandle) Write(p []byte) (int, error) { return h.inWrite.Write(p) }

func (h *conptyHandle) Resize(cols, rows uint16) error {
	c := coord{X: int16(cols), Y: int16(rows)}
	// The console goes away with the program in it, which may be right now.
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.pcClosed || h.hPC == 0 {
		return ErrClosed
	}
	r1, _, errno := syscall.SyscallN(procResizePseudoConsole.Addr(),
		uintptr(h.hPC),
		coordValue(c),
	)
	_ = r1
	if errno != 0 {
		return fmt.Errorf("ResizePseudoConsole: %w", errno)
	}
	return nil
}

// closePseudoConsoleLocked closes the pseudo console at most once: the waiter
// for the end of the process or Close gets there first. Callers hold h.mu.
func (h *conptyHandle) closePseudoConsoleLocked() {
	if h.hPC != 0 && !h.pcClosed {
		_, _, _ = syscall.SyscallN(procClosePseudoConsole.Addr(), uintptr(h.hPC))
		h.pcClosed = true
	}
}

func (h *conptyHandle) Close() error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	if h.hProcess != 0 {
		// TerminateProcess on an already-exited process fails harmlessly.
		_, _, _ = syscall.SyscallN(procTerminateProcess.Addr(), uintptr(h.hProcess), 1)
	}
	h.closePseudoConsoleLocked()
	inWrite, outRead := h.inWrite, h.outRead
	h.mu.Unlock()
	err := inWrite.Close()
	if cerr := outRead.Close(); err == nil {
		err = cerr
	}
	return err
}

func boolOK(r1 uintptr) bool { return r1 != 0 }

func utf16Ptr(s string) *uint16 {
	if s == "" {
		return nil
	}
	u := utf16.Encode([]rune(s))
	u = append(u, 0)
	return &u[0]
}

func quoteArg(arg string) string {
	if arg == "" {
		return "\"\""
	}
	if !strings.ContainsAny(arg, " 	\"") {
		return arg
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range arg {
		if r == '"' {
			b.WriteByte(0x5c)
			b.WriteByte(0x22)
		} else {
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func commandLineOf(cmd *exec.Cmd) string {
	args := cmd.Args
	if len(args) == 0 && cmd.Path != "" {
		args = []string{cmd.Path}
	}
	parts := make([]string, len(args))
	for i, a := range args {
		parts[i] = quoteArg(a)
	}
	return strings.Join(parts, " ")
}

func startPTY(cmd *exec.Cmd, cols, rows uint16) (ptyHandle, func() (int, error), error) {
	var inRead, inWrite, outRead, outWrite syscall.Handle
	r1, _, errno := syscall.SyscallN(procCreatePipe.Addr(),
		uintptr(unsafe.Pointer(&inRead)),
		uintptr(unsafe.Pointer(&inWrite)),
		0, 0,
	)
	if !boolOK(r1) {
		return nil, nil, fmt.Errorf("CreatePipe(input): %w", errno)
	}
	r1, _, errno = syscall.SyscallN(procCreatePipe.Addr(),
		uintptr(unsafe.Pointer(&outRead)),
		uintptr(unsafe.Pointer(&outWrite)),
		0, 0,
	)
	if !boolOK(r1) {
		closeHandle(inRead)
		closeHandle(inWrite)
		return nil, nil, fmt.Errorf("CreatePipe(output): %w", errno)
	}

	var hPC syscall.Handle
	c := coord{X: int16(cols), Y: int16(rows)}
	r1, _, errno = syscall.SyscallN(procCreatePseudoConsole.Addr(),
		coordValue(c),
		uintptr(inRead),
		uintptr(outWrite),
		0,
		uintptr(unsafe.Pointer(&hPC)),
	)
	if int32(r1) < 0 {
		closeHandle(inRead)
		closeHandle(inWrite)
		closeHandle(outRead)
		closeHandle(outWrite)
		return nil, nil, fmt.Errorf("CreatePseudoConsole: HRESULT 0x%08x", uint32(r1))
	}

	cleanup := func() {
		closeHandle(inRead)
		closeHandle(inWrite)
		closeHandle(outRead)
		closeHandle(outWrite)
		_, _, _ = syscall.SyscallN(procClosePseudoConsole.Addr(), uintptr(hPC))
	}

	var si startupInfoExW
	si.StartupInfo.Cb = uint32(unsafe.Sizeof(si))
	si.StartupInfo.DwFlags = startfUseStdHandles
	si.StartupInfo.HStdInput = inRead
	si.StartupInfo.HStdOutput = outWrite
	si.StartupInfo.HStdError = outWrite

	var attrSize uintptr
	r1, _, _ = syscall.SyscallN(procInitializeAttributeList.Addr(), 0, 1, 0, uintptr(unsafe.Pointer(&attrSize)))
	attrBuf := make([]byte, attrSize)
	si.AttributeList = uintptr(unsafe.Pointer(&attrBuf[0]))
	r1, _, errno = syscall.SyscallN(procInitializeAttributeList.Addr(),
		si.AttributeList, 1, 0, uintptr(unsafe.Pointer(&attrSize)),
	)
	if !boolOK(r1) {
		cleanup()
		return nil, nil, fmt.Errorf("InitializeProcThreadAttributeList: %w", errno)
	}
	r1, _, errno = syscall.SyscallN(procUpdateAttribute.Addr(),
		si.AttributeList,
		0,
		procThreadAttributePseudoConsole,
		uintptr(hPC),
		uintptr(unsafe.Sizeof(hPC)),
		0, 0,
	)
	if !boolOK(r1) {
		_, _, _ = syscall.SyscallN(procDeleteAttributeList.Addr(), si.AttributeList)
		cleanup()
		return nil, nil, fmt.Errorf("UpdateProcThreadAttribute: %w", errno)
	}

	flags := uintptr(extendedStartupInfoPresent)
	var envPtr *uint16
	if cmd.Env != nil {
		flags |= createUnicodeEnvironment
		envBlock := strings.Join(cmd.Env, "\x00") + "\x00\x00"
		envPtr = utf16Ptr(envBlock)
	}
	cmdLinePtr := utf16Ptr(commandLineOf(cmd))
	appPtr := (*uint16)(nil)
	if cmd.Path != "" {
		appPtr = utf16Ptr(cmd.Path)
	}
	dirPtr := utf16Ptr(cmd.Dir)

	var pi processInformation
	r1, _, errno = syscall.SyscallN(procCreateProcessW.Addr(),
		uintptr(unsafe.Pointer(appPtr)),
		uintptr(unsafe.Pointer(cmdLinePtr)),
		0, 0,
		0,
		flags,
		uintptr(unsafe.Pointer(envPtr)),
		uintptr(unsafe.Pointer(dirPtr)),
		uintptr(unsafe.Pointer(&si)),
		uintptr(unsafe.Pointer(&pi)),
	)
	_, _, _ = syscall.SyscallN(procDeleteAttributeList.Addr(), si.AttributeList)
	runtime.KeepAlive(attrBuf)
	if !boolOK(r1) {
		cleanup()
		return nil, nil, fmt.Errorf("CreateProcessW: %w", errno)
	}

	// The pseudo console owns its copies of the pipe ends now.
	closeHandle(inRead)
	closeHandle(outWrite)

	handle := &conptyHandle{
		hPC:      hPC,
		inWrite:  os.NewFile(uintptr(inWrite), "conpty-input"),
		outRead:  os.NewFile(uintptr(outRead), "conpty-output"),
		hProcess: pi.HProcess,
	}
	waitFn := func() (int, error) {
		_, _, _ = syscall.SyscallN(procWaitForSingleObject.Addr(), uintptr(pi.HProcess), waitInfinite)
		var code uint32 = stillActive
		_, _, _ = syscall.SyscallN(procGetExitCodeProcess.Addr(),
			uintptr(pi.HProcess), uintptr(unsafe.Pointer(&code)),
		)
		// The output pipe stays open after the client exits until the pseudo
		// console is closed, so close it here to let the reader drain the
		// remaining output and reach EOF.
		handle.mu.Lock()
		handle.closePseudoConsoleLocked()
		hProcess, hThread := handle.hProcess, pi.HThread
		handle.hProcess = 0
		handle.mu.Unlock()
		closeHandle(hProcess)
		closeHandle(hThread)
		return int(code), nil
	}
	return handle, waitFn, nil
}

func closeHandle(h syscall.Handle) {
	if h != 0 {
		_, _, _ = syscall.SyscallN(procCloseHandle.Addr(), uintptr(h))
	}
}
