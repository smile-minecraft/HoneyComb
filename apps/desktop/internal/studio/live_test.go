package studio

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/workspace"
)

const testPluginManifest = `id = "com.example.scorecard"
name = "Scorecard"
version = "0.3.0"
runtime = "sobek"
entry = "main.js"

[permissions]
ui = ["channel.register", "surface.register", "command.register", "ui.render"]

[[contributes.channels]]
id = "scorecard-channel"
section = "plugins"
title = "Scorecard"
icon = "assets/icon.svg"

[[contributes.surfaces]]
id = "scorecard-surface"
title = "Scorecard"
shortcut = "C"

[[contributes.commands]]
id = "scorecard.refresh"
title = "Refresh scorecard"
`

const testPluginSource = `register({
  onCommand: function (name, payload) {
    return { command: name, refreshed: true };
  },
  onRender: function (surfaceId, payload) {
    var score = payload && payload.note ? 1 : 7;
    return {
      id: "root",
      type: "stack",
      children: [
        { id: "title", type: "badge", text: "Score " + score },
        { id: "refresh", type: "button", text: "Refresh", actionId: "scorecard.refresh" }
      ]
    };
  }
});
`

func writeTestPlugin(t *testing.T, dataDir string) {
	t.Helper()
	dir := filepath.Join(dataDir, "plugins", "com.example.scorecard")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.toml"), []byte(testPluginManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.js"), []byte(testPluginSource), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o750); err != nil {
		t.Fatal(err)
	}
	icon := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="M4 4h16v16H4z" fill="none" stroke="currentColor" stroke-width="1.5"/></svg>`
	if err := os.WriteFile(filepath.Join(dir, "assets", "icon.svg"), []byte(icon), 0o600); err != nil {
		t.Fatal(err)
	}
}

func makeGitProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init")
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# Live Studio\n\nReal **Markdown** preview.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"v1\")\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md", "main.go")
	runGit("commit", "-m", "initial commit")

	// Leave modified and untracked files in the worktree.
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"v2\")\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "guide.html"), []byte("<html><head><title>Guide</title></head><body><h1>Studio Guide</h1><p>Pure Go HTML preview.</p><script>alert(1)</script></body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func startSeededDaemon(t *testing.T, withPlugin bool) (*daemontest.Daemon, *daemonlink.Link, daemonlink.Project, daemonlink.Session, string) {
	t.Helper()
	bin := daemontest.Binary(t)
	dataDir := t.TempDir()
	if withPlugin {
		writeTestPlugin(t, dataDir)
	}
	socketDir, err := os.MkdirTemp("", "hcs-live-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	daemon := daemontest.StartIn(t, bin, dataDir, filepath.Join(socketDir, "hc.sock"))

	link, err := daemonlink.Dial(app.Endpoint{SocketPath: daemon.Socket}, 5*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = link.Close() })

	ctx := daemontest.Context(t)
	root := makeGitProject(t)

	var project daemonlink.Project
	if err := link.Call(ctx, daemonlink.MethodProjectRegister, map[string]string{"name": "HoneyComb Live", "rootPath": root}, &project); err != nil {
		t.Fatalf("project.register: %v", err)
	}
	var plan daemonlink.Work
	if err := link.Call(ctx, daemonlink.MethodWorkCreate, map[string]any{"projectId": project.ID, "kind": "plan", "title": "Studio M6 Live"}, &plan); err != nil {
		t.Fatalf("work.create plan: %v", err)
	}
	var task daemonlink.Work
	if err := link.Call(ctx, daemonlink.MethodWorkCreate, map[string]any{"projectId": project.ID, "parentId": plan.WorkID, "title": "Live deck wiring"}, &task); err != nil {
		t.Fatalf("work.create task: %v", err)
	}
	status, owner := "in_progress", "agy-1"
	if err := link.Call(ctx, daemonlink.MethodWorkUpdate, map[string]any{"workId": task.WorkID, "expectedVersion": task.Version, "status": status, "owner": owner}, nil); err != nil {
		t.Fatalf("work.update: %v", err)
	}
	var session daemonlink.Session
	if err := link.Call(ctx, daemonlink.MethodSessionCreate, map[string]any{"projectId": project.ID, "title": "live-session", "running": true}, &session); err != nil {
		t.Fatalf("session.create: %v", err)
	}
	if _, err := link.Send(ctx, session.ID, "Initial live transcript message"); err != nil {
		t.Fatalf("session.send: %v", err)
	}
	if err := link.Call(ctx, daemonlink.MethodNotificationsPush, map[string]any{"title": "Daemon alert", "projectId": project.ID, "level": "warning"}, nil); err != nil {
		t.Fatalf("notifications.push: %v", err)
	}
	if withPlugin {
		if err := link.Call(ctx, "plugin.enable", map[string]string{"id": "com.example.scorecard"}, nil); err != nil {
			t.Fatalf("plugin.enable: %v", err)
		}
	}
	return daemon, link, project, session, root
}

func waitUntil(t *testing.T, tt *ui.Tester, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		tt.Frame()
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for: %s (texts: %q)", msg, tt.Texts())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestDemoFallbackWhenDaemonUnavailable(t *testing.T) {
	model, err := Open(context.Background(), Options{
		Now:        fixedNow,
		Platform:   app.PlatformMacOS,
		DemoReason: "unix socket not found",
	})
	if err != nil {
		t.Fatalf("Open demo: %v", err)
	}
	defer model.Close()
	if model.Mode() != ModeDemo {
		t.Fatalf("Mode = %q, want demo", model.Mode())
	}
	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	defer tt.Close()

	if !tt.HasText("Demo") || !tt.HasText("Demo mode: unix socket not found") {
		t.Fatalf("demo mode indicators missing from texts: %q", tt.Texts())
	}
}

func TestLiveOpenLoadsRealDaemonAndReceivesEvents(t *testing.T) {
	_, link, _, session, root := startSeededDaemon(t, true)
	model, err := Open(daemontest.Context(t), Options{
		Platform: app.PlatformMacOS,
		Link:     link,
	})
	if err != nil {
		t.Fatalf("Open live: %v", err)
	}
	t.Cleanup(model.Close)

	if model.Mode() != ModeLive {
		t.Fatalf("Mode = %q, want live", model.Mode())
	}
	if model.Root() != root {
		t.Fatalf("Root = %q, want %q", model.Root(), root)
	}

	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)

	for _, want := range []string{"HoneyComb Live", "live-session", "Scorecard", "main.go"} {
		if !tt.HasText(want) {
			t.Errorf("live window missing %q", want)
		}
	}
	if tt.HasText("Demo") {
		t.Error("a live window calls itself a demo")
	}

	// Switch to session conversation and verify live event streaming on message send.
	click(t, tt, "live-session")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(model.Shell().Stage().Conversation().Messages()) >= 1
	}, "initial session messages loaded")

	beforeReloads := model.LiveReloads()
	if _, err := link.Send(daemontest.Context(t), session.ID, "Live stream ping"); err != nil {
		t.Fatalf("link.Send: %v", err)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		if model.LiveReloads() <= beforeReloads {
			return false
		}
		for _, msg := range model.Shell().Stage().Conversation().Messages() {
			if msg.Text == "Live stream ping" {
				return true
			}
		}
		return false
	}, "live event stream updates conversation")
}

func TestRealWorkspaceDeckFilesDiffPreviewPRAndTerminal(t *testing.T) {
	fakePRs := func(_ context.Context, _ string, name string, _ ...string) ([]byte, error) {
		if name != "gh" {
			return nil, fmt.Errorf("unexpected command %s", name)
		}
		return []byte(`[{"number":42,"title":"Wire live deck views","state":"OPEN","url":"https://github.com/example/hc/pull/42","headRefName":"feat/deck","baseRefName":"main","isDraft":false,"reviewDecision":"APPROVED","additions":85,"deletions":12,"updatedAt":"2026-12-19T10:00:00Z","author":{"login":"agy-1"}}]`), nil
	}

	_, link, _, _, _ := startSeededDaemon(t, false)
	model, err := Open(daemontest.Context(t), Options{
		Platform: app.PlatformMacOS,
		Link:     link,
		PRRunner: fakePRs,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(model.Close)

	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)

	// 1. Files & Editor / Diff
	click(t, tt, "main.go")
	if preview, ok := model.Shell().Deck().InlinePreview(); !ok || preview.Path != "main.go" {
		t.Fatalf("inline preview = %+v, %v", preview, ok)
	}
	click(t, tt, "Editor")
	click(t, tt, "Diff")
	if !tt.HasText("Diff viewer") || model.files.diffPath != "main.go" {
		t.Fatalf("diff viewer not showing main.go (diffPath=%q)", model.files.diffPath)
	}
	if !strings.Contains(model.files.diffOld, `println("v1")`) || !strings.Contains(model.files.diffNew, `println("v2")`) {
		t.Fatalf("diff contents unexpected: old=%q new=%q", model.files.diffOld, model.files.diffNew)
	}

	// 2. Markdown & HTML preview (plus loopback HTTP preview)
	click(t, tt, "Browser")
	click(t, tt, "Project documents")
	click(t, tt, "Preview README.md")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("Live Studio") && tt.HasText("Markdown")
	}, "Markdown file preview renders")

	click(t, tt, "Project documents")
	click(t, tt, "Preview docs/guide.html")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("Studio Guide") && tt.HasText("Pure Go HTML preview.") && tt.HasText("HTML")
	}, "HTML file preview converts to Markdown without scripts")
	if tt.HasText("alert(1)") {
		t.Fatal("script tag leaked into HTML preview")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<h1>Loopback OK</h1><p>Served over localhost.</p>"))
	}))
	defer srv.Close()
	model.navigatePreview(srv.URL)
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("Loopback OK") && tt.HasText("Served over localhost.")
	}, "loopback HTTP preview renders")

	// 3. Pull request panel
	click(t, tt, "Open a surface")
	click(t, tt, "Pull request")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("#42") && tt.HasText("Wire live deck views") && tt.HasText("Approved")
	}, "PR list renders from runner")
	click(t, tt, "PR #42 Wire live deck views")
	if model.Shell().Deck().PullRequests().Number() != 42 {
		t.Fatalf("selected PR = %d, want 42", model.Shell().Deck().PullRequests().Number())
	}

	// 4. Interactive PTY terminal + Traditional Chinese IME composition
	click(t, tt, "Open a surface")
	click(t, tt, "Terminal")
	waitUntil(t, tt, 5*time.Second, func() bool {
		status, _ := model.Terminal().Status()
		return status == termRunning
	}, "live PTY reaches running state")

	if err := tt.Focus("Terminal screen"); err != nil {
		t.Fatalf("Focus(Terminal screen): %v", err)
	}
	tt.Compose("繁", 1)
	if got := model.Terminal().Composing(); got != "繁" {
		t.Fatalf("terminal composing = %q, want 繁", got)
	}
	tt.Type(ptyEchoCommand())
	if got := model.Terminal().Composing(); got != "" {
		t.Fatalf("composing did not clear after commit: %q", got)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		rows := model.Terminal().Screen().View(0)
		for _, row := range rows {
			if strings.Contains(workspace.RowText(row), "pty-繁體中文") {
				return true
			}
		}
		return false
	}, "PTY echoes committed Traditional Chinese command")
}

// ptyEchoCommand is the line typed into the interactive terminal: a POSIX
// shell runs printf, while cmd.exe on Windows only knows echo.
func ptyEchoCommand() string {
	if runtime.GOOS == "windows" {
		return "echo pty-繁體中文\r"
	}
	return "printf 'pty-%s\\n' 繁體中文\r"
}

func TestVSCodeThemeImportJSONCAndHotSwitchPerformance(t *testing.T) {
	model, tt := newTestWindow(t)

	jsonc := `{
  // Imported VS Code theme in JSONC format
  "name": "Amber Obsidian",
  "type": "dark",
  "colors": {
    "editor.background": "#10141A",
    "editor.foreground": "#EAEFF5",
    "sideBar.background": "#0C0F14",
    "activityBar.background": "#090B0F",
    "focusBorder": "#F2A93B"
  },
  "tokenColors": [
    {
      "name": "Keyword",
      "scope": ["keyword", "keyword.control"],
      "settings": { "foreground": "#F2A93B", "fontStyle": "bold" }
    },
    {
      "name": "String",
      "scope": "string",
      "settings": { "foreground": "#7FD99B" }
    }
  ],
}`
	themePath := filepath.Join(t.TempDir(), "amber-obsidian-color-theme.jsonc")
	if err := os.WriteFile(themePath, []byte(jsonc), 0o600); err != nil {
		t.Fatal(err)
	}

	click(t, tt, "Settings")
	click(t, tt, "Open the Appearance settings page")
	press(t, tt, "Settings section Import VS Code theme")
	reveal(t, tt, "Settings body", "Import VS Code theme path")
	if err := tt.Focus("Import VS Code theme path"); err != nil {
		t.Fatalf("Focus(Import VS Code theme path): %v", err)
	}
	tt.Type(themePath)
	click(t, tt, "Import theme")

	if !strings.HasPrefix(model.Palette().ThemeID, "imported-") {
		t.Fatalf("active theme = %q, want imported-*", model.Palette().ThemeID)
	}
	edTheme := model.Palette().EditorTheme(model.Palette().UITheme(), model.Shell().TokenRules())
	wantKW, _ := parseColor("#F2A93B")
	if edTheme.Tokens[editor.TokenKeyword].Color != wantKW || !edTheme.Tokens[editor.TokenKeyword].Bold {
		t.Fatalf("imported keyword token = %+v, want %v bold", edTheme.Tokens[editor.TokenKeyword], wantKW)
	}

	// Benchmark hot switch across 20 iterations.
	start := time.Now()
	themes := []string{theme.PresetDaylightHoneycombID, model.Palette().ThemeID}
	for i := 0; i < 20; i++ {
		target := themes[i%len(themes)]
		model.act(func() error {
			_, err := model.Shell().SelectTheme(target)
			return err
		})
		tt.Frame()
	}
	perSwitch := time.Since(start) / 20
	if perSwitch > 100*time.Millisecond {
		t.Fatalf("hot switch average = %v, want < 100ms", perSwitch)
	}
}

func TestPluginSurfaceDeclarativeUIRendersAndDispatchesCommands(t *testing.T) {
	// 1. Live daemon plugin surface rendered and invoked via plugin.render & plugin.command.
	_, link, _, _, _ := startSeededDaemon(t, true)
	model, err := Open(daemontest.Context(t), Options{
		Platform: app.PlatformMacOS,
		Link:     link,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(model.Close)

	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)

	click(t, tt, "Open a surface")
	click(t, tt, "Scorecard")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("Score 7") && tt.HasText("Refresh")
	}, "live plugin declarative UI surface renders")
	click(t, tt, "Refresh")
	waitUntil(t, tt, 5*time.Second, func() bool {
		sf := model.pluginSurfaces["scorecard-surface"]
		return sf != nil && strings.Contains(sf.lastEvent, "scorecard.refresh")
	}, "plugin button click dispatches command")

	// 2. Demo plugin declarative UI form validates & updates table via pluginui.
	demoModel, demoTT := newTestWindow(t)
	click(t, demoTT, "Open a surface")
	click(t, demoTT, "Review notes")
	if !demoTT.HasText("Record Review Note") || !demoTT.HasText("Theme hot switch") {
		t.Fatalf("demo plugin surface missing expected nodes: %q", demoTT.Texts())
	}
	if err := demoTT.Focus("Field item"); err != nil {
		t.Fatalf("Focus(Field item): %v", err)
	}
	demoTT.Type("Plugin UI verified")
	click(t, demoTT, "Add note")
	if !demoTT.HasText("Plugin UI verified") {
		t.Fatalf("submitted form row missing from plugin table: %q", demoTT.Texts())
	}
	_ = demoModel
}

// TestOpeningASessionNeverLooksEmptyFirst proves a session with messages does
// not invite the first one while its transcript is on the way.
func TestOpeningASessionNeverLooksEmptyFirst(t *testing.T) {
	daemon, _, _, _, _ := startSeededDaemon(t, false)
	stub := &agentStub{messages: make(chan struct{})}
	model, tt := openLiveWindow(t, Options{Link: stub.front(t, daemon.Socket)})
	click(t, tt, "live-session")
	tt.Frame()
	if tt.HasText(model.emptyConversationText()) {
		t.Error("the session looks empty while its messages are on the way")
	}
	close(stub.messages)
	waitUntil(t, tt, daemonlink.DefaultTimeout, func() bool {
		return tt.HasText("Initial live transcript message")
	}, "the transcript of the session")
}

// TestThreePlusProjectsUseSupportedRailAccents proves a workspace with three or
// more projects normalizes every rail slot to a supported accent token so
// initial shell assembly and subsequent snapshot reloads both succeed.
func TestThreePlusProjectsUseSupportedRailAccents(t *testing.T) {
	snap := daemonlink.Snapshot{
		Projects: []daemonlink.Project{
			{ID: "p1", Name: "Alpha", RootPath: t.TempDir()},
			{ID: "p2", Name: "Beta", RootPath: t.TempDir()},
			{ID: "p3", Name: "Gamma", RootPath: t.TempDir()},
			{ID: "p4", Name: "Delta", RootPath: t.TempDir()},
		},
	}
	ws := snapshotWorkspace(snap)
	if len(ws.Projects) != 4 {
		t.Fatalf("len(ws.Projects) = %d, want 4", len(ws.Projects))
	}
	shell, err := app.NewShell(app.Options{
		Config:   app.DefaultConfig(),
		Projects: ws.Projects,
		Platform: app.PlatformMacOS,
		Now:      fixedNow,
	})
	if err != nil {
		t.Fatalf("app.NewShell with 4 projects failed: %v", err)
	}
	for i, slot := range ws.Projects {
		want := supportedRailAccents[i%len(supportedRailAccents)]
		if slot.Accent != want {
			t.Errorf("project %q accent = %q, want %q", slot.ID, slot.Accent, want)
		}
	}
	if err := shell.ReplaceWorkspace(snapshotWorkspace(snap)); err != nil {
		t.Fatalf("ReplaceWorkspace with 4 projects failed: %v", err)
	}
}
