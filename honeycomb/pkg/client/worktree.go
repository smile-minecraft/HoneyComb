package client

import (
	"context"
	"fmt"
	"strings"
)

// The working copies of a project, from the list to the merge and the cleanup.
// All three are served on the trusted local socket alone: they name and change
// folders of this computer.
const (
	// MethodSessionWorktreeList lists the working copies of a project.
	MethodSessionWorktreeList = "session.worktree.list"
	// MethodSessionWorktreeMerge merges the branch of a working copy into the
	// branch the project folder is on.
	MethodSessionWorktreeMerge = "session.worktree.merge"
	// MethodSessionWorktreeDiscard deletes a working copy and its branch once the
	// user confirmed it.
	MethodSessionWorktreeDiscard = "session.worktree.discard"
)

// SessionWorktreeListRequest is the payload of session.worktree.list.
type SessionWorktreeListRequest struct {
	ProjectID string `json:"projectId"`
}

// SessionWorktreeList answers session.worktree.list.
type SessionWorktreeList struct {
	ProjectID string `json:"projectId"`
	// Target is the branch the project folder is on, which the working copies
	// merge into. Empty when there is none; TargetReason then says why.
	Target       string                 `json:"target,omitempty"`
	TargetReason string                 `json:"targetReason,omitempty"`
	Worktrees    []SessionWorktreeEntry `json:"worktrees"`
}

// SessionWorktreeEntry is one working copy of a project.
type SessionWorktreeEntry struct {
	// SessionID names the working copy. SessionTitle is empty and Orphaned set
	// when the session was deleted and its copy kept.
	SessionID    string `json:"sessionId"`
	SessionTitle string `json:"sessionTitle,omitempty"`
	Orphaned     bool   `json:"orphaned,omitempty"`
	// SharedBy are the other sessions that work in the copy.
	SharedBy []string `json:"sharedBy,omitempty"`
	Path     string   `json:"path"`
	// Branch is the branch the copy is on now, empty when it is on none.
	Branch string `json:"branch,omitempty"`
	// Dirty reports changed or staged files and Untracked files git does not
	// follow; either one has to be committed before the copy can be merged.
	Dirty     bool `json:"dirty,omitempty"`
	Untracked bool `json:"untracked,omitempty"`
	Ignored   bool `json:"ignored,omitempty"`
	Unpushed  bool `json:"unpushed,omitempty"`
	// Ahead counts the commits the target does not hold, and Behind the commits
	// of the target the copy does not hold.
	Ahead  int `json:"ahead"`
	Behind int `json:"behind"`
	// Busy reports that an agent is working in the copy right now.
	Busy bool `json:"busy,omitempty"`
	// Reason is one sentence about what deleting the copy would lose, or why it
	// could not be read.
	Reason string `json:"reason,omitempty"`
	// Problem reports a copy that could not be read, so it is neither merged nor
	// deleted from here.
	Problem bool `json:"problem,omitempty"`
}

// SessionWorktreeMergeRequest is the payload of session.worktree.merge.
type SessionWorktreeMergeRequest struct {
	ProjectID string `json:"projectId"`
	SessionID string `json:"sessionId"`
	// Target is the branch the user agreed to merge into. The merge is refused
	// when the project folder is on another one by now.
	Target string `json:"target"`
}

// SessionWorktreeMergeResult answers session.worktree.merge. A merge that could
// not be made is an error, and then nothing changed.
type SessionWorktreeMergeResult struct {
	SessionID string `json:"sessionId"`
	Branch    string `json:"branch"`
	Target    string `json:"target"`
	// Commit is what Target points at now.
	Commit string `json:"commit"`
	// Commits is how many commits Target gained, zero when it held all of them.
	Commits int `json:"commits"`
}

// SessionWorktreeDiscardRequest is the payload of session.worktree.discard.
type SessionWorktreeDiscardRequest struct {
	ProjectID string `json:"projectId"`
	SessionID string `json:"sessionId"`
	// Confirm says the user was told what goes away. Without it nothing is
	// deleted and the answer asks for it.
	Confirm bool `json:"confirm,omitempty"`
}

// SessionWorktreeDiscardResult answers session.worktree.discard.
type SessionWorktreeDiscardResult struct {
	SessionID string `json:"sessionId"`
	// Confirmation is SessionWorktreeConfirmNeeded when nothing was deleted
	// because Confirm was not set.
	Confirmation string                  `json:"confirmation,omitempty"`
	Worktree     *SessionWorktreeOutcome `json:"worktree,omitempty"`
}

// SessionWorktrees lists the working copies of a project.
func (b *rpcBase) SessionWorktrees(ctx context.Context, projectID string) (SessionWorktreeList, error) {
	if strings.TrimSpace(projectID) == "" {
		return SessionWorktreeList{}, fmt.Errorf("%w: projectId is required", ErrInvalidConfig)
	}
	var out SessionWorktreeList
	err := b.callInto(ctx, MethodSessionWorktreeList, SessionWorktreeListRequest{ProjectID: projectID}, &out)
	return out, err
}

// MergeSessionWorktree merges the branch of a working copy into the branch the
// project folder is on.
func (b *rpcBase) MergeSessionWorktree(ctx context.Context, request SessionWorktreeMergeRequest) (SessionWorktreeMergeResult, error) {
	if strings.TrimSpace(request.ProjectID) == "" || strings.TrimSpace(request.SessionID) == "" || strings.TrimSpace(request.Target) == "" {
		return SessionWorktreeMergeResult{}, fmt.Errorf("%w: projectId, sessionId and target are required", ErrInvalidConfig)
	}
	var out SessionWorktreeMergeResult
	err := b.callInto(ctx, MethodSessionWorktreeMerge, request, &out)
	return out, err
}

// DiscardSessionWorktree deletes a working copy and its branch, or asks for the
// confirmation of the user when request carries none.
func (b *rpcBase) DiscardSessionWorktree(ctx context.Context, request SessionWorktreeDiscardRequest) (SessionWorktreeDiscardResult, error) {
	if strings.TrimSpace(request.ProjectID) == "" || strings.TrimSpace(request.SessionID) == "" {
		return SessionWorktreeDiscardResult{}, fmt.Errorf("%w: projectId and sessionId are required", ErrInvalidConfig)
	}
	var out SessionWorktreeDiscardResult
	err := b.callInto(ctx, MethodSessionWorktreeDiscard, request, &out)
	return out, err
}
