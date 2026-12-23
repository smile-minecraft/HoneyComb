//go:build !windows

package workspace

import (
	"errors"
	"os/exec"
	"syscall"
)

// ownProcessGroup puts a command in a process group of its own and ends that
// whole group when its time runs out: git, ssh and a hook each start helpers,
// and a helper that holds the output pipe keeps the deck waiting long after the
// command itself is gone.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		// A negative process id names the group the command leads.
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
}
