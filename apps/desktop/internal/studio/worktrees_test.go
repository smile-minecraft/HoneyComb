package studio

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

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

// TestTurningTheOwnCopySwitchOffKeepsTheSessionInTheProject turns the switch
// off by hand in a project that can keep a working copy: the session starts in
// the project's own folder and the next conversation of that project leaves
// the switch the way the person left it.
func TestTurningTheOwnCopySwitchOffKeepsTheSessionInTheProject(t *testing.T) {
	root := worktreeDir(t, "project", "README.md")
	fake := newWTFake(t, root)
	fake.canCreate = true
	model, tt := fake.openWindow(t)
	press(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.worktreeCanCreate() && tt.HasText("Own working copy")
	}, "the switch ready")
	ownCopyIsOn(t, model)
	click(t, tt, "Own working copy")
	if model.worktreeOwnForCreate() {
		t.Fatal("the switch stayed on after it was clicked off")
	}
	model.createSessionWith("Make the page faster", nil)
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(fake.recorded(daemonlink.MethodSessionCreate)) == 1
	}, "session.create")
	create := fake.recorded(daemonlink.MethodSessionCreate)[0]
	if worktree, _ := create.params["worktree"].(bool); worktree {
		t.Fatalf("session.create params = %v, want no working copy", create.params)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		_, ok := model.selectedSession()
		return ok
	}, "the conversation the message opened")
	if got := model.Root(); got != root {
		t.Fatalf("Root() = %q, want the folder of the project %q", got, root)
	}
	press(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.worktreeCanCreate()
	}, "the switch ready again")
	if model.worktreeOwnForCreate() {
		t.Fatal("the switch turned itself back on after the person turned it off")
	}
}

// TestNewConversationOwnWorkingCopyCreatesTheSessionInACopy checks a project
// that can keep a working copy starts with the switch on: session.create
// carries worktree: true without anyone clicking, and the window moves to the
// returned copy with its branch in the title bar.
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
	ownCopyIsOn(t, model)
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
// account picked and the working copy the switch gives by itself: neither
// choice may cost the other.
func TestAPickedAccountAndAnOwnCopyGoTogether(t *testing.T) {
	root := worktreeDir(t, "project", "README.md")
	fake := newWTFake(t, root)
	fake.canCreate = true
	model, tt := fake.openWindow(t)
	press(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.worktreeCanCreate() && tt.HasText("Own working copy")
	}, "the switch ready")
	ownCopyIsOn(t, model)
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
	ownCopyIsOn(t, model)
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
	ownCopyIsOn(t, model)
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

// TestAnImageWrittenOnWhileTheCopyIsMadeStaysWithItsWords sends a second
// message with an image while the copy is being made: both wait in the composer
// of the conversation that opens.
func TestAnImageWrittenOnWhileTheCopyIsMadeStaysWithItsWords(t *testing.T) {
	root := worktreeDir(t, "project", "README.md")
	fake := newWTFake(t, root)
	fake.canCreate = true
	fake.createDelay = 300 * time.Millisecond
	model, tt := fake.openWindow(t)
	press(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.worktreeCanCreate() }, "the switch ready")
	ownCopyIsOn(t, model)
	image := testImage(t, maxComposerImageSide+400, 900)
	model.sendMessage("Make the page faster")
	model.sendMessageImages("Like this", [][]byte{image})
	waitUntil(t, tt, 5*time.Second, func() bool {
		_, ok := model.selectedSession()
		return ok && len(composerImages(model)) == 1
	}, "the image in the composer of the conversation that opened")
	if got := model.composerDraft.Peek(); got != "Like this" {
		t.Fatalf("draft = %q, want the words of the image", got)
	}
	if len(model.composerImages) != 1 {
		t.Fatalf("images wait in %d composers, want only the conversation that opened", len(model.composerImages))
	}
	waitUntil(t, tt, 5*time.Second, func() bool { return !model.composerPreparing() }, "the image to be ready to send")
}

// TestANewSessionIsNotTheOneWhoseCopyIsMade presses New session while a copy
// is being made: that is another conversation, which may be sent right away and
// is not taken over by the first one.
func TestANewSessionIsNotTheOneWhoseCopyIsMade(t *testing.T) {
	root := worktreeDir(t, "project", "README.md")
	fake := newWTFake(t, root)
	fake.canCreate = true
	fake.createDelay = 300 * time.Millisecond
	model, tt := fake.openWindow(t)
	press(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.worktreeCanCreate() }, "the switch ready")
	ownCopyIsOn(t, model)
	model.sendMessage("First conversation")
	press(t, tt, "New session")
	model.composerDraft.Set("Second conversation")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return strings.Contains(model.status.Peek(), "is ready")
	}, "the notice that the first conversation is ready")
	if session, ok := model.selectedSession(); ok {
		t.Fatalf("the window went to %q, want the empty conversation the person opened", session.ID)
	}
	if got := model.composerDraft.Peek(); got != "Second conversation" {
		t.Fatalf("draft = %q, want the words of the second conversation", got)
	}
	model.sendMessage("Second conversation")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(fake.recorded(daemonlink.MethodSessionCreate)) == 2
	}, "the second conversation to be made on its own")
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
	ownCopyIsOn(t, model)
	model.sendMessage("Make the page faster")
	selectWorktreeSession(t, model, "sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return strings.Contains(model.status.Peek(), "is ready")
	}, "the notice that the conversation is ready")
	if session, _ := model.selectedSession(); session.ID != "sess-a" {
		t.Fatalf("selected session = %q, want the one the person opened", session.ID)
	}
}

// ownCopyIsOn checks the switch is on without anyone clicking it: a project
// that can keep a working copy asks for one from the start.
func ownCopyIsOn(t *testing.T, model *Model) {
	t.Helper()
	if !model.worktreeOwnForCreate() {
		t.Fatal("the own working copy switch is off for a project that can keep a copy")
	}
}

// openOwnCopyConversation opens a new conversation of a project that can keep a
// working copy, with the switch already on.
func openOwnCopyConversation(t *testing.T, model *Model, tt *ui.Tester) {
	t.Helper()
	press(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.worktreeCanCreate() }, "the switch ready")
	ownCopyIsOn(t, model)
}

// TestAFailedConversationStaysOutOfTheNextOne fails the first of two
// conversations while the second one is on its way: what the first was to
// begin with never reaches the second, and New session brings it back.
func TestAFailedConversationStaysOutOfTheNextOne(t *testing.T) {
	root := worktreeDir(t, "project", "README.md")
	fake := newWTFake(t, root)
	fake.canCreate = true
	fake.createDelay = 200 * time.Millisecond
	fake.createErrOnce = "the disk is full"
	model, tt := fake.openWindow(t)
	openOwnCopyConversation(t, model, tt)
	model.sendMessageImages("First words", [][]byte{testImage(t, 2, 2)})
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(fake.recorded(daemonlink.MethodSessionCreate)) == 1
	}, "the first conversation on its way")
	press(t, tt, "New session")
	model.sendMessage("Second words")
	waitUntil(t, tt, 5*time.Second, func() bool {
		_, ok := model.selectedSession()
		return ok && len(model.worktree.creating) == 0 && len(model.worktree.parked) == 1
	}, "the second conversation to open and the first to fail")
	tt.Frame()
	if draft, images := model.composerDraft.Peek(), len(composerImages(model)); draft != "" || images != 0 {
		t.Fatalf("the second conversation holds draft %q and %d images of the first", draft, images)
	}
	press(t, tt, "New session")
	if draft, images := model.composerDraft.Peek(), len(composerImages(model)); draft != "First words" || images != 1 {
		t.Fatalf("New session holds draft %q and %d images, want the message that failed", draft, images)
	}
	if len(model.worktree.parked) != 0 {
		t.Fatal("the message is still parked after New session brought it back")
	}
}

// TestAFailureKeepsWhatWasWrittenOnMeanwhile fails a conversation whose person
// wrote on while it was being made: both messages are in the composer.
func TestAFailureKeepsWhatWasWrittenOnMeanwhile(t *testing.T) {
	root := worktreeDir(t, "project", "README.md")
	fake := newWTFake(t, root)
	fake.canCreate = true
	fake.createDelay = 200 * time.Millisecond
	fake.createErrOnce = "the disk is full"
	model, tt := fake.openWindow(t)
	openOwnCopyConversation(t, model, tt)
	image := testImage(t, 2, 2)
	model.sendMessageImages("First words", [][]byte{image})
	model.sendMessageImages("Written on", [][]byte{image})
	waitUntil(t, tt, 5*time.Second, func() bool { return len(model.worktree.creating) == 0 }, "the conversation to fail")
	if got, want := model.composerDraft.Peek(), "First words\n\nWritten on"; got != want {
		t.Fatalf("draft = %q, want %q", got, want)
	}
	if got := len(composerImages(model)); got != 2 {
		t.Fatalf("%d images in the composer, want both", got)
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
	ownCopyIsOn(t, model)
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
