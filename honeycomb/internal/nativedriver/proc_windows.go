//go:build windows

package nativedriver

import (
	"os"
	"os/exec"
	"syscall"
)

const createNewProcessGroup = 0x00000200

func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup}
}

func killGroup(process *os.Process) error {
	if process == nil {
		return nil
	}
	return process.Kill()
}
