//go:build windows

package workspace

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// helperPoll is how often a stopped command is looked at for helpers it still
// waits on.
const helperPoll = 100 * time.Millisecond

// processQueryLimitedInformation is the right to read when a process started.
const processQueryLimitedInformation = 0x1000

// ownProcessGroup starts a command in a process group of its own and ends the
// tree under it when its time runs out.
//
// Windows has no signal that asks a whole group to stop. A git that is ended
// hard leaves the lock files of the index behind, and every later command trips
// over them. So the helpers git waits on, such as a hook, are ended first: git
// then sees that they failed, removes its locks and ends on its own. The whole
// tree is only ended hard when the command is still there after signalGrace.
func ownProcessGroup(cmd *exec.Cmd, _ <-chan struct{}) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		pid := uint32(cmd.Process.Pid)
		// An open handle keeps the id from naming another process until this
		// function is done with it.
		handle, err := syscall.OpenProcess(syscall.SYNCHRONIZE|processQueryLimitedInformation, false, pid)
		if err != nil {
			return cmd.Process.Kill()
		}
		defer syscall.CloseHandle(handle)
		for deadline := time.Now().Add(signalGrace); time.Now().Before(deadline); {
			endHelpers(pid)
			if event, err := syscall.WaitForSingleObject(handle, uint32(helperPoll/time.Millisecond)); err != nil || event == syscall.WAIT_OBJECT_0 {
				break
			}
		}
		if event, err := syscall.WaitForSingleObject(handle, 0); err == nil && event == syscall.WAIT_OBJECT_0 {
			return nil
		}
		kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
		if err := kill.Run(); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}

// runningProcess is one process of the machine.
type runningProcess struct {
	pid  uint32
	name string
}

// endHelpers ends the programs a command started and leaves the command itself
// and every git below it running: a git started through the launcher of Git for
// Windows is a git below a git, and it is the one that holds the locks.
func endHelpers(root uint32) {
	children, err := processChildren()
	if err != nil {
		// Without the list nothing is ended here, and the caller ends the
		// whole tree when its grace is over.
		return
	}
	seen := map[uint32]bool{root: true}
	var walk func(parent uint32, helper bool)
	walk = func(parent uint32, helper bool) {
		for _, child := range children[parent] {
			if seen[child.pid] || !startedAfter(child.pid, parent) {
				continue
			}
			seen[child.pid] = true
			ended := helper || !strings.EqualFold(child.name, "git.exe")
			walk(child.pid, ended)
			if ended {
				endProcess(child.pid)
			}
		}
	}
	walk(root, false)
}

// processChildren lists the processes of the machine under the id of the
// process that started them.
func processChildren() (map[uint32][]runningProcess, error) {
	snapshot, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(snapshot)
	children := map[uint32][]runningProcess{}
	var entry syscall.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = syscall.Process32First(snapshot, &entry); err == nil; err = syscall.Process32Next(snapshot, &entry) {
		children[entry.ParentProcessID] = append(children[entry.ParentProcessID], runningProcess{
			pid:  entry.ProcessID,
			name: syscall.UTF16ToString(entry.ExeFile[:]),
		})
	}
	if err != syscall.ERROR_NO_MORE_FILES {
		return nil, err
	}
	return children, nil
}

// startedAfter reports whether a process is really a child of the parent it
// names. Windows keeps the id of a parent that ended and hands that id out
// again, so a process older than its parent belongs to somebody else.
func startedAfter(child, parent uint32) bool {
	childStart, ok := processStart(child)
	if !ok {
		return false
	}
	parentStart, ok := processStart(parent)
	return ok && childStart >= parentStart
}

// processStart is when a process started, in the units of a Windows file time.
func processStart(pid uint32) (int64, bool) {
	handle, err := syscall.OpenProcess(processQueryLimitedInformation, false, pid)
	if err != nil {
		return 0, false
	}
	defer syscall.CloseHandle(handle)
	var created, exited, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(handle, &created, &exited, &kernel, &user); err != nil {
		return 0, false
	}
	return created.Nanoseconds(), true
}

// endProcess ends one process. One that is gone already needs nothing.
func endProcess(pid uint32) {
	handle, err := syscall.OpenProcess(syscall.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return
	}
	defer syscall.CloseHandle(handle)
	_ = syscall.TerminateProcess(handle, 1)
}
