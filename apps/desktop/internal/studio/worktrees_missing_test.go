package studio

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
)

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
