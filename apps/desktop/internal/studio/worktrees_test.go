package studio

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

func worktreeDir(t *testing.T, name string, files ...string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", dir, err)
	}
	for _, file := range files {
		path := filepath.Join(dir, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte("hello\n"), 0o644); err != nil {
			t.Fatalf("WriteFile(%s): %v", path, err)
		}
	}
	return dir
}

// TestNewConversationOwnWorkingCopyShowsTheDaemonReason keeps the switch off
// when the daemon says the project cannot give a session a copy, and shows the
// reason the daemon gave.
func TestNewConversationOwnWorkingCopyShowsTheDaemonReason(t *testing.T) {
	root := worktreeDir(t, "project", "README.md")
	fake := newWTFake(t, root)
	fake.canCreate = false
	fake.whyNot = "This project is not a git repository, so a copy cannot be made."
	model, tt := fake.openWindow(t)
	press(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText(fake.whyNot) && tt.HasText("Own working copy")
	}, "the switch and the daemon reason")
	if model.worktreeCanCreate() || model.worktreeOwnForCreate() {
		t.Fatalf("switch = can create %v, own %v, want disabled and off", model.worktreeCanCreate(), model.worktreeOwnForCreate())
	}
	_ = tt.Click("Own working copy")
	if model.worktreeOwnForCreate() {
		t.Fatal("a disabled switch turned on")
	}
	checks := fake.recorded(daemonlink.MethodSessionWorktreeCheck)
	if len(checks) == 0 {
		t.Fatal("session.worktree.check was never called")
	}
	if got, _ := checks[0].params["projectId"].(string); got != fake.project.ID {
		t.Fatalf("check projectId = %q, want %q", got, fake.project.ID)
	}
}

// TestNewConversationOwnWorkingCopyCreatesTheSessionInACopy turns the switch
// on and checks session.create carries worktree: true and the window moves to
// the returned copy with its branch in the title bar.
func TestNewConversationOwnWorkingCopyCreatesTheSessionInACopy(t *testing.T) {
	root := worktreeDir(t, "project", "README.md")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := newWTFake(t, root)
	fake.canCreate = true
	fake.createWorktree = &daemonlink.SessionWorktree{Path: copyPath, Branch: "workbee/own-copy"}
	model, tt := fake.openWindow(t)
	press(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.worktreeCanCreate() && tt.HasText("Own working copy")
	}, "the switch ready")
	click(t, tt, "Own working copy")
	if !model.worktreeOwnForCreate() {
		t.Fatal("the switch did not turn on")
	}
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("Focus: %v", err)
	}
	tt.Type("Make the page faster")
	click(t, tt, "Send message")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(fake.recorded(daemonlink.MethodSessionCreate)) == 1
	}, "session.create")
	create := fake.recorded(daemonlink.MethodSessionCreate)[0]
	if worktree, _ := create.params["worktree"].(bool); !worktree {
		t.Fatalf("session.create params = %v, want worktree: true", create.params)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.Root() == copyPath
	}, "the window to work in the new copy")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("workbee/own-copy")
	}, "the branch in the title bar")
}

// TestAPickedAccountAndAnOwnCopyGoTogether starts a conversation with both an
// account and a working copy picked: neither choice may cost the other.
func TestAPickedAccountAndAnOwnCopyGoTogether(t *testing.T) {
	root := worktreeDir(t, "project", "README.md")
	fake := newWTFake(t, root)
	fake.canCreate = true
	model, tt := fake.openWindow(t)
	press(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.worktreeCanCreate() && tt.HasText("Own working copy")
	}, "the switch ready")
	click(t, tt, "Own working copy")
	model.chooseAccount(model.nextAgent().ID, "acc-1")
	model.createSessionWith("Make the page faster", nil)
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(fake.recorded(daemonlink.MethodSessionCreate)) == 1
	}, "session.create")
	params := fake.recorded(daemonlink.MethodSessionCreate)[0].params
	if worktree, _ := params["worktree"].(bool); !worktree || params["account"] != "acc-1" {
		t.Fatalf("session.create params = %v, want worktree: true and account acc-1", params)
	}
}

// TestALargeCopyIsWaitedFor has honeycombd take longer over the copy than a
// plain ask may take: giving up would end the work of git half way.
func TestALargeCopyIsWaitedFor(t *testing.T) {
	held := sessionAskTimeout
	sessionAskTimeout = 50 * time.Millisecond
	t.Cleanup(func() { sessionAskTimeout = held })
	root := worktreeDir(t, "project", "README.md")
	copyPath := worktreeDir(t, "project-copy", "copy.txt")
	fake := newWTFake(t, root)
	fake.canCreate = true
	fake.createWorktree = &daemonlink.SessionWorktree{Path: copyPath, Branch: "workbee/own-copy"}
	fake.createDelay = 300 * time.Millisecond
	model, tt := fake.openWindow(t)
	press(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.worktreeCanCreate() && tt.HasText("Own working copy")
	}, "the switch ready")
	click(t, tt, "Own working copy")
	model.createSessionWith("Make the page faster", nil)
	if got := model.status.Peek(); !strings.Contains(got, "Making the working copy") {
		t.Fatalf("status = %q, want it to say the copy is being made", got)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.Root() == copyPath && !strings.Contains(model.status.Peek(), "working copy")
	}, "the window to work in the copy")
}

// TestWritingOnWhileTheCopyIsMadeOpensNoSecondConversation sends again before
// the first conversation opened: the message waits in the composer.
func TestWritingOnWhileTheCopyIsMadeOpensNoSecondConversation(t *testing.T) {
	root := worktreeDir(t, "project", "README.md")
	fake := newWTFake(t, root)
	fake.canCreate = true
	fake.createDelay = 300 * time.Millisecond
	model, tt := fake.openWindow(t)
	press(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.worktreeCanCreate() }, "the switch ready")
	click(t, tt, "Own working copy")
	model.sendMessage("Make the page faster")
	model.sendMessage("And smaller")
	if got := model.composerDraft.Peek(); got != "And smaller" {
		t.Fatalf("draft = %q, want the second message kept", got)
	}
	if got := model.status.Peek(); !strings.Contains(got, "still being made") {
		t.Fatalf("status = %q, want it to say why the message waits", got)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		_, ok := model.selectedSession()
		return ok && len(model.worktree.creating) == 0
	}, "the first conversation to open")
	tt.Frame()
	if got := model.composerDraft.Peek(); got != "And smaller" {
		t.Fatalf("draft = %q once the conversation opened, want the waiting message kept", got)
	}
	if got := len(fake.recorded(daemonlink.MethodSessionCreate)); got != 1 {
		t.Fatalf("session.create called %d times, want once", got)
	}
}

// TestACopyThatIsReadyLaterLeavesThePersonWhereTheyAre opens another
// conversation while a copy is being made.
func TestACopyThatIsReadyLaterLeavesThePersonWhereTheyAre(t *testing.T) {
	root := worktreeDir(t, "project", "README.md")
	fake := newWTFake(t, root)
	fake.canCreate = true
	fake.createDelay = 300 * time.Millisecond
	fake.addSession(daemonlink.Session{ID: "sess-a", Title: "Earlier one"})
	model, tt := fake.openWindow(t)
	press(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.worktreeCanCreate() }, "the switch ready")
	click(t, tt, "Own working copy")
	model.sendMessage("Make the page faster")
	selectWorktreeSession(t, model, "sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return strings.Contains(model.status.Peek(), "is ready")
	}, "the notice that the conversation is ready")
	if session, _ := model.selectedSession(); session.ID != "sess-a" {
		t.Fatalf("selected session = %q, want the one the person opened", session.ID)
	}
}

// TestCreateFailureKeepsTheMessageImagesAndOptions proves a failed session
// start gives back the typed text, its images and the picked options, and says
// what went wrong.
func TestCreateFailureKeepsTheMessageImagesAndOptions(t *testing.T) {
	root := worktreeDir(t, "project", "README.md")
	fake := newWTFake(t, root)
	fake.canCreate = true
	fake.createErr = "git worktree add failed: branch already exists"
	model, tt := fake.openWindow(t)
	press(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.worktreeCanCreate()
	}, "the switch ready")
	click(t, tt, "Own working copy")
	model.agentPicks("codex", "")["effort"] = "high"
	model.composerDraft.Set("")
	image := testImage(t, 2, 2)
	model.createSessionWith("Keep this message", [][]byte{image})
	waitUntil(t, tt, 5*time.Second, func() bool {
		return strings.Contains(model.status.Peek(), "Could not start the session")
	}, "the failure notice")
	if got := model.composerDraft.Peek(); got != "Keep this message" {
		t.Fatalf("draft = %q, want the typed message back", got)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(composerImages(model)) == 1
	}, "the image back in the composer")
	if got := model.agentPicks("codex", "")["effort"]; got != "high" {
		t.Fatalf("chosen option = %q, want high", got)
	}
	create := fake.recorded(daemonlink.MethodSessionCreate)[0]
	if worktree, _ := create.params["worktree"].(bool); !worktree {
		t.Fatalf("session.create params = %v, want worktree: true", create.params)
	}
	if !tt.HasText("branch already exists") {
		t.Errorf("texts = %q, want the reason on screen", tt.Texts())
	}
}
