package swarm

import (
	"context"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
)

// HeavyExecGuard bounds how many heavy commands run at the same time across the
// presets of every bee of this process. The HoneyComb daemon gate is one: it is
// the gate hivework_verify_run already queues behind, so a preset build and a
// server side verification share the same slots.
//
// A type with Acquire(ctx, label) (func(), error) satisfies it without importing
// anything of WorkBee.
type HeavyExecGuard interface {
	// Acquire takes one slot for the job named by label and returns the function
	// that releases it. A canceled wait returns no slot and an error.
	Acquire(ctx context.Context, label string) (func(), error)
}

// SetProcessHeavyExecGuard installs guard as the guard the heavy preset commands
// of every bee of this process queue behind, which is how an embedding host that
// owns a daemon wide gate reaches tools.runPreset. It returns the function that
// puts the previous guard back.
//
// A nil guard removes the guard, which is the state of a standalone WorkBee
// process: presets then run without waiting for a slot.
func SetProcessHeavyExecGuard(guard HeavyExecGuard) (restore func()) {
	return sandbox.SetProcessHeavyExecGuard(guard)
}

// ProcessHeavyExecGuard reports the guard installed for this process, nil when
// none was installed.
func ProcessHeavyExecGuard() HeavyExecGuard {
	return sandbox.ProcessHeavyExecGuard()
}

// IsHeavyPreset reports whether args names one of the heavy compile, type check
// or test commands that take a heavy execution slot before they run.
func IsHeavyPreset(args []string) bool {
	return sandbox.IsHeavyPreset(args)
}
