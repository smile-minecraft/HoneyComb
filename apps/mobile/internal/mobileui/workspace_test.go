package mobileui

import (
	"context"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

const workspaceExampleSource = `package garden

import "fmt"

// Inventory prints our herbs.
func Inventory() {
    herbs := []string{"mint"}
    for _, herb := range herbs {
        fmt.Println(herb)
    }
}
`

type workspaceFixture struct {
	*harness
	inputs []string
	starts []string
	lists  []string
	sizes  []terminalSize
	closes int
}

func newWorkspaceFixture(t *testing.T, width, height float32, light bool) *workspaceFixture {
	t.Helper()
	palette := DefaultPalette()
	if light {
		palette = DaylightPalette()
	}
	theme, err := app.NewTheme(palette)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, ctl: app.NewController(theme, nil)}
	f := &workspaceFixture{harness: h}
	if err := h.ctl.Bots().ApplyBots(testBots()); err != nil {
		t.Fatal(err)
	}
	h.ctl.Agent().SetProjects([]app.ProjectOption{{ID: "garden", Name: "Greenhouse"}, {ID: "tools", Name: "Tools"}})
	w := h.ctl.Workspace()
	h.model, err = NewModel(h.ctl, Options{
		Async:       func(fn func()) { fn() },
		SendMessage: func(context.Context, app.SendRequest) error { return nil },
		ListFiles: func(ctx context.Context, id string) (client.ProjectFilesResult, error) {
			f.lists = append(f.lists, id)
			request := w.SetTreeLoading(ctx, id)
			result := client.ProjectFilesResult{
				ProjectID: id,
				Entries: []client.ProjectFileEntry{
					{Path: "cmd", Dir: true},
					{Path: "cmd/inventory", Dir: true},
					{Path: "cmd/inventory/main.go", Size: int64(len(workspaceExampleSource))},
					{Path: "internal", Dir: true},
					{Path: "internal/seed.go", Size: 1834},
					{Path: "notes", Dir: true},
					{Path: "notes/watering.md", Size: 732},
					{Path: "go.mod", Size: 76},
					{Path: "readme.md", Size: 3620},
					{Path: "seed-catalog.bin", Size: 18480},
					{Path: "truncated.log", Size: 262144},
				},
				Truncated: id == "tools",
			}
			w.SetProjectFiles(request, result, nil)
			return result, nil
		},
		ReadFile: func(ctx context.Context, id, path string) (client.ProjectFileContent, error) {
			request := w.SetFileLoading(ctx, id, path)
			content := client.ProjectFileContent{ProjectID: id, Path: path, Content: workspaceExampleSource, Size: int64(len(workspaceExampleSource))}
			switch path {
			case "seed-catalog.bin":
				content.Content, content.Binary, content.Size = "", true, 18480
			case "truncated.log":
				content.Content, content.Truncated, content.Size = "preview of a long log", true, 262144
			case "go.mod":
				err := errors.New("Preview unavailable")
				w.SetFileContent(request, client.ProjectFileContent{}, err)
				return client.ProjectFileContent{}, err
			}
			w.SetFileContent(request, content, nil)
			return content, nil
		},
		StartTerminal: func(_ context.Context, project string, cols, rows uint16) error {
			f.starts = append(f.starts, project)
			f.sizes = append(f.sizes, terminalSize{cols, rows})
			w.SetTerminal(app.TerminalState{Status: app.TerminalConnecting, ProjectID: project})
			w.SetTerminal(app.TerminalState{Status: app.TerminalRunning, PTYID: "terminal-fixture", ProjectID: project, Title: "Shell"})
			w.AppendTerminalOutput("terminal-fixture", []byte("$ pwd\r\n/workspace/greenhouse\r\n\r\n$ go test ./...\r\nok   greenhouse/cmd/inventory\r\nok   greenhouse/internal\r\n\r\n$ "))
			return nil
		},
		WriteTerminal: func(_ context.Context, data []byte) error {
			f.inputs = append(f.inputs, string(data))
			w.AppendTerminalOutput("terminal-fixture", data)
			return nil
		},
		ResizeTerminal: func(_ context.Context, cols, rows uint16) error {
			f.sizes = append(f.sizes, terminalSize{cols, rows})
			return nil
		},
		CloseTerminal: func(context.Context) error {
			f.closes++
			w.SetTerminal(app.TerminalState{Status: app.TerminalIdle, ProjectID: w.Terminal().ProjectID})
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.model.SetLink(LinkState{Label: "Connected", Online: true})
	h.tt = ui.NewTester(h.model.View, width, height)
	t.Cleanup(h.tt.Close)
	return f
}

func (f *workspaceFixture) wantElement(label string) ui.Rect {
	f.t.Helper()
	rect, ok := f.tt.Find(label)
	if !ok || rect.W <= 0 || rect.H <= 0 {
		f.t.Fatalf("no visible %q: %v (texts %q)", label, rect, f.tt.Texts())
	}
	return rect
}

func (f *workspaceFixture) wantNoElement(label string) {
	f.t.Helper()
	if rect, found := f.tt.Find(label); found {
		f.t.Fatalf("%q is still mounted at %v", label, rect)
	}
}

func (f *workspaceFixture) expandInventory() {
	f.t.Helper()
	f.click("cmd")
	f.click("cmd/inventory")
	f.wantElement("cmd/inventory/main.go")
}

func TestWorkspacePhoneFilesAndBothEntrances(t *testing.T) {
	f := newWorkspaceFixture(t, phoneWidth, phoneHeight, false)
	f.selectTab(app.TabAgent)
	wantTarget(t, f.tt, ui.RoleButton, "Files", phoneWidth, phoneHeight)
	wantTarget(t, f.tt, ui.RoleButton, "Terminal", phoneWidth, phoneHeight)
	if err := f.tt.Click("Files"); err != nil {
		t.Fatal(err)
	}
	entering := f.wantElement("Workspace")
	f.tt.Advance(time.Second)
	sheet := f.wantElement("Workspace")
	if entering.Y <= sheet.Y {
		t.Fatalf("bottom sheet did not enter from the bottom: %v to %v", entering, sheet)
	}
	if sheet.Y < phoneHeight*.18 || sheet.Y > phoneHeight*.22 || sheet.Y+sheet.H < phoneHeight-.5 || sheet.Y+sheet.H > phoneHeight+.5 {
		t.Fatalf("bottom sheet has bounds %v, want approximately 80%% height anchored to the bottom", sheet)
	}
	f.wantElement("File tree")
	f.wantNoElement("cmd/inventory")
	f.expandInventory()
	f.click("cmd")
	f.wantNoElement("cmd/inventory")
	f.click("Search files")
	f.tt.Type("main.go")
	f.wantElement("cmd/inventory/main.go")
	f.wantNoElement("seed-catalog.bin")
	f.click("cmd/inventory/main.go")
	f.wantElement("Read-only code")
	f.wantText("package garden")
	f.wantText("1")
	f.click("Back to files")
	f.wantElement("File tree")
	f.tt.Key(0, ui.KeyEscape)
	f.tt.Advance(time.Second)
	f.wantNoElement("Workspace")
	f.click("Files")
	f.tt.ClickAt(ui.Point{X: phoneWidth / 2, Y: sheet.Y / 2})
	f.tt.Advance(time.Second)
	f.wantNoElement("Workspace")
	f.click("Files")
	grabber := f.wantElement("Workspace drag handle")
	f.tt.UsePointer(ui.PointerTouch, 1)
	from := grabber.Center()
	f.tt.Drag(from, ui.Point{X: from.X, Y: from.Y + 210})
	f.tt.Advance(time.Second)
	f.wantNoElement("Workspace")

	f.openDrawer()
	f.wantElement("Workspace shortcuts")
	f.click("Terminal")
	f.wantElement("Terminal output")
	f.click("Files")
	f.wantElement("File tree")
	f.click("Close workspace")
	f.wantNoElement("Terminal output")

	f.click("Terminal")
	f.wantElement("Terminal command")
	f.click("Close workspace")
	f.openDrawer()
	f.click("Files")
	f.wantElement("File tree")
	if got := f.ctl.ActiveTab(); got != app.TabAgent {
		t.Fatalf("workspace changed the active tab to %s", got)
	}
	f.click("Close workspace")
	f.selectTab(app.TabBots)
	f.wantNoElement("Files")
	f.wantNoElement("Terminal")
}

func TestWorkspacePhoneBinaryTruncationAndRetry(t *testing.T) {
	f := newWorkspaceFixture(t, phoneWidth, phoneHeight, true)
	f.selectTab(app.TabAgent)
	f.click("Files")
	f.click("seed-catalog.bin")
	f.wantText("Binary file")
	f.wantNoElement("Read-only code")
	f.click("Back to files")
	f.click("truncated.log")
	f.wantText("256.0 KiB  ·  Truncated")
	f.wantText("preview of a long log")
	f.click("Back to files")
	f.click("go.mod")
	f.wantText("Preview unavailable")
	f.wantElement("Retry file")
}

func TestWorkspaceTerminalInputAndClose(t *testing.T) {
	f := newWorkspaceFixture(t, phoneWidth, phoneHeight, false)
	f.selectTab(app.TabAgent)
	f.click("Terminal")
	f.wantText("Ready")
	f.click("Start")
	f.wantText("Running")
	f.click("Terminal command")
	f.tt.Type("echo companion-pty-ok")
	f.click("Send terminal command")
	f.click("Tab")
	f.click("Ctrl+C")
	want := []string{"echo companion-pty-ok\n", "\t", "\x03"}
	if !slices.Equal(f.inputs, want) {
		t.Fatalf("terminal inputs = %q, want %q", f.inputs, want)
	}
	if output := f.ctl.Workspace().TerminalOutput(); !strings.Contains(output, "echo companion-pty-ok") {
		t.Fatalf("echo is missing from terminal output: %q", output)
	}
	f.click("Clear terminal output")
	if output := f.ctl.Workspace().TerminalOutput(); output != "" {
		t.Fatalf("terminal still has output: %q", output)
	}
	f.click("Restart")
	if !slices.Equal(f.starts, []string{"garden", "garden"}) {
		t.Fatalf("terminal starts = %v", f.starts)
	}
	f.click("Close terminal")
	if f.closes != 1 {
		t.Fatalf("close calls = %d", f.closes)
	}
	f.wantText("Ready")
	f.model.SetLink(LinkState{Label: "Offline"})
	f.tt.Frame()
	f.wantText("Offline")
}

func TestWorkspaceKeepsPermissionBesideAgentComposer(t *testing.T) {
	f := newWorkspaceFixture(t, 1024, 768, true)
	f.applyAgent(testSessions()...)
	f.selectAgent("session-core", testSessionState("session-core"))
	f.click("Agent")

	const question = "Agent question Run the test suite?"
	before := f.wantElement(question)
	f.click("Terminal")
	card := f.wantElement(question)
	composer := f.wantElement(AgentComposerLabel)
	stage := f.wantElement("Studio stage")
	right := f.wantElement("Workspace right sidebar")
	if card.X < stage.X+12 || card.X+card.W > right.X-12 {
		t.Fatalf("permission card %v leaves the Studio stage %v beside %v", card, stage, right)
	}
	if card.Y+card.H > composer.Y || composer.Y-card.Y-card.H > 30 || card.Y < before.Y-32 {
		t.Fatalf("permission card %v did not stay above the composer %v when the workspace opened, previously %v", card, composer, before)
	}
	var actions []ui.Rect
	for _, name := range []string{"Allow this time", "Allow for this session", "No thanks"} {
		actions = append(actions, f.wantElement("Answer Run the test suite? with "+name))
	}
	if actions[0].Y != actions[1].Y || actions[1].Y != actions[2].Y {
		t.Fatalf("permission choices did not fit one row beside Workspace: %v", actions)
	}
	f.click("Close workspace panel")
	f.wantElement(question)

	f.tt.Resize(phoneWidth, phoneHeight)
	f.tt.Frame()
	phoneCard := f.wantElement(question)
	phoneComposer := f.wantElement(AgentComposerLabel)
	if phoneCard.Y+phoneCard.H > phoneComposer.Y {
		t.Fatalf("phone permission card %v should remain above the composer %v", phoneCard, phoneComposer)
	}
}

func TestWorkspaceTabletSidebarAndProjectSwitch(t *testing.T) {
	f := newWorkspaceFixture(t, 1024, 768, true)
	sessions := append(testSessions(), client.Session{
		ID: "session-tools", ProjectID: "tools", Title: "Tools pass", Tier: "standard",
		Agent: "opencode", CreatedAt: testTime, UpdatedAt: testTime,
	})
	f.applyAgent(sessions...)
	f.selectAgent("session-core", testSessionState("session-core"))
	f.click("Agent")
	filesRow := f.wantElement("Files")
	if filesRow.H != sidebarRowHeight {
		t.Fatalf("Studio workspace row height = %g", filesRow.H)
	}
	f.tt.ClickAt(filesRow.Center())
	f.tt.Frame()
	panel := f.wantElement("Workspace right sidebar")
	stage := f.wantElement("Studio stage")
	if panel.W != 360 || stage.X+stage.W > panel.X || panel.X+panel.W != 1024 || stage.W < 340 {
		t.Fatalf("stage %v and right sidebar %v should sit side by side", stage, panel)
	}
	f.wantNoElement("Workspace project")
	// Opening the right workspace auto-collapses the left project list on tablet.
	if stage.W < 580 {
		t.Fatalf("stage %v should auto-collapse the project list when workspace opens", stage)
	}
	f.click("Toggle project list")
	if narrower := f.wantElement("Studio stage"); narrower.W >= stage.W {
		t.Fatalf("stage did not shrink when project list reopened: %v vs %v", narrower, stage)
	}
	f.click("Toggle project list")
	if restored := f.wantElement("Studio stage"); restored.W != stage.W {
		t.Fatalf("stage did not collapse back: %v vs %v", restored, stage)
	}
	f.wantElement("Stage header")
	f.wantElement("File tree")
	f.expandInventory()
	f.click("cmd/inventory/main.go")
	f.wantElement("File viewer")
	f.wantNoElement("File tree")
	f.wantText("package garden")
	f.click("Back to files")
	f.wantElement("File tree")
	// Switching to a session in another project automatically switches Workspace
	// to that project without any manual project selector.
	f.selectAgent("session-tools", testSessionState("session-tools"))
	f.tt.Frame()
	f.wantText("File list truncated")
	if got := f.lists[len(f.lists)-1]; got != "tools" {
		t.Fatalf("tree request used project %q, want tools", got)
	}
	// The selected navigation row closes the right panel without leaving Agent.
	f.click("Toggle project list")
	f.tt.ClickAt(filesRow.Center())
	f.tt.Frame()
	f.wantNoElement("Workspace right sidebar")
	if f.ctl.ActiveTab() != app.TabAgent {
		t.Fatalf("opening and closing Workspace changed the Studio tab")
	}

	f.tt.ClickAt(filesRow.Center())
	f.tt.Frame()
	panel = f.wantElement("Workspace right sidebar")
	f.tt.ClickAt(ui.Point{X: panel.X + panel.W*.62, Y: panel.Y + 26})
	f.tt.Frame()
	f.wantElement("Terminal output")
	f.wantNoElement("File tree")
	f.click("Start")
	f.wantText("Running")
	if !slices.Equal(f.starts, []string{"tools"}) {
		t.Fatalf("terminal starts = %v, want tools", f.starts)
	}
	// Non-Agent overview views ban the right Workspace panel so they get the full stage.
	f.click("Usage")
	f.wantNoElement("Workspace right sidebar")
	if f.ctl.ActiveTab() != app.TabUsage {
		t.Fatalf("Usage did not switch the Studio stage")
	}
	// Returning to Agent restores the previously opened Terminal pane.
	f.click("Agent")
	f.wantElement("Terminal output")
	f.tt.Resize(720, 820)
	f.tt.Frame()
	smallPanel := f.wantElement("Workspace right sidebar")
	smallStage := f.wantElement("Studio stage")
	if smallStage.W < 220 || smallStage.X+smallStage.W > smallPanel.X || smallPanel.X+smallPanel.W != 720 {
		t.Fatalf("narrow tablet stage %v and right panel %v", smallStage, smallPanel)
	}
	if len(f.sizes) < 2 || f.sizes[0].cols <= f.sizes[len(f.sizes)-1].cols {
		t.Fatalf("terminal size did not shrink with the Workspace panel: %v", f.sizes)
	}
	f.click("Close workspace panel")
	f.wantNoElement("Workspace right sidebar")
	f.wantElement("Stage header")
}

// The tester captures the same live views driven by the controls above. An
// explicitly provided directory keeps ordinary test runs free of PNG artifacts.
func TestWorkspaceScreens(t *testing.T) {
	dir := os.Getenv("HC_COMPANION_WORKSPACE_SCREENSHOTS")
	for _, screen := range []struct {
		name          string
		width, height float32
		light         bool
		view          string
	}{
		{"companion-phone-trigger-dark", 390, 844, false, "trigger"},
		{"companion-files-phone-dark", 390, 844, false, "tree"},
		{"companion-files-phone-light", 390, 844, true, "file"},
		{"companion-terminal-phone-dark", 390, 844, false, "terminal"},
		{"companion-files-tablet-light", 1024, 768, true, "tree"},
		{"companion-terminal-tablet-dark", 1024, 768, false, "terminal"},
	} {
		t.Run(screen.name, func(t *testing.T) {
			f := newWorkspaceFixture(t, screen.width, screen.height, screen.light)
			if screen.width >= tabletBreakpoint {
				f.applyAgent(testSessions()...)
				f.selectAgent("session-core", testSessionState("session-core"))
				f.click("Agent")
			} else {
				f.selectTab(app.TabAgent)
			}
			switch screen.view {
			case "trigger":
				wantTarget(t, f.tt, ui.RoleButton, "Files", screen.width, screen.height)
				wantTarget(t, f.tt, ui.RoleButton, "Terminal", screen.width, screen.height)
			case "terminal":
				f.click("Terminal")
				f.click("Start")
				output := f.wantElement("Terminal output")
				command := f.wantElement("Terminal command")
				if output.Y+output.H > command.Y || command.Y+command.H > screen.height || command.Y+command.H < screen.height-20 {
					t.Fatalf("terminal output %v and command %v overlap or overflow", output, command)
				}
			default:
				f.click("Files")
				f.expandInventory()
				if screen.view == "file" {
					f.click("cmd/inventory/main.go")
					f.wantElement("Read-only code")
				}
			}
			if dir != "" {
				path := filepath.Join(dir, screen.name+".png")
				file, err := os.Create(path)
				if err != nil {
					t.Fatal(err)
				}
				encodeErr := png.Encode(file, f.tt.Image())
				closeErr := file.Close()
				if err := errors.Join(encodeErr, closeErr); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
