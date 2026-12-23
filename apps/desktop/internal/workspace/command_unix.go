//go:build !windows

package workspace

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

// ownProcessGroup starts a command in a session of its own, so the deck can end
// everything the command started, and so a helper that wants a terminal fails at
// once instead of stopping on one it can never read: a session of its own has no
// controlling terminal at all.
func ownProcessGroup(cmd *exec.Cmd, done <-chan struct{}) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		pid := cmd.Process.Pid
		// A negative process id names the group the command leads. The polite
		// signal comes first: git removes the lock files of the index it was
		// writing when it is asked to stop, and a hard signal would leave them
		// behind for every later command to trip over.
		if err := signalGroup(pid, syscall.SIGTERM); err != nil {
			return err
		}
		// The hard signal only follows while the command still runs: a group
		// that ended inside the grace period is never signalled again, so an id
		// the system handed to another process is not hit.
		go func() {
			timer := time.NewTimer(signalGrace)
			defer timer.Stop()
			select {
			case <-done:
				return
			case <-timer.C:
			}
			select {
			case <-done:
				return
			default:
			}
			_ = signalGroup(pid, syscall.SIGKILL)
		}()
		return nil
	}
}

// signalGroup sends one signal to every process of the group a command leads,
// and reports nothing when the group is already gone.
func signalGroup(pid int, signal syscall.Signal) error {
	err := syscall.Kill(-pid, signal)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
