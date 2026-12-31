package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func writeAgedSpill(t *testing.T, dir string, name string, size int, age time.Duration) string {
	t.Helper()
	path := filepath.Join(dir, tmpDirName, capSpillDirName, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir spill: %v", err)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("x", size)), 0o600); err != nil {
		t.Fatalf("write spill: %v", err)
	}
	stamp := time.Now().Add(-age)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatalf("chtimes spill: %v", err)
	}
	return path
}

func TestStorageGovernorSchedulesEveryStorageJobFromOneGovernor(t *testing.T) {
	d := budgetDaemon(t)
	governor := d.daemon.governor.storage
	if governor == nil {
		t.Fatal("the daemon must carry one storage governor")
	}
	got := strings.Join(governor.Jobs(), ",")
	if got != "worktrees,toolcache,cap-spill,logs,connectors" {
		t.Fatalf("storage governor jobs = %q, want the single schedule of the data directory", got)
	}
	if governor.DataDir() != d.dir {
		t.Fatalf("storage governor data dir = %q, want %q", governor.DataDir(), d.dir)
	}
}

func TestResourceGovernorWalkPrunesSpillThroughTheStorageGovernor(t *testing.T) {
	d := budgetDaemon(t)
	spill := writeAgedSpill(t, d.dir, "spill-old.txt", 1024, 96*time.Hour)
	d.daemon.governor.walk(testContext(t))
	if _, err := os.Stat(spill); !os.IsNotExist(err) {
		t.Fatalf("the walk must prune the aged spill file through the storage governor: %v", err)
	}
	fresh := writeAgedSpill(t, d.dir, "spill-fresh.txt", 512, time.Minute)
	d.daemon.governor.walk(testContext(t))
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("a fresh spill file must stay: %v", err)
	}
}

func TestStorageStatusAndGCReportThroughTheDaemon(t *testing.T) {
	d := budgetDaemon(t)
	spill := writeAgedSpill(t, d.dir, "spill-gc.txt", 2048, 96*time.Hour)

	var status protocol.StorageStatus
	d.call(client.MethodStorageStatus, map[string]any{}, &status)
	usage := map[protocol.StorageClass]protocol.StorageUsage{}
	for _, entry := range status.Usage.Entries {
		usage[entry.Class] = entry
	}
	temp, ok := usage[protocol.StorageClassTemp]
	if !ok {
		t.Fatal("storage.status must report the temp class")
	}
	if temp.Bytes != 2048 {
		t.Fatalf("temp usage = %d bytes, want 2048", temp.Bytes)
	}
	if temp.ReclaimableBytes != 2048 {
		t.Fatalf("temp reclaimable = %d bytes, want 2048", temp.ReclaimableBytes)
	}

	origin := client.LocalCLIOrigin("hc-test")
	var dry protocol.StorageGCResult
	d.call(client.MethodStorageGC, protocol.StorageGCRequest{
		DryRun:  true,
		Classes: []protocol.StorageClass{protocol.StorageClassTemp},
		Origin:  origin,
	}, &dry)
	if dry.ReclaimedBytes != 0 {
		t.Fatalf("dry run reclaimed %d bytes, want 0", dry.ReclaimedBytes)
	}
	if len(dry.Candidates) != 1 || dry.Candidates[0].Path != spill {
		t.Fatalf("dry run candidates = %+v, want %s", dry.Candidates, spill)
	}
	if _, err := os.Stat(spill); err != nil {
		t.Fatalf("a dry run must keep %s: %v", spill, err)
	}

	var real protocol.StorageGCResult
	d.call(client.MethodStorageGC, protocol.StorageGCRequest{
		DryRun:  false,
		Classes: []protocol.StorageClass{protocol.StorageClassTemp},
		Origin:  origin,
	}, &real)
	if real.ReclaimedBytes != 2048 {
		t.Fatalf("collection reclaimed %d bytes, want 2048", real.ReclaimedBytes)
	}
	if _, err := os.Stat(spill); !os.IsNotExist(err) {
		t.Fatalf("the collection must remove %s: %v", spill, err)
	}
}

func TestStorageGCRefusesAPairedDeviceOrigin(t *testing.T) {
	d := budgetDaemon(t)
	err := d.try(client.MethodStorageGC, protocol.StorageGCRequest{
		DryRun: true,
		Origin: protocol.ConfigOrigin{Kind: protocol.CallerScopePairedMobile, ClientID: "phone-1", SessionID: "phone"},
	}, nil)
	if err == nil {
		t.Fatal("a paired device must never collect storage on this computer")
	}
}
