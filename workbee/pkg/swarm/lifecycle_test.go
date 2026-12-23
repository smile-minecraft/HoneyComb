package swarm

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/agent"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/mcpclient"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox/sandboxtest"
)

// lifecycleCache runs a broker against one tool cache root and observes what
// the runners created for its bees record and release, so a test can prove
// the runners close without calling Close itself.
type lifecycleCache struct {
	cacheRoot string
	spillDir  string

	mu        sync.Mutex
	aliases   []string
	recordErr error
	created   chan struct{}
}

func newLifecycleCache(t *testing.T) *lifecycleCache {
	t.Helper()
	return &lifecycleCache{
		cacheRoot: t.TempDir(),
		spillDir:  t.TempDir(),
		created:   make(chan struct{}, 8),
	}
}

// factory builds sandbox runners sharing this cache root.
func (c *lifecycleCache) factory() RunnerFactory {
	return func(ctx context.Context, spec RunSpec) (*sandbox.Runner, error) {
		role := sandbox.RoleWorker
		if spec.Role == protocol.RoleReviewer {
			role = sandbox.RoleReviewer
		}
		runner, err := sandbox.NewRunner(sandbox.Config{Policy: sandbox.Policy{
			Role:           role,
			WorktreeRoot:   spec.WorktreePath,
			ScopePaths:     append([]string(nil), spec.ScopePaths...),
			AllowedPresets: append([]string(nil), spec.AllowedPresets...),
			SpillDir:       filepath.Join(c.spillDir, "spill"),
			ToolCacheRoot:  c.cacheRoot,
		}})
		if err != nil {
			return nil, err
		}
		aliases, recordErr := sandboxtest.TmpAliases(c.cacheRoot)
		c.mu.Lock()
		c.aliases = append(c.aliases, aliases...)
		if recordErr != nil && c.recordErr == nil {
			c.recordErr = recordErr
		}
		c.mu.Unlock()
		select {
		case c.created <- struct{}{}:
		default:
		}
		return runner, nil
	}
}

// waitCreated waits until one more runner used this cache root.
func (c *lifecycleCache) waitCreated(t *testing.T) {
	t.Helper()
	select {
	case <-c.created:
	case <-time.After(5 * time.Second):
		t.Fatal("no runner was created within 5s")
	}
}

func (c *lifecycleCache) recordedAliases(t *testing.T) []string {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.recordErr != nil {
		t.Fatalf("record tool cache tmp aliases: %v", c.recordErr)
	}
	return append([]string(nil), c.aliases...)
}

// assertReleased verifies the runner released every cache resource: the short
// TMPDIR alias is gone and the project lock can be taken exclusively again.
func (c *lifecycleCache) assertReleased(t *testing.T) {
	t.Helper()
	sandboxtest.AssertReleased(t, c.cacheRoot, c.recordedAliases(t))
}

// assertHeld verifies a runner still holds the shared cache: its tmp alias
// exists and at least one cache lock is held.
func (c *lifecycleCache) assertHeld(t *testing.T) {
	t.Helper()
	sandboxtest.AssertHeld(t, c.cacheRoot, c.recordedAliases(t))
}

// failingLifecycleClient fails the model stream so the run ends with an error.
type failingLifecycleClient struct{}

func (failingLifecycleClient) Provider() llm.Provider { return llm.ProviderAnthropic }

func (failingLifecycleClient) Stream(context.Context, llm.StreamRequest) (<-chan llm.StreamEvent, error) {
	return nil, errors.New("model unavailable")
}

func spawnAndWait(t *testing.T, broker *LocalBroker, spec RunSpec) RunStatus {
	t.Helper()
	handle, err := broker.Spawn(context.Background(), spec)
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	status, err := handle.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	return status
}

func TestBrokerReleasesToolCacheWhenItsRunnerEnds(t *testing.T) {
	t.Run("completed", func(t *testing.T) {
		cache := newLifecycleCache(t)
		broker := newTestBroker(t, &stubClient{answer: "done"}, func(cfg *Config) {
			cfg.RunnerFactory = cache.factory()
		})
		status := spawnAndWait(t, broker, newTestSpec(t, "run-completed"))
		if status.State != StateCompleted {
			t.Fatalf("state = %q, want %q (error %q)", status.State, StateCompleted, status.Error)
		}
		cache.assertReleased(t)
	})

	t.Run("model failure", func(t *testing.T) {
		cache := newLifecycleCache(t)
		broker := newTestBroker(t, failingLifecycleClient{}, func(cfg *Config) {
			cfg.RunnerFactory = cache.factory()
		})
		status := spawnAndWait(t, broker, newTestSpec(t, "run-model-failure"))
		if status.State != StateFailed {
			t.Fatalf("state = %q, want %q", status.State, StateFailed)
		}
		if !strings.Contains(status.Error, "model unavailable") {
			t.Errorf("error = %q, want the model failure", status.Error)
		}
		cache.assertReleased(t)
	})

	t.Run("canceled", func(t *testing.T) {
		gate := make(chan struct{})
		t.Cleanup(func() { close(gate) })
		cache := newLifecycleCache(t)
		broker := newTestBroker(t, &stubClient{answer: "late", gate: gate}, func(cfg *Config) {
			cfg.RunnerFactory = cache.factory()
		})
		handle, err := broker.Spawn(context.Background(), newTestSpec(t, "run-canceled"))
		if err != nil {
			t.Fatalf("Spawn: %v", err)
		}
		cache.waitCreated(t)
		if err := broker.Cancel(context.Background(), "run-canceled"); err != nil {
			t.Fatalf("Cancel: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		status, err := handle.Wait(ctx)
		if err != nil {
			t.Fatalf("Wait: %v", err)
		}
		if status.State != StateCanceled {
			t.Fatalf("state = %q, want %q (error %q)", status.State, StateCanceled, status.Error)
		}
		if status.StopReason != agent.StopCanceled {
			t.Fatalf("stop reason = %q, want %q", status.StopReason, agent.StopCanceled)
		}
		cache.assertReleased(t)
	})

	t.Run("time limit", func(t *testing.T) {
		cache := newLifecycleCache(t)
		broker := newTestBroker(t, &stubClient{answer: "never sent"}, func(cfg *Config) {
			cfg.RunnerFactory = cache.factory()
			// Every reading moves one second forward, so the limit is over
			// before the first step whatever the resolution of the OS clock.
			start := time.Now()
			var readings atomic.Int64
			cfg.Now = func() time.Time {
				return start.Add(time.Duration(readings.Add(1)) * time.Second)
			}
		})
		spec := newTestSpec(t, "run-time-limit")
		spec.Budget.TimeLimit = time.Second
		status := spawnAndWait(t, broker, spec)
		if status.State != StateCompleted {
			t.Fatalf("state = %q, want %q (error %q)", status.State, StateCompleted, status.Error)
		}
		if status.StopReason != agent.StopTimeLimit {
			t.Fatalf("stop reason = %q, want %q", status.StopReason, agent.StopTimeLimit)
		}
		cache.assertReleased(t)
	})

	t.Run("reviewer", func(t *testing.T) {
		cache := newLifecycleCache(t)
		broker := newTestBroker(t, &stubClient{answer: "looks fine"}, func(cfg *Config) {
			cfg.RunnerFactory = cache.factory()
		})
		spec := newTestSpec(t, "run-reviewer")
		spec.Role = protocol.RoleReviewer
		status := spawnAndWait(t, broker, spec)
		if status.State != StateCompleted {
			t.Fatalf("state = %q, want %q (error %q)", status.State, StateCompleted, status.Error)
		}
		if status.StopReason != agent.StopReviewMissing {
			t.Fatalf("stop reason = %q, want %q", status.StopReason, agent.StopReviewMissing)
		}
		cache.assertReleased(t)
	})

	t.Run("runner factory error after creating runner", func(t *testing.T) {
		cache := newLifecycleCache(t)
		factory := cache.factory()
		broker := newTestBroker(t, &stubClient{answer: "unused"}, func(cfg *Config) {
			cfg.RunnerFactory = func(ctx context.Context, spec RunSpec) (*sandbox.Runner, error) {
				runner, err := factory(ctx, spec)
				if err != nil {
					return nil, err
				}
				return runner, errors.New("factory failed after creating runner")
			}
		})
		status := spawnAndWait(t, broker, newTestSpec(t, "run-factory-error"))
		if status.State != StateFailed {
			t.Fatalf("state = %q, want %q", status.State, StateFailed)
		}
		if !strings.Contains(status.Error, "factory failed after creating runner") {
			t.Errorf("error = %q, want the factory failure", status.Error)
		}
		cache.assertReleased(t)
	})

	t.Run("connect MCP failure", func(t *testing.T) {
		cache := newLifecycleCache(t)
		broker := newTestBroker(t, &stubClient{answer: "unused"}, func(cfg *Config) {
			cfg.RunnerFactory = cache.factory()
			cfg.MCPFactory = func(context.Context, protocol.MCPServerSpec) (*mcpclient.Client, error) {
				return nil, errors.New("mcp unavailable")
			}
		})
		spec := newTestSpec(t, "run-mcp-connect-failure")
		spec.MCPServers = []protocol.MCPServerSpec{{Name: "broken", Command: "true"}}
		status := spawnAndWait(t, broker, spec)
		if status.State != StateFailed {
			t.Fatalf("state = %q, want %q", status.State, StateFailed)
		}
		if !strings.Contains(status.Error, "mcp unavailable") {
			t.Errorf("error = %q, want the MCP failure", status.Error)
		}
		cache.assertReleased(t)
	})

	t.Run("session setup failure", func(t *testing.T) {
		cache := newLifecycleCache(t)
		broker := newTestBroker(t, &stubClient{answer: "unused"}, func(cfg *Config) {
			cfg.RunnerFactory = cache.factory()
			cfg.MCPFactory = func(context.Context, protocol.MCPServerSpec) (*mcpclient.Client, error) {
				return nil, nil
			}
		})
		spec := newTestSpec(t, "run-session-setup-failure")
		spec.Role = protocol.RoleReviewer
		spec.MCPServers = []protocol.MCPServerSpec{{Name: "empty", Command: "true"}}
		status := spawnAndWait(t, broker, spec)
		if status.State != StateFailed {
			t.Fatalf("state = %q, want %q", status.State, StateFailed)
		}
		if !strings.Contains(status.Error, "mcp server must not be nil") {
			t.Errorf("error = %q, want the session setup failure", status.Error)
		}
		cache.assertReleased(t)
	})
}

func TestBrokerKeepsSharedToolCacheUntilLastRunnerCloses(t *testing.T) {
	cache := newLifecycleCache(t)
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)

	workerClient := &stubClient{answer: "worker done", gate: gate}
	reviewerClient := &stubClient{answer: "looks fine"}
	broker := newTestBroker(t, workerClient, func(cfg *Config) {
		cfg.RunnerFactory = cache.factory()
		cfg.LLMFactory = func(_ context.Context, spec RunSpec) (llm.Client, error) {
			if spec.Role == protocol.RoleReviewer {
				return reviewerClient, nil
			}
			return workerClient, nil
		}
	})
	worktree := t.TempDir()

	workerSpec := newTestSpec(t, "run-worker-shared")
	workerSpec.WorktreePath = worktree
	workerHandle, err := broker.Spawn(context.Background(), workerSpec)
	if err != nil {
		t.Fatalf("Spawn worker: %v", err)
	}
	cache.waitCreated(t)

	reviewerSpec := newTestSpec(t, "run-reviewer-shared")
	reviewerSpec.WorktreePath = worktree
	reviewerSpec.Role = protocol.RoleReviewer
	reviewerHandle, err := broker.Spawn(context.Background(), reviewerSpec)
	if err != nil {
		t.Fatalf("Spawn reviewer: %v", err)
	}
	reviewerStatus, err := reviewerHandle.Wait(context.Background())
	if err != nil {
		t.Fatalf("Wait reviewer: %v", err)
	}
	if reviewerStatus.State != StateCompleted {
		t.Fatalf("reviewer state = %q, want %q (error %q)", reviewerStatus.State, StateCompleted, reviewerStatus.Error)
	}
	// The reviewer closed its own runner, but the worker still shares the
	// project cache, so the alias and the shared lock must remain.
	cache.assertHeld(t)

	release()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	workerStatus, err := workerHandle.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait worker: %v", err)
	}
	if workerStatus.State != StateCompleted {
		t.Fatalf("worker state = %q, want %q (error %q)", workerStatus.State, StateCompleted, workerStatus.Error)
	}
	cache.assertReleased(t)
}
