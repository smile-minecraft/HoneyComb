package session

import (
	"context"
	"errors"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// TestCreateSessionSendsThePickedOptions proves the values picked on the new
// session page reach session.create, so the agent runs with them from its first
// message on, and that a blank pick is not sent at all.
func TestCreateSessionSendsThePickedOptions(t *testing.T) {
	gw := newGateway(t)
	gw.setProjects(client.Project{ID: "project-core", Name: "Core"})
	gw.setAgents(client.ACPAgentInfo{ID: "opencode", DisplayName: "OpenCode", Installed: true})
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	runSession(t, sess)
	waitFor(t, "the project list of the broker", func() bool {
		return len(controller.Agent().Projects()) == 1 && len(controller.Agent().Agents()) == 1
	})

	created, err := sess.CreateSession(context.Background(), app.CreateRequest{
		ProjectID: "project-core",
		Title:     "Roses",
		Agent:     "opencode",
		Options: map[string]string{
			app.SessionOptionModel:        " gpt ",
			app.SessionOptionThoughtLevel: "high",
			"":                            "ignored",
			"model_empty":                 "  ",
		},
	})
	if err != nil {
		t.Fatalf("CreateSession() error = %v", err)
	}
	if created.ID == "" {
		t.Fatalf("CreateSession() = %+v, want the session the broker stored", created)
	}
	creates := gw.recordedCreates()
	if len(creates) != 1 {
		t.Fatalf("session.create was served %d times, want once", len(creates))
	}
	picks := creates[0].Options
	if len(picks) != 2 {
		t.Fatalf("options = %v, want the two picks the page made and no blank one", picks)
	}
	if picks[app.SessionOptionModel] != "gpt" || picks[app.SessionOptionThoughtLevel] != "high" {
		t.Fatalf("options = %v, want the model and the effort that were picked", picks)
	}
}

// TestCreateSessionSendsNoOptionsWhenNoneWerePicked proves a session opened
// without a pick is the same request as before: session.create carries no
// options at all.
func TestCreateSessionSendsNoOptionsWhenNoneWerePicked(t *testing.T) {
	gw := newGateway(t)
	gw.setProjects(client.Project{ID: "project-core", Name: "Core"})
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	runSession(t, sess)
	waitFor(t, "the project list of the broker", func() bool {
		return len(controller.Agent().Projects()) == 1
	})

	if _, err := sess.CreateSession(context.Background(), app.CreateRequest{
		ProjectID: "project-core",
		Title:     "Roses",
	}); err != nil {
		t.Fatalf("CreateSession() error = %v", err)
	}
	creates := gw.recordedCreates()
	if len(creates) != 1 {
		t.Fatalf("session.create was served %d times, want once", len(creates))
	}
	if len(creates[0].Options) != 0 {
		t.Fatalf("options = %v, want none", creates[0].Options)
	}
}

// TestAgentOptionsReadsTheChoicesOfTheAgent proves the page is shown what the
// broker says the agent offers, under the ids session.create takes, and that
// the question names the agent and the project of the page.
func TestAgentOptionsReadsTheChoicesOfTheAgent(t *testing.T) {
	gw := newGateway(t)
	gw.setProjects(client.Project{ID: "project-core", Name: "Core"})
	gw.setAgentOptions(
		client.AgentOption{
			ID:       "model",
			Name:     "Model",
			Category: "model",
			Current:  "sonnet",
			Choices: []client.AgentOptionChoice{
				{Value: "sonnet", Name: "Claude Sonnet"},
				{Value: "gpt", Name: "GPT 5"},
			},
		},
		client.AgentOption{
			ID:       "thought_level",
			Name:     "Thinking",
			Category: "thought_level",
			Current:  "medium",
			Choices: []client.AgentOptionChoice{
				{Value: "medium", Name: "Medium"},
				{Value: "high", Name: "High"},
			},
		},
	)
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	runSession(t, sess)
	waitFor(t, "the project list of the broker", func() bool {
		return len(controller.Agent().Projects()) == 1
	})

	offered, err := sess.AgentOptions(context.Background(), app.SessionOptionsRequest{
		Agent:     "opencode",
		ProjectID: "project-core",
		Options:   map[string]string{app.SessionOptionModel: "gpt"},
	})
	if err != nil {
		t.Fatalf("AgentOptions() error = %v", err)
	}
	if len(offered) != 2 {
		t.Fatalf("AgentOptions() = %+v, want the two options of the agent", offered)
	}
	model := offered[0]
	if model.ID != "model" || model.Category != app.SessionOptionModel || model.Current != "sonnet" {
		t.Fatalf("model option = %+v, want the model of the agent with its current value", model)
	}
	if len(model.Choices) != 2 || model.Choices[0].Value != "sonnet" || model.Choices[0].Name != "Claude Sonnet" {
		t.Fatalf("choices = %+v, want the values the broker listed", model.Choices)
	}
	asks := gw.recordedOptionAsks()
	if len(asks) != 1 {
		t.Fatalf("agent.options was served %d times, want once", len(asks))
	}
	if asks[0].Agent != "opencode" || asks[0].ProjectID != "project-core" {
		t.Fatalf("question = %+v, want the agent and the project of the page", asks[0])
	}
	if asks[0].Options[app.SessionOptionModel] != "gpt" {
		t.Fatalf("question options = %v, want the pick the page already made", asks[0].Options)
	}
}

// TestAgentOptionsSaysWhenTheBrokerHasNone proves a daemon that predates
// agent.options is reported as offering nothing, so the page can say so instead
// of drawing pickers nobody filled.
func TestAgentOptionsSaysWhenTheBrokerHasNone(t *testing.T) {
	gw := newGateway(t)
	gw.setProjects(client.Project{ID: "project-core", Name: "Core"})
	gw.failRPCs = map[string]*client.RPCError{
		client.MethodAgentOptions: {Code: client.CodeMethodNotFound, Message: "method not found"},
	}
	sess, controller := openSession(t, gw, gw.config(memoryTokens(), "123456"), Hooks{})
	runSession(t, sess)
	waitFor(t, "the project list of the broker", func() bool {
		return len(controller.Agent().Projects()) == 1
	})

	offered, err := sess.AgentOptions(context.Background(), app.SessionOptionsRequest{
		Agent:     "opencode",
		ProjectID: "project-core",
	})
	if !errors.Is(err, app.ErrAgentOptionsUnsupported) {
		t.Fatalf("AgentOptions() error = %v, want %v", err, app.ErrAgentOptionsUnsupported)
	}
	if len(offered) != 0 {
		t.Fatalf("AgentOptions() = %+v, want nothing offered", offered)
	}
}
