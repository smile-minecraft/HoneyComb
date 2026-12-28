package mobileui

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// TestAgentRowAndDetailShareOneStatus checks that the list row of a session and
// its detail read the same live state: a session whose agent waits for an
// answer says so in both places and never reads as running.
func TestAgentRowAndDetailShareOneStatus(t *testing.T) {
	h := newHarness(t)
	h.applyAgent(testSessions()...)
	h.selectAgent("session-core", testSessionState("session-core"))
	h.selectTab(app.TabAgent)

	h.wantText("OpenCode / Waiting for you")
	h.wantNoText("opencode / Running")
	h.wantNoText("Running")
	// The resting session keeps its own line.
	h.wantText("agy-1 / Idle")
}

// TestAgentRowShowsTimeAndSummary checks that a session row says how much the
// session holds and when it last moved.
func TestAgentRowShowsTimeAndSummary(t *testing.T) {
	h := newHarness(t)
	h.applyAgent(testSessions()...)
	h.selectTab(app.TabAgent)
	h.wantText("2 messages · just now")

	h.clock.Advance(3 * time.Hour)
	h.model.Changed()
	h.tt.Frame()
	h.wantText("2 messages · 3h ago")
}

// TestAgentTabletEmptyListDoesNotAskForSelection checks that an empty session
// list on a tablet says there is nothing yet instead of asking the operator to
// open a session that does not exist.
func TestAgentTabletEmptyListDoesNotAskForSelection(t *testing.T) {
	h := newHarness(t)
	h.tt.Resize(1024, 768)
	if err := h.model.SelectTab(app.TabAgent); err != nil {
		t.Fatalf("SelectTab: %v", err)
	}
	h.tt.Frame()
	h.wantText(AgentEmptyTitle)
	h.wantText(AgentOfflineDetail)
	h.wantNoText("No session selected")
	h.wantNoText(AgentNoSelectionHint)

	// With sessions but no selection the stage still asks for one.
	h.applyAgent(testSessions()...)
	h.wantText(AgentNoSelectionHint)
}

// TestAgentDetailDistinguishesOffline checks that a down broker link is named
// next to the live status instead of being read as a resting agent.
func TestAgentDetailDistinguishesOffline(t *testing.T) {
	h := newHarness(t)
	h.applyAgent(testSessions()...)
	h.selectAgent("session-core", testSessionState("session-core"))
	h.selectTab(app.TabAgent)
	h.wantText(AgentOfflineLabel)

	h.model.SetLink(LinkState{Label: "Connected", Online: true})
	h.tt.Frame()
	h.wantNoText(AgentOfflineLabel)
}

// TestAgentStopAndLongChoicesAreTouchable checks that the stop button of the
// header and a long answer of a question both stay inside the phone and keep
// the touch target of a thumb.
func TestAgentStopAndLongChoicesAreTouchable(t *testing.T) {
	h := newHarness(t)
	h.applyAgent(testSessions()...)
	longName := strings.Repeat("Allow this one command for the whole release ", 3) + "now"
	state := testSessionState("session-core")
	state.Status = client.SessionStatusRunning
	state.Permissions = []client.SessionPermission{{
		ID:     "perm-long",
		Title:  "Run the release checklist?",
		Detail: "The agent wants to run the whole release checklist in the workspace.",
		Choices: []client.SessionPermissionChoice{
			{ID: "choice-long", Name: longName, Kind: "allow_once"},
		},
	}}
	h.selectAgent("session-core", state)
	h.selectTab(app.TabAgent)

	stop, ok := h.tt.AccessByRole(ui.RoleButton, AgentStopActionLabel)
	if !ok {
		t.Fatalf("no stop button; texts %q", h.tt.Texts())
	}
	if stop.Bounds.H < 44 || stop.Bounds.W < 44 {
		t.Fatalf("stop button bounds %v", stop.Bounds)
	}
	choice, ok := h.tt.AccessByRole(ui.RoleButton, "Answer Run the release checklist? with "+longName)
	if !ok {
		t.Fatalf("no long choice; texts %q", h.tt.Texts())
	}
	if choice.Bounds.H < 44 || choice.Bounds.W < 44 {
		t.Fatalf("long choice bounds %v", choice.Bounds)
	}
	if choice.Bounds.X < 0 || choice.Bounds.X+choice.Bounds.W > phoneWidth+.5 {
		t.Fatalf("long choice overflows the phone: %v", choice.Bounds)
	}
}

// TestAgentQuestionKeepsChoiceOrderAndIDs checks that the answers of a question
// reach the host in the order the agent offered them, with the ids the agent
// gave, and that no answer is invented.
func TestAgentQuestionKeepsChoiceOrderAndIDs(t *testing.T) {
	h := newHarness(t)
	h.applyAgent(testSessions()...)
	h.selectAgent("session-core", testSessionState("session-core"))
	h.selectTab(app.TabAgent)

	permission := testPermission()
	want := make([]app.AnswerRequest, 0, len(permission.Choices))
	for _, choice := range permission.Choices {
		h.click("Answer " + permission.Title + " with " + choice.Name)
		want = append(want, app.AnswerRequest{
			SessionID:    "session-core",
			PermissionID: permission.ID,
			ChoiceID:     choice.ID,
		})
	}
	if len(h.answered) != len(want) {
		t.Fatalf("host received answers %+v, want %+v", h.answered, want)
	}
	for i := range want {
		if h.answered[i] != want[i] {
			t.Fatalf("answer %d = %+v, want %+v", i, h.answered[i], want[i])
		}
	}
}
