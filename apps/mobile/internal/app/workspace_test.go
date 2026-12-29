package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

func workspaceController() *Controller {
	ctl := NewController(Theme{}, nil)
	ctl.Agent().SetProjects([]ProjectOption{{ID: "garden"}, {ID: "shed"}})
	return ctl
}

func TestWorkspaceKeepsOnlyCurrentFileRequests(t *testing.T) {
	ctl := workspaceController()
	w := ctl.Workspace()
	ctx := context.Background()
	if got := w.SelectedProjectID(); got != "garden" {
		t.Fatalf("default project = %q, want garden", got)
	}
	tree := w.SetTreeLoading(ctx, "garden")
	older := w.SetFileLoading(ctx, "garden", "old.txt")
	current := w.SetFileLoading(ctx, "garden", "roses.txt")
	w.SetFileContent(older, client.ProjectFileContent{Path: "old.txt"}, nil)
	if got := w.Files(); got.SelectedPath != "roses.txt" || !got.FileLoading || !got.TreeLoading {
		t.Fatalf("stale file read changed the current read: %+v", got)
	}
	w.SetFileContent(current, client.ProjectFileContent{Path: "roses.txt", Content: "red"}, nil)
	result := client.ProjectFilesResult{Entries: []client.ProjectFileEntry{{Path: "roses.txt"}}, Truncated: true}
	w.SetProjectFiles(tree, result, nil)
	result.Entries[0].Path = "updated"
	files := w.Files()
	files.Entries[0].Path = "changed copy"
	if got := w.Files(); got.Entries[0].Path != "roses.txt" || !got.Truncated || got.FileContent.Content != "red" ||
		got.FileLoading || got.TreeLoading {
		t.Fatalf("the completed reads = %+v", got)
	}

	w.SetSelectedProjectID("shed")
	tree = w.SetTreeLoading(ctx, "shed")
	read := w.SetFileLoading(ctx, "shed", "tools.txt")
	w.ClearFile()
	w.SetFileContent(read, client.ProjectFileContent{Path: "tools.txt"}, nil)
	readCtx, cancelRead := context.WithCancel(ctx)
	cancelRead()
	w.SetFileLoading(readCtx, "shed", "ignored.txt")
	w.SetProjectFiles(tree, client.ProjectFilesResult{}, errors.New("tree failed"))
	if got := w.Files(); got.SelectedPath != "" || len(got.Entries) != 0 || got.TreeError != "tree failed" || got.FileLoading || got.Truncated {
		t.Fatalf("files of shed = %+v", got)
	}
	ctl.Agent().SetProjects([]ProjectOption{{ID: "garden"}})
	if got := w.SelectedProjectID(); got != "garden" {
		t.Fatalf("fallback after project removal = %q, want garden", got)
	}
	if got := w.Files(); got.TreeError != "" {
		t.Fatalf("removed project's tree error is visible: %+v", got)
	}
}

func TestWorkspaceTerminalCleansControlSequencesAcrossFrames(t *testing.T) {
	w := workspaceController().Workspace()
	w.SetTerminal(TerminalState{Status: TerminalRunning, PTYID: "current"})
	for _, chunk := range []string{
		"\x1b[3", "1mred\x1b[0m\r", "\n\x1b]0;title", "\x1b", "\\",
		"downloading 33%\r", "\x1b[2K", "done\r\n\x1b]8;;https://example.test\x07link\x1b]8;;\x07",
		"\n\tvalue\x07",
	} {
		w.AppendTerminalOutput("current", []byte(chunk))
	}
	w.AppendTerminalOutput("old", []byte("obsolete"))
	if got, want := w.TerminalOutput(), "red\ndone\nlink\n\tvalue"; got != want {
		t.Fatalf("terminal output = %q, want %q", got, want)
	}
	w.AppendTerminalOutput("current", []byte("\x1b]0;partial"))
	w.ClearTerminalOutput()
	w.AppendTerminalOutput("current", []byte("title\x07fresh"))
	if got := w.TerminalOutput(); got != "fresh" {
		t.Fatalf("after clearing = %q, want fresh", got)
	}
}

func TestWorkspaceTerminalWrapsAt64KiB(t *testing.T) {
	w := workspaceController().Workspace()
	w.SetTerminal(TerminalState{Status: TerminalRunning, PTYID: "pty"})
	w.AppendTerminalOutput("pty", []byte("stale\n"+strings.Repeat("x", terminalOutputLimit-3)))
	w.AppendTerminalOutput("pty", []byte("end"))
	if got := w.TerminalOutput(); got != strings.Repeat("x", terminalOutputLimit-3)+"end" {
		t.Fatalf("scrollback length = %d, correct tail = %t", len(got), strings.HasSuffix(got, "end"))
	}
	w.AppendTerminalOutput("pty", []byte("\roverwritten\n"))
	if got := w.TerminalOutput(); got != "overwritten\n" {
		t.Fatalf("wrapped output retained %d bytes after replacement, want only the new line", len(got))
	}
	w.SetTerminal(TerminalState{Status: TerminalConnecting})
	if got := w.TerminalOutput(); got != "" {
		t.Fatalf("new terminal starts with %q", got)
	}
}

func TestWorkspaceConcurrentReadsAndOutput(t *testing.T) {
	w := workspaceController().Workspace()
	w.SetTerminal(TerminalState{Status: TerminalRunning, PTYID: "pty"})
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			for range 200 {
				request := w.SetTreeLoading(context.Background(), "garden")
				w.SetProjectFiles(request, client.ProjectFilesResult{}, nil)
				w.AppendTerminalOutput("pty", []byte("line\r\n"))
				_ = w.TerminalOutput()
				_ = w.Terminal()
				_ = w.Files()
			}
		})
	}
	wg.Wait()
	if got := w.TerminalOutput(); got != strings.Repeat("line\n", 1200) {
		t.Fatalf("concurrent scrollback has %d bytes, want 6000", len(got))
	}
}
