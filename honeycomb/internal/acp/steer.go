package acp

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// MethodSessionSteer is the ACP method that hands a running session a runtime
// steering message. Unlike session/prompt it never opens a turn of its own, so
// the host may call it while the prompt of the same session keeps streaming.
const MethodSessionSteer = "session/steer"

// SteerResult is the agent answer to a session/steer request. Accepted reports
// whether the running turn took the message; a rejected steer leaves the turn
// running, so the caller still decides whether to cancel it.
type SteerResult struct {
	// Accepted reports whether the running turn took the steering message.
	Accepted bool `json:"accepted"`
	// Steered is the alias earlier WorkBee ACP servers answer with instead of
	// Accepted. Steer folds it into Accepted, so a steer that reached the
	// running turn is never read as a refused one.
	Steered bool `json:"steered,omitempty"`
	// SessionID echoes the steered session, defaulting to the requested id.
	SessionID string `json:"sessionId,omitempty"`
	// TurnID names the turn that took the message when the agent reports one.
	TurnID string `json:"turnId,omitempty"`
	// Reason explains a rejected steer when the agent gives one.
	Reason string `json:"reason,omitempty"`
}

// SupportsSteer reports whether the provider accepts session/steer. Support is
// declared by the capability matrix: the ACP initialize handshake of this
// client mirrors only image, audio and embeddedContext in promptCapabilities,
// so there is no handshake flag to read at runtime yet. A provider that
// declares support and then answers session/steer with JSON-RPC method not
// found is still reported as unsupported by Steer.
func (c *Client) SupportsSteer() bool {
	return c.caps.SupportsSessionSteer
}

// Steer sends a steering message to a session whose prompt turn is still
// running. It shares the connection with the in flight session/prompt request
// instead of taking the turn slot, so it neither blocks on the running turn nor
// trips ErrPromptInFlight, and it leaves the turn slot to Prompt alone.
//
// The call is rejected before anything is written when the session id or the
// text is empty, and it returns an error wrapping ErrUnsupported when the
// provider does not declare session/steer support.
func (c *Client) Steer(ctx context.Context, sessionID string, text string) (SteerResult, error) {
	if err := c.requireInitialized(); err != nil {
		return SteerResult{}, err
	}
	trimmedSession := strings.TrimSpace(sessionID)
	if trimmedSession == "" {
		return SteerResult{}, fmt.Errorf("%w: session id is required for %s", ErrProtocol, MethodSessionSteer)
	}
	trimmedText := strings.TrimSpace(text)
	if trimmedText == "" {
		return SteerResult{}, fmt.Errorf("%w: steer text is required for %s", ErrProtocol, MethodSessionSteer)
	}
	if !c.SupportsSteer() {
		return SteerResult{}, fmt.Errorf("%w: provider %q does not support %s", ErrUnsupported, c.caps.ID, MethodSessionSteer)
	}
	params := map[string]string{
		"sessionId": trimmedSession,
		"text":      trimmedText,
	}
	var result SteerResult
	if err := c.call(ctx, MethodSessionSteer, params, &result); err != nil {
		// An agent that answers method not found does not steer after all, so the
		// caller gets the same answer as a provider that never declared it.
		if unsupportedMethod(err) {
			return SteerResult{}, fmt.Errorf("%w: provider %q does not support %s: %w", ErrUnsupported, c.caps.ID, MethodSessionSteer, err)
		}
		return SteerResult{}, err
	}
	if result.Steered {
		result.Accepted = true
	}
	if strings.TrimSpace(result.SessionID) == "" {
		result.SessionID = trimmedSession
	}
	return result, nil
}

// unsupportedMethod reports whether err carries a JSON-RPC method not found
// answer, which is how an agent rejects a method it does not implement.
func unsupportedMethod(err error) bool {
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) {
		return false
	}
	return rpcErr.Code == rpcCodeMethodNotFound
}
