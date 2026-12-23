package agent

import (
	"context"
	"errors"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/mcpclient"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox/sandboxtest"
)

// newCachedTestRunner builds a runner whose tool cache lives under cacheRoot so
// a lifecycle test can observe the lock and /tmp alias it holds.
func newCachedTestRunner(t *testing.T, env *testEnv, cacheRoot string, role sandbox.Role) *sandbox.Runner {
	t.Helper()
	runner, err := sandbox.NewRunner(sandbox.Config{Policy: sandbox.Policy{
		Role:            role,
		WorktreeRoot:    env.root,
		ScopePaths:      []string{"**"},
		AllowedPresets:  []string{"echo *", "ls *", "cat *", "false", "git status"},
		MaxOutputBytes:  sandbox.DefaultMaxOutputBytes,
		SpillDir:        env.spill,
		DefaultTimeout:  sandbox.DefaultTimeout,
		AllowUnisolated: true,
		ToolCacheRoot:   cacheRoot,
	}})
	if err != nil {
		t.Fatalf("sandbox.NewRunner: %v", err)
	}
	return runner
}

func recordTmpAliases(t *testing.T, cacheRoot string) []string {
	t.Helper()
	aliases, err := sandboxtest.TmpAliases(cacheRoot)
	if err != nil {
		t.Fatalf("read tmp alias records: %v", err)
	}
	return aliases
}

func TestReviewerSessionClosesOwnedSandboxRunner(t *testing.T) {
	env := newTestEnv(t)
	cacheRoot := t.TempDir()
	external := newCachedTestRunner(t, env, cacheRoot, sandbox.RoleWorker)
	aliases := recordTmpAliases(t, cacheRoot)

	cfg := env.config(t, protocol.RoleReviewer, newScriptedClient(scriptedTurn{text: "looks fine", stopReason: "end_turn"}))
	cfg.Sandbox = external
	session, err := NewSession(context.Background(), cfg)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	// The test created the external runner and closes it itself. The reviewer
	// runner the session owns still shares the project cache, so releasing the
	// external runner must not clean the alias or release the project lock.
	if err := external.Close(); err != nil {
		t.Fatalf("close external runner: %v", err)
	}
	sandboxtest.AssertHeld(t, cacheRoot, aliases)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopReviewMissing {
		t.Fatalf("stop reason = %q, want %q", outcome.StopReason, StopReviewMissing)
	}
	sandboxtest.AssertReleased(t, cacheRoot, aliases)
}

func TestWorkerSessionKeepsExternalSandboxRunnerOpen(t *testing.T) {
	env := newTestEnv(t)
	cacheRoot := t.TempDir()
	external := newCachedTestRunner(t, env, cacheRoot, sandbox.RoleWorker)
	aliases := recordTmpAliases(t, cacheRoot)

	cfg := env.config(t, protocol.RoleWorker, newScriptedClient(scriptedTurn{text: "done", stopReason: "end_turn"}))
	cfg.Sandbox = external
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("stop reason = %q, want %q", outcome.StopReason, StopCompleted)
	}
	// A worker session wraps the caller's runner and never closes it.
	sandboxtest.AssertHeld(t, cacheRoot, aliases)

	if err := external.Close(); err != nil {
		t.Fatalf("close external runner: %v", err)
	}
	sandboxtest.AssertReleased(t, cacheRoot, aliases)
}

func TestNewSessionSetupFailureClosesOwnedReviewerRunner(t *testing.T) {
	env := newTestEnv(t)
	cacheRoot := t.TempDir()
	external := newCachedTestRunner(t, env, cacheRoot, sandbox.RoleWorker)
	aliases := recordTmpAliases(t, cacheRoot)

	cfg := env.config(t, protocol.RoleReviewer, newScriptedClient(scriptedTurn{text: "unused", stopReason: "end_turn"}))
	cfg.Sandbox = external
	cfg.MCP = []*mcpclient.Client{nil}
	if _, err := NewSession(context.Background(), cfg); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewSession error = %v, want ErrInvalidConfig", err)
	}
	// NewSession built the reviewer runner before failing on the MCP setup; its
	// cleanup must close that runner so the creator's Close releases the cache.
	if err := external.Close(); err != nil {
		t.Fatalf("close external runner: %v", err)
	}
	sandboxtest.AssertReleased(t, cacheRoot, aliases)
}

func TestNewSessionSetupFailureKeepsExternalSandboxRunnerOpen(t *testing.T) {
	env := newTestEnv(t)
	cacheRoot := t.TempDir()
	external := newCachedTestRunner(t, env, cacheRoot, sandbox.RoleWorker)
	aliases := recordTmpAliases(t, cacheRoot)

	cfg := env.config(t, protocol.RoleWorker, newScriptedClient(scriptedTurn{text: "unused", stopReason: "end_turn"}))
	cfg.Sandbox = external
	cfg.MCP = []*mcpclient.Client{nil}
	if _, err := NewSession(context.Background(), cfg); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewSession error = %v, want ErrInvalidConfig", err)
	}
	// The failed worker constructor must leave the caller's runner open.
	sandboxtest.AssertHeld(t, cacheRoot, aliases)

	if err := external.Close(); err != nil {
		t.Fatalf("close external runner: %v", err)
	}
	sandboxtest.AssertReleased(t, cacheRoot, aliases)
}
