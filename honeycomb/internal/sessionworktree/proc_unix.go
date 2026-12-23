//go:build !windows

package sessionworktree

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// endWholeTree makes the end of a git call the end of everything git started. A
// checkout runs in a child of git, and a filter in a child of that one: ending
// only git would leave them writing into a folder that is being taken back.
func endWholeTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// A negative process id names the group the command leads.
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
