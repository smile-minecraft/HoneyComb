package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	hpty "github.com/smile-minecraft/HoneyComb/honeycomb/internal/pty"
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
	// so a link cannot make the copy a way out of the data directory. The
	// folder of the worktrees is looked at too, not only what is below it.
	current := d.cfg.DataDir
	for _, part := range []string{worktreesDirName, sessionsWorktreeDirName, sessionID} {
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

// prepareSessionInCopy prepares a session with a working copy of its own. The
// copy comes first and the session is added with it in one write, so a session
// that can be found always knows where it works. A failure takes back only what
// this call made.
func (d *Daemon) prepareSessionInCopy(ctx context.Context, in client.SessionCreate) (*openingSession, error) {
	root := d.projectRoot(strings.TrimSpace(in.ProjectID))
	if root == "" {
		return nil, notFound("project %q is not found", in.ProjectID)
	}
	session, err := d.sessions.Reserve(in)
	if err != nil {
		return nil, invalidParams("%v", err)
	}
	if !safeSessionFolder(session.ID) {
		d.sessions.Release(session.ID)
		return nil, invalidParams("the session id %q cannot name a folder of its own", session.ID)
	}
	made, err := sessionworktree.Create(ctx, d.worktreeGit, sessionworktree.Request{
		Project:   root,
		Folder:    d.sessionWorktreeFolder(session.ID),
		Title:     session.Title,
		SessionID: session.ID,
		BaseRef:   in.BaseRef,
	})
	if err != nil {
		d.sessions.Release(session.ID)
		return nil, refused(err)
	}
	// The dependency folders of the project folder are cloned into the new working
	// copy on write, so the first command an agent runs there neither downloads nor
	// compiles what the machine already has. A folder that can not be cloned
	// is named in the report instead of failing the session: the copy is complete
	// without it.
	if report, err := sessionworktree.WarmDependencies(ctx, d.worktreeGit, root, made.Path, nil); err != nil {
		d.logger.Warn("the dependencies of a new working copy were not warmed", "session", session.ID, "error", err)
	} else if len(report.Cloned) > 0 {
		d.logger.Info("a new working copy received the dependencies of the project", "session", session.ID, "folders", report.Cloned)
	}
	session.Worktree = &client.SessionWorktree{
		Path: made.Path, Root: made.Root, Branch: made.Branch, BaseCommit: made.BaseCommit, Notice: made.Notice,
	}
	return &openingSession{session: session, made: &made}, nil
}

// sessionCopy is the working copy a session works in, looked at right before an
// agent or a terminal opens there: a folder that is gone, or that a link took
// the place of, is refused. That goes for the project folder inside the copy as
// well as for the copy itself. The error names no folder, because a paired device
// reads the state of a session too.
func (d *Daemon) sessionCopy(sessionID string, stored *client.SessionWorktree) (string, error) {
	path := filepath.Clean(stored.Path)
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return "", errors.New("the working copy of this session is gone")
	}
	if err := errors.Join(d.checkSessionWorktreePath(sessionID, stored), sessionworktree.FolderInside(filepath.Clean(stored.Root), path)); err != nil {
		return "", errors.New("the working copy of this session is not the folder it was made in")
	}
	return path, nil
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
	// The folder of the copy has to sit inside the folder the copy belongs to.
	// A folder that is missing is left to Assess, which knows a copy that went
	// away from one that was pointed somewhere else.
	if err := sessionworktree.FolderInside(filepath.Clean(stored.Root), filepath.Clean(stored.Path)); err != nil && !errors.Is(err, os.ErrNotExist) {
		state.Reason = err.Error()
		state.NeedsConfirmation = true
		return state, nil
	}
	verdict, err := d.assessCopy(ctx, record.Session.ID, stored)
	if err != nil {
		return nil, err
	}
	state.Exists = !verdict.Gone
	state.Uncommitted, state.Untracked, state.Unpushed = verdict.Dirty, verdict.Untracked, verdict.Unpushed
	state.Ignored = verdict.Ignored
	state.Removable = verdict.Removable && !verdict.Gone
	state.NeedsConfirmation = !verdict.Removable
	state.Reason = verdict.Reason
	return state, nil
}

// assessCopy looks at the working copy of a session before it is deleted. A copy
// other sessions work in is not one to delete without asking: they could not go
// on without it.
func (d *Daemon) assessCopy(ctx context.Context, sessionID string, stored *client.SessionWorktree) (sessionworktree.Verdict, error) {
	verdict, err := sessionworktree.Assess(ctx, d.worktreeGit, copyOf(stored))
	if err != nil || verdict.Gone {
		return verdict, err
	}
	sharing := d.sessions.Sharing(sessionID)
	if len(sharing) == 0 {
		return verdict, nil
	}
	reason := "another conversation works in this working copy too"
	if len(sharing) > 1 {
		reason = fmt.Sprintf("%d other conversations work in this working copy too", len(sharing))
	}
	if !verdict.Removable && verdict.Reason != "" {
		reason = verdict.Reason + "; " + reason
	}
	verdict.Removable, verdict.Reason = false, reason
	return verdict, nil
}

// askingAboutACopyNotice is what a caller reads when the answer of session.delete
// is a question: nothing was deleted, and the call is repeated with the choice
// of the user.
const askingAboutACopyNotice = "the session and its working copy were kept; delete it again with worktree \"" +
	client.SessionWorktreeKeep + "\" to keep the copy or \"" + client.SessionWorktreeDiscard + "\" to delete it"

// askAboutSessionWorktree takes the read-only look that comes before a session
// is touched. A copy that still holds work needs the answer of the user first,
// and asking must cost nothing: a delete that ends in a question leaves the
// session answering, its agent working and its copy as it was.
func (d *Daemon) askAboutSessionWorktree(ctx context.Context, record sessionRecord, choice string) (client.SessionDeleteResult, bool, error) {
	stored := record.Session.Worktree
	if stored == nil || choice != "" {
		// Without a copy there is nothing to ask about, and a caller that has
		// already answered is taken at its word.
		return client.SessionDeleteResult{}, false, nil
	}
	state, err := d.sessionWorktreeState(ctx, record)
	if err != nil {
		return client.SessionDeleteResult{}, false, internalError(err)
	}
	if !state.NeedsConfirmation {
		return client.SessionDeleteResult{}, false, nil
	}
	kept := &client.SessionWorktreeOutcome{
		Action: client.SessionWorktreeKept, Path: stored.Path, Branch: stored.Branch, Reason: state.Reason,
	}
	return client.SessionDeleteResult{
		OK: false, ID: record.Session.ID, Confirmation: client.SessionWorktreeConfirmNeeded,
		Worktree: kept, Notice: askingAboutACopyNotice,
	}, true, nil
}

// settleSessionWorktree does what the caller asked with the working copy of a
// session that is going away, after the agent of the session stopped. It
// reports whether the session itself can be removed: a copy that holds work
// nobody answered about keeps both, and the session stays usable.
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
	// The look is taken again: the agent stopped a moment ago, and what it
	// wrote before it stopped counts now.
	verdict, err := d.assessCopy(ctx, id, stored)
	if err != nil {
		return client.SessionDeleteResult{}, false, internalError(err)
	}
	alreadyGone := func() (client.SessionDeleteResult, bool, error) {
		gone := place(client.SessionWorktreeGone, verdict.Reason)
		return client.SessionDeleteResult{OK: true, ID: id, Worktree: gone}, true, nil
	}
	if verdict.Gone {
		return alreadyGone()
	}
	if !verdict.Removable && choice != client.SessionWorktreeDiscard {
		kept := place(client.SessionWorktreeKept, verdict.Reason)
		return confirm(kept, askingAboutACopyNotice), false, nil
	}
	// The copy is going: the terminals that work in it are closed first and
	// waited for, because a folder a shell still stands in cannot be removed on
	// Windows.
	if err := d.closeSessionTerminals(ctx, id); err != nil {
		return client.SessionDeleteResult{}, false, internalError(err)
	}
	// So are the agents and the terminals of the other sessions that work in it.
	for _, sharing := range d.sessions.Sharing(id) {
		if d.agents != nil {
			if err := d.agents.CloseSession(ctx, sharing.ID); err != nil {
				return client.SessionDeleteResult{}, false, internalError(err)
			}
		}
		if err := d.closeSessionTerminals(ctx, sharing.ID); err != nil {
			return client.SessionDeleteResult{}, false, internalError(err)
		}
	}
	// The look is taken once more after the terminals ended: what a shell wrote
	// while it ended is work nobody was asked about, and the copy may have gone
	// away outside in the meantime, which is true for any choice the caller made.
	if verdict, err = d.assessCopy(ctx, id, stored); err != nil {
		return client.SessionDeleteResult{}, false, internalError(err)
	}
	if verdict.Gone {
		return alreadyGone()
	}
	if !verdict.Removable && choice != client.SessionWorktreeDiscard {
		kept := place(client.SessionWorktreeKept, verdict.Reason)
		return confirm(kept, askingAboutACopyNotice), false, nil
	}
	removal := sessionworktree.BranchRemoval{Name: stored.Branch, At: verdict.BranchCommit}
	reason := verdict.Reason
	if choice == client.SessionWorktreeDiscard {
		// The user was told what the copy holds and asked for it gone anyway.
		removal.Whatever = true
		reason = "the working copy was deleted as confirmed"
	}
	removed, err := sessionworktree.Remove(ctx, d.worktreeGit, copyOf(stored), removal)
	if err != nil {
		return client.SessionDeleteResult{}, false, refused(err)
	}
	outcome := place(client.SessionWorktreeRemoved, reason)
	outcome.Notice = removed.Notice
	return client.SessionDeleteResult{OK: true, ID: id, Worktree: outcome}, true, nil
}

// rememberTerminal records which session a terminal of pty.start belongs to, so
// deleting that session closes the terminal before its working copy goes away.
// Every terminal the daemon starts passes through here, which is where the exit
// callback of the PTY manager is installed as well.
func (d *Daemon) rememberTerminal(ptyID, sessionID string) {
	d.setTerminalExitHook()
	if ptyID == "" || sessionID == "" {
		return
	}
	d.ptyMu.Lock()
	defer d.ptyMu.Unlock()
	if d.ptySessions == nil {
		d.ptySessions = map[string]string{}
	}
	d.ptySessions[ptyID] = sessionID
}

// watchTerminalExits is what the boot of the daemon asks of this file, once and
// before a listener serves a call: the exit callback of the terminals, and the
// methods that list, merge and clean up the working copies.
func (d *Daemon) watchTerminalExits() {
	d.setTerminalExitHook()
	if err := d.registerSessionWorktreeMethods(); err != nil {
		d.logger.Error("the working copy methods were not installed", "error", err)
	}
}

// setTerminalExitHook installs the exit callback of the PTY manager, so a shell
// that ends on its own - the operator typed exit, the command finished, the
// process died - leaves both registries of the daemon instead of staying in
// them until something else closes a terminal that is already gone. That is the
// difference between a session delete that finds its terminals and one that has
// to close them again.
//
// The manager guards the callback with its own lock, so installing it again on
// the next pty.start sets the same callback and races with nothing.
func (d *Daemon) setTerminalExitHook() {
	if d.pty == nil {
		return
	}
	d.pty.SetOnExit(func(ended *hpty.Session) {
		if ended == nil {
			return
		}
		id := ended.ID()
		d.forgetTerminal(id)
		d.forgetRemoteTerminal(id)
	})
}

// terminalOwner names the session a terminal belongs to, empty when the
// terminal belongs to no session or has ended.
func (d *Daemon) terminalOwner(ptyID string) string {
	d.ptyMu.Lock()
	defer d.ptyMu.Unlock()
	return d.ptySessions[ptyID]
}

// sessionHasTerminals reports whether a terminal of this computer was started in
// the working copy of a session. A copy a shell sits in is never taken back while
// it is open, and a folder a process stands in can not be removed on Windows.
func (d *Daemon) sessionHasTerminals(sessionID string) bool {
	d.ptyMu.Lock()
	defer d.ptyMu.Unlock()
	for _, owner := range d.ptySessions {
		if owner == sessionID {
			return true
		}
	}
	return false
}

// forgetTerminal drops the record of a terminal that ended.
func (d *Daemon) forgetTerminal(ptyID string) {
	d.ptyMu.Lock()
	defer d.ptyMu.Unlock()
	delete(d.ptySessions, ptyID)
}

// closeSessionTerminals closes every terminal of a session and waits until the
// shells of those terminals have ended. A folder a process still stands in
// cannot be removed on Windows, so a copy that is going away needs its
// terminals closed first.
func (d *Daemon) closeSessionTerminals(ctx context.Context, sessionID string) error {
	if d.pty == nil {
		return nil
	}
	d.ptyMu.Lock()
	owned := make([]*hpty.Session, 0, 2)
	ids := make([]string, 0, 2)
	for id, owner := range d.ptySessions {
		if owner != sessionID {
			continue
		}
		ids = append(ids, id)
		if live, ok := d.pty.Session(id); ok {
			owned = append(owned, live)
		}
	}
	d.ptyMu.Unlock()
	for _, id := range ids {
		// A terminal that already ended has nothing left to close.
		_ = d.pty.Close(id)
		d.forgetTerminal(id)
	}
	for _, live := range owned {
		done := make(chan struct{})
		go func(session *hpty.Session) {
			defer close(done)
			_, _ = session.Wait()
		}(live)
		select {
		case <-done:
		case <-ctx.Done():
			return fmt.Errorf("wait for the terminal of session %s to end: %w", sessionID, ctx.Err())
		}
	}
	return nil
}

// sessionTerminalDir is the folder a terminal of a session opens in: the working
// copy the session owns or shares, or the project folder of a session without one.
func (d *Daemon) sessionTerminalDir(sessionID string) (string, error) {
	record, ok := d.sessions.Find(sessionID)
	if !ok {
		return "", notFound("session %q is not found", sessionID)
	}
	if owner, stored := record.workingCopy(); stored != nil {
		dir, err := d.sessionCopy(owner, stored)
		if err != nil {
			return "", refused(err)
		}
		return dir, nil
	}
	root := d.projectRoot(record.Session.ProjectID)
	if root == "" {
		return "", refused(fmt.Errorf("the project of session %q is not registered", sessionID))
	}
	return root, nil
}
