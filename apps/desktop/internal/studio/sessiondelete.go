package studio

import (
	"context"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
)

// worktreeDeleteUI is the question session.delete asks when a working copy
// still holds work, and the outcome shown after a choice.
type worktreeDeleteUI struct {
	open *ui.Signal[bool]
	// phase is "confirm" while the three choices show, or "outcome" after the
	// delete finished.
	phase       string
	sessionID   string
	title       string
	path        string
	branch      string
	reason      string
	uncommitted bool
	untracked   bool
	unpushed    bool
	ignored     bool
	removable   bool
	loading     bool
	checkFailed bool
	busy        bool
	errText     string
	notice      string
	checkGen    uint64
	inflight    map[string]bool
}

func (m *Model) initWorktreeDelete() {
	st := &m.worktreeDelete
	if st.open == nil {
		st.open = ui.NewSignal(false)
	}
	if st.inflight == nil {
		st.inflight = map[string]bool{}
	}
}

// sessionNotFound reports whether honeycombd answered that the session is gone.
// A failure that only mentions something missing, such as a git command that
// could not be found, is not that answer.
func sessionNotFound(err error) bool {
	return daemonlink.IsNotFound(err)
}

// deleteSession removes a session, or asks what to do with the working copy it
// owns when the daemon says the copy still holds work. A second click while the
// same session is on its way changes nothing.
func (m *Model) deleteSession(id string) {
	m.initWorktreeDelete()
	if id == "" || m.worktreeDelete.inflight[id] {
		return
	}
	link := m.registryLink()
	if link == nil {
		m.status.Set(m.t(errNoDaemon.Error()))
		m.refresh()
		return
	}
	session, _ := m.sessionByID(id)
	m.worktreeDelete.inflight[id] = true
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), sessionAskBudget(session.WorktreePath != "" && !session.WorktreeShared))
		defer cancel()
		result, err := link.DeleteSession(ctx, id, "")
		var snap daemonlink.Snapshot
		loaded := false
		var gen uint64
		if (err == nil && result.Confirmation == "") || sessionNotFound(err) {
			gen = m.beginAccountsRead()
			if s, loadErr := link.Load(context.Background()); loadErr == nil {
				snap, loaded = s, true
			}
		}
		return func() {
			delete(m.worktreeDelete.inflight, id)
			switch {
			case err != nil:
				if sessionNotFound(err) {
					m.markSessionAlreadyGone(id, loaded, snap, gen)
					return
				}
				m.status.Set(m.tf("Could not delete the session: %s", reason(err)))
				m.refresh()
				return
			case result.Confirmation == daemonlink.SessionWorktreeConfirmNeeded:
				m.askAboutWorktreeDelete(id, session, result)
				return
			default:
				m.finishSessionDelete(id, session, result, loaded, snap, gen)
			}
		}
	})
}

// askAboutWorktreeDelete opens the dialog with the three choices about a copy
// that still holds work, and reads what it holds from the daemon.
func (m *Model) askAboutWorktreeDelete(id string, session sidebar.Session, result daemonlink.SessionDeleteResult) {
	st := &m.worktreeDelete
	st.open.Set(true)
	st.phase = "confirm"
	st.sessionID = id
	st.title = session.Title
	if st.title == "" {
		st.title = id
	}
	st.path, st.branch, st.reason = "", "", ""
	if result.Worktree != nil {
		st.path, st.branch, st.reason = result.Worktree.Path, result.Worktree.Branch, result.Worktree.Reason
	}
	st.uncommitted, st.untracked, st.unpushed, st.ignored, st.removable = false, false, false, false, false
	st.loading, st.checkFailed, st.busy = false, false, false
	st.errText, st.notice = "", ""
	m.checkWorktreeDelete(id)
}

// checkWorktreeDelete reads what the copy still holds so the question can say
// what deleting it would lose. A failed read leaves the discard choice closed:
// without the answer the window cannot promise what would be lost.
func (m *Model) checkWorktreeDelete(id string) {
	st := &m.worktreeDelete
	if id == "" || st.sessionID != id || st.open == nil || !st.open.Peek() || st.phase != "confirm" || st.busy {
		return
	}
	st.loading = true
	st.checkFailed = false
	st.errText = ""
	st.checkGen++
	gen := st.checkGen
	link := m.registryLink()
	if link == nil {
		st.loading = false
		st.checkFailed = true
		m.refreshLostInDialog()
		return
	}
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		report, err := link.CheckSessionWorktree(ctx, "", id)
		return func() {
			if gen != st.checkGen || !st.open.Peek() || st.sessionID != id || st.phase != "confirm" {
				return
			}
			st.loading = false
			if err != nil {
				if sessionNotFound(err) {
					st.phase = "outcome"
					st.notice = m.t("The session was already deleted. Nothing in the working copy was changed.")
					m.reloadAfterExternalDelete(id)
					return
				}
				st.checkFailed = true
				st.errText = m.tf("Could not check what the copy holds: %s", reason(err))
				m.refresh()
				return
			}
			if report.Session != nil {
				answer := report.Session
				if answer.Path != "" {
					st.path = answer.Path
				}
				if answer.Branch != "" {
					st.branch = answer.Branch
				}
				if answer.Reason != "" {
					st.reason = answer.Reason
				}
				st.uncommitted = answer.Uncommitted
				st.untracked = answer.Untracked
				st.unpushed = answer.Unpushed
				st.ignored = answer.Ignored
				st.removable = answer.Removable
			}
			m.refresh()
		}
	})
}

// refreshLostInDialog refreshes the dialog when the daemon link is gone.
func (m *Model) refreshLostInDialog() {
	m.worktreeDelete.errText = m.t(errNoDaemon.Error())
	m.refresh()
}

// attendWorktreeDelete notices a session that disappeared while its delete was
// being confirmed, for example deleted in another window.
func (m *Model) attendWorktreeDelete() {
	st := &m.worktreeDelete
	if st.open == nil || !st.open.Peek() || st.phase != "confirm" || st.loading || st.busy {
		return
	}
	session, ok := m.sessionByID(st.sessionID)
	if ok {
		if st.path != "" && session.WorktreePath != st.path {
			st.phase = "outcome"
			st.notice = m.t("The session changed outside Studio: its working copy is no longer the one this question was about. Nothing was deleted.")
			st.errText = ""
		}
		return
	}
	st.phase = "outcome"
	st.notice = m.t("The session was already deleted. Nothing in the working copy was changed.")
	st.errText = ""
}

// chooseWorktreeDelete answers the daemon with keep or discard. Rapid clicks
// send one answer only.
func (m *Model) chooseWorktreeDelete(choice string) {
	st := &m.worktreeDelete
	if st.busy || !st.open.Peek() || st.phase != "confirm" {
		return
	}
	link := m.registryLink()
	if link == nil {
		st.errText = m.t(errNoDaemon.Error())
		m.refresh()
		return
	}
	id := st.sessionID
	if id == "" {
		return
	}
	session, _ := m.sessionByID(id)
	if session.Title == "" {
		session.Title = st.title
	}
	st.busy = true
	st.errText = ""
	m.refresh()
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), sessionAskBudget(true))
		defer cancel()
		result, err := link.DeleteSession(ctx, id, choice)
		var snap daemonlink.Snapshot
		loaded := false
		var gen uint64
		if err == nil && result.Confirmation == "" {
			gen = m.beginAccountsRead()
			if s, loadErr := link.Load(context.Background()); loadErr == nil {
				snap, loaded = s, true
			}
		}
		return func() {
			st.busy = false
			if st.sessionID != id || !st.open.Peek() {
				// The dialog went away while the delete ran: still keep the
				// shell and the folders true to what the daemon did, and say
				// what came of it now that the dialog can no longer say it.
				switch {
				case err != nil:
					if sessionNotFound(err) {
						m.dropSessionWorkspace(id)
						m.reloadAfterExternalDelete(id)
						return
					}
					m.status.Set(m.tf("Could not delete the session: %s", reason(err)))
				case result.Confirmation != "":
					m.status.Set(m.t("A choice about the working copy is still required."))
				default:
					m.dropSessionWorkspace(id)
					if result.Worktree != nil || result.Notice != "" {
						m.status.Set(m.worktreeDeleteOutcome(result, session))
					}
				}
				if loaded {
					_ = m.applySnapshotAt(snap, gen)
				}
				m.refresh()
				return
			}
			switch {
			case err != nil:
				if sessionNotFound(err) {
					st.phase = "outcome"
					st.notice = m.t("The session was already deleted. Nothing in the working copy was changed.")
					m.dropSessionWorkspace(id)
					m.reloadAfterExternalDelete(id)
					return
				}
				st.errText = m.tf("Could not delete the session: %s", reason(err))
				m.refresh()
				return
			case result.Confirmation != "":
				st.errText = m.t("A choice about the working copy is still required.")
				m.refresh()
				return
			default:
				m.finishSessionDelete(id, session, result, loaded, snap, gen)
			}
		}
	})
}

// finishSessionDelete applies a deleted session and shows what happened to its
// working copy.
func (m *Model) finishSessionDelete(id string, session sidebar.Session, result daemonlink.SessionDeleteResult, loaded bool, snap daemonlink.Snapshot, gen uint64) {
	selected := m.shell.Sidebar().SelectedID() == id
	m.dropSessionWorkspace(id)
	st := &m.worktreeDelete
	asked := st.open != nil && st.open.Peek() && st.sessionID == id
	notice := ""
	if asked {
		st.phase = "outcome"
		st.busy = false
		st.errText = ""
		st.notice = m.worktreeDeleteOutcome(result, session)
		st.open.Set(true)
	} else if result.Worktree != nil || result.Notice != "" {
		// A copy that went without a question has no dialog to tell the user
		// what else was removed or kept: the status bar does.
		notice = m.worktreeDeleteOutcome(result, session)
	}
	if loaded {
		_ = m.applySnapshotAt(snap, gen)
	}
	if selected {
		m.act(m.startNewSession)
	}
	// Leaving the deleted session clears the status line, so the notice goes
	// in last. What went wrong while leaving stays beside it.
	if notice != "" {
		if failure := m.status.Peek(); selected && failure != "" {
			notice += " " + failure
		}
		m.status.Set(notice)
	}
	if !selected {
		m.refresh()
	}
}

// markSessionAlreadyGone handles a delete whose session vanished elsewhere.
func (m *Model) markSessionAlreadyGone(id string, loaded bool, snap daemonlink.Snapshot, gen uint64) {
	selected := m.shell.Sidebar().SelectedID() == id
	m.dropSessionWorkspace(id)
	st := &m.worktreeDelete
	if st.sessionID == id && st.open != nil && st.open.Peek() {
		st.phase = "outcome"
		st.busy = false
		st.loading = false
		st.errText = ""
		st.notice = m.t("The session was already deleted. Nothing in the working copy was changed.")
	}
	if loaded {
		_ = m.applySnapshotAt(snap, gen)
	}
	if selected {
		m.act(m.startNewSession)
	} else {
		m.refresh()
	}
}

// reloadAfterExternalDelete reads the snapshot again when a session vanished
// in another window while the dialog was open.
func (m *Model) reloadAfterExternalDelete(id string) {
	m.dropSessionWorkspace(id)
	link := m.registryLink()
	if link == nil {
		m.refresh()
		return
	}
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		gen := m.beginAccountsRead()
		snap, err := link.Load(ctx)
		return func() {
			selected := m.shell.Sidebar().SelectedID() == id
			if err == nil {
				_ = m.applySnapshotAt(snap, gen)
			}
			if selected {
				m.act(m.startNewSession)
			} else {
				m.refresh()
			}
		}
	})
}

// closeWorktreeDelete closes the dialog, forgetting the question.
func (m *Model) closeWorktreeDelete() {
	st := &m.worktreeDelete
	if st.busy {
		return
	}
	st.checkGen++
	st.open.Set(false)
	st.phase = ""
	st.sessionID = ""
	st.loading = false
	st.checkFailed = false
	st.errText = ""
	m.refresh()
}

// worktreeDeleteOutcome words what the daemon did with the copy.
func (m *Model) worktreeDeleteOutcome(result daemonlink.SessionDeleteResult, session sidebar.Session) string {
	title := session.Title
	if title == "" {
		title = result.ID
	}
	var text string
	if result.Worktree == nil {
		text = m.t("The session was deleted.")
	} else {
		w := result.Worktree
		switch w.Action {
		case daemonlink.SessionWorktreeKept:
			text = m.tf("The session was deleted. Its working copy stays at %s on branch %s.", w.Path, w.Branch)
		case daemonlink.SessionWorktreeRemoved:
			text = m.tf("The session and its working copy were deleted. The folder %s and branch %s are gone.", w.Path, w.Branch)
		case daemonlink.SessionWorktreeGone:
			text = m.tf("The session was deleted. Its working copy folder %s was already gone.", w.Path)
		default:
			text = m.t("The session was deleted.")
		}
		if w.Reason != "" {
			text += " " + fullSentence(w.Reason)
		}
		if w.Notice != "" {
			text += " " + fullSentence(w.Notice)
		}
	}
	if result.Notice != "" {
		text += " " + fullSentence(result.Notice)
	}
	return text
}

// worktreeDeleteDialogView draws the question about the working copy of a
// session being deleted, and the outcome after a choice.
func (m *Model) worktreeDeleteDialogView() {
	m.initWorktreeDelete()
	ui.Dialog(m.worktreeDelete.open, func(panel ui.Element) {
		panel.Label("Delete session").Style(
			s.Width(460), s.MaxWidth(s.Percent(92)), s.Padding(16), s.Gap(10), s.Radius(cornerPanel),
			s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
		)
		ui.Dynamic(func() {
			m.read()
			st := &m.worktreeDelete
			if st.phase == "outcome" {
				m.worktreeDeleteOutcomeView(st)
				return
			}
			m.worktreeDeleteConfirmView(st)
		})
	})
}

func (m *Model) worktreeDeleteConfirmView(st *worktreeDeleteUI) {
	title := st.title
	if title == "" {
		title = st.sessionID
	}
	ui.Text(func() string { return m.tf("Delete %s?", quoteTitle(title)) }).Style(
		m.uiText(14, s.FontWeight(s.Semibold), s.SingleLine(false)), s.TextColor(m.tok("textPrimary")))
	if st.path != "" {
		line := st.path
		if st.branch != "" {
			line = st.path + " on branch " + st.branch
		}
		ui.Text(func() string { return m.tf("Working copy: %s", line) }).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
	}
	if kept := m.dispatchedStay(st.sessionID); kept != "" {
		ui.Text(kept).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
	}
	if st.loading {
		ui.Text(m.tDyn("Checking what the working copy holds...")).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
	}
	holds := m.worktreeDeleteHolds(st)
	if len(holds) > 0 {
		ui.Column().Style(s.Gap(2)).Children(func() {
			ui.Text(m.tDyn("The working copy still holds:")).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
			for _, hold := range holds {
				ui.Text(hold).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
			}
		})
	}
	if st.reason != "" {
		ui.Text(st.reason).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
	}
	if st.errText != "" {
		ui.Text(st.errText).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
	}
	ui.Column().Style(s.Gap(3)).Children(func() {
		folder := st.path
		if folder == "" {
			folder = "the folder"
		}
		branch := st.branch
		if branch == "" {
			branch = "its branch"
		}
		ui.Text(func() string {
			return m.tf("Keep copy and delete session: the folder %s and %s stay on disk.", folder, branch)
		}).Style(
			m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
		if !st.checkFailed {
			lost := m.tf("Delete copy too: removes %s and %s from disk for good.", folder, branch)
			if len(holds) > 0 {
				lost += " " + m.t("Everything listed above is lost.")
			} else {
				lost += " " + m.t("Nothing from it can be recovered.")
			}
			ui.Text(lost).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
		}
	})
	locked := st.loading || st.busy
	ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Wrap(true), s.Justify(s.End), s.Align(s.Center)).Children(func() {
		m.textButtonDyn(m.tDyn("Cancel"), browserNeverActive, m.closeWorktreeDelete).Disabled(st.busy)
		if st.checkFailed {
			// The copy could not be read: nobody knows what deleting it would
			// lose, so the only ways on are keeping it or reading it again.
			m.textButtonDyn(m.tDyn("Try again"), browserNeverActive, func() {
				m.checkWorktreeDelete(st.sessionID)
			}).Disabled(locked)
		} else {
			discard := asButton(ui.Row()).Label("Delete copy too").Style(
				s.Height(36), s.Padding(0, 12), s.Radius(cornerControl), s.NoShrink(true), s.Align(s.Center),
				s.Cursor(s.CursorPointer), s.BorderWidth(1),
				s.BorderColor(m.tok("signalRed")), s.Background(s.Transparent),
			).Disabled(locked).DimDisabled(false).OnClick(func() {
				m.chooseWorktreeDelete(daemonlink.SessionWorktreeDiscard)
			})
			discard.Children(func() {
				ui.Text(m.tDyn("Delete copy too")).Style(m.uiText(14), s.NoWrap(true), func() s.Attr {
					if locked {
						return s.TextColor(m.tok("textMuted"))
					}
					return s.TextColor(m.tok("signalRed"))
				}())
			})
		}
		ui.Spacer()
		keep := m.primaryButton("Keep copy and delete session", func() {
			m.chooseWorktreeDelete(daemonlink.SessionWorktreeKeep)
		}).Label("Keep copy and delete session")
		keep.Disabled(locked).DimDisabled(false)
	})
}

func (m *Model) worktreeDeleteOutcomeView(st *worktreeDeleteUI) {
	ui.Text(m.tDyn("Session deleted")).Style(
		m.uiText(14, s.FontWeight(s.Semibold), s.SingleLine(false)), s.TextColor(m.tok("textPrimary")))
	notice := st.notice
	if notice == "" {
		notice = m.t("The session was deleted.")
	}
	ui.Text(m.tDyn(notice)).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
	ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Wrap(true), s.Justify(s.End), s.Align(s.Center)).Children(func() {
		m.primaryButton("Done", m.closeWorktreeDelete)
	})
}

// worktreeDeleteHolds lists what the copy still holds, in words the daemon's
// answer supports.
func (m *Model) worktreeDeleteHolds(st *worktreeDeleteUI) []string {
	var holds []string
	if st.uncommitted {
		holds = append(holds, m.t("Uncommitted changes in tracked files"))
	}
	if st.untracked {
		holds = append(holds, m.t("Untracked files"))
	}
	if st.unpushed {
		holds = append(holds, m.t("Commits that no remote branch holds"))
	}
	if st.ignored {
		holds = append(holds, m.t("Ignored files, such as .env"))
	}
	return holds
}

// quoteTitle wraps a session title for a sentence.
func quoteTitle(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return "this session"
	}
	return "'" + title + "'"
}
