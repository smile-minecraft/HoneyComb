package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/sessionworktree"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/storagegov"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/toolcacheenv"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The one storage governor of this daemon keeps every reclaimable part of the
// data directory on one schedule: the working copies of subagent sessions, the
// shared toolchain caches, the capability broker spill files, the daemon log
// and the idle backup connectors. No part of it runs a timer of its own: the
// walk of the resource governor ticks the storage governor, so there is exactly
// one scheduler for the data directory of a boot.
const (
	// logRotateMaxBytes is the size a daemon log may reach before it is rotated.
	logRotateMaxBytes = 8 << 20
	// logRotateKeep is how many rotated generations a log keeps.
	logRotateKeep = 3
	// logMaxAge is how long a rotated log generation is kept.
	logMaxAge = 30 * 24 * time.Hour
	// capSpillMaxAge is how long a spill file of a shortened tool result lives.
	capSpillMaxAge = 48 * time.Hour
	// capSpillMaxBytes caps the whole cap-spill folder.
	capSpillMaxBytes = 1 << 30
	// connectorBackupMaxAge is how long an idle connector backup stays.
	connectorBackupMaxAge = 14 * 24 * time.Hour
)

// newDaemonStorageGovernor builds the one storage governor of d and registers
// every part it schedules.
func newDaemonStorageGovernor(d *Daemon) *storagegov.Governor {
	if d == nil {
		return nil
	}
	now := d.now
	if now == nil {
		now = time.Now
	}
	dataDir := d.cfg.DataDir
	g := storagegov.New(storagegov.Config{
		DataDir: dataDir,
		Now:     now,
	})
	g.Register(&storagegov.DirSweeper{
		StorageClass: protocol.StorageClassTemp,
		Root:         filepath.Join(dataDir, tmpDirName, capSpillDirName),
		Now:          now,
		MaxAge:       capSpillMaxAge,
		MaxBytes:     capSpillMaxBytes,
	})
	g.Register(&storagegov.DirSweeper{
		StorageClass: protocol.StorageClassLogs,
		Root:         filepath.Join(dataDir, logsDirName),
		Now:          now,
		MaxAge:       logMaxAge,
		MaxBytes:     logRotateMaxBytes * (logRotateKeep + 1),
	})
	g.Register(&storagegov.DirSweeper{
		StorageClass: protocol.StorageClassCache,
		Root:         filepath.Join(dataDir, toolCacheDirName),
		Now:          now,
		MaxAge:       toolCacheMaxAge,
		MaxBytes:     toolCacheMaxBytes,
		Directories:  true,
	})
	g.Register(&daemonWorktreeSweeper{d: d, root: filepath.Join(dataDir, worktreesDirName, sessionsWorktreeDirName), now: now})

	g.AddJob(storagegov.Job{Name: "worktrees", Run: func(ctx context.Context) (int64, error) {
		if d.governor == nil {
			return 0, nil
		}
		return int64(d.governor.reapWorktrees(ctx)), nil
	}})
	g.AddJob(storagegov.Job{Name: "toolcache", Run: func(ctx context.Context) (int64, error) {
		return d.pruneToolCachesOnce(ctx)
	}})
	g.AddJob(storagegov.Job{Name: "cap-spill", Run: func(ctx context.Context) (int64, error) {
		return storagegov.PruneFiles(filepath.Join(dataDir, tmpDirName, capSpillDirName), now().UTC(), capSpillMaxAge, capSpillMaxBytes)
	}})
	g.AddJob(storagegov.Job{Name: "logs", Run: func(ctx context.Context) (int64, error) {
		rotated, err := storagegov.RotateLogFile(filepath.Join(dataDir, logsDirName, logFileName), logRotateMaxBytes, logRotateKeep)
		if err != nil {
			return 0, err
		}
		pruned, pruneErr := storagegov.PruneFiles(filepath.Join(dataDir, logsDirName), now().UTC(), logMaxAge, logRotateMaxBytes*(logRotateKeep+1))
		if rotated && pruneErr == nil {
			return pruned + 1, pruneErr
		}
		return pruned, pruneErr
	}})
	g.AddJob(storagegov.Job{Name: "connectors", Run: func(ctx context.Context) (int64, error) {
		return d.pruneIdleConnectors(ctx)
	}})
	return g
}

// pruneToolCachesOnce prunes the shared toolchain caches and reports the bytes
// the prune gave back.
func (d *Daemon) pruneToolCachesOnce(ctx context.Context) (int64, error) {
	root := filepath.Join(d.cfg.DataDir, toolCacheDirName)
	before, _, err := (&storagegov.DirSweeper{StorageClass: protocol.StorageClassCache, Root: root}).Usage(ctx)
	if err != nil {
		return 0, err
	}
	now := d.now
	if now == nil {
		now = time.Now
	}
	if err := toolcacheenv.Prune(root, now(), toolCacheMaxAge, toolCacheMaxBytes); err != nil {
		return 0, err
	}
	after, _, err := (&storagegov.DirSweeper{StorageClass: protocol.StorageClassCache, Root: root}).Usage(ctx)
	if err != nil || after >= before {
		return 0, nil
	}
	return before - after, nil
}

// pruneIdleConnectors lets the idle upstream MCP connectors sleep and gives back
// the stale connector backups of installations nothing uses any more.
func (d *Daemon) pruneIdleConnectors(_ context.Context) (int64, error) {
	var freed int64
	if d.firewall != nil {
		if pool := d.firewall.Pool(); pool != nil {
			if slept := pool.EvictIdle(); slept > 0 {
				d.logger.Info("idle upstream MCP connections went to sleep", "servers", slept)
				freed += int64(slept)
			}
		}
	}
	now := d.now
	if now == nil {
		now = time.Now
	}
	active := map[string]bool{"node_modules": true}
	pruned, err := storagegov.PruneStaleDirs(filepath.Join(d.cfg.DataDir, connectorsDirName), active, now().UTC(), connectorBackupMaxAge)
	if err != nil {
		return freed, err
	}
	return freed + pruned, nil
}

// daemonWorktreeSweeper offers the working copies of subagent sessions that meet
// the cleanup conditions of the worktree policy. It never looks at the main
// checkout of a project and never changes git config, so core.hooksPath no-hooks
// (#27) stays exactly where it was set.
type daemonWorktreeSweeper struct {
	d    *Daemon
	root string
	now  func() time.Time
}

func (s *daemonWorktreeSweeper) Class() protocol.StorageClass {
	return protocol.StorageClassWorktree
}

func (s *daemonWorktreeSweeper) Usage(ctx context.Context) (int64, int64, error) {
	return (&storagegov.DirSweeper{StorageClass: protocol.StorageClassWorktree, Root: s.root}).Usage(ctx)
}

func (s *daemonWorktreeSweeper) Candidates(ctx context.Context) ([]protocol.StorageGCCandidate, error) {
	if s.d == nil {
		return nil, nil
	}
	candidates := s.d.worktreeCleanupCandidates(ctx)
	out := make([]protocol.StorageGCCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		size, _, err := (&storagegov.DirSweeper{StorageClass: protocol.StorageClassWorktree, Root: candidate.stored.Path}).Usage(ctx)
		if err != nil {
			size = 0
		}
		stamp := candidate.updatedAt
		out = append(out, protocol.StorageGCCandidate{
			Path:       candidate.stored.Path,
			Class:      protocol.StorageClassWorktree,
			Bytes:      size,
			LastUsedAt: &stamp,
		})
	}
	return out, nil
}

func (s *daemonWorktreeSweeper) Remove(ctx context.Context, candidate protocol.StorageGCCandidate) (int64, error) {
	if s.d == nil {
		return 0, nil
	}
	for _, eligible := range s.d.worktreeCleanupCandidates(ctx) {
		if eligible.stored.Path != candidate.Path {
			continue
		}
		size, _, err := (&storagegov.DirSweeper{StorageClass: protocol.StorageClassWorktree, Root: candidate.Path}).Usage(ctx)
		if err != nil {
			size = candidate.Bytes
		}
		if _, err := sessionworktree.Remove(ctx, s.d.worktreeGit, copyOf(eligible.stored), sessionworktree.BranchRemoval{
			Name: eligible.stored.Branch,
			At:   eligible.verdict.BranchCommit,
		}); err != nil {
			return 0, err
		}
		if s.d.governor != nil {
			s.d.governor.reaped.Add(1)
		}
		return size, nil
	}
	return 0, nil
}

// handleStorageStatus answers storage.status with what the storage governor
// holds right now: usage, quotas, protection and the last collection.
func (d *Daemon) handleStorageStatus(_ context.Context, _ json.RawMessage) (any, error) {
	governor := d.storageGovernor()
	if governor == nil {
		return nil, refused(errors.New("this daemon has no storage governor"))
	}
	status, err := governor.Status(context.Background())
	if err != nil {
		return nil, internalError(err)
	}
	return status, nil
}

// handleStorageGC answers storage.gc. A request from anything but a local
// surface is refused: a paired device reads the storage status and never
// deletes anything.
func (d *Daemon) handleStorageGC(ctx context.Context, params json.RawMessage) (any, error) {
	var request protocol.StorageGCRequest
	if err := decodeParams(params, &request); err != nil {
		return nil, err
	}
	if err := request.Validate(); err != nil {
		return nil, invalidParams("%v", err)
	}
	if !request.Origin.Kind.Local() {
		return nil, refused(errors.New("a paired device never collects storage on this computer"))
	}
	governor := d.storageGovernor()
	if governor == nil {
		return nil, refused(errors.New("this daemon has no storage governor"))
	}
	result, err := governor.GC(ctx, request)
	if err != nil {
		return nil, internalError(err)
	}
	d.logger.Info("storage collection finished",
		"dryRun", result.DryRun, "reclaimedBytes", result.ReclaimedBytes,
		"candidates", len(result.Candidates), "skipped", len(result.Skipped))
	return result, nil
}

// storageGovernor is the one storage governor of this daemon, nil for a daemon
// without a resource governor.
func (d *Daemon) storageGovernor() *storagegov.Governor {
	if d == nil || d.governor == nil {
		return nil
	}
	return d.governor.storage
}

// registerStorageGovernorMethods installs storage.status and storage.gc on the
// trusted local socket, and the read-only half on the listener of paired
// devices. It is called from registerMergeTrainMethods because the method table
// of this daemon is assembled there for the control plane surfaces.
func (d *Daemon) registerStorageGovernorMethods() error {
	local := map[string]gateway.RPCHandlerFunc{
		client.MethodStorageStatus: d.handleStorageStatus,
		client.MethodStorageGC:     d.handleStorageGC,
	}
	for name, handler := range local {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	if err := d.remote.RegisterMethod(client.MethodStorageStatus, d.handleStorageStatus); err != nil {
		return fmt.Errorf("honeycombd: %w", err)
	}
	return nil
}
