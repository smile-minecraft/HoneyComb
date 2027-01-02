package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/apptest"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studio"
)

// useDaemonBinary makes the build of this checkout the daemon Studio starts.
func useDaemonBinary(t *testing.T) {
	t.Helper()
	t.Setenv(envDaemonBin, daemontest.Binary(t))
	t.Setenv("HONEYCOMB_SOCKET", "")
	// Keeps the shell and its coding agents out of the test.
	t.Setenv("TERM", "dumb")
}

func managed(t *testing.T) (*daemonlink.Link, string) {
	t.Helper()
	useDaemonBinary(t)
	dir := shortDir(t)
	link, err := (&daemonStarter{dataDir: dir}).connect(daemontest.Context(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stopManagedDaemon(link.Address())
		_ = link.Close()
	})
	return link, dir
}

// shortDir is a directory whose socket path fits the limit of the system.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "hcs-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestStudioEndsTheDaemonItStarted(t *testing.T) {
	link, dir := managed(t)
	if err := stopManagedDaemon(link.Address()); err != nil {
		t.Fatal(err)
	}
	if found, _ := discoverDaemon(options{dataDir: dir}); found != nil {
		t.Fatal("the daemon still answers")
	}
	// The next one takes over at once, although the first may still hold the
	// data directory on its way out.
	again, err := (&daemonStarter{dataDir: dir}).connect(daemontest.Context(t))
	if err != nil {
		t.Fatalf("start after a stop: %v", err)
	}
	_ = again.Close()
}

func TestStudioLeavesTheDaemonOfTheUserAlone(t *testing.T) {
	daemon := daemontest.Start(t)
	address := app.Endpoint{SocketPath: daemon.Socket}
	if err := stopManagedDaemon(address); err != nil {
		t.Fatal(err)
	}
	link, err := daemonlink.Dial(address, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = link.Close() }()
	if _, err := link.Health(daemontest.Context(t)); err != nil {
		t.Errorf("the daemon of the user ended: %v", err)
	}
}

func TestQuittingAsksWhileAnAgentWorks(t *testing.T) {
	link, _ := managed(t)
	ctx := daemontest.Context(t)
	var project daemonlink.Project
	if err := link.Call(ctx, daemonlink.MethodProjectRegister, map[string]string{"name": "Garden", "rootPath": t.TempDir()}, &project); err != nil {
		t.Fatal(err)
	}
	newSession := func(running bool) {
		t.Helper()
		if err := link.Call(ctx, daemonlink.MethodSessionCreate,
			map[string]any{"projectId": project.ID, "title": "Roses", "running": running}, nil); err != nil {
			t.Fatal(err)
		}
	}
	open := func() *studioWindow {
		t.Helper()
		// The model belongs to the main thread, as in the app.
		var model *studio.Model
		var err error
		mygo.RunOnMain(func() {
			model, err = studio.Open(context.Background(), studio.Options{Platform: app.PlatformMacOS, Link: link})
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(model.Close)
		window := mygo.NewWindow(mygo.WindowOptions{Content: ui.View(func() {})})
		t.Cleanup(window.Close)
		return newStudioWindow(model, window)
	}

	apptest.Reset()
	newSession(false)
	if !open().mayQuit() || len(apptest.Dialogs()) != 0 {
		t.Error("the user is asked although nothing runs")
	}

	newSession(true)
	desk := open()
	apptest.AnswerMessage(mygo.MessageResult{Button: 1})
	if desk.mayQuit() {
		t.Error("Cancel quits")
	}
	apptest.AnswerMessage(mygo.MessageResult{Button: 0})
	if !desk.mayQuit() || !desk.mayQuit() {
		t.Error("the user agreed and Studio does not quit")
	}
	if asked := len(apptest.Dialogs()); asked != 2 {
		t.Errorf("asked %d times, want once per quit", asked)
	}
	for _, dialog := range apptest.Dialogs() {
		if dialog.Message == nil || dialog.Message.Parent != desk.window {
			t.Errorf("quit confirmation is not owned by the Studio window: %+v", dialog.Message)
		}
	}
}

// scriptDaemon makes a shell script the daemon Studio starts. It adds a line to
// the returned file with every start.
func scriptDaemon(t *testing.T, script string) (starts string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a shell script plays the daemon")
	}
	useDaemonBinary(t)
	dir := t.TempDir()
	starts = filepath.Join(dir, "starts")
	path := filepath.Join(dir, "honeycombd")
	text := "#!/bin/sh\necho start >>'" + starts + "'\n" + strings.ReplaceAll(script, "HONEYCOMBD", "'"+os.Getenv(envDaemonBin)+"'") + "\n"
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(envDaemonBin, path)
	return starts
}

func countStarts(t *testing.T, path string) int {
	t.Helper()
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(text), "start")
}

// TestSlowDaemonIsStartedOnce gives up on a daemon that takes long and asks
// again, as the window does after its head start.
func TestSlowDaemonIsStartedOnce(t *testing.T) {
	starts := scriptDaemon(t, `sleep 1; exec HONEYCOMBD "$@"`)
	starter := &daemonStarter{dataDir: shortDir(t)}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if link, err := starter.connect(ctx); err == nil {
		_ = link.Close()
		t.Fatal("the daemon answered before it was up")
	}
	link, err := starter.connect(daemontest.Context(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stopManagedDaemon(link.Address())
		_ = link.Close()
	})
	if got := countStarts(t, starts); got != 1 {
		t.Errorf("the daemon was started %d times, want once", got)
	}
}

func TestDaemonThatKeepsEndingIsGivenUp(t *testing.T) {
	starts := scriptDaemon(t, "exit 1")
	ctx, cancel := context.WithTimeout(context.Background(), 4*daemonRestartPeriod)
	defer cancel()
	link, err := (&daemonStarter{dataDir: shortDir(t)}).connect(ctx)
	if err == nil {
		_ = link.Close()
		t.Fatal("a daemon answered")
	}
	if ctx.Err() != nil || !strings.Contains(err.Error(), "ended right after") {
		t.Errorf("error %q, want one that says the daemon ended, before the time is up", err)
	}
	if got, most := countStarts(t, starts), int(daemonRestartPeriod/daemonRestartPause)+1; got < 2 || got > most {
		t.Errorf("the daemon was started %d times, want a few tries, at most %d", got, most)
	}
}

// leavingDaemon plays the daemon an earlier Studio of another version left in
// dir. Asked to end, it goes on answering for a while, as one does that waits
// for its agents.
func leavingDaemon(t *testing.T, dir string, takes time.Duration) (ended <-chan struct{}) {
	t.Helper()
	listener, err := net.Listen("unix", filepath.Join(dir, "honeycombd.sock"))
	if err != nil {
		t.Fatal(err)
	}
	var asked sync.Once
	var leaving atomic.Bool
	gone := make(chan struct{})
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		if request.Method == daemonlink.MethodSystemShutdown {
			leaving.Store(true)
			asked.Do(func() {
				time.AfterFunc(takes, func() {
					_ = listener.Close()
					close(gone)
				})
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": map[string]any{
			"ok": !leaving.Load(), "managed": true, "version": "0.0.1",
		}})
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return gone
}

// TestAnUpdateReplacesADaemonThatTakesLongToEnd covers the restart after an
// update while the daemon of the old version is still busy ending.
func TestAnUpdateReplacesADaemonThatTakesLongToEnd(t *testing.T) {
	starts := scriptDaemon(t, `exec HONEYCOMBD "$@"`)
	dir := shortDir(t)
	gone := leavingDaemon(t, dir, 2*time.Second)
	starter := &daemonStarter{dataDir: dir, version: "0.0.2"}

	// The window does not wait that long to open, and opens without a daemon
	// rather than with the old one.
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if link, err := starter.connect(ctx); err == nil {
		_ = link.Close()
		t.Fatal("the window opens with the daemon that is ending")
	}
	if _, err := os.Stat(starts); err == nil {
		t.Error("a second daemon was started next to the old one")
	}

	link, err := starter.connect(daemontest.Context(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stopManagedDaemon(link.Address())
		_ = link.Close()
	})
	select {
	case <-gone:
	default:
		t.Error("the old daemon still runs")
	}
	health, err := link.Health(daemontest.Context(t))
	if err != nil || health.Version == "0.0.1" {
		t.Errorf("health = %+v, %v, want the new daemon", health, err)
	}
	if got := countStarts(t, starts); got != 1 {
		t.Errorf("the daemon was started %d times, want once", got)
	}
}

func TestOnlyPlainStartsShareOneWindow(t *testing.T) {
	if !(options{view: "kanban"}).sharesDefaults() {
		t.Error("a second Studio could open on the same daemon")
	}
	for name, opts := range map[string]options{
		"render": {render: "x.png"}, "data-dir": {dataDir: "x"}, "socket": {socket: "x"}, "demo": {demo: true},
	} {
		if opts.sharesDefaults() {
			t.Errorf("-%s waits for the ordinary window", name)
		}
	}
}

// TestABusyDaemonIsNotLost finds a daemon that answers the probe at once and
// then needs longer for a call than the probe may take.
func TestABusyDaemonIsNotLost(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(shortDir(t), "honeycombd.sock"))
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     int64  `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		if request.Method != daemonlink.MethodHealth {
			time.Sleep(autoProbeTimeout + 200*time.Millisecond)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": map[string]any{"ok": true}})
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })

	link, reason := probeDaemonSocket(listener.Addr().String(), autoProbeTimeout)
	if link == nil {
		t.Fatal(reason)
	}
	defer func() { _ = link.Close() }()
	if err := link.Call(daemontest.Context(t), daemonlink.MethodProjectList, nil, nil); err != nil {
		t.Errorf("a slow answer counts as a lost daemon: %v", err)
	}
}

// TestTheProbeStaysShort asks a daemon that never answers.
func TestTheProbeStaysShort(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(shortDir(t), "honeycombd.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	start := time.Now()
	link, _ := probeDaemonSocket(listener.Addr().String(), autoProbeTimeout)
	if link != nil {
		_ = link.Close()
		t.Fatal("a silent daemon counts as healthy")
	}
	if elapsed := time.Since(start); elapsed > 5*autoProbeTimeout {
		t.Errorf("the probe took %s", elapsed)
	}
}
