package mobileui

import (
	"context"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
)

// Workspace destinations live outside the four Companion tabs.
type workspacePane uint8

const (
	workspaceClosed workspacePane = iota
	workspaceFiles
	workspaceTerminal
)

var workspacePanes = [...]workspacePane{workspaceFiles, workspaceTerminal}

func (p workspacePane) label() string {
	if p == workspaceTerminal {
		return "Terminal"
	}
	return "Files"
}

func (p workspacePane) icon() string {
	if p == workspaceTerminal {
		return "terminal"
	}
	return "files"
}

type workspaceView struct {
	pane       *ui.Signal[workspacePane]
	project    *ui.Signal[string]
	query      *ui.Signal[string]
	fold       *ui.Signal[uint64]
	expanded   map[string]bool
	cancelTree context.CancelFunc
	cancelFile context.CancelFunc
	treeError  *ui.Signal[string]
	fileError  *ui.Signal[string]
	terminal   *workspaceTerminalView
}

func newWorkspaceView() *workspaceView {
	return &workspaceView{
		pane:      ui.NewSignal(workspaceClosed),
		project:   ui.NewSignal(""),
		query:     ui.NewSignal(""),
		fold:      ui.NewSignal[uint64](0),
		expanded:  make(map[string]bool),
		treeError: ui.NewSignal(""),
		fileError: ui.NewSignal(""),
		terminal:  newWorkspaceTerminalView(),
	}
}

func (m *Model) selectDestination(index int) {
	m.workspace.pane.Set(workspaceClosed)
	m.tab.Set(index)
}

func (m *Model) openWorkspace(pane workspacePane) {
	m.drawerOpen.Set(false)
	m.workspace.pane.Set(pane)
}

func (m *Model) mountWorkspace(isTablet func() bool) {
	view := m.workspace
	state := m.ctl.Workspace()

	ui.Watch(view.project.Get, func(id, _ string) {
		if id != "" && id != state.SelectedProjectID() {
			state.SetSelectedProjectID(id)
			m.bump()
		}
	})
	ui.Watch(func() string {
		m.rev.Get()
		return state.SelectedProjectID()
	}, func(id, _ string) {
		if view.cancelFile != nil {
			view.cancelFile()
		}
		view.project.Set(id)
		view.query.Set("")
		view.fileError.Set("")
		clear(view.expanded)
		view.fold.Set(view.fold.Peek() + 1)
	})
	ui.Watch(func() string {
		if view.pane.Get() == workspaceFiles && m.link.Get().Online {
			return view.project.Get()
		}
		return ""
	}, func(id, _ string) {
		if view.cancelTree != nil {
			view.cancelTree()
		}
		if id != "" {
			m.loadWorkspaceFiles()
		}
	})
	ui.OnCleanup(func() {
		if view.cancelTree != nil {
			view.cancelTree()
		}
		if view.cancelFile != nil {
			view.cancelFile()
		}
	})
	m.phoneWorkspaceOverlay(isTablet)
}

func (m *Model) drawerWorkspace() {
	ui.Column().Label("Workspace shortcuts").Style(s.Padding(3, 14, 8, 14), s.Width(s.Fill), s.NoShrink(true), s.Gap(5)).Children(func() {
		ui.Text("Workspace").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(m.tok(app.TokenTextMuted)))
		ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			for _, pane := range workspacePanes {
				m.workspaceChoice(pane, false)
			}
		})
	})
}

func (m *Model) workspaceChoice(pane workspacePane, segment bool) {
	selected := func() bool { return segment && m.workspace.pane.Get() == pane }
	button := ui.Row().Role(ui.RoleButton).Label(pane.label()).Style(
		s.Grow(1), s.MinWidth(0), s.Basis(0), s.Height(44), s.Padding(0, 8), s.Gap(6),
		s.Align(s.Center), s.Justify(s.Center), s.Radius(mobileCornerControl),
		s.Cursor(s.CursorPointer), mobileJellyPress(),
		s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
		s.Background(func() s.Color {
			if selected() {
				return m.selectionFill()
			}
			return m.pal.Get().Color(app.TokenBgSurface)
		}),
	).OnClick(func() { m.openWorkspace(pane) })
	if segment {
		button.Checked(selected)
	}
	button.Children(func() {
		m.jellyIconView(pane.icon(), 17)
		ui.Text(pane.label()).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.MinWidth(0), s.SingleLine(true))
	})
}

func (m *Model) phoneWorkspaceOverlay(isTablet func() bool) {
	safe := ui.Current().SafeArea()
	ui.Show(func() bool { return !isTablet() && m.workspace.pane.Get() != workspaceClosed }, func() {
		closePane := func() { m.workspace.pane.Set(workspaceClosed) }
		ui.Overlay(func() {
			ui.Column().Role(ui.RoleDialog).Label("Workspace").Style(
				s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0),
				s.Background(m.tok(app.TokenBgCanvas)), s.TextColor(m.tok(app.TokenTextPrimary)),
				s.Font(mobileRoundedFontFamily),
				s.Dynamic(func() s.Attr {
					area := safe.Get()
					return s.Padding(area.Top, area.Right, area.Bottom, area.Left)
				}),
			).Modal().OverlayShortcut(0, ui.KeyEscape, closePane).Children(func() {
				ui.Row().Style(
					s.Width(s.Fill), s.NoShrink(true), s.Padding(10, 14), s.Gap(8), s.Align(s.Center),
					s.Background(m.tok(app.TokenBgRail)),
				).Children(func() {
					for _, pane := range workspacePanes {
						m.workspaceChoice(pane, true)
					}
					m.headerRoundButton("Close workspace", "close", m.tok(app.TokenBgSurface), closePane)
				})
				ui.DynamicOn(m.workspace.pane.Get, func(pane workspacePane) {
					if pane != workspaceClosed {
						m.workspaceStage(pane, false)
					}
				})
			})
		})
	})
}

func (m *Model) workspaceStage(pane workspacePane, tablet bool) {
	stageHeight := s.Height(s.Auto)
	if tablet {
		stageHeight = s.Height(s.Fill)
	}
	ui.Column().Label(pane.label()+" workspace").Style(
		s.Grow(1), s.MinWidth(0), s.MinHeight(0), stageHeight, s.Align(s.Stretch),
		s.Background(m.tok(app.TokenBgCanvas)),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill), s.MinHeight(54), s.NoShrink(true), s.Align(s.Center), s.Gap(10), s.Padding(6, 16),
			s.Background(m.tok(app.TokenBgRail)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.mobileSoftBorder()),
		).Children(func() {
			if tablet {
				m.jellyIconView(pane.icon(), 20)
				ui.Text(pane.label()).Style(s.FontSize(17), s.FontWeight(s.Semibold), s.NoShrink(true))
			}
			m.workspaceProjectPicker(tablet)
		})
		if pane == workspaceFiles {
			m.workspaceFilesView(tablet)
		} else {
			m.workspaceTerminalView(tablet)
		}
	})
}

func (m *Model) workspaceProjectPicker(tablet bool) {
	projects := func() []app.ProjectOption { m.rev.Get(); return m.ctl.Agent().Projects() }
	ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(10), s.Align(s.Center)).Children(func() {
		if tablet {
			ui.Spacer()
		}
		ui.Text("Project").Style(s.FontSize(12), s.NoShrink(true), s.TextColor(m.tok(app.TokenTextMuted)))
		ui.Show(func() bool { return len(projects()) > 1 }, func() {
			ui.SelectNamed(m.workspace.project, func() []string {
				var ids []string
				for _, project := range projects() {
					ids = append(ids, project.ID)
				}
				return ids
			}, func(id string) string { return m.workspaceProjectName(id) }).Label("Workspace project").
				Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.MaxWidth(260), s.Height(40))
		}, func() {
			ui.Text(func() string {
				if id := m.workspace.project.Get(); id != "" {
					return m.workspaceProjectName(id)
				}
				return "No project"
			}).Style(s.MinWidth(0), s.SingleLine(true), s.FontSize(13), s.FontWeight(s.Semibold))
		})
	})
}

func (m *Model) workspaceProjectName(id string) string {
	m.rev.Get()
	for _, project := range m.ctl.Agent().Projects() {
		if project.ID == id {
			return project.Name
		}
	}
	return id
}

func (m *Model) workspaceButton(label string, action func()) ui.Element {
	return m.textButton(label, action).Style(touchTarget(), s.Background(m.tok(app.TokenBgSurface)), mobileJellyPress())
}
