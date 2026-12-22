//go:build windows

package acp

import (
	"os"
	"os/exec"
	"strconv"
)

// ownGroup has nothing to prepare: taskkill follows the parents.
func ownGroup(*exec.Cmd) {}

// killGroup ends a provider together with everything it started. A connector
// runs the agent itself as a child, and that child has to go with it.
func killGroup(process *os.Process) error {
	if err := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(process.Pid)).Run(); err != nil {
		return process.Kill()
	}
	return nil
}

// killOrphans has nothing to follow once the parent is gone.
func killOrphans(*os.Process) {}
