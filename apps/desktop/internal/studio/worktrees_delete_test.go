package studio

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

func dirtyWorktreeFake(t *testing.T, root, copyPath string) *wtFake {
	t.Helper()
	fake := newWTFake(t, root)
	fake.addSession(daemonlink.Session{
		ID: "sess-a", Title: "Copy session",
		Worktree: &daemonlink.SessionWorktree{Path: copyPath, Branch: "feat/copy"},
	})
	fake.checkInfo["sess-a"] = daemonlink.SessionWorktreeCheckSession{
		Exists: true, Path: copyPath, Branch: "feat/copy",
		Uncommitted: true, Untracked: true, Unpushed: true, Ignored: true,
		NeedsConfirmation: true,
		Reason:            "The working copy has changes that are not committed, not pushed or ignored.",
	}
	return fake
}

func waitWorktreeConfirm(t *testing.T, model *Model, tt *ui.Tester) {
	t.Helper()
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.worktreeDelete.open.Peek() && model.worktreeDelete.phase == "confirm" && !model.worktreeDelete.loading
	}, "the question about the working copy")
}

// TestDeleteSessionAsksAboutTheCopyAndKeepsIt covers the safest answer: the
// daemon says the copy holds work, Studio lists what it holds, and keeping the
// copy deletes only the session.
func TestDeleteSessionAsksAboutTheCopyAndKeepsIt(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := dirtyWorktreeFake(t, root, copyPath)
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	model.deleteSession("sess-a")
	model.deleteSession("sess-a")
	waitWorktreeConfirm(t, model, tt)
	for _, want := range []string{
		"Delete session", "Keep copy and delete session", "Delete copy too", "Cancel",
		"Uncommitted changes in tracked files", "Untracked files",
		"Commits that no remote branch holds", "Ignored files, such as .env",
		copyPath, "feat/copy", "not pushed or ignored",
	} {
		if !tt.HasText(want) {
			t.Errorf("the question is missing %q: %q", want, tt.Texts())
		}
	}
	if got := len(fake.recorded(daemonlink.MethodSessionDelete)); got != 1 {
		t.Fatalf("session.delete called %d times from a double click, want 1", got)
	}
	click(t, tt, "Keep copy and delete session")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.worktreeDelete.phase == "outcome" && strings.Contains(model.worktreeDelete.notice, copyPath)
	}, "the outcome of keeping the copy")
	deletes := fake.recorded(daemonlink.MethodSessionDelete)
	if len(deletes) != 2 {
		t.Fatalf("session.delete calls = %d, want the first and the keep answer", len(deletes))
	}
	if got, _ := deletes[1].params["worktree"].(string); got != daemonlink.SessionWorktreeKeep {
		t.Fatalf("session.delete worktree = %q, want keep", got)
	}
	if !strings.Contains(model.worktreeDelete.notice, "feat/copy") {
		t.Fatalf("outcome = %q, want the branch it kept", model.worktreeDelete.notice)
	}
	if _, ok := fake.session("sess-a"); ok {
		t.Fatal("the fake daemon still has the session after keep")
	}
	if !tt.HasText(copyPath) || !tt.HasText("Done") {
		t.Errorf("the outcome is not on screen: %q", tt.Texts())
	}
	click(t, tt, "Done")
	if model.worktreeDelete.open.Peek() {
		t.Fatal("Done left the outcome open")
	}
}

// TestDeleteSessionDiscardRemovesTheCopy answers the dangerous choice and
// checks the words that say the folder and branch are gone for good.
func TestDeleteSessionDiscardRemovesTheCopy(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := dirtyWorktreeFake(t, root, copyPath)
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	model.deleteSession("sess-a")
	waitWorktreeConfirm(t, model, tt)
	if !tt.HasText("Everything listed above is lost.") {
		t.Errorf("the dangerous choice does not say what is lost: %q", tt.Texts())
	}
	click(t, tt, "Delete copy too")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.worktreeDelete.phase == "outcome" && strings.Contains(model.worktreeDelete.notice, "are gone")
	}, "the outcome of deleting the copy")
	deletes := fake.recorded(daemonlink.MethodSessionDelete)
	if len(deletes) != 2 {
		t.Fatalf("session.delete calls = %d, want 2", len(deletes))
	}
	if got, _ := deletes[1].params["worktree"].(string); got != daemonlink.SessionWorktreeDiscard {
		t.Fatalf("session.delete worktree = %q, want discard", got)
	}
	if !strings.Contains(model.worktreeDelete.notice, copyPath) || !strings.Contains(model.worktreeDelete.notice, "feat/copy") {
		t.Fatalf("outcome = %q, want the folder and branch that went", model.worktreeDelete.notice)
	}
}

// TestDeleteSessionCancelLeavesEverything keeps the session and its copy when
// the user cancels the question.
func TestDeleteSessionCancelLeavesEverything(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := dirtyWorktreeFake(t, root, copyPath)
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	model.deleteSession("sess-a")
	waitWorktreeConfirm(t, model, tt)
	click(t, tt, "Cancel")
	if model.worktreeDelete.open.Peek() {
		t.Fatal("Cancel left the question open")
	}
	if got := len(fake.recorded(daemonlink.MethodSessionDelete)); got != 1 {
		t.Fatalf("session.delete calls = %d, want only the first question", got)
	}
	if _, ok := fake.session("sess-a"); !ok {
		t.Fatal("Cancel deleted the session")
	}
	if got := model.Root(); got != copyPath {
		t.Fatalf("Root() = %q, want the copy still open", got)
	}
}

// TestDeleteConfirmationHandlesASessionDeletedElsewhere answers the question
// when another window deleted the session while it was open.
func TestDeleteConfirmationHandlesASessionDeletedElsewhere(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := dirtyWorktreeFake(t, root, copyPath)
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	model.deleteSession("sess-a")
	waitWorktreeConfirm(t, model, tt)
	fake.removeSession("sess-a")
	snap, err := fake.link.Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := model.applySnapshot(snap); err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	if model.worktreeDelete.phase != "outcome" {
		t.Fatalf("phase = %q, want outcome", model.worktreeDelete.phase)
	}
	if !strings.Contains(model.worktreeDelete.notice, "already deleted") {
		t.Fatalf("notice = %q, want already deleted", model.worktreeDelete.notice)
	}
	if got := len(fake.recorded(daemonlink.MethodSessionDelete)); got != 1 {
		t.Fatalf("session.delete calls = %d, want none after the session went", got)
	}
}

// TestDeleteChoiceWhenTheSessionWentMeanwhile sends a choice after another
// window deleted the session and shows that nothing was changed.
func TestDeleteChoiceWhenTheSessionWentMeanwhile(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := dirtyWorktreeFake(t, root, copyPath)
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	model.deleteSession("sess-a")
	waitWorktreeConfirm(t, model, tt)
	fake.removeSession("sess-a")
	model.chooseWorktreeDelete(daemonlink.SessionWorktreeKeep)
	model.chooseWorktreeDelete(daemonlink.SessionWorktreeKeep)
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.worktreeDelete.phase == "outcome" && strings.Contains(model.worktreeDelete.notice, "already deleted")
	}, "the notice that the session was already gone")
	if got := len(fake.recorded(daemonlink.MethodSessionDelete)); got != 2 {
		t.Fatalf("session.delete calls = %d, want one choice only", got)
	}
}
