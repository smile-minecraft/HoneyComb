//go:build windows

package main

import "os/exec"

// withoutTerminal does nothing: the user PATH is never read from a shell on
// Windows.
func withoutTerminal(*exec.Cmd) {}
