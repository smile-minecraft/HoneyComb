package dataroot

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestResolveWithoutADataRootSelectsTheZeroLayout(t *testing.T) {
	layout, err := Resolve("")
	if err != nil {
		t.Fatalf("Resolve(\"\") error = %v", err)
	}
	if layout.Configured() {
		t.Fatal("an empty data root reported a configured layout")
	}
	if got := layout.Root(); got != "" {
		t.Fatalf("Root = %q, want empty", got)
	}
	for name, got := range map[string]string{
		"spill":          layout.SpillDir(),
		"sandbox spill":  layout.SandboxSpillDir(),
		"codemode spill": layout.CodemodeSpillDir(),
		"cache":          layout.CacheDir(),
		"worktrees":      layout.WorktreesDir(),
	} {
		if got != "" {
			t.Fatalf("%s directory = %q, want empty for an unconfigured layout", name, got)
		}
	}
	poolDir, err := layout.WorktreePoolDir(filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatalf("WorktreePoolDir error = %v", err)
	}
	if poolDir != "" {
		t.Fatalf("WorktreePoolDir = %q, want empty for an unconfigured layout", poolDir)
	}
}

func TestResolveDerivesEveryDirectoryBelowTheDataRoot(t *testing.T) {
	root := t.TempDir()
	layout, err := Resolve(root)
	if err != nil {
		t.Fatalf("Resolve(%q) error = %v", root, err)
	}
	if !layout.Configured() {
		t.Fatal("a configured data root reported no layout")
	}
	if got := layout.Root(); got != root {
		t.Fatalf("Root = %q, want %q", got, root)
	}
	checks := []struct {
		name string
		got  string
		want string
	}{
		{name: "spill", got: layout.SpillDir(), want: filepath.Join(root, "spill")},
		{name: "sandbox spill", got: layout.SandboxSpillDir(), want: filepath.Join(root, "spill", "sandbox")},
		{name: "codemode spill", got: layout.CodemodeSpillDir(), want: filepath.Join(root, "spill", "codemode")},
		{name: "cache", got: layout.CacheDir(), want: filepath.Join(root, "cache")},
		{name: "worktrees", got: layout.WorktreesDir(), want: filepath.Join(root, "worktrees")},
	}
	for _, check := range checks {
		if check.got != check.want {
			t.Errorf("%s directory = %q, want %q", check.name, check.got, check.want)
		}
	}
	// Resolving creates nothing: the directories appear when a writer needs
	// them, so a read-only probe of a data root leaves no trace.
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read data root: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("Resolve created %d entries in the data root, want none", len(entries))
	}
}

func TestResolveResolvesARelativeDataRoot(t *testing.T) {
	base := t.TempDir()
	absolute := filepath.Join(base, "volume", "data")
	relative, err := filepath.Rel(mustGetwd(t), absolute)
	if err != nil {
		t.Skipf("cannot express %q relative to the working directory: %v", absolute, err)
	}
	layout, err := Resolve(relative)
	if err != nil {
		t.Fatalf("Resolve(%q) error = %v", relative, err)
	}
	if got := layout.Root(); got != absolute {
		t.Fatalf("Root = %q, want the absolute path %q", got, absolute)
	}
	if got := layout.SandboxSpillDir(); got != filepath.Join(absolute, "spill", "sandbox") {
		t.Fatalf("SandboxSpillDir = %q, want it below the absolute root", got)
	}
}

func TestResolveRejectsUnusableDataRoots(t *testing.T) {
	cases := map[string]struct {
		root    string
		wantErr error
	}{
		"filesystem root":    {root: string(filepath.Separator), wantErr: ErrInvalidRoot},
		"control characters": {root: "/tmp/work\x00bee", wantErr: ErrInvalidRoot},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			layout, err := Resolve(testCase.root)
			if !errors.Is(err, testCase.wantErr) {
				t.Fatalf("Resolve(%q) error = %v, want %v", testCase.root, err, testCase.wantErr)
			}
			if layout.Configured() {
				t.Fatalf("Resolve(%q) reported a layout after an error", testCase.root)
			}
		})
	}
}

func TestWorktreePoolDirIsUniquePerRepository(t *testing.T) {
	root := t.TempDir()
	layout, err := Resolve(root)
	if err != nil {
		t.Fatalf("Resolve error = %v", err)
	}
	first := filepath.Join(t.TempDir(), "app")
	second := filepath.Join(t.TempDir(), "nested", "app")

	firstPool, err := layout.WorktreePoolDir(first)
	if err != nil {
		t.Fatalf("WorktreePoolDir(%q) error = %v", first, err)
	}
	secondPool, err := layout.WorktreePoolDir(second)
	if err != nil {
		t.Fatalf("WorktreePoolDir(%q) error = %v", second, err)
	}
	if firstPool == secondPool {
		t.Fatalf("two repositories share the pool directory %q", firstPool)
	}
	for _, pool := range []string{firstPool, secondPool} {
		if filepath.Dir(pool) != layout.WorktreesDir() {
			t.Fatalf("pool directory %q is not below %q", pool, layout.WorktreesDir())
		}
		if base := filepath.Base(pool); !strings.HasPrefix(base, "app-") {
			t.Fatalf("pool directory %q does not start with the repository name", pool)
		}
	}
	if got, want := filepath.Base(firstPool), "app-"+hashPrefix(first); got != want {
		t.Fatalf("pool directory name = %q, want %q", got, want)
	}
	// The same repository always resolves to the same pool, whatever spelling
	// the caller uses.
	same, err := layout.WorktreePoolDir(filepath.Join(first, ".", ""))
	if err != nil {
		t.Fatalf("WorktreePoolDir error = %v", err)
	}
	if same != firstPool {
		t.Fatalf("WorktreePoolDir(%q) = %q, want %q", first, same, firstPool)
	}
}

func TestWorktreePoolDirRejectsAnEmptyRepository(t *testing.T) {
	layout, err := Resolve(t.TempDir())
	if err != nil {
		t.Fatalf("Resolve error = %v", err)
	}
	if _, err := layout.WorktreePoolDir("   "); !errors.Is(err, ErrInvalidRepo) {
		t.Fatalf("WorktreePoolDir(\"\") error = %v, want ErrInvalidRepo", err)
	}
}

func TestResolveRejectsAnUnmountedVolumeOnDarwin(t *testing.T) {
	if runtime.GOOS == "windows" {
		// On Windows a rooted /Volumes path resolves to the current drive,
		// so the macOS absolute path form cannot be exercised there.
		t.Skip("the macOS /Volumes path form is only absolute on Unix hosts")
	}
	volume := filepath.Join(volumesRoot, "workbee-unmounted-test-volume")
	root := filepath.Join(volume, "data")
	layout, err := ResolveWith(root, Options{
		GOOS:          "darwin",
		VolumeMounted: func(string) (bool, error) { return false, nil },
	})
	if !errors.Is(err, ErrVolumeNotMounted) {
		t.Fatalf("ResolveWith(%q) error = %v, want ErrVolumeNotMounted", root, err)
	}
	if !strings.Contains(err.Error(), volume) {
		t.Fatalf("error %q does not name the unmounted volume", err)
	}
	if layout.Configured() {
		t.Fatal("a rejected data root still reported a layout")
	}
	if _, statErr := os.Lstat(volume); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("the rejected data root left %q behind: %v", volume, statErr)
	}
}

func TestResolveAcceptsAMountedVolumeOnDarwin(t *testing.T) {
	if runtime.GOOS == "windows" {
		// On Windows a rooted /Volumes path resolves to the current drive,
		// so the macOS absolute path form cannot be exercised there.
		t.Skip("the macOS /Volumes path form is only absolute on Unix hosts")
	}
	volume := filepath.Join(volumesRoot, "workbee-mounted-test-volume")
	var probed string
	layout, err := ResolveWith(filepath.Join(volume, "data"), Options{
		GOOS: "darwin",
		VolumeMounted: func(path string) (bool, error) {
			probed = path
			return true, nil
		},
	})
	if err != nil {
		t.Fatalf("ResolveWith error = %v", err)
	}
	if probed != volume {
		t.Fatalf("probed %q, want the volume directory %q", probed, volume)
	}
	if got := layout.SandboxSpillDir(); got != filepath.Join(volume, "data", "spill", "sandbox") {
		t.Fatalf("SandboxSpillDir = %q, want it below the mounted volume", got)
	}
}

func TestResolvePropagatesAMountProbeFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		// On Windows a rooted /Volumes path resolves to the current drive,
		// so the macOS absolute path form cannot be exercised there.
		t.Skip("the macOS /Volumes path form is only absolute on Unix hosts")
	}
	probeErr := errors.New("stat failed")
	_, err := ResolveWith(filepath.Join(volumesRoot, "workbee-probe-error", "data"), Options{
		GOOS:          "darwin",
		VolumeMounted: func(string) (bool, error) { return false, probeErr },
	})
	if !errors.Is(err, ErrVolumeNotMounted) {
		t.Fatalf("ResolveWith error = %v, want ErrVolumeNotMounted", err)
	}
	if !errors.Is(err, probeErr) {
		t.Fatalf("error %v does not carry the probe failure", err)
	}
}

func TestResolveSkipsTheVolumeGuardOffDarwin(t *testing.T) {
	layout, err := ResolveWith(filepath.Join(volumesRoot, "workbee-other-host", "data"), Options{
		GOOS: "linux",
		VolumeMounted: func(path string) (bool, error) {
			t.Errorf("probed %q, want no probe outside darwin", path)
			return false, nil
		},
	})
	if err != nil {
		t.Fatalf("ResolveWith error = %v", err)
	}
	if !layout.Configured() {
		t.Fatal("ResolveWith reported no layout for a valid root")
	}
}

func TestResolveOnlyGuardsNamedVolumes(t *testing.T) {
	probe := func(path string) (bool, error) {
		t.Errorf("probed %q, want no probe for a path outside a named volume", path)
		return false, nil
	}
	for _, root := range []string{volumesRoot, volumesRoot + "X", "/private" + volumesRoot + "/name/data"} {
		if _, err := ResolveWith(root, Options{GOOS: "darwin", VolumeMounted: probe}); err != nil {
			t.Fatalf("ResolveWith(%q) error = %v, want no volume guard", root, err)
		}
	}
}

func TestDefaultVolumeMountedComparesDeviceIDs(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the /Volumes mount table only exists on darwin")
	}
	mounted, err := defaultVolumeMounted(volumesRoot)
	if err != nil {
		t.Fatalf("defaultVolumeMounted(%q) error = %v", volumesRoot, err)
	}
	if mounted {
		t.Fatal("the mount table directory itself was reported as a mounted volume")
	}
	mounted, err = defaultVolumeMounted(filepath.Join(t.TempDir(), "missing-volume"))
	if err != nil {
		t.Fatalf("defaultVolumeMounted on a missing directory error = %v", err)
	}
	if mounted {
		t.Fatal("a missing volume directory was reported as mounted")
	}
}

// hashPrefix reports the pool hash prefix of a repository path.
func hashPrefix(repoRoot string) string {
	sum := sha256.Sum256([]byte(repoRoot))
	return hex.EncodeToString(sum[:])[:poolHashBytes]
}

// mustGetwd reports the working directory of the test process.
func mustGetwd(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	return dir
}
