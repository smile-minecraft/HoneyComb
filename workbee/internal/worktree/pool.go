package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const (
	// defaultStandbySize is the number of standby worktrees Warm keeps ready.
	defaultStandbySize = 2
	// defaultBaseRef is the revision a lease starts from when none is given.
	defaultBaseRef = "HEAD"
	// poolStateDirName holds local-only state inside a repository.
	poolStateDirName = ".workbee"
	// poolWorktreeDirName is the directory below poolStateDirName that holds
	// standby worktrees.
	poolWorktreeDirName = "worktrees"
	// standbyDirPrefix names standby worktree directories.
	standbyDirPrefix = "standby-"
	// maxStandbySlots bounds the standby directory search.
	maxStandbySlots = 1024
)

var (
	// ErrPoolClosed is returned once Close has released the pooled worktrees.
	ErrPoolClosed = errors.New("worktree: pool is closed")
	// ErrInvalidConfig reports an unusable PoolConfig.
	ErrInvalidConfig = errors.New("worktree: invalid pool config")
)

// PoolConfig configures a Pool. RepoRoot is mandatory; every other field falls
// back to its documented default.
type PoolConfig struct {
	// RepoRoot is the git repository that owns the pool.
	RepoRoot string
	// PoolDir holds the standby linked worktrees. It defaults to
	// <RepoRoot>/.workbee/worktrees.
	PoolDir string
	// StandbySize is the number of standby worktrees Warm keeps ready. It
	// defaults to 2.
	StandbySize int
	// ReuseLinkedWorktree lets Acquire adopt a linked worktree that the caller
	// passes in AcquireRequest.ExistingWorktree. A nil value keeps the
	// documented default of enabled.
	ReuseLinkedWorktree *bool
	// BaseRef is the revision new leases start from. It defaults to HEAD.
	BaseRef string
	// Git overrides the git CLI runner. Nil means CLIGit.
	Git GitRunner
}

// DefaultPoolConfig returns a PoolConfig with the documented defaults applied
// explicitly.
func DefaultPoolConfig(repoRoot string) PoolConfig {
	reuse := true
	return PoolConfig{
		RepoRoot:            repoRoot,
		PoolDir:             filepath.Join(repoRoot, poolStateDirName, poolWorktreeDirName),
		StandbySize:         defaultStandbySize,
		ReuseLinkedWorktree: &reuse,
		BaseRef:             defaultBaseRef,
	}
}

// normalize fills in defaults and rejects unusable configurations.
func (c PoolConfig) normalize() (PoolConfig, error) {
	root := strings.TrimSpace(c.RepoRoot)
	if root == "" {
		return PoolConfig{}, fmt.Errorf("%w: RepoRoot is required", ErrInvalidConfig)
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return PoolConfig{}, fmt.Errorf("%w: resolve RepoRoot: %v", ErrInvalidConfig, err)
	}
	c.RepoRoot = absoluteRoot

	if strings.TrimSpace(c.PoolDir) == "" {
		c.PoolDir = filepath.Join(absoluteRoot, poolStateDirName, poolWorktreeDirName)
	} else {
		absolutePool, poolErr := filepath.Abs(c.PoolDir)
		if poolErr != nil {
			return PoolConfig{}, fmt.Errorf("%w: resolve PoolDir: %v", ErrInvalidConfig, poolErr)
		}
		c.PoolDir = absolutePool
	}

	if c.StandbySize < 0 {
		return PoolConfig{}, fmt.Errorf("%w: StandbySize must not be negative", ErrInvalidConfig)
	}
	if c.StandbySize == 0 {
		c.StandbySize = defaultStandbySize
	}
	if strings.TrimSpace(c.BaseRef) == "" {
		c.BaseRef = defaultBaseRef
	}
	c.Git = gitOrCLI(c.Git)
	return c, nil
}

// reuseLinkedWorktree reports whether externally supplied linked worktrees may
// be adopted.
func (c PoolConfig) reuseLinkedWorktree() bool {
	if c.ReuseLinkedWorktree == nil {
		return true
	}
	return *c.ReuseLinkedWorktree
}

// Lease is one checked-out worktree handed to a caller.
type Lease struct {
	// Path is the absolute path of the worktree.
	Path string
	// Branch is the branch checked out in the lease.
	Branch string
	// BaseCommit is the commit the lease started from.
	BaseCommit string
	// Reused reports that a warm standby worktree was recycled instead of a new
	// one being created.
	Reused bool
	// Resumed reports that the requested branch already existed at a different
	// commit than the requested base, so it was checked out at its own tip
	// instead of being reset. BaseCommit is that tip.
	Resumed bool
	// External reports that the lease wraps a caller-provided linked worktree
	// that the pool does not own.
	External bool
}

// AcquireRequest describes the worktree a caller needs.
type AcquireRequest struct {
	// Branch is the branch that must be checked out in the lease.
	Branch string
	// BaseRef overrides PoolConfig.BaseRef for this lease.
	BaseRef string
	// ExistingWorktree reuses an already existing linked worktree when
	// PoolConfig.ReuseLinkedWorktree allows it.
	ExistingWorktree string
}

// ReleaseOptions controls what happens to a released worktree.
type ReleaseOptions struct {
	// Keep leaves the worktree on disk untouched and only drops pool tracking.
	// Use it when the worktree still holds work the caller has not committed:
	// a recycling release detaches the worktree at the base commit, resets it
	// and removes every file git does not track.
	Keep bool
}

// Pool hands out git linked worktrees from a warm standby set. Every exported
// method is safe for concurrent use.
type Pool struct {
	cfg       PoolConfig
	git       GitRunner
	commonDir string

	mu        sync.Mutex
	standby   []string
	leases    map[string]Lease
	orphans   []string
	releasing map[string]bool
	closed    bool
}

// NewPool validates cfg and prepares a pool. No worktree is created until Warm
// or Acquire runs.
func NewPool(cfg PoolConfig) (*Pool, error) {
	normalized, err := cfg.normalize()
	if err != nil {
		return nil, err
	}
	pool := &Pool{
		cfg:       normalized,
		git:       normalized.Git,
		leases:    map[string]Lease{},
		releasing: map[string]bool{},
	}
	commonDir, err := pool.resolveGitPath(context.Background(), normalized.RepoRoot, "--git-common-dir")
	if err != nil {
		return nil, fmt.Errorf("worktree: %s is not a git repository: %w", normalized.RepoRoot, err)
	}
	pool.commonDir = canonicalPath(commonDir)
	return pool, nil
}

// PoolDir reports the directory that holds standby worktrees.
func (p *Pool) PoolDir() string { return p.cfg.PoolDir }

// StandbyCount reports how many standby worktrees are ready for reuse.
func (p *Pool) StandbyCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.standby)
}

// LeaseCount reports how many leases are currently outstanding.
func (p *Pool) LeaseCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.leases)
}

// StandbyPaths returns a copy of the standby worktree paths in reuse order.
func (p *Pool) StandbyPaths() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.standby...)
}

// OrphanPaths returns the worktrees that a failed release could not clean and
// that are waiting for prune or Close to reclaim them.
func (p *Pool) OrphanPaths() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.orphans...)
}

// Warm fills the standby set up to PoolConfig.StandbySize. Warm is idempotent:
// calling it again only tops up missing standby worktrees.
func (p *Pool) Warm(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrPoolClosed
	}
	if err := os.MkdirAll(p.cfg.PoolDir, 0o750); err != nil {
		return fmt.Errorf("worktree: create pool dir: %w", err)
	}
	baseCommit, err := p.baseCommit(ctx, p.cfg.BaseRef)
	if err != nil {
		return err
	}
	p.prune(ctx)
	p.dropMissingStandby()
	for len(p.standby) < p.cfg.StandbySize {
		path, pathErr := p.nextStandbyPath()
		if pathErr != nil {
			return pathErr
		}
		if _, err := p.git.Run(ctx, p.cfg.RepoRoot, "worktree", "add", "--detach", path, baseCommit); err != nil {
			return fmt.Errorf("worktree: add standby worktree at %s: %w", path, err)
		}
		p.standby = append(p.standby, path)
	}
	return nil
}

// Acquire returns a worktree checked out on the requested branch. It prefers an
// externally supplied linked worktree, then a warm standby worktree, and only
// creates a new worktree when the pool is empty.
func (p *Pool) Acquire(ctx context.Context, req AcquireRequest) (*Lease, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, ErrPoolClosed
	}
	branch := strings.TrimSpace(req.Branch)
	if branch == "" {
		return nil, errors.New("worktree: acquire requires a branch name")
	}
	if err := p.validateBranchName(ctx, branch); err != nil {
		return nil, err
	}
	baseCommit, err := p.baseCommit(ctx, req.BaseRef)
	if err != nil {
		return nil, err
	}
	if p.cfg.reuseLinkedWorktree() && strings.TrimSpace(req.ExistingWorktree) != "" {
		return p.acquireExternal(ctx, req.ExistingWorktree, branch, baseCommit)
	}
	start, resumed, err := p.branchStart(ctx, branch, baseCommit)
	if err != nil {
		return nil, err
	}
	if lease, ok := p.takeStandby(ctx, branch, start, resumed); ok {
		return p.track(lease), nil
	}
	return p.createFresh(ctx, branch, start, resumed)
}

// branchStart decides which commit the lease checks out. git checkout -B and
// git worktree add -B reset an existing branch to the commit they are given,
// which silently drops every commit the branch already carried, so a branch
// that already exists at a different commit is resumed at its own tip instead
// of being moved back to the base.
func (p *Pool) branchStart(ctx context.Context, branch, baseCommit string) (string, bool, error) {
	tip, exists, err := p.localBranchTip(ctx, branch)
	if err != nil {
		return "", false, err
	}
	if !exists || tip == baseCommit {
		return baseCommit, false, nil
	}
	return tip, true, nil
}

// localBranchTip reports the commit refs/heads/<branch> points at and whether
// the branch exists at all.
func (p *Pool) localBranchTip(ctx context.Context, branch string) (string, bool, error) {
	res, err := p.git.Run(ctx, p.cfg.RepoRoot, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if err != nil {
		var commandErr *GitCommandError
		if errors.As(err, &commandErr) && commandErr.Result.ExitCode == 1 && strings.TrimSpace(res.Stdout) == "" {
			return "", false, nil
		}
		return "", false, fmt.Errorf("worktree: inspect branch %q: %w", branch, err)
	}
	tip := strings.TrimSpace(res.Stdout)
	if tip == "" {
		return "", false, nil
	}
	return tip, true, nil
}

// acquireExternal adopts a caller-provided linked worktree without touching it.
func (p *Pool) acquireExternal(ctx context.Context, raw, branch, baseCommit string) (*Lease, error) {
	path, err := p.adoptLinkedWorktree(ctx, raw)
	if err != nil {
		return nil, err
	}
	currentBranch, err := p.currentBranch(ctx, path)
	if err != nil {
		return nil, err
	}
	if currentBranch == "" {
		currentBranch = branch
	}
	return p.track(Lease{
		Path:       path,
		Branch:     currentBranch,
		BaseCommit: baseCommit,
		External:   true,
	}), nil
}

// takeStandby recycles a warm standby worktree onto branch at baseCommit.
func (p *Pool) takeStandby(ctx context.Context, branch, baseCommit string, resumed bool) (Lease, bool) {
	for len(p.standby) > 0 {
		path := p.standby[len(p.standby)-1]
		p.standby = p.standby[:len(p.standby)-1]
		if _, err := os.Stat(path); err != nil {
			continue
		}
		if _, err := p.git.Run(ctx, path, "checkout", "-B", branch, baseCommit); err != nil {
			// A standby that cannot be checked out is unusable: drop it and
			// keep looking for a healthy one.
			if _, removeErr := p.git.Run(ctx, p.cfg.RepoRoot, "worktree", "remove", "--force", "--force", path); removeErr != nil {
				p.markOrphan(path)
			}
			p.prune(ctx)
			continue
		}
		return Lease{Path: path, Branch: branch, BaseCommit: baseCommit, Reused: true, Resumed: resumed}, true
	}
	return Lease{}, false
}

// createFresh adds a brand new worktree when no standby worktree is available.
func (p *Pool) createFresh(ctx context.Context, branch, baseCommit string, resumed bool) (*Lease, error) {
	if err := os.MkdirAll(p.cfg.PoolDir, 0o750); err != nil {
		return nil, fmt.Errorf("worktree: create pool dir: %w", err)
	}
	path, err := p.nextStandbyPath()
	if err != nil {
		return nil, err
	}
	if _, err := p.git.Run(ctx, p.cfg.RepoRoot, "worktree", "add", "-B", branch, path, baseCommit); err != nil {
		return nil, fmt.Errorf("worktree: add worktree for %s: %w", branch, err)
	}
	return p.track(Lease{Path: path, Branch: branch, BaseCommit: baseCommit, Resumed: resumed}), nil
}

// Release returns a lease to the pool. External leases are only dropped from
// pool bookkeeping: the pool never touches a caller-provided worktree. With
// ReleaseOptions.Keep the worktree stays on disk as-is. Otherwise the worktree
// is cleaned, reset to the base commit and returned to the standby set, or
// removed when the standby set is already full or the pool is already closed.
// The lease stays tracked until
// the worktree is cleaned, so a failure leaves the path on the orphan list
// that prune and Close reclaim.
//
// The git work runs outside the pool mutex, so a slow disk cannot block
// Acquire, Close or the other releases for as long as one cleanup takes.
func (p *Pool) Release(ctx context.Context, lease *Lease, opts ReleaseOptions) error {
	if lease == nil {
		return errors.New("worktree: release requires a lease")
	}
	path := lease.Path

	p.mu.Lock()
	if _, tracked := p.leases[path]; !tracked {
		p.mu.Unlock()
		return nil
	}
	if p.releasing[path] {
		// Another goroutine is already recycling this worktree.
		p.mu.Unlock()
		return nil
	}
	// The lease stays tracked until the worktree is back in the standby set
	// or orphaned, so a release that fails part way never loses ownership of
	// the worktree.
	if lease.External || opts.Keep {
		p.forgetLease(path)
		p.mu.Unlock()
		return nil
	}
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			p.forgetLease(path)
			p.dropStandby(path)
			p.prune(ctx)
			p.mu.Unlock()
			return nil
		}
		p.markOrphan(path)
		p.mu.Unlock()
		return fmt.Errorf("worktree: inspect %s: %w", path, err)
	}
	p.releasing[path] = true
	p.mu.Unlock()

	cleanErr := p.cleanWorktree(ctx, path)

	p.mu.Lock()
	delete(p.releasing, path)
	if cleanErr != nil {
		p.markOrphan(path)
		p.mu.Unlock()
		return cleanErr
	}
	p.forgetLease(path)
	// A closed pool has no standby set left to recycle into and no later Close
	// or prune to reclaim a parked worktree, so the last lease holder deletes
	// it instead of leaving it on disk forever.
	if p.closed {
		p.dropStandby(path)
		p.mu.Unlock()
		if err := p.deletePooledWorktree(ctx, path); err != nil {
			p.mu.Lock()
			p.markOrphan(path)
			p.mu.Unlock()
			return err
		}
		return nil
	}
	overflow := len(p.standby) >= p.cfg.StandbySize
	if !overflow && !p.inStandby(path) {
		p.standby = append(p.standby, path)
	}
	p.mu.Unlock()

	if !overflow {
		return nil
	}
	if err := p.removeWorktree(ctx, path); err != nil {
		p.mu.Lock()
		p.markOrphan(path)
		p.mu.Unlock()
		return err
	}
	return nil
}

// cleanWorktree detaches path at the configured base commit and throws away
// every local change git tracks or sees as untracked, so the worktree can be
// recycled. Ignored files stay: "git clean -fd" (no -x) keeps the dependency
// and build caches the host or toolchain deliberately ignored instead of
// deleting them behind the next lease's back.
func (p *Pool) cleanWorktree(ctx context.Context, path string) error {
	baseCommit, err := p.baseCommit(ctx, p.cfg.BaseRef)
	if err != nil {
		return err
	}
	if _, err := p.git.Run(ctx, path, "checkout", "--detach", baseCommit); err != nil {
		return fmt.Errorf("worktree: detach %s: %w", path, err)
	}
	if _, err := p.git.Run(ctx, path, "reset", "--hard", baseCommit); err != nil {
		return fmt.Errorf("worktree: reset %s: %w", path, err)
	}
	if _, err := p.git.Run(ctx, path, "clean", "-fd"); err != nil {
		return fmt.Errorf("worktree: clean %s: %w", path, err)
	}
	if err := p.removeIgnoredSecrets(ctx, path); err != nil {
		return err
	}
	return nil
}

// removeIgnoredSecrets deletes the ignored files that cleanWorktree keeps on
// purpose when they must not survive into the next lease. The dependency and
// build caches stay, but an ignored .env, private key or local database left
// behind by the previous lease would be readable by whoever gets this worktree
// next, so those go even though git ignores them.
func (p *Pool) removeIgnoredSecrets(ctx context.Context, path string) error {
	res, err := p.git.Run(ctx, path, "ls-files", "-z", "--others", "--ignored", "--exclude-standard")
	if err != nil {
		return fmt.Errorf("worktree: list ignored files in %s: %w", path, err)
	}
	for _, rel := range strings.Split(res.Stdout, "\x00") {
		if strings.TrimSpace(rel) == "" {
			continue
		}
		if forbiddenPathReason(rel) == "" {
			continue
		}
		target := filepath.Join(path, filepath.FromSlash(rel))
		info, statErr := os.Lstat(target)
		if statErr != nil || info.IsDir() {
			// Only a regular ignored file can be a credential to drop; a
			// directory entry here is reported empty or nested and is left alone.
			continue
		}
		if removeErr := os.Remove(target); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return fmt.Errorf("worktree: remove ignored %s: %w", rel, removeErr)
		}
	}
	return nil
}

// Close removes every idle worktree the pool owns and releases its
// bookkeeping. Caller-provided external worktrees are left untouched. A
// worktree that still carries an outstanding lease is left on disk: its holder
// may still be running commands in it, so Close never removes a directory out
// from under a lease. Worktrees Close could not remove stay on the orphan list
// instead of disappearing from the bookkeeping. Close is idempotent.
func (p *Pool) Close(ctx context.Context) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	owned := make([]string, 0, len(p.standby)+len(p.orphans))
	owned = append(owned, p.standby...)
	owned = append(owned, p.orphans...)
	// Worktrees with an outstanding lease stay, and keep being tracked so the
	// caller can still see them after Close.
	leased := make([]string, 0, len(p.leases))
	for path, lease := range p.leases {
		if lease.External {
			continue
		}
		leased = append(leased, path)
	}
	p.mu.Unlock()

	var firstErr error
	kept := make([]string, 0)
	for _, path := range owned {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := p.deletePooledWorktree(ctx, path); err != nil {
			kept = append(kept, path)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	p.git.Run(ctx, p.cfg.RepoRoot, "worktree", "prune")

	p.mu.Lock()
	p.standby = nil
	// A Release that failed while Close was deleting unlocked runs concurrent
	// with this goroutine and may have registered a new orphan after the
	// snapshot was taken. Those late orphans are not part of kept, so overwrite
	// nothing: keep the snapshot survivors and append what arrived since.
	p.orphans = mergeOrphans(kept, p.orphans, owned)
	if len(leased) == 0 {
		p.leases = map[string]Lease{}
		p.mu.Unlock()
		return firstErr
	}
	remaining := make(map[string]Lease, len(leased))
	for _, path := range leased {
		if lease, ok := p.leases[path]; ok {
			remaining[path] = lease
		}
	}
	p.leases = remaining
	p.mu.Unlock()
	return firstErr
}

// mergeOrphans combines the survivors of a Close snapshot with the orphans
// registered while the snapshot was being reclaimed. snapshot names every path
// Close already accounted for: anything already listed there was either removed
// or is in kept, so only orphans added since belong after kept. The result keeps
// kept first and holds each path once.
func mergeOrphans(kept, orphans, snapshot []string) []string {
	merged := make([]string, 0, len(kept)+len(orphans))
	seen := make(map[string]struct{}, len(kept)+len(orphans))
	for _, path := range kept {
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		merged = append(merged, path)
	}
	accounted := make(map[string]struct{}, len(snapshot))
	for _, path := range snapshot {
		accounted[path] = struct{}{}
	}
	for _, path := range orphans {
		if _, ok := accounted[path]; ok {
			continue
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		merged = append(merged, path)
	}
	return merged
}

// track records a lease and returns a copy the caller owns.
func (p *Pool) track(lease Lease) *Lease {
	p.leases[lease.Path] = lease
	out := lease
	return &out
}

// removeWorktree deletes a pooled worktree and forgets it. It takes the pool
// mutex itself, so callers must not hold it: the git call runs unlocked.
func (p *Pool) removeWorktree(ctx context.Context, path string) error {
	if _, err := p.git.Run(ctx, p.cfg.RepoRoot, "worktree", "remove", "--force", "--force", path); err != nil {
		return fmt.Errorf("worktree: remove %s: %w", path, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dropStandby(path)
	p.prune(ctx)
	return nil
}

// adoptLinkedWorktree verifies that raw is a linked worktree of this repository
// and returns its absolute path.
func (p *Pool) adoptLinkedWorktree(ctx context.Context, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("worktree: existing worktree path is empty")
	}
	path, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("worktree: resolve existing worktree %q: %w", raw, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("worktree: existing worktree %q is not usable: %w", raw, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("worktree: existing worktree %q is not a directory", raw)
	}
	if _, busy := p.leases[path]; busy {
		return "", fmt.Errorf("worktree: existing worktree %q is already leased", raw)
	}
	toplevel, err := p.resolveGitPath(ctx, path, "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("worktree: %q is not a git worktree: %w", raw, err)
	}
	if canonicalPath(toplevel) != canonicalPath(path) {
		return "", fmt.Errorf("worktree: %q is not a worktree root (root is %s)", raw, toplevel)
	}
	gitDir, err := p.resolveGitPath(ctx, path, "--git-dir")
	if err != nil {
		return "", fmt.Errorf("worktree: %q is not a git worktree: %w", raw, err)
	}
	commonDir, err := p.resolveGitPath(ctx, path, "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("worktree: %q is not a git worktree: %w", raw, err)
	}
	if canonicalPath(commonDir) != p.commonDir {
		return "", fmt.Errorf("worktree: %q belongs to a different repository", raw)
	}
	if canonicalPath(gitDir) == p.commonDir {
		return "", fmt.Errorf("worktree: %q is the main worktree, not a linked worktree", raw)
	}
	return path, nil
}

// baseCommit resolves baseRef, falling back to the configured base ref, to a
// commit id.
func (p *Pool) baseCommit(ctx context.Context, baseRef string) (string, error) {
	ref := strings.TrimSpace(baseRef)
	if ref == "" {
		ref = p.cfg.BaseRef
	}
	res, err := p.git.Run(ctx, p.cfg.RepoRoot, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("worktree: resolve base ref %q: %w", ref, err)
	}
	commit := strings.TrimSpace(res.Stdout)
	if commit == "" {
		return "", fmt.Errorf("worktree: resolve base ref %q: empty commit id", ref)
	}
	return commit, nil
}

// resolveGitPath runs a rev-parse path query and returns an absolute path.
func (p *Pool) resolveGitPath(ctx context.Context, dir, arg string) (string, error) {
	res, err := p.git.Run(ctx, dir, "rev-parse", arg)
	if err != nil {
		return "", err
	}
	out := strings.TrimSpace(res.Stdout)
	if out == "" {
		return "", fmt.Errorf("git rev-parse %s returned no path", arg)
	}
	if !filepath.IsAbs(out) {
		out = filepath.Join(dir, out)
	}
	return filepath.Clean(out), nil
}

// validateBranchName rejects branch names git would refuse.
func (p *Pool) validateBranchName(ctx context.Context, branch string) error {
	if _, err := p.git.Run(ctx, p.cfg.RepoRoot, "check-ref-format", "--branch", branch); err != nil {
		return fmt.Errorf("worktree: invalid branch name %q: %w", branch, err)
	}
	return nil
}

// currentBranch reports the checked-out branch of a worktree, or an empty
// string when HEAD is detached.
func (p *Pool) currentBranch(ctx context.Context, path string) (string, error) {
	res, err := p.git.Run(ctx, path, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", fmt.Errorf("worktree: read current branch of %s: %w", path, err)
	}
	name := strings.TrimSpace(res.Stdout)
	if name == "HEAD" {
		return "", nil
	}
	return name, nil
}

// nextStandbyPath allocates a free standby directory name.
func (p *Pool) nextStandbyPath() (string, error) {
	for slot := 0; slot < maxStandbySlots; slot++ {
		candidate := filepath.Join(p.cfg.PoolDir, standbyDirPrefix+strconv.Itoa(slot))
		if p.inStandby(candidate) {
			continue
		}
		if _, leased := p.leases[candidate]; leased {
			continue
		}
		_, err := os.Stat(candidate)
		if err == nil {
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("worktree: inspect %s: %w", candidate, err)
		}
		return candidate, nil
	}
	return "", errors.New("worktree: unable to allocate a standby directory")
}

// inStandby reports whether path is already part of the standby set.
func (p *Pool) inStandby(path string) bool {
	for _, existing := range p.standby {
		if existing == path {
			return true
		}
	}
	return false
}

// forgetLease drops the lease bookkeeping for path.
func (p *Pool) forgetLease(path string) {
	delete(p.leases, path)
}

// markOrphan hands a worktree the pool still owns but could not clean to the
// orphan list, so prune and Close can reclaim it instead of leaking it.
func (p *Pool) markOrphan(path string) {
	p.forgetLease(path)
	p.dropStandby(path)
	if p.inOrphans(path) {
		return
	}
	p.orphans = append(p.orphans, path)
}

// inOrphans reports whether path is already waiting to be reclaimed.
func (p *Pool) inOrphans(path string) bool {
	for _, existing := range p.orphans {
		if existing == path {
			return true
		}
	}
	return false
}

// reclaimOrphans removes the worktrees an earlier release could not clean.
// A path that still cannot be removed stays on the list for the next attempt.
func (p *Pool) reclaimOrphans(ctx context.Context) {
	if len(p.orphans) == 0 {
		return
	}
	kept := p.orphans[:0]
	for _, path := range p.orphans {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := p.deletePooledWorktree(ctx, path); err != nil {
			kept = append(kept, path)
		}
	}
	p.orphans = kept
}

// deletePooledWorktree removes one worktree path the pool owns. git refuses
// paths it no longer tracks as worktrees, so a leftover whose resolved location
// is still below the pool directory is deleted directly; anything else is left
// alone and reported.
func (p *Pool) deletePooledWorktree(ctx context.Context, path string) error {
	_, err := p.git.Run(ctx, p.cfg.RepoRoot, "worktree", "remove", "--force", "--force", path)
	if err == nil {
		return nil
	}
	if p.insidePoolDir(path) && os.RemoveAll(path) == nil {
		return nil
	}
	return fmt.Errorf("worktree: remove %s: %w", path, err)
}

// insidePoolDir reports whether path really sits below the pool directory. Both
// sides are resolved first: a symlink that replaced a pool entry must never make
// an arbitrary directory look like a pool-owned leftover that os.RemoveAll may
// delete.
func (p *Pool) insidePoolDir(path string) bool {
	poolDir := canonicalPath(p.cfg.PoolDir)
	resolved := canonicalPath(path)
	if poolDir == "" || resolved == "" {
		return false
	}
	rel, err := filepath.Rel(poolDir, resolved)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// dropStandby forgets a standby entry.
func (p *Pool) dropStandby(path string) {
	kept := p.standby[:0]
	for _, existing := range p.standby {
		if existing != path {
			kept = append(kept, existing)
		}
	}
	p.standby = kept
}

// dropMissingStandby forgets standby entries whose directory disappeared.
func (p *Pool) dropMissingStandby() {
	kept := p.standby[:0]
	for _, existing := range p.standby {
		if _, err := os.Stat(existing); err == nil {
			kept = append(kept, existing)
		}
	}
	p.standby = kept
}

// prune reclaims orphaned worktrees and then drops repository bookkeeping for
// worktrees that no longer exist.
func (p *Pool) prune(ctx context.Context) {
	p.reclaimOrphans(ctx)
	p.git.Run(ctx, p.cfg.RepoRoot, "worktree", "prune")
}
