//go:build windows

package acp

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

// ownGroup has nothing to prepare: taskkill follows the parents.
func ownGroup(*exec.Cmd) {}

// killGroup ends a provider together with everything it started. A connector
// runs the agent itself as a child, and that child has to go with it.
func killGroup(process *os.Process) error {
	if err := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(process.Pid)).Run(); err != nil {
		// A provider that ended by itself was maybe reaped meanwhile, which
		// Windows reports as an invalid argument.
		if err := process.Kill(); !errors.Is(err, syscall.EINVAL) {
			return err
		}
		return os.ErrProcessDone
	}
	return nil
}

// killOrphans has nothing to follow once the parent is gone.
func killOrphans(*os.Process) {}
