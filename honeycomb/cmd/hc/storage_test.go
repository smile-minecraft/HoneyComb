package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/storagegov"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// startStorageGateway serves the storage governor behind a loopback gateway, so
// the CLI drives the real SDK client and the real governor without binding a
// unix socket or starting a daemon process.
func startStorageGateway(t *testing.T, now time.Time) (string, *storagegov.Governor, string) {
	t.Helper()
	dataDir := t.TempDir()
	spillDir := filepath.Join(dataDir, "tmp", "cap-spill")
	if err := os.MkdirAll(spillDir, 0o755); err != nil {
		t.Fatalf("mkdir spill: %v", err)
	}
	spill := filepath.Join(spillDir, "spill-old.txt")
	if err := os.WriteFile(spill, []byte(strings.Repeat("x", 4096)), 0o600); err != nil {
		t.Fatalf("write spill: %v", err)
	}
	stamp := now.Add(-96 * time.Hour)
	if err := os.Chtimes(spill, stamp, stamp); err != nil {
		t.Fatalf("chtimes spill: %v", err)
	}
	governor := storagegov.New(storagegov.Config{DataDir: dataDir, Now: func() time.Time { return now }})
	governor.Register(&storagegov.DirSweeper{
		StorageClass: protocol.StorageClassTemp,
		Root:         spillDir,
		Now:          func() time.Time { return now },
		MaxAge:       48 * time.Hour,
	})
	server, err := gateway.NewServer(gateway.ServerConfig{
		Events:     gateway.NewMemoryEventSource(),
		Pairing:    gateway.NewPairingManager(),
		ReadModels: gateway.NewReadModelStore(),
	})
	if err != nil {
		t.Fatalf("gateway.NewServer() error = %v", err)
	}
	if err := server.RegisterMethod(client.MethodStorageStatus, func(ctx context.Context, _ json.RawMessage) (any, error) {
		return governor.Status(ctx)
	}); err != nil {
		t.Fatalf("RegisterMethod(status) error = %v", err)
	}
	if err := server.RegisterMethod(client.MethodStorageGC, func(ctx context.Context, params json.RawMessage) (any, error) {
		var request protocol.StorageGCRequest
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, err
		}
		return governor.GC(ctx, request)
	}); err != nil {
		t.Fatalf("RegisterMethod(gc) error = %v", err)
	}
	listener, err := gateway.ListenLocal(gateway.ListenConfig{Addr: gateway.DefaultListenAddr})
	if err != nil {
		t.Fatalf("gateway.ListenLocal() error = %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() { _ = server.Serve(listener) }()
	return listener.Addr().String(), governor, spill
}

func runStorageModule(t *testing.T, address string, args ...string) (int, string, string) {
	t.Helper()
	c, stdout, stderr := newResourceCLI(t, address)
	command := append(append([]string{}, args...), "--socket", "storage-test.sock")
	code := c.runStorageCommand(command)
	return code, stdout.String(), stderr.String()
}

func TestStorageStatusReportsUsageAndPressure(t *testing.T) {
	address, _, _ := startStorageGateway(t, timeFixture)
	code, stdout, stderr := runStorageModule(t, address, "status")
	if code != exitOK {
		t.Fatalf("storage status = %d, want 0: %s", code, stderr)
	}
	for _, want := range []string{"storage:", "temp", "reclaimable"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("storage status output missing %q: %s", want, stdout)
		}
	}
}

func TestStorageGCDefaultsToDryRunAndCollectsOnApply(t *testing.T) {
	address, _, spill := startStorageGateway(t, timeFixture)

	code, stdout, stderr := runStorageModule(t, address, "gc", "--class", "temp")
	if code != exitOK {
		t.Fatalf("storage gc = %d, want 0: %s", code, stderr)
	}
	if !strings.Contains(stdout, "dryRun=true") {
		t.Fatalf("storage gc without --apply must be a dry run: %s", stdout)
	}
	if !strings.Contains(stdout, spill) {
		t.Fatalf("dry run must list %s: %s", spill, stdout)
	}
	if _, err := os.Stat(spill); err != nil {
		t.Fatalf("a dry run must keep %s: %v", spill, err)
	}

	code, stdout, stderr = runStorageModule(t, address, "gc", "--class", "temp", "--apply")
	if code != exitOK {
		t.Fatalf("storage gc --apply = %d, want 0: %s", code, stderr)
	}
	if !strings.Contains(stdout, "dryRun=false") {
		t.Fatalf("storage gc --apply output = %s", stdout)
	}
	if _, err := os.Stat(spill); !os.IsNotExist(err) {
		t.Fatalf("storage gc --apply must remove %s: %v", spill, err)
	}
}

func TestStorageGCRefusesDryRunAndApplyTogether(t *testing.T) {
	address, _, _ := startStorageGateway(t, timeFixture)
	code, _, stderr := runStorageModule(t, address, "gc", "--dry-run", "--apply")
	if code == exitOK {
		t.Fatal("storage gc --dry-run --apply must fail")
	}
	if !strings.Contains(stderr, "not both") {
		t.Fatalf("storage gc --dry-run --apply stderr = %s", stderr)
	}
}
