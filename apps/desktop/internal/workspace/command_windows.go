//go:build windows

package workspace

import (
	"os/exec"
	"strconv"
	"syscall"
)

// ownProcessGroup starts a command in a process group of its own and ends the
// tree under it when its time runs out. Windows has no signal that reaches a
// whole group, so the tree is ended by its own command, and the pipes of any
// helper it misses are closed after waitDelay.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
		if err := kill.Run(); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}
