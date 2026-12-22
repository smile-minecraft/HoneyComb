package client

import (
	"context"
	"fmt"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Session statuses of SessionState.Status, as honeycombd reports them.
const (
	// SessionStatusIdle is a session with nothing running.
	SessionStatusIdle = "idle"
	// SessionStatusStarting is a session whose agent is starting a turn.
	SessionStatusStarting = "starting"
	// SessionStatusRunning is a session whose agent is working on a turn.
	SessionStatusRunning = "running"
	// SessionStatusAwaitingPermission is a session whose agent waits for an
	// answer to a question it asked.
	SessionStatusAwaitingPermission = "awaiting_permission"
	// SessionStatusFailed is a session whose last turn failed.
	SessionStatusFailed = "failed"
)

// Busy reports whether the agent of the session is inside a turn. It mirrors
// what the daemon counts as working, so a phone never shows a stop button for
// an agent that is not running.
func (s SessionState) Busy() bool {
	return s.Status == SessionStatusStarting || s.Status == SessionStatusRunning || s.Status == SessionStatusAwaitingPermission
}

// SessionPermissionChoice is one answer an agent offers for a question. ID and
// Name are echoed back exactly as the agent gave them: the phone never invents
// a choice the agent does not offer.
type SessionPermissionChoice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind,omitempty"`
}

// SessionPermission is one question the agent of a session waits on.
type SessionPermission struct {
	ID      string                    `json:"id"`
	Title   string                    `json:"title"`
	Detail  string                    `json:"detail,omitempty"`
	Choices []SessionPermissionChoice `json:"choices"`
}

// SessionState is what the agent of one session is doing, as session.state
// answers it.
type SessionState struct {
	SessionID string `json:"sessionId"`
	// Agent is the provider id the session uses, for example "opencode".
	Agent string `json:"agent,omitempty"`
	// AgentName is the readable name of that provider.
	AgentName string `json:"agentName,omitempty"`
	// Status is one of the SessionStatus values.
	Status string `json:"status"`
	// Error is why the last turn failed, empty otherwise.
	Error string `json:"error,omitempty"`
	// Turn is the work of the running turn, or of the last one.
	Turn *protocol.TurnWorkGroup `json:"turn,omitempty"`
	// Draft is the reply streamed so far.
	Draft string `json:"draft,omitempty"`
	// Permissions are the questions the agent waits on right now.
	Permissions []SessionPermission `json:"permissions,omitempty"`
}

// Permission returns the question a permissionID names, or false when the
// agent is no longer waiting on it.
func (s SessionState) Permission(permissionID string) (SessionPermission, bool) {
	for _, permission := range s.Permissions {
		if permission.ID == permissionID {
			return permission, true
		}
	}
	return SessionPermission{}, false
}

// Choice returns the answer of a question that choiceID names, or false when
// the agent offers no such choice.
func (p SessionPermission) Choice(choiceID string) (SessionPermissionChoice, bool) {
	for _, choice := range p.Choices {
		if choice.ID == choiceID {
			return choice, true
		}
	}
	return SessionPermissionChoice{}, false
}

// PairingResult is the answer of pairing.exchange: the device credential plus
// the identity it belongs to. The token is the only secret and is never stored
// on the daemon side except as a hash.
type PairingResult struct {
	Token      string `json:"token"`
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
}

// PairedDeviceMethods is the complete allow-list of gateway methods a paired
// device may call. Everything else - posting messages, creating sessions,
// changing settings, plugins, subscriptions or pairings, opening terminals and
// rendering plugin surfaces - stays on the trusted local transport.
//
// The list is deliberately closed: a method added to the daemon is refused to
// a paired device until it is named here.
func PairedDeviceMethods() []string {
	return []string{
		// Handshake and liveness.
		MethodPing,
		MethodPairingExchange,
		MethodSystemHealth,
		MethodSystemCapabilities,

		// Read models: projects, work, sessions, transcripts and what the agent
		// of a session is doing.
		MethodProjectList,
		MethodWorkList,
		MethodWorkGet,
		MethodSessionList,
		MethodSessionMessages,
		MethodSessionState,
		MethodNotificationsList,
		MethodNotificationBadgeState,
		MethodUsageGet,
		MethodBotList,

		// Read-only catalogs.
		MethodPluginList,
		MethodPluginContributions,
		MethodACPList,
		MethodACPRegistrySearch,
		MethodThemeGet,
		MethodSubscriptionsList,
		MethodSubscriptionsModels,
		MethodSubscriptionsCatalog,
		MethodWorkBeeModelGet,

		// GenUI surfaces are readable; dispatching actions on them is not.
		MethodGenUISnapshot,

		// The two things a paired device may make an agent do: answer a question
		// the agent asked, and stop the turn it runs.
		MethodSessionPermissionRespond,
		MethodSessionCancel,
	}
}

// SessionState returns what the agent of one session is doing.
func (b *rpcBase) SessionState(ctx context.Context, sessionID string) (SessionState, error) {
	if sessionID == "" {
		return SessionState{}, fmt.Errorf("%w: session id is required", ErrInvalidConfig)
	}
	var out SessionState
	return out, b.callInto(ctx, MethodSessionState, map[string]string{"sessionId": sessionID}, &out)
}

// RespondToPermission answers one question the agent of a session waits on.
// Both the question id and the choice id are echoed back as the agent gave
// them; a question that already closed or a choice the agent does not offer is
// refused by the daemon.
func (b *rpcBase) RespondToPermission(ctx context.Context, sessionID, permissionID, choiceID string) error {
	if sessionID == "" {
		return fmt.Errorf("%w: session id is required", ErrInvalidConfig)
	}
	if permissionID == "" {
		return fmt.Errorf("%w: permission id is required", ErrInvalidConfig)
	}
	if choiceID == "" {
		return fmt.Errorf("%w: choice id is required", ErrInvalidConfig)
	}
	_, err := b.Call(ctx, MethodSessionPermissionRespond, map[string]string{
		"sessionId":    sessionID,
		"permissionId": permissionID,
		"choiceId":     choiceID,
	})
	return err
}

// CancelSession stops the turn the agent of a session is running.
func (b *rpcBase) CancelSession(ctx context.Context, sessionID string) error {
	if sessionID == "" {
		return fmt.Errorf("%w: session id is required", ErrInvalidConfig)
	}
	_, err := b.Call(ctx, MethodSessionCancel, map[string]string{"sessionId": sessionID})
	return err
}

// PairingExchange trades a one-time pairing code for a device credential.
func (b *rpcBase) PairingExchange(ctx context.Context, code, deviceName string) (PairingResult, error) {
	if code == "" {
		return PairingResult{}, fmt.Errorf("%w: pairing code is required", ErrInvalidConfig)
	}
	var out PairingResult
	return out, b.callInto(ctx, MethodPairingExchange, map[string]string{
		"code":       code,
		"deviceName": deviceName,
	}, &out)
}

// SessionList returns every agent session.
func (b *rpcBase) SessionList(ctx context.Context) ([]Session, error) {
	return b.Sessions(ctx, "")
}
