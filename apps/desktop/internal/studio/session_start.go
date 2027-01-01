package studio

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
)

// The first message confirms the new session. Keep the existing composer and
// option menus mounted so edits, attachments and keyboard shortcuts still work.
func (m *Model) sessionStartView() {
	ui.Box().Style(s.Grow(1))
	ui.ScrollView().Label("New session page").Style(s.MaxHeight(260), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(12, conversationComposerInset+10, 20, conversationComposerInset+10), s.Gap(16)).Children(func() {
			ui.Text(m.tDyn("New session")).Style(m.uiText(24, s.FontWeight(s.Semibold)), s.TextColor(m.tok("textPrimary")))
			ui.Text(func() string { m.read(); return m.emptyConversationText() }).Style(m.bodyText(), s.SingleLine(false), s.Width(s.Fill), s.TextColor(m.tok("textSecondary")))
			ui.Row().Style(s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
				ui.Dynamic(func() {
					shell := m.read()
					for _, project := range shell.Rail().Projects() {
						id := project.ID
						m.textButton(project.Name, func() bool { return shell.Rail().ActiveProjectID() == id }, func() {
							if m.shell.Rail().ActiveProjectID() == id {
								return
							}
							m.act(func() error {
								if _, err := m.shell.SelectProject(id); err != nil {
									return err
								}
								m.applyProjectData()
								return m.enterSessionDraft()
							})
						}).Label("New session project " + project.Name)
					}
				})
			})
			ui.Row().Style(s.Gap(10), s.Wrap(true)).Children(func() {
				m.textButtonDyn(m.tDyn("Add Project"), never, m.addProject)
				m.textButtonDyn(m.tDyn("Cancel"), never, func() { m.act(m.cancelSessionDraft) }).Label("Cancel new session")
			})
		})
	})
}

func (m *Model) cancelSessionDraft() error {
	prev := m.sessionReturn
	if prev.project != "" && m.shell.Rail().ActiveProjectID() != prev.project {
		if _, err := m.shell.SelectProject(prev.project); err != nil {
			return err
		}
		m.applyProjectData()
	}
	if prev.bot && m.shell.Rail().Mode() != rail.ModeBotDM {
		if _, err := m.shell.ToggleBotDM(); err != nil {
			return err
		}
	}
	if prev.row != "" {
		_, err := m.shell.SelectChannel(prev.row)
		return err
	}
	_, err := m.shell.SelectProject(m.shell.Rail().ActiveProjectID())
	return err
}
