//go:build !windows

package work

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// isolateProcessGroup puts a command at the head of its own process group and
// makes cancellation end every process the command started. A contract shell
// commonly leaves a background descendant holding the captured output pipes, so
// killing only the direct child would leave the descendant running and the
// pipes open, which is what keeps Wait blocked after the timeout.
func isolateProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		return killProcessGroup(cmd.Process.Pid)
	}
}

// killProcessGroup ends the process group led by pid. A negative process id
// names the group the command leads, so a single signal reaches the command and
// every descendant that stayed in its group.
func killProcessGroup(pid int) error {
	err := syscall.Kill(-pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}
