//go:build windows

package sessionworktree

import (
	"os/exec"
	"strconv"
)

// endWholeTree makes the end of a git call the end of everything git started. A
// checkout runs in a child of git, and a folder a process still holds open
// cannot be removed here.
func endWholeTree(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if err := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run(); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}
