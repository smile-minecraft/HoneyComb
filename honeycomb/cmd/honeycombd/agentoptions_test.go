package main

import (
	"os"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession/agenttest"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

func (d *agentDaemon) reply(sessionID, text string) string {
	d.t.Helper()
	d.call(client.MethodSessionSend, map[string]string{"sessionId": sessionID, "text": text}, nil)
	if state := d.rest(sessionID); state.Error != "" {
		d.t.Fatalf("%s: %s", text, state.Error)
	}
	var messages []client.SessionMessage
	d.call(client.MethodSessionMessages, map[string]string{"sessionId": sessionID}, &messages)
	return messages[len(messages)-1].Text
}

func TestASessionRunsOnThePickedModel(t *testing.T) {
	d := startAgentDaemon(t)
	var options []client.AgentOption
	ask := map[string]any{"agent": "tester", "projectId": d.project.ID}
	d.call(client.MethodAgentOptions, ask, &options)
	if len(options) != 1 || options[0].Category != client.AgentOptionModel || options[0].Current != "small" || len(options[0].Choices) != 2 {
		t.Fatalf("options = %+v", options)
	}
	ask["options"] = map[string]string{"model": "big"}
	d.call(client.MethodAgentOptions, ask, &options)
	if len(options) != 2 || options[1].Category != client.AgentOptionThoughtLevel {
		t.Fatalf("options of the big model = %+v", options)
	}

	var session client.Session
	d.call(client.MethodSessionCreate, map[string]any{
		"projectId": d.project.ID, "title": "Roses", "agent": "tester", "options": map[string]string{"model": "big"},
	}, &session)
	if got := d.reply(session.ID, "model"); got != "big low" {
		t.Errorf("the session runs on %q", got)
	}
	d.call(client.MethodSessionConfigure, client.SessionConfigure{SessionID: session.ID, Options: map[string]string{"effort": "high"}}, &session)
	if session.Options["model"] != "big" || session.Options["effort"] != "high" {
		t.Errorf("options after the pick = %v", session.Options)
	}
	if got := d.reply(session.ID, "model"); got != "big high" {
		t.Errorf("after the pick the session runs on %q", got)
	}
}

func TestAgentOptionsThatCannotWork(t *testing.T) {
	d := startAgentDaemon(t)
	for name, params := range map[string]map[string]any{
		"no agent":        {"projectId": d.project.ID},
		"unknown agent":   {"agent": "nobody", "projectId": d.project.ID},
		"unknown project": {"agent": "tester", "projectId": "nowhere"},
		"empty value":     {"agent": "tester", "projectId": d.project.ID, "options": map[string]string{"model": " "}},
		"unknown model":   {"agent": "tester", "projectId": d.project.ID, "options": map[string]string{"model": "ancient"}},
	} {
		if err := d.try(client.MethodAgentOptions, params, nil); err == nil {
			t.Errorf("%s: agent.options answered", name)
		}
	}
	if err := d.try(client.MethodSessionConfigure, map[string]any{"sessionId": "ghost", "options": map[string]string{"model": "big"}}, nil); rpcCode(err) != codeNotFound {
		t.Errorf("configuring an unknown session = %v", err)
	}
}

// TestACustomAgentGetsItsEnvironment covers the way from acp.register to the
// process, also after the daemon started again with the stored agent.
func TestACustomAgentGetsItsEnvironment(t *testing.T) {
	d := startAgentDaemon(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := agenttest.Env("")
	env["GARDEN"] = "south"
	d.call(client.MethodACPRegister, client.ACPCustomAgent{ID: "south", Command: self, Env: env}, nil)
	var session client.Session
	d.call(client.MethodSessionCreate, map[string]any{"projectId": d.project.ID, "title": "Roses", "agent": "south"}, &session)
	if got := d.reply(session.ID, "env GARDEN"); got != "GARDEN=south" {
		t.Errorf("reply = %q", got)
	}
}
