package plugins

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// projectPluginRoot returns the plugins directory of a test workspace.
func projectPluginRoot(projectPath string) string {
	return ProjectPluginsDir(projectPath)
}

// TestDiscovererFindsUserAndProjectPlugins covers both roots, the trust gate,
// and the rejection of a malformed descriptor.
func TestDiscovererFindsUserAndProjectPlugins(t *testing.T) {
	userRoot := t.TempDir()
	writePlugin(t, userRoot, "com.example.hello", sobekManifest, helloPluginFiles())
	writePlugin(t, userRoot, "com.example.broken", "id = \"com.example.broken\"\nname = \"Broken\"\n", nil)

	projectPath := t.TempDir()
	projectRoot := projectPluginRoot(projectPath)
	writePlugin(t, projectRoot, "com.example.project", strings.Replace(minimalSobekManifest, "com.example.min", "com.example.project", 1), nil)

	sink := &recordingSink{}
	auditor := NewAuditor(sink)
	discoverer := &Discoverer{UserRoot: userRoot, ProjectPath: projectPath, Trust: NewTrustStore(), Auditor: auditor}

	result, err := discoverer.Discover(context.Background())
	if err != nil {
		t.Fatalf("Discover() error = %v", err)
	}
	if len(result.Plugins) != 2 {
		t.Fatalf("plugins = %+v, want 2", result.Plugins)
	}
	if result.Plugins[0].ID != "com.example.hello" || result.Plugins[0].Source != SourceUser || !result.Plugins[0].Trusted {
		t.Fatalf("first plugin = %+v", result.Plugins[0])
	}
	if result.Plugins[1].ID != "com.example.project" || result.Plugins[1].Source != SourceProject || result.Plugins[1].Trusted {
		t.Fatalf("project plugin must be untrusted by default: %+v", result.Plugins[1])
	}
	if len(result.Rejected) != 1 {
		t.Fatalf("rejected = %+v, want 1", result.Rejected)
	}
	rejection := result.Rejected[0]
	if rejection.ID != "com.example.broken" || !errors.Is(rejection.Err, ErrInvalidManifest) {
		t.Fatalf("rejection = %+v", rejection)
	}
	if sink.Count(EventPluginDiscovered) != 2 {
		t.Fatalf("discovered events = %v, want 2", sink.Kinds())
	}
	if sink.Count(EventPluginRejected) != 1 {
		t.Fatalf("rejected events = %v, want 1", sink.Kinds())
	}
	if payloads := sink.Payloads(t, EventPluginDiscovered); payloads[0]["pluginId"] != "com.example.hello" {
		t.Fatalf("discovered payload = %+v", payloads)
	}
}

// TestDiscovererTrustsProjectPluginsAfterApproval proves an explicit workspace
// approval is the only way a project plugin becomes loadable.
func TestDiscovererTrustsProjectPluginsAfterApproval(t *testing.T) {
	userRoot := t.TempDir()
	projectPath := t.TempDir()
	writePlugin(t, projectPluginRoot(projectPath), "com.example.project",
		strings.Replace(minimalSobekManifest, "com.example.min", "com.example.project", 1), nil)

	trust := NewTrustStore()
	discoverer := &Discoverer{UserRoot: userRoot, ProjectPath: projectPath, Trust: trust}
	if err := trust.ApproveWorkspace(projectPath); err != nil {
		t.Fatalf("ApproveWorkspace() error = %v", err)
	}
	result, err := discoverer.Discover(context.Background())
	if err != nil {
		t.Fatalf("Discover() error = %v", err)
	}
	if len(result.Plugins) != 1 || !result.Plugins[0].Trusted {
		t.Fatalf("plugins = %+v, want one trusted plugin", result.Plugins)
	}
	if err := trust.RevokeWorkspace(projectPath); err != nil {
		t.Fatalf("RevokeWorkspace() error = %v", err)
	}
	result, err = discoverer.Discover(context.Background())
	if err != nil {
		t.Fatalf("Discover() error = %v", err)
	}
	if len(result.Plugins) != 1 || result.Plugins[0].Trusted {
		t.Fatalf("plugins after revoke = %+v, want one untrusted plugin", result.Plugins)
	}
}

// TestDiscovererRejectsUnsafeDirectories covers symlinked plugin directories,
// directory name mismatches, and duplicate ids across roots.
func TestDiscovererRejectsUnsafeDirectories(t *testing.T) {
	t.Run("symlinked plugin directory", func(t *testing.T) {
		userRoot := t.TempDir()
		target := writePlugin(t, t.TempDir(), "com.example.hello", sobekManifest, helloPluginFiles())
		if err := os.Symlink(target, filepath.Join(userRoot, "com.example.hello")); err != nil {
			t.Fatalf("creating symlink: %v", err)
		}
		result, err := (&Discoverer{UserRoot: userRoot}).Discover(context.Background())
		if err != nil {
			t.Fatalf("Discover() error = %v", err)
		}
		if len(result.Plugins) != 0 {
			t.Fatalf("plugins = %+v, want none", result.Plugins)
		}
		if len(result.Rejected) != 1 || !strings.Contains(result.Rejected[0].Reason, "symlink") {
			t.Fatalf("rejected = %+v", result.Rejected)
		}
	})

	t.Run("directory name mismatch", func(t *testing.T) {
		userRoot := t.TempDir()
		writePlugin(t, userRoot, "com.example.other", minimalSobekManifest, nil)
		result, err := (&Discoverer{UserRoot: userRoot}).Discover(context.Background())
		if err != nil {
			t.Fatalf("Discover() error = %v", err)
		}
		if len(result.Plugins) != 0 || len(result.Rejected) != 1 {
			t.Fatalf("result = %+v, want one rejection", result)
		}
		if !strings.Contains(result.Rejected[0].Reason, "does not match manifest id") {
			t.Fatalf("rejection = %+v", result.Rejected[0])
		}
	})

	t.Run("duplicate id across roots", func(t *testing.T) {
		userRoot := t.TempDir()
		projectPath := t.TempDir()
		writePlugin(t, userRoot, "com.example.min", minimalSobekManifest, nil)
		writePlugin(t, projectPluginRoot(projectPath), "com.example.min", minimalSobekManifest, nil)
		trust := NewTrustStore()
		if err := trust.ApproveWorkspace(projectPath); err != nil {
			t.Fatalf("ApproveWorkspace() error = %v", err)
		}
		result, err := (&Discoverer{UserRoot: userRoot, ProjectPath: projectPath, Trust: trust}).Discover(context.Background())
		if err != nil {
			t.Fatalf("Discover() error = %v", err)
		}
		if len(result.Plugins) != 1 || result.Plugins[0].Source != SourceUser {
			t.Fatalf("plugins = %+v, want only the user plugin", result.Plugins)
		}
		if len(result.Rejected) != 1 || !errors.Is(result.Rejected[0].Err, ErrRegistryConflict) {
			t.Fatalf("rejected = %+v", result.Rejected)
		}
	})

	t.Run("stray file is ignored", func(t *testing.T) {
		userRoot := t.TempDir()
		writeTestFile(t, filepath.Join(userRoot, "README.md"), "not a plugin")
		result, err := (&Discoverer{UserRoot: userRoot}).Discover(context.Background())
		if err != nil {
			t.Fatalf("Discover() error = %v", err)
		}
		if len(result.Plugins) != 0 || len(result.Rejected) != 0 {
			t.Fatalf("result = %+v, want empty", result)
		}
	})

	t.Run("missing root is not an error", func(t *testing.T) {
		result, err := (&Discoverer{UserRoot: filepath.Join(t.TempDir(), "absent")}).Discover(context.Background())
		if err != nil {
			t.Fatalf("Discover() error = %v", err)
		}
		if len(result.Plugins) != 0 || len(result.Rejected) != 0 {
			t.Fatalf("result = %+v, want empty", result)
		}
	})
}

// TestDiscovererHonorsContextCancellation proves a cancelled scan stops.
func TestDiscovererHonorsContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (&Discoverer{UserRoot: t.TempDir()}).Discover(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Discover() error = %v, want context.Canceled", err)
	}
}

// TestTrustStorePersistsApprovals covers the trust file round trip, revocation,
// canonical workspace identity, and a damaged store.
func TestTrustStorePersistsApprovals(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "plugin-trust.json")
	projectPath := t.TempDir()

	store, err := LoadTrustStore(path)
	if err != nil {
		t.Fatalf("LoadTrustStore() error = %v", err)
	}
	if store.IsWorkspaceTrusted(projectPath) {
		t.Fatal("a fresh trust store must trust nothing")
	}
	if err := store.ApproveWorkspace(projectPath); err != nil {
		t.Fatalf("ApproveWorkspace() error = %v", err)
	}
	if !store.IsWorkspaceTrusted(projectPath) {
		t.Fatal("approved workspace must be trusted")
	}

	reloaded, err := LoadTrustStore(path)
	if err != nil {
		t.Fatalf("LoadTrustStore() after approval error = %v", err)
	}
	if !reloaded.IsWorkspaceTrusted(projectPath) {
		t.Fatal("approval did not survive a reload")
	}
	workspaces := reloaded.ApprovedWorkspaces()
	if len(workspaces) != 1 {
		t.Fatalf("approved workspaces = %v, want 1", workspaces)
	}

	link := filepath.Join(root, "workspace-link")
	if err := os.Symlink(projectPath, link); err != nil {
		t.Fatalf("creating workspace symlink: %v", err)
	}
	if !reloaded.IsWorkspaceTrusted(link) {
		t.Fatal("a symlinked checkout must resolve to the same trust decision")
	}

	if err := reloaded.RevokeWorkspace(projectPath); err != nil {
		t.Fatalf("RevokeWorkspace() error = %v", err)
	}
	if reloaded.IsWorkspaceTrusted(projectPath) {
		t.Fatal("revoked workspace must not be trusted")
	}
}

// TestTrustStoreRejectsDamagedFile proves a corrupt store widens no trust.
func TestTrustStoreRejectsDamagedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plugin-trust.json")
	writeTestFile(t, path, "{not json")
	if _, err := LoadTrustStore(path); err == nil {
		t.Fatal("LoadTrustStore() = nil error, want a decode failure")
	}
}

// TestNilTrustStoreTrustsNothing guards the default deny.
func TestNilTrustStoreTrustsNothing(t *testing.T) {
	var store *TrustStore
	if store.IsWorkspaceTrusted(t.TempDir()) {
		t.Fatal("a nil trust store must trust nothing")
	}
	if store.IsWorkspaceTrusted("") {
		t.Fatal("an empty workspace must never be trusted")
	}
}
