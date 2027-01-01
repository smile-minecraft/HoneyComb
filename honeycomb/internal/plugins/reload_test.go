package plugins

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// reloadFixture is one host over temp roots with an approval store, so a test can
// reload a plugin and inspect its generations.
type reloadFixture struct {
	Host        *Host
	Sink        *recordingSink
	UserRoot    string
	ProjectPath string
	Approvals   *ApprovalStore
}

func newReloadFixture(t *testing.T) *reloadFixture {
	t.Helper()
	fixture := &reloadFixture{
		Sink:        &recordingSink{},
		UserRoot:    t.TempDir(),
		ProjectPath: t.TempDir(),
		Approvals:   NewApprovalStore(),
	}
	host, err := NewHost(Options{
		UserRoot:    fixture.UserRoot,
		ProjectPath: fixture.ProjectPath,
		Trust:       NewTrustStore(),
		Sink:        fixture.Sink,
		Sandbox:     SandboxLimits{Timeout: 3 * time.Second},
		Process:     fastProcessLimits(ProcessTransportStdio),
		Approvals:   fixture.Approvals,
	})
	if err != nil {
		t.Fatalf("NewHost() error = %v", err)
	}
	fixture.Host = host
	t.Cleanup(func() { _ = host.Close(context.Background()) })
	return fixture
}

// currentGeneration reports the generation a plugin is serving with.
func currentGeneration(t *testing.T, host *Host, id string) *generation {
	t.Helper()
	host.mu.Lock()
	defer host.mu.Unlock()
	current, ok := host.generations[id]
	if !ok {
		t.Fatalf("plugin %s has no generation", id)
	}
	return current
}

// bindingOf reports the binding the host computed for one loaded plugin.
func bindingOf(t *testing.T, host *Host, id string) PluginBinding {
	t.Helper()
	binding, err := host.Binding(id)
	if err != nil {
		t.Fatalf("Binding(%s) error = %v", id, err)
	}
	return binding
}

// A reload of an embedded sobek plugin serves the new script from a new
// generation, and the generation it replaced stops.
func TestReloadSobekPluginServesANewGeneration(t *testing.T) {
	fixture := newReloadFixture(t)
	writeSobekPlugin(t, fixture.UserRoot, "com.example.hello", "")
	ctx := context.Background()
	if _, err := fixture.Host.LoadAll(ctx); err != nil {
		t.Fatalf("LoadAll() error = %v", err)
	}
	if err := fixture.Host.Enable(ctx, "com.example.hello"); err != nil {
		t.Fatalf("Enable() error = %v", err)
	}
	before := currentGeneration(t, fixture.Host, "com.example.hello")

	report, err := fixture.Host.Reload(ctx, "com.example.hello")
	if err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	if report.Generation <= before.ID() {
		t.Fatalf("generation = %d, want a newer one than %d", report.Generation, before.ID())
	}
	if !report.WasEnabled || !report.Restarted {
		t.Fatalf("report = %+v, want the running plugin restarted", report)
	}
	if fixture.Host.Generation("com.example.hello") != report.Generation {
		t.Fatalf("host generation = %d, want %d", fixture.Host.Generation("com.example.hello"), report.Generation)
	}
	if before.Active() {
		t.Fatal("the generation that was replaced is still active")
	}
	if err := before.Context().Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("retired generation context error = %v, want context.Canceled", err)
	}
	// The reloaded plugin still serves its command, from the new generation.
	if _, err := fixture.Host.InvokeCommand(ctx, "hello.greet", nil); err != nil {
		t.Fatalf("InvokeCommand() after reload error = %v", err)
	}
}

// A callback of a retired generation cannot derive a usable context, so it stops
// instead of writing into the generation that replaced it.
func TestRetiredGenerationDerivesACancelledContext(t *testing.T) {
	fixture := newReloadFixture(t)
	writeSobekPlugin(t, fixture.UserRoot, "com.example.hello", "")
	ctx := context.Background()
	if _, err := fixture.Host.LoadAll(ctx); err != nil {
		t.Fatalf("LoadAll() error = %v", err)
	}
	if err := fixture.Host.Enable(ctx, "com.example.hello"); err != nil {
		t.Fatalf("Enable() error = %v", err)
	}
	retired := currentGeneration(t, fixture.Host, "com.example.hello")
	if _, err := fixture.Host.Reload(ctx, "com.example.hello"); err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	derived, release := retired.Derive(ctx)
	defer release()
	if err := derived.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("derived context error = %v, want context.Canceled for a retired generation", err)
	}
	// The generation that serves now derives a context that is still live.
	live := currentGeneration(t, fixture.Host, "com.example.hello")
	liveCtx, liveRelease := live.Derive(ctx)
	defer liveRelease()
	if err := liveCtx.Err(); err != nil {
		t.Fatalf("live generation context error = %v, want nil", err)
	}
}

// A reload of a plugin that changed its script picks the change up: the files are
// hashed again, so the new binding is the one the plugin carries now.
func TestReloadPicksUpAChangedScript(t *testing.T) {
	fixture := newReloadFixture(t)
	dir := writeSobekPlugin(t, fixture.UserRoot, "com.example.hello", "")
	ctx := context.Background()
	if _, err := fixture.Host.LoadAll(ctx); err != nil {
		t.Fatalf("LoadAll() error = %v", err)
	}
	if err := fixture.Host.Enable(ctx, "com.example.hello"); err != nil {
		t.Fatalf("Enable() error = %v", err)
	}
	beforeBinding := bindingOf(t, fixture.Host, "com.example.hello")

	script, err := os.ReadFile(filepath.Join(dir, "main.js"))
	if err != nil {
		t.Fatalf("reading the plugin script: %v", err)
	}
	// The renewed script answers with a different greeting.
	updated := strings.Replace(string(script), "hello", "hello again", 1)
	if err := os.WriteFile(filepath.Join(dir, "main.js"), []byte(updated), 0o600); err != nil {
		t.Fatalf("rewriting the plugin script: %v", err)
	}
	report, err := fixture.Host.Reload(ctx, "com.example.hello")
	if err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	if report.Binding.FileHash == beforeBinding.FileHash {
		t.Fatal("the file hash did not change although the script did")
	}
	if report.Binding.Digest == beforeBinding.Digest {
		t.Fatal("the binding digest did not change although the script did")
	}
}

// A workspace plugin needs a confirmation of the exact binding it carries, so a
// file that changed or a permission set that grew is reloaded only after a new
// approval.
func TestReloadWorkspacePluginNeedsAConfirmationOfItsBinding(t *testing.T) {
	fixture := newReloadFixture(t)
	dir := writeSobekPlugin(t, projectPluginRoot(fixture.ProjectPath), "com.example.hello", "")
	ctx := context.Background()
	if err := fixture.Host.ApproveWorkspace(ctx, fixture.ProjectPath); err != nil {
		t.Fatalf("ApproveWorkspace() error = %v", err)
	}
	if _, err := fixture.Host.LoadAll(ctx); err != nil {
		t.Fatalf("LoadAll() error = %v", err)
	}
	if err := fixture.Host.Enable(ctx, "com.example.hello"); err != nil {
		t.Fatalf("Enable() error = %v", err)
	}

	if _, err := fixture.Host.Reload(ctx, "com.example.hello"); !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("Reload() of an unapproved workspace plugin error = %v, want ErrNeedsApproval", err)
	}
	binding := bindingOf(t, fixture.Host, "com.example.hello")
	if err := fixture.Approvals.Approve(binding); err != nil {
		t.Fatalf("Approve() error = %v", err)
	}
	if _, err := fixture.Host.Reload(ctx, "com.example.hello"); err != nil {
		t.Fatalf("Reload() of an approved workspace plugin error = %v", err)
	}

	// The same plugin with one more permission is a different binding, so the
	// approval of the earlier version does not carry over.
	manifestText, err := os.ReadFile(filepath.Join(dir, "plugin.toml"))
	if err != nil {
		t.Fatalf("reading the plugin manifest: %v", err)
	}
	widened := strings.Replace(string(manifestText), "network = [\"api.example.com\"]", "network = [\"api.example.com\", \"evil.example.com\"]", 1)
	if widened == string(manifestText) {
		t.Fatalf("the manifest fixture did not carry the permission this test widens: %s", manifestText)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.toml"), []byte(widened), 0o600); err != nil {
		t.Fatalf("rewriting the plugin manifest: %v", err)
	}
	_, err = fixture.Host.Reload(ctx, "com.example.hello")
	if !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("Reload() after the permission set grew error = %v, want ErrNeedsApproval", err)
	}
	// A script edited without any change to the manifest also needs a new
	// approval, because the files are part of the binding.
	if err := fixture.Approvals.Approve(bindingOf(t, fixture.Host, "com.example.hello")); err != nil {
		t.Fatalf("Approve() after the manifest change error = %v", err)
	}
	if _, err := fixture.Host.Reload(ctx, "com.example.hello"); err != nil {
		t.Fatalf("Reload() of the newly approved binding error = %v", err)
	}
	script, err := os.ReadFile(filepath.Join(dir, "main.js"))
	if err != nil {
		t.Fatalf("reading the plugin script: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.js"), append(script, []byte("\n// edited\n")...), 0o600); err != nil {
		t.Fatalf("rewriting the plugin script: %v", err)
	}
	if _, err := fixture.Host.Reload(ctx, "com.example.hello"); !errors.Is(err, ErrNeedsApproval) {
		t.Fatalf("Reload() after an edit error = %v, want ErrNeedsApproval", err)
	}
}

// An out-of-process plugin is a singleton: it is stopped first and started again
// only after it stopped, so the reload never runs two processes of one plugin.
func TestReloadProcessPluginStopsThenStartsAgain(t *testing.T) {
	fixture := newReloadFixture(t)
	writeProcessPluginIn(t, fixture.UserRoot, "com.example.proc", processBehavior{Mode: "serve"})
	ctx := context.Background()
	if _, err := fixture.Host.LoadAll(ctx); err != nil {
		t.Fatalf("LoadAll() error = %v", err)
	}
	if err := fixture.Host.Enable(ctx, "com.example.proc"); err != nil {
		t.Fatalf("Enable() error = %v", err)
	}
	before := currentGeneration(t, fixture.Host, "com.example.proc")
	report, err := fixture.Host.Reload(ctx, "com.example.proc")
	if err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	if !report.Restarted {
		t.Fatalf("report = %+v, want the plugin restarted", report)
	}
	if before.Active() {
		t.Fatal("the generation that was replaced is still active")
	}
	result, err := fixture.Host.InvokeCommand(ctx, "proc.echo", nil)
	if err != nil {
		t.Fatalf("InvokeCommand() after reload error = %v", err)
	}
	if len(result) == 0 {
		t.Fatal("the restarted process plugin answered nothing")
	}
}

// A reload of an unknown plugin refuses instead of leaving a half loaded entry
// behind.
func TestReloadUnknownPluginIsRefused(t *testing.T) {
	fixture := newReloadFixture(t)
	if _, err := fixture.Host.Reload(context.Background(), "com.example.missing"); err == nil {
		t.Fatal("Reload() of an unknown plugin was accepted")
	}
}

// A disabled plugin is reloaded without being started: its new runtime is
// prepared and the plugin stays disabled until it is enabled again.
func TestReloadKeepsADisabledPluginStopped(t *testing.T) {
	fixture := newReloadFixture(t)
	writeSobekPlugin(t, fixture.UserRoot, "com.example.hello", "")
	ctx := context.Background()
	if _, err := fixture.Host.LoadAll(ctx); err != nil {
		t.Fatalf("LoadAll() error = %v", err)
	}
	report, err := fixture.Host.Reload(ctx, "com.example.hello")
	if err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	if report.WasEnabled || report.Restarted {
		t.Fatalf("report = %+v, want a plugin that was not running to stay stopped", report)
	}
	status := statusOf(t, fixture.Host, "com.example.hello")
	if status.State != StateLoaded {
		t.Fatalf("state = %q, want %q", status.State, StateLoaded)
	}
	if _, err := fixture.Host.InvokeCommand(ctx, "hello.greet", nil); !errors.Is(err, ErrHandlerNotFound) {
		t.Fatalf("InvokeCommand() error = %v, want ErrHandlerNotFound for a disabled plugin", err)
	}
}
