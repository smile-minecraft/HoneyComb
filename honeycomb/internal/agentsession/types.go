package agentsession

import (
	"context"
	"errors"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/sessionworkspace"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Errors a caller tells apart.
var (
	// ErrUnknownSession reports a session the daemon does not know.
	ErrUnknownSession = errors.New("the session does not exist")
	// ErrBusy reports a decision about changes while the agent still works on
	// them.
	ErrBusy = errors.New("the agent is still working; stop it or wait until it is done")
	// ErrNoTurn reports a stop without a running turn.
	ErrNoTurn = errors.New("the agent is not working on anything")
	// ErrUnknownPermission reports an answer to a question that is not open, or
	// a choice the question does not offer.
	ErrUnknownPermission = errors.New("the agent is not waiting for this answer")
	// ErrStopped reports a turn the user stopped.
	ErrStopped = errors.New("stopped by the user")
	// ErrClosed reports a manager that is shutting down.
	ErrClosed = errors.New("the agent sessions are closed")
)

// Status is what the agent of a session is doing.
type Status string

// The states of a session.
const (
	StatusIdle               Status = "idle"
	StatusStarting           Status = "starting"
	StatusRunning            Status = "running"
	StatusAwaitingPermission Status = "awaiting_permission"
	StatusFailed             Status = "failed"
)

// Busy reports whether the agent is inside a turn.
func (s Status) Busy() bool {
	return s == StatusStarting || s == StatusRunning || s == StatusAwaitingPermission
}

// Choice is one answer an agent offers.
type Choice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// Permission is one question the agent waits on.
type Permission struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Detail  string   `json:"detail,omitempty"`
	Choices []Choice `json:"choices"`
}

// State is the live side of one session, as a shell renders it.
type State struct {
	SessionID string `json:"sessionId"`
	Agent     string `json:"agent"`
	AgentName string `json:"agentName"`
	Status    Status `json:"status"`
	Error     string `json:"error,omitempty"`
	// Turn is the work of the running turn, or of the last one.
	Turn *protocol.TurnWorkGroup `json:"turn,omitempty"`
	// Draft is the reply streamed so far. It is empty once the reply is stored.
	Draft       string       `json:"draft,omitempty"`
	Permissions []Permission `json:"permissions,omitempty"`
}

// Session is what the manager needs to know about a stored session.
type Session struct {
	ID          string
	Title       string
	ProjectRoot string
	// Agent is the provider id the session uses, empty until its first turn.
	Agent string
	// ResumeID is the provider's own id of the conversation, empty until the
	// provider opened one.
	ResumeID string
}

// Message is one stored transcript entry, used to brief an agent that cannot
// resume its own conversation.
type Message struct {
	Role string
	Text string
}

// Store is the durable side of the sessions.
type Store interface {
	// Session returns one session, or false when it does not exist.
	Session(id string) (Session, bool)
	// Bind remembers the agent of a session and its conversation.
	Bind(id, agent, resumeID string) error
	// Transcript returns the newest messages of a session, oldest first.
	Transcript(id string, limit int) []Message
	// Reply stores what the agent wrote.
	Reply(id, author, text string) error
	// Notice stores a line of the daemon itself.
	Notice(id, text string) error
	// SetRunning marks a session as working in every list that shows it.
	SetRunning(id string, running bool) error
}

// Workspaces is the part of sessionworkspace.Manager the sessions use.
type Workspaces interface {
	Open(ctx context.Context, sessionID, projectRoot string) (sessionworkspace.Workspace, error)
	Refresh(ctx context.Context, sessionID string) (bool, error)
	Changes(ctx context.Context, sessionID string) (sessionworkspace.Changes, error)
	Apply(ctx context.Context, sessionID, digest string) error
	Discard(ctx context.Context, sessionID, digest string) error
}

// Topic names what an update is about.
type Topic string

// The updates a manager reports. TopicState can fire several times a second
// while an agent streams; the other two mark a step.
const (
	TopicState   Topic = "session.state"
	TopicUpdated Topic = "session.updated"
	TopicChanges Topic = "session.changes"
)

// AgentFor resolves the agent of a session. An empty id asks for the default.
type AgentFor func(id string) (acp.ProviderCapabilities, error)
