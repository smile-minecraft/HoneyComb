package daemonlink

import (
	"context"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// JSON-RPC methods of a session that owns a live agent.
const (
	MethodSessionState             = "session.state"
	MethodSessionCancel            = "session.cancel"
	MethodSessionPermissionRespond = "session.permission.respond"
	MethodSessionChanges           = "session.changes"
	MethodSessionChangesApply      = "session.changes.apply"
	MethodSessionChangesDiscard    = "session.changes.discard"
)

// Gateway event types a session run publishes. EventSessionState carries only
// the session id: it can fire several times a second while an agent streams,
// so it asks for a session.state read and never for a full snapshot.
const (
	EventSessionState   = "session.state"
	EventSessionUpdated = "session.updated"
	EventSessionChanges = "session.changes"
)

// RunStatus is what the agent of one session is doing.
type RunStatus string

// The states of a session run.
const (
	// RunIdle is an agent waiting for the next message.
	RunIdle RunStatus = "idle"
	// RunStarting is an agent process coming up.
	RunStarting RunStatus = "starting"
	// RunRunning is an agent inside a turn.
	RunRunning RunStatus = "running"
	// RunAwaitingPermission is a turn that waits for the user's answer.
	RunAwaitingPermission RunStatus = "awaiting_permission"
	// RunFailed is a turn that ended with an error; the next message retries.
	RunFailed RunStatus = "failed"
)

// Busy reports whether the agent is inside a turn.
func (s RunStatus) Busy() bool {
	return s == RunStarting || s == RunRunning || s == RunAwaitingPermission
}

// PermissionChoice is one answer an agent offers for a permission request.
type PermissionChoice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// Rejects reports whether the choice refuses the request.
func (c PermissionChoice) Rejects() bool {
	return c.Kind == "reject_once" || c.Kind == "reject_always"
}

// PermissionPrompt is one question the agent waits on.
type PermissionPrompt struct {
	ID      string             `json:"id"`
	Title   string             `json:"title"`
	Detail  string             `json:"detail,omitempty"`
	Choices []PermissionChoice `json:"choices"`
}

// SessionRun is the answer of session.state: the live side of one session.
type SessionRun struct {
	SessionID string    `json:"sessionId"`
	Agent     string    `json:"agent"`
	AgentName string    `json:"agentName"`
	Status    RunStatus `json:"status"`
	Error     string    `json:"error,omitempty"`
	// Turn is the work group of the current turn, or of the last one.
	Turn *protocol.TurnWorkGroup `json:"turn,omitempty"`
	// Draft is the reply text streamed so far. It is empty once the reply is
	// stored in the transcript.
	Draft       string             `json:"draft,omitempty"`
	Permissions []PermissionPrompt `json:"permissions,omitempty"`
}

// SessionFileChange is one file the agent changed in its working copy.
type SessionFileChange struct {
	Path      string `json:"path"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Binary    bool   `json:"binary,omitempty"`
}

// Nested reports a submodule or a repository inside the project. Its content
// belongs to that repository, so the daemon never applies it.
func (c SessionFileChange) Nested() bool { return c.Status == "nested" }

// SessionChanges is the answer of session.changes: what the agent changed in
// its working copy and the project has not received yet.
type SessionChanges struct {
	SessionID string `json:"sessionId"`
	// Digest names exactly this set of changes. Applying or discarding sends
	// it back, so a decision can never cover content the user did not see.
	Digest    string              `json:"digest,omitempty"`
	Files     []SessionFileChange `json:"files"`
	Diff      string              `json:"diff,omitempty"`
	Truncated bool                `json:"truncated,omitempty"`
}

// Nested lists the changes that keep the rest from being applied.
func (c SessionChanges) Nested() []string {
	var paths []string
	for _, file := range c.Files {
		if file.Nested() {
			paths = append(paths, file.Path)
		}
	}
	return paths
}

// Totals sums the added and removed lines.
func (c SessionChanges) Totals() (additions, deletions int) {
	for _, file := range c.Files {
		additions += file.Additions
		deletions += file.Deletions
	}
	return additions, deletions
}

// RegisterProject registers a directory as a project.
func (l *Link) RegisterProject(ctx context.Context, name, root string) (Project, error) {
	var out Project
	err := l.Call(ctx, MethodProjectRegister, map[string]string{"name": name, "rootPath": root}, &out)
	return out, err
}

// CreateSession opens an agent session in a project.
func (l *Link) CreateSession(ctx context.Context, projectID, title string) (Session, error) {
	var out Session
	err := l.Call(ctx, MethodSessionCreate, map[string]string{"projectId": projectID, "title": title}, &out)
	return out, err
}

// SessionRun reads what the agent of one session is doing.
func (l *Link) SessionRun(ctx context.Context, sessionID string) (SessionRun, error) {
	var out SessionRun
	err := l.Call(ctx, MethodSessionState, map[string]string{"sessionId": sessionID}, &out)
	return out, err
}

// CancelSession stops the turn of one session.
func (l *Link) CancelSession(ctx context.Context, sessionID string) error {
	return l.Call(ctx, MethodSessionCancel, map[string]string{"sessionId": sessionID}, nil)
}

// RespondPermission answers one permission request with a choice the agent
// offered.
func (l *Link) RespondPermission(ctx context.Context, sessionID, permissionID, choiceID string) error {
	return l.Call(ctx, MethodSessionPermissionRespond, map[string]string{
		"sessionId": sessionID, "permissionId": permissionID, "choiceId": choiceID,
	}, nil)
}

// SessionChanges reads the changes a session holds for review.
func (l *Link) SessionChanges(ctx context.Context, sessionID string) (SessionChanges, error) {
	var out SessionChanges
	err := l.Call(ctx, MethodSessionChanges, map[string]string{"sessionId": sessionID}, &out)
	return out, err
}

// ApplySessionChanges writes the reviewed changes into the project.
func (l *Link) ApplySessionChanges(ctx context.Context, sessionID, digest string) error {
	return l.Call(ctx, MethodSessionChangesApply, map[string]string{"sessionId": sessionID, "digest": digest}, nil)
}

// DiscardSessionChanges drops the reviewed changes from the working copy.
func (l *Link) DiscardSessionChanges(ctx context.Context, sessionID, digest string) error {
	return l.Call(ctx, MethodSessionChangesDiscard, map[string]string{"sessionId": sessionID, "digest": digest}, nil)
}
