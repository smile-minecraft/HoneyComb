package daemonlink

import (
	"context"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// JSON-RPC methods of a session that owns a live agent.
const (
	MethodSessionState             = "session.state"
	MethodSessionCancel            = "session.cancel"
	MethodSessionRename            = "session.rename"
	MethodSessionDelete            = "session.delete"
	MethodSessionPermissionRespond = "session.permission.respond"
)

// Gateway event types a session run publishes. EventSessionState carries only
// the session id: it can fire several times a second while an agent streams,
// so it asks for a session.state read and never for a full snapshot.
const (
	EventSessionState   = "session.state"
	EventSessionUpdated = "session.updated"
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
	SessionID            string    `json:"sessionId"`
	Agent                string    `json:"agent"`
	AgentName            string    `json:"agentName"`
	SupportsSessionSteer bool      `json:"supportsSessionSteer,omitempty"`
	Status               RunStatus `json:"status"`
	Error                string    `json:"error,omitempty"`
	// Turn is the work group of the current turn, or of the last one.
	Turn *protocol.TurnWorkGroup `json:"turn,omitempty"`
	// Draft is the reply text streamed so far. It is empty once the reply is
	// stored in the transcript.
	Draft       string             `json:"draft,omitempty"`
	Permissions []PermissionPrompt `json:"permissions,omitempty"`
}

// RegisterProject registers a directory as a project.
func (l *Link) RegisterProject(ctx context.Context, name, root string) (Project, error) {
	var out Project
	err := l.Call(ctx, MethodProjectRegister, map[string]string{"name": name, "rootPath": root}, &out)
	return out, err
}

// RemoveProject unregisters a project from the daemon database without touching
// any files on disk.
func (l *Link) RemoveProject(ctx context.Context, projectID string) (ProjectRemoveResult, error) {
	var out ProjectRemoveResult
	err := l.Call(ctx, MethodProjectRemove, map[string]string{"projectId": projectID}, &out)
	return out, err
}

// CreateWorkWithDetails creates one HiveWork task with optional description
// (objective) and priority.
func (l *Link) CreateWorkWithDetails(ctx context.Context, in WorkCreateInput) (Work, error) {
	var out Work
	err := l.Call(ctx, MethodWorkCreate, in, &out)
	return out, err
}

// UpdateWork updates fields of an existing HiveWork item through work.update.
func (l *Link) UpdateWork(ctx context.Context, in WorkUpdateInput) (Work, error) {
	var out Work
	err := l.Call(ctx, MethodWorkUpdate, in, &out)
	return out, err
}

// CreateSession opens a session with one agent in a project.
func (l *Link) CreateSession(ctx context.Context, projectID, title, agent string) (Session, error) {
	return l.CreateSessionWithOptions(ctx, projectID, title, agent, nil)
}

// RenameSession gives a session another title.
func (l *Link) RenameSession(ctx context.Context, sessionID, title string) error {
	return l.Call(ctx, MethodSessionRename, map[string]string{"sessionId": sessionID, "title": title}, nil)
}

// DeleteSession stops the agent of a session and removes the session with its
// messages. Worktree tells what to do with the working copy the session owns:
// "", keep or discard. When the daemon will not delete the copy without an
// answer, the result carries SessionWorktreeConfirmNeeded and the session and
// its copy still exist.
func (l *Link) DeleteSession(ctx context.Context, sessionID, worktree string) (SessionDeleteResult, error) {
	params := map[string]string{"sessionId": sessionID}
	if worktree != "" {
		params["worktree"] = worktree
	}
	var out SessionDeleteResult
	err := l.Call(ctx, MethodSessionDelete, params, &out)
	return out, err
}

// SessionRun reads what the agent of one session is doing.
func (l *Link) SessionRun(ctx context.Context, sessionID string) (SessionRun, error) {
	var out SessionRun
	err := l.Call(ctx, MethodSessionState, map[string]string{"sessionId": sessionID}, &out)
	return out, err
}

// SessionWorkGroups reads the persisted turn work groups of one session, oldest
// first. A limit of 0 or less returns all persisted groups.
func (l *Link) SessionWorkGroups(ctx context.Context, sessionID string, limit int) ([]protocol.TurnWorkGroup, error) {
	params := map[string]any{"sessionId": sessionID}
	if limit > 0 {
		params["limit"] = limit
	}
	var out []protocol.TurnWorkGroup
	err := l.Call(ctx, MethodSessionWorkGroups, params, &out)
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
