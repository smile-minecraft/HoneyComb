package storagegov

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

var (
	ErrNoGovernor = errors.New("storagegov: governor is nil")
	ErrProtected  = errors.New("storagegov: path is protected")
)

type Sweeper interface {
	Class() protocol.StorageClass
	Usage(ctx context.Context) (bytes int64, files int64, err error)
	Candidates(ctx context.Context) ([]protocol.StorageGCCandidate, error)
	Remove(ctx context.Context, candidate protocol.StorageGCCandidate) (int64, error)
}

type Job struct {
	Name string
	Run  func(ctx context.Context) (int64, error)
}

type JobResult struct {
	Name  string
	Freed int64
	Err   error
	At    time.Time
}

type Config struct {
	DataDir       string
	Now           func() time.Time
	Quotas        []protocol.StorageQuota
	FreeDiskBytes func() int64
}

func DefaultQuotas() []protocol.StorageQuota {
	return []protocol.StorageQuota{
		{Class: protocol.StorageClassWorktree, SoftLimitBytes: 20 << 30, HardLimitBytes: 40 << 30},
		{Class: protocol.StorageClassCache, SoftLimitBytes: 8 << 30, HardLimitBytes: 16 << 30},
		{Class: protocol.StorageClassLogs, SoftLimitBytes: 256 << 20, HardLimitBytes: 512 << 20},
		{Class: protocol.StorageClassArtifacts, SoftLimitBytes: 4 << 30, HardLimitBytes: 8 << 30},
		{Class: protocol.StorageClassTemp, SoftLimitBytes: 1 << 30, HardLimitBytes: 2 << 30},
	}
}

type Governor struct {
	cfg Config

	mu          sync.Mutex
	protection  protocol.StorageProtection
	sweepers    map[protocol.StorageClass]Sweeper
	order       []protocol.StorageClass
	quotas      map[protocol.StorageClass]protocol.StorageQuota
	jobs        []Job
	lastGC      *protocol.StorageGCResult
	lastTick    time.Time
	tickResults []JobResult
}

func New(cfg Config) *Governor {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	g := &Governor{
		cfg:      cfg,
		sweepers: map[protocol.StorageClass]Sweeper{},
		quotas:   map[protocol.StorageClass]protocol.StorageQuota{},
	}
	quotas := cfg.Quotas
	if len(quotas) == 0 {
		quotas = DefaultQuotas()
	}
	for _, quota := range quotas {
		if err := quota.Validate(); err != nil {
			continue
		}
		g.quotas[quota.Class] = quota
	}
	return g
}

func (g *Governor) DataDir() string {
	if g == nil {
		return ""
	}
	return g.cfg.DataDir
}

func (g *Governor) now() time.Time {
	if g == nil || g.cfg.Now == nil {
		return time.Now().UTC()
	}
	return g.cfg.Now().UTC()
}

func (g *Governor) Register(sweeper Sweeper) {
	if g == nil || sweeper == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	class := sweeper.Class()
	if _, known := g.sweepers[class]; !known {
		g.order = append(g.order, class)
		sort.Slice(g.order, func(i, j int) bool { return g.order[i] < g.order[j] })
	}
	g.sweepers[class] = sweeper
}

func (g *Governor) AddJob(job Job) {
	if g == nil || job.Run == nil || job.Name == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for i, existing := range g.jobs {
		if existing.Name == job.Name {
			g.jobs[i] = job
			return
		}
	}
	g.jobs = append(g.jobs, job)
}

func (g *Governor) Jobs() []string {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	names := make([]string, 0, len(g.jobs))
	for _, job := range g.jobs {
		names = append(names, job.Name)
	}
	return names
}

func (g *Governor) Tick(ctx context.Context) []JobResult {
	if g == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	g.mu.Lock()
	jobs := append([]Job(nil), g.jobs...)
	g.mu.Unlock()
	results := make([]JobResult, 0, len(jobs))
	for _, job := range jobs {
		if ctx.Err() != nil {
			break
		}
		freed, err := job.Run(ctx)
		results = append(results, JobResult{Name: job.Name, Freed: freed, Err: err, At: g.now()})
	}
	g.mu.Lock()
	g.lastTick = g.now()
	g.tickResults = results
	g.mu.Unlock()
	return results
}

func (g *Governor) LastTick() (time.Time, []JobResult) {
	if g == nil {
		return time.Time{}, nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.lastTick, append([]JobResult(nil), g.tickResults...)
}

func (g *Governor) Protection() protocol.StorageProtection {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return append(protocol.StorageProtection(nil), g.protection...)
}

func (g *Governor) Protect(entry protocol.StorageProtectedEntry) error {
	if g == nil {
		return ErrNoGovernor
	}
	if err := entry.Validate(); err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for i, existing := range g.protection {
		if existing.Path == entry.Path {
			g.protection[i] = entry
			return nil
		}
	}
	g.protection = append(g.protection, entry)
	return nil
}

func (g *Governor) Release(path string, kind protocol.StorageProtectionKind) error {
	if g == nil {
		return ErrNoGovernor
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	kept := g.protection[:0]
	removed := false
	for _, entry := range g.protection {
		if entry.Path == path && (kind == "" || entry.Kind == kind) {
			removed = true
			continue
		}
		kept = append(kept, entry)
	}
	g.protection = kept
	if !removed {
		return fmt.Errorf("%w: %s (%s)", ErrProtected, path, kind)
	}
	return nil
}

func (g *Governor) protects(path string) (protocol.StorageProtectionKind, bool) {
	g.mu.Lock()
	protection := append(protocol.StorageProtection(nil), g.protection...)
	g.mu.Unlock()
	return protection.Protects(path)
}

func (g *Governor) Status(ctx context.Context) (protocol.StorageStatus, error) {
	if g == nil {
		return protocol.StorageStatus{}, ErrNoGovernor
	}
	if ctx == nil {
		ctx = context.Background()
	}
	g.mu.Lock()
	order := append([]protocol.StorageClass(nil), g.order...)
	sweepers := make(map[protocol.StorageClass]Sweeper, len(g.sweepers))
	for class, sweeper := range g.sweepers {
		sweepers[class] = sweeper
	}
	quotas := make(map[protocol.StorageClass]protocol.StorageQuota, len(g.quotas))
	for class, quota := range g.quotas {
		quotas[class] = quota
	}
	protection := append(protocol.StorageProtection(nil), g.protection...)
	lastGC := g.lastGC
	g.mu.Unlock()
	now := g.now()
	snapshot := protocol.StorageUsageSnapshot{ComputedAt: now}
	pressure := protocol.StoragePressureOK
	for _, class := range order {
		sweeper := sweepers[class]
		if sweeper == nil {
			continue
		}
		bytesHeld, filesHeld, err := sweeper.Usage(ctx)
		if err != nil {
			return protocol.StorageStatus{}, fmt.Errorf("storagegov: measure %s: %w", class, err)
		}
		entry := protocol.StorageUsage{
			Class:     class,
			Bytes:     bytesHeld,
			Files:     filesHeld,
			UpdatedAt: now,
		}
		if quota, ok := quotas[class]; ok && quota.SoftLimitBytes > 0 {
			entry.LimitBytes = quota.SoftLimitBytes
			entry.Percent = percentOf(bytesHeld, quota.SoftLimitBytes)
			if quota.HardLimitBytes > 0 && bytesHeld >= quota.HardLimitBytes {
				pressure = protocol.StoragePressureHard
			} else if bytesHeld >= quota.SoftLimitBytes && pressure == protocol.StoragePressureOK {
				pressure = protocol.StoragePressureSoft
			}
		}
		if class.Collectable() {
			entry.ReclaimableBytes = g.reclaimable(ctx, sweeper)
			if entry.ReclaimableBytes > entry.Bytes {
				entry.ReclaimableBytes = entry.Bytes
			}
		}
		snapshot.Entries = append(snapshot.Entries, entry)
		snapshot.TotalBytes += entry.Bytes
		snapshot.TotalLimitBytes += entry.LimitBytes
	}
	if snapshot.TotalLimitBytes > 0 {
		snapshot.Percent = percentOf(snapshot.TotalBytes, snapshot.TotalLimitBytes)
	}
	if g.cfg.FreeDiskBytes != nil {
		snapshot.FreeDiskBytes = g.cfg.FreeDiskBytes()
		if snapshot.FreeDiskBytes < 0 {
			snapshot.FreeDiskBytes = 0
		}
	}
	status := protocol.StorageStatus{
		Usage:      snapshot,
		Quotas:     quotaList(quotas),
		Protected:  protection,
		Pressure:   pressure,
		ComputedAt: now,
	}
	if lastGC != nil {
		copy := *lastGC
		status.LastGC = &copy
	}
	if err := status.Validate(); err != nil {
		return protocol.StorageStatus{}, err
	}
	return status, nil
}

func (g *Governor) reclaimable(ctx context.Context, sweeper Sweeper) int64 {
	candidates, err := sweeper.Candidates(ctx)
	if err != nil {
		return 0
	}
	var total int64
	for _, candidate := range candidates {
		if _, protected := g.protects(candidate.Path); protected {
			continue
		}
		if candidate.Bytes > 0 {
			total += candidate.Bytes
		}
	}
	return total
}

func percentOf(part, limit int64) float64 {
	if limit <= 0 {
		return 0
	}
	p := float64(part) / float64(limit) * 100
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

func quotaList(quotas map[protocol.StorageClass]protocol.StorageQuota) []protocol.StorageQuota {
	out := make([]protocol.StorageQuota, 0, len(quotas))
	for _, quota := range quotas {
		out = append(out, quota)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Class < out[j].Class })
	return out
}

func (g *Governor) GC(ctx context.Context, req protocol.StorageGCRequest) (protocol.StorageGCResult, error) {
	if g == nil {
		return protocol.StorageGCResult{}, ErrNoGovernor
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := req.Validate(); err != nil {
		return protocol.StorageGCResult{}, err
	}
	start := g.now()
	result := protocol.StorageGCResult{DryRun: req.DryRun, Origin: req.Origin, StartedAt: start}
	g.mu.Lock()
	classes := append([]protocol.StorageClass(nil), req.Classes...)
	sweepers := make(map[protocol.StorageClass]Sweeper, len(g.sweepers))
	for class, sweeper := range g.sweepers {
		sweepers[class] = sweeper
	}
	order := append([]protocol.StorageClass(nil), g.order...)
	g.mu.Unlock()
	if len(classes) == 0 {
		for _, class := range order {
			if class.Collectable() {
				classes = append(classes, class)
			}
		}
	}
	var collected int64
	for _, class := range classes {
		sweeper := sweepers[class]
		if sweeper == nil {
			continue
		}
		candidates, err := sweeper.Candidates(ctx)
		if err != nil {
			result.Skipped = append(result.Skipped, protocol.StorageGCSkip{
				Path: g.cfg.DataDir, Class: class, Kind: protocol.StorageProtectionActiveWorktree,
				Reason: fmt.Sprintf("could not list candidates: %v", err), Bytes: 0,
			})
			continue
		}
		sort.SliceStable(candidates, func(i, j int) bool {
			return oldestFirst(candidates[i].LastUsedAt, candidates[j].LastUsedAt)
		})
		for _, candidate := range candidates {
			if candidate.Class == "" {
				candidate.Class = class
			}
			if kind, protected := g.protects(candidate.Path); protected {
				result.Skipped = append(result.Skipped, protocol.StorageGCSkip{
					Path: candidate.Path, Class: class, Kind: kind,
					Reason: fmt.Sprintf("protected as %s", kind), Bytes: candidate.Bytes,
				})
				continue
			}
			if req.TargetBytes > 0 && collected >= req.TargetBytes {
				result.Skipped = append(result.Skipped, protocol.StorageGCSkip{
					Path: candidate.Path, Class: class, Kind: protocol.StorageProtectionActiveSession,
					Reason: fmt.Sprintf("target of %d bytes already met", req.TargetBytes), Bytes: candidate.Bytes,
				})
				continue
			}
			if req.DryRun {
				result.Candidates = append(result.Candidates, candidate)
				collected += candidate.Bytes
				continue
			}
			freed, err := sweeper.Remove(ctx, candidate)
			if err != nil {
				result.Skipped = append(result.Skipped, protocol.StorageGCSkip{
					Path: candidate.Path, Class: class, Kind: protocol.StorageProtectionActiveWorktree,
					Reason: fmt.Sprintf("could not be removed: %v", err), Bytes: candidate.Bytes,
				})
				continue
			}
			if freed < 0 {
				freed = 0
			}
			candidate.Bytes = freed
			result.Candidates = append(result.Candidates, candidate)
			result.ReclaimedBytes += freed
			collected += freed
		}
	}
	finish := g.now()
	if finish.Before(start) {
		finish = start
	}
	result.FinishedAt = finish
	if err := result.Validate(); err != nil {
		return protocol.StorageGCResult{}, err
	}
	g.mu.Lock()
	stored := result
	g.lastGC = &stored
	g.mu.Unlock()
	return result, nil
}

func oldestFirst(a, b *time.Time) bool {
	if a == nil && b == nil {
		return false
	}
	if a == nil {
		return true
	}
	if b == nil {
		return false
	}
	return a.Before(*b)
}
