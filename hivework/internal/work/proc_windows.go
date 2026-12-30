//go:build windows

package work

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

// isolateProcessGroup puts a command in its own process group and makes
// cancellation end every process the command started, so a contract that
// leaves a background descendant cannot outlive its timeout.
func isolateProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		return killProcessGroup(cmd.Process.Pid)
	}
}

// killProcessGroup ends pid together with every descendant it started. Windows
// has no signal for a process group, so the tree is walked with taskkill and the
// direct process is killed when taskkill is unavailable.
func killProcessGroup(pid int) error {
	kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	if err := kill.Run(); err == nil {
		return nil
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	if err := proc.Kill(); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			return os.ErrProcessDone
		}
		return err
	}
	return nil
}
