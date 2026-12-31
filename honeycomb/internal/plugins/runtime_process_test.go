package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// mockPluginBinaryPath is the compiled mock plugin shared by every process
// runtime test.
var mockPluginBinaryPath string

// mockPluginBinaryName is the file name of the mock plugin entry. Windows only
// starts a PE image whose name carries an executable extension.
func mockPluginBinaryName() string {
	if runtime.GOOS == "windows" {
		return "plugin.exe"
	}
	return "plugin"
}

// TestMain builds the mock plugin once so each test only copies a binary.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "honeycomb-mockplugin-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "creating mock plugin directory: %v\n", err)
		os.Exit(1)
	}
	binary := filepath.Join(dir, mockPluginBinaryName())
	build := exec.Command("go", "build", "-o", binary, "./testdata/mockplugin")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "building the mock plugin: %v\n%s\n", err, out)
		_ = os.RemoveAll(dir)
		os.Exit(1)
	}
	mockPluginBinaryPath = binary
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// processManifestTemplate declares a process plugin with one command, one
// event hook, and one surface.
const processManifestTemplate = `id = "com.example.proc"
name = "Process Plugin"
version = "1.0.0"
description = "Serves commands over JSON-RPC"
runtime = "process"
entry = "bin/plugin"

[permissions]
ui = ["command.register", "surface.register", "eventHook.subscribe", "ui.render"]

[[contributes.commands]]
id = "proc.echo"
title = "Echo"

[[contributes.surfaces]]
id = "proc-surface"
title = "Process surface"
icon = "assets/icon.svg"

[[contributes.eventHooks]]
id = "proc-hook"
events = ["work.updated"]
handler = "onWorkUpdated"
`

// processBehavior mirrors the mock plugin behavior file.
type processBehavior struct {
	Mode        string `json:"mode"`
	CounterFile string `json:"counterFile,omitempty"`
}

// processFixture is one temp plugin directory with the mock binary inside.
type processFixture struct {
	Dir      string
	Entry    string
	Manifest protocol.PluginManifest
	Counter  string
}

// writeProcessPlugin copies the mock plugin into a temp plugin directory,
// writes its behavior file, and returns everything a construction needs.
func writeProcessPlugin(t *testing.T, id string, behavior processBehavior) processFixture {
	t.Helper()
	return writeProcessPluginIn(t, t.TempDir(), id, behavior)
}

// writeProcessPluginIn installs the mock plugin under an explicit root so a
// host test can place it in the project or the user plugin directory.
func writeProcessPluginIn(t *testing.T, root, id string, behavior processBehavior) processFixture {
	t.Helper()
	manifestText := strings.Replace(processManifestTemplate, "com.example.proc", id, 1)
	manifestText = strings.ReplaceAll(manifestText, "bin/plugin", "bin/"+mockPluginBinaryName())
	dir := writePlugin(t, root, id, manifestText, map[string]string{
		"assets/icon.svg": iconAssetSVG,
	})
	binary, err := os.ReadFile(mockPluginBinaryPath)
	if err != nil {
		t.Fatalf("reading the mock plugin binary: %v", err)
	}
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("creating the bin directory: %v", err)
	}
	entry := filepath.Join(binDir, mockPluginBinaryName())
	if err := os.WriteFile(entry, binary, 0o755); err != nil {
		t.Fatalf("installing the mock plugin: %v", err)
	}
	if behavior.Mode == "" {
		behavior.Mode = "serve"
	}
	encoded, err := json.Marshal(behavior)
	if err != nil {
		t.Fatalf("encoding the behavior file: %v", err)
	}
	writeTestFile(t, filepath.Join(binDir, "behavior.json"), string(encoded))

	manifest, err := LoadManifest(dir)
	if err != nil {
		t.Fatalf("LoadManifest() error = %v", err)
	}
	return processFixture{Dir: dir, Entry: entry, Manifest: manifest.PluginManifest, Counter: behavior.CounterFile}
}

// fastProcessLimits keeps restart and request waits short enough for tests.
func fastProcessLimits(transport ProcessTransport) ProcessLimits {
	return ProcessLimits{
		HandshakeTimeout: 2 * time.Second,
		RequestTimeout:   2 * time.Second,
		MaxRestarts:      2,
		RestartBackoff:   time.Millisecond,
		MaxBackoff:       5 * time.Millisecond,
		MaxMessageBytes:  1 << 20,
		Transport:        transport,
	}
}

// startedProcessRuntime builds a runtime and starts it against the fixture.
func startedProcessRuntime(t *testing.T, fixture processFixture, limits ProcessLimits, auditor *Auditor) *processRuntime {
	t.Helper()
	runtime, err := newProcessRuntime("com.example.proc", fixture.Dir, fixture.Entry, fixture.Manifest, limits, auditor)
	if err != nil {
		t.Fatalf("newProcessRuntime() error = %v", err)
	}
	t.Cleanup(func() { _ = runtime.Close(context.Background()) })
	if err := runtime.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	return runtime
}

// waitForEventCount waits until the sink holds at least want events of one
// kind. A crash report is published by the exit watcher right after the
// pending request fails, so a test must not assert on it immediately.
func waitForEventCount(t *testing.T, sink *recordingSink, kind string, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if sink.Count(kind) >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s events = %d, want %d (captured: %v)", kind, sink.Count(kind), want, sink.Kinds())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// startCounter returns how many times the mock plugin has been launched.
func startCounter(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0
		}
		t.Fatalf("reading the start counter: %v", err)
	}
	return len(strings.Split(strings.TrimSpace(string(data)), "\n"))
}

// TestProcessRuntimeServesCommandsOverEachTransport proves the supervisor
// speaks JSON-RPC 2.0 over stdio and over a unix domain socket.
func TestProcessRuntimeServesCommandsOverEachTransport(t *testing.T) {
	for _, transport := range []ProcessTransport{ProcessTransportStdio, ProcessTransportUDS} {
		t.Run(string(transport), func(t *testing.T) {
			counter := filepath.Join(t.TempDir(), "starts.log")
			fixture := writeProcessPlugin(t, "com.example.proc", processBehavior{Mode: "serve", CounterFile: counter})
			runtime := startedProcessRuntime(t, fixture, fastProcessLimits(transport), nil)

			handshake := runtime.Handshake()
			if handshake == nil || handshake.Name != "Mock Process Plugin" || handshake.Version != "1.0.0" {
				t.Fatalf("Handshake() = %+v", handshake)
			}

			result, err := runtime.Invoke(context.Background(), Invocation{
				Kind:    InvocationCommand,
				Name:    "proc.echo",
				Payload: json.RawMessage(`{"name":"web"}`),
			})
			if err != nil {
				t.Fatalf("Invoke() error = %v", err)
			}
			var decoded struct {
				Command string          `json:"command"`
				Payload json.RawMessage `json:"payload"`
				Starts  int             `json:"starts"`
			}
			if err := json.Unmarshal(result, &decoded); err != nil {
				t.Fatalf("decoding the command result: %v", err)
			}
			if decoded.Command != "proc.echo" || decoded.Starts != 1 {
				t.Fatalf("command result = %+v", decoded)
			}
			if !strings.Contains(string(decoded.Payload), "web") {
				t.Fatalf("payload = %s, want the echoed request", decoded.Payload)
			}
			if got := runtime.Restarts(); got != 0 {
				t.Fatalf("Restarts() = %d, want 0", got)
			}
		})
	}
}

// TestProcessRuntimeServesEventsAndSurfaces proves the event and surface entry
// points reach the plugin process.
func TestProcessRuntimeServesEventsAndSurfaces(t *testing.T) {
	fixture := writeProcessPlugin(t, "com.example.proc", processBehavior{Mode: "serve"})
	runtime := startedProcessRuntime(t, fixture, fastProcessLimits(ProcessTransportStdio), nil)
	ctx := context.Background()

	event, err := runtime.Invoke(ctx, Invocation{
		Kind:    InvocationEvent,
		Name:    "onWorkUpdated",
		Payload: json.RawMessage(`{"workId":"work-1"}`),
	})
	if err != nil {
		t.Fatalf("event Invoke() error = %v", err)
	}
	if !strings.Contains(string(event), "onWorkUpdated") {
		t.Fatalf("event result = %s", event)
	}

	var surface protocol.DeclarativeUINode
	raw, err := runtime.Invoke(ctx, Invocation{Kind: InvocationSurface, Name: "proc-surface"})
	if err != nil {
		t.Fatalf("surface Invoke() error = %v", err)
	}
	if err := json.Unmarshal(raw, &surface); err != nil {
		t.Fatalf("decoding the surface result: %v", err)
	}
	if err := ValidateUINode(surface, fixture.Dir); err != nil {
		t.Fatalf("the mock surface must satisfy the declarative schema: %v", err)
	}
}

// TestProcessRuntimePropagatesPluginErrors proves a JSON-RPC error from the
// plugin reaches the caller instead of a zero result.
func TestProcessRuntimePropagatesPluginErrors(t *testing.T) {
	fixture := writeProcessPlugin(t, "com.example.proc", processBehavior{Mode: "serve"})
	runtime := startedProcessRuntime(t, fixture, fastProcessLimits(ProcessTransportStdio), nil)

	_, err := runtime.Invoke(context.Background(), Invocation{Kind: InvocationCommand, Name: "mock.error"})
	if err == nil {
		t.Fatal("Invoke() = nil error, want the plugin error")
	}
	if !strings.Contains(err.Error(), "mock command failed") {
		t.Fatalf("error = %v, want the plugin message", err)
	}
	if got := runtime.Restarts(); got != 0 {
		t.Fatalf("Restarts() = %d, want 0: a plugin error is not a crash", got)
	}
}

// TestProcessRuntimeTimesOutHungRequest proves one hung request fails with a
// deadline error without blocking the caller forever.
func TestProcessRuntimeTimesOutHungRequest(t *testing.T) {
	fixture := writeProcessPlugin(t, "com.example.proc", processBehavior{Mode: "serve"})
	limits := fastProcessLimits(ProcessTransportStdio)
	limits.RequestTimeout = 150 * time.Millisecond
	runtime := startedProcessRuntime(t, fixture, limits, nil)

	started := time.Now()
	_, err := runtime.Invoke(context.Background(), Invocation{Kind: InvocationCommand, Name: "mock.hang"})
	if !errors.Is(err, ErrRuntimeTimeout) {
		t.Fatalf("Invoke() error = %v, want ErrRuntimeTimeout", err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("the deadline took %s to fire", elapsed)
	}
}

// TestProcessRuntimeRestartsAfterCrash proves a crashed process is detected,
// reported, and restarted with backoff inside the restart budget.
func TestProcessRuntimeRestartsAfterCrash(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "starts.log")
	fixture := writeProcessPlugin(t, "com.example.proc", processBehavior{Mode: "serve", CounterFile: counter})
	sink := &recordingSink{}
	runtime := startedProcessRuntime(t, fixture, fastProcessLimits(ProcessTransportStdio), NewAuditor(sink))
	ctx := context.Background()

	if _, err := runtime.Invoke(ctx, Invocation{Kind: InvocationCommand, Name: "mock.crash"}); err == nil {
		t.Fatal("Invoke(mock.crash) = nil error, want the crash to surface")
	}
	waitForEventCount(t, sink, EventPluginRuntimeCrash, 1)
	if got := sink.Count(EventPluginRuntimeCrash); got != 1 {
		t.Fatalf("crash events = %d, want 1", got)
	}
	result, err := runtime.Invoke(ctx, Invocation{Kind: InvocationCommand, Name: "proc.echo"})
	if err != nil {
		t.Fatalf("Invoke() after crash error = %v", err)
	}
	if !strings.Contains(string(result), `"starts":2`) {
		t.Fatalf("result = %s, want the restarted process", result)
	}
	if got := runtime.Restarts(); got != 1 {
		t.Fatalf("Restarts() = %d, want 1", got)
	}
	if got := startCounter(t, counter); got != 2 {
		t.Fatalf("launches = %d, want 2", got)
	}
	if sink.Count(EventPluginRuntimeRestart) != 1 {
		t.Fatalf("restart events = %v, want 1", sink.Kinds())
	}
}

// TestProcessRuntimeStopsAfterRestartBudget proves a plugin that keeps crashing
// is given up on instead of restarted forever.
func TestProcessRuntimeStopsAfterRestartBudget(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "starts.log")
	fixture := writeProcessPlugin(t, "com.example.proc", processBehavior{Mode: "serve", CounterFile: counter})
	limits := fastProcessLimits(ProcessTransportStdio)
	limits.MaxRestarts = 1
	runtime := startedProcessRuntime(t, fixture, limits, nil)
	ctx := context.Background()

	if _, err := runtime.Invoke(ctx, Invocation{Kind: InvocationCommand, Name: "mock.crash"}); err == nil {
		t.Fatal("Invoke(mock.crash) = nil error, want the crash to surface")
	}
	if _, err := runtime.Invoke(ctx, Invocation{Kind: InvocationCommand, Name: "proc.echo"}); err != nil {
		t.Fatalf("first restart failed: %v", err)
	}
	if _, err := runtime.Invoke(ctx, Invocation{Kind: InvocationCommand, Name: "mock.crash"}); err == nil {
		t.Fatal("Invoke(mock.crash) = nil error, want the crash to surface")
	}
	_, err := runtime.Invoke(ctx, Invocation{Kind: InvocationCommand, Name: "proc.echo"})
	if !errors.Is(err, ErrRuntimeUnavailable) {
		t.Fatalf("Invoke() error = %v, want ErrRuntimeUnavailable", err)
	}
	if !strings.Contains(err.Error(), "restarts") {
		t.Fatalf("error = %v, want it to name the restart budget", err)
	}
	if got := startCounter(t, counter); got != 2 {
		t.Fatalf("launches = %d, want 2", got)
	}
	if got := runtime.Restarts(); got != 1 {
		t.Fatalf("Restarts() = %d, want 1", got)
	}
}

// TestProcessRuntimeReportsStartFailure proves a plugin that dies during
// startup never takes the host down and never gets restarted blindly.
func TestProcessRuntimeReportsStartFailure(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "starts.log")
	fixture := writeProcessPlugin(t, "com.example.proc", processBehavior{Mode: "crash-on-start", CounterFile: counter})
	// A busy Windows runner can spend seconds creating the freshly written mock
	// executable before it runs at all, so the handshake deadline sits far above
	// that startup noise and the failure has to come from the exit itself.
	limits := fastProcessLimits(ProcessTransportStdio)
	limits.HandshakeTimeout = 30 * time.Second
	runtime, err := newProcessRuntime("com.example.proc", fixture.Dir, fixture.Entry, fixture.Manifest,
		limits, nil)
	if err != nil {
		t.Fatalf("newProcessRuntime() error = %v", err)
	}
	t.Cleanup(func() { _ = runtime.Close(context.Background()) })
	started := time.Now()
	err = runtime.Start(context.Background())
	if err == nil {
		t.Fatal("Start() = nil error, want the startup failure")
	}
	if errors.Is(err, ErrRuntimeTimeout) {
		t.Fatalf("Start() error = %v, want the plugin exit reported, not the handshake deadline", err)
	}
	if elapsed := time.Since(started); elapsed >= limits.HandshakeTimeout/2 {
		t.Fatalf("Start() took %s to report immediate exit, want prompt failure before the %s handshake timeout", elapsed, limits.HandshakeTimeout)
	}
	if _, err := runtime.Invoke(context.Background(), Invocation{Kind: InvocationCommand, Name: "proc.echo"}); !errors.Is(err, ErrRuntimeUnavailable) {
		t.Fatalf("Invoke() error = %v, want ErrRuntimeUnavailable", err)
	}
	if got := startCounter(t, counter); got != 1 {
		t.Fatalf("launches = %d, want 1: a dead startup is not restarted", got)
	}
}

// TestProcessRuntimeUDSStartFailureReapsChild proves a UDS plugin that fails
// to connect before the handshake deadline is reaped instead of left defunct.
func TestProcessRuntimeUDSStartFailureReapsChild(t *testing.T) {
	fixture := writeProcessPlugin(t, "com.example.proc", processBehavior{Mode: "crash-on-start"})
	limits := fastProcessLimits(ProcessTransportUDS)
	limits.HandshakeTimeout = 150 * time.Millisecond
	runtime, err := newProcessRuntime("com.example.proc", fixture.Dir, fixture.Entry, fixture.Manifest, limits, nil)
	if err != nil {
		t.Fatalf("newProcessRuntime() error = %v", err)
	}
	t.Cleanup(func() { _ = runtime.Close(context.Background()) })
	started := time.Now()
	err = runtime.Start(context.Background())
	if err == nil {
		t.Fatal("Start() = nil error, want UDS startup failure")
	}
	if !errors.Is(err, ErrRuntimeTimeout) {
		t.Fatalf("Start() error = %v, want the handshake deadline", err)
	}
	if !strings.Contains(err.Error(), "did not connect within 150ms") {
		t.Fatalf("Start() error = %v, want it to name the 150ms handshake deadline", err)
	}
	// The budget allows for the slow process creation of a busy Windows runner;
	// the 150ms deadline firing, not the 5s default, is what the error above
	// pins, and a cleanup that hangs still fails here.
	if elapsed := time.Since(started); elapsed >= 15*time.Second {
		t.Fatalf("UDS Start() took %s, want prompt cleanup after the handshake timeout", elapsed)
	}
}

// TestProcessRuntimeRejectsMissingEntry proves construction fails for an entry
// the fixture never installed.
func TestProcessRuntimeRejectsMissingEntry(t *testing.T) {
	fixture := writeProcessPlugin(t, "com.example.proc", processBehavior{Mode: "serve"})
	absent := filepath.Join(fixture.Dir, "bin", "absent")
	if _, err := newProcessRuntime("com.example.proc", fixture.Dir, absent, fixture.Manifest,
		fastProcessLimits(ProcessTransportStdio), nil); err == nil {
		t.Fatal("newProcessRuntime() = nil error, want a missing entry failure")
	}
}

// TestProcessRuntimeCloseReleasesTheProcess proves Close stops the child and
// that every later call fails with ErrRuntimeUnavailable.
func TestProcessRuntimeCloseReleasesTheProcess(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "starts.log")
	fixture := writeProcessPlugin(t, "com.example.proc", processBehavior{Mode: "serve", CounterFile: counter})
	runtime := startedProcessRuntime(t, fixture, fastProcessLimits(ProcessTransportStdio), nil)
	if _, err := runtime.Invoke(context.Background(), Invocation{Kind: InvocationCommand, Name: "proc.echo"}); err != nil {
		t.Fatalf("Invoke() error = %v", err)
	}
	if err := runtime.Close(context.Background()); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := runtime.Close(context.Background()); err != nil {
		t.Fatalf("a second Close() error = %v, want nil", err)
	}
	if _, err := runtime.Invoke(context.Background(), Invocation{Kind: InvocationCommand, Name: "proc.echo"}); !errors.Is(err, ErrRuntimeUnavailable) {
		t.Fatalf("Invoke() after Close() error = %v, want ErrRuntimeUnavailable", err)
	}
	if got := startCounter(t, counter); got != 1 {
		t.Fatalf("launches = %d, want 1", got)
	}
}
