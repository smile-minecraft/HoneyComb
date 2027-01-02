package main

import (
	"bytes"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/apptest"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studio"
)

func TestProjectFolderPickerUsesWindow(t *testing.T) {
	apptest.Reset()
	window := mygo.NewWindow(mygo.WindowOptions{Content: ui.View(func() {})})
	t.Cleanup(window.Close)
	dir := t.TempDir()
	apptest.AnswerOpen([]string{dir})
	apptest.AnswerOpen(nil)

	for _, want := range []string{dir, ""} {
		got, err := pickProjectFolder(window, i18n.LocaleEN)
		if err != nil || got != want {
			t.Fatalf("pickProjectFolder = %q, %v; want %q, nil", got, err, want)
		}
	}
	dialogs := apptest.Dialogs()
	if len(dialogs) != 2 {
		t.Fatalf("showed %d dialogs, want 2", len(dialogs))
	}
	for _, dialog := range dialogs {
		if dialog.Open == nil || dialog.Open.Parent != window || !dialog.Open.Directory {
			t.Errorf("want a folder dialog owned by the Studio window, got %+v", dialog.Open)
		}
	}
}

func TestVersionFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-version"}, &stdout, &stderr); code != 0 {
		t.Fatalf("run(-version) = %d (stderr %q)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "HoneyComb Studio "+Version) {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestRejectsBadFlags(t *testing.T) {
	for _, args := range [][]string{
		{"-view", "gallery"},
		{"-width", "320"},
		{"-scale", "0"},
		{"extra"},
		{"-nope"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != 2 {
			t.Errorf("run(%q) = %d, want 2", args, code)
		}
	}
}

func TestRejectsUnknownTheme(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-theme", "no-such-theme", "-render", filepath.Join(t.TempDir(), "x.png")}, &stdout, &stderr); code != 1 {
		t.Fatalf("run(unknown theme) = %d, want 1", code)
	}
}

func TestRenderWritesTheWindowFrame(t *testing.T) {
	out := filepath.Join(t.TempDir(), "studio.png")
	var stdout, stderr bytes.Buffer
	args := []string{"-render", out, "-view", "kanban", "-theme", "daylight-honeycomb", "-width", "1200", "-height", "760", "-scale", "1"}
	if code := run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("run(-render) = %d (stderr %q)", code, stderr.String())
	}
	file, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	img, err := png.Decode(file)
	if err != nil {
		t.Fatalf("decode render: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 1200 || b.Dy() != 760 {
		t.Fatalf("render size = %v, want 1200x760", b)
	}
}

func TestDemoFlagAndMissingSocketFallback(t *testing.T) {
	for _, extra := range [][]string{
		{"-demo"},
		{"-socket", filepath.Join(t.TempDir(), "missing.sock")},
	} {
		out := filepath.Join(t.TempDir(), "studio.png")
		var stdout, stderr bytes.Buffer
		args := append(extra, "-render", out, "-width", "1200", "-height", "760", "-scale", "1")
		if code := run(args, &stdout, &stderr); code != 0 {
			t.Fatalf("run(%v) = %d (stderr %q)", args, code, stderr.String())
		}
		if _, err := os.Stat(out); err != nil {
			t.Fatalf("render output missing for %v: %v", args, err)
		}
	}
}

func TestLiveDaemonRenderViaSocketFlag(t *testing.T) {
	daemon := daemontest.Start(t)
	link, err := daemonlink.Dial(app.Endpoint{SocketPath: daemon.Socket}, 0)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer link.Close()

	var project daemonlink.Project
	if err := link.Call(daemontest.Context(t), daemonlink.MethodProjectRegister, map[string]string{
		"name":     "Studio Live Render",
		"rootPath": t.TempDir(),
	}, &project); err != nil {
		t.Fatalf("project.register: %v", err)
	}

	out := filepath.Join(t.TempDir(), "live.png")
	var stdout, stderr bytes.Buffer
	args := []string{"-socket", daemon.Socket, "-deck", "diff", "-render", out, "-width", "1200", "-height", "760", "-scale", "1"}
	if code := run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("run(-socket) = %d (stderr %q)", code, stderr.String())
	}
	file, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	img, err := png.Decode(file)
	if err != nil {
		t.Fatalf("decode live render: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 1200 || b.Dy() != 760 {
		t.Fatalf("live render size = %v, want 1200x760", b)
	}
}

func TestWindowSettingsAreKeptBesideTheDaemon(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, configFileName)
	if got, notice := configPath(options{}, dir); got != path || notice != "" {
		t.Errorf("configPath = %q, want %q", got, path)
	}
	if got, _ := configPath(options{config: "mine.json"}, dir); got != "mine.json" {
		t.Errorf("-config is ignored: %q", got)
	}
	for _, opts := range []options{{render: "frame.png"}, {demo: true}} {
		if got, _ := configPath(opts, dir); got != "" {
			t.Errorf("configPath(%+v) = %q, want no file", opts, got)
		}
	}
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, notice := configPath(options{}, dir); got != path || notice == "" {
		t.Errorf("configPath with broken settings = %q, %q", got, notice)
	}
	if raw, err := os.ReadFile(path + ".broken"); err != nil || string(raw) != "{broken" {
		t.Errorf("the broken settings are not kept: %q, %v", raw, err)
	}
	if _, err := app.LoadConfig(path); err != nil {
		t.Errorf("the settings can not start over: %v", err)
	}
}

func TestTheWindowOpensWithoutAPlaceForItsSettings(t *testing.T) {
	// A file in place of the folder takes no settings on any platform.
	blocked := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, notice := configPath(options{}, blocked); got != "" || notice == "" {
		t.Errorf("configPath = %q, %q", got, notice)
	}
	if runtime.GOOS == "windows" {
		t.Skip("a directory's write permission bit does not restrict writes on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permission bits")
	}
	locked := t.TempDir()
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	path, notice := configPath(options{}, locked)
	if path != "" || notice == "" {
		t.Errorf("configPath of a read-only folder = %q, %q", path, notice)
	}
	model, err := studio.Open(t.Context(), studio.Options{ConfigPath: path, Standalone: true})
	if err != nil {
		t.Fatalf("the window does not open: %v", err)
	}
	model.Close()
}

func TestViewMenuBindsCustomZoomActions(t *testing.T) {
	model, err := studio.NewDemoModel(nil, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	defer model.Close()

	desk := newStudioWindow(model, nil)
	items := buildViewMenuItems(desk)
	if len(items) != 5 {
		t.Fatalf("len(buildViewMenuItems) = %d, want 5", len(items))
	}
	for _, item := range items {
		switch item.Role {
		case mygo.RoleZoomIn, mygo.RoleZoomOut, mygo.RoleResetZoom:
			t.Fatalf("View menu item %q must not use built-in zoom role %v", item.Label, item.Role)
		}
	}
	wantAccel := []struct {
		idx   int
		label string
		accel string
	}{
		{0, "Zoom In", "CmdOrCtrl+="},
		{1, "Zoom Out", "CmdOrCtrl+-"},
		{2, "Actual Size", "CmdOrCtrl+0"},
	}
	for _, want := range wantAccel {
		item := items[want.idx]
		if item.Label != want.label || item.Accelerator != want.accel || item.Click == nil {
			t.Fatalf("item[%d] = %+v, want label=%q accel=%q with Click handler", want.idx, item, want.label, want.accel)
		}
	}
	if items[4].Role != mygo.RoleToggleFullScreen {
		t.Fatalf("item[4].Role = %v, want RoleToggleFullScreen", items[4].Role)
	}

	items[0].Click(items[0], nil)
	items[0].Click(items[0], nil)
	if got := model.Shell().UIScale(); math.Abs(got-1.20) > 0.001 {
		t.Fatalf("UIScale after two Zoom In clicks = %v, want 1.20", got)
	}
	items[1].Click(items[1], nil)
	if got := model.Shell().UIScale(); math.Abs(got-1.10) > 0.001 {
		t.Fatalf("UIScale after Zoom Out click = %v, want 1.10", got)
	}
	items[2].Click(items[2], nil)
	if got := model.Shell().UIScale(); math.Abs(got-app.DefaultUIScale) > 0.001 {
		t.Fatalf("UIScale after Actual Size click = %v, want %v", got, app.DefaultUIScale)
	}
}
