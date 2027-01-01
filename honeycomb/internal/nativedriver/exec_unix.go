//go:build !windows

package nativedriver

import "os/exec"

func execLookPathImpl(name string) (string, error) {
	return exec.LookPath(name)
}
