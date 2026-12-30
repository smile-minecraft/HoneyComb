package studio

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

func TestSessionRunTypingBarSitsUnderComposerAndStaysCompact(t *testing.T) {
	m, tt := conversationWindow(t)
	tt.Frame()
	m.run.session = "example"
	m.run.run = daemonlink.SessionRun{Status: daemonlink.RunRunning, AgentName: "Codex"}
	m.refresh()
	tt.Frame()

	composer, ok := tt.Find("Conversation composer")
	if !ok {
		t.Fatal("missing composer")
	}
	hint, ok := tt.Find("Session run")
	if !ok {
		t.Fatalf("missing the compact working bar: %q", tt.Texts())
	}
	if hint.H > 24 {
		t.Errorf("working bar height = %v, want a compact row", hint.H)
	}
	if hint.Y < composer.Y+composer.H-1 {
		t.Errorf("working bar at %v sits above the composer at %v", hint, composer)
	}
	if !tt.HasText("Codex is working") {
		t.Errorf("working bar misses the agent status: %q", tt.Texts())
	}
	if _, ok := tt.Find("Session notices"); ok {
		t.Error("a plain running turn drew the heavy notices panel")
	}
	stop, ok := tt.Find("Stop")
	if !ok {
		t.Fatalf("missing the stop control: %q", tt.Texts())
	}
	if stop.H > 22 {
		t.Errorf("stop control height = %v, want a light text button", stop.H)
	}
	if err := tt.Click("Stop"); err != nil {
		t.Fatalf("Click(Stop): %v", err)
	}
}

func TestSessionRunTypingBarNamesStartingAndWaitingStates(t *testing.T) {
	m, tt := conversationWindow(t)
	tt.Frame()
	m.run.session = "example"
	m.run.run = daemonlink.SessionRun{Status: daemonlink.RunStarting, AgentName: "Codex"}
	m.refresh()
	tt.Frame()
	if !tt.HasText("Starting Codex") {
		t.Errorf("starting bar misses its status: %q", tt.Texts())
	}
	if _, ok := tt.Find("Session notices"); ok {
		t.Error("a starting turn without a question drew the heavy notices panel")
	}

	m.run.run = daemonlink.SessionRun{
		Status: daemonlink.RunAwaitingPermission, AgentName: "Codex",
		Permissions: []daemonlink.PermissionPrompt{{
			ID: "p1", Title: "Run a command",
			Choices: []daemonlink.PermissionChoice{{ID: "once", Name: "Allow once"}},
		}},
	}
	m.refresh()
	tt.Frame()
	if !tt.HasText("Codex is waiting for your answer") {
		t.Errorf("waiting bar misses its status: %q", tt.Texts())
	}
	notices, ok := tt.Find("Session notices")
	if !ok {
		t.Fatal("a permission question did not draw the notices panel")
	}
	composer, ok := tt.Find("Conversation composer")
	if !ok {
		t.Fatal("missing composer")
	}
	if notices.Y+notices.H > composer.Y+1 {
		t.Errorf("permission notices at %v overlap the composer at %v", notices, composer)
	}
	hint, ok := tt.Find("Session run")
	if !ok || hint.Y < composer.Y+composer.H-1 {
		t.Errorf("waiting bar %v does not sit under composer %v", hint, composer)
	}
}

func TestSessionRunTypingBarHidesWhenIdle(t *testing.T) {
	m, tt := conversationWindow(t)
	tt.Frame()
	m.run.session = "example"
	m.run.run = daemonlink.SessionRun{Status: daemonlink.RunIdle, AgentName: "Codex"}
	m.refresh()
	tt.Frame()
	if _, ok := tt.Find("Session run"); ok {
		t.Error("an idle turn still drew the working bar")
	}
	if tt.HasText("Codex is working") {
		t.Errorf("an idle turn still names the agent as working: %q", tt.Texts())
	}
}
