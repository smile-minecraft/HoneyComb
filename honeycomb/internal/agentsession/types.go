package agentsession

import (
	"errors"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Errors a caller tells apart.
var (
	// ErrUnknownSession reports a session the daemon does not know.
	ErrUnknownSession = errors.New("the session does not exist")
	// ErrNoTurn reports a stop without a running turn.
	ErrNoTurn = errors.New("the agent is not working on anything")
	// ErrUnknownPermission reports an answer to a question that is not open, or
	// a choice the question does not offer.
	ErrUnknownPermission = errors.New("the agent is not waiting for this answer")
	// ErrStopped reports a turn that was cut short, by the user or by the
	// agent itself.
	ErrStopped = errors.New("the turn was stopped")
	// ErrUsersTurn reports a conversation another one handed out whose user
	// writes in it now, so only the user stops it or goes on with it.
	ErrUsersTurn = errors.New("the user is working in this conversation now")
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

	// Outcome is how the last turn of this run of the daemon ended. It is empty
	// before the first one ended, and says nothing while a turn runs.
	Outcome Moment `json:"-"`
	// UsersTurn tells that the running turn, or a message that waits behind it,
	// was written by the user and not by the conversation that handed this one
	// out.
	UsersTurn bool `json:"-"`
	// Stopping tells that the running turn was told to stop and has not yet.
	Stopping bool `json:"-"`
}

// Session is what the manager needs to know about a stored session.
type Session struct {
	ID          string
	Title       string
	ProjectRoot string
	// WorkDir is the folder the session works in when that is not the project
	// folder itself: the working copy of a session that owns one. Empty means
	// the project folder.
	WorkDir string
	// Agent is the provider id the session uses, empty until its first turn.
	Agent string
	// ResumeID is the provider's own id of the conversation, empty until the
	// provider opened one.
	ResumeID string
	// Account is the added account the session runs in, empty for the default
	// account of the agent: the sign-in the person already has.
	Account string
	// Options are the values the user picked for the options of the agent, by
	// option id. An option without one keeps the default of the agent.
	Options map[string]string
}

// runBy returns the session with the agent that really runs it: a session
// without an agent of its own gets the default one.
func (s Session) runBy(caps acp.ProviderCapabilities) Session {
	s.Agent = caps.ID
	return s
}

// Launch is where and how the agent of a session runs.
type Launch struct {
	// WorkingDir is the folder the agent works in.
	WorkingDir string
	// Env is added to the environment of the process.
	Env map[string]string
	// MCPServers are offered to an agent that takes them.
	MCPServers []protocol.MCPServerSpec
	// Secrets are values in this launch the agent must not be heard repeating.
	Secrets []string
	// Prelude is said to the agent before the first message of a conversation
	// this launch opens, and by no message after it: how it is meant to work,
	// in which language it answers. It reaches the agent alone, never the
	// transcript. Empty says nothing.
	Prelude string
	// SystemPrompt is what this one session is told about itself before the
	// first message, after the prelude. It reaches the agent alone, never the
	// transcript. Empty says nothing.
	SystemPrompt string
	// ReadOnly says this conversation may not change anything: the agent reads
	// and answers, and every permission it asks for is turned down without
	// troubling the user. False lets the user answer every question, as every
	// session of the studio does.
	ReadOnly bool
	// IdleTimeout, when positive, is how long the process of this launch
	// survives without work, instead of what the manager is set to. It is what
	// lets a conversation that is worked in often keep its agent, and one that
	// was used once let go of its process as soon as it rests. Zero or less
	// keeps the timeout of the manager.
	IdleTimeout time.Duration
	// Ended is called once when the process of this launch is gone, or never
	// came up. Nil is allowed.
	Ended func()
}

// ended returns Ended in a form that is safe to call more than once.
func (l Launch) ended() func() {
	if l.Ended == nil {
		return func() {}
	}
	return sync.OnceFunc(l.Ended)
}

func (l Launch) profile(provider string) acp.AgentProfile {
	return acp.AgentProfile{ProviderID: provider, WorkingDir: l.WorkingDir, Env: l.Env, MCPServers: l.MCPServers}
}

// Message is one stored transcript entry, used to brief an agent that cannot
// resume its own conversation.
type Message struct {
	ID   string
	Role string
	Text string
	// Images is how many attachments the message carries. The files themselves
	// are not carried into a briefed conversation; the brief only says they were
	// there. Unnamed images keep this count and leave Files empty.
	Images int
	// Files names the attachments when the transcript recorded a name, or when
	// a message carried a file that is not an image.
	Files []string
}

// Attachment is one stored file of a session message, as the agent reads it.
type Attachment struct {
	// ID names the stored file.
	ID string
	// Name is the file name stored with the attachment, when it has one.
	Name string
	// MIMEType is the type the daemon detected in the bytes.
	MIMEType string
	// Kind is image, text or binary. Empty leaves the type to decide.
	Kind string
	// Data are the bytes of the file.
	Data []byte
	// Path is the daemon-owned file. It is never a path a caller sent.
	Path string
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
	// Attachment reads one image stored for a message of a session, and fails
	// for an image the session does not hold.
	Attachment(id, attachmentID string) (Attachment, error)
	// SetRunning marks a session as working in every list that shows it.
	SetRunning(id string, running bool) error
}

// Topic names what an update is about.
type Topic string

// The updates a manager reports. TopicState can fire several times a second
// while an agent streams; the other one marks a step.
const (
	TopicState   Topic = "session.state"
	TopicUpdated Topic = "session.updated"
)

// Moment is a point of a turn somebody who is not looking wants to know about.
type Moment string

// The moments of a turn. Every turn starts once and ends with one of the last
// three.
const (
	MomentStarted Moment = "started"
	// MomentWaiting means the agent asked a question and waits for the answer.
	MomentWaiting Moment = "waiting"
	MomentDone    Moment = "done"
	// MomentFailed means the turn ended before the agent was done, and nobody
	// asked for that.
	MomentFailed Moment = "failed"
	// MomentStopped means the turn ended early because of the user, or because
	// the daemon is shutting down.
	MomentStopped Moment = "stopped"
)

// AgentFor resolves the agent of a session. An empty id asks for the default.
type AgentFor func(id string) (acp.ProviderCapabilities, error)
