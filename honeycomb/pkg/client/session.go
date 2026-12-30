package client

import (
	"context"
	"fmt"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Session kinds of Session.Kind. A session of a project is what the sidebar
// has always listed; a bot session is the one a native bot runs, and it is
// listed only when a caller asks for it.
const (
	// SessionKindProject is a conversation of a project.
	SessionKindProject = "project"
	// SessionKindBot is the session a native bot runs.
	SessionKindBot = "bot"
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

// EffectiveKind is the kind of the session with the empty kind of an earlier
// daemon resolved to a session of a project.
func (s Session) EffectiveKind() string {
	if s.Kind == "" {
		return SessionKindProject
	}
	return s.Kind
}

// IsBot reports whether the session is one a native bot runs.
func (s Session) IsBot() bool {
	return s.EffectiveKind() == SessionKindBot
}

// SessionListParams narrows session.list. Every field is optional: a zero
// params lists every session of every project, as session.list always did.
type SessionListParams struct {
	// ProjectID keeps the sessions of one project alone. Empty lists the
	// sessions of every project.
	ProjectID string `json:"projectId,omitempty"`
	// IncludeBots lists the sessions native bots run as well. It is false by
	// default, so a caller written before bots existed reads the sessions of
	// projects alone and never a bot session it cannot open.
	IncludeBots bool `json:"includeBots,omitempty"`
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
// device may call. A paired device reads the daemon, lists and reads the files
// of a project registered on this computer, opens a terminal of such a project
// and drives it, opens a session of a project registered on this computer,
// posts a plain text message of its own user, answers a question the agent
// asked and stops the turn it runs. It reads the bots of this computer and
// answers the escalation one of them raised, which is the only say it has over
// them. It answers a decision card as itself - the daemon records the identity
// it authenticated, device:<id>, as the actor of the action - and acknowledges
// the notifications it has shown, so the unread badge of the phone clears.
//
// Everything else - renaming or deleting a session, picking the options of an
// agent, asking for a working copy of a project, writing or deleting a file,
// running a command, creating, changing, deleting, resetting or escalating a
// bot, changing the prompt settings, the swarm quota or the resource budget,
// plugins,
// subscriptions, pairings, the theme, the accounts and the remote listener
// switch - stays on the trusted local transport, where the person at this
// computer is.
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
		// The files of a registered project and of a session of one are a read
		// model too: the daemon resolves the folder itself and answers only
		// paths relative to it.
		MethodProjectFiles,
		MethodProjectFileRead,
		MethodNotificationsList,
		MethodNotificationBadgeState,
		MethodUsageGet,
		// Bots are a read model of this computer, and an escalation is the one
		// write a paired device has over them: a phone reads the bots, reads
		// the escalations they raised and answers one. Creating, changing,
		// deleting, resetting and escalating a bot stay local.
		MethodBotList,
		MethodBotGet,
		MethodBotEscalationList,
		MethodBotEscalationDecide,
		// The hex map of a project is a picture of its tasks and of who works
		// on them: a paired device reads it and never changes it.
		MethodActivePlanHexMap,

		// Read-only catalogs.
		MethodCapabilitySnapshot,
		MethodMCPList,
		MethodSkillList,
		MethodSkillGet,
		MethodCapabilityBindingsGet,
		MethodPluginList,
		MethodPluginContributions,
		MethodACPList,
		MethodACPRegistrySearch,
		MethodThemeGet,
		MethodSubscriptionsList,
		MethodSubscriptionsModels,
		MethodSubscriptionsCatalog,
		MethodWorkBeeModelGet,
		// The prompt injection policy, the Prelude preview and the swarm
		// concurrency quota of this computer are a read model for a paired
		// device: it reads the policy that is applied, previews the Prelude a
		// session would receive and reads the quota it fans out under. Writing
		// the policy or the quota stays on the trusted local transport.
		MethodPromptSettingsGet,
		MethodPromptPreview,
		MethodDispatchQuotaGet,
		// The resource budget and the live resource telemetry of this computer
		// are a read model for a paired device too: it reads the budget that is
		// applied and what the daemon observes of the machine it runs on.
		// Raising or lowering that budget stays on the trusted local transport.
		MethodResourceBudgetGet,
		MethodResourceStatus,

		// GenUI surfaces are readable, and the action a card offers is the one
		// write a paired device has over them: it answers a decision card in its
		// own name, and the daemon holds it to the identity it authenticated.
		MethodGenUISnapshot,
		MethodGenUIDispatchAction,

		// The notifications of this computer are a read model for a paired
		// device, and acknowledging the ones it has shown is the one write it
		// may make over them: the unread badge it clears is the one of the
		// phone. Reading the notification settings stays local.
		MethodNotificationsMarkRead,

		// What a paired device may make an agent do: open a session of a project
		// of this computer, post a plain text message of its own user, answer a
		// question the agent asked, and stop the turn it runs. The daemon holds
		// the two writes to that narrower rule itself, because the allow-list
		// names methods and not what a call may carry.
		MethodSessionCreate,
		MethodSessionSend,
		MethodSessionPermissionRespond,
		MethodSessionCancel,

		// A terminal of a project of this computer: the daemon starts the shell
		// itself in a folder it resolved, and the device reads and closes the
		// stream of the terminal it started and of no other one. Both methods
		// hold a remote call to those narrower rules themselves.
		MethodPTYStart,
		MethodPTYClose,
	}
}

// The remote listener of the daemon: the loopback TCP address a paired device
// reaches honeycombd on. Both methods are served on the trusted local socket
// alone: a paired device reads and never switches the listener it arrived on.
const (
	// MethodRemoteGatewayGet reports the remote listener setting, what is bound
	// right now and whether the command line owns it.
	MethodRemoteGatewayGet = "remoteGateway.get"
	// MethodRemoteGatewaySet switches the remote listener on or off, or moves it
	// to another loopback address, without restarting the daemon.
	MethodRemoteGatewaySet = "remoteGateway.set"
)

// RemoteGatewayStatus is the answer of remoteGateway.get and remoteGateway.set.
type RemoteGatewayStatus struct {
	// Enabled is the stored switch: whether the next boot serves the remote
	// listener. A daemon started with the -addr flag reports that listener
	// instead, together with ManagedByFlag.
	Enabled bool `json:"enabled"`
	// Address is the stored loopback address the listener serves on.
	Address string `json:"address"`
	// Listening tells whether the listener is bound right now.
	Listening bool `json:"listening"`
	// ListenAddr is the address that is actually bound, which is the address
	// with its port filled in when the stored one asked for any free port.
	ListenAddr string `json:"listenAddr,omitempty"`
	// ManagedByFlag tells that this boot took the address from the -addr flag,
	// so the switch can not be moved while the daemon runs.
	ManagedByFlag bool `json:"managedByFlag,omitempty"`
}

// RemoteGatewayUpdate is the payload of remoteGateway.set.
type RemoteGatewayUpdate struct {
	Enabled bool `json:"enabled"`
	// Address is the loopback address to serve on. Empty selects the address
	// the daemon defaults to.
	Address string `json:"address,omitempty"`
}

// RemoteGatewayGet reports the remote listener of the daemon.
func (b *rpcBase) RemoteGatewayGet(ctx context.Context) (RemoteGatewayStatus, error) {
	var out RemoteGatewayStatus
	return out, b.callInto(ctx, MethodRemoteGatewayGet, nil, &out)
}

// RemoteGatewaySet switches the remote listener on or off and returns what the
// daemon serves from then on.
func (b *rpcBase) RemoteGatewaySet(ctx context.Context, update RemoteGatewayUpdate) (RemoteGatewayStatus, error) {
	var out RemoteGatewayStatus
	return out, b.callInto(ctx, MethodRemoteGatewaySet, update, &out)
}

// CreateSession opens an agent session and returns it as the daemon stores it.
func (b *rpcBase) CreateSession(ctx context.Context, create SessionCreate) (Session, error) {
	var out Session
	return out, b.callInto(ctx, MethodSessionCreate, create, &out)
}

// SendSessionMessage posts a plain text message of the user to one session.
func (b *rpcBase) SendSessionMessage(ctx context.Context, sessionID, text string) (SessionMessage, error) {
	if sessionID == "" {
		return SessionMessage{}, fmt.Errorf("%w: session id is required", ErrInvalidConfig)
	}
	return b.SendMessage(ctx, SessionSend{SessionID: sessionID, Text: text, Role: SessionRoleUser})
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

// SessionList returns every agent session of every project. It lists the
// sessions of projects alone: SessionListWith lists the sessions a native bot
// runs as well.
func (b *rpcBase) SessionList(ctx context.Context) ([]Session, error) {
	return b.SessionListWith(ctx, SessionListParams{})
}

// SessionListWith returns the agent sessions matching params. A zero params
// answers what SessionList answers; IncludeBots adds the sessions native bots
// run.
func (b *rpcBase) SessionListWith(ctx context.Context, params SessionListParams) ([]Session, error) {
	var out []Session
	return out, b.callInto(ctx, MethodSessionList, params, &out)
}
