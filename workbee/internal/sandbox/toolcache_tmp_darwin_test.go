//go:build darwin

package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// isolateTmpAliasBase points tmpAliasBaseDir at a throwaway directory for one
// test, so no test touches /tmp/wb<uid>.
func isolateTmpAliasBase(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	previous := tmpAliasBaseDir
	tmpAliasBaseDir = base
	t.Cleanup(func() { tmpAliasBaseDir = previous })
	return base
}

func TestDarwinTmpAliasCreatesPrivateLink(t *testing.T) {
	base := isolateTmpAliasBase(t)
	cacheRoot := t.TempDir()
	root := t.TempDir()
	h := newTestHarness(t, func(p *Policy) {
		p.WorktreeRoot = root
		p.ToolCacheRoot = cacheRoot
	})
	t.Cleanup(func() { _ = h.runner.Close() })

	uid := os.Getuid()
	alias := h.runner.cache.tmpAlias
	if alias == "" {
		t.Fatal("tmp alias was not prepared")
	}
	if got := filepath.Dir(alias); got != filepath.Join(base, tmpAliasParentPrefix(uid)) {
		t.Fatalf("tmp alias parent = %q, want the private canonical directory", got)
	}
	env := envValues(t, h.runner.buildEnv(nil))
	if env["TMPDIR"] != alias {
		t.Fatalf("TMPDIR = %q, want alias %q", env["TMPDIR"], alias)
	}
	info, err := os.Lstat(alias)
	if err != nil {
		t.Fatalf("lstat alias: %v", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("tmp alias is not a symlink: %v", info.Mode())
	}
	wantTmp := h.runner.cache.leaves["tmp"]
	if target, err := os.Readlink(alias); err != nil || target != wantTmp {
		t.Fatalf("tmp alias target = %q, %v; want %q", target, err, wantTmp)
	}
	if resolved, err := filepath.EvalSymlinks(alias); err != nil || resolved != wantTmp {
		t.Fatalf("tmp alias resolves to %q, %v; want %q", resolved, err, wantTmp)
	}
	parent := filepath.Dir(alias)
	parentInfo, err := os.Lstat(parent)
	if err != nil {
		t.Fatalf("lstat alias parent: %v", err)
	}
	if parentInfo.Mode()&os.ModeSymlink != 0 || !parentInfo.IsDir() {
		t.Fatalf("alias parent is not a real directory: %v", parentInfo.Mode())
	}
	if parentInfo.Mode().Perm() != 0o700 || !aliasDirOwnedByUID(parentInfo, uid) {
		t.Fatalf("alias parent mode = %v, owner ok = %v; want 0700 owned by %d", parentInfo.Mode().Perm(), aliasDirOwnedByUID(parentInfo, uid), uid)
	}

	record, err := os.ReadFile(filepath.Join(h.runner.cache.projectDir, toolCacheTmpAliasName))
	if err != nil {
		t.Fatalf("read tmp alias record: %v", err)
	}
	if strings.TrimSpace(string(record)) != alias {
		t.Fatalf("tmp alias record = %q, want %q", string(record), alias)
	}
	again, err := prepareToolCacheTmpAlias(h.runner.cache.projectDir, wantTmp)
	if err != nil {
		t.Fatalf("prepareToolCacheTmpAlias again: %v", err)
	}
	if again != alias {
		t.Fatalf("valid recorded alias was not reused: got %q, want %q", again, alias)
	}
}

func TestDarwinTmpAliasRejectsUnsafeParent(t *testing.T) {
	uid := os.Getuid()
	prefix := tmpAliasParentPrefix(uid)
	cases := []struct {
		name   string
		occupy func(t *testing.T, base, canonical string)
	}{
		{
			name: "loose permissions",
			occupy: func(t *testing.T, base, canonical string) {
				t.Helper()
				if err := os.Mkdir(canonical, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(canonical, 0o755); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "symlink",
			occupy: func(t *testing.T, base, canonical string) {
				t.Helper()
				if err := os.Symlink(t.TempDir(), canonical); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "file",
			occupy: func(t *testing.T, base, canonical string) {
				t.Helper()
				if err := os.WriteFile(canonical, []byte("occupied"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := isolateTmpAliasBase(t)
			canonical := filepath.Join(base, prefix)
			tc.occupy(t, base, canonical)

			cacheRoot := t.TempDir()
			root := t.TempDir()
			h := newTestHarness(t, func(p *Policy) {
				p.WorktreeRoot = root
				p.ToolCacheRoot = cacheRoot
			})
			t.Cleanup(func() { _ = h.runner.Close() })

			parent := filepath.Dir(h.runner.cache.tmpAlias)
			if parent == canonical {
				t.Fatalf("unsafe alias parent %q was reused", canonical)
			}
			name := filepath.Base(parent)
			if !strings.HasPrefix(name, prefix+"-") || len(name) != len(prefix)+1+16 {
				t.Fatalf("fallback alias parent name = %q, want %s-<16 random hex chars>", name, prefix)
			}
			if !validTmpAliasParent(parent, uid) {
				t.Fatalf("fallback alias parent %q is not a private 0700 directory owned by %d", parent, uid)
			}
			info, err := os.Lstat(parent)
			if err != nil {
				t.Fatalf("lstat fallback parent: %v", err)
			}
			if info.Mode().Perm() != 0o700 || info.Mode()&os.ModeSymlink != 0 {
				t.Fatalf("fallback alias parent mode = %v, want a 0700 directory", info.Mode())
			}
			if !strings.HasPrefix(parent, base+string(filepath.Separator)) {
				t.Fatalf("fallback alias parent %q escaped %q", parent, base)
			}
		})
	}
}

func TestDarwinTmpAliasRejectsOccupiedEntry(t *testing.T) {
	uid := os.Getuid()
	base := isolateTmpAliasBase(t)
	parent := filepath.Join(base, tmpAliasParentPrefix(uid))
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatalf("create alias parent: %v", err)
	}
	root := t.TempDir()
	cacheRoot := t.TempDir()
	canonicalRootPath, err := canonicalRoot(root)
	if err != nil {
		t.Fatalf("canonicalRoot: %v", err)
	}
	canonicalCacheRoot, err := canonicalToolCacheRoot(cacheRoot, false)
	if err != nil {
		t.Fatalf("canonicalToolCacheRoot: %v", err)
	}
	_, leaves := toolCachePaths(canonicalRootPath, canonicalCacheRoot)
	prefix := tmpAliasEntryName(leaves["tmp"])
	occupied := filepath.Join(parent, prefix)
	victim := t.TempDir()
	if err := os.Symlink(victim, occupied); err != nil {
		t.Fatalf("occupy alias entry: %v", err)
	}

	h := newTestHarness(t, func(p *Policy) {
		p.WorktreeRoot = root
		p.ToolCacheRoot = cacheRoot
	})
	t.Cleanup(func() { _ = h.runner.Close() })

	alias := h.runner.cache.tmpAlias
	if alias == occupied {
		t.Fatalf("occupied alias entry %q was reused", occupied)
	}
	if filepath.Dir(alias) != parent {
		t.Fatalf("alias parent = %q, want existing private parent %q", filepath.Dir(alias), parent)
	}
	name := filepath.Base(alias)
	if !strings.HasPrefix(name, prefix+"-") || len(name) != len(prefix)+1+8 {
		t.Fatalf("fallback alias name = %q, want %s-<8 random hex chars>", name, prefix)
	}
	if !validTmpAliasPath(alias, leaves["tmp"], uid) {
		t.Fatalf("fallback alias %q does not point at %q below a private parent", alias, leaves["tmp"])
	}
	if target, err := os.Readlink(occupied); err != nil || target != victim {
		t.Fatalf("occupied entry was modified: target = %q, %v; want %q", target, err, victim)
	}
}

func TestDarwinTmpAliasCleanup(t *testing.T) {
	newAliasHarness := func(t *testing.T) (testHarness, string) {
		t.Helper()
		isolateTmpAliasBase(t)
		cacheRoot := t.TempDir()
		root := t.TempDir()
		h := newTestHarness(t, func(p *Policy) {
			p.WorktreeRoot = root
			p.ToolCacheRoot = cacheRoot
		})
		t.Cleanup(func() { _ = h.runner.Close() })
		if h.runner.cache.tmpAlias == "" {
			t.Fatal("tmp alias was not prepared")
		}
		return h, cacheRoot
	}

	t.Run("removes only its own link", func(t *testing.T) {
		h, _ := newAliasHarness(t)
		alias := h.runner.cache.tmpAlias
		parent := filepath.Dir(alias)
		target := h.runner.cache.leaves["tmp"]
		removeToolCacheTmpAlias(h.runner.cache.projectDir)
		if _, err := os.Lstat(alias); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("alias was not removed: %v", err)
		}
		if info, err := os.Stat(target); err != nil || !info.IsDir() {
			t.Fatalf("alias target was touched: %v", err)
		}
		if _, err := os.Lstat(parent); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("empty alias parent was not removed: %v", err)
		}
	})

	t.Run("keeps a retargeted link", func(t *testing.T) {
		h, _ := newAliasHarness(t)
		alias := h.runner.cache.tmpAlias
		victim := t.TempDir()
		if err := os.Remove(alias); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, alias); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(alias) })
		removeToolCacheTmpAlias(h.runner.cache.projectDir)
		info, err := os.Lstat(alias)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("retargeted symlink was removed or changed: info=%v err=%v", info, err)
		}
		if target, err := os.Readlink(alias); err != nil || target != victim {
			t.Fatalf("retargeted symlink now points at %q, %v; want %q", target, err, victim)
		}
	})

	t.Run("keeps link below a loose parent", func(t *testing.T) {
		h, _ := newAliasHarness(t)
		alias := h.runner.cache.tmpAlias
		parent := filepath.Dir(alias)
		if err := os.Chmod(parent, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
		removeToolCacheTmpAlias(h.runner.cache.projectDir)
		if _, err := os.Lstat(alias); err != nil {
			t.Fatalf("alias below a loose parent was removed: %v", err)
		}
	})

	t.Run("prune removes stale alias", func(t *testing.T) {
		h, cacheRoot := newAliasHarness(t)
		alias := h.runner.cache.tmpAlias
		projectDir := h.runner.cache.projectDir
		canonicalCacheRoot, err := canonicalToolCacheRoot(cacheRoot, false)
		if err != nil {
			t.Fatalf("canonicalToolCacheRoot: %v", err)
		}
		if err := h.runner.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		// Close cleans an alias of the last runner, so recreate the alias a
		// crashed runner would have left behind before exercising prune.
		recreated, err := prepareToolCacheTmpAlias(projectDir, h.runner.cache.leaves["tmp"])
		if err != nil {
			t.Fatalf("prepareToolCacheTmpAlias: %v", err)
		}
		alias = recreated
		stale := time.Now().Add(-30 * 24 * time.Hour).UTC().Format(time.RFC3339Nano)
		if err := os.WriteFile(filepath.Join(projectDir, toolCacheLastUsedName), []byte(stale), 0o600); err != nil {
			t.Fatal(err)
		}
		pruneToolCache(canonicalCacheRoot, time.Now().Add(toolCachePruneInterval+time.Minute), toolCacheTTL, toolCacheMaxBytes)
		if _, err := os.Lstat(projectDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale cache project was not removed: %v", err)
		}
		if _, err := os.Lstat(alias); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale project alias was not removed: %v", err)
		}
		if _, err := os.Lstat(filepath.Dir(alias)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("empty alias parent was not removed: %v", err)
		}
	})

	t.Run("fallback parent stays when canonical is occupied", func(t *testing.T) {
		uid := os.Getuid()
		base := isolateTmpAliasBase(t)
		canonical := filepath.Join(base, tmpAliasParentPrefix(uid))
		if err := os.Mkdir(canonical, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(canonical, 0o755); err != nil {
			t.Fatal(err)
		}
		cacheRoot := t.TempDir()
		root := t.TempDir()
		h := newTestHarness(t, func(p *Policy) {
			p.WorktreeRoot = root
			p.ToolCacheRoot = cacheRoot
		})
		t.Cleanup(func() { _ = h.runner.Close() })
		alias := h.runner.cache.tmpAlias
		parent := filepath.Dir(alias)
		if parent == canonical {
			t.Fatalf("unsafe canonical parent was reused")
		}
		removeToolCacheTmpAlias(h.runner.cache.projectDir)
		if _, err := os.Lstat(alias); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("fallback alias was not removed: %v", err)
		}
		if _, err := os.Lstat(parent); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("empty fallback alias parent was not removed: %v", err)
		}
		if info, err := os.Lstat(canonical); err != nil || !info.IsDir() {
			t.Fatalf("occupied canonical path was touched: info=%v err=%v", info, err)
		}
	})
}

func TestDarwinTmpAliasEnvDefaults(t *testing.T) {
	isolateTmpAliasBase(t)
	base := t.TempDir()
	cacheRoot := filepath.Join(base, "data root $x & (cache) it's")
	if err := os.MkdirAll(cacheRoot, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	root := t.TempDir()
	h := newTestHarness(t, func(p *Policy) {
		p.WorktreeRoot = root
		p.ToolCacheRoot = cacheRoot
	})
	t.Cleanup(func() { _ = h.runner.Close() })

	env := envValues(t, h.runner.buildEnv(nil))
	leaves := h.runner.cache.leaves
	alias := env["TMPDIR"]
	if !filepath.IsAbs(alias) {
		t.Errorf("TMPDIR alias %q is not absolute", alias)
	}
	if parent := filepath.Base(filepath.Dir(alias)); parent != tmpAliasParentPrefix(os.Getuid()) {
		t.Errorf("TMPDIR alias parent = %q, want %q", parent, tmpAliasParentPrefix(os.Getuid()))
	}
	if name := filepath.Base(alias); len(name) != 12 {
		t.Errorf("TMPDIR alias entry = %q, want a 12 character name", name)
	}
	resolved, err := filepath.EvalSymlinks(alias)
	if err != nil {
		t.Fatalf("EvalSymlinks(TMPDIR): %v", err)
	}
	if resolved != leaves["tmp"] {
		t.Errorf("TMPDIR resolves to %q, want %q", resolved, leaves["tmp"])
	}
	// The production alias base /tmp keeps TMPDIR short enough for unix
	// socket paths even after a nested build or test temp directory.
	productionAlias := filepath.Join(defaultTmpAliasBaseDir, tmpAliasParentPrefix(os.Getuid()), tmpAliasEntryName(leaves["tmp"]))
	if len(productionAlias) > 32 {
		t.Errorf("production TMPDIR alias %q is %d bytes, want at most 32", productionAlias, len(productionAlias))
	}
	if len(filepath.Join(productionAlias, "s")) > 104 {
		t.Errorf("socket below production TMPDIR alias %q exceeds the macOS 104 byte unix socket path limit", productionAlias)
	}
}

func TestDarwinRunnerCloseRemovesTmpAlias(t *testing.T) {
	isolateTmpAliasBase(t)
	newRunner := func(t *testing.T, root, spill, cacheRoot string) *Runner {
		t.Helper()
		runner, err := NewRunner(Config{Policy: Policy{
			Role:           RoleWorker,
			WorktreeRoot:   root,
			ScopePaths:     []string{"**"},
			AllowedPresets: []string{"true"},
			SpillDir:       spill,
			ToolCacheRoot:  cacheRoot,
		}})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}
		t.Cleanup(func() { _ = runner.Close() })
		return runner
	}

	t.Run("last close removes alias", func(t *testing.T) {
		runner := newRunner(t, t.TempDir(), t.TempDir(), t.TempDir())
		alias := runner.cache.tmpAlias
		if alias == "" {
			t.Fatal("tmp alias was not prepared")
		}
		parent := filepath.Dir(alias)
		record := filepath.Join(runner.cache.projectDir, toolCacheTmpAliasName)
		tmpLeaf := runner.cache.leaves["tmp"]
		if err := runner.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		for _, path := range []string{alias, parent, record} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%q still exists after Close: %v", path, err)
			}
		}
		if info, err := os.Stat(tmpLeaf); err != nil || !info.IsDir() {
			t.Errorf("tmp cache leaf was touched: info=%v err=%v", info, err)
		}
	})

	t.Run("active runner keeps alias until last close", func(t *testing.T) {
		cacheRoot := t.TempDir()
		root := t.TempDir()
		spill := t.TempDir()
		first := newRunner(t, root, spill, cacheRoot)
		alias := first.cache.tmpAlias
		if alias == "" {
			t.Fatal("tmp alias was not prepared")
		}
		parent := filepath.Dir(alias)
		record := filepath.Join(first.cache.projectDir, toolCacheTmpAliasName)
		second := newRunner(t, root, spill, cacheRoot)
		if second.cache.tmpAlias != alias {
			t.Fatalf("second runner alias = %q, want %q", second.cache.tmpAlias, alias)
		}
		if err := first.Close(); err != nil {
			t.Fatalf("first Close: %v", err)
		}
		if info, err := os.Lstat(alias); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("alias was removed while another runner is active: info=%v err=%v", info, err)
		}
		if err := second.cache.verify(); err != nil {
			t.Fatalf("active runner verify after peer close: %v", err)
		}
		if err := second.Close(); err != nil {
			t.Fatalf("second Close: %v", err)
		}
		for _, path := range []string{alias, parent, record} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%q still exists after last Close: %v", path, err)
			}
		}
	})
}

func TestDarwinTmpAliasRecordIsNotFollowedLink(t *testing.T) {
	isolateTmpAliasBase(t)
	cacheRoot := t.TempDir()
	root := t.TempDir()
	h := newTestHarness(t, func(p *Policy) {
		p.WorktreeRoot = root
		p.ToolCacheRoot = cacheRoot
	})
	t.Cleanup(func() { _ = h.runner.Close() })
	record := filepath.Join(h.runner.cache.projectDir, toolCacheTmpAliasName)
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, record); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(record) })
	if _, err := prepareToolCacheTmpAlias(h.runner.cache.projectDir, h.runner.cache.leaves["tmp"]); !errors.Is(err, ErrToolCacheUnsafe) {
		t.Fatalf("prepareToolCacheTmpAlias symlinked record error = %v, want ErrToolCacheUnsafe", err)
	}
	data, err := os.ReadFile(victim)
	if err != nil || string(data) != "keep" {
		t.Fatalf("symlinked alias record target was modified: %q, %v", string(data), err)
	}
}

// TestDarwinTmpAliasFallsBackToWritableBase pins the portable fallback: when the
// primary alias base (/tmp in production) cannot be written, the runner must
// create the short TMPDIR symlink below the next writable base instead of
// failing every command.
func TestDarwinTmpAliasFallsBackToWritableBase(t *testing.T) {
	primary := t.TempDir()
	if err := os.Chmod(primary, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(primary, 0o700) })
	fallback := t.TempDir()
	previousBase := tmpAliasBaseDir
	previousFallback := tmpAliasFallbackBaseDir
	tmpAliasBaseDir = primary
	tmpAliasFallbackBaseDir = fallback
	t.Cleanup(func() {
		tmpAliasBaseDir = previousBase
		tmpAliasFallbackBaseDir = previousFallback
	})

	cacheRoot := t.TempDir()
	root := t.TempDir()
	h := newTestHarness(t, func(p *Policy) {
		p.WorktreeRoot = root
		p.ToolCacheRoot = cacheRoot
	})
	t.Cleanup(func() { _ = h.runner.Close() })

	alias := h.runner.cache.tmpAlias
	if alias == "" {
		t.Fatal("tmp alias was not prepared")
	}
	wantParent := filepath.Join(fallback, tmpAliasParentPrefix(os.Getuid()))
	if got := filepath.Dir(alias); got != wantParent {
		t.Fatalf("tmp alias parent = %q, want the fallback base %q", got, wantParent)
	}
	if !validToolCacheTmpAlias(h.runner.cache.projectDir, alias) {
		t.Fatalf("fallback tmp alias %q is not accepted as valid", alias)
	}
	env := envValues(t, h.runner.buildEnv(nil))
	if env["TMPDIR"] != alias {
		t.Fatalf("TMPDIR = %q, want alias %q", env["TMPDIR"], alias)
	}
	if resolved, err := filepath.EvalSymlinks(alias); err != nil || resolved != h.runner.cache.leaves["tmp"] {
		t.Fatalf("tmp alias resolves to %q, %v; want %q", resolved, err, h.runner.cache.leaves["tmp"])
	}

	// A recorded alias below the fallback base is reused instead of recreated.
	again, err := prepareToolCacheTmpAlias(h.runner.cache.projectDir, h.runner.cache.leaves["tmp"])
	if err != nil {
		t.Fatalf("prepareToolCacheTmpAlias again: %v", err)
	}
	if again != alias {
		t.Fatalf("recorded fallback alias was not reused: got %q, want %q", again, alias)
	}
}

func TestDarwinTmpAliasNameUsesHash(t *testing.T) {
	name := tmpAliasEntryName("/private/tmp/project/cache/tmp")
	if len(name) != 12 {
		t.Fatalf("tmpAliasEntryName length = %d, want 12", len(name))
	}
	if other := tmpAliasEntryName("/private/tmp/other/cache/tmp"); other == name {
		t.Fatalf("distinct tmp dirs share alias name %q", name)
	}
	if prefix := fmt.Sprintf("wb%d", os.Getuid()); tmpAliasParentPrefix(os.Getuid()) != prefix {
		t.Fatalf("tmpAliasParentPrefix = %q, want %q", tmpAliasParentPrefix(os.Getuid()), prefix)
	}
}
