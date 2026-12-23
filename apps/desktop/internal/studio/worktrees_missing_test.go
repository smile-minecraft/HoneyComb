package studio

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
)

// TestOpenEditorSaysItsCopyWentAway keeps the editor on screen while the copy
// folder is deleted: the notice must come without another click.
func TestOpenEditorSaysItsCopyWentAway(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := newWTFake(t, root)
	fake.addSession(daemonlink.Session{
		ID: "sess-a", Title: "Copy session",
		Worktree: &daemonlink.SessionWorktree{Path: copyPath, Branch: "feat/copy"},
	})
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.Root() == copyPath && tt.HasText("copy.txt") }, "the copy files")
	click(t, tt, "Editor")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.shell.Deck().Active() == deck.TabEditor && !tt.HasText("Nothing is read from the project folder in its place.")
	}, "the editor of the copy")
	if err := os.RemoveAll(copyPath); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	if err := model.applySnapshot(fake.snapshot()); err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("Nothing is read from the project folder in its place.")
	}, "the open editor to say its copy went away")
}

// TestOpenPreviewSaysItsCopyWentAway does the same with a previewed document,
// and brings the folder back afterwards.
func TestOpenPreviewSaysItsCopyWentAway(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "notes.md")
	fake := newWTFake(t, root)
	fake.addSession(daemonlink.Session{
		ID: "sess-a", Title: "Copy session",
		Worktree: &daemonlink.SessionWorktree{Path: copyPath, Branch: "feat/copy"},
	})
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.Root() == copyPath }, "the copy folder")
	model.navigatePreview("notes.md")
	waitUntil(t, tt, 5*time.Second, func() bool {
		preview, prevErr := model.Preview()
		return preview.Source != "" && prevErr == ""
	}, "the preview of the copy")
	if err := os.RemoveAll(copyPath); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	if err := model.applySnapshot(fake.snapshot()); err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	if _, prevErr := model.Preview(); !strings.Contains(prevErr, "no longer exists") {
		t.Fatalf("preview error = %q, want it to say the copy is gone", prevErr)
	}
	if err := os.MkdirAll(copyPath, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(copyPath, "notes.md"), []byte("back again\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := model.applySnapshot(fake.snapshot()); err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		preview, prevErr := model.Preview()
		return prevErr == "" && strings.Contains(preview.Markdown, "back again")
	}, "the preview to read the folder that came back")
}

// TestOpenDiffForgetsTheReasonOnceItsCopyIsBack brings a clean folder back:
// with no changed file to load, nothing else would take the reason away.
func TestOpenDiffForgetsTheReasonOnceItsCopyIsBack(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := newWTFake(t, root)
	fake.addSession(daemonlink.Session{
		ID: "sess-a", Title: "Copy session",
		Worktree: &daemonlink.SessionWorktree{Path: copyPath, Branch: "feat/copy"},
	})
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.Root() == copyPath && tt.HasText("copy.txt") }, "the copy files")
	click(t, tt, "Editor")
	click(t, tt, "Diff")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("No uncommitted changes in this workspace.") }, "the clean diff")
	if err := os.RemoveAll(copyPath); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	if err := model.applySnapshot(fake.snapshot()); err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("no longer exists") }, "the diff to say its copy went away")
	if err := os.MkdirAll(copyPath, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(copyPath, "copy.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := model.applySnapshot(fake.snapshot()); err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("No uncommitted changes in this workspace.") && !tt.HasText("no longer exists")
	}, "the clean diff again")
}

// TestOpenTerminalStartsOverOnceItsCopyIsBack keeps the terminal on screen
// while the copy goes and comes back: it ends, says why, and opens a shell in
// the folder that is there again.
func TestOpenTerminalStartsOverOnceItsCopyIsBack(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := newWTFake(t, root)
	fake.addSession(daemonlink.Session{
		ID: "sess-a", Title: "Copy session",
		Worktree: &daemonlink.SessionWorktree{Path: copyPath, Branch: "feat/copy"},
	})
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.Root() == copyPath }, "the copy folder")
	click(t, tt, "Open a surface")
	click(t, tt, "Terminal")
	running := func() bool {
		status, _ := model.Terminal().Status()
		return status == termRunning
	}
	waitUntil(t, tt, 5*time.Second, running, "the shell of the copy")
	if err := os.RemoveAll(copyPath); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	if err := model.applySnapshot(fake.snapshot()); err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("no longer exists") }, "the open terminal to say its copy went away")
	if err := os.MkdirAll(copyPath, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := model.applySnapshot(fake.snapshot()); err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		return running() && !tt.HasText("no longer exists")
	}, "a shell in the folder that came back")
	if got := len(fake.recorded("pty.start")); got != 2 {
		t.Fatalf("pty.start called %d times, want one shell before and one after", got)
	}
}

// TestACopyThatCannotBeReadYetIsNotBack puts something in the place of the
// folder that cannot be scanned: the window keeps saying the copy is missing
// and picks it up once it can be read.
func TestACopyThatCannotBeReadYetIsNotBack(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		// Neither keeps the owner of a folder from reading it.
		return
	}
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "notes.md")
	fake := newWTFake(t, root)
	fake.addSession(daemonlink.Session{
		ID: "sess-a", Title: "Copy session",
		Worktree: &daemonlink.SessionWorktree{Path: copyPath, Branch: "feat/copy"},
	})
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.Root() == copyPath }, "the copy folder")
	model.navigatePreview("notes.md")
	waitUntil(t, tt, 5*time.Second, func() bool {
		preview, _ := model.Preview()
		return preview.Source != ""
	}, "the preview of the copy")
	look := func() {
		t.Helper()
		if err := model.applySnapshot(fake.snapshot()); err != nil {
			t.Fatalf("applySnapshot: %v", err)
		}
	}
	if err := os.RemoveAll(copyPath); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	look()
	if err := os.MkdirAll(copyPath, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(copyPath, "notes.md"), []byte("back again\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.Chmod(copyPath, 0); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(copyPath, 0o755) })
	look()
	if !model.ws.gone {
		t.Fatal("a folder that cannot be read was taken for the copy that came back")
	}
	if err := os.Chmod(copyPath, 0o755); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	look()
	waitUntil(t, tt, 5*time.Second, func() bool {
		preview, prevErr := model.Preview()
		return !model.ws.gone && prevErr == "" && strings.Contains(preview.Markdown, "back again")
	}, "the preview to read the folder once it can be read")
}

// TestMissingWorkingCopyExplainsItselfEverywhere deletes the copy folder from
// outside, then checks files, diff, terminal and pull requests all say the copy
// is gone and never fall back to the project folder.
func TestMissingWorkingCopyExplainsItselfEverywhere(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := newWTFake(t, root)
	fake.addSession(daemonlink.Session{
		ID: "sess-a", Title: "Copy session",
		Worktree: &daemonlink.SessionWorktree{Path: copyPath, Branch: "feat/copy"},
	})
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("copy.txt") }, "the copy files")
	if err := os.RemoveAll(copyPath); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	snap := fake.snapshot()
	if err := model.applySnapshot(snap); err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	if !model.ws.gone {
		t.Fatal("the workspace did not notice its copy folder went away")
	}
	if got := model.Root(); got != copyPath {
		t.Fatalf("Root() = %q, want the missing copy %q, not the project folder", got, copyPath)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("no longer exists") && !tt.HasText("root.txt")
	}, "files to say the copy is gone without showing the project folder")
	if len(model.ChangedFiles()) != 0 {
		t.Fatalf("changed files = %v, want none from the project folder", model.ChangedFiles())
	}
	click(t, tt, "Editor")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.shell.Deck().Active() == deck.TabEditor && tt.HasText("Nothing is read from the project folder in its place.")
	}, "the editor to explain the missing copy")
	click(t, tt, "Open a surface")
	click(t, tt, "Terminal")
	waitUntil(t, tt, 5*time.Second, func() bool {
		status, detail := model.Terminal().Status()
		return model.shell.Deck().Active() == deck.TabTerminal && status == "failed" && strings.Contains(detail, copyPath)
	}, "the terminal to explain the missing copy")
	status, detail := model.Terminal().Status()
	if status != "failed" || !strings.Contains(detail, copyPath) {
		t.Fatalf("terminal status = %q, %q, want failed with the copy path", status, detail)
	}
	if got := len(fake.recorded("pty.start")); got != 0 {
		t.Fatalf("pty.start called %d times for a missing copy, want 0", got)
	}
	click(t, tt, "Open a surface")
	click(t, tt, "Pull request")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.shell.Deck().Active() == deck.TabPullRequest && tt.HasText("Pull requests") && tt.HasText("Nothing is read from the project folder in its place.")
	}, "the pull request panel to explain the missing copy")
}
