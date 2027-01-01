package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// closeBlockingGit holds the removal of one pooled worktree until the test
// releases it and fails the reset of another, so a test can register a fresh
// orphan while Close is deleting unlocked.
type closeBlockingGit struct {
	base          GitRunner
	failResetIn   string
	started       chan struct{}
	release       chan struct{}
	startOnce     sync.Once
	mu            sync.Mutex
	blockRemovalP string
}

// Run implements GitRunner.
func (g *closeBlockingGit) Run(ctx context.Context, dir string, args ...string) (GitResult, error) {
	if g.blocksRemoval(args) {
		g.startOnce.Do(func() { close(g.started) })
		<-g.release
	}
	if dir == g.failResetIn && len(args) > 0 && args[0] == "reset" {
		return GitResult{Stderr: "reset refused", ExitCode: 1}, fmt.Errorf("git reset refused in %s", dir)
	}
	return g.base.Run(ctx, dir, args...)
}

// blocksRemoval reports whether args remove the worktree the test blocked.
func (g *closeBlockingGit) blocksRemoval(args []string) bool {
	g.mu.Lock()
	target := g.blockRemovalP
	g.mu.Unlock()
	if target == "" || len(args) < 3 || args[0] != "worktree" || args[1] != "remove" {
		return false
	}
	return args[len(args)-1] == target
}

// blockRemovalOf makes the next removal of path wait for release.
func (g *closeBlockingGit) blockRemovalOf(path string) {
	g.mu.Lock()
	g.blockRemovalP = path
	g.mu.Unlock()
}

// TestPoolCloseKeepsOrphanRegisteredDuringRemoval pins that Close merges the
// orphans a concurrent Release registered while Close was deleting unlocked:
// those paths were never part of the snapshot, so overwriting the orphan list
// with the snapshot survivors would leak the worktree out of the bookkeeping.
func TestPoolCloseKeepsOrphanRegisteredDuringRemoval(t *testing.T) {
	repo := newTestRepo(t)
	blocker := &closeBlockingGit{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	blocker.base = repo.git
	pool := newTestPool(t, repo, func(cfg *PoolConfig) {
		cfg.StandbySize = 1
		cfg.Git = blocker
	})
	ctx := context.Background()
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}
	held, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/orphan"})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	// Warm refills the standby slot the lease took, so Close has a worktree to
	// delete while the held lease is released.
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("rewarm: %v", err)
	}
	standby := pool.StandbyPaths()
	if len(standby) != 1 {
		t.Fatalf("standby paths = %v, want one worktree", standby)
	}
	blocker.blockRemovalOf(standby[0])
	blocker.failResetIn = held.Path

	closed := make(chan error, 1)
	go func() { closed <- pool.Close(ctx) }()
	select {
	case <-blocker.started:
	case <-time.After(15 * time.Second):
		close(blocker.release)
		t.Fatal("close never reached the worktree removal step")
	}

	// The release fails while Close is between its two lock windows, so the
	// orphan it registers arrives after Close snapshot the owned worktrees.
	releaseErr := pool.Release(ctx, held, ReleaseOptions{})
	if releaseErr == nil {
		close(blocker.release)
		t.Fatal("release of the blocked worktree should fail its cleanup")
	}

	close(blocker.release)
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("close: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("close did not finish after the removal was unblocked")
	}

	orphans := pool.OrphanPaths()
	if len(orphans) != 1 || orphans[0] != held.Path {
		t.Fatalf("orphan paths = %v, want [%s]", orphans, held.Path)
	}
}

// TestPoolReleaseDropsIgnoredSecrets pins that a recycled worktree keeps the
// ignored caches git clean deliberately preserves but drops the ignored files
// that must never be handed to the next lease.
func TestPoolReleaseDropsIgnoredSecrets(t *testing.T) {
	repo := newTestRepo(t)
	writeFile(t, filepath.Join(repo.work, ".git", "info", "exclude"), ".env\n.env.local\n.env.example\nignored.txt\n")
	pool := newTestPool(t, repo, func(cfg *PoolConfig) { cfg.StandbySize = 1 })
	ctx := context.Background()
	if err := pool.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}
	lease, err := pool.Acquire(ctx, AcquireRequest{Branch: "feat/ignored-secrets"})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	for _, name := range []string{".env", ".env.local", ".env.example", "ignored.txt"} {
		writeFile(t, filepath.Join(lease.Path, name), name+"\n")
	}
	if err := pool.Release(ctx, lease, ReleaseOptions{}); err != nil {
		t.Fatalf("release: %v", err)
	}
	for _, name := range []string{".env", ".env.local"} {
		if _, err := os.Stat(filepath.Join(lease.Path, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("ignored secret %s survived Release: %v", name, err)
		}
	}
	for _, name := range []string{".env.example", "ignored.txt"} {
		if _, err := os.Stat(filepath.Join(lease.Path, name)); err != nil {
			t.Errorf("ignored file %s was removed by Release: %v", name, err)
		}
	}
}
