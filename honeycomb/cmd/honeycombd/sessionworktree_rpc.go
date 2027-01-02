package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/sessionworktree"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// registerSessionWorktreeMethods installs the list, the merge and the cleanup of
// working copies on the trusted local socket alone: each names or changes
// folders of this computer, so a paired device never reaches them.
func (d *Daemon) registerSessionWorktreeMethods() error {
	for name, handler := range map[string]gateway.RPCHandlerFunc{
		client.MethodSessionWorktreeList:    d.handleSessionWorktreeList,
		client.MethodSessionWorktreeMerge:   d.handleSessionWorktreeMerge,
		client.MethodSessionWorktreeDiscard: d.handleSessionWorktreeDiscard,
	} {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return err
		}
	}
	return nil
}

// handleSessionWorktreeList answers session.worktree.list: the working copies of
// the sessions of a project, and the ones a deleted session left behind.
func (d *Daemon) handleSessionWorktreeList(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.SessionWorktreeListRequest
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	projectID := strings.TrimSpace(p.ProjectID)
	root, err := d.worktreeProject(projectID)
	if err != nil {
		return nil, err
	}
	list := client.SessionWorktreeList{ProjectID: projectID, Worktrees: []client.SessionWorktreeEntry{}}
	target, err := sessionworktree.FindTarget(ctx, d.worktreeGit, root)
	switch {
	case errors.Is(err, sessionworktree.ErrNoTarget):
		list.TargetReason = err.Error()
		// The copies can still be looked at and cleaned up next to the commit
		// the project folder stands on.
		support := sessionworktree.InspectProject(ctx, d.worktreeGit, root)
		commit, headErr := sessionworktree.Head(ctx, d.worktreeGit, root)
		if !support.OK || headErr != nil {
			return list, nil
		}
		target = sessionworktree.Target{Root: support.Root, Commit: commit}
	case err != nil:
		list.TargetReason = err.Error()
		return list, nil
	}
	list.Target = target.Branch
	busy := map[string]bool{}
	if d.agents != nil {
		busy = d.agents.Busy()
	}
	for _, session := range d.sessions.List(projectID) {
		if session.Worktree == nil {
			continue
		}
		entry := client.SessionWorktreeEntry{SessionID: session.ID, SessionTitle: session.Title, Busy: busy[session.ID]}
		if d.describeCopy(ctx, &entry, session.Worktree, target, busy) {
			list.Worktrees = append(list.Worktrees, entry)
		}
	}
	for _, id := range d.leftCopies() {
		stored, ok := d.leftCopy(ctx, id, target)
		if !ok {
			continue
		}
		entry := client.SessionWorktreeEntry{SessionID: id, Orphaned: true}
		if d.describeCopy(ctx, &entry, stored, target, busy) {
			list.Worktrees = append(list.Worktrees, entry)
		}
	}
	return list, ctx.Err()
}

// describeCopy fills in what a list says about one copy. It reports false for a
// copy that is gone, which is nothing to list.
func (d *Daemon) describeCopy(ctx context.Context, entry *client.SessionWorktreeEntry, stored *client.SessionWorktree, target sessionworktree.Target, busy map[string]bool) bool {
	entry.Path, entry.Branch = stored.Path, stored.Branch
	for _, sharing := range d.sessions.Sharing(entry.SessionID) {
		entry.SharedBy = append(entry.SharedBy, sharing.ID)
		entry.Busy = entry.Busy || busy[sharing.ID]
	}
	fail := func(err error) bool {
		entry.Problem, entry.Reason = true, err.Error()
		return true
	}
	if err := d.checkSessionWorktreePath(entry.SessionID, stored); err != nil {
		return fail(err)
	}
	verdict, err := d.assessCopy(ctx, entry.SessionID, stored)
	if err != nil {
		return fail(err)
	}
	if verdict.Gone {
		return false
	}
	entry.Dirty, entry.Untracked = verdict.Dirty, verdict.Untracked
	entry.Ignored, entry.Unpushed, entry.Reason = verdict.Ignored, verdict.Unpushed, verdict.Reason
	standing, err := sessionworktree.CompareCopy(ctx, d.worktreeGit, copyOf(stored), target)
	if err != nil {
		return fail(err)
	}
	entry.Branch, entry.Ahead, entry.Behind = standing.Branch, standing.Ahead, standing.Behind
	return true
}

// handleSessionWorktreeMerge answers session.worktree.merge. It changes the
// project folder only when the whole merge goes through.
func (d *Daemon) handleSessionWorktreeMerge(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.SessionWorktreeMergeRequest
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	want := strings.TrimSpace(p.Target)
	if want == "" {
		return nil, invalidParams("target is required")
	}
	root, id, stored, err := d.locateCopy(ctx, p.ProjectID, p.SessionID)
	if err != nil {
		return nil, err
	}
	if _, deleting := d.deleting.Load(id); deleting {
		return nil, refused(fmt.Errorf("session %q is being deleted", id))
	}
	if d.copyBusy(id) {
		return nil, refused(errors.New("an agent is still working in this working copy, so nothing was merged; wait for it to finish or stop it first"))
	}
	merged, err := sessionworktree.MergeCopy(ctx, d.worktreeGit, root, copyOf(stored), want)
	if err != nil {
		return nil, refused(err)
	}
	d.logger.Info("the branch of a working copy was merged", "session", id, "branch", merged.Branch, "target", merged.Target, "commits", merged.Commits)
	return client.SessionWorktreeMergeResult{
		SessionID: id, Branch: merged.Branch, Target: merged.Target, Commit: merged.Commit, Commits: merged.Commits,
	}, nil
}

// handleSessionWorktreeDiscard answers session.worktree.discard. The session
// stays and keeps naming its copy: an agent that lost the copy it was given then
// refuses to start instead of working in the project folder of the user.
func (d *Daemon) handleSessionWorktreeDiscard(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.SessionWorktreeDiscardRequest
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	_, id, stored, err := d.locateCopy(ctx, p.ProjectID, p.SessionID)
	if err != nil {
		return nil, err
	}
	if !p.Confirm {
		verdict, err := d.assessCopy(ctx, id, stored)
		if err != nil {
			return nil, internalError(err)
		}
		return client.SessionWorktreeDiscardResult{
			SessionID: id, Confirmation: client.SessionWorktreeConfirmNeeded,
			Worktree: &client.SessionWorktreeOutcome{
				Action: client.SessionWorktreeKept, Path: stored.Path, Branch: stored.Branch, Reason: verdict.Reason,
			},
		}, nil
	}
	// The same mark a delete of the session takes, so the two never remove one
	// copy together and no task starts in a copy that is going away.
	d.dispatch.mu.Lock()
	_, marked := d.deleting.LoadOrStore(id, false)
	d.dispatch.mu.Unlock()
	if marked {
		return nil, refused(fmt.Errorf("session %q is being deleted already", id))
	}
	defer d.deleting.Delete(id)
	if d.agents != nil {
		defer d.agents.ForgetSession(id)
		for _, sharing := range d.sessions.Sharing(id) {
			defer d.agents.ForgetSession(sharing.ID)
		}
		d.deleting.Store(id, true)
		if err := d.agents.CloseSession(ctx, id); err != nil {
			return nil, internalError(err)
		}
	}
	record := sessionRecord{Session: client.Session{ID: id, Worktree: stored}}
	settled, _, err := d.settleSessionWorktree(ctx, record, client.SessionWorktreeDiscard)
	if err != nil {
		return nil, err
	}
	d.logger.Info("a working copy was deleted as confirmed", "session", id, "branch", stored.Branch)
	if _, known := d.sessions.Find(id); known {
		d.publish(eventSessionWorktreeReleased, sessionWorktreeReleased{
			SessionID: id, Branch: stored.Branch, Reason: "the working copy was deleted as confirmed",
		})
	}
	return client.SessionWorktreeDiscardResult{SessionID: id, Worktree: settled.Worktree}, nil
}

// worktreeProject is the folder of a registered project.
func (d *Daemon) worktreeProject(projectID string) (string, error) {
	if projectID == "" {
		return "", invalidParams("projectId is required")
	}
	root := d.projectRoot(projectID)
	if root == "" {
		return "", notFound("project %q is not found", projectID)
	}
	return root, nil
}

// locateCopy finds the working copy a merge or a cleanup names, and refuses one
// that is not a worktree of the project in the folder this daemon gives the
// session.
func (d *Daemon) locateCopy(ctx context.Context, projectID, sessionID string) (root, id string, stored *client.SessionWorktree, err error) {
	projectID, id = strings.TrimSpace(projectID), strings.TrimSpace(sessionID)
	if id == "" {
		return "", "", nil, invalidParams("sessionId is required")
	}
	if root, err = d.worktreeProject(projectID); err != nil {
		return "", "", nil, err
	}
	if !safeSessionFolder(id) {
		return "", "", nil, invalidParams("the session id %q cannot name a folder of its own", id)
	}
	support := sessionworktree.InspectProject(ctx, d.worktreeGit, root)
	if !support.OK {
		return "", "", nil, refused(errors.New(support.Reason))
	}
	commit, err := sessionworktree.Head(ctx, d.worktreeGit, root)
	if err != nil {
		return "", "", nil, internalError(err)
	}
	target := sessionworktree.Target{Root: support.Root, Commit: commit}
	record, known := d.sessions.Find(id)
	if !known {
		left, ok := d.leftCopy(ctx, id, target)
		if !ok {
			return "", "", nil, notFound("session %q has no working copy in this project", id)
		}
		return root, id, left, nil
	}
	if record.Session.ProjectID != projectID {
		return "", "", nil, notFound("session %q is not found in this project", id)
	}
	stored = record.Session.Worktree
	if stored == nil {
		return "", "", nil, refused(errors.New("this session has no working copy of its own"))
	}
	if _, err := d.sessionCopy(id, stored); err != nil {
		return "", "", nil, refused(err)
	}
	if _, ok := sessionworktree.FindCopy(ctx, d.worktreeGit, d.sessionWorktreeFolder(id), target); !ok {
		return "", "", nil, refused(errors.New("the working copy is not a worktree of this project, so it was left alone"))
	}
	return root, id, stored, nil
}

// leftCopies names the folders of working copies no session owns any more: the
// ones a user kept when the session was deleted. The copy of a session that is
// being made right now is not one of them.
func (d *Daemon) leftCopies() []string {
	entries, err := os.ReadDir(d.sessionWorktreeRoot())
	if err != nil {
		return nil
	}
	var ids []string
	for _, entry := range entries {
		if entry.IsDir() && safeSessionFolder(entry.Name()) && !d.sessionKnown(entry.Name()) {
			ids = append(ids, entry.Name())
		}
	}
	return ids
}

// leftCopy describes the copy a deleted session left, when it is a worktree of
// the project of target.
func (d *Daemon) leftCopy(ctx context.Context, id string, target sessionworktree.Target) (*client.SessionWorktree, bool) {
	if !safeSessionFolder(id) || d.sessionKnown(id) {
		return nil, false
	}
	folder := d.sessionWorktreeFolder(id)
	if err := d.checkSessionWorktreePath(id, &client.SessionWorktree{Path: folder, Root: folder}); err != nil {
		return nil, false
	}
	found, ok := sessionworktree.FindCopy(ctx, d.worktreeGit, folder, target)
	if !ok {
		return nil, false
	}
	return &client.SessionWorktree{Path: found.Path, Root: found.Root, Branch: found.Branch, BaseCommit: found.BaseCommit}, true
}

// sessionKnown reports whether an id belongs to a session of the store or to one
// that is being made.
func (d *Daemon) sessionKnown(id string) bool {
	d.sessions.mu.Lock()
	defer d.sessions.mu.Unlock()
	if d.sessions.indexLocked(id) >= 0 {
		return true
	}
	_, reserved := d.sessions.reserved[id]
	return reserved
}

// copyBusy reports whether an agent works in the copy of a session: its own or
// the one of a session that shares the copy.
func (d *Daemon) copyBusy(id string) bool {
	if d.agents == nil {
		return false
	}
	busy := d.agents.Busy()
	if busy[id] {
		return true
	}
	for _, sharing := range d.sessions.Sharing(id) {
		if busy[sharing.ID] {
			return true
		}
	}
	return false
}
