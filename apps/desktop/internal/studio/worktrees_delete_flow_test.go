package studio

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// TestDeletingASessionDoesNotPullTheUserAwayFromAnotherOne starts deleting a
// session, opens another one while the daemon is still answering, and checks
// the window stays on the session the user opened.
func TestDeletingASessionDoesNotPullTheUserAwayFromAnotherOne(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := newWTFake(t, root)
	fake.addSession(daemonlink.Session{
		ID: "sess-a", Title: "Copy session",
		Worktree: &daemonlink.SessionWorktree{Path: copyPath, Branch: "feat/copy"},
	})
	fake.addSession(daemonlink.Session{ID: "sess-b", Title: "Root session"})
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	fake.hold()
	model.deleteSession("sess-a")
	fake.waitHeld(t)
	selectWorktreeSession(t, model, "sess-b")
	fake.release()
	waitUntil(t, tt, 5*time.Second, func() bool {
		_, listed := model.sessionByID("sess-a")
		return !listed && model.Root() == root
	}, "the delete to land and the sidebar to drop the session")
	if got := model.shell.Sidebar().SelectedID(); got != "sess-b" {
		t.Fatalf("selected session = %q, want sess-b, the one the user opened while deleting", got)
	}
	if model.worktreeDelete.open.Peek() {
		t.Fatal("deleting a clean copy opened a question the user never asked for")
	}
}

// TestDeleteFailureThatOnlyMentionsANotFoundIsNotAGoneSession fails the delete
// with a message that says something was not found, which is not the daemon
// saying the session is gone: the session and the error must both stay.
func TestDeleteFailureThatOnlyMentionsANotFoundIsNotAGoneSession(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	fake := newWTFake(t, root)
	fake.addSession(daemonlink.Session{ID: "sess-a", Title: "Work session"})
	fake.deleteHook = func(id, choice string) (daemonlink.SessionDeleteResult, error) {
		return daemonlink.SessionDeleteResult{}, wtErr("git not found")
	}
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	model.deleteSession("sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return strings.Contains(model.status.Peek(), "Could not delete the session: git not found")
	}, "the status line to say the delete failed")
	if _, listed := model.sessionByID("sess-a"); !listed {
		t.Fatal("the sidebar dropped a session that was not deleted")
	}
	if got := model.shell.Sidebar().SelectedID(); got != "sess-a" {
		t.Fatalf("selected session = %q, want sess-a still open", got)
	}
	if strings.Contains(model.worktreeDelete.notice, "already deleted") {
		t.Fatalf("a git failure was called an already deleted session: %q", model.worktreeDelete.notice)
	}
}

// TestSessionDeletedElsewhereLeavesTheSidebar deletes a session in another
// window, then has this one delete it too: the daemon says it is not found by
// code, and the sidebar must drop it instead of keeping a ghost session.
func TestSessionDeletedElsewhereLeavesTheSidebar(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	fake := newWTFake(t, root)
	fake.addSession(daemonlink.Session{ID: "sess-a", Title: "Work session"})
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	fake.removeSession("sess-a")
	model.deleteSession("sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool {
		_, listed := model.sessionByID("sess-a")
		return !listed
	}, "the sidebar to drop the session deleted elsewhere")
	if got := model.status.Peek(); strings.Contains(got, "Could not delete") {
		t.Fatalf("the status line called a gone session a failure: %q", got)
	}
}

// TestDirectCopyRemovalShowsItsNotice deletes a session whose copy went
// without a question and checks what the daemon reported about the copy
// reaches the user instead of being dropped.
func TestDirectCopyRemovalShowsItsNotice(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := newWTFake(t, root)
	fake.addSession(daemonlink.Session{
		ID: "sess-a", Title: "Copy session",
		Worktree: &daemonlink.SessionWorktree{Path: copyPath, Branch: "feat/copy"},
	})
	fake.removeSession("sess-a")
	fake.deleteHook = func(id, choice string) (daemonlink.SessionDeleteResult, error) {
		return daemonlink.SessionDeleteResult{
			ID: id, Deleted: true,
			Worktree: &daemonlink.SessionWorktreeOutcome{
				Action: daemonlink.SessionWorktreeRemoved, Path: copyPath, Branch: "feat/copy",
				Notice: "The branch feat/copy was kept because it holds commits no remote has.",
			},
			Notice: "The copy folder was removed.",
		}, nil
	}
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	model.deleteSession("sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool {
		got := model.status.Peek()
		return strings.Contains(got, "The copy folder was removed.") &&
			strings.Contains(got, "no remote has")
	}, "the status line to report what the copy removal did")
	if model.worktreeDelete.open.Peek() {
		t.Fatal("deleting a copy that needed no question opened a dialog")
	}
}

// TestDeletingTheSelectedSessionStillSaysWhatWentWithIt deletes the session on
// screen: leaving it must not take the notice about its copy away.
func TestDeletingTheSelectedSessionStillSaysWhatWentWithIt(t *testing.T) {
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
	model.deleteSession("sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool {
		_, kept := model.sessionByID("sess-a")
		return !kept && model.Root() == root && strings.Contains(model.status.Peek(), copyPath)
	}, "the status line to name the copy that went with the selected session")
}

// TestDeleteFailureAfterTheQuestionClosedReachesTheStatusLine closes the
// question while the delete is running, then has the daemon fail: the failure
// must still be said somewhere.
func TestDeleteFailureAfterTheQuestionClosedReachesTheStatusLine(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := dirtyWorktreeFake(t, root, copyPath)
	fake.deleteHook = func(id, choice string) (daemonlink.SessionDeleteResult, error) {
		if choice == "" {
			return daemonlink.SessionDeleteResult{
				ID: id, Confirmation: daemonlink.SessionWorktreeConfirmNeeded,
				Worktree: &daemonlink.SessionWorktreeOutcome{
					Path: copyPath, Branch: "feat/copy", Reason: "The working copy has changes that are not committed.",
				},
			}, nil
		}
		return daemonlink.SessionDeleteResult{}, wtErr("the copy is locked by another program")
	}
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	model.deleteSession("sess-a")
	waitWorktreeConfirm(t, model, tt)
	fake.hold()
	click(t, tt, "Delete copy too")
	fake.waitHeld(t)
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if model.worktreeDelete.open.Peek() {
		t.Fatal("Escape left the question open")
	}
	fake.release()
	waitUntil(t, tt, 5*time.Second, func() bool {
		return strings.Contains(model.status.Peek(), "Could not delete the session: the copy is locked by another program")
	}, "the status line to say the delete failed after the question closed")
}

// TestCopyCheckFailureClosesDiscardUntilRetried fails the read of what the
// copy holds: the dialog must not offer to delete a copy it could not read,
// and a retry that works brings the choice back.
func TestCopyCheckFailureClosesDiscardUntilRetried(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := dirtyWorktreeFake(t, root, copyPath)
	fake.mu.Lock()
	fake.checkErr = "the copy could not be read"
	fake.mu.Unlock()
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	model.deleteSession("sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool {
		st := &model.worktreeDelete
		return st.open.Peek() && st.phase == "confirm" && !st.loading &&
			strings.Contains(st.errText, "Could not check what the copy holds: the copy could not be read")
	}, "the question to say the copy could not be read")
	if tt.HasText("Delete copy too") {
		t.Errorf("the question offered to delete a copy it could not read: %q", tt.Texts())
	}
	for _, want := range []string{"Keep copy and delete session", "Try again", "Cancel"} {
		if !tt.HasText(want) {
			t.Errorf("the question is missing %q: %q", want, tt.Texts())
		}
	}
	if got := len(fake.recorded(daemonlink.MethodSessionDelete)); got != 1 {
		t.Fatalf("session.delete calls = %d, want only the first ask", got)
	}
	fake.mu.Lock()
	fake.checkErr = ""
	fake.mu.Unlock()
	click(t, tt, "Try again")
	waitUntil(t, tt, 5*time.Second, func() bool {
		st := &model.worktreeDelete
		return !st.loading && !st.checkFailed && tt.HasText("Uncommitted changes in tracked files") && tt.HasText("Delete copy too")
	}, "the retry to read the copy and bring the choice back")
	click(t, tt, "Delete copy too")
	waitUntil(t, tt, 5*time.Second, func() bool {
		deletes := fake.recorded(daemonlink.MethodSessionDelete)
		if len(deletes) != 2 {
			return false
		}
		choice, _ := deletes[1].params["worktree"].(string)
		return choice == daemonlink.SessionWorktreeDiscard
	}, "the discard choice after the retry")
}
