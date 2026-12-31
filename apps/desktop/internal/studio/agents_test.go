package studio

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
)

// openEmptyWindow opens a live window over a daemon without any project, as a
// new user has it.
func openEmptyWindow(t *testing.T, stub *agentStub, folder string) (*Model, *ui.Tester) {
	t.Helper()
	socketDir, err := os.MkdirTemp("", "hcs-new-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	daemon := daemontest.StartIn(t, daemontest.Binary(t), t.TempDir(), filepath.Join(socketDir, "hc.sock"))
	return openLiveWindow(t, Options{
		Link:       stub.front(t, daemon.Socket),
		PickFolder: func(i18n.Locale) (string, error) { return folder, nil },
	})
}

func claudeWithoutConnector() daemonlink.ACPAgent {
	return daemonlink.ACPAgent{ID: "claude", DisplayName: "Claude Code", NeedsConnector: true, AgentFound: true, AgentHint: "npm install -g claude"}
}

// TestSetupLeadsToTheFirstConversation walks a new user through the wizard: it
// shows the agents without anything to press first, sets up the one that lacks
// its connector, and ends in a new conversation of the folder they chose.
func TestSetupLeadsToTheFirstConversation(t *testing.T) {
	garden := filepath.Join(t.TempDir(), "garden")
	if err := os.MkdirAll(garden, 0o750); err != nil {
		t.Fatal(err)
	}
	stub := &agentStub{agents: []daemonlink.ACPAgent{
		{ID: "opencode", DisplayName: "OpenCode", InstallHint: "npm install -g opencode-ai"},
		claudeWithoutConnector(),
		{ID: "obscure", DisplayName: "Obscure", InstallHint: "npm install -g obscure"},
	}}
	model, tt := openEmptyWindow(t, stub, garden)
	model.OpenOnboardingOnFirstRun()
	tt.Frame()
	for _, want := range []string{"Your coding agents", "Claude Code", "OpenCode", "Step 1 of 2"} {
		if !tt.HasText(want) {
			t.Errorf("the wizard misses %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText("Obscure") {
		t.Error("the wizard lists an agent the user does not have and hardly wants")
	}
	press(t, tt, "Set up Claude Code")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Setting up...") }, "the installation shows")
	if !stub.called("install claude") {
		t.Errorf("calls = %v", stub.calls)
	}

	press(t, tt, "Next")
	press(t, tt, "Choose a project folder")
	waitUntil(t, tt, 5*time.Second, func() bool { return !model.Shell().Onboarding().IsOpen() }, "the wizard ends")
	if model.Root() != garden {
		t.Errorf("Root = %q, want %q", model.Root(), garden)
	}
	if !model.Shell().Onboarding().Completed() {
		t.Error("the wizard would come back at the next start")
	}
	if !tt.HasText("Describe what you want changed.") {
		t.Errorf("the window does not invite to a first message: %q", tt.Texts())
	}
}

func TestWizardGoesOnWithAProjectThatIsThere(t *testing.T) {
	daemon, _, _, _, root := startSeededDaemon(t, false)
	model, tt := openLiveWindow(t, Options{Link: (&agentStub{}).front(t, daemon.Socket)})
	model.OpenOnboarding()
	press(t, tt, "Next")
	press(t, tt, "Go on with HoneyComb Live")
	if model.Shell().Onboarding().IsOpen() || model.Root() != root {
		t.Errorf("wizard open = %v, root %q, want it closed in %q", model.Shell().Onboarding().IsOpen(), model.Root(), root)
	}
	if _, ok := model.selectedSession(); ok {
		t.Error("the wizard ended in an old conversation")
	}
	if !tt.Focused("Message composer") {
		t.Error("the first message can not be typed right away")
	}
}

// TestAgentsKeepTheirPlaceDuringTheSetup covers a second click on a row of
// buttons: it must not land on another agent than the first.
func TestAgentsKeepTheirPlaceDuringTheSetup(t *testing.T) {
	order := func(agents []daemonlink.ACPAgent) string {
		model := &Model{registry: newRegistryState()}
		model.registry.agents.Set(agents)
		var ids []string
		for _, agent := range model.setupAgents() {
			ids = append(ids, agent.ID)
		}
		return strings.Join(ids, " ")
	}
	const want = "codex opencode claude"
	for name, agents := range map[string][]daemonlink.ACPAgent{
		"before": {{ID: "opencode", Installed: true}, {ID: "codex", NeedsConnector: true, AgentFound: true}, {ID: "claude"}},
		"during": {{ID: "opencode", Installed: true}, {ID: "codex", NeedsConnector: true, AgentFound: true, Installing: true}, {ID: "claude"}},
		"after":  {{ID: "opencode", Installed: true}, {ID: "codex", Installed: true}, {ID: "claude"}},
	} {
		if got := order(agents); got != want {
			t.Errorf("%s the setup: %q, want %q", name, got, want)
		}
	}
}

func TestTabMovesTheFocusAndKeepsTheView(t *testing.T) {
	model, tt, _ := newIntellectTestWindow(t)
	click(t, tt, "studio-native-app")
	if err := tt.Focus("Stage"); err != nil {
		t.Fatal(err)
	}
	view := model.Shell().Stage().View()
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if got := model.Shell().Stage().View(); got != view {
		t.Errorf("Tab changed the view from %s to %s", view, got)
	}
	if tt.Focused("Stage") {
		t.Error("Tab left the focus on the stage")
	}
}

func TestWindowWithoutAProjectAsksForOne(t *testing.T) {
	model, tt := openEmptyWindow(t, &agentStub{}, "")
	if !tt.HasText("Open a project") || tt.HasText("Message composer") {
		t.Fatalf("texts = %q, want only the way to a project", tt.Texts())
	}
	press(t, tt, "Choose a project folder")
	waitUntil(t, tt, 5*time.Second, func() bool { return !model.pickingFolder }, "the dialog closed")
	if !tt.HasText("Open a project") {
		t.Error("a cancelled dialog left the empty window")
	}
}

func TestNewConversationUsesTheChosenAgent(t *testing.T) {
	daemon, _, _, _, _ := startSeededDaemon(t, false)
	stub := &agentStub{agents: []daemonlink.ACPAgent{
		{ID: "zed", DisplayName: "Zed", Installed: true},
		{ID: "opencode", DisplayName: "OpenCode", Installed: true},
		{ID: "claude", DisplayName: "Claude Code"},
		{ID: workBeeID, DisplayName: "WorkBee", Installed: true},
	}}
	model, tt := openLiveWindow(t, Options{Link: stub.front(t, daemon.Socket)})
	press(t, tt, "New session")
	press(t, tt, "Agent: OpenCode")
	if tt.HasText("WorkBee") && model.nextAgent().ID == workBeeID {
		t.Error("WorkBee is offered without a model to run on")
	}
	press(t, tt, "Zed")
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("Water the roses")
	click(t, tt, "Send message")
	waitUntil(t, tt, 5*time.Second, func() bool { return stub.called("create with zed") }, "the session starts with the chosen agent")
}

// TestMessageWaitsForAnAgent sends a message while no agent is ready. It must
// not be lost, and the window has to say what is missing.
func TestMessageWaitsForAnAgent(t *testing.T) {
	daemon, _, _, _, _ := startSeededDaemon(t, false)
	stub := &agentStub{agents: []daemonlink.ACPAgent{claudeWithoutConnector()}}
	model, tt := openLiveWindow(t, Options{Link: stub.front(t, daemon.Socket)})
	press(t, tt, "New session")
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("Water the roses")
	press(t, tt, "Send message")
	if got := model.composerDraft.Peek(); got != "Water the roses" {
		t.Errorf("draft = %q, want the message kept", got)
	}
	if !model.Shell().Onboarding().IsOpen() || model.wizardSnapshot().Step != app.OnboardingStepAgents {
		t.Error("the window does not show how to get an agent")
	}
	if len(stub.calls) != 0 {
		t.Errorf("calls = %v, want none", stub.calls)
	}
}

func TestNextAgentFollowsTheLastOneUsed(t *testing.T) {
	model, _ := newTestWindow(t)
	model.registry.agents.Set([]daemonlink.ACPAgent{
		{ID: "claude", Installed: true}, {ID: "codex", Installed: true}, {ID: "zed", Installed: true},
	})
	if got := model.nextAgent().ID; got != "claude" {
		t.Errorf("agent of a new user = %q, want claude", got)
	}
	model.live.snapshot.Sessions = []daemonlink.Session{
		{ID: "a", Agent: "codex", CreatedAt: fixedNow()},
		{ID: "b", Agent: "zed", CreatedAt: fixedNow().Add(-time.Hour)},
		{ID: "c", Agent: "gone", CreatedAt: fixedNow().Add(time.Hour)},
	}
	if got := model.nextAgent().ID; got != "codex" {
		t.Errorf("agent = %q, want the last one used that is still here", got)
	}
	model.registry.chosen.Set("zed")
	if got := model.nextAgent().ID; got != "zed" {
		t.Errorf("agent = %q, want the chosen one", got)
	}
}

func TestSessionIsRenamedAndDeleted(t *testing.T) {
	_, link, _, session, _ := startSeededDaemon(t, false)
	model, tt := openLiveWindow(t, Options{Link: link})
	click(t, tt, "live-session")
	model.askSessionTitle(session.ID)
	tt.Frame()
	if err := tt.Focus("Session title"); err != nil {
		t.Fatal(err)
	}
	model.sessions.title.Set("  Roses   first ")
	press(t, tt, "Rename")
	waitUntil(t, tt, 5*time.Second, func() bool {
		got, ok := model.selectedSession()
		return ok && got.Title == "Roses first"
	}, "the session has its new title")

	model.askDeleteSession(session.ID)
	press(t, tt, "Cancel")
	if _, ok := model.sessionByID(session.ID); !ok {
		t.Fatal("cancelling deleted the session")
	}
	model.askDeleteSession(session.ID)
	press(t, tt, "Delete")
	waitUntil(t, tt, 5*time.Second, func() bool {
		_, ok := model.sessionByID(session.ID)
		return !ok
	}, "the session is gone")
	if _, ok := model.selectedSession(); ok {
		t.Error("the window still shows a session")
	}
	if status := model.status.Peek(); status != "" {
		t.Errorf("status = %q, want none", status)
	}
}
