package swarm

import (
	"context"
	"testing"
)

// TestSessionConfigLeavesBaseBranchUnresolved guards the startup path against
// resolving the base branch: resolving it may run git ls-remote, which stalls
// every bee start when the network is down. The publishPr and syncBase tools
// resolve the base branch with their own context when they need it.
func TestSessionConfigLeavesBaseBranchUnresolved(t *testing.T) {
	broker, err := NewBroker(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewBroker: %v", err)
	}
	t.Cleanup(func() { _ = broker.Close(context.Background()) })

	spec := newTestSpec(t, "run-base-branch")
	spec.WorktreePath = t.TempDir()
	spec.BranchName = "feat/unresolved-base"
	runner, err := broker.cfg.RunnerFactory(context.Background(), spec)
	if err != nil {
		t.Fatalf("RunnerFactory: %v", err)
	}
	// The runner holds a lock in the data directory until it is closed.
	t.Cleanup(func() { _ = runner.Close() })
	config := broker.sessionConfig(&runState{spec: spec}, beeDeps{runner: runner})
	if config.BaseBranch != "" {
		t.Fatalf("session base branch = %q, want it unresolved at startup", config.BaseBranch)
	}
	if config.HeadBranch != spec.BranchName {
		t.Errorf("session head branch = %q, want the spec branch %q", config.HeadBranch, spec.BranchName)
	}
}
