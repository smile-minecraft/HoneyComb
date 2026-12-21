package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/worktree"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/dataroot"
)

func TestResolveDataLayoutDerivesEveryLocationFromTheDataDir(t *testing.T) {
	root := t.TempDir()
	inputs := map[string]func() (dataroot.Layout, error){
		"flag": func() (dataroot.Layout, error) { return resolveDataLayout(root) },
		"env": func() (dataroot.Layout, error) {
			t.Setenv(dataDirEnv, root)
			return resolveDataLayout("")
		},
	}
	for name, resolve := range inputs {
		layout, err := resolve()
		if err != nil {
			t.Fatalf("%s: resolveDataLayout error = %v", name, err)
		}
		if got := layout.Root(); got != root {
			t.Fatalf("%s: data root = %q, want %q", name, got, root)
		}
		if got, want := layout.SandboxSpillDir(), filepath.Join(root, "spill", "sandbox"); got != want {
			t.Errorf("%s: sandbox spill dir = %q, want %q", name, got, want)
		}
		if got, want := layout.CodemodeSpillDir(), filepath.Join(root, "spill", "codemode"); got != want {
			t.Errorf("%s: codemode spill dir = %q, want %q", name, got, want)
		}
		if got, want := layout.CacheDir(), filepath.Join(root, "cache"); got != want {
			t.Errorf("%s: cache dir = %q, want %q", name, got, want)
		}
		if got, want := layout.WorktreesDir(), filepath.Join(root, "worktrees"); got != want {
			t.Errorf("%s: worktrees dir = %q, want %q", name, got, want)
		}
	}
}

func TestResolveDataLayoutFollowsTheResolvedDataDir(t *testing.T) {
	t.Setenv(dataDirEnv, "")
	layout, err := resolveDataLayout("")
	if err != nil {
		t.Fatalf("resolveDataLayout error = %v", err)
	}
	if got, want := layout.Root(), resolveDataDir(""); got != want {
		t.Fatalf("data root = %q, want the resolved data dir %q", got, want)
	}
	if layout.Configured() && layout.CacheDir() != filepath.Join(layout.Root(), "cache") {
		t.Fatalf("cache dir = %q, want it below %q", layout.CacheDir(), layout.Root())
	}
}

func TestResolveDataLayoutGivesEveryRepositoryItsOwnWorktreePool(t *testing.T) {
	root := t.TempDir()
	layout, err := resolveDataLayout(root)
	if err != nil {
		t.Fatalf("resolveDataLayout error = %v", err)
	}
	repositories := []string{
		filepath.Join(t.TempDir(), "honeycomb"),
		filepath.Join(t.TempDir(), "nested", "honeycomb"),
	}
	pools := make(map[string]string, len(repositories))
	for _, repo := range repositories {
		poolDir, poolErr := layout.WorktreePoolDir(repo)
		if poolErr != nil {
			t.Fatalf("WorktreePoolDir(%q) error = %v", repo, poolErr)
		}
		if filepath.Dir(poolDir) != layout.WorktreesDir() {
			t.Fatalf("pool dir %q is not below %q", poolDir, layout.WorktreesDir())
		}
		pools[repo] = poolDir
	}
	if pools[repositories[0]] == pools[repositories[1]] {
		t.Fatalf("two repositories share the pool dir %q", pools[repositories[0]])
	}
	// The derived pool dir is what an ACP session hands to the pool, and an
	// explicit PoolDir still wins.
	cfg := worktree.DefaultPoolConfig(repositories[0])
	if got := cfg.PoolDir; got != filepath.Join(repositories[0], ".workbee", "worktrees") {
		t.Fatalf("default pool dir = %q, want the in-repository default", got)
	}
	cfg.PoolDir = pools[repositories[0]]
	if got := cfg.PoolDir; got != pools[repositories[0]] {
		t.Fatalf("pool dir = %q, want the data root pool %q", got, pools[repositories[0]])
	}
}

func TestResolveDataLayoutRejectsADataDirOnAnUnmountedVolume(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the /Volumes mount table only exists on darwin")
	}
	root := filepath.Join("/Volumes", "workbee-unmounted-test-volume", "workbee")
	layout, err := resolveDataLayout(root)
	if !errors.Is(err, dataroot.ErrVolumeNotMounted) {
		t.Fatalf("resolveDataLayout error = %v, want ErrVolumeNotMounted", err)
	}
	if layout.Configured() {
		t.Fatal("a rejected data dir still reported a layout")
	}
	if _, statErr := os.Lstat(root); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("the rejected data dir left %q behind: %v", root, statErr)
	}
}
