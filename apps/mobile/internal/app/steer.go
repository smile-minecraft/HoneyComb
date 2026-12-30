package app

import (
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// SteerRequest is one steering message of the operator to the turn a session is
// running now. It carries the run the message must reach when the phone knows
// it, and the protocol delivery mode the host sends.
type SteerRequest struct {
	// SessionID names the working conversation.
	SessionID string
	// RunID names the turn the message must reach, empty when the turn has not
	// named its run yet.
	RunID string
	// Text is what the operator wrote.
	Text string
	// Mode is how the daemon delivers the text. A running turn is steered in
	// flight; a turn that is still starting queues the text for it.
	Mode protocol.SteerDeliveryMode
}

// Protocol returns the wire request of the steering message.
func (r SteerRequest) Protocol() protocol.SteerRequest {
	return protocol.SteerRequest{
		SessionID: r.SessionID,
		RunID:     r.RunID,
		Text:      r.Text,
		Mode:      r.Mode,
	}
}

// Steer checks a steering message against the turn the selected session is
// running and returns the request to send. A message with no words, a session
// the phone does not hold and a session whose agent is resting are refused here
// instead of asked of the daemon, so the phone never steers a turn it does not
// see running. A turn that has not named its run yet queues the text for it.
func (s *AgentState) Steer(sessionID, text string) (SteerRequest, error) {
	sessionID = strings.TrimSpace(sessionID)
	text = strings.TrimSpace(text)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !hasSession(s.sessions, sessionID) {
		return SteerRequest{}, fmt.Errorf("%w: %s", ErrUnknownSession, sessionID)
	}
	if text == "" {
		return SteerRequest{}, ErrEmptyMessage
	}
	state, ok := s.states[sessionID]
	if !ok || !state.Busy() {
		return SteerRequest{}, fmt.Errorf("%w: %s", ErrAgentNotRunning, sessionID)
	}
	req := SteerRequest{
		SessionID: sessionID,
		Text:      text,
		Mode:      protocol.SteerDeliveryInFlight,
	}
	if state.Turn != nil {
		req.RunID = strings.TrimSpace(state.Turn.ID)
	}
	if req.RunID == "" {
		req.Mode = protocol.SteerDeliveryQueued
	}
	if err := req.Protocol().Validate(); err != nil {
		return SteerRequest{}, fmt.Errorf("app: steer message: %w", err)
	}
	return req, nil
}
