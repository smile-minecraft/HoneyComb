package mobileui

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// TestAgentRowAndDetailShareOneStatus checks that the sidebar drawer row of a
// session reflects its live permission-waiting state instead of reporting it as
// running, while tablet stage detail and sidebar agree on the same status.
func TestAgentRowAndDetailShareOneStatus(t *testing.T) {
	h := newHarness(t)
	h.applyAgent(testSessions()...)
	h.selectAgent("session-core", testSessionState("session-core"))
	h.selectTab(app.TabAgent)

	h.openDrawer()
	h.wantText("OpenCode / Waiting for you")
	h.wantNoText("opencode / Running")
	h.wantNoText("Running")
	h.wantText("Docs pass")

	// On tablet the stage detail card and sidebar both reflect the live status.
	h.model.CloseDrawer()
	h.tt.Resize(1024, 768)
	h.tt.Advance(time.Second)
	h.wantText("Waiting for you")
}

// TestAgentRowShowsTimeAndSummary checks that settled session rows in the phone
// sidebar drawer report when the session last moved, while sessionRowMeta still
// formats message count and relative age together.
func TestAgentRowShowsTimeAndSummary(t *testing.T) {
	h := newHarness(t)
	h.applyAgent(testSessions()...)
	h.selectTab(app.TabAgent)
	h.openDrawer()
	h.wantText("Docs pass")
	h.wantText("just now")

	h.clock.Advance(3 * time.Hour)
	h.model.Changed()
	h.tt.Frame()
	h.wantText("3h ago")
	if got := h.model.sessionRowMeta(testSessions()[0]); got != "2 messages · 3h ago" {
		t.Fatalf("sessionRowMeta = %q, want %q", got, "2 messages · 3h ago")
	}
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
// once, in the header that already carries it, and never a second time as a
// chip of the session: a resting agent and an unreachable broker still never
// read the same, and the composer keeps the reason it can not send.
func TestAgentDetailDistinguishesOffline(t *testing.T) {
	h := chatHarness(t)
	h.selectAgent("session-core", testSessionState("session-core"))
	h.selectTab(app.TabAgent)
	h.wantText(AgentOfflineLabel)
	h.wantText(AgentOfflineHint)
	if got := countShownTexts(h.tt.Texts(), AgentOfflineLabel); got != 1 {
		t.Fatalf("the view names the offline state %d times, want 1; texts %q", got, h.tt.Texts())
	}

	h.model.SetLink(LinkState{Label: "Connected", Online: true})
	h.tt.Frame()
	h.wantNoText(AgentOfflineLabel)
	h.wantNoText(AgentOfflineHint)
}

// TestAgentComposerWaitsForASelectedSession checks that no input that can not
// send and no second "choose a session" line stand in the way while no
// conversation is open: the stage already asks for one. The draft the operator
// wrote before the session opened comes back with it and still sends.
func TestAgentComposerWaitsForASelectedSession(t *testing.T) {
	h := chatHarness(t)
	h.selectTab(app.TabAgent)
	h.model.SetLink(LinkState{Label: "Connected", Online: true})
	h.tt.Frame()

	h.wantText(AgentNoSelectionHint)
	h.wantNoText(AgentNoSessionHint)
	if _, ok := h.tt.Find(AgentSendActionLabel); ok {
		t.Fatalf("the send button stands with no conversation open; texts %q", h.tt.Texts())
	}
	if err := h.tt.Focus(AgentComposerLabel); err == nil {
		t.Fatalf("the message input takes focus with no conversation open; texts %q", h.tt.Texts())
	}

	h.model.composer.text.Set("Ship it")
	h.tt.Frame()
	h.selectAgent("session-core", testSessionState("session-core"))
	if got := h.model.composer.text.Peek(); got != "Ship it" {
		t.Fatalf("the composer holds %q after the session opened, want the draft", got)
	}
	if _, ok := h.tt.Find(AgentSendActionLabel); !ok {
		t.Fatalf("no send button with a conversation open; texts %q", h.tt.Texts())
	}
	h.click(AgentSendActionLabel)
	want := app.SendRequest{SessionID: "session-core", Text: "Ship it"}
	if len(h.sent) != 1 || h.sent[0] != want {
		t.Fatalf("host received %+v, want %+v", h.sent, want)
	}
}

// countShownTexts counts how often the view shows one text.
func countShownTexts(texts []string, want string) int {
	n := 0
	for _, text := range texts {
		if text == want {
			n++
		}
	}
	return n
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
