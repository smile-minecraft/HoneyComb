package main

import (
	"context"
	"os"
	"runtime"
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
	if runtime.GOOS == "windows" {
		t.Skip("the daemon serves a unix socket")
	}
	t.Setenv(envDaemonBin, daemontest.Binary(t))
	t.Setenv("HONEYCOMB_SOCKET", "")
	// Keeps the shell and its coding agents out of the test.
	t.Setenv("TERM", "dumb")
}

func managed(t *testing.T) (*daemonlink.Link, string) {
	t.Helper()
	useDaemonBinary(t)
	dir := shortDir(t)
	link, err := startDaemonAndWait(daemontest.Context(t), dir)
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
	again, err := startDaemonAndWait(daemontest.Context(t), dir)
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
		model, err := studio.Open(context.Background(), studio.Options{Platform: app.PlatformMacOS, Link: link})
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
}
