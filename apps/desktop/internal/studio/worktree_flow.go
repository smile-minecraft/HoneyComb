package studio

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/workspace"
)

// worktreeUI is the Own working copy switch of a new conversation and the
// session.worktree.check answer behind it.
type worktreeUI struct {
	// own is whether the first message asks for a working copy. It starts off
	// and is turned on once the daemon says the open project can keep one.
	own bool
	// userOverridden is whether the person switched the switch of the open
	// project themselves: a choice made by hand is never turned back on for
	// them. It goes back to false when another project opens.
	userOverridden bool
	// gen tells which check answer is the current one; answers of an older
	// request or another project are dropped.
	gen uint64
	// checking is whether a check is on its way.
	checking bool
	// checkReady is whether an answer for checkProject arrived.
	checkReady   bool
	checkProject string
	canCreate    bool
	reason       string
	// creating holds the new conversations whose working copy is being made,
	// which takes as long as writing every file of the project.
	creating map[newConversation]bool
	// opened is the number of the new conversation the window shows, so the
	// empty ones of a project are told apart, and numbered is the last number
	// given out.
	opened, numbered uint64
	// parked are the first messages of conversations that could not be made
	// after the person went on to something else. Each waits for New session.
	parked []parkedMessage
	// panel lists the working copies of the open project.
	panel worktreePanel
}

// worktreePanel is the dialog that lists the working copies of a project, merges
// them into the branch of the project folder and cleans them up.
type worktreePanel struct {
	open    *ui.Signal[bool]
	project string
	// gen tells which answer is the current one.
	gen     uint64
	loading bool
	list    daemonlink.SessionWorktreeList
	errText string
	// notice says what the last merge or cleanup did.
	notice string
	// asking is the copy a merge or a cleanup waits for a yes about, and
	// merging which of the two it is.
	asking  *daemonlink.SessionWorktreeEntry
	merging bool
	busy    bool
	// shown is the copy whose changed files are listed, and changes those files.
	shown      string
	changes    []deck.FileEntry
	changesErr string
	reading    bool
}

// parkedMessage is what a conversation that could not be made was to begin
// with. Its images wait in the composer of that conversation.
type parkedMessage struct {
	conversation newConversation
	text         string
}

// newConversation is one conversation that has no session yet.
type newConversation struct {
	project string
	opened  uint64
}

// composer names the composer of a conversation that has no session yet.
func (c newConversation) composer() string {
	return fmt.Sprintf("new:%s:%d", c.project, c.opened)
}

// numberNewConversation answers a new conversation of a project nothing was
// written in before.
func (m *Model) numberNewConversation(project string) newConversation {
	m.worktree.numbered++
	return newConversation{project: project, opened: m.worktree.numbered}
}

// parkMessage keeps the message of a conversation that could not be made, with
// its images, out of the composers of the other conversations.
func (m *Model) parkMessage(from newConversation, text string, images [][]byte) {
	parked := parkedMessage{conversation: m.numberNewConversation(from.project), text: text}
	m.moveComposerImages(from.composer(), parked.conversation.composer())
	m.restoreImagesTo(parked.conversation.composer(), images)
	m.worktree.parked = append(m.worktree.parked, parked)
}

// turnToNewConversation decides which new conversation New session opens: the
// one whose message is parked when the composer is empty, another one when the
// one the window was on is still being made, and the same one otherwise.
// onNew is whether the window was on a new conversation before.
func (m *Model) turnToNewConversation(onNew bool) {
	here := m.newConversationHere()
	if strings.TrimSpace(m.composerDraft.Peek()) == "" && len(m.composerImagesOf(here.composer())) == 0 {
		for i, parked := range m.worktree.parked {
			if parked.conversation.project == here.project {
				m.worktree.parked = slices.Delete(m.worktree.parked, i, i+1)
				m.worktree.opened = parked.conversation.opened
				m.restoreDraft(parked.text)
				return
			}
		}
	}
	if m.worktree.creating[here] {
		next := m.numberNewConversation(here.project)
		m.worktree.opened = next.opened
		if onNew {
			// What is written but not sent goes along, words and images alike.
			m.moveComposerImages(here.composer(), next.composer())
		}
	}
}

// newConversationHere is the new conversation the window is on, when no
// session is open.
func (m *Model) newConversationHere() newConversation {
	return newConversation{project: m.shell.Rail().ActiveProjectID(), opened: m.worktree.opened}
}

// newConversationOpen reports whether the composer writes the first message of
// a new session in a project.
func (m *Model) newConversationOpen() bool {
	if m.mode != ModeLive {
		return false
	}
	shell := m.read()
	if shell.Rail().Mode() != rail.ModeProject || shell.Sidebar().SelectedID() != "" {
		return false
	}
	_, hasSession := m.selectedSession()
	return !hasSession
}

// worktreeCanCreate reports whether the switch may be turned on now.
func (m *Model) worktreeCanCreate() bool {
	if !m.worktree.checkReady || m.worktree.checking || !m.worktree.canCreate {
		return false
	}
	if m.mode != ModeLive {
		return false
	}
	return m.worktree.checkProject == m.shell.Rail().ActiveProjectID()
}

// worktreeUnavailableReason words why the switch is off. The daemon's own
// reason is shown as it gave it.
func (m *Model) worktreeUnavailableReason() string {
	switch {
	case m.worktree.checking:
		return ""
	case !m.worktree.checkReady:
		return ""
	case m.worktree.checkProject != m.shell.Rail().ActiveProjectID():
		return ""
	case !m.worktree.canCreate:
		if m.worktree.reason != "" {
			return m.worktree.reason
		}
		return m.t("This project cannot keep a working copy.")
	}
	return ""
}

// ensureWorktreeCheck asks session.worktree.check when a new conversation opens
// for a project that has no answer yet.
func (m *Model) ensureWorktreeCheck() {
	if !m.newConversationOpen() || m.mode != ModeLive {
		return
	}
	project := m.shell.Rail().ActiveProjectID()
	if project == "" {
		return
	}
	if m.worktree.checkProject == project && (m.worktree.checking || m.worktree.checkReady) {
		return
	}
	m.requestWorktreeCheck()
}

// requestWorktreeCheck asks the daemon whether the open project can give the
// next session its own working copy. The answer lands only when it still
// belongs to the open project and the current request.
func (m *Model) requestWorktreeCheck() {
	if m.mode != ModeLive {
		return
	}
	project := m.shell.Rail().ActiveProjectID()
	if project != m.worktree.checkProject {
		// Both the switch and the choice behind it belong to one project.
		m.worktree.own = false
		m.worktree.userOverridden = false
	}
	m.worktree.checkProject = project
	m.worktree.checking = project != ""
	m.worktree.checkReady = false
	m.worktree.canCreate = false
	m.worktree.reason = ""
	m.worktree.gen++
	gen := m.worktree.gen
	if project == "" {
		m.worktree.checkReady = true
		m.worktree.reason = m.t("Add a project first, then start a session in it.")
		return
	}
	link := m.live.link
	if link == nil {
		m.worktree.checking = false
		m.worktree.checkReady = true
		m.worktree.reason = m.t("Connect to the background service to give a session its own working copy.")
		return
	}
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		report, err := link.CheckSessionWorktree(ctx, project, "")
		return func() {
			if gen != m.worktree.gen || project != m.shell.Rail().ActiveProjectID() {
				return
			}
			m.worktree.checking = false
			m.worktree.checkReady = true
			switch {
			case err != nil:
				m.worktree.canCreate = false
				m.worktree.reason = m.t("Could not check for a working copy: ") + reason(err)
			case report.Project == nil:
				m.worktree.canCreate = false
				m.worktree.reason = m.t("The background service did not say whether this project can keep a working copy.")
			default:
				m.worktree.canCreate = report.Project.CanCreate
				m.worktree.reason = report.Project.Reason
			}
			switch {
			case !m.worktree.canCreate && m.worktree.own:
				// The project lost the ability while the switch was on: the
				// switch cannot stay on for a copy that would fail.
				m.worktree.own = false
			case m.worktree.canCreate && !m.worktree.userOverridden:
				// A project that can keep a working copy starts with the switch
				// on, so a session is kept out of the project's own folder
				// unless the person turns the switch off.
				m.worktree.own = true
			}
			m.refresh()
		}
	})
}

// worktreeOwnForCreate is whether this first message asks for a working copy.
func (m *Model) worktreeOwnForCreate() bool {
	return m.worktree.own
}

// sessionAskTimeout bounds one ask that opens or deletes a session.
var sessionAskTimeout = daemonlink.DefaultTimeout

// worktreeAskTimeout bounds such an ask when it also writes or deletes a
// working copy. honeycombd gives git ten minutes for the files of a large
// project, and a window that stops waiting ends that work, so it waits longer.
const worktreeAskTimeout = 11 * time.Minute

// sessionAskBudget is how long one ask that opens or deletes a session may
// take, with or without the files of a working copy.
func sessionAskBudget(worktree bool) time.Duration {
	if worktree {
		return worktreeAskTimeout
	}
	return sessionAskTimeout
}

// createSessionRequest asks for a session in the picked account, with a working
// copy when the switch is on.
func (m *Model) createSessionRequest(ctx context.Context, link *daemonlink.Link, project, title, agent, account string, options map[string]string, worktree bool) (daemonlink.Session, error) {
	if worktree {
		return link.CreateSessionWithWorktree(ctx, project, title, agent, account, options)
	}
	return link.CreateSessionWithAccount(ctx, project, title, agent, account, options)
}

// newConversationWorktreeToggle draws the Own working copy switch above the
// composer of a new conversation.
func (m *Model) newConversationWorktreeToggle() {
	ui.Dynamic(func() {
		m.read()
		if !m.newConversationOpen() {
			return
		}
		enabled := m.worktreeCanCreate()
		own := m.worktree.own && enabled
		row := asSwitch(asButton(ui.Row()), func() bool { return own }).Label(m.t("Own working copy")).
			Disabled(!enabled).DimDisabled(false).
			Style(
				s.Height(22), s.NoShrink(true), s.Gap(6), s.Align(s.Center), s.Padding(0, 2),
				s.Radius(4), s.Cursor(s.CursorPointer),
			).OnClick(func() {
			if !enabled {
				return
			}
			m.worktree.own = !m.worktree.own
			// From here on this project's switch is the person's to set.
			m.worktree.userOverridden = true
			m.refresh()
		})
		row.Children(func() {
			ui.Box().Style(
				s.Width(24), s.Height(14), s.NoShrink(true), s.Radius(99),
				s.Background(func() s.Color {
					if own {
						return m.pal.Get().Honey
					}
					return m.tok("borderDefault")()
				}),
				s.Justify(s.Center), s.Align(s.Center),
			).Children(func() {
				ui.Box().Style(s.Width(10), s.Height(10), s.Radius(99), s.Background(m.tok("bgSurface")))
			})
			color := "textSecondary"
			if !enabled {
				color = "textMuted"
			}
			ui.Text(m.t("Own working copy")).Style(m.uiText(12), s.SingleLine(true), s.TextColor(m.tok(color)))
		})
	})
}

// newConversationWorktreeHint shows, under the composer, why the switch is
// off or what it does, without squeezing the row it shares.
func (m *Model) newConversationWorktreeHint() {
	ui.Dynamic(func() {
		m.read()
		if !m.newConversationOpen() {
			return
		}
		if m.worktreeCanCreate() {
			m.textButtonDyn(m.tDyn("Manage worktrees"), never, m.openWorktreePanel).Label(m.t("Manage worktrees"))
			return
		}
		reason := m.worktreeUnavailableReason()
		if reason == "" {
			return
		}
		ui.Text(reason).Style(m.metaText(), s.SingleLine(false), s.MinWidth(0), s.TextColor(m.tok("textMuted")))
	})
}

// worktreePanelSignal is whether the dialog is open.
func (m *Model) worktreePanelSignal() *ui.Signal[bool] {
	if m.worktree.panel.open == nil {
		m.worktree.panel.open = ui.NewSignal(false)
	}
	return m.worktree.panel.open
}

// worktreePanelEntry is the way into the dialog from the Files panel: the branch
// the shown folder is on, and the button that lists every working copy.
func (m *Model) worktreePanelEntry() {
	ui.Dynamic(func() {
		m.read()
		if m.mode != ModeLive || m.ws.root == "" {
			return
		}
		branch := m.ws.tree.Branch
		ui.Row().Style(s.MinHeight(38), s.NoShrink(true), s.Padding(4, 12), s.Gap(8), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline"))).Children(func() {
			m.iconView("branch", 13, "textMuted")
			ui.Text(branch).Tooltip(branch).Style(m.codeText(11, s.SingleLine(true)), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textSecondary")))
			m.textButtonDyn(m.tDyn("Worktrees"), never, m.openWorktreePanel).Label(m.t("Manage worktrees"))
		})
	})
}

// openWorktreePanel opens the dialog on the open project.
func (m *Model) openWorktreePanel() {
	open := m.worktreePanelSignal()
	p := &m.worktree.panel
	if p.busy {
		open.Set(true)
		return
	}
	*p = worktreePanel{open: open, gen: p.gen, project: m.shell.Rail().ActiveProjectID()}
	open.Set(true)
	m.loadWorktrees()
}

// loadWorktrees reads the working copies of the project of the dialog.
func (m *Model) loadWorktrees() {
	p := &m.worktree.panel
	p.gen++
	gen, project, link := p.gen, p.project, m.registryLink()
	if link == nil {
		p.errText = m.t(errNoDaemon.Error())
		m.refresh()
		return
	}
	p.loading = true
	m.refresh()
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		list, err := link.SessionWorktrees(ctx, project)
		return func() {
			if gen != p.gen {
				return
			}
			p.loading = false
			if err != nil {
				p.errText = m.tf("Could not list the worktrees: %s", reason(err))
			} else {
				p.list = list
			}
			m.refresh()
		}
	})
}

// askWorktree turns the dialog to the question before a merge or a cleanup.
func (m *Model) askWorktree(entry daemonlink.SessionWorktreeEntry, merging bool) {
	p := &m.worktree.panel
	p.asking, p.merging, p.errText, p.notice = &entry, merging, "", ""
	m.refresh()
}

// answerWorktree does what the question of the dialog asked about.
func (m *Model) answerWorktree() {
	p := &m.worktree.panel
	link := m.registryLink()
	if p.asking == nil || p.busy {
		return
	}
	if link == nil {
		p.errText = m.t(errNoDaemon.Error())
		m.refresh()
		return
	}
	entry, merging, project, target := *p.asking, p.merging, p.project, p.list.Target
	p.busy, p.errText = true, ""
	m.refresh()
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), worktreeAskTimeout)
		defer cancel()
		var merged daemonlink.SessionWorktreeMerge
		var gone daemonlink.SessionWorktreeDiscarded
		var err error
		if merging {
			merged, err = link.MergeSessionWorktree(ctx, project, entry.SessionID, target)
		} else {
			gone, err = link.DiscardSessionWorktree(ctx, project, entry.SessionID)
		}
		return func() {
			p.busy = false
			if err != nil {
				p.errText = m.tf("Could not merge the worktree: %s", reason(err))
				if !merging {
					p.errText = m.tf("Could not remove the worktree: %s", reason(err))
				}
				if !p.open.Peek() {
					m.status.Set(p.errText)
				}
				m.refresh()
				return
			}
			notice := m.tf("Merged %d commits from %s into %s.", merged.Commits, merged.Branch, merged.Target)
			if !merging {
				dropEdits(entry.Path)
				notice = m.tf("Removed the worktree at %s.", entry.Path)
				if gone.Worktree != nil && gone.Worktree.Notice != "" {
					notice += " " + fullSentence(gone.Worktree.Notice)
				}
			}
			p.asking, p.notice = nil, notice
			if !p.open.Peek() {
				m.status.Set(notice)
			}
			for _, ws := range m.workspaces {
				m.refreshWorkspacePresence(ws)
				m.invalidateWorkspaceFor(ws)
			}
			m.loadWorktrees()
		}
	})
}

// toggleWorktreeChanges lists the files a copy changed, or folds them away.
func (m *Model) toggleWorktreeChanges(entry daemonlink.SessionWorktreeEntry) {
	p := &m.worktree.panel
	if p.shown == entry.SessionID {
		p.shown = ""
		m.refresh()
		return
	}
	p.shown, p.changes, p.changesErr, p.reading = entry.SessionID, nil, "", true
	target := p.list.Target
	m.refresh()
	m.async(func() func() {
		changes, err := worktreeChanges(entry.Path, target)
		return func() {
			if p.shown != entry.SessionID {
				return
			}
			p.reading, p.changes = false, changes
			if err != nil {
				p.changesErr = m.tf("Could not read the changes: %s", err.Error())
			}
			m.refresh()
		}
	})
}

// worktreeChanges lists the files of a copy that differ from target: what its
// commits changed, and what no commit holds yet.
func worktreeChanges(path, target string) ([]deck.FileEntry, error) {
	ctx := context.Background()
	changes, err := workspace.Changed(ctx, path)
	if err != nil || target == "" {
		return changes, err
	}
	committed, err := workspace.BranchChanges(ctx, path, target)
	if err != nil {
		return changes, err
	}
	for _, entry := range committed {
		if !slices.ContainsFunc(changes, func(have deck.FileEntry) bool { return have.Path == entry.Path }) {
			changes = append(changes, entry)
		}
	}
	slices.SortFunc(changes, func(a, b deck.FileEntry) int { return strings.Compare(a.Path, b.Path) })
	return changes, nil
}

// openWorktreeSession leaves the dialog for the conversation of a copy.
func (m *Model) openWorktreeSession(id string) {
	m.worktreePanelSignal().Set(false)
	m.act(func() error {
		_, err := m.shell.SelectChannel(id)
		return err
	})
}

// worktreePanelView draws the dialog.
func (m *Model) worktreePanelView() {
	ui.Dialog(m.worktreePanelSignal(), func(panel ui.Element) {
		panel.Label("Worktrees").Style(
			s.Width(560), s.MaxWidth(s.Percent(92)), s.MaxHeight(s.Percent(86)), s.Padding(16), s.Gap(10), s.Radius(cornerPanel),
			s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
		)
		ui.Dynamic(func() {
			m.read()
			if m.worktree.panel.asking != nil {
				m.worktreeQuestion(&m.worktree.panel)
				return
			}
			m.worktreeList(&m.worktree.panel)
		})
	})
}

func (m *Model) worktreeLine(text, color string) {
	ui.Text(text).Style(m.metaText(), s.SingleLine(false), s.MinWidth(0), s.TextColor(m.tok(color)))
}

func (m *Model) worktreeTitle(text string) {
	ui.Text(text).Style(m.uiText(14, s.FontWeight(s.Semibold), s.SingleLine(false)), s.TextColor(m.tok("textPrimary")))
}

// worktreeList draws every working copy with what can be done about it.
func (m *Model) worktreeList(p *worktreePanel) {
	m.worktreeTitle(m.t("Worktrees"))
	switch {
	case p.list.Target != "":
		m.worktreeLine(m.tf("Worktrees merge into %s, the branch the project folder is on.", p.list.Target), "textSecondary")
	case p.list.TargetReason != "":
		m.worktreeLine(fullSentence(p.list.TargetReason), "signalRed")
	}
	if p.notice != "" {
		m.worktreeLine(p.notice, "accentHoney")
	}
	if p.errText != "" {
		m.worktreeLine(p.errText, "signalRed")
	}
	switch {
	case p.loading && len(p.list.Worktrees) == 0:
		m.worktreeLine(m.t("Reading the worktrees..."), "textMuted")
	case p.errText == "" && len(p.list.Worktrees) == 0:
		m.worktreeLine(m.t("This project has no worktrees. A new session with its own working copy makes one."), "textMuted")
	}
	ui.ScrollView().Label("Worktree list").Style(s.Shrink(1), s.MinHeight(0), s.MaxHeight(420)).Children(func() {
		ui.Column().Style(s.Gap(10)).Children(func() {
			for _, entry := range p.list.Worktrees {
				m.worktreeEntry(p, entry)
			}
		})
	})
	ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.NoShrink(true), s.Justify(s.End), s.Align(s.Center)).Children(func() {
		m.textButtonDyn(m.tDyn("Refresh"), never, func() {
			p.errText, p.notice = "", ""
			m.loadWorktrees()
		}).Label(m.t("Refresh worktrees")).Disabled(p.loading)
		m.primaryButton("Done", func() { p.open.Set(false) })
	})
}

// worktreeEntryTitle names a copy by its conversation.
func (m *Model) worktreeEntryTitle(entry daemonlink.SessionWorktreeEntry) string {
	switch {
	case entry.Orphaned:
		return m.t("Worktree of a deleted session")
	case entry.SessionTitle != "":
		return entry.SessionTitle
	}
	return entry.SessionID
}

// worktreeMergeBlock is why a copy cannot be merged now, empty when it can.
func (m *Model) worktreeMergeBlock(p *worktreePanel, entry daemonlink.SessionWorktreeEntry) string {
	switch {
	case entry.Problem:
		return fullSentence(entry.Reason)
	case p.list.Target == "":
		return m.t("The project folder is not on a branch to merge into.")
	case entry.Branch == "":
		return m.t("This worktree is not on a branch.")
	case entry.Busy:
		return m.t("An agent is working in this worktree.")
	case entry.Dirty || entry.Untracked:
		return m.t("Commit the changes in this worktree before merging it.")
	}
	return ""
}

func (m *Model) worktreeEntry(p *worktreePanel, entry daemonlink.SessionWorktreeEntry) {
	title := m.worktreeEntryTitle(entry)
	ui.Column().Label("Worktree "+title).Style(s.Gap(5), s.Padding(10), s.Radius(cornerControl), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline"))).Children(func() {
		ui.Text(title).Style(m.uiText(13, s.FontWeight(s.Semibold), s.SingleLine(true)), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
		branch := entry.Branch
		if branch == "" {
			branch = m.t("No branch")
		}
		ui.Text(branch).Tooltip(entry.Path).Style(m.codeText(11, s.SingleLine(true)), s.MinWidth(0), s.TextColor(m.tok("textSecondary")))
		if !entry.Problem {
			standing := m.tf("%d commits to merge, %d behind", entry.Ahead, entry.Behind)
			if entry.Ahead == 0 {
				standing = m.t("No commits left to merge")
			}
			m.worktreeLine(standing, "textMuted")
		}
		block := m.worktreeMergeBlock(p, entry)
		if block != "" {
			m.worktreeLine(block, "textSecondary")
		}
		ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
			m.textButtonDyn(m.tDyn("View changes"), func() bool { return p.shown == entry.SessionID }, func() {
				m.toggleWorktreeChanges(entry)
			}).Label(m.tf("View changes of %s", title)).Disabled(entry.Problem)
			if !entry.Orphaned {
				m.textButtonDyn(m.tDyn("Open session"), never, func() { m.openWorktreeSession(entry.SessionID) }).Label(m.tf("Open session %s", title))
			}
			m.textButtonDyn(m.tDyn("Merge"), never, func() { m.askWorktree(entry, true) }).
				Label(m.tf("Merge %s", title)).Disabled(block != "" || entry.Ahead == 0)
			m.textButtonDyn(m.tDyn("Clean up"), never, func() { m.askWorktree(entry, false) }).
				Label(m.tf("Clean up %s", title)).Disabled(entry.Problem)
		})
		if p.shown != entry.SessionID {
			return
		}
		switch {
		case p.reading:
			m.worktreeLine(m.t("Reading the changes..."), "textMuted")
		case p.changesErr != "":
			m.worktreeLine(p.changesErr, "signalRed")
		case len(p.changes) == 0:
			m.worktreeLine(m.t("No changed files."), "textMuted")
		}
		const listed = 40
		for i, change := range p.changes {
			if i == listed {
				m.worktreeLine(m.tf("and %d more files", len(p.changes)-listed), "textMuted")
				break
			}
			ui.Text(change.Status.Badge()+"  "+change.Path).Style(m.codeText(11, s.SingleLine(true)), s.MinWidth(0), s.TextColor(m.tok("textSecondary")))
		}
	})
}

// worktreeQuestion asks before a merge or a cleanup, with what it will do.
func (m *Model) worktreeQuestion(p *worktreePanel) {
	entry := *p.asking
	title := m.worktreeEntryTitle(entry)
	unsaved := unsavedEdits(entry.Path)
	if p.merging {
		m.worktreeTitle(m.tf("Merge %s into %s?", entry.Branch, p.list.Target))
		m.worktreeLine(m.tf("%d commits are merged in the project folder. If the project folder has uncommitted changes or the branches conflict, nothing is changed.", entry.Ahead), "textSecondary")
		m.worktreeLine(m.t("The worktree stays until you clean it up."), "textSecondary")
		if len(unsaved) > 0 {
			m.worktreeLine(m.tf("Text in the editor is not saved and will not be merged: %s", strings.Join(unsaved, ", ")), "signalRed")
		}
	} else {
		m.worktreeTitle(m.tf("Remove the worktree of %s?", quoteTitle(title)))
		m.worktreeLine(m.tf("The folder %s and its branch %s are deleted for good.", entry.Path, entry.Branch), "signalRed")
		var holds []string
		for _, hold := range []struct {
			there bool
			text  string
		}{
			{entry.Dirty, "Uncommitted changes in tracked files"},
			{entry.Untracked, "Untracked files"},
			{entry.Ignored, "Ignored files, such as .env"},
			{entry.Ahead > 0, "Commits that are not merged yet"},
			{len(unsaved) > 0, "Text in the editor that is not saved"},
		} {
			if hold.there {
				holds = append(holds, m.t(hold.text))
			}
		}
		if len(holds) > 0 {
			m.worktreeLine(m.t("The working copy still holds:"), "textSecondary")
			for _, hold := range holds {
				m.worktreeLine(hold, "signalRed")
			}
		}
		if entry.Busy {
			m.worktreeLine(m.t("An agent is working in this worktree and will be stopped."), "signalRed")
		}
		if len(entry.SharedBy) > 0 {
			m.worktreeLine(m.tf("%d other sessions work in this worktree too.", len(entry.SharedBy)), "signalRed")
		}
		if !entry.Orphaned {
			m.worktreeLine(m.t("The conversation stays readable, but its agent can no longer work in it."), "textSecondary")
		}
	}
	if p.errText != "" {
		m.worktreeLine(p.errText, "signalRed")
	}
	if p.busy {
		m.worktreeLine(m.t("Working..."), "textMuted")
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.NoShrink(true), s.Justify(s.End), s.Align(s.Center)).Children(func() {
		m.textButtonDyn(m.tDyn("Cancel"), never, func() {
			p.asking, p.errText = nil, ""
			m.refresh()
		}).Disabled(p.busy)
		action := "Remove worktree"
		if p.merging {
			action = "Merge worktree"
		}
		m.primaryButton(action, m.answerWorktree).Disabled(p.busy)
	})
}
