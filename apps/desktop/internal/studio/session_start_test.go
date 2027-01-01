package studio

import (
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

func TestSessionStartReplacesTranscriptAndCancels(t *testing.T) {
	m, tt, _, project := openOptionWindow(t, &optionStub{agents: claudeAgent()})
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Claude Sonnet 4.5") }, "model picker")
	for _, label := range []string{"New session page", "Choose project", "Message composer", "Cancel new session"} {
		if _, ok := tt.Find(label); !ok {
			t.Errorf("missing %s", label)
		}
	}
	if _, ok := tt.Find("Conversation stream"); ok {
		t.Fatal("previous transcript is mounted")
	}
	if _, ok := tt.Find("Workspace deck"); ok {
		t.Fatal("right workspace deck should stay hidden on the new session page")
	}
	if !tt.HasText(project.Name) {
		t.Errorf("active project %q missing from new session page", project.Name)
	}
	click(t, tt, "Cancel new session")
	if m.newConversationOpen() {
		t.Fatal("cancel did not leave draft")
	}
}

func TestSessionStartSwitchesProjectAndRestoresSelection(t *testing.T) {
	fake := newWTFake(t, worktreeDir(t, "first", "first.txt"))
	other := fake.addProject(worktreeDir(t, "second", "second.txt"), "Second")
	fake.addSession(daemonlink.Session{ID: "sess-a", Title: "First session"})
	m, tt := fake.openWindow(t)
	selectWorktreeSession(t, m, "sess-a")
	tt.Frame()
	click(t, tt, "New session")
	click(t, tt, "Choose project")
	click(t, tt, "New session project Second")
	if m.shell.Rail().ActiveProjectID() != other.ID || !m.newConversationOpen() {
		t.Fatal("project changed without keeping the new session page")
	}
	click(t, tt, "Cancel new session")
	if m.shell.Rail().ActiveProjectID() != fake.project.ID || m.shell.Sidebar().SelectedID() != "sess-a" {
		t.Fatalf("cancel restored %q %q", m.shell.Rail().ActiveProjectID(), m.shell.Sidebar().SelectedID())
	}
	if n := len(fake.recorded("session.create")); n != 0 {
		t.Fatalf("opened %d sessions before sending", n)
	}
}
