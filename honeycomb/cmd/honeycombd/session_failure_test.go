package main

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// TestAFailedTurnSaysWhatToDoAboutTheModel covers the turn a person cannot see
// the end of: the agent answers with an error, and the session has to say why
// and what to change instead of going quiet.
func TestAFailedTurnSaysWhatToDoAboutTheModel(t *testing.T) {
	d := startAgentDaemon(t)
	var session client.Session
	d.call(client.MethodSessionCreate, map[string]string{"projectId": d.project.ID, "title": "Roses"}, &session)

	var sent client.SessionMessage
	prompt := "refuse model_not_configured anthropic: status 401: authentication_error: x-api-key header is required"
	d.call(client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": prompt}, &sent)

	want := "WorkBee has no model or API key it can use. Pick a model in Settings, under Subscriptions or API Keys."
	state := d.rest(session.ID)
	if state.Status != agentsession.StatusFailed || state.Error != want {
		t.Fatalf("state = %+v, want a failed session saying %q", state, want)
	}

	var messages []client.SessionMessage
	d.call(client.MethodSessionMessages, map[string]string{"sessionId": session.ID}, &messages)
	if len(messages) != 1 || messages[0].Role != client.SessionRoleUser {
		t.Fatalf("transcript = %+v, want the question alone", messages)
	}
}
