package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func runningAgent() *AgentState {
	state := NewAgentState()
	state.SetSessions([]client.Session{{ID: "ses-1", Title: "Live session", Running: true}})
	_ = state.SetState(client.SessionState{
		SessionID: "ses-1",
		Status:    client.SessionStatusRunning,
		Turn: &protocol.TurnWorkGroup{
			ID:        "run-7",
			SessionID: "ses-1",
			Title:     "Working",
			Status:    protocol.TurnStatusRunning,
		},
	})
	return state
}

// TestSteerBuildsInFlightRequest proves a steering message for a running turn
// names its session and run, trims the text and travels in flight.
func TestSteerBuildsInFlightRequest(t *testing.T) {
	state := runningAgent()
	req, err := state.Steer(" ses-1 ", "  focus on the failing test  ")
	if err != nil {
		t.Fatalf("Steer() error = %v", err)
	}
	if req.SessionID != "ses-1" || req.RunID != "run-7" || req.Text != "focus on the failing test" ||
		req.Mode != protocol.SteerDeliveryInFlight {
		t.Errorf("Steer() = %+v, want the trimmed draft pinned to run-7 in flight", req)
	}
	wire := req.Protocol()
	if wire.SessionID != "ses-1" || wire.RunID != "run-7" || wire.Mode != protocol.SteerDeliveryInFlight {
		t.Errorf("Protocol() = %+v, want the wire request", wire)
	}
	if err := wire.Validate(); err != nil {
		t.Errorf("Protocol().Validate() error = %v, want a valid request", err)
	}
}

// TestSteerQueuesWhileTheTurnNamesNoRun proves a busy session whose turn has
// not named its run yet queues the text instead of pinning an empty run.
func TestSteerQueuesWhileTheTurnNamesNoRun(t *testing.T) {
	state := NewAgentState()
	state.SetSessions([]client.Session{{ID: "ses-1", Running: true}})
	_ = state.SetState(client.SessionState{SessionID: "ses-1", Status: client.SessionStatusStarting})
	req, err := state.Steer("ses-1", "wait for the turn")
	if err != nil {
		t.Fatalf("Steer() error = %v", err)
	}
	if req.RunID != "" || req.Mode != protocol.SteerDeliveryQueued {
		t.Errorf("Steer() = %+v, want a queued delivery without a run", req)
	}
	if err := req.Protocol().Validate(); err != nil {
		t.Errorf("Protocol().Validate() error = %v, want a valid queued request", err)
	}
}

// TestSteerRefusesWhatThePhoneCannotSend proves an empty message, an unknown
// session, a resting agent and an oversized text are refused before the call.
func TestSteerRefusesWhatThePhoneCannotSend(t *testing.T) {
	state := runningAgent()
	cases := []struct {
		name      string
		sessionID string
		text      string
		want      error
	}{
		{"empty text", "ses-1", "   ", ErrEmptyMessage},
		{"unknown session", "ses-missing", "go", ErrUnknownSession},
	}
	for _, tc := range cases {
		if _, err := state.Steer(tc.sessionID, tc.text); !errors.Is(err, tc.want) {
			t.Errorf("%s: Steer() error = %v, want %v", tc.name, err, tc.want)
		}
	}
	if _, err := state.Steer("ses-1", strings.Repeat("x", protocol.MaxSteerTextBytes+1)); err == nil {
		t.Error("Steer() with an oversized text error = nil, want a validation error")
	}

	resting := NewAgentState()
	resting.SetSessions([]client.Session{{ID: "ses-1"}})
	_ = resting.SetState(client.SessionState{SessionID: "ses-1", Status: client.SessionStatusIdle})
	if _, err := resting.Steer("ses-1", "go"); !errors.Is(err, ErrAgentNotRunning) {
		t.Errorf("Steer() on a resting agent error = %v, want %v", err, ErrAgentNotRunning)
	}
}
