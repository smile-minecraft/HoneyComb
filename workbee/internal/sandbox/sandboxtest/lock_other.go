//go:build !darwin && !linux && !windows

package sandboxtest

// LockHeld reports no held lock on platforms whose sandbox has no lock probe.
func LockHeld(string) (bool, error) { return false, nil }
