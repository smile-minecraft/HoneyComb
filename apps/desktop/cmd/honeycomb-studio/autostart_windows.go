//go:build windows

package main

import "os/exec"

// detachProcess leaves the daemon in its own process on Windows, where a child
// keeps running after its parent exits.
func detachProcess(cmd *exec.Cmd) {}
