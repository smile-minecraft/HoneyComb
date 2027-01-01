package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/daemonlog"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/embeddedbee"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/mcphttp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/runtime"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/sessionworktree"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/storagegov"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/toolcacheenv"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// What the resource governor works with.
const (
	// capSpillDirName is the folder below <DataDir>/tmp the capability broker
	// writes the complete output of a tool result it had to shorten into, so an
	// agent can read the part that was left out instead of the broker forwarding
	// it whole.
	capSpillDirName = "cap-spill"
	// toolCacheDirName is the folder below the data directory every agent of
	// this computer shares as its build and package cache.
	toolCacheDirName = "toolcache"
	// governorTick is how often the governor walks over what this daemon holds.
	governorTick = 20 * time.Second
	// workBeeDirName is the folder below the data directory the WorkBee bridge
	// that runs inside this process keeps the snapshots of its conversations in.
	workBeeDirName = "workbee"
	// governorEvictPerTick is how many resting agent processes one low memory
	// tick may let go: enough to come back from the edge, few enough that a
	// conversation the person was about to write in keeps its process.
	governorEvictPerTick = 2
)

// errTotalMemoryUnknown reports a platform whose total memory this daemon reads
// without a cgo dependency on neither linux nor darwin. The governor then never
// claims the machine is low on memory: heavy work is not deferred on a guess.
var errTotalMemoryUnknown = errors.New("honeycombd: the total memory of this machine can not be read")

// resourceGovernor keeps this machine inside the resource budget of its data
// directory.
//
// It hands the budget to the three pieces that enforce it - the capability pool
// (how long an idle upstream may live), the capability firewall (how much of a
// tool result is forwarded) and the heavy execution gate (how many build or test
// commands run at once, and whether the machine has memory for them) - and it
// walks over what the daemon holds every governorTick: idle upstream MCP
// connections go to sleep, resting agent processes make room when memory runs
// low, and the working copies of subagents nobody needs any more are given back.
type resourceGovernor struct {
	d *Daemon
	// now reads the clock of this boot.
	now func() time.Time
	// interval is how often the governor walks over what the daemon holds.
	interval time.Duration
	// evictPerTick is how many resting agent processes one low memory tick may
	// let go.
	evictPerTick int
	// freeMemory reads the free memory of this machine in bytes.
	freeMemory func() (uint64, error)
	// totalMemory reads how much memory this machine has in bytes. It is read
	// once per boot: the answer does not change while the daemon runs.
	totalMemory func() (uint64, error)

	mu     sync.Mutex
	budget protocol.ResourceBudgetPolicy
	// total is what totalMemory answered once it answered.
	total atomic.Uint64
	// reaped counts the working copies this governor gave back since the daemon
	// booted.
	reaped atomic.Int64
	// storage is the one storage governor of this boot: the single schedule
	// behind worktree cleanup, the shared toolchain caches, the capability
	// broker spill files, the daemon log and the idle backup connectors. It has
	// no timer of its own and is ticked from walk.
	storage *storagegov.Governor
	// cancel stops the walk of the governor.
	cancel context.CancelFunc
	// walking waits for the walk of the governor to return.
	walking sync.WaitGroup
}

// newResourceGovernor builds the governor of one daemon. It reads the budget the
// data directory stores, so the pieces wired around it already agree on one
// budget from the first tick.
func newResourceGovernor(d *Daemon) *resourceGovernor {
	g := &resourceGovernor{
		d:            d,
		now:          d.now,
		interval:     governorTick,
		evictPerTick: governorEvictPerTick,
		freeMemory:   swarm.DefaultMemoryProbe(),
		totalMemory:  totalMemoryBytes,
		budget:       d.settings.resourceBudget(),
	}
	g.storage = newDaemonStorageGovernor(d)
	return g
}

// clock reads the time, falling back to the wall clock for a governor built
// without a daemon clock.
func (g *resourceGovernor) clock() time.Time {
	if g.now == nil {
		return time.Now()
	}
	return g.now()
}

// intervalValue is how often the governor walks over what the daemon holds.
func (g *resourceGovernor) intervalValue() time.Duration {
	if g.interval <= 0 {
		return governorTick
	}
	return g.interval
}

// evictPerTickValue is how many resting agent processes one low memory tick may
// let go.
func (g *resourceGovernor) evictPerTickValue() int {
	if g.evictPerTick <= 0 {
		return governorEvictPerTick
	}
	return g.evictPerTick
}

// policy is the budget this governor enforces, in its normalized form.
func (g *resourceGovernor) policy() protocol.ResourceBudgetPolicy {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.budget.Normalize()
}

// spillDir is the folder the capability broker writes truncated tool results
// into: inside the data directory of this boot, never in a folder of the user.
func (g *resourceGovernor) spillDir() string {
	return filepath.Join(g.d.cfg.DataDir, tmpDirName, capSpillDirName)
}

// toolCacheDir is the folder every agent of this computer shares as its build and
// package cache.
func (g *resourceGovernor) toolCacheDir() string {
	return filepath.Join(g.d.cfg.DataDir, toolCacheDirName)
}

// pool is the capability pool the budget applies to, nil for a daemon without a
// capability broker.
func (g *resourceGovernor) pool() *capbroker.Pool {
	if g.d.firewall == nil {
		return nil
	}
	return g.d.firewall.Pool()
}

// setPolicy makes p the budget this boot enforces and hands every part of it to
// the piece that enforces it. The caller is responsible for storing it: the
// handler of resource.budget.set writes settings.json first, so a budget this
// daemon applies is always one a reboot applies again.
func (g *resourceGovernor) setPolicy(p protocol.ResourceBudgetPolicy) {
	normalized := p.Normalize()
	g.mu.Lock()
	g.budget = normalized
	g.mu.Unlock()
	g.apply(normalized)
	g.syncVirtualMCPHTTP()
}

// apply hands the budget to the capability pool, the capability firewall and the
// heavy execution gate. A daemon that runs without one of them applies what it
// has.
func (g *resourceGovernor) apply(p protocol.ResourceBudgetPolicy) {
	if pool := g.pool(); pool != nil {
		pool.SetIdleTTL(time.Duration(p.UpstreamMCPIdleSeconds) * time.Second)
	}
	if g.d.firewall != nil {
		g.d.firewall.SetMaxToolResultBytes(p.MaxToolResultBytes, g.spillDir())
	}
	if gate := g.d.execGate; gate != nil {
		gate.SetLimit(p.GlobalHeavyExecSlots)
		gate.SetMemoryCheck(g.memoryLow)
	}
}

// start begins the walk of the governor and returns at once. A governor that
// already walks is left as it is.
func (g *resourceGovernor) start(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	g.mu.Lock()
	if g.cancel != nil {
		g.mu.Unlock()
		return
	}
	walk, cancel := context.WithCancel(ctx)
	g.cancel = cancel
	g.mu.Unlock()

	g.walking.Add(1)
	go func() {
		defer g.walking.Done()
		ticker := time.NewTicker(g.intervalValue())
		defer ticker.Stop()
		for {
			select {
			case <-walk.Done():
				return
			case <-ticker.C:
				g.walk(walk)
			}
		}
	}()
}

// stop ends the walk of the governor and waits for the tick it may be in the
// middle of, so nothing it holds is still in use when the daemon closes. It is
// idempotent.
func (g *resourceGovernor) stop() {
	g.mu.Lock()
	cancel := g.cancel
	g.cancel = nil
	g.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	g.walking.Wait()
}

// What bounds the shared toolchain caches the daemon prepared. A cache of a
// project nobody touched for a fortnight is given back, and the whole cache root
// never grows past its budget.
const (
	toolCacheMaxAge   = 14 * 24 * time.Hour
	toolCacheMaxBytes = 8 << 30
)

// walk is one pass over what this daemon holds: the upstream MCP connections
// nobody used, the agent processes that rest, the working copies of subagents
// that are done and the shared toolchain caches nobody uses any more.
func (g *resourceGovernor) walk(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	if g.memoryLow() && g.d.agents != nil {
		if evicted := g.d.agents.EvictIdleLRU(g.evictPerTickValue()); evicted > 0 {
			g.logger().Info("resting agents were let go while memory is low", "agents", evicted)
		}
	}
	if g.storage != nil {
		for _, result := range g.storage.Tick(ctx) {
			if result.Err != nil {
				g.logger().Warn("a storage governor job failed", "job", result.Name, daemonlog.ErrorKey, result.Err)
			}
		}
		return
	}
	if pool := g.pool(); pool != nil {
		if slept := pool.EvictIdle(); slept > 0 {
			g.logger().Info("idle upstream MCP connections went to sleep", "servers", slept)
		}
	}
	g.reapWorktrees(ctx)
	g.pruneToolCaches()
}

// pruneToolCaches gives back the shared toolchain caches of project directories
// that went unused and the oldest ones while the cache root is over its budget,
// so a daemon that ran for weeks does not keep every toolchain it ever prepared.
func (g *resourceGovernor) pruneToolCaches() {
	root := g.toolCacheDir()
	if strings.TrimSpace(root) == "" {
		return
	}
	if err := toolcacheenv.Prune(root, g.clock(), toolCacheMaxAge, toolCacheMaxBytes); err != nil {
		g.logger().Warn("shared toolchain caches were only partly reclaimed", "error", err)
	}
}

// reapWorktrees gives back the working copies of subagent sessions that are done
// with: a copy of a child conversation (ParentID is set) that the clean worktree
// time to live of the budget has passed by, that no other conversation works in
// and that a terminal of this computer does not sit in.
//
// A copy that holds anything is kept: a change no commit holds, a file git does
// not follow, an ignored file such as a .env, or a commit no remote branch has.
// The branch of a copy that is given back is only dropped while it still points
// at the commit that was judged safe.
//
// The record of the session keeps naming its copy. A copy that is gone is a state
// this daemon already knows: the agent of that session then refuses to start
// instead of falling back to the folder of the user, which is the one thing a
// conversation that was opened for a copy of its own must never do.
func (g *resourceGovernor) reapWorktrees(ctx context.Context) int {
	d := g.d
	if d == nil || d.sessions == nil {
		return 0
	}
	reaped := 0
	for _, candidate := range d.worktreeCleanupCandidates(ctx) {
		if ctx.Err() != nil {
			break
		}
		verdict := g.worktreeVerdict(candidate)
		if !verdict.Reclaim {
			continue
		}
		removed, err := sessionworktree.Remove(ctx, d.worktreeGit, copyOf(candidate.stored), sessionworktree.BranchRemoval{
			Name: candidate.stored.Branch,
			At:   candidate.verdict.BranchCommit,
		})
		if err != nil {
			g.logger().Error("a clean working copy of a subagent was not taken back", "session", candidate.record.Session.ID, daemonlog.ErrorKey, err)
			continue
		}
		g.reaped.Add(1)
		reaped++
		g.logger().Info("a clean working copy of a subagent was taken back",
			"session", candidate.record.Session.ID, "branch", removed.Branch, "folder", candidate.stored.Path,
			"condition", verdict.Condition)
	}
	return reaped
}

// worktreeCleanupCandidate is one working copy of a subagent session together
// with everything the unified cleanup policy of the storage governor decides on:
// whether the session is busy, whether a terminal sits in the copy, whether the
// copy holds work no commit stored, and how long it stayed unused.
type worktreeCleanupCandidate struct {
	record    sessionRecord
	stored    *client.SessionWorktree
	verdict   sessionworktree.Verdict
	busy      bool
	terminals bool
	updatedAt time.Time
}

// worktreeCleanupCandidates lists the copies of subagent sessions a cleanup may
// take back. The safety checks live here, the cleanup conditions (afterDays,
// onMerge, onDelete, unchanged, idle, sleep safe list) decide in
// resourceGovernor.worktreeVerdict through the one storage governor.
func (d *Daemon) worktreeCleanupCandidates(ctx context.Context) []worktreeCleanupCandidate {
	if d == nil || d.sessions == nil {
		return nil
	}
	busy := map[string]bool{}
	if d.agents != nil {
		busy = d.agents.Busy()
	}
	var out []worktreeCleanupCandidate
	for _, child := range d.sessions.HandedOut() {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		if child.ParentID == "" {
			continue
		}
		record, ok := d.sessions.Find(child.ID)
		if !ok || record.Session.ParentID == "" {
			continue
		}
		owner, stored := record.workingCopy()
		// Only the copy a session owns itself: a shared one belongs to another
		// conversation, which would be left without it.
		if stored == nil || owner != record.Session.ID {
			continue
		}
		if err := d.checkSessionWorktreePath(record.Session.ID, stored); err != nil {
			continue
		}
		verdict, err := d.assessCopy(ctx, record.Session.ID, stored)
		if err != nil || verdict.Gone {
			continue
		}
		out = append(out, worktreeCleanupCandidate{
			record:    record,
			stored:    stored,
			verdict:   verdict,
			busy:      busy[child.ID],
			terminals: d.sessionHasTerminals(child.ID),
			updatedAt: record.Session.UpdatedAt,
		})
	}
	return out
}

// worktreeVerdict runs the one worktree cleanup policy of the storage governor
// over one eligible copy. The policy enforces the four conditions (afterDays,
// onMerge, onDelete, unchanged), the idle check and the Orca style sleep safe
// list, so worktree cleanup follows exactly the same schedule as the rest of
// the data directory.
func (g *resourceGovernor) worktreeVerdict(candidate worktreeCleanupCandidate) storagegov.WorktreeVerdict {
	ttl := time.Duration(g.policy().CleanWorktreeTTLSeconds) * time.Second
	policy := storagegov.WorktreePolicy{
		After:       ttl,
		OnMerge:     true,
		OnDelete:    true,
		Unchanged:   true,
		IdleSeconds: int(ttl.Seconds()),
		SleepSafe:   worktreeSleepSafePaths(g.d.cfg.DataDir),
		Protection:  g.storageProtection(),
	}
	return policy.Evaluate(g.clock(), storagegov.WorktreeCandidate{
		Path:          candidate.stored.Path,
		Branch:        candidate.stored.Branch,
		WorkID:        candidate.record.Session.ID,
		Unchanged:     candidate.verdict.Removable && !candidate.verdict.Ignored,
		Dirty:         !candidate.verdict.Removable || candidate.verdict.Ignored,
		ActiveSession: candidate.busy,
		HasTerminals:  candidate.terminals,
		LastUsed:      candidate.updatedAt,
	})
}

// worktreeSleepSafePaths is the sleep safe list of the worktree cleanup: the
// private folders of the home directory of this machine and the secret stores
// of the data directory, so a reclamation never walks into a path the operator
// keeps out of reach.
func worktreeSleepSafePaths(dataDir string) []string {
	return storagegov.DefaultSleepSafePaths(governorHomeDir(), dataDir)
}

// governorHomeDir is the home directory the sleep safe list is built from. A
// machine whose home can not be read falls back to an empty one, which leaves
// the data directory entries as the only protected paths.
func governorHomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// storageProtection is the live protection set of the storage governor: the
// entries another subsystem protected through Governor.Protect, so worktree
// cleanup sees the same protections the rest of the storage schedule does.
func (g *resourceGovernor) storageProtection() protocol.StorageProtection {
	if g.storage == nil {
		return protocol.StorageProtection{}
	}
	return g.storage.Protection()
}

// memoryLow reports whether the free memory of this machine sits below the ratio
// the budget defers heavy work under. A machine whose memory can not be read is
// never low: heavy work is not deferred on a guess.
func (g *resourceGovernor) memoryLow() bool {
	total := g.totalMemoryBytes()
	if total == 0 {
		return false
	}
	free := g.freeMemoryBytes()
	if free > total {
		return false
	}
	return float64(free)/float64(total) < g.policy().MinFreeMemoryRatio
}

// memoryProbes are the two readers of the memory of this machine, read under the
// lock of the governor so a test can hand it its own reading while it walks.
func (g *resourceGovernor) memoryProbes() (free, total func() (uint64, error)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.freeMemory, g.totalMemory
}

// freeMemoryBytes reads the free memory of this machine, zero when it can not be
// read.
func (g *resourceGovernor) freeMemoryBytes() uint64 {
	probe, _ := g.memoryProbes()
	if probe == nil {
		return 0
	}
	free, err := probe()
	if err != nil {
		return 0
	}
	return free
}

// totalMemoryBytes reads how much memory this machine has, zero when it can not
// be read. The answer is kept for the lifetime of the governor, so a machine
// answers this once per boot.
func (g *resourceGovernor) totalMemoryBytes() uint64 {
	if total := g.total.Load(); total > 0 {
		return total
	}
	_, probe := g.memoryProbes()
	if probe == nil {
		return 0
	}
	total, err := probe()
	if err != nil || total == 0 {
		return 0
	}
	g.total.Store(total)
	return total
}

// logger is the log of the daemon, a logger that writes nothing for a governor
// built without one.
func (g *resourceGovernor) logger() *slog.Logger {
	if g.d == nil || g.d.logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return g.d.logger
}

// status reports what this daemon observes of the machine right now: the agents
// and WorkBee sessions it runs, the pooled MCP servers it holds, the heavy-exec
// gate it gates builds with, the memory it has left and the working copies it
// has taken back.
func (g *resourceGovernor) status() client.ResourceStatus {
	policy := g.policy()
	out := client.ResourceStatus{
		Policy:                  policy,
		FreeMemoryBytes:         g.freeMemoryBytes(),
		MemoryLowWatermark:      g.memoryLow(),
		ReapedWorktrees:         g.reaped.Load(),
		EmbeddedWorkBeeEnabled:  policy.InProcessWorkBeeEnabled(),
		EmbeddedWorkBeeSessions: g.d.embeddedWorkBeeSessions(),
		VirtualMCPHTTPAddr:      g.d.virtualMCPHTTPAddr(),
	}
	if g.d.agents != nil {
		out.LiveAgentProcesses = g.d.agents.LiveProcessCount()
	}
	if pool := g.pool(); pool != nil {
		for _, server := range pool.Snapshot() {
			out.PooledMCPServers++
			if server.Healthy {
				out.HealthyMCPServers++
			}
		}
	}
	if gate := g.d.execGate; gate != nil {
		snapshot := gate.Snapshot()
		out.ExecGateCapacity, out.ExecGateInUse, out.ExecGateQueued =
			snapshot.Capacity, snapshot.InUse, snapshot.Queued
	}
	return out
}

// handleResourceBudgetGet answers resource.budget.get with the budget this boot
// enforces and the bounds every field of it is held to.
func (d *Daemon) handleResourceBudgetGet(_ context.Context, _ json.RawMessage) (any, error) {
	return client.ResourceBudgetView{
		Policy:  d.resourceBudget(),
		Limits:  client.DefaultResourceBudgetLimits(),
		Version: d.resourceBudgetVersion(),
	}.Normalized(), nil
}

// resourceBudgetVersion is the version of the stored budget, which counts the
// writes this data directory accepted. A caller reads it with the budget and
// sends it back with its change, so a concurrent change is refused instead of
// silently overwritten.
func (d *Daemon) resourceBudgetVersion() int64 {
	if d.settings == nil {
		return 0
	}
	return d.settings.resourceBudgetVersion()
}

// handleResourceBudgetSet answers resource.budget.set: it refuses a budget the
// protocol does not accept, stores the accepted one in settings.json, hands it to
// the pieces that enforce it and tells every shell it changed.
//
// The answer is the budget as the daemon stores it, so a caller reads back what
// a reboot would apply.
func (d *Daemon) handleResourceBudgetSet(_ context.Context, params json.RawMessage) (any, error) {
	var request resourceBudgetSetRequest
	if err := decodeParams(params, &request); err != nil {
		return nil, err
	}
	budget := request.ResourceBudgetPolicy
	if err := budget.Validate(); err != nil {
		return nil, invalidParams("%v", err)
	}
	if d.settings == nil {
		return nil, refused(errors.New("this daemon has no settings to store the resource budget in"))
	}
	expected := int64(-1)
	if request.ExpectedVersion != nil {
		expected = *request.ExpectedVersion
	}
	version, err := d.settings.setResourceBudgetAt(budget, expected)
	if err != nil {
		if errors.Is(err, errResourceBudgetConflict) {
			return nil, refused(errors.New("the resource budget changed since it was read; read it again and repeat the change"))
		}
		return nil, invalidParams("%v", err)
	}
	applied := d.settings.resourceBudget()
	if d.governor != nil {
		d.governor.setPolicy(applied)
	}
	view := client.ResourceBudgetView{
		Policy:  applied,
		Limits:  client.DefaultResourceBudgetLimits(),
		Version: version,
	}.Normalized()
	d.publish(client.EventResourceBudgetChanged, view)
	return view, nil
}

// resourceBudgetSetRequest is the parameter of resource.budget.set: the budget
// itself, plus the version a caller read when it wants its write to fail instead
// of overwriting a change it never saw. A caller that leaves the version out
// replaces the budget as it stands, which is what an older client does.
type resourceBudgetSetRequest struct {
	protocol.ResourceBudgetPolicy
	ExpectedVersion *int64 `json:"expectedVersion,omitempty"`
}

// handleResourceStatus answers resource.status with what this daemon observes of
// the machine right now.
func (d *Daemon) handleResourceStatus(_ context.Context, _ json.RawMessage) (any, error) {
	if d.governor == nil {
		return client.ResourceStatus{Policy: d.resourceBudget()}, nil
	}
	return d.governor.status(), nil
}

// resourceBudget is the budget this daemon enforces right now: the one the
// governor holds, or the one the data directory stores for a daemon that has no
// governor.
func (d *Daemon) resourceBudget() protocol.ResourceBudgetPolicy {
	if d.governor != nil {
		return d.governor.policy()
	}
	if d.settings != nil {
		return d.settings.resourceBudget()
	}
	return protocol.DefaultResourceBudgetPolicy()
}

// wireResourceGovernor wires what needs the runtime that just opened: the
// hivework_verify_run tool that runs under the heavy execution gate of this
// machine, the loopback HTTP virtual MCP the budget asks for, the WorkBee bridge
// that runs inside this process, and the walk of the governor that keeps the
// machine inside its budget.
func (d *Daemon) wireResourceGovernor(rt *runtime.Runtime) error {
	// hivework_verify_run starts a build or a test command on this machine, so it
	// takes a slot of the one gate every heavy command of every agent shares: a
	// swarm of verifications queues instead of thrashing the same cores.
	if d.firewall != nil {
		if err := capbroker.RegisterVerifyTool(d.firewall, rt.Engine(), d.execGate); err != nil {
			return fmt.Errorf("honeycombd: register the verification tool: %w", err)
		}
		if err := capbroker.RegisterCheckpointTool(d.firewall, d); err != nil {
			return fmt.Errorf("honeycombd: register the checkpoint tool: %w", err)
		}
	}
	budget := d.resourceBudget()
	if budget.PreferHTTPVirtualMCPEnabled() {
		if err := d.startVirtualMCPHTTP(); err != nil {
			return err
		}
	}
	if d.workBeeRunsInProcess() {
		if err := d.startEmbeddedWorkBee(rt); err != nil {
			return err
		}
	}
	if governor := d.governor; governor != nil {
		governor.apply(budget)
		governor.start(context.Background())
	}
	return nil
}

// startVirtualMCPHTTP serves the virtual MCP of this daemon on a loopback HTTP
// listener. The kernel picks the port, so two daemons of one machine never
// collide, and the listener takes loopback connections only.
func (d *Daemon) startVirtualMCPHTTP() error {
	if d.virtualMCP == nil {
		return nil
	}
	d.mu.Lock()
	running := d.mcpHTTP
	d.mu.Unlock()
	if running != nil {
		return nil
	}
	server, err := mcphttp.Start("", d.virtualMCP)
	if err != nil {
		return fmt.Errorf("honeycombd: serve the virtual MCP over HTTP: %w", err)
	}
	d.mu.Lock()
	if d.mcpHTTP != nil {
		d.mu.Unlock()
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = server.Close(closeCtx)
		cancel()
		return nil
	}
	d.mcpHTTP = server
	d.mu.Unlock()
	d.logger.Info("the virtual MCP is served on loopback HTTP", "addr", server.Addr())
	return nil
}

// stopVirtualMCPHTTP closes the loopback HTTP server of this boot and waits for
// the requests it is in the middle of. It is idempotent.
func (d *Daemon) stopVirtualMCPHTTP(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	d.mu.Lock()
	server := d.mcpHTTP
	d.mcpHTTP = nil
	d.mu.Unlock()
	if server == nil {
		return nil
	}
	return server.Close(ctx)
}

// virtualMCPHTTPAddr is the address the shared HTTP virtual MCP server listens
// on, empty while it does not serve.
func (d *Daemon) virtualMCPHTTPAddr() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.mcpHTTP == nil {
		return ""
	}
	return d.mcpHTTP.Addr()
}

// virtualMCPEndpoint is the URL an agent opens for one session token, empty while
// the loopback HTTP server does not serve.
func (d *Daemon) virtualMCPEndpoint(token string) string {
	if strings.TrimSpace(token) == "" {
		return ""
	}
	d.mu.Lock()
	server := d.mcpHTTP
	d.mu.Unlock()
	if server == nil {
		return ""
	}
	return server.EndpointURL(token)
}

// startEmbeddedWorkBee opens the WorkBee bridge that runs inside this process. It
// shares the swarm broker of the runtime, so a WorkBee worker of this machine
// costs no child process and reaches the same broker the rest of this boot uses.
func (d *Daemon) startEmbeddedWorkBee(rt *runtime.Runtime) error {
	if rt == nil || rt.Broker() == nil {
		return nil
	}
	d.mu.Lock()
	running := d.embeddedWorkBee
	d.mu.Unlock()
	if running != nil {
		return nil
	}
	bridge, err := embeddedbee.New(embeddedbee.Config{
		Broker:  rt.Broker(),
		DataDir: filepath.Join(d.cfg.DataDir, workBeeDirName),
	})
	if err != nil {
		return fmt.Errorf("honeycombd: open the embedded WorkBee bridge: %w", err)
	}
	d.mu.Lock()
	d.embeddedWorkBee = bridge
	d.mu.Unlock()
	d.logger.Info("WorkBee runs inside this process")
	return nil
}

// closeEmbeddedWorkBee closes the WorkBee bridge of this boot after every stream
// it served stopped. It is idempotent and reports nothing for a boot that never
// opened one.
func (d *Daemon) closeEmbeddedWorkBee(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	d.mu.Lock()
	bridge := d.embeddedWorkBee
	d.embeddedWorkBee = nil
	d.mu.Unlock()
	if bridge == nil {
		return nil
	}
	return bridge.Close(ctx)
}

// workBeeRunsInProcess reports whether WorkBee of this boot runs inside this
// process: the budget asks for it and no executable of WorkBee is installed.
//
// An installed WorkBee is what an operator put on the machine, so it is what
// runs; the bridge inside this process is what a machine without one gets, and it
// is why a session there needs no WorkBee executable at all.
func (d *Daemon) workBeeRunsInProcess() bool {
	if !d.resourceBudget().InProcessWorkBeeEnabled() {
		return false
	}
	state, err := d.acpState()
	if err != nil {
		return false
	}
	caps, err := state.matrix.Lookup(workBeeAgentID)
	if err != nil {
		return false
	}
	_, err = d.installedAgent(workBeeAgentID, caps)
	return err != nil
}

// embeddedWorkBeeStarter opens a WorkBee conversation for the ACP client of a
// session. While WorkBee of this machine runs inside this process, the stream is
// the bridge of this boot and costs no child process at all; a WorkBee executable
// that was installed after this daemon booted - or that the budget asks for - is
// started as the child process it is.
func (d *Daemon) embeddedWorkBeeStarter(ctx context.Context, caps acp.ProviderCapabilities, profile acp.AgentProfile) (io.ReadWriteCloser, error) {
	if !d.workBeeRunsInProcess() {
		return d.workBeeProcessStream(ctx, caps, profile)
	}
	bridge := d.embeddedWorkBeeBridge()
	if bridge == nil {
		return nil, errors.New("honeycombd: WorkBee does not run inside this process")
	}
	return bridge.OpenStream(ctx, embeddedbee.StreamParams{
		WorkingDir: profile.WorkingDir,
		Model:      profile.Model,
		MCPServers: profile.MCPServers,
	})
}

// workBeeStopGrace bounds how long the close of a WorkBee child process waits for
// it to end by itself before it is killed, so a run in flight is not cut off.
const workBeeStopGrace = 3 * time.Second

// workBeeProcessStream starts the WorkBee executable of this machine and hands the
// ACP client the pipes it speaks over, for a WorkBee that is an executable after
// this daemon already opened the embedded bridge.
func (d *Daemon) workBeeProcessStream(ctx context.Context, caps acp.ProviderCapabilities, profile acp.AgentProfile) (io.ReadWriteCloser, error) {
	command := strings.TrimSpace(caps.Command)
	if command == "" {
		return nil, errors.New("honeycombd: WorkBee has no executable and no bridge to run in")
	}
	cmd := exec.CommandContext(ctx, command, caps.Args...)
	cmd.Dir = profile.WorkingDir
	cmd.Env = workBeeProcessEnvironment(d.agentProcessEnv(profile), profile.Env)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("honeycombd: opening the stdin of %s: %w", command, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("honeycombd: opening the stdout of %s: %w", command, err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("honeycombd: starting WorkBee %s: %w", command, err)
	}
	return &workBeeProcess{cmd: cmd, stdin: stdin, stdout: stdout}, nil
}

// workBeeProcessEnvironment is the environment of that process: the one of this
// daemon, the overrides of the launch, and the adjustments every agent of this
// daemon gets. Entries are sorted by key so the result is deterministic.
func workBeeProcessEnvironment(adjusted acp.ProcessEnv, launch map[string]string) []string {
	env := map[string]string{}
	for _, entry := range os.Environ() {
		if key, value, ok := strings.Cut(entry, "="); ok {
			env[key] = value
		}
	}
	drop := func(key string) {
		for name := range env {
			if sameEnvKey(name, key) {
				delete(env, name)
			}
		}
	}
	for _, key := range adjusted.Unset {
		drop(key)
	}
	for key, value := range launch {
		drop(key)
		env[key] = value
	}
	for key, value := range adjusted.Set {
		drop(key)
		env[key] = value
	}
	out := make([]string, 0, len(env))
	for key, value := range env {
		out = append(out, key+"="+value)
	}
	sort.Strings(out)
	return out
}

// workBeeProcess is the stream of a WorkBee child process: the pipes the ACP client
// speaks over, and the process they belong to.
type workBeeProcess struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	once   sync.Once
}

func (p *workBeeProcess) Read(chunk []byte) (int, error)  { return p.stdout.Read(chunk) }
func (p *workBeeProcess) Write(chunk []byte) (int, error) { return p.stdin.Write(chunk) }

// Close ends the conversation: the work is asked to end, a process that keeps
// running is killed, and the process is waited for, so no child outlives the
// session that opened it.
func (p *workBeeProcess) Close() error {
	p.once.Do(func() {
		_ = p.stdin.Close()
		waited := make(chan struct{})
		go func() {
			_ = p.cmd.Wait()
			close(waited)
		}()
		select {
		case <-waited:
		case <-time.After(workBeeStopGrace):
			if p.cmd.Process != nil {
				_ = p.cmd.Process.Kill()
			}
			<-waited
		}
		_ = p.stdout.Close()
	})
	return nil
}

// embeddedWorkBeeBridge is the WorkBee bridge of this boot, nil while WorkBee runs
// outside this process.
func (d *Daemon) embeddedWorkBeeBridge() *embeddedbee.Bridge {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.embeddedWorkBee
}

// embeddedWorkBeeSessions is how many WorkBee conversations run inside this
// process right now.
func (d *Daemon) embeddedWorkBeeSessions() int {
	if bridge := d.embeddedWorkBeeBridge(); bridge != nil {
		return bridge.ActiveSessions()
	}
	return 0
}

// markReadOnlySession remembers that the agent of a session may change nothing.
// A swarm task that only reads is handed out that way: its agent works in the
// folder of the project without a working copy of its own and still can not
// write a file.
func (d *Daemon) markReadOnlySession(sessionID string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	d.readOnlySessions.Store(sessionID, struct{}{})
}

// sessionIsReadOnly reports whether a session was marked as read-only.
func (d *Daemon) sessionIsReadOnly(sessionID string) bool {
	if strings.TrimSpace(sessionID) == "" {
		return false
	}
	_, readOnly := d.readOnlySessions.Load(sessionID)
	return readOnly
}

// toolCacheOverlay points a launch at the shared toolchain cache of this computer
// and bounds how many compiler jobs one agent may start, so a swarm downloads and
// compiles a dependency once instead of once per agent.
//
// The shared cache is for the working copies a swarm hands out: an agent that
// works in the project folder of the user keeps the toolchain the user set up,
// while a copy has no build cache of its own and would download and compile
// everything again. A launch whose folder belongs to no repository is left alone
// too. Nothing here touches the home directory of the user.
func (d *Daemon) toolCacheOverlay(launch *agentsession.Launch, stored agentsession.Session) {
	if launch == nil || d.governor == nil || d.sessions == nil {
		return
	}
	record, known := d.sessions.Find(stored.ID)
	if !known {
		return
	}
	if _, copied := record.workingCopy(); copied == nil {
		return
	}
	policy := d.resourceBudget()
	overlay, err := toolcacheenv.Prepare(toolcacheenv.Config{
		CacheRoot:        d.governor.toolCacheDir(),
		ProjectRoot:      stored.ProjectRoot,
		WorkingDir:       launch.WorkingDir,
		MaxJobs:          policy.ToolchainJobsPerAgent,
		ShareBuildCaches: policy.ShareToolchainCacheEnabled(),
	})
	if err != nil {
		// A folder without a repository has no dependency cache to share, which is
		// no reason to refuse the launch of the conversation.
		return
	}
	launch.Env = toolcacheenv.Apply(launch.Env, overlay)
}

// idleTimeoutFor is how long the agent process of a session may rest before it is
// let go: the conversation the user opened keeps its process longest, a subagent
// less, and a task a swarm handed out that was only ever asked one thing the
// shortest of the three.
func (d *Daemon) idleTimeoutFor(stored agentsession.Session) time.Duration {
	policy := d.resourceBudget()
	seconds := policy.LeadIdleSeconds
	record, known := d.sessions.Find(stored.ID)
	if known && record.Session.ParentID != "" {
		seconds = policy.SubagentIdleSeconds
		// A single-turn dispatched task has at most one prompt and one reply (<= 2
		// messages); once a follow-up prompt arrives (>= 3 messages) it earns the
		// longer SubagentIdleSeconds tier.
		if record.Session.MessageCount <= 2 {
			seconds = policy.EphemeralIdleSeconds
		}
	}
	return time.Duration(seconds) * time.Second
}

// syncVirtualMCPHTTP starts or stops the loopback HTTP server of the virtual MCP
// as the budget asks: one shared endpoint in front of the upstream MCP servers
// while the budget prefers HTTP, and no listener at all while it does not.
func (g *resourceGovernor) syncVirtualMCPHTTP() {
	want := g.policy().PreferHTTPVirtualMCPEnabled() && g.d.virtualMCP != nil
	switch running := g.d.virtualMCPHTTPAddr(); {
	case want && running == "":
		if err := g.d.startVirtualMCPHTTP(); err != nil {
			g.logger().Error("the loopback virtual MCP did not start", daemonlog.ErrorKey, err)
		}
	case !want && running != "":
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := g.d.stopVirtualMCPHTTP(stopCtx)
		cancel()
		if err != nil {
			g.logger().Error("the loopback virtual MCP did not stop", daemonlog.ErrorKey, err)
		}
	}
}

// totalMemoryBytes reads how much memory this machine has.
func totalMemoryBytes() (uint64, error) {
	switch goruntime.GOOS {
	case "linux":
		return linuxTotalMemoryBytes()
	case "darwin":
		return darwinTotalMemoryBytes()
	}
	return 0, errTotalMemoryUnknown
}

// linuxTotalMemoryBytes reads MemTotal of /proc/meminfo, which every Linux kernel
// names in kibibytes.
func linuxTotalMemoryBytes() (uint64, error) {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, fmt.Errorf("read the memory of this machine: %w", err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "MemTotal:")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return 0, errors.New("the memory of this machine is not named in /proc/meminfo")
		}
		kib, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("read the memory of this machine: %w", err)
		}
		return kib * 1024, nil
	}
	return 0, errors.New("/proc/meminfo names no MemTotal")
}

// darwinTotalMemoryBytes asks sysctl how much memory this machine has. The binary
// is named by its full path, so a folder of the user never decides what runs.
func darwinTotalMemoryBytes() (uint64, error) {
	out, err := exec.Command("/usr/sbin/sysctl", "-n", "hw.memsize").Output()
	if err != nil {
		return 0, fmt.Errorf("read the memory of this machine: %w", err)
	}
	total, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("read the memory of this machine: %w", err)
	}
	return total, nil
}
