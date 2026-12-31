package storagegov

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func writeFileAt(t *testing.T, path string, content string, at time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatalf("chtimes %s: %v", path, err)
	}
}

func testOrigin() protocol.ConfigOrigin {
	return protocol.ConfigOrigin{Kind: protocol.CallerScopeLocalCLI, ClientID: "hc-test", SessionID: "session-test"}
}

func newTestGovernor(t *testing.T, root string, now time.Time) *Governor {
	t.Helper()
	g := New(Config{
		DataDir: root,
		Now:     func() time.Time { return now },
		Quotas: []protocol.StorageQuota{
			{Class: protocol.StorageClassCache, SoftLimitBytes: 200, HardLimitBytes: 400},
			{Class: protocol.StorageClassLogs, SoftLimitBytes: 100, HardLimitBytes: 200},
			{Class: protocol.StorageClassTemp, SoftLimitBytes: 100, HardLimitBytes: 200},
		},
	})
	g.Register(&DirSweeper{StorageClass: protocol.StorageClassCache, Root: filepath.Join(root, "toolcache"), Now: func() time.Time { return now }, MaxAge: time.Hour})
	g.Register(&DirSweeper{StorageClass: protocol.StorageClassLogs, Root: filepath.Join(root, "logs"), Now: func() time.Time { return now }, MaxAge: time.Hour})
	g.Register(&DirSweeper{StorageClass: protocol.StorageClassTemp, Root: filepath.Join(root, "tmp"), Now: func() time.Time { return now }, MaxAge: time.Hour})
	return g
}

func TestGovernorStatusReportsUsageQuotaAndPressure(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	writeFileAt(t, filepath.Join(root, "toolcache", "proj", "blob"), strings.Repeat("a", 100), now.Add(-2*time.Hour))
	writeFileAt(t, filepath.Join(root, "logs", "daemon.log"), strings.Repeat("b", 50), now.Add(-2*time.Hour))
	g := newTestGovernor(t, root, now)

	status, err := g.Status(context.Background())
	if err != nil {
		t.Fatalf("Status() = %v", err)
	}
	if status.Pressure != protocol.StoragePressureOK {
		t.Fatalf("pressure = %q, want ok", status.Pressure)
	}
	entries := map[protocol.StorageClass]protocol.StorageUsage{}
	for _, entry := range status.Usage.Entries {
		entries[entry.Class] = entry
	}
	cache, ok := entries[protocol.StorageClassCache]
	if !ok {
		t.Fatal("status must report the cache class")
	}
	if cache.Bytes != 100 || cache.LimitBytes != 200 || cache.Percent != 50 {
		t.Fatalf("cache entry = %+v, want 100/200 bytes at 50%%", cache)
	}
	if cache.ReclaimableBytes != 100 {
		t.Fatalf("cache reclaimable = %d, want 100", cache.ReclaimableBytes)
	}
	logs := entries[protocol.StorageClassLogs]
	if logs.Bytes != 50 || logs.Percent != 50 {
		t.Fatalf("logs entry = %+v, want 50/100 bytes at 50%%", logs)
	}
	if status.Usage.TotalBytes != 150 || status.Usage.TotalLimitBytes != 400 {
		t.Fatalf("totals = %d/%d, want 150/400", status.Usage.TotalBytes, status.Usage.TotalLimitBytes)
	}
	if status.ComputedAt != now {
		t.Fatalf("computedAt = %v, want %v", status.ComputedAt, now)
	}
}

func TestGovernorGCProtectedEntriesStayAndDryRunDeletesNothing(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	cacheFile := filepath.Join(root, "toolcache", "proj", "blob")
	secretFile := filepath.Join(root, "toolcache", "proj", ".env")
	writeFileAt(t, cacheFile, strings.Repeat("a", 100), now.Add(-3*time.Hour))
	writeFileAt(t, secretFile, "TOKEN=1", now.Add(-3*time.Hour))
	g := newTestGovernor(t, root, now)

	dry, err := g.GC(context.Background(), protocol.StorageGCRequest{DryRun: true, Origin: testOrigin()})
	if err != nil {
		t.Fatalf("GC(dry run) = %v", err)
	}
	if dry.ReclaimedBytes != 0 {
		t.Fatalf("dry run reclaimed %d bytes, want 0", dry.ReclaimedBytes)
	}
	if _, err := os.Stat(cacheFile); err != nil {
		t.Fatalf("dry run must keep %s: %v", cacheFile, err)
	}
	if len(dry.Candidates) != 1 || dry.Candidates[0].Path != cacheFile {
		t.Fatalf("dry run candidates = %+v, want only %s", dry.Candidates, cacheFile)
	}
	if len(dry.Skipped) != 1 || dry.Skipped[0].Path != secretFile || dry.Skipped[0].Kind != protocol.StorageProtectionEnvFile {
		t.Fatalf("dry run skipped = %+v, want the hard protected env file", dry.Skipped)
	}

	real, err := g.GC(context.Background(), protocol.StorageGCRequest{DryRun: false, Origin: testOrigin()})
	if err != nil {
		t.Fatalf("GC() = %v", err)
	}
	if real.ReclaimedBytes != 100 {
		t.Fatalf("GC reclaimed %d bytes, want 100", real.ReclaimedBytes)
	}
	if _, err := os.Stat(cacheFile); !os.IsNotExist(err) {
		t.Fatalf("GC must delete %s: %v", cacheFile, err)
	}
	if _, err := os.Stat(secretFile); err != nil {
		t.Fatalf("GC must keep the hard protected %s: %v", secretFile, err)
	}
	status, err := g.Status(context.Background())
	if err != nil {
		t.Fatalf("Status() = %v", err)
	}
	if status.LastGC == nil || status.LastGC.DryRun {
		t.Fatalf("lastGc = %+v, want the real run", status.LastGC)
	}
}

func TestGovernorProtectAndReleaseControlCollection(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	worktree := filepath.Join(root, "toolcache", "project-x")
	writeFileAt(t, filepath.Join(worktree, "cache.bin"), strings.Repeat("c", 64), now.Add(-5*time.Hour))
	g := newTestGovernor(t, root, now)
	if err := g.Protect(protocol.StorageProtectedEntry{
		Path: worktree, Kind: protocol.StorageProtectionActiveWorktree, WorkID: "work-1", Reason: "session works in it",
	}); err != nil {
		t.Fatalf("Protect() = %v", err)
	}
	dry, err := g.GC(context.Background(), protocol.StorageGCRequest{DryRun: true, Origin: testOrigin()})
	if err != nil {
		t.Fatalf("GC() = %v", err)
	}
	if len(dry.Candidates) != 0 {
		t.Fatalf("candidates = %+v, want none while the copy is protected", dry.Candidates)
	}
	if len(dry.Skipped) != 1 || dry.Skipped[0].Kind != protocol.StorageProtectionActiveWorktree {
		t.Fatalf("skipped = %+v, want the protected copy", dry.Skipped)
	}
	if err := g.Release(worktree, protocol.StorageProtectionActiveWorktree); err != nil {
		t.Fatalf("Release() = %v", err)
	}
	after, err := g.GC(context.Background(), protocol.StorageGCRequest{DryRun: true, Origin: testOrigin()})
	if err != nil {
		t.Fatalf("GC() = %v", err)
	}
	if len(after.Candidates) != 1 {
		t.Fatalf("candidates after release = %+v, want the freed copy", after.Candidates)
	}
}

func TestGovernorGCRefusesNonCollectableClass(t *testing.T) {
	g := newTestGovernor(t, t.TempDir(), time.Now().UTC())
	_, err := g.GC(context.Background(), protocol.StorageGCRequest{
		DryRun: true, Classes: []protocol.StorageClass{protocol.StorageClassDatabase}, Origin: testOrigin(),
	})
	if err == nil {
		t.Fatal("GC() must refuse the database class")
	}
}

func TestGovernorTickRunsEveryScheduledJobOnceWithoutOwnTimer(t *testing.T) {
	g := New(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC) }})
	var ran []string
	for _, name := range []string{"worktrees", "toolcache", "cap-spill", "logs", "connectors"} {
		jobName := name
		g.AddJob(Job{Name: jobName, Run: func(ctx context.Context) (int64, error) {
			ran = append(ran, jobName)
			return 1, nil
		}})
	}
	results := g.Tick(context.Background())
	if len(results) != 5 || len(ran) != 5 {
		t.Fatalf("tick ran %d jobs (results %d), want 5", len(ran), len(results))
	}
	for _, result := range results {
		if result.Err != nil {
			t.Fatalf("job %s failed: %v", result.Name, result.Err)
		}
		if result.Freed != 1 {
			t.Fatalf("job %s freed %d, want 1", result.Name, result.Freed)
		}
	}
	names := strings.Join(g.Jobs(), ",")
	if names != "worktrees,toolcache,cap-spill,logs,connectors" {
		t.Fatalf("jobs = %q, want the registered order", names)
	}
	stamp, last := g.LastTick()
	if stamp.IsZero() || len(last) != 5 {
		t.Fatalf("last tick = %v with %d results, want the tick that just ran", stamp, len(last))
	}
}
