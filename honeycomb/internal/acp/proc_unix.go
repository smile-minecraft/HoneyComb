//go:build !windows

package acp

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// ownGroup starts the provider in a process group of its own. A connector runs
// the agent itself as a child, and that child has to go with it.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killGroup ends a provider together with everything it started.
func killGroup(process *os.Process) error {
	if err := syscall.Kill(-process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return process.Kill()
	}
	return nil
}

// killOrphans ends what a provider that is gone left running. The group keeps
// its id for as long as one of them lives.
func killOrphans(process *os.Process) {
	_ = syscall.Kill(-process.Pid, syscall.SIGKILL)
}
