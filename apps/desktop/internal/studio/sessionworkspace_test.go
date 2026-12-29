package studio

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// TestSyncSessionWorkspaceShowsTheFolderOfTheOpenSession checks the window
// follows the session on screen: the working copy folder of a session with one,
// the project folder of a session without one, and the state of a folder the
// window leaves stays alive for the way back.
func TestSyncSessionWorkspaceShowsTheFolderOfTheOpenSession(t *testing.T) {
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
	waitUntil(t, tt, 5*time.Second, func() bool { return model.Root() == copyPath }, "the copy folder")
	if got := model.ws.sessionID; got != "sess-a" {
		t.Errorf("session of the copy state = %q, want sess-a", got)
	}
	if got := model.worktreeMissingReason(); got != "" {
		t.Errorf("the copy that is there is reported missing: %q", got)
	}
	copyState := model.ws

	selectWorktreeSession(t, model, "sess-b")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.Root() == root }, "the project folder")
	if model.ws == copyState {
		t.Error("the project folder and the copy share one state")
	}

	selectWorktreeSession(t, model, "sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.ws == copyState }, "the copy state back")
}

// TestTheCopyStateSaysWhenItsFolderIsGoneAndWhenItIsBack covers the state
// machine of a working copy folder that is deleted from outside and put back:
// every surface of the session says the folder is gone, and the state forgets
// that reason once the folder can be read again.
func TestTheCopyStateSaysWhenItsFolderIsGoneAndWhenItIsBack(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := newWTFake(t, root)
	fake.addSession(daemonlink.Session{
		ID: "sess-a", Title: "Copy session",
		Worktree: &daemonlink.SessionWorktree{Path: copyPath, Branch: "feat/copy"},
	})
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.Root() == copyPath && model.ws.treeLoaded
	}, "the copy folder and its files")
	ws := model.ws

	if err := os.RemoveAll(copyPath); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	model.syncSessionWorkspace()
	if !ws.gone {
		t.Fatal("the state did not notice its folder went away")
	}
	reason := model.worktreeMissingReason()
	if !strings.Contains(reason, "no longer exists") || !strings.Contains(reason, copyPath) {
		t.Errorf("the reason the copy is gone = %q, want it to name the folder", reason)
	}
	if ws.treeLoaded || len(ws.tree.Entries) != 0 {
		t.Errorf("a folder that is gone still shows files: loaded %v, %d entries", ws.treeLoaded, len(ws.tree.Entries))
	}
	if len(ws.changed) != 0 {
		t.Errorf("a folder that is gone still shows changed files: %v", ws.changed)
	}
	if ws.treeErr != reason || ws.diffErr != reason {
		t.Errorf("tree error = %q, diff error = %q, want both to say %q", ws.treeErr, ws.diffErr, reason)
	}

	if err := os.MkdirAll(copyPath, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(copyPath, "copy.txt"), []byte("back again\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		model.syncSessionWorkspace()
		return !ws.gone && model.worktreeMissingReason() == "" && ws.treeLoaded
	}, "the folder that came back")
	if ws.goneReason != "" || ws.treeErr != "" {
		t.Errorf("the state kept a reason of a folder that is there again: %q, %q", ws.goneReason, ws.treeErr)
	}
}

// TestPruneWorktreeStatesKeepsTheCopyAnotherSessionStillWorksIn checks a state
// outlives the session that opened it while another session works in the same
// working copy, and stops once no session does.
func TestPruneWorktreeStatesKeepsTheCopyAnotherSessionStillWorksIn(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := newWTFake(t, root)
	shared := &daemonlink.SessionWorktree{Path: copyPath, Branch: "feat/copy"}
	fake.addSession(daemonlink.Session{ID: "sess-a", Title: "First in the copy", Worktree: shared})
	fake.addSession(daemonlink.Session{ID: "sess-b", Title: "Second in the copy", Worktree: shared})
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.Root() == copyPath }, "the copy folder")
	ws := model.workspaces[copyPath]
	if ws == nil {
		t.Fatal("the window kept no state for the copy")
	}

	fake.removeSession("sess-a")
	if err := model.applySnapshot(fake.snapshot()); err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	kept := model.workspaces[copyPath]
	if kept == nil || kept != ws {
		t.Fatalf("the state of the copy went away while a session still works in it: %v", kept)
	}
	if kept.sessionID != "sess-b" || kept.removed {
		t.Errorf("state of the copy = session %q, removed %v, want it handed to sess-b", kept.sessionID, kept.removed)
	}

	fake.removeSession("sess-b")
	if err := model.applySnapshot(fake.snapshot()); err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	if _, ok := model.workspaces[copyPath]; ok {
		t.Error("the state of a copy no session works in stayed")
	}
	if !ws.removed {
		t.Error("the stopped state is not marked removed")
	}
}

// TestDropSessionWorkspaceLeavesTheSharedCopyToTheOtherSession checks a deleted
// session is taken off the folder it worked in without stopping that folder
// while another session still works in it.
func TestDropSessionWorkspaceLeavesTheSharedCopyToTheOtherSession(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := newWTFake(t, root)
	shared := &daemonlink.SessionWorktree{Path: copyPath, Branch: "feat/copy"}
	fake.addSession(daemonlink.Session{ID: "sess-a", Title: "First in the copy", Worktree: shared})
	fake.addSession(daemonlink.Session{ID: "sess-b", Title: "Second in the copy", Worktree: shared})
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.Root() == copyPath }, "the copy folder")
	ws := model.workspaces[copyPath]
	if ws == nil {
		t.Fatal("the window kept no state for the copy")
	}

	model.dropSessionWorkspace("sess-a")
	if ws.removed {
		t.Error("the copy was stopped while sess-b still works in it")
	}
	if got := ws.sessionID; got != "sess-b" {
		t.Errorf("state of the copy = session %q, want sess-b", got)
	}
	if got := model.workspaces[copyPath]; got != ws {
		t.Errorf("the state of the copy = %v, want the one sess-b works in", got)
	}
}
