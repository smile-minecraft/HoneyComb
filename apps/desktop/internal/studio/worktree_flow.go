package studio

import (
	"context"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
)

// worktreeUI is the Own working copy switch of a new conversation and the
// session.worktree.check answer behind it.
type worktreeUI struct {
	// own is whether the first message asks for a working copy. It starts off.
	own bool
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
	// opened counts the new conversations the person started, so two empty
	// ones of a project are told apart.
	opened uint64
}

// newConversation is one conversation that has no session yet.
type newConversation struct {
	project string
	opened  uint64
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
		return "Checking whether this project can keep a working copy..."
	case !m.worktree.checkReady:
		return ""
	case m.worktree.checkProject != m.shell.Rail().ActiveProjectID():
		return ""
	case !m.worktree.canCreate:
		if m.worktree.reason != "" {
			return m.worktree.reason
		}
		return "This project cannot keep a working copy."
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
		m.worktree.own = false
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
		m.worktree.reason = "Add a project first, then start a session in it."
		return
	}
	link := m.live.link
	if link == nil {
		m.worktree.checking = false
		m.worktree.checkReady = true
		m.worktree.reason = "Connect to honeycombd to give a session its own working copy."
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
				m.worktree.reason = "Could not check for a working copy: " + reason(err)
			case report.Project == nil:
				m.worktree.canCreate = false
				m.worktree.reason = "honeycombd did not say whether this project can keep a working copy."
			default:
				m.worktree.canCreate = report.Project.CanCreate
				m.worktree.reason = report.Project.Reason
			}
			if !m.worktree.canCreate && m.worktree.own {
				// The project lost the ability while the switch was on: the
				// switch cannot stay on for a copy that would fail.
				m.worktree.own = false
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
		row := asButton(ui.Row()).Label("Own working copy").Checked(func() bool { return own }).
			Disabled(!enabled).DimDisabled(false).
			Style(
				s.Height(22), s.NoShrink(true), s.Gap(6), s.Align(s.Center), s.Padding(0, 2),
				s.Radius(4), s.Cursor(s.CursorPointer),
			).OnClick(func() {
			if !enabled {
				return
			}
			m.worktree.own = !m.worktree.own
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
			ui.Text("Own working copy").Style(m.uiText(12), s.SingleLine(true), s.TextColor(m.tok(color)))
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
			return
		}
		reason := m.worktreeUnavailableReason()
		if reason == "" {
			return
		}
		ui.Text(reason).Style(m.metaText(), s.SingleLine(false), s.MinWidth(0), s.TextColor(m.tok("textMuted")))
	})
}
