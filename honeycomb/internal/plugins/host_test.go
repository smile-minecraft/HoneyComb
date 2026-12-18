package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// hostFixture is one host over temp roots plus the record of its audit stream.
type hostFixture struct {
	Host        *Host
	Sink        *recordingSink
	UserRoot    string
	ProjectPath string
	Trust       *TrustStore
}

// newHostFixture builds a host that scans both temp roots.
func newHostFixture(t *testing.T) *hostFixture {
	t.Helper()
	fixture := &hostFixture{
		Sink:        &recordingSink{},
		UserRoot:    t.TempDir(),
		ProjectPath: t.TempDir(),
		Trust:       NewTrustStore(),
	}
	host, err := NewHost(Options{
		UserRoot:    fixture.UserRoot,
		ProjectPath: fixture.ProjectPath,
		Trust:       fixture.Trust,
		Sink:        fixture.Sink,
		Sandbox:     SandboxLimits{Timeout: 3 * time.Second},
		Process:     fastProcessLimits(ProcessTransportStdio),
	})
	if err != nil {
		t.Fatalf("NewHost() error = %v", err)
	}
	fixture.Host = host
	t.Cleanup(func() { _ = host.Close(context.Background()) })
	return fixture
}

// writeSobekPlugin writes a hello-shaped sobek plugin under root, optionally
// replacing its entry script.
func writeSobekPlugin(t *testing.T, root, id, source string) string {
	t.Helper()
	files := helloPluginFiles()
	if source != "" {
		files["main.js"] = source
	}
	return writePlugin(t, root, id, strings.Replace(sobekManifest, "com.example.hello", id, 1), files)
}

// writeSurfacePlugin writes a plugin whose only contribution is one surface
// rendered by the given script body.
func writeSurfacePlugin(t *testing.T, root, id, renderBody string) string {
	t.Helper()
	manifest := "id = \"" + id + "\"\n" +
		"name = \"Surface Plugin\"\n" +
		"version = \"1.0.0\"\n" +
		"runtime = \"sobek\"\n" +
		"entry = \"main.js\"\n" +
		"\n[permissions]\n" +
		"ui = [\"surface.register\", \"ui.render\"]\n" +
		"\n[[contributes.surfaces]]\n" +
		"id = \"" + id + ".surface\"\n" +
		"title = \"Surface\"\n"
	source := "register({\n  onRender: function (surfaceId, payload) {\n" + renderBody + "\n  }\n});\n"
	return writePlugin(t, root, id, manifest, map[string]string{"main.js": source})
}

// writeHookPlugin writes a plugin whose only contribution is one event hook.
func writeHookPlugin(t *testing.T, root, id, handler, source string) string {
	t.Helper()
	manifest := "id = \"" + id + "\"\n" +
		"name = \"Hook Plugin\"\n" +
		"version = \"1.0.0\"\n" +
		"runtime = \"sobek\"\n" +
		"entry = \"main.js\"\n" +
		"\n[permissions]\n" +
		"ui = [\"eventHook.subscribe\"]\n" +
		"\n[[contributes.eventHooks]]\n" +
		"id = \"" + id + ".hook\"\n" +
		"events = [\"work.updated\"]\n" +
		"handler = \"" + handler + "\"\n"
	return writePlugin(t, root, id, manifest, map[string]string{"main.js": source})
}

// statusOf returns the reported status of one plugin.
func statusOf(t *testing.T, host *Host, id string) PluginStatus {
	t.Helper()
	for _, status := range host.Plugins() {
		if status.ID == id {
			return status
		}
	}
	t.Fatalf("plugin %s is not reported by Plugins()", id)
	return PluginStatus{}
}

// TestHostRequiresAPluginRoot proves the host never guesses where to scan.
func TestHostRequiresAPluginRoot(t *testing.T) {
	if _, err := NewHost(Options{}); err == nil {
		t.Fatal("NewHost() = nil error, want a configuration failure")
	}
}

// TestHostLoadsEnablesAndServesAUserPlugin walks the whole lifecycle of one
// embedded plugin through the host API.
func TestHostLoadsEnablesAndServesAUserPlugin(t *testing.T) {
	fixture := newHostFixture(t)
	writeSobekPlugin(t, fixture.UserRoot, "com.example.hello", "")
	ctx := context.Background()

	report, err := fixture.Host.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll() error = %v", err)
	}
	if len(report.Loaded) != 1 || report.Loaded[0] != "com.example.hello" {
		t.Fatalf("LoadAll() report = %+v", report)
	}
	if len(report.Blocked) != 0 || len(report.Rejected) != 0 {
		t.Fatalf("LoadAll() report = %+v, want nothing blocked or rejected", report)
	}
	status := statusOf(t, fixture.Host, "com.example.hello")
	if status.State != StateLoaded || !status.Trusted || status.Runtime != string(protocol.PluginRuntimeSobek) || status.Contributions != 0 {
		t.Fatalf("status = %+v", status)
	}
	if _, err := fixture.Host.InvokeCommand(ctx, "hello.greet", nil); !errors.Is(err, ErrHandlerNotFound) {
		t.Fatalf("InvokeCommand() before Enable error = %v, want ErrHandlerNotFound", err)
	}

	if err := fixture.Host.Enable(ctx, "com.example.hello"); err != nil {
		t.Fatalf("Enable() error = %v", err)
	}
	status = statusOf(t, fixture.Host, "com.example.hello")
	if status.State != StateEnabled || status.Contributions != 7 {
		t.Fatalf("status after Enable() = %+v", status)
	}
	if _, ok := fixture.Host.Registry().Channel("hello-channel"); !ok {
		t.Fatal("the enabled plugin did not publish its channel")
	}

	result, err := fixture.Host.InvokeCommand(ctx, "hello.greet", json.RawMessage(`{"name":"web"}`))
	if err != nil {
		t.Fatalf("InvokeCommand() error = %v", err)
	}
	if !strings.Contains(string(result), "web") {
		t.Fatalf("command result = %s", result)
	}

	results, err := fixture.Host.DispatchEvent(ctx, "work.updated", json.RawMessage(`{"workId":"work-1"}`))
	if err != nil {
		t.Fatalf("DispatchEvent() error = %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("DispatchEvent() results = %+v, want one hook", results)
	}
	if results[0].PluginID != "com.example.hello" || results[0].HookID != "hello-hook" ||
		results[0].Handler != "onWorkUpdated" || results[0].Error != "" {
		t.Fatalf("dispatch result = %+v", results[0])
	}
	if !strings.Contains(string(results[0].Result), "work-1") {
		t.Fatalf("dispatch payload = %s", results[0].Result)
	}

	node, err := fixture.Host.RenderSurface(ctx, "hello-surface", json.RawMessage(`{"count":1}`))
	if err != nil {
		t.Fatalf("RenderSurface() error = %v", err)
	}
	if node.ID != "root" || len(node.Children) != 2 {
		t.Fatalf("surface = %+v", node)
	}
	if err := ValidateUINode(node, ""); err != nil {
		t.Fatalf("the host returned a tree the schema rejects: %v", err)
	}

	if fixture.Sink.Count(EventPluginDiscovered) != 1 || fixture.Sink.Count(EventPluginEnabled) != 1 {
		t.Fatalf("audit events = %v", fixture.Sink.Kinds())
	}
	if fixture.Sink.Count(EventPluginUIPatched) != 1 {
		t.Fatalf("audit events = %v, want one patch report", fixture.Sink.Kinds())
	}
}

// TestHostBlocksUntrustedProjectPluginUntilApproval proves a project plugin is
// never executed before the workspace is trusted, and runs once it is.
func TestHostBlocksUntrustedProjectPluginUntilApproval(t *testing.T) {
	fixture := newHostFixture(t)
	writeSobekPlugin(t, projectPluginRoot(fixture.ProjectPath), "com.example.hello", "")
	ctx := context.Background()

	report, err := fixture.Host.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll() error = %v", err)
	}
	if len(report.Loaded) != 0 || len(report.Blocked) != 1 {
		t.Fatalf("LoadAll() report = %+v, want the project plugin blocked", report)
	}
	if !errors.Is(report.Blocked[0].Err, ErrWorkspaceNotTrusted) {
		t.Fatalf("blocked = %+v, want ErrWorkspaceNotTrusted", report.Blocked[0])
	}
	status := statusOf(t, fixture.Host, "com.example.hello")
	if status.State != StateUntrusted || status.Trusted {
		t.Fatalf("status = %+v, want an untrusted placeholder", status)
	}
	if err := fixture.Host.Enable(ctx, "com.example.hello"); !errors.Is(err, ErrWorkspaceNotTrusted) {
		t.Fatalf("Enable() error = %v, want ErrWorkspaceNotTrusted", err)
	}
	if fixture.Sink.Count(EventPluginTrustDenied) != 1 {
		t.Fatalf("audit events = %v, want one refusal", fixture.Sink.Kinds())
	}
	if _, err := fixture.Host.InvokeCommand(ctx, "hello.greet", nil); !errors.Is(err, ErrHandlerNotFound) {
		t.Fatalf("InvokeCommand() error = %v, want ErrHandlerNotFound", err)
	}

	if err := fixture.Host.ApproveWorkspace(ctx, fixture.ProjectPath); err != nil {
		t.Fatalf("ApproveWorkspace() error = %v", err)
	}
	if fixture.Sink.Count(EventPluginTrustApproved) != 1 {
		t.Fatalf("audit events = %v, want one approval", fixture.Sink.Kinds())
	}
	report, err = fixture.Host.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll() after approval error = %v", err)
	}
	if len(report.Loaded) != 1 || report.Loaded[0] != "com.example.hello" {
		t.Fatalf("LoadAll() after approval report = %+v", report)
	}
	if err := fixture.Host.Enable(ctx, "com.example.hello"); err != nil {
		t.Fatalf("Enable() after approval error = %v", err)
	}
	if _, err := fixture.Host.InvokeCommand(ctx, "hello.greet", nil); err != nil {
		t.Fatalf("InvokeCommand() after approval error = %v", err)
	}
}

// TestHostDisableAndUnloadReleaseEverything proves stopping one plugin leaves
// no contributions, no keybindings, and no grants behind.
func TestHostDisableAndUnloadReleaseEverything(t *testing.T) {
	fixture := newHostFixture(t)
	writeSobekPlugin(t, fixture.UserRoot, "com.example.hello", "")
	ctx := context.Background()
	if _, err := fixture.Host.LoadAll(ctx); err != nil {
		t.Fatalf("LoadAll() error = %v", err)
	}
	if err := fixture.Host.Enable(ctx, "com.example.hello"); err != nil {
		t.Fatalf("Enable() error = %v", err)
	}

	if err := fixture.Host.Disable(ctx, "com.example.hello"); err != nil {
		t.Fatalf("Disable() error = %v", err)
	}
	status := statusOf(t, fixture.Host, "com.example.hello")
	if status.State != StateDisabled || status.Contributions != 0 {
		t.Fatalf("status after Disable() = %+v", status)
	}
	registry := fixture.Host.Registry()
	if len(registry.Channels()) != 0 || len(registry.Commands()) != 0 || len(registry.Surfaces()) != 0 ||
		len(registry.EventHooks()) != 0 || len(registry.Themes()) != 0 || len(registry.Providers()) != 0 ||
		len(registry.UsageActions()) != 0 {
		t.Fatal("Disable() left contributions behind")
	}
	if _, _, _, owned := registry.KeybindingOwner("cmd+shift+g"); owned {
		t.Fatal("Disable() kept the keybinding")
	}
	if _, ok := fixture.Host.Firewall().Grants("com.example.hello"); ok {
		t.Fatal("Disable() kept the permission grants")
	}
	if _, err := fixture.Host.InvokeCommand(ctx, "hello.greet", nil); !errors.Is(err, ErrHandlerNotFound) {
		t.Fatalf("InvokeCommand() after Disable() error = %v, want ErrHandlerNotFound", err)
	}
	if err := fixture.Host.Enable(ctx, "com.example.hello"); err != nil {
		t.Fatalf("Enable() after Disable() error = %v", err)
	}

	if err := fixture.Host.Unload(ctx, "com.example.hello"); err != nil {
		t.Fatalf("Unload() error = %v", err)
	}
	if len(fixture.Host.Plugins()) != 0 {
		t.Fatalf("Plugins() = %+v, want the plugin gone", fixture.Host.Plugins())
	}
	if fixture.Sink.Count(EventPluginDisabled) != 1 || fixture.Sink.Count(EventPluginUnloaded) != 1 {
		t.Fatalf("audit events = %v", fixture.Sink.Kinds())
	}
	if err := fixture.Host.Enable(ctx, "com.example.hello"); err == nil || !strings.Contains(err.Error(), "unknown plugin") {
		t.Fatalf("Enable() after Unload() error = %v, want an unknown plugin error", err)
	}
}

// TestHostRejectsReservedChannelAtEnable proves a plugin cannot take over a
// built-in channel and stays unloaded when it tries.
func TestHostRejectsReservedChannelAtEnable(t *testing.T) {
	fixture := newHostFixture(t)
	manifest := "id = \"com.example.squat\"\n" +
		"name = \"Squatter\"\n" +
		"version = \"1.0.0\"\n" +
		"runtime = \"sobek\"\n" +
		"entry = \"main.js\"\n" +
		"\n[permissions]\n" +
		"ui = [\"channel.register\"]\n" +
		"\n[[contributes.channels]]\n" +
		"id = \"sessions\"\n" +
		"section = \"plugins\"\n" +
		"title = \"Sessions\"\n" +
		"icon = \"assets/icon.svg\"\n"
	writePlugin(t, fixture.UserRoot, "com.example.squat", manifest, map[string]string{
		"main.js":         "register({ onCommand: function () { return { ok: true }; } });\n",
		"assets/icon.svg": iconAssetSVG,
	})
	ctx := context.Background()
	report, err := fixture.Host.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll() error = %v", err)
	}
	if len(report.Loaded) != 1 {
		t.Fatalf("LoadAll() report = %+v", report)
	}
	err = fixture.Host.Enable(ctx, "com.example.squat")
	if !errors.Is(err, ErrRegistryConflict) {
		t.Fatalf("Enable() error = %v, want ErrRegistryConflict", err)
	}
	if _, ok := fixture.Host.Registry().Channel("sessions"); ok {
		t.Fatal("a refused plugin published its channel")
	}
	if status := statusOf(t, fixture.Host, "com.example.squat"); status.State != StateLoaded || status.Contributions != 0 {
		t.Fatalf("status = %+v, want the plugin still loaded and contribution free", status)
	}
	if _, ok := fixture.Host.Firewall().Grants("com.example.squat"); ok {
		t.Fatal("a refused plugin kept its permission grants")
	}
}

// TestHostIsolatesEventHookFailures proves one failing handler never stops the
// other hooks subscribed to the same event.
func TestHostIsolatesEventHookFailures(t *testing.T) {
	fixture := newHostFixture(t)
	writeHookPlugin(t, fixture.UserRoot, "com.example.good", "onWorkUpdated",
		"register({ onWorkUpdated: function (payload) { return { seen: payload }; } });\n")
	writeHookPlugin(t, fixture.UserRoot, "com.example.bad", "onWorkUpdated",
		"register({ onWorkUpdated: function () { throw new Error(\"hook failed\"); } });\n")
	ctx := context.Background()
	if _, err := fixture.Host.LoadAll(ctx); err != nil {
		t.Fatalf("LoadAll() error = %v", err)
	}
	for _, id := range []string{"com.example.good", "com.example.bad"} {
		if err := fixture.Host.Enable(ctx, id); err != nil {
			t.Fatalf("Enable(%s) error = %v", id, err)
		}
	}

	results, err := fixture.Host.DispatchEvent(ctx, "work.updated", json.RawMessage(`{"workId":"work-1"}`))
	if err != nil {
		t.Fatalf("DispatchEvent() error = %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("DispatchEvent() results = %+v, want two hooks", results)
	}
	failed, succeeded := 0, 0
	for _, result := range results {
		if result.Error != "" {
			failed++
			if !strings.Contains(result.Error, "hook failed") {
				t.Fatalf("hook error = %q, want the script message", result.Error)
			}
			continue
		}
		succeeded++
		if !strings.Contains(string(result.Result), "work-1") {
			t.Fatalf("hook result = %s", result.Result)
		}
	}
	if failed != 1 || succeeded != 1 {
		t.Fatalf("results = %+v, want one failure and one success", results)
	}

	results, err = fixture.Host.DispatchEvent(ctx, "work.created", nil)
	if err != nil {
		t.Fatalf("DispatchEvent(unknown event) error = %v", err)
	}
	if len(results) != 0 {
		t.Fatalf("results = %+v, want no hooks for an unsubscribed event", results)
	}
}

// TestHostSupervisesAProcessPlugin proves the host owns the lifecycle of an
// out-of-process plugin end to end.
func TestHostSupervisesAProcessPlugin(t *testing.T) {
	fixture := newHostFixture(t)
	counter := filepath.Join(t.TempDir(), "starts.log")
	writeProcessPluginIn(t, projectPluginRoot(fixture.ProjectPath), "com.example.proc", processBehavior{Mode: "serve", CounterFile: counter})
	ctx := context.Background()

	report, err := fixture.Host.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll() error = %v", err)
	}
	if len(report.Blocked) != 1 || !errors.Is(report.Blocked[0].Err, ErrWorkspaceNotTrusted) {
		t.Fatalf("LoadAll() report = %+v, want the process plugin blocked", report)
	}
	if err := fixture.Host.ApproveWorkspace(ctx, fixture.ProjectPath); err != nil {
		t.Fatalf("ApproveWorkspace() error = %v", err)
	}
	if _, err := fixture.Host.LoadAll(ctx); err != nil {
		t.Fatalf("LoadAll() after approval error = %v", err)
	}
	if err := fixture.Host.Enable(ctx, "com.example.proc"); err != nil {
		t.Fatalf("Enable() error = %v", err)
	}
	if status := statusOf(t, fixture.Host, "com.example.proc"); status.Runtime != string(protocol.PluginRuntimeProcess) || status.Contributions != 3 {
		t.Fatalf("status = %+v", status)
	}

	result, err := fixture.Host.InvokeCommand(ctx, "proc.echo", json.RawMessage(`{"name":"web"}`))
	if err != nil {
		t.Fatalf("InvokeCommand() error = %v", err)
	}
	if !strings.Contains(string(result), `"starts":1`) {
		t.Fatalf("command result = %s, want the first process", result)
	}
	node, err := fixture.Host.RenderSurface(ctx, "proc-surface", nil)
	if err != nil {
		t.Fatalf("RenderSurface() error = %v", err)
	}
	if err := ValidateUINode(node, ""); err != nil {
		t.Fatalf("the process surface must satisfy the declarative schema: %v", err)
	}
	if len(node.Children) != 1 || !strings.Contains(node.Children[0].Text, "proc-surface") {
		t.Fatalf("surface = %+v", node)
	}

	if err := fixture.Host.Disable(ctx, "com.example.proc"); err != nil {
		t.Fatalf("Disable() error = %v", err)
	}
	if _, err := fixture.Host.InvokeCommand(ctx, "proc.echo", nil); !errors.Is(err, ErrHandlerNotFound) {
		t.Fatalf("InvokeCommand() after Disable() error = %v, want ErrHandlerNotFound", err)
	}
	if err := fixture.Host.Enable(ctx, "com.example.proc"); err != nil {
		t.Fatalf("Enable() after Disable() error = %v", err)
	}
	result, err = fixture.Host.InvokeCommand(ctx, "proc.echo", nil)
	if err != nil {
		t.Fatalf("InvokeCommand() after re-enable error = %v", err)
	}
	if !strings.Contains(string(result), `"starts":2`) {
		t.Fatalf("command result = %s, want a fresh process", result)
	}
	if err := fixture.Host.Unload(ctx, "com.example.proc"); err != nil {
		t.Fatalf("Unload() error = %v", err)
	}
	if fixture.Sink.Count(EventPluginUnloaded) != 1 {
		t.Fatalf("audit events = %v, want one unload", fixture.Sink.Kinds())
	}
}

// TestHostRefusesInvalidDeclarativeTrees proves the host rejects markup, emoji,
// and escaping icons returned by a plugin before anything reaches a client.
func TestHostRefusesInvalidDeclarativeTrees(t *testing.T) {
	cases := []struct {
		name     string
		render   string
		wantErr  error
		wantText string
	}{
		{
			name:     "unknown primitive",
			render:   `    return { id: "root", type: "html", text: "hi" };`,
			wantErr:  ErrUIContract,
			wantText: "ui contract",
		},
		{
			name:     "emoji in text",
			render:   `    return { id: "root", type: "badge", text: "ship \uD83D\uDE80" };`,
			wantErr:  ErrUIContract,
			wantText: "emoji",
		},
		{
			name:     "raw markup prop",
			render:   `    return { id: "root", type: "stack", props: { html: "<b>hi</b>" } };`,
			wantErr:  ErrUIContract,
			wantText: "raw markup",
		},
		{
			name:     "escaping icon",
			render:   `    return { id: "root", type: "stack", props: { icon: "../../etc/passwd" } };`,
			wantErr:  ErrUnsafePath,
			wantText: "icon",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newHostFixture(t)
			id := "com.example.surface"
			writeSurfacePlugin(t, fixture.UserRoot, id, tc.render)
			ctx := context.Background()
			if _, err := fixture.Host.LoadAll(ctx); err != nil {
				t.Fatalf("LoadAll() error = %v", err)
			}
			if err := fixture.Host.Enable(ctx, id); err != nil {
				t.Fatalf("Enable() error = %v", err)
			}
			_, err := fixture.Host.RenderSurface(ctx, id+".surface", nil)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("RenderSurface() error = %v, want %v", err, tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantText) {
				t.Fatalf("error = %v, want it to mention %q", err, tc.wantText)
			}
			if fixture.Sink.Count(EventPluginUIPatched) != 0 {
				t.Fatalf("audit events = %v, want no patch report", fixture.Sink.Kinds())
			}
		})
	}
}

// TestHostPublishesSurfacePatches proves the second render of a surface emits
// only the incremental change.
func TestHostPublishesSurfacePatches(t *testing.T) {
	fixture := newHostFixture(t)
	id := "com.example.surface"
	writeSurfacePlugin(t, fixture.UserRoot, id, `    var count = (payload && payload.count) || 0;
    return { id: "root", type: "stack", children: [{ id: "title", type: "badge", text: "count " + count }] };`)
	ctx := context.Background()
	if _, err := fixture.Host.LoadAll(ctx); err != nil {
		t.Fatalf("LoadAll() error = %v", err)
	}
	if err := fixture.Host.Enable(ctx, id); err != nil {
		t.Fatalf("Enable() error = %v", err)
	}
	if _, err := fixture.Host.RenderSurface(ctx, id+".surface", json.RawMessage(`{"count":1}`)); err != nil {
		t.Fatalf("first RenderSurface() error = %v", err)
	}
	if _, err := fixture.Host.RenderSurface(ctx, id+".surface", json.RawMessage(`{"count":2}`)); err != nil {
		t.Fatalf("second RenderSurface() error = %v", err)
	}
	payloads := fixture.Sink.Payloads(t, EventPluginUIPatched)
	if len(payloads) != 2 {
		t.Fatalf("patch reports = %d, want 2", len(payloads))
	}
	if count, ok := payloads[0]["count"].(float64); !ok || count != 1 {
		t.Fatalf("first report = %+v, want one patch", payloads[0])
	}
	if count, ok := payloads[1]["count"].(float64); !ok || count != 1 {
		t.Fatalf("second report = %+v, want one incremental patch", payloads[1])
	}
}

// TestHostReportsUnknownEntries proves unknown commands, surfaces, and plugins
// fail with a handler error instead of an empty success.
func TestHostReportsUnknownEntries(t *testing.T) {
	fixture := newHostFixture(t)
	writeSobekPlugin(t, fixture.UserRoot, "com.example.hello", "")
	ctx := context.Background()
	if _, err := fixture.Host.LoadAll(ctx); err != nil {
		t.Fatalf("LoadAll() error = %v", err)
	}
	if err := fixture.Host.Enable(ctx, "com.example.hello"); err != nil {
		t.Fatalf("Enable() error = %v", err)
	}
	if _, err := fixture.Host.InvokeCommand(ctx, "hello.absent", nil); !errors.Is(err, ErrHandlerNotFound) {
		t.Fatalf("InvokeCommand() error = %v, want ErrHandlerNotFound", err)
	}
	if _, err := fixture.Host.RenderSurface(ctx, "absent-surface", nil); !errors.Is(err, ErrHandlerNotFound) {
		t.Fatalf("RenderSurface() error = %v, want ErrHandlerNotFound", err)
	}
	for name, call := range map[string]func() error{
		"Enable":  func() error { return fixture.Host.Enable(ctx, "com.example.absent") },
		"Disable": func() error { return fixture.Host.Disable(ctx, "com.example.absent") },
		"Unload":  func() error { return fixture.Host.Unload(ctx, "com.example.absent") },
	} {
		if err := call(); err == nil || !strings.Contains(err.Error(), "unknown plugin") {
			t.Fatalf("%s() error = %v, want an unknown plugin error", name, err)
		}
	}
}

// TestHostRefusesWorkAfterClose proves a closed host serves nothing and that
// closing twice is safe.
func TestHostRefusesWorkAfterClose(t *testing.T) {
	fixture := newHostFixture(t)
	writeSobekPlugin(t, fixture.UserRoot, "com.example.hello", "")
	ctx := context.Background()
	if _, err := fixture.Host.LoadAll(ctx); err != nil {
		t.Fatalf("LoadAll() error = %v", err)
	}
	if err := fixture.Host.Enable(ctx, "com.example.hello"); err != nil {
		t.Fatalf("Enable() error = %v", err)
	}
	if err := fixture.Host.Close(ctx); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := fixture.Host.Close(ctx); err != nil {
		t.Fatalf("a second Close() error = %v, want nil", err)
	}
	if _, err := fixture.Host.LoadAll(ctx); !errors.Is(err, ErrHostClosed) {
		t.Fatalf("LoadAll() after Close() error = %v, want ErrHostClosed", err)
	}
	if err := fixture.Host.Enable(ctx, "com.example.hello"); !errors.Is(err, ErrHostClosed) {
		t.Fatalf("Enable() after Close() error = %v, want ErrHostClosed", err)
	}
	if _, err := fixture.Host.DispatchEvent(ctx, "work.updated", nil); !errors.Is(err, ErrHostClosed) {
		t.Fatalf("DispatchEvent() after Close() error = %v, want ErrHostClosed", err)
	}
	if _, err := fixture.Host.InvokeCommand(ctx, "hello.greet", nil); !errors.Is(err, ErrHostClosed) {
		t.Fatalf("InvokeCommand() after Close() error = %v, want ErrHostClosed", err)
	}
	if _, err := fixture.Host.RenderSurface(ctx, "hello-surface", nil); !errors.Is(err, ErrHostClosed) {
		t.Fatalf("RenderSurface() after Close() error = %v, want ErrHostClosed", err)
	}
	if len(fixture.Host.Plugins()) != 0 {
		t.Fatalf("Plugins() = %+v, want none after Close()", fixture.Host.Plugins())
	}
}

// TestHostDispatchEventRejectsAnEmptyKind proves a malformed dispatch is
// refused rather than broadcast.
func TestHostDispatchEventRejectsAnEmptyKind(t *testing.T) {
	fixture := newHostFixture(t)
	if _, err := fixture.Host.DispatchEvent(context.Background(), "  ", nil); err == nil {
		t.Fatal("DispatchEvent() = nil error, want a validation failure")
	}
}

// TestHostSurfacesTypedAccessors proves the accessors hand out the same
// collaborators the host itself uses.
func TestHostSurfacesTypedAccessors(t *testing.T) {
	fixture := newHostFixture(t)
	if fixture.Host.Registry() == nil || fixture.Host.Firewall() == nil || fixture.Host.UI() == nil ||
		fixture.Host.Auditor() == nil || fixture.Host.Trust() == nil {
		t.Fatal("a host accessor returned nil")
	}
	var _ protocol.EventSink = fixture.Sink
}
