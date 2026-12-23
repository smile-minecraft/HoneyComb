//go:build windows

package workspace

import (
	"os/exec"
	"strconv"
	"syscall"
)

// ownProcessGroup starts a command in a process group of its own and ends the
// tree under it when its time runs out.
//
// Windows has no signal that asks a whole group to stop, so the tree is ended
// hard: a command that cleans up after itself when it is asked politely gets no
// chance to do that here, and a git hook that was writing the index can leave
// its lock behind. The pipes of a helper the kill misses are closed after
// waitDelay.
func ownProcessGroup(cmd *exec.Cmd, _ <-chan struct{}) {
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
