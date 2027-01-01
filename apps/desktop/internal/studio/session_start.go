package studio

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
)

const newSessionMaxWidth = 720

// sessionStartView renders a calm, centered draft screen modeled after modern
// coding canvases: one greeting heading, a quiet context strip (project picker
// and worktree toggle) hugging the top edge of the centered composer, and a
// top-right close button to return to the previous conversation.
func (m *Model) sessionStartView() {
	ui.Column().Label("New session page").Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center), s.Position(s.Relative),
	).Children(func() {
		// Subtle close button pinned top-right of the draft canvas.
		ui.Row().Style(s.Position(s.Absolute), s.Top(16), s.Right(20)).Children(func() {
			closeBtn := asButton(ui.Row()).Label("Cancel new session").Tooltip(m.t("Cancel")).Style(
				s.Width(32), s.Height(32), s.Radius(cornerControl), s.Align(s.Center), s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
			).OnClick(func() {
				m.projectPickerOpen.Set(false)
				m.act(m.cancelSessionDraft)
			})
			m.hoverFill(closeBtn, cornerControl)
			closeBtn.Children(func() {
				ui.Box().Style(s.Width(14), s.Height(14)).Draw(func(p *ui.Painter, r ui.Rect) {
					ink := m.tok("textSecondary")()
					pad := float32(2)
					var x ui.Path
					x.MoveTo(r.X+pad, r.Y+pad)
					x.LineTo(r.X+r.W-pad, r.Y+r.H-pad)
					x.MoveTo(r.X+r.W-pad, r.Y+pad)
					x.LineTo(r.X+pad, r.Y+r.H-pad)
					p.StrokePath(&x, 1.75, ink)
				})
			})
		})

		ui.Box().Style(s.Grow(1), s.MinHeight(24))

		ui.Column().Style(
			s.Width(s.Fill), s.MaxWidth(newSessionMaxWidth),
			s.Padding(0, conversationComposerInset, 8, conversationComposerInset),
			s.Gap(18), s.Align(s.Center),
		).Children(func() {
			ui.Column().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(m.tDyn("New session")).Style(
					m.uiText(28, s.FontWeight(s.Semibold)), s.TextColor(m.tok("textPrimary")),
				)
				ui.Text(m.tDyn("Describe what you want changed.")).Style(
					m.uiText(13), s.TextColor(m.tok("textMuted")),
				)
			})

			// Flush-left project picker aligned with the composer card's left edge.
			ui.Row().Style(s.Width(s.Fill), s.Padding(0), s.Align(s.Center)).Children(func() {
				m.sessionStartProjectPicker()
			})
		})
	})
}

// minimalChevronDown draws a thin monochrome downward chevron without relying
// on the coloured Jelly chevron asset.
func (m *Model) minimalChevronDown(size float32, token string) {
	ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
		cx := r.X + r.W/2
		cy := r.Y + r.H/2
		hw := r.W * 0.34
		hh := r.H * 0.18
		var path ui.Path
		path.MoveTo(cx-hw, cy-hh)
		path.LineTo(cx, cy+hh)
		path.LineTo(cx+hw, cy-hh)
		p.StrokePath(&path, 1.5, m.tok(token)())
	})
}

func (m *Model) sessionStartProjectPicker() {
	open := m.projectPickerOpen
	activeName := func() string {
		shell := m.read()
		id := shell.Rail().ActiveProjectID()
		for _, project := range shell.Rail().Projects() {
			if project.ID == id {
				return project.Name
			}
		}
		return m.t("Projects")
	}
	button := asButton(ui.Row()).Label("Choose project").Style(
		s.Height(26), s.Padding(0, 8, 0, 0), s.Gap(6), s.Radius(cornerControl),
		s.NoShrink(true), s.Align(s.Center), s.Cursor(s.CursorPointer),
	).OnClick(func() {
		open.Set(!open.Peek())
	})
	m.hoverFill(button, cornerControl)
	button.Children(func() {
		m.iconView("folder", 14, "textSecondary")
		ui.Text(activeName).Style(m.uiText(12, s.FontWeight(s.Medium), s.NoWrap(true)), s.TextColor(m.tok("textSecondary")))
		m.minimalChevronDown(11, "textMuted")
	})
	ui.Popover(button, open, func(panel ui.Element) {
		panel.Label("Projects").Style(
			s.Width(240), s.Padding(6), s.Gap(0), s.Radius(cornerControl), s.Background(m.tok("bgElevated")),
			s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")), m.panelShadow(),
		)
		shell := m.read()
		activeID := shell.Rail().ActiveProjectID()
		for _, project := range shell.Rail().Projects() {
			id := project.ID
			row := m.pickerRow(project.Name, id == activeID, func() {
				open.Set(false)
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
			})
			row.Label("New session project " + project.Name)
		}
		ui.Box().Style(s.Height(1), s.Margin(5, 8), s.Background(m.tok("borderHairline")))
		m.pickerRow(m.t("Add Project"), false, func() {
			open.Set(false)
			m.addProject()
		})
	}, ui.Placement{Side: ui.SideBottom, Offset: 6})
}

func (m *Model) cancelSessionDraft() error {
	m.projectPickerOpen.Set(false)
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
