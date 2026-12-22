//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// withoutTerminal gives a command a session of its own. An interactive shell
// that shares the terminal of the daemon would try to take it over and stop.
func withoutTerminal(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
