package studio

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// switchWorktreeProject selects a rail project the way the user does.
func switchWorktreeProject(t *testing.T, model *Model, id string) {
	t.Helper()
	model.act(func() error {
		_, err := model.shell.SelectProject(id)
		return err
	})
}

// TestTerminalsSurviveAProjectSwitch starts a shell in a session of one
// project, switches to another project and back, and checks the shell the user
// left running is still the one the session shows.
func TestTerminalsSurviveAProjectSwitch(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	other := worktreeDir(t, "other", "other.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := newWTFake(t, root)
	fake.canCreate = true
	otherProject := fake.addProject(other, "other")
	fake.addSession(daemonlink.Session{
		ID: "sess-a", Title: "Copy session",
		Worktree: &daemonlink.SessionWorktree{Path: copyPath, Branch: "feat/copy"},
	})
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	termA := model.Terminal()
	termA.start()
	waitUntil(t, tt, 5*time.Second, func() bool {
		status, _ := termA.Status()
		return len(fake.recorded("pty.start")) == 1 && status == termRunning
	}, "session A's shell running")
	switchWorktreeProject(t, model, otherProject.ID)
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.Root() == other && tt.HasText("other.txt")
	}, "the other project's folder")
	if got := fake.endedPTYs(); len(got) != 0 {
		t.Fatalf("switching projects closed terminals %v, want none closed", got)
	}
	switchWorktreeProject(t, model, fake.project.ID)
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.Root() == root && tt.HasText("root.txt")
	}, "the first project's folder")
	selectWorktreeSession(t, model, "sess-a")
	if got := model.Terminal(); got != termA {
		t.Fatal("coming back to the project made a new terminal instead of keeping the running one")
	}
	if got := len(fake.recorded("pty.start")); got != 1 {
		t.Fatalf("pty.start called %d times, want once", got)
	}
	if got := fake.endedPTYs(); len(got) != 0 {
		t.Fatalf("the terminal of session A was closed: %v", got)
	}
}

// TestComingBackToAFolderReadsItAgain changes files in a copy while the user
// looks at another session, then switches back and checks the files list and
// the changed files are the ones on disk now.
func TestComingBackToAFolderReadsItAgain(t *testing.T) {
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
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("copy.txt")
	}, "the copy files")
	selectWorktreeSession(t, model, "sess-b")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.Root() == root && tt.HasText("root.txt")
	}, "the project files")
	if err := os.WriteFile(filepath.Join(copyPath, "fresh.txt"), []byte("written while away\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	selectWorktreeSession(t, model, "sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.Root() == copyPath && tt.HasText("fresh.txt")
	}, "the copy files read again on the way back")
}

// TestReloadReadsTheFileOpenInTheViewer opens one file, changes another one on
// disk and rescans: the viewer must be rebuilt for the file it shows, not for
// the file the folder happened to pick first.
func TestReloadReadsTheFileOpenInTheViewer(t *testing.T) {
	root := worktreeDir(t, "project", "a.txt", "b.txt")
	fake := newWTFake(t, root)
	fake.addSession(daemonlink.Session{ID: "sess-a", Title: "Work session"})
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.ws.treeLoaded && tt.HasText("a.txt") && tt.HasText("b.txt")
	}, "both files")
	opened := model.ws.open
	if opened == "" {
		opened = "a.txt"
	} else if opened == "a.txt" {
		opened = "b.txt"
	} else {
		opened = "a.txt"
	}
	model.act(func() error {
		model.openFileInEditor(opened)
		_, err := model.shell.Deck().FileActivate(opened)
		return err
	})
	if got := model.shell.Deck().Editor().Path(); got != opened {
		t.Fatalf("editor path = %q, want %q", got, opened)
	}
	const fresh = "written after the viewer opened it\n"
	if err := os.WriteFile(filepath.Join(root, opened), []byte(fresh), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	gen := model.files.gen
	model.reloadChangedFilesFor(model.ws)
	if model.files.gen == gen {
		t.Fatal("the viewer was not rebuilt for the new text of the file it shows")
	}
	if got := model.files.text(opened); got != fresh {
		t.Fatalf("editor text = %q, want the text on disk", got)
	}
}

// TestSwitchingProjectForgetsTheOwnCopySwitch turns the switch off in one
// project, switches to another project and starts a session there: the choice
// made in the first project must not follow the person, whose new project
// starts the way it gives itself, with a working copy of its own.
func TestSwitchingProjectForgetsTheOwnCopySwitch(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	other := worktreeDir(t, "other", "other.txt")
	fake := newWTFake(t, root)
	fake.canCreate = true
	otherProject := fake.addProject(other, "other")
	model, tt := fake.openWindow(t)
	press(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.worktreeCanCreate()
	}, "the switch ready")
	ownCopyIsOn(t, model)
	model.worktree.own = false
	model.worktree.userOverridden = true
	model.refresh()
	if model.worktreeOwnForCreate() {
		t.Fatal("the switch stayed on after it was turned off")
	}
	switchWorktreeProject(t, model, otherProject.ID)
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.Root() == other
	}, "the other project's folder")
	click(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.worktreeCanCreate() && model.worktree.checkProject == otherProject.ID
	}, "the other project's check")
	if !model.worktreeOwnForCreate() {
		t.Fatal("the other project's switch is off, want the copy it gives by itself")
	}
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("Focus: %v", err)
	}
	tt.Type("Start here")
	click(t, tt, "Send message")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(fake.recorded(daemonlink.MethodSessionCreate)) == 1
	}, "session.create")
	create := fake.recorded(daemonlink.MethodSessionCreate)[0]
	if worktree, _ := create.params["worktree"].(bool); !worktree {
		t.Fatalf("session.create params = %v, want a working copy of its own", create.params)
	}
	if got, _ := create.params["projectId"].(string); got != otherProject.ID {
		t.Fatalf("session.create projectId = %q, want %q", got, otherProject.ID)
	}
}

// TestTerminalOfASessionWithoutACopyClosesWhenItVanishes deletes a session
// without a working copy in another window and checks its terminal is closed
// even though it never had a copy folder of its own.
func TestTerminalOfASessionWithoutACopyClosesWhenItVanishes(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	fake := newWTFake(t, root)
	fake.addSession(daemonlink.Session{ID: "sess-a", Title: "Root session"})
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	term := model.Terminal()
	term.start()
	waitUntil(t, tt, 5*time.Second, func() bool {
		status, _ := term.Status()
		return len(fake.recorded("pty.start")) == 1 && status == termRunning
	}, "the session's shell running")
	fake.removeSession("sess-a")
	snap := fake.snapshot()
	if err := model.applySnapshot(snap); err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(fake.closedPTYs()) == 1
	}, "pty.close for the vanished session")
}
