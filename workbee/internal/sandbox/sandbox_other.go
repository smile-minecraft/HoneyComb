//go:build !darwin && !linux && !windows

package sandbox

import (
	"errors"
	"os"
	"os/exec"
)

var errUnsupportedPlatform = errors.New("sandbox: OS isolation is not implemented for this platform")

// Probe reports that OS-level isolation is unavailable on this platform.
func Probe() error {
	return errUnsupportedPlatform
}

type fallbackIsolation struct{}

func newPlatformIsolation(p Policy, program string, argv []string) (platformIsolation, error) {
	return fallbackIsolation{}, nil
}

func (fallbackIsolation) wrap(cmd *exec.Cmd) error {
	return nil
}

func (fallbackIsolation) afterStart(cmd *exec.Cmd) error {
	return nil
}

func (fallbackIsolation) terminate(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func (fallbackIsolation) cleanup() {}

func (fallbackIsolation) enforcesIsolation() bool { return false }

func detectOOM(ps *os.ProcessState) bool {
	return false
}
