package swarm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/codemode"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/dataroot"
)

// removeTestTmpAliases deletes the short /tmp TMPDIR symlinks a test runner
// created so package tests do not leave entries in /tmp/wb<uid>.
func removeTestTmpAliases(t *testing.T, cacheRoot string) {
	t.Helper()
	if runtime.GOOS != "darwin" || cacheRoot == "" {
		return
	}
	entries, err := os.ReadDir(cacheRoot)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(cacheRoot, entry.Name(), ".tmp-alias"))
		if err != nil {
			continue
		}
		alias := strings.TrimSpace(string(data))
		if alias == "" {
			continue
		}
		_ = os.Remove(alias)
		_ = os.Remove(filepath.Dir(alias))
	}
}

// canonicalPath resolves symlinks so a comparison is not defeated by a
// temporary directory below a linked path such as /var on macOS.
func canonicalPath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("resolve %q: %v", path, err)
	}
	return filepath.Clean(resolved)
}

func TestBrokerDerivesSpillDirectoriesFromDataDir(t *testing.T) {
	dataRoot := t.TempDir()
	broker, err := NewBroker(Config{DataDir: dataRoot})
	if err != nil {
		t.Fatalf("NewBroker: %v", err)
	}
	t.Cleanup(func() { _ = broker.Close(context.Background()) })

	spec := newTestSpec(t, "run-data-root")
	runner, err := broker.cfg.RunnerFactory(context.Background(), spec)
	if err != nil {
		t.Fatalf("RunnerFactory: %v", err)
	}
	t.Cleanup(func() {
		_ = runner.Close()
		removeTestTmpAliases(t, runner.Policy().ToolCacheRoot)
	})
	wantSandbox := canonicalPath(t, filepath.Join(dataRoot, "spill", "sandbox"))
	if got := runner.Policy().SpillDir; got != wantSandbox {
		t.Fatalf("sandbox spill dir = %q, want %q", got, wantSandbox)
	}

	config := broker.sessionConfig(&runState{spec: spec}, beeDeps{runner: runner})
	if got := config.Sandbox.Policy().SpillDir; got != wantSandbox {
		t.Fatalf("session sandbox spill dir = %q, want %q", got, wantSandbox)
	}
	wantCodemode := filepath.Join(dataRoot, "spill", "codemode")
	if got := config.CodemodeConfig.SpillDir; got != wantCodemode {
		t.Fatalf("codemode spill dir = %q, want %q", got, wantCodemode)
	}
}

func TestBrokerKeepsExplicitSpillDirectories(t *testing.T) {
	dataRoot := t.TempDir()
	explicitRoot := t.TempDir()
	broker, err := NewBroker(Config{
		DataDir:        dataRoot,
		RunnerFactory:  testRunnerFactory(explicitRoot),
		CodemodeConfig: codemode.Config{SpillDir: filepath.Join(explicitRoot, "codemode")},
	})
	if err != nil {
		t.Fatalf("NewBroker: %v", err)
	}
	t.Cleanup(func() { _ = broker.Close(context.Background()) })

	spec := newTestSpec(t, "run-explicit-spill")
	runner, err := broker.cfg.RunnerFactory(context.Background(), spec)
	if err != nil {
		t.Fatalf("RunnerFactory: %v", err)
	}
	wantSandbox := canonicalPath(t, filepath.Join(explicitRoot, "spill"))
	if got := runner.Policy().SpillDir; got != wantSandbox {
		t.Fatalf("sandbox spill dir = %q, want the explicit %q", got, wantSandbox)
	}
	config := broker.sessionConfig(&runState{spec: spec}, beeDeps{runner: runner})
	if got, want := config.CodemodeConfig.SpillDir, filepath.Join(explicitRoot, "codemode"); got != want {
		t.Fatalf("codemode spill dir = %q, want the explicit %q", got, want)
	}
}

func TestBrokerWithoutDataDirKeepsTheDefaultSpillDirectories(t *testing.T) {
	broker, err := NewBroker(Config{})
	if err != nil {
		t.Fatalf("NewBroker: %v", err)
	}
	t.Cleanup(func() { _ = broker.Close(context.Background()) })

	spec := newTestSpec(t, "run-default-spill")
	runner, err := broker.cfg.RunnerFactory(context.Background(), spec)
	if err != nil {
		t.Fatalf("RunnerFactory: %v", err)
	}
	wantSandbox := canonicalPath(t, filepath.Join(os.TempDir(), "workbee-spill"))
	if got := runner.Policy().SpillDir; got != wantSandbox {
		t.Fatalf("sandbox spill dir = %q, want the default %q", got, wantSandbox)
	}
	config := broker.sessionConfig(&runState{spec: spec}, beeDeps{runner: runner})
	if got := config.CodemodeConfig.SpillDir; got != "" {
		t.Fatalf("codemode spill dir = %q, want the empty default", got)
	}
}

func TestNewBrokerRejectsADataRootOnAnUnmountedVolume(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the /Volumes mount table only exists on darwin")
	}
	dataRoot := filepath.Join("/Volumes", "workbee-unmounted-test-volume", "broker")
	broker, err := NewBroker(Config{DataDir: dataRoot})
	if !errors.Is(err, dataroot.ErrVolumeNotMounted) {
		t.Fatalf("NewBroker error = %v, want ErrVolumeNotMounted", err)
	}
	if broker != nil {
		t.Fatal("NewBroker returned a broker for an unmounted volume")
	}
	if _, statErr := os.Lstat(dataRoot); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("the rejected data root left %q behind: %v", dataRoot, statErr)
	}
}

func TestBrokerRunnerFactoryPassesToolCacheRootAndLocalIPC(t *testing.T) {
	dataRoot := t.TempDir()
	broker, err := NewBroker(Config{DataDir: dataRoot})
	if err != nil {
		t.Fatalf("NewBroker: %v", err)
	}
	t.Cleanup(func() { _ = broker.Close(context.Background()) })

	spec := newTestSpec(t, "run-tool-cache")
	spec.LocalIPC = runtime.GOOS == "darwin"
	runner, err := broker.cfg.RunnerFactory(context.Background(), spec)
	if err != nil {
		t.Fatalf("RunnerFactory: %v", err)
	}
	t.Cleanup(func() {
		_ = runner.Close()
		removeTestTmpAliases(t, runner.Policy().ToolCacheRoot)
	})
	policy := runner.Policy()
	wantCache := canonicalPath(t, filepath.Join(dataRoot, "cache", "toolchains"))
	if policy.ToolCacheRoot != wantCache {
		t.Fatalf("ToolCacheRoot = %q, want %q", policy.ToolCacheRoot, wantCache)
	}
	if policy.LocalIPC != spec.LocalIPC {
		t.Fatalf("LocalIPC = %v, want %v", policy.LocalIPC, spec.LocalIPC)
	}
	entries, err := os.ReadDir(wantCache)
	if err != nil {
		t.Fatalf("read tool cache root: %v", err)
	}
	var hasLocks, hasProject bool
	for _, entry := range entries {
		switch entry.Name() {
		case ".locks":
			hasLocks = true
		default:
			if !strings.HasPrefix(entry.Name(), ".") {
				hasProject = entry.IsDir()
			}
		}
	}
	if !hasLocks || !hasProject {
		t.Fatalf("tool cache root %q entries = %v, want .locks and a project directory", wantCache, entries)
	}

	offSpec := newTestSpec(t, "run-tool-cache-off")
	offRunner, err := broker.cfg.RunnerFactory(context.Background(), offSpec)
	if err != nil {
		t.Fatalf("RunnerFactory default LocalIPC: %v", err)
	}
	t.Cleanup(func() {
		_ = offRunner.Close()
		removeTestTmpAliases(t, offRunner.Policy().ToolCacheRoot)
	})
	if offRunner.Policy().LocalIPC {
		t.Fatal("RunSpec.LocalIPC default enabled local IPC")
	}

	if runtime.GOOS != "darwin" {
		unsupported := newTestSpec(t, "run-local-ipc-unsupported")
		unsupported.LocalIPC = true
		if _, err := broker.cfg.RunnerFactory(context.Background(), unsupported); !errors.Is(err, sandbox.ErrLocalIPCUnsupported) {
			t.Fatalf("non-darwin LocalIPC error = %v, want ErrLocalIPCUnsupported", err)
		}
	}
}
