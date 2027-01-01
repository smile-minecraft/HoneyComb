package mobileui

import (
	"errors"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
)

// errOptionsRefused is a broker that could not say which options an agent
// offers.
var errOptionsRefused = errors.New("rpc error -32603: the agent is gone")

// openNewSessionPage walks the phone to the new session page: the drawer of the
// Agent tab carries the action, and the page stands in place of the
// conversation.
func openNewSessionPage(t *testing.T, h *harness) {
	t.Helper()
	h.selectTab(app.TabAgent)
	h.openDrawer()
	h.click(AgentNewSessionActionLabel)
	if !h.tt.HasText(AgentNewSessionTitle) {
		t.Fatalf("the new session page did not open; texts %q", h.tt.Texts())
	}
}

// modelAndEffort are the options an agent offers: the models it runs with and
// the effort it thinks at.
func modelAndEffort(app.SessionOptionsRequest) ([]app.SessionOption, error) {
	return []app.SessionOption{
		{
			ID:       "model",
			Name:     "Model",
			Category: app.SessionOptionModel,
			Current:  "sonnet",
			Choices: []app.SessionOptionChoice{
				{Value: "sonnet", Name: "Claude Sonnet"},
				{Value: "gpt", Name: "GPT 5"},
			},
		},
		{
			ID:       "thought_level",
			Name:     "Thinking",
			Category: app.SessionOptionThoughtLevel,
			Current:  "medium",
			Choices: []app.SessionOptionChoice{
				{Value: "medium", Name: "Medium"},
				{Value: "high", Name: "High"},
			},
		},
	}, nil
}

// TestNewSessionPageDeliversTheModelAndEffortPicked proves the page offers the
// options the broker listed for the project and the agent, and that the values
// the operator picks reach the host with the session it opens.
func TestNewSessionPageDeliversTheModelAndEffortPicked(t *testing.T) {
	h := chatHarness(t)
	h.offerOption = modelAndEffort
	openNewSessionPage(t, h)

	h.wantText("Claude Sonnet")
	h.wantText("Medium")
	// The page asks about the project and the agent it names.
	if len(h.optionRequests) != 1 {
		t.Fatalf("agent options were asked %d times, want once", len(h.optionRequests))
	}
	if got := h.optionRequests[0]; got.ProjectID != "project-core" || got.Agent != "" {
		t.Fatalf("question = %+v, want the first project and the default agent", got)
	}

	h.click("Choose agent")
	h.click("New session agent OpenCode")
	if len(h.optionRequests) != 2 || h.optionRequests[1].Agent != "opencode" {
		t.Fatalf("questions = %+v, want the agent picked to be asked about", h.optionRequests)
	}
	h.click("Choose model")
	h.click("New session model GPT 5")
	h.click("Choose model")
	h.click("New session effort High")
	h.click("Close option menu")
	fillPairingField(t, h.tt, AgentTitleLabel, "Tidy the docs")
	h.click(AgentCreateActionLabel)
	h.tt.Advance(time.Second)

	if len(h.created) != 1 {
		t.Fatalf("host was asked to open %+v, want once", h.created)
	}
	created := h.created[0]
	if created.ProjectID != "project-core" || created.Agent != "opencode" || created.Title != "Tidy the docs" {
		t.Fatalf("host received %+v, want the project, the agent and the title of the page", created)
	}
	if len(created.Options) != 2 || created.Options[app.SessionOptionModel] != "gpt" ||
		created.Options[app.SessionOptionThoughtLevel] != "high" {
		t.Fatalf("host received options %+v, want the model and the effort that were picked", created.Options)
	}
	if h.model.newSession.open.Peek() {
		t.Fatal("the page stayed open after the session was opened")
	}
	if len(h.selected) != 1 || h.selected[0] != "session-new" {
		t.Fatalf("host received select %q, want the new session", h.selected)
	}
}

// TestNewSessionPageSendsTheCurrentValuesWhenNothingIsPicked proves the page
// opens with what the agent uses now, so the session it opens runs with the
// values the operator saw on screen.
func TestNewSessionPageSendsTheCurrentValuesWhenNothingIsPicked(t *testing.T) {
	h := chatHarness(t)
	h.offerOption = modelAndEffort
	openNewSessionPage(t, h)
	fillPairingField(t, h.tt, AgentTitleLabel, "Tidy the docs")
	h.click(AgentCreateActionLabel)
	h.tt.Advance(time.Second)

	if len(h.created) != 1 {
		t.Fatalf("host was asked to open %+v, want once", h.created)
	}
	picks := h.created[0].Options
	if picks[app.SessionOptionModel] != "sonnet" || picks[app.SessionOptionThoughtLevel] != "medium" {
		t.Fatalf("options = %+v, want the values the agent said it uses now", picks)
	}
}

// TestNewSessionPageCancelRestoresWhatItChanged proves Cancel opens nothing and
// puts the page back the way it was found.
func TestNewSessionPageCancelRestoresWhatItChanged(t *testing.T) {
	h := chatHarness(t)
	h.offerOption = modelAndEffort
	openNewSessionPage(t, h)

	h.click("Choose project")
	h.click("New session project Blog")
	h.click("Choose model")
	h.click("New session model GPT 5")
	fillPairingField(t, h.tt, AgentTitleLabel, "Tidy the docs")
	h.click("Cancel new session")

	if len(h.created) != 0 {
		t.Fatalf("host was asked to open %+v, want nothing", h.created)
	}
	if len(h.selected) != 0 {
		t.Fatalf("host was asked to select %q, want nothing", h.selected)
	}
	h.wantNoText(AgentNewSessionTitle)
	form := h.model.newSession
	if got := form.project.Peek(); got != "project-core" {
		t.Fatalf("project after Cancel = %q, want project-core", got)
	}
	if got := form.model.Peek(); got != "" {
		t.Fatalf("model after Cancel = %q, want nothing picked", got)
	}
	if got := form.title.Peek(); got != "" {
		t.Fatalf("title after Cancel = %q, want nothing written", got)
	}
	// The screen the operator left is back, and the page opens again from it.
	h.openDrawer()
	h.wantText(AgentNewSessionLabel)
}

// TestNewSessionPageHidesTheConversationBehind proves the new session page is a
// page of its own: the conversation that was open, and the composer that writes
// into it, are not on screen while the page stands.
func TestNewSessionPageHidesTheConversationBehind(t *testing.T) {
	h := chatHarness(t)
	h.selectTab(app.TabAgent)
	h.selectAgent("session-core", testSessionState("session-core"))
	h.wantText("Run the mobile tests please.")
	h.wantText(AgentComposerLabel)

	openNewSessionPage(t, h)
	h.wantText(AgentNewSessionTitle)
	h.wantNoText("Run the mobile tests please.")
	h.wantNoText(AgentComposerLabel)
	h.wantNoText(AgentSendActionLabel)

	h.click("Cancel new session")
	h.wantText("Run the mobile tests please.")
	h.wantText(AgentComposerLabel)
}

// TestNewSessionPageSaysWhenTheBrokerOffersNoOptions proves a broker with no
// agent.options is said out loud instead of leaving pickers nobody filled.
func TestNewSessionPageSaysWhenTheBrokerOffersNoOptions(t *testing.T) {
	h := chatHarness(t)
	openNewSessionPage(t, h)

	h.wantText(AgentOptionsUnsupportedNotice)
	h.wantNoText(AgentModelLabel)
	h.wantNoText(AgentEffortLabel)
}

// TestNewSessionPageSaysWhichChoiceTheAgentDoesNotOffer proves an agent that
// offers a model and no effort still shows its models, and says that it offers
// no reasoning effort rather than showing an empty picker.
func TestNewSessionPageSaysWhichChoiceTheAgentDoesNotOffer(t *testing.T) {
	h := chatHarness(t)
	h.offerOption = func(app.SessionOptionsRequest) ([]app.SessionOption, error) {
		return []app.SessionOption{{
			ID:       "model",
			Name:     "Model",
			Category: app.SessionOptionModel,
			Current:  "sonnet",
			Choices: []app.SessionOptionChoice{
				{Value: "sonnet", Name: "Claude Sonnet"},
				{Value: "gpt", Name: "GPT 5"},
			},
		}}, nil
	}
	openNewSessionPage(t, h)

	h.wantText("Claude Sonnet")
	h.click("Choose model")
	h.wantText("GPT 5")
	h.wantText(AgentEffortAbsentNotice)
	h.wantNoText("High")
}

// TestNewSessionPageSaysWhenTheAgentOffersNothing proves an agent that lists no
// option at all is reported as offering none.
func TestNewSessionPageSaysWhenTheAgentOffersNothing(t *testing.T) {
	h := chatHarness(t)
	h.offerOption = func(app.SessionOptionsRequest) ([]app.SessionOption, error) {
		return nil, nil
	}
	openNewSessionPage(t, h)

	h.wantText(AgentOptionsUnsupportedNotice)
	h.wantNoText(AgentModelLabel)
}

// TestNewSessionPageSaysWhenTheOptionsCouldNotBeRead proves a refusal of
// agent.options leaves the page saying so, and that the operator can still open
// a session with the defaults of the agent.
func TestNewSessionPageSaysWhenTheOptionsCouldNotBeRead(t *testing.T) {
	h := chatHarness(t)
	h.optionErr = errOptionsRefused
	openNewSessionPage(t, h)

	h.wantText(AgentOptionsFailedNotice)
	h.wantText(AgentNewSessionTitle)
	fillPairingField(t, h.tt, AgentTitleLabel, "Tidy the docs")
	h.click(AgentCreateActionLabel)
	h.tt.Advance(time.Second)
	if len(h.created) != 1 {
		t.Fatalf("host was asked to open %+v, want once", h.created)
	}
	if len(h.created[0].Options) != 0 {
		t.Fatalf("options = %+v, want none: the broker offered nothing to pick", h.created[0].Options)
	}
}

func TestNewSessionUsesProviderOptionIDs(t *testing.T) {
	h := chatHarness(t)
	h.offerOption = func(r app.SessionOptionsRequest) ([]app.SessionOption, error) {
		o, e := modelAndEffort(r)
		o[0].ID = "provider_model"
		o[1].ID = "reasoning_effort"
		return o, e
	}
	openNewSessionPage(t, h)
	h.click("Choose model")
	h.click("New session model GPT 5")
	if got := h.optionRequests[len(h.optionRequests)-1].Options["provider_model"]; got != "gpt" {
		t.Fatalf("model refresh = %q", got)
	}
	h.click("Choose model")
	h.click("New session effort High")
	h.click("Close option menu")
	fillPairingField(t, h.tt, AgentTitleLabel, "Test")
	h.click(AgentCreateActionLabel)
	h.tt.Advance(time.Second)
	if len(h.created) != 1 || h.created[0].Options["provider_model"] != "gpt" || h.created[0].Options["reasoning_effort"] != "high" {
		t.Fatalf("created = %+v", h.created)
	}
}

func TestNewSessionHistoryScopedToProjectAndAgent(t *testing.T) {
	rows := testSessions()
	rows[0].Agent = "opencode"
	rows[0].Options = map[string]string{"model": "local"}
	rows[1].Agent = "opencode"
	rows[1].ProjectID = "other"
	rows[1].Options = map[string]string{"model": "wrong"}
	req := app.SessionOptionsRequest{Agent: "opencode", ProjectID: rows[0].ProjectID}
	opts := previousSessionOptions(rows, req)
	if len(opts) != 1 || len(opts[0].Choices) != 1 || opts[0].Choices[0].Value != "local" || opts[0].Current != "" {
		t.Fatalf("unexpected history %+v", opts)
	}
	req.Agent = "claude"
	if len(previousSessionOptions(rows, req)) != 0 {
		t.Fatal("leaked across agents")
	}
}

func TestPairedSessionWithoutCatalogAcceptsExplicitIDs(t *testing.T) {
	h := chatHarness(t)
	h.optionErr = app.ErrAgentOptionsUnsupported
	openNewSessionPage(t, h)
	h.click("Choose agent")
	h.click("New session agent OpenCode")
	fillPairingField(t, h.tt, "Model ID", "custom")
	fillPairingField(t, h.tt, "Reasoning effort ID", "high")
	fillPairingField(t, h.tt, AgentTitleLabel, "Test")
	h.click(AgentCreateActionLabel)
	h.tt.Advance(time.Second)
	if len(h.created) != 1 || h.created[0].Options["model"] != "custom" || h.created[0].Options["thought_level"] != "high" {
		t.Fatalf("created = %+v", h.created)
	}
}
