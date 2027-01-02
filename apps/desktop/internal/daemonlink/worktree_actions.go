package daemonlink

import "context"

// The methods that list, merge and clean up the working copies of a project.
const (
	MethodSessionWorktreeList    = "session.worktree.list"
	MethodSessionWorktreeMerge   = "session.worktree.merge"
	MethodSessionWorktreeDiscard = "session.worktree.discard"
)

// SessionWorktreeList is the answer of session.worktree.list. Target is the
// branch the working copies merge into, empty with a TargetReason when the
// project folder is on none.
type SessionWorktreeList struct {
	ProjectID    string                 `json:"projectId"`
	Target       string                 `json:"target,omitempty"`
	TargetReason string                 `json:"targetReason,omitempty"`
	Worktrees    []SessionWorktreeEntry `json:"worktrees"`
}

// SessionWorktreeEntry is one working copy of a project. An orphaned one is what
// a deleted session left.
type SessionWorktreeEntry struct {
	SessionID    string   `json:"sessionId"`
	SessionTitle string   `json:"sessionTitle,omitempty"`
	Orphaned     bool     `json:"orphaned,omitempty"`
	SharedBy     []string `json:"sharedBy,omitempty"`
	Path         string   `json:"path"`
	Branch       string   `json:"branch,omitempty"`
	Dirty        bool     `json:"dirty,omitempty"`
	Untracked    bool     `json:"untracked,omitempty"`
	Ignored      bool     `json:"ignored,omitempty"`
	Unpushed     bool     `json:"unpushed,omitempty"`
	Ahead        int      `json:"ahead"`
	Behind       int      `json:"behind"`
	Busy         bool     `json:"busy,omitempty"`
	Reason       string   `json:"reason,omitempty"`
	Problem      bool     `json:"problem,omitempty"`
}

// SessionWorktreeMerge is the answer of session.worktree.merge.
type SessionWorktreeMerge struct {
	SessionID string `json:"sessionId"`
	Branch    string `json:"branch"`
	Target    string `json:"target"`
	Commit    string `json:"commit"`
	Commits   int    `json:"commits"`
}

// SessionWorktreeDiscarded is the answer of session.worktree.discard.
type SessionWorktreeDiscarded struct {
	SessionID    string                  `json:"sessionId"`
	Confirmation string                  `json:"confirmation,omitempty"`
	Worktree     *SessionWorktreeOutcome `json:"worktree,omitempty"`
}

// SessionWorktrees lists the working copies of a project.
func (l *Link) SessionWorktrees(ctx context.Context, projectID string) (SessionWorktreeList, error) {
	var out SessionWorktreeList
	err := l.Call(ctx, MethodSessionWorktreeList, map[string]string{"projectId": projectID}, &out)
	return out, err
}

// MergeSessionWorktree merges the branch of a working copy into target, the
// branch the user agreed to.
func (l *Link) MergeSessionWorktree(ctx context.Context, projectID, sessionID, target string) (SessionWorktreeMerge, error) {
	var out SessionWorktreeMerge
	err := l.Call(ctx, MethodSessionWorktreeMerge, map[string]string{"projectId": projectID, "sessionId": sessionID, "target": target}, &out)
	return out, err
}

// DiscardSessionWorktree deletes a working copy and its branch after the user
// confirmed it.
func (l *Link) DiscardSessionWorktree(ctx context.Context, projectID, sessionID string) (SessionWorktreeDiscarded, error) {
	var out SessionWorktreeDiscarded
	err := l.Call(ctx, MethodSessionWorktreeDiscard, map[string]any{"projectId": projectID, "sessionId": sessionID, "confirm": true}, &out)
	return out, err
}
