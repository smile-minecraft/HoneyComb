//go:build !windows

package nativedriver

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// ownGroup starts the driver in a process group of its own, so ending it ends
// every child the agent started as well.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killGroup sends SIGKILL to the whole process group (-pgid).
func killGroup(process *os.Process) error {
	if process == nil {
		return nil
	}
	if err := syscall.Kill(-process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return process.Kill()
	}
	return nil
}
