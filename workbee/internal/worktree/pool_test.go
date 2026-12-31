package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// newTestPool builds a pool for repo and closes it when the test ends.
func newTestPool(t *testing.T, repo testRepo, mutate func(*PoolConfig)) *Pool {
	t.Helper()
	cfg := DefaultPoolConfig(repo.work)
	cfg.Git = repo.git
	if mutate != nil {
		mutate(&cfg)
	}
	pool, err := NewPool(cfg)
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := pool.Close(context.Background()); closeErr != nil {
			t.Errorf("close pool: %v", closeErr)
		}
	})
	return pool
}

// reuseFlag renders the tri-state reuse option.
func reuseFlag(value bool) *bool { return &value }

func TestNewPoolRejectsInvalidConfig(t *testing.T) {
	repo := newTestRepo(t)
	if _, err := NewPool(PoolConfig{}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewPool without RepoRoot = %v, want ErrInvalidConfig", err)
	}
	cfg := DefaultPoolConfig(repo.work)
	cfg.Git = repo.git
	cfg.StandbySize = -1
	if _, err := NewPool(cfg); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewPool with negative standby size = %v, want ErrInvalidConfig", err)
	}
	notRepo := PoolConfig{RepoRoot: t.TempDir(), Git: repo.git}
	if _, err := NewPool(notRepo); err == nil {
		t.Fatal("NewPool on a plain directory = nil, want an error")
	}
}

func TestPoolWarmCreatesStandbyWorktrees(t *testing.T) {
	repo := newTestRepo(t)
	pool := newTestPool(t, repo, func(cfg *PoolConfig) { cfg.StandbySize = 2 })
	ctx := context.Background()

	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}
	if got := pool.StandbyCount(); got != 2 {
		t.Fatalf("standby count = %d, want 2", got)
	}
	// Warming again tops the pool up instead of adding worktrees.
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("second warm: %v", err)
	}
	if got := pool.StandbyCount(); got != 2 {
		t.Fatalf("standby count after second warm = %d, want 2", got)
	}
	base := repo.head(t, repo.work)
	for _, path := range pool.StandbyPaths() {
		if !dirExists(path) {
			t.Fatalf("standby worktree %s does not exist", path)
		}
		if got := repo.branch(t, path); got != "HEAD" {
			t.Errorf("%s branch = %q, want detached HEAD", path, got)
		}
		if got := repo.head(t, path); got != base {
			t.Errorf("%s head = %s, want %s", path, got, base)
		}
	}
	if got := mustGit(t, repo.git, repo.work, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 3 {
		t.Errorf("git worktree list = %q, want the main worktree plus two standby worktrees", got)
	}
}

func TestPoolAcquireReusesStandbyWorktree(t *testing.T) {
	repo := newTestRepo(t)
	pool := newTestPool(t, repo, func(cfg *PoolConfig) { cfg.StandbySize = 2 })
	ctx := context.Background()
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}

	lease, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/reuse"})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if !lease.Reused {
		t.Error("lease.Reused = false, want true for a recycled standby worktree")
	}
	if lease.External {
		t.Error("lease.External = true, want false")
	}
	if lease.Branch != "feat/reuse" {
		t.Errorf("lease.Branch = %q, want feat/reuse", lease.Branch)
	}
	if want := repo.head(t, repo.work); lease.BaseCommit != want {
		t.Errorf("lease.BaseCommit = %s, want %s", lease.BaseCommit, want)
	}
	if got := repo.branch(t, lease.Path); got != "feat/reuse" {
		t.Errorf("checked out branch = %q, want feat/reuse", got)
	}
	if got := pool.StandbyCount(); got != 1 {
		t.Errorf("standby count = %d, want 1", got)
	}
	if got := pool.LeaseCount(); got != 1 {
		t.Errorf("lease count = %d, want 1", got)
	}
}

func TestPoolAcquireCreatesWorktreeWhenPoolIsEmpty(t *testing.T) {
	repo := newTestRepo(t)
	pool := newTestPool(t, repo, func(cfg *PoolConfig) { cfg.StandbySize = 1 })
	ctx := context.Background()
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}

	first, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/first"})
	if err != nil {
		t.Fatalf("acquire first: %v", err)
	}
	if !first.Reused {
		t.Error("first lease.Reused = false, want true from the standby set")
	}
	second, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/second"})
	if err != nil {
		t.Fatalf("acquire second: %v", err)
	}
	if second.Reused {
		t.Error("second lease.Reused = true, want false when the pool is empty")
	}
	if second.Path == first.Path {
		t.Errorf("second lease reused the active path %s", second.Path)
	}
	if got := repo.branch(t, second.Path); got != "feat/second" {
		t.Errorf("second lease branch = %q, want feat/second", got)
	}
	if got := pool.StandbyCount(); got != 0 {
		t.Errorf("standby count = %d, want 0", got)
	}
}

func TestPoolAcquireRejectsInvalidBranch(t *testing.T) {
	repo := newTestRepo(t)
	pool := newTestPool(t, repo, func(cfg *PoolConfig) { cfg.StandbySize = 1 })
	ctx := context.Background()

	if _, err := pool.Acquire(ctx, AcquireRequest{}); err == nil {
		t.Error("acquire without a branch = nil, want an error")
	}
	if _, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/bad..name"}); err == nil {
		t.Error("acquire with an invalid branch = nil, want an error")
	}
	if got := pool.LeaseCount(); got != 0 {
		t.Errorf("lease count = %d, want 0", got)
	}
}

func TestPoolAcquireAdoptsExternalLinkedWorktree(t *testing.T) {
	repo := newTestRepo(t)
	pool := newTestPool(t, repo, func(cfg *PoolConfig) { cfg.StandbySize = 1 })
	ctx := context.Background()
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}

	external := filepath.Join(t.TempDir(), "external")
	mustGit(t, repo.git, repo.work, "worktree", "add", "-b", "feat/external", external, "HEAD")

	lease, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/external", ExistingWorktree: external})
	if err != nil {
		t.Fatalf("acquire external: %v", err)
	}
	if !lease.External {
		t.Error("lease.External = false, want true for an external linked worktree")
	}
	if lease.Reused {
		t.Error("lease.Reused = true, want false for an external linked worktree")
	}
	if canonicalPath(lease.Path) != canonicalPath(external) {
		t.Errorf("lease.Path = %s, want %s", lease.Path, external)
	}
	if lease.Branch != "feat/external" {
		t.Errorf("lease.Branch = %q, want feat/external", lease.Branch)
	}
	// The standby set is untouched because no pooled worktree was consumed.
	if got := pool.StandbyCount(); got != 1 {
		t.Errorf("standby count = %d, want 1", got)
	}
	// Releasing an external lease never touches the caller's worktree.
	writeFile(t, filepath.Join(external, "notes.txt"), "keep me\n")
	if err := pool.Release(ctx, lease, ReleaseOptions{}); err != nil {
		t.Fatalf("release external: %v", err)
	}
	if _, err := os.Stat(filepath.Join(external, "notes.txt")); err != nil {
		t.Errorf("external worktree was modified by release: %v", err)
	}
	if got := pool.LeaseCount(); got != 0 {
		t.Errorf("lease count = %d, want 0", got)
	}
}

func TestPoolAcquireIgnoresExternalWorktreeWhenReuseIsDisabled(t *testing.T) {
	repo := newTestRepo(t)
	pool := newTestPool(t, repo, func(cfg *PoolConfig) {
		cfg.StandbySize = 1
		cfg.ReuseLinkedWorktree = reuseFlag(false)
	})
	ctx := context.Background()
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}

	external := filepath.Join(t.TempDir(), "external")
	mustGit(t, repo.git, repo.work, "worktree", "add", "-b", "feat/external", external, "HEAD")

	lease, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/pooled", ExistingWorktree: external})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if lease.External {
		t.Error("lease.External = true, want false when reuse is disabled")
	}
	if canonicalPath(lease.Path) == canonicalPath(external) {
		t.Errorf("lease.Path = %s, want a pooled worktree instead of the external one", lease.Path)
	}
	if got := repo.branch(t, external); got != "feat/external" {
		t.Errorf("external worktree branch = %q, want it left untouched", got)
	}
}

func TestPoolAcquireRejectsNonLinkedWorktree(t *testing.T) {
	repo := newTestRepo(t)
	pool := newTestPool(t, repo, func(cfg *PoolConfig) { cfg.StandbySize = 1 })
	ctx := context.Background()

	plain := t.TempDir()
	if _, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/external", ExistingWorktree: plain}); err == nil {
		t.Error("acquire with a plain directory = nil, want an error")
	}
	if _, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/external", ExistingWorktree: repo.work}); err == nil {
		t.Error("acquire with the main worktree = nil, want an error")
	}
	if _, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/external", ExistingWorktree: filepath.Join(plain, "missing")}); err == nil {
		t.Error("acquire with a missing path = nil, want an error")
	}
	if got := pool.LeaseCount(); got != 0 {
		t.Errorf("lease count = %d, want 0", got)
	}
}

func TestPoolReleaseRecyclesDirtyWorktreeIntoStandby(t *testing.T) {
	repo := newTestRepo(t)
	pool := newTestPool(t, repo, func(cfg *PoolConfig) { cfg.StandbySize = 1 })
	ctx := context.Background()
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}

	lease, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/dirty"})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	writeFile(t, filepath.Join(lease.Path, "dirty.txt"), "scratch\n")
	writeFile(t, filepath.Join(lease.Path, "scratch", "nested.txt"), "scratch\n")
	writeFile(t, filepath.Join(lease.Path, "README.md"), "# rewritten\n")

	if err := pool.Release(ctx, lease, ReleaseOptions{}); err != nil {
		t.Fatalf("release: %v", err)
	}
	if !dirExists(lease.Path) {
		t.Fatalf("recycled worktree %s was removed", lease.Path)
	}
	if got := mustGit(t, repo.git, lease.Path, "status", "--porcelain"); got != "" {
		t.Errorf("recycled worktree is dirty: %q", got)
	}
	if got := repo.branch(t, lease.Path); got != "HEAD" {
		t.Errorf("recycled branch = %q, want detached HEAD", got)
	}
	if got, want := repo.head(t, lease.Path), repo.head(t, repo.work); got != want {
		t.Errorf("recycled head = %s, want %s", got, want)
	}
	if _, err := os.Stat(filepath.Join(lease.Path, "dirty.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("dirty file survived the recycle: %v", err)
	}
	if got := pool.StandbyCount(); got != 1 {
		t.Errorf("standby count = %d, want 1", got)
	}

	again, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/again"})
	if err != nil {
		t.Fatalf("acquire again: %v", err)
	}
	if !again.Reused || again.Path != lease.Path {
		t.Errorf("second lease = {Reused:%v Path:%s}, want the recycled %s", again.Reused, again.Path, lease.Path)
	}
}

func TestPoolReleaseKeepLeavesWorktreeInPlace(t *testing.T) {
	repo := newTestRepo(t)
	pool := newTestPool(t, repo, func(cfg *PoolConfig) { cfg.StandbySize = 1 })
	ctx := context.Background()
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}

	lease, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/keep"})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	writeFile(t, filepath.Join(lease.Path, "kept.txt"), "keep me\n")

	if err := pool.Release(ctx, lease, ReleaseOptions{Keep: true}); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, err := os.Stat(filepath.Join(lease.Path, "kept.txt")); err != nil {
		t.Errorf("kept file was removed: %v", err)
	}
	if got := repo.branch(t, lease.Path); got != "feat/keep" {
		t.Errorf("kept branch = %q, want feat/keep", got)
	}
	if got := pool.StandbyCount(); got != 0 {
		t.Errorf("standby count = %d, want 0 because the kept worktree leaves the pool", got)
	}
	if got := pool.LeaseCount(); got != 0 {
		t.Errorf("lease count = %d, want 0", got)
	}

	// A later warm allocates a fresh directory instead of reusing the kept one.
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm after keep: %v", err)
	}
	standby := pool.StandbyPaths()
	if len(standby) != 1 {
		t.Fatalf("standby paths = %v, want one entry", standby)
	}
	if canonicalPath(standby[0]) == canonicalPath(lease.Path) {
		t.Errorf("standby reused the kept worktree %s", lease.Path)
	}
}

func TestPoolReleaseRemovesWorktreeWhenStandbyIsFull(t *testing.T) {
	repo := newTestRepo(t)
	pool := newTestPool(t, repo, func(cfg *PoolConfig) { cfg.StandbySize = 1 })
	ctx := context.Background()
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}

	lease, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/overflow"})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("rewarm: %v", err)
	}
	if got := pool.StandbyCount(); got != 1 {
		t.Fatalf("standby count = %d, want 1", got)
	}

	if err := pool.Release(ctx, lease, ReleaseOptions{}); err != nil {
		t.Fatalf("release: %v", err)
	}
	if dirExists(lease.Path) {
		t.Errorf("overflow worktree %s still exists", lease.Path)
	}
	if got := pool.StandbyCount(); got != 1 {
		t.Errorf("standby count = %d, want 1", got)
	}
	if got := mustGit(t, repo.git, repo.work, "worktree", "list", "--porcelain"); strings.Contains(got, lease.Path) {
		t.Errorf("git still tracks the removed worktree: %q", got)
	}
}

func TestPoolReleaseIsIdempotent(t *testing.T) {
	repo := newTestRepo(t)
	pool := newTestPool(t, repo, func(cfg *PoolConfig) { cfg.StandbySize = 1 })
	ctx := context.Background()
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}
	lease, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/idempotent"})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if err := pool.Release(ctx, lease, ReleaseOptions{}); err != nil {
		t.Fatalf("first release: %v", err)
	}
	if err := pool.Release(ctx, lease, ReleaseOptions{}); err != nil {
		t.Fatalf("second release: %v", err)
	}
	if err := pool.Release(ctx, nil, ReleaseOptions{}); err == nil {
		t.Error("release of a nil lease = nil, want an error")
	}
	if got := pool.StandbyCount(); got != 1 {
		t.Errorf("standby count = %d, want 1", got)
	}
}

func TestPoolCloseRemovesPooledWorktrees(t *testing.T) {
	repo := newTestRepo(t)
	pool := newTestPool(t, repo, func(cfg *PoolConfig) { cfg.StandbySize = 2 })
	ctx := context.Background()
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}
	lease, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/active"})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	standby := pool.StandbyPaths()
	leasePath := lease.Path

	if err := pool.Close(ctx); err != nil {
		t.Fatalf("close: %v", err)
	}
	for _, path := range standby {
		if dirExists(path) {
			t.Errorf("idle worktree %s survived Close", path)
		}
	}
	// A worktree that still carries a lease must survive Close: its holder may
	// still be running commands in it.
	if !dirExists(leasePath) {
		t.Errorf("leased worktree %s was removed by Close", leasePath)
	}
	if got := pool.LeaseCount(); got != 1 {
		t.Errorf("lease count after Close = %d, want 1 for the still leased worktree", got)
	}
	if err := pool.Close(ctx); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if !dirExists(leasePath) {
		t.Errorf("leased worktree %s was removed by the second Close", leasePath)
	}
	if err := pool.Warm(ctx); !errors.Is(err, ErrPoolClosed) {
		t.Errorf("warm after close = %v, want ErrPoolClosed", err)
	}
	if _, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/after-close"}); !errors.Is(err, ErrPoolClosed) {
		t.Errorf("acquire after close = %v, want ErrPoolClosed", err)
	}
	if got := mustGit(t, repo.git, repo.work, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 2 {
		t.Errorf("git worktree list = %q, want the main worktree and the leased one", got)
	}
}

func TestPoolReleaseAfterCloseRemovesWorktree(t *testing.T) {
	repo := newTestRepo(t)
	pool := newTestPool(t, repo, func(cfg *PoolConfig) { cfg.StandbySize = 2 })
	ctx := context.Background()
	lease, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/release-after-close"})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if err := pool.Close(ctx); err != nil {
		t.Fatalf("close: %v", err)
	}
	if !dirExists(lease.Path) {
		t.Fatalf("leased worktree %s was removed by Close", lease.Path)
	}

	// Close freed the standby set, so the lease holder is the last owner and
	// Release has to delete the worktree instead of parking it where nothing
	// would reclaim it.
	if err := pool.Release(ctx, lease, ReleaseOptions{}); err != nil {
		t.Fatalf("release after close: %v", err)
	}
	if dirExists(lease.Path) {
		t.Errorf("worktree %s survived Release on a closed pool", lease.Path)
	}
	if got := pool.StandbyCount(); got != 0 {
		t.Errorf("standby count after release on a closed pool = %d, want 0", got)
	}
	if got := pool.LeaseCount(); got != 0 {
		t.Errorf("lease count after release on a closed pool = %d, want 0", got)
	}
	if got := pool.OrphanPaths(); len(got) != 0 {
		t.Errorf("orphan paths after release on a closed pool = %v, want none", got)
	}
	if got := mustGit(t, repo.git, repo.work, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Errorf("git worktree list = %q, want only the main worktree", got)
	}
}

func TestPoolConcurrentAcquireRelease(t *testing.T) {
	repo := newTestRepo(t)
	pool := newTestPool(t, repo, func(cfg *PoolConfig) { cfg.StandbySize = 2 })
	ctx := context.Background()
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}

	const (
		workers = 6
		rounds  = 2
	)
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		active = map[string]string{}
		errs   []error
	)
	record := func(err error) {
		mu.Lock()
		defer mu.Unlock()
		errs = append(errs, err)
	}
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for round := 0; round < rounds; round++ {
				branch := fmt.Sprintf("feat/worker-%d-round-%d", worker, round)
				lease, err := pool.Acquire(ctx, AcquireRequest{Branch: branch})
				if err != nil {
					record(fmt.Errorf("acquire %s: %w", branch, err))
					return
				}
				mu.Lock()
				owner, duplicate := active[lease.Path]
				active[lease.Path] = branch
				mu.Unlock()
				if duplicate {
					record(fmt.Errorf("path %s leased twice (%s and %s)", lease.Path, owner, branch))
				}
				if writeErr := os.WriteFile(filepath.Join(lease.Path, "worker.txt"), []byte(branch), 0o600); writeErr != nil {
					record(fmt.Errorf("write worker file: %w", writeErr))
				}
				mu.Lock()
				delete(active, lease.Path)
				mu.Unlock()
				if releaseErr := pool.Release(ctx, lease, ReleaseOptions{}); releaseErr != nil {
					record(fmt.Errorf("release %s: %w", branch, releaseErr))
				}
			}
		}(worker)
	}
	wg.Wait()

	for _, err := range errs {
		t.Errorf("concurrent pool use: %v", err)
	}
	if got := pool.LeaseCount(); got != 0 {
		t.Errorf("lease count = %d, want 0", got)
	}
	if got := pool.StandbyCount(); got > 2 {
		t.Errorf("standby count = %d, want at most 2", got)
	}
}

// failingGit fails the git invocations selected by fail and delegates every
// other invocation to base, so a test can break one step of a pool operation.
type failingGit struct {
	base GitRunner
	fail func(args []string) bool
}

// Run implements GitRunner.
func (g failingGit) Run(ctx context.Context, dir string, args ...string) (GitResult, error) {
	if g.fail(args) {
		return GitResult{ExitCode: 1, Stderr: "simulated git failure"}, fmt.Errorf("simulated git failure: git %s", strings.Join(args, " "))
	}
	return g.base.Run(ctx, dir, args...)
}

// failingReset returns a runner whose git reset always fails, so a release can
// never clean its worktree.
func failingReset(base GitRunner) GitRunner {
	return failingGit{base: base, fail: func(args []string) bool {
		return len(args) > 0 && args[0] == "reset"
	}}
}

// TestPoolReleaseKeepsFailedCleanupTracked covers a release whose git cleanup
// fails: the pool must keep owning the worktree so Close can still remove it.
func TestPoolReleaseKeepsFailedCleanupTracked(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	pool := newTestPool(t, repo, func(cfg *PoolConfig) {
		cfg.StandbySize = 2
		cfg.Git = failingReset(repo.git)
	})
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}
	lease, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/failed-release"})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	leasePath := lease.Path

	releaseErr := pool.Release(ctx, lease, ReleaseOptions{})
	if releaseErr == nil {
		t.Fatal("release with a failing git reset = nil, want an error")
	}
	if !strings.Contains(releaseErr.Error(), "reset") {
		t.Fatalf("release error = %v, want it to name the failed reset", releaseErr)
	}
	if !dirExists(leasePath) {
		t.Fatalf("worktree %s disappeared during a failed release", leasePath)
	}
	if got := pool.LeaseCount(); got != 0 {
		t.Errorf("lease count = %d, want 0 once the lease is no longer outstanding", got)
	}
	if got := pool.OrphanPaths(); len(got) != 1 || got[0] != leasePath {
		t.Errorf("orphan paths = %v, want [%s]", got, leasePath)
	}

	if err := pool.Close(ctx); err != nil {
		t.Fatalf("close: %v", err)
	}
	if dirExists(leasePath) {
		t.Errorf("orphaned worktree %s survived Close", leasePath)
	}
	if got := mustGit(t, repo.git, repo.work, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Errorf("git worktree list = %q, want only the main worktree", got)
	}
}

// TestPoolAcquireResumesExistingBranchWithoutReset pins that Acquire never
// moves a branch that already carries commits: git's checkout -B and worktree
// add -B would reset it to the base commit and drop them.
func TestPoolAcquireResumesExistingBranchWithoutReset(t *testing.T) {
	repo := newTestRepo(t)
	pool := newTestPool(t, repo, func(cfg *PoolConfig) { cfg.StandbySize = 1 })
	ctx := context.Background()
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}

	writeFile(t, filepath.Join(repo.work, "feature.txt"), "work in progress\n")
	mustGit(t, repo.git, repo.work, "checkout", "-b", "feat/existing")
	mustGit(t, repo.git, repo.work, "add", "--", "feature.txt")
	mustGit(t, repo.git, repo.work, "commit", "-m", "feat: keep me")
	tip := repo.head(t, repo.work)
	mustGit(t, repo.git, repo.work, "checkout", "main")

	lease, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/existing"})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if got := repo.head(t, lease.Path); got != tip {
		t.Errorf("lease head = %s, want the existing branch tip %s", got, tip)
	}
	if !lease.Resumed {
		t.Error("lease.Resumed = false, want true for an existing branch")
	}
	if lease.BaseCommit != tip {
		t.Errorf("lease base commit = %s, want %s", lease.BaseCommit, tip)
	}
	if got := mustGit(t, repo.git, repo.work, "rev-parse", "refs/heads/feat/existing"); got != tip {
		t.Errorf("branch tip = %s, want the existing commit %s", got, tip)
	}
	if _, err := os.Stat(filepath.Join(lease.Path, "feature.txt")); err != nil {
		t.Errorf("committed file of the resumed branch is missing: %v", err)
	}
	if err := pool.Release(ctx, lease, ReleaseOptions{}); err != nil {
		t.Fatalf("release: %v", err)
	}
	if got := mustGit(t, repo.git, repo.work, "rev-parse", "refs/heads/feat/existing"); got != tip {
		t.Errorf("branch tip after release = %s, want %s", got, tip)
	}
}

// TestPoolReleasePreservesIgnoredFiles pins that a recycling release removes
// untracked files but leaves files git ignores alone.
func TestPoolReleasePreservesIgnoredFiles(t *testing.T) {
	repo := newTestRepo(t)
	writeFile(t, filepath.Join(repo.work, ".git", "info", "exclude"), "ignored.txt\n")
	pool := newTestPool(t, repo, func(cfg *PoolConfig) { cfg.StandbySize = 1 })
	ctx := context.Background()
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}
	lease, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/ignored"})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	writeFile(t, filepath.Join(lease.Path, "ignored.txt"), "cache\n")
	writeFile(t, filepath.Join(lease.Path, "scratch.txt"), "scratch\n")
	if err := pool.Release(ctx, lease, ReleaseOptions{}); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, err := os.Stat(filepath.Join(lease.Path, "ignored.txt")); err != nil {
		t.Errorf("ignored file was removed by Release: %v", err)
	}
	if _, err := os.Stat(filepath.Join(lease.Path, "scratch.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("untracked file survived Release: %v", err)
	}
}

// blockingGit blocks the git invocations selected by blockOn until release is
// closed, so a test can watch what the pool does while a git call runs.
type blockingGit struct {
	base    GitRunner
	blockOn func(args []string) bool
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

// Run implements GitRunner.
func (g *blockingGit) Run(ctx context.Context, dir string, args ...string) (GitResult, error) {
	if g.blockOn(args) {
		g.once.Do(func() { close(g.started) })
		<-g.release
	}
	return g.base.Run(ctx, dir, args...)
}

// TestPoolReleaseDoesNotHoldLockDuringGit pins that a slow cleanup does not
// serialize the whole pool: bookkeeping stays readable while Release runs git.
func TestPoolReleaseDoesNotHoldLockDuringGit(t *testing.T) {
	repo := newTestRepo(t)
	blocker := &blockingGit{
		base:    repo.git,
		blockOn: func(args []string) bool { return len(args) > 0 && args[0] == "clean" },
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	pool := newTestPool(t, repo, func(cfg *PoolConfig) {
		cfg.StandbySize = 1
		cfg.Git = blocker
	})
	ctx := context.Background()
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}
	lease, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/locked"})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- pool.Release(ctx, lease, ReleaseOptions{}) }()
	select {
	case <-blocker.started:
	case <-time.After(15 * time.Second):
		close(blocker.release)
		t.Fatal("release never reached the git clean step")
	}

	observed := make(chan int, 1)
	go func() { observed <- pool.StandbyCount() }()
	select {
	case <-observed:
	case <-time.After(5 * time.Second):
		close(blocker.release)
		t.Fatal("pool bookkeeping blocked while a release was running git")
	}

	close(blocker.release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("release: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("release did not finish after the git call was unblocked")
	}
	if got := pool.StandbyCount(); got != 1 {
		t.Errorf("standby count = %d, want 1", got)
	}
}

// TestPoolPruneKeepsSymlinkedOrphan pins that reclaimOrphans resolves the path
// it is about to delete: a symlinked orphan entry that points outside the pool
// directory is never removed wholesale.
func TestPoolPruneKeepsSymlinkedOrphan(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	pool := newTestPool(t, repo, func(cfg *PoolConfig) {
		cfg.StandbySize = 2
		cfg.Git = failingReset(repo.git)
	})
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}
	lease, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/orphan-link"})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	orphanPath := lease.Path
	if err := pool.Release(ctx, lease, ReleaseOptions{}); err == nil {
		t.Fatal("release with a failing git reset = nil, want an error")
	}
	if got := pool.OrphanPaths(); len(got) != 1 || got[0] != orphanPath {
		t.Fatalf("orphan paths = %v, want [%s]", got, orphanPath)
	}

	victimDir := t.TempDir()
	victim := filepath.Join(victimDir, "victim.txt")
	writeFile(t, victim, "keep me\n")
	if err := os.RemoveAll(orphanPath); err != nil {
		t.Fatalf("clear orphan directory: %v", err)
	}
	if err := os.Symlink(victimDir, orphanPath); err != nil {
		t.Fatalf("plant orphan symlink: %v", err)
	}

	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("rewarm: %v", err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("symlink target file was deleted: %v", err)
	}
	if got := pool.OrphanPaths(); len(got) != 1 || got[0] != orphanPath {
		t.Errorf("orphan paths = %v, want the symlinked entry [%s] to stay tracked", got, orphanPath)
	}
	// Drop the planted symlink so the pool cleanup at the end of the test has
	// no leftover it refuses to delete through a link.
	if err := os.Remove(orphanPath); err != nil {
		t.Fatalf("remove orphan symlink: %v", err)
	}
	entries, err := os.ReadDir(victimDir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "victim.txt" {
		t.Errorf("symlink target directory = %v, %v; want only victim.txt", entries, err)
	}
}

// TestPoolPruneReclaimsFailedReleaseWorktree checks that a later prune, run by
// Warm, reclaims a worktree that a failed release left behind.
func TestPoolPruneReclaimsFailedReleaseWorktree(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	pool := newTestPool(t, repo, func(cfg *PoolConfig) {
		cfg.StandbySize = 2
		cfg.Git = failingReset(repo.git)
	})
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}
	lease, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/failed-prune"})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	leasePath := lease.Path
	// A leftover file marks the exact state the failed release could not clean.
	leftover := filepath.Join(leasePath, "leftover.txt")
	writeFile(t, leftover, "leftover\n")

	if err := pool.Release(ctx, lease, ReleaseOptions{}); err == nil {
		t.Fatal("release with a failing git reset = nil, want an error")
	}
	if !dirExists(leasePath) {
		t.Fatalf("worktree %s disappeared during a failed release", leasePath)
	}
	if got := pool.OrphanPaths(); len(got) != 1 || got[0] != leasePath {
		t.Fatalf("orphan paths = %v, want [%s]", got, leasePath)
	}

	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("rewarm: %v", err)
	}
	// Warm refills the freed standby slot, so the reclaimed directory may come
	// back as a brand new standby worktree. What must not survive is the state
	// of the failed lease, so check its leftover file and that any directory at
	// the path is a standby the pool manages.
	if _, err := os.Stat(leftover); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("orphaned worktree %s survived prune: %s still exists", leasePath, leftover)
	}
	if dirExists(leasePath) && !slices.Contains(pool.StandbyPaths(), leasePath) {
		t.Errorf("orphaned worktree %s survived prune as an unmanaged directory", leasePath)
	}
	if got := pool.OrphanPaths(); len(got) != 0 {
		t.Errorf("orphan paths after prune = %v, want none", got)
	}
	if got := pool.StandbyCount(); got != 2 {
		t.Errorf("standby count = %d, want 2", got)
	}
}
