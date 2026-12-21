package swarm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/codemode"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/dataroot"
)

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
