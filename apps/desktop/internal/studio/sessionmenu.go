package studio

import (
	"context"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
)

// sessionDialogs is the session a dialog is about, if one is open.
type sessionDialogs struct {
	renaming *ui.Signal[string]
	title    *ui.Signal[string]
	// deleting stays set while the dialog closes, so its words do not change
	// under the user.
	deleting *ui.Signal[string]
	asking   *ui.Signal[bool]
}

func newSessionDialogs() sessionDialogs {
	return sessionDialogs{
		renaming: ui.NewSignal(""), title: ui.NewSignal(""),
		deleting: ui.NewSignal(""), asking: ui.NewSignal(false),
	}
}

// sessionMenu fills the context menu of a session.
func (m *Model) sessionMenu(id string) func(*ui.Menu) {
	return func(menu *ui.Menu) {
		menu.Item("Rename...").OnClick(func() { m.askSessionTitle(id) })
		if row, ok := m.dispatcher(id); ok {
			label := "Hide Dispatched Sessions"
			if row.Dispatched.Folded {
				label = "Show Dispatched Sessions"
			}
			menu.Item(label).OnClick(func() { m.foldDispatched(id, !row.Dispatched.Folded) })
		}
		menu.Separator()
		menu.Item("Delete...").Danger().OnClick(func() { m.askDeleteSession(id) })
	}
}

// sessionByID finds a session of the active project.
func (m *Model) sessionByID(id string) (sidebar.Session, bool) {
	for _, session := range m.shell.Sessions() {
		if session.ID == id {
			return session, true
		}
	}
	return sidebar.Session{}, false
}

// askSessionTitle opens the dialog that renames a session.
func (m *Model) askSessionTitle(id string) {
	if session, ok := m.sessionByID(id); ok {
		m.sessions.title.Set(session.Title)
		m.sessions.renaming.Set(id)
	}
}

// askDeleteSession opens the question whether to delete a session.
func (m *Model) askDeleteSession(id string) {
	if _, ok := m.sessionByID(id); ok {
		m.sessions.deleting.Set(id)
		m.sessions.asking.Set(true)
	}
}

// sessionDialogsView holds the dialogs about a session.
func (m *Model) sessionDialogsView() {
	ui.DialogFor(m.sessions.renaming, func(id string, panel ui.Element) {
		panel.Label("Rename session").Style(
			s.Width(400), s.MaxWidth(s.Percent(94)), s.Padding(20), s.Gap(14), s.Radius(cornerPanel),
			s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
		)
		save := func() {
			m.sessions.renaming.Set("")
			m.renameSession(id, m.sessions.title.Peek())
		}
		ui.Text(m.tDyn("Rename session")).Style(m.uiText(15, s.FontWeight(s.Semibold)), s.TextColor(m.tok("textPrimary")))
		ui.TextInput(m.sessions.title).OnSubmit(save).Label("Session title").AutoFocus().Style(s.Width(s.Fill), s.MinWidth(0))
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			m.textButton("Cancel", never, func() { m.sessions.renaming.Set("") })
			m.primaryButton("Rename", save)
		})
	})
	ui.AlertDialog(m.sessions.asking, func() string {
		session, _ := m.sessionByID(m.sessions.deleting.Get())
		return m.tf("Delete \"%s\"?", session.Title)
	}, func() string {
		text := m.t("Its messages are removed and its agent stops. The files of the project stay as they are.")
		if kept := m.dispatchedStay(m.sessions.deleting.Get()); kept != "" {
			text += " " + kept
		}
		return text
	},
		ui.AlertButton{Label: "Cancel"},
		ui.AlertButton{Label: "Delete", Destructive: true, OnClick: func() { m.deleteSession(m.sessions.deleting.Peek()) }})
	m.worktreeDeleteDialogView()
}

// renameSession gives a session another title.
func (m *Model) renameSession(id, title string) {
	title = strings.Join(strings.Fields(title), " ")
	if session, ok := m.sessionByID(id); !ok || title == "" || title == session.Title {
		return
	}
	m.changeSession(m.t("Could not rename the session: "), func(ctx context.Context, link *daemonlink.Link) error {
		return link.RenameSession(ctx, id, title)
	})
}

// changeSession asks the daemon for a change and shows what came of it.
func (m *Model) changeSession(failed string, change func(context.Context, *daemonlink.Link) error) {
	link := m.registryLink()
	if link == nil {
		m.status.Set(m.t(errNoDaemon.Error()))
		return
	}
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		err := change(ctx, link)
		var snap daemonlink.Snapshot
		var gen uint64
		if err == nil {
			gen = m.beginAccountsRead()
			snap, err = link.Load(ctx)
		}
		return func() {
			if err == nil {
				err = m.applySnapshotAt(snap, gen)
			}
			if err != nil {
				m.status.Set(failed + reason(err))
			}
			m.refresh()
		}
	})
}
