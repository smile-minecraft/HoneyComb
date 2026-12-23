package studio

import (
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

func selectWorktreeSession(t *testing.T, model *Model, id string) {
	t.Helper()
	model.act(func() error {
		_, err := model.shell.SelectChannel(id)
		return err
	})
}

// TestSessionsShowTheirOwnFolderInFilesDiffAndTerminal switches between a
// session with a working copy and one without, and checks the folder the
// window works in, the files it lists, the branch it shows and the shell it
// asks the daemon for all follow the open session.
func TestSessionsShowTheirOwnFolderInFilesDiffAndTerminal(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := newWTFake(t, root)
	fake.canCreate = true
	fake.addSession(daemonlink.Session{
		ID: "sess-a", Title: "Copy session",
		Worktree: &daemonlink.SessionWorktree{Path: copyPath, Branch: "feat/copy"},
	})
	fake.addSession(daemonlink.Session{ID: "sess-b", Title: "Root session"})
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	if got := model.Root(); got != copyPath {
		t.Fatalf("Root() = %q, want the copy %q", got, copyPath)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("copy.txt") && tt.HasText("feat/copy")
	}, "the copy files and branch")
	termA := model.Terminal()
	termA.start()
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(fake.recorded("pty.start")) == 1
	}, "pty.start for session A")
	first := fake.recorded("pty.start")[0]
	if got, _ := first.params["sessionId"].(string); got != "sess-a" {
		t.Fatalf("pty.start sessionId = %v, want sess-a", first.params)
	}
	if dir, ok := first.params["dir"].(string); ok && dir != "" {
		t.Fatalf("pty.start dir = %q, want none with a session", dir)
	}
	model.openFileInEditor("copy.txt")
	if got := model.shell.Deck().Editor().Path(); got != "copy.txt" {
		t.Fatalf("editor path = %q, want the copy file", got)
	}
	selectWorktreeSession(t, model, "sess-b")
	if got := model.Root(); got != root {
		t.Fatalf("Root() = %q, want the project %q", got, root)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("root.txt") && !tt.HasText("copy.txt")
	}, "the project files")
	if tt.HasText("feat/copy") {
		t.Errorf("a session without a copy showed its branch: %q", tt.Texts())
	}
	if got := len(fake.ptyClosed); got != 0 {
		t.Fatalf("switching sessions closed %d terminals, want 0", got)
	}
	selectWorktreeSession(t, model, "sess-a")
	if got := model.Terminal(); got != termA {
		t.Fatal("coming back to session A made a new terminal instead of showing its own")
	}
	if got := model.shell.Deck().Editor().Path(); got != "copy.txt" {
		t.Fatalf("editor path after coming back = %q, want the open copy file", got)
	}
	if len(fake.recorded("pty.start")) != 1 {
		t.Fatalf("pty.start called %d times, want once for A", len(fake.recorded("pty.start")))
	}
}

// TestTerminalWithoutASessionAsksForTheFolder starts a shell in a new
// conversation, where there is no session, and checks pty.start carries the
// folder instead of a session id.
func TestTerminalWithoutASessionAsksForTheFolder(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	fake := newWTFake(t, root)
	model, tt := fake.openWindow(t)
	press(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.Root() == root }, "the project folder")
	model.Terminal().start()
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(fake.recorded("pty.start")) == 1
	}, "pty.start for the new conversation")
	start := fake.recorded("pty.start")[0]
	if got, _ := start.params["dir"].(string); got != root {
		t.Fatalf("pty.start dir = %q, want %q", got, root)
	}
	if id, ok := start.params["sessionId"].(string); ok && id != "" {
		t.Fatalf("pty.start sessionId = %q, want none without a session", id)
	}
}

// TestWorkspaceStateAndPRFormStayWithTheirFolder checks switching away from a
// session and back keeps the pull request form it was typing.
func TestWorkspaceStateAndPRFormStayWithTheirFolder(t *testing.T) {
	root := worktreeDir(t, "project", "root.txt")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := newWTFake(t, root)
	fake.addSession(daemonlink.Session{
		ID: "sess-a", Title: "Copy session",
		Worktree: &daemonlink.SessionWorktree{Path: copyPath, Branch: "feat/copy"},
	})
	fake.addSession(daemonlink.Session{ID: "sess-b", Title: "Root session"})
	model, _ := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	stateA := model.prState()
	stateA.view = prViewCreate
	stateA.title.Set("Keep this title")
	stateA.body.Set("Keep this body")
	selectWorktreeSession(t, model, "sess-b")
	stateB := model.prState()
	if stateB == stateA {
		t.Fatal("two folders shared one pull request state")
	}
	if got := stateB.title.Peek(); got != "" {
		t.Fatalf("the other folder has title %q, want empty", got)
	}
	selectWorktreeSession(t, model, "sess-a")
	again := model.prState()
	if again != stateA {
		t.Fatal("coming back made a new pull request state")
	}
	if got := again.title.Peek(); got != "Keep this title" {
		t.Fatalf("title after coming back = %q, want Keep this title", got)
	}
	if got := again.body.Peek(); got != "Keep this body" {
		t.Fatalf("body after coming back = %q, want Keep this body", got)
	}
}
