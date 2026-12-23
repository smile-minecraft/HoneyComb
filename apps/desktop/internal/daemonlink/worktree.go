package daemonlink

import (
	"context"
)

// MethodSessionWorktreeCheck asks whether a project can give a new session its
// own working copy, and what deleting a session would do to the copy it owns.
const MethodSessionWorktreeCheck = "session.worktree.check"

// The answers session.delete takes for the working copy of a session.
const (
	SessionWorktreeKeep    = "keep"
	SessionWorktreeDiscard = "discard"
)

// The confirmation and worktree outcomes of session.delete.
const (
	SessionWorktreeConfirmNeeded = "worktree"
	SessionWorktreeKept          = "kept"
	SessionWorktreeRemoved       = "removed"
	SessionWorktreeGone          = "gone"
)

// SessionWorktree is the working copy a session owns, as session.create,
// session.list and session.delete report it.
type SessionWorktree struct {
	Path   string `json:"path"`
	Branch string `json:"branch"`
	Base   string `json:"base,omitempty"`
}

// SessionWorktreeCheckProject is the answer session.worktree.check gives about
// a project.
type SessionWorktreeCheckProject struct {
	CanCreate bool   `json:"canCreate"`
	Reason    string `json:"reason,omitempty"`
}

// SessionWorktreeCheckSession is the answer session.worktree.check gives about
// the working copy of a session.
type SessionWorktreeCheckSession struct {
	Exists            bool   `json:"exists"`
	Path              string `json:"path,omitempty"`
	Branch            string `json:"branch,omitempty"`
	Uncommitted       bool   `json:"uncommitted,omitempty"`
	Untracked         bool   `json:"untracked,omitempty"`
	Unpushed          bool   `json:"unpushed,omitempty"`
	Ignored           bool   `json:"ignored,omitempty"`
	Removable         bool   `json:"removable,omitempty"`
	NeedsConfirmation bool   `json:"needsConfirmation,omitempty"`
	Reason            string `json:"reason,omitempty"`
}

// SessionWorktreeCheck is the answer of session.worktree.check. One call may
// ask about a project and a session, so both answers can be present.
type SessionWorktreeCheck struct {
	Project *SessionWorktreeCheckProject `json:"project,omitempty"`
	Session *SessionWorktreeCheckSession `json:"session,omitempty"`
}

// SessionWorktreeOutcome tells what session.delete did with a working copy.
type SessionWorktreeOutcome struct {
	Action string `json:"action,omitempty"`
	Path   string `json:"path,omitempty"`
	Branch string `json:"branch,omitempty"`
	Reason string `json:"reason,omitempty"`
	Notice string `json:"notice,omitempty"`
}

// SessionDeleteResult is the answer of session.delete.
type SessionDeleteResult struct {
	ID           string                  `json:"id,omitempty"`
	Deleted      bool                    `json:"deleted,omitempty"`
	Confirmation string                  `json:"confirmation,omitempty"`
	Worktree     *SessionWorktreeOutcome `json:"worktree,omitempty"`
	Notice       string                  `json:"notice,omitempty"`
}

// CheckSessionWorktree asks whether a project can give a new session a working
// copy, and what deleting a session would do to the copy it owns. An empty
// argument skips that part of the question.
func (l *Link) CheckSessionWorktree(ctx context.Context, projectID, sessionID string) (SessionWorktreeCheck, error) {
	params := map[string]string{}
	if projectID != "" {
		params["projectId"] = projectID
	}
	if sessionID != "" {
		params["sessionId"] = sessionID
	}
	var out SessionWorktreeCheck
	err := l.Call(ctx, MethodSessionWorktreeCheck, params, &out)
	return out, err
}

// CreateSessionWithWorktree creates a session and asks for its own working
// copy. It mirrors CreateSessionWithOptions and adds the worktree flag.
func (l *Link) CreateSessionWithWorktree(ctx context.Context, projectID, title, agent string, options map[string]string, worktree bool) (Session, error) {
	params := map[string]any{
		"projectId": projectID,
		"title":     title,
	}
	if agent != "" {
		params["agent"] = agent
	}
	if len(options) > 0 {
		params["options"] = options
	}
	if worktree {
		params["worktree"] = true
	}
	var session Session
	err := l.Call(ctx, MethodSessionCreate, params, &session)
	return session, err
}
