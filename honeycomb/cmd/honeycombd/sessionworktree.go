package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/sessionworktree"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// The working copy of a session is a git worktree of its project inside the
// data directory:
//
//	<DataDir>/worktrees/sessions/<sessionID>
//
// The folder "sessions" keeps it apart from the worktrees of work items, which
// are named after their project and their work id.
const (
	// sessionsWorktreeDirName is the folder of the working copies of sessions.
	sessionsWorktreeDirName = "sessions"
	// noHooksDirName is the folder every git call points core.hooksPath at. It
	// does not exist, so no hook of a project runs while honeycombd makes or
	// deletes a working copy.
	noHooksDirName = "no-hooks"
)

// sessionWorktreeRoot is the folder that holds one working copy per session.
func (d *Daemon) sessionWorktreeRoot() string {
	return filepath.Join(d.WorktreeRoot(), sessionsWorktreeDirName)
}

// sessionWorktreeFolder is the folder the working copy of a session lives in.
// It is what the path of a stored copy is checked against, so a deleted session
// never takes a folder of somebody else with it.
func (d *Daemon) sessionWorktreeFolder(sessionID string) string {
	return filepath.Join(d.sessionWorktreeRoot(), sessionID)
}

// safeSessionFolder reports whether a session id can name a folder of its own:
// letters, digits, "-", "_" and ".", nothing that walks up or sideways.
func safeSessionFolder(id string) bool {
	if id == "" || id == "." || id == ".." || strings.HasPrefix(id, ".") {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return true
}

// checkSessionWorktreePath refuses a stored working copy whose folder is not the
// one this daemon gives a session, and one that leads out of it through a link.
// The check runs before anything is deleted: a copy this daemon cannot account
// for is never touched.
func (d *Daemon) checkSessionWorktreePath(sessionID string, stored *client.SessionWorktree) error {
	if !safeSessionFolder(sessionID) {
		return fmt.Errorf("the session id %q cannot name a folder of its own", sessionID)
	}
	want := d.sessionWorktreeFolder(sessionID)
	if !sessionworktree.SamePath(filepath.Clean(stored.Root), want) {
		return fmt.Errorf("the working copy of %s is recorded as %s, which is not the folder this daemon gives a session", sessionID, stored.Root)
	}
	// Every folder from the data directory down to the copy has to be a folder,
	// so a link cannot make the copy a way out of the data directory.
	current := d.WorktreeRoot()
	for _, part := range []string{sessionsWorktreeDirName, sessionID} {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("look at %s: %w", current, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s is a link, not a folder of its own", current)
		}
		if !info.IsDir() {
			return fmt.Errorf("%s is not a folder", current)
		}
	}
	return nil
}

// copyOf is the working copy of the git package, read off the stored session.
func copyOf(stored *client.SessionWorktree) sessionworktree.Copy {
	return sessionworktree.Copy{
		Path: stored.Path, Root: stored.Root, Branch: stored.Branch, BaseCommit: stored.BaseCommit,
	}
}

// addSessionWorktree gives a session its own working copy and stores it on the
// session. Everything the copy needs - the session, the folder, the branch - was
// made for this call, so a failure takes back only what this call made.
func (d *Daemon) addSessionWorktree(ctx context.Context, session client.Session, baseRef string) (client.Session, error) {
	if strings.TrimSpace(session.ProjectID) == "" {
		return client.Session{}, invalidParams("a working copy needs the project the session works on")
	}
	root := d.projectRoot(session.ProjectID)
	if root == "" {
		return client.Session{}, notFound("project %q is not found", session.ProjectID)
	}
	if !safeSessionFolder(session.ID) {
		return client.Session{}, invalidParams("the session id %q cannot name a folder of its own", session.ID)
	}
	made, err := sessionworktree.Create(ctx, d.worktreeGit, sessionworktree.Request{
		Project:   root,
		Folder:    d.sessionWorktreeFolder(session.ID),
		Title:     session.Title,
		SessionID: session.ID,
		BaseRef:   baseRef,
	})
	if err != nil {
		return client.Session{}, refused(err)
	}
	stored := &client.SessionWorktree{
		Path: made.Path, Root: made.Root, Branch: made.Branch, BaseCommit: made.BaseCommit, Notice: made.Notice,
	}
	err = d.sessions.update(session.ID, func(record *sessionRecord) {
		record.Session.Worktree = stored
		record.Session.UpdatedAt = d.now().UTC()
	})
	if err != nil {
		// A copy without the session that owns it is a folder nobody can find
		// again, so it goes with the failure.
		if taken := sessionworktree.Remove(context.WithoutCancel(ctx), d.worktreeGit, made); taken != nil {
			return client.Session{}, internalError(errors.Join(err, taken))
		}
		return client.Session{}, internalError(err)
	}
	updated, ok := d.sessions.Find(session.ID)
	if !ok {
		return client.Session{}, internalError(fmt.Errorf("session %q vanished while its working copy was made", session.ID))
	}
	return updated.Session, nil
}

// handleSessionWorktreeCheck answers session.worktree.check: whether a project
// can give a new session a working copy, and what deleting a session would do to
// the copy it owns.
func (d *Daemon) handleSessionWorktreeCheck(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.SessionWorktreeCheck
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	projectID, sessionID := strings.TrimSpace(p.ProjectID), strings.TrimSpace(p.SessionID)
	if projectID == "" && sessionID == "" {
		return nil, invalidParams("projectId or sessionId is required")
	}
	var report client.SessionWorktreeReport
	if projectID != "" {
		root := d.projectRoot(projectID)
		if root == "" {
			return nil, notFound("project %q is not found", projectID)
		}
		support := sessionworktree.InspectProject(ctx, d.worktreeGit, root)
		report.Project = &client.SessionWorktreeCheckProject{
			CanCreate: support.OK, Reason: support.Reason, Root: support.Root, Relative: support.Relative,
		}
	}
	if sessionID != "" {
		record, ok := d.sessions.Find(sessionID)
		if !ok {
			return nil, notFound("session %q is not found", sessionID)
		}
		state, err := d.sessionWorktreeState(ctx, record)
		if err != nil {
			return nil, internalError(err)
		}
		report.Session = state
	}
	return report, nil
}

// sessionWorktreeState reports what deleting a session would do to its copy,
// before the caller deletes anything.
func (d *Daemon) sessionWorktreeState(ctx context.Context, record sessionRecord) (*client.SessionWorktreeCheckSession, error) {
	state := &client.SessionWorktreeCheckSession{SessionID: record.Session.ID}
	stored := record.Session.Worktree
	if stored == nil {
		state.Reason = "this session has no working copy of its own"
		state.Removable = true
		return state, nil
	}
	state.Path, state.Root, state.Branch, state.BaseCommit = stored.Path, stored.Root, stored.Branch, stored.BaseCommit
	if err := d.checkSessionWorktreePath(record.Session.ID, stored); err != nil {
		state.Reason = err.Error()
		state.NeedsConfirmation = true
		return state, nil
	}
	verdict, err := sessionworktree.Assess(ctx, d.worktreeGit, copyOf(stored))
	if err != nil {
		return nil, err
	}
	state.Exists = !verdict.Gone
	state.Uncommitted, state.Untracked, state.Unpushed = verdict.Dirty, verdict.Untracked, verdict.Unpushed
	state.Removable = verdict.Removable && !verdict.Gone
	state.NeedsConfirmation = !verdict.Removable
	state.Reason = verdict.Reason
	return state, nil
}

// settleSessionWorktree does what the caller asked with the working copy of a
// session that is going away. It reports whether the session itself can be
// removed: a copy that still holds work keeps both until the caller confirms
// what should happen to the copy.
func (d *Daemon) settleSessionWorktree(ctx context.Context, record sessionRecord, choice string) (client.SessionDeleteResult, bool, error) {
	id := record.Session.ID
	stored := record.Session.Worktree
	if stored == nil {
		return client.SessionDeleteResult{OK: true, ID: id}, true, nil
	}
	place := func(action, reason string) *client.SessionWorktreeOutcome {
		return &client.SessionWorktreeOutcome{Action: action, Path: stored.Path, Branch: stored.Branch, Reason: reason}
	}
	if choice == client.SessionWorktreeKeep {
		kept := place(client.SessionWorktreeKept, "the working copy was kept as asked")
		return client.SessionDeleteResult{OK: true, ID: id, Worktree: kept}, true, nil
	}
	confirm := func(outcome *client.SessionWorktreeOutcome, notice string) client.SessionDeleteResult {
		return client.SessionDeleteResult{
			OK: false, ID: id, Confirmation: client.SessionWorktreeConfirmNeeded, Worktree: outcome, Notice: notice,
		}
	}
	if err := d.checkSessionWorktreePath(id, stored); err != nil {
		// A folder this daemon cannot account for is never deleted, whatever the
		// caller says.
		if choice == client.SessionWorktreeDiscard {
			return client.SessionDeleteResult{}, false, refused(err)
		}
		kept := place(client.SessionWorktreeKept, err.Error())
		return confirm(kept, "the working copy is not the folder this daemon gives the session, so the session was kept; "+
			"delete it again with worktree \""+client.SessionWorktreeKeep+"\" to keep the copy"), false, nil
	}
	verdict, err := sessionworktree.Assess(ctx, d.worktreeGit, copyOf(stored))
	if err != nil {
		return client.SessionDeleteResult{}, false, internalError(err)
	}
	if verdict.Gone {
		gone := place(client.SessionWorktreeGone, verdict.Reason)
		return client.SessionDeleteResult{OK: true, ID: id, Worktree: gone}, true, nil
	}
	if verdict.Removable {
		removed := place(client.SessionWorktreeRemoved, verdict.Reason)
		if err := sessionworktree.Remove(ctx, d.worktreeGit, copyOf(stored)); err != nil {
			return client.SessionDeleteResult{}, false, refused(err)
		}
		return client.SessionDeleteResult{OK: true, ID: id, Worktree: removed}, true, nil
	}
	if choice != client.SessionWorktreeDiscard {
		kept := place(client.SessionWorktreeKept, verdict.Reason)
		return confirm(kept, "the session and its working copy were kept; delete it again with worktree \""+
			client.SessionWorktreeKeep+"\" to keep the copy or \""+client.SessionWorktreeDiscard+"\" to delete it"), false, nil
	}
	if err := sessionworktree.Remove(ctx, d.worktreeGit, copyOf(stored)); err != nil {
		return client.SessionDeleteResult{}, false, refused(err)
	}
	removed := place(client.SessionWorktreeRemoved, "the working copy was deleted as confirmed")
	return client.SessionDeleteResult{OK: true, ID: id, Worktree: removed}, true, nil
}

// sessionTerminalDir is the folder a terminal of a session opens in: the working
// copy the session owns, or the project folder of a session without one.
func (d *Daemon) sessionTerminalDir(sessionID string) (string, error) {
	record, ok := d.sessions.Find(sessionID)
	if !ok {
		return "", notFound("session %q is not found", sessionID)
	}
	if stored := record.Session.Worktree; stored != nil {
		if info, err := os.Stat(stored.Path); err != nil || !info.IsDir() {
			return "", refused(fmt.Errorf("the working copy of session %q is gone: %s", sessionID, stored.Path))
		}
		return stored.Path, nil
	}
	root := d.projectRoot(record.Session.ProjectID)
	if root == "" {
		return "", refused(fmt.Errorf("the project of session %q is not registered", sessionID))
	}
	return root, nil
}
