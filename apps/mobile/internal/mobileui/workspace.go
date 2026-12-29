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
	m.phoneWorkspaceSheet(isTablet)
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

const workspaceSheetFraction = 0.80

func (m *Model) phoneWorkspaceSheet(isTablet func() bool) {
	ctx := ui.Current()
	safe := ctx.SafeArea()
	closeSheet := func() { m.workspace.pane.Set(workspaceClosed) }
	ui.Show(func() bool { return !isTablet() && m.workspace.pane.Get() != workspaceClosed }, func() {
		offset := ui.NewSignal(float32(0))
		raised := ui.NewSignal(false)
		ui.Overlay(func() {
			ui.Box().Label("Dismiss workspace").Style(
				s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0),
				s.Background(func() s.Color {
					pal := m.pal.Get()
					if pal.Dark {
						return pal.Color(app.TokenBgRail).Alpha(0.64)
					}
					return pal.Color(app.TokenTextPrimary).Alpha(0.34)
				}),
			).Draw(func(_ *ui.Painter, _ ui.Rect) {
				// Commit the offscreen pose in the same frame as the scrim,
				// then move the panel on the next frame.
				if !raised.Peek() {
					ctx.Post(func() { raised.Set(true) })
				}
			}).Modal().OverlayShortcut(0, ui.KeyEscape, closeSheet).OnClick(closeSheet).Children(func() {
				ui.Column().Role(ui.RoleDialog).Label("Workspace").Style(
					s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0),
					s.Height(s.Percent(100*workspaceSheetFraction)), s.Radius(18, 18, 0, 0),
					s.Background(m.tok(app.TokenBgRail)), s.TextColor(m.tok(app.TokenTextPrimary)),
					s.Font(mobileRoundedFontFamily),
					s.Dynamic(func() s.Attr {
						area := safe.Get()
						pal := m.pal.Get()
						return s.Of(
							s.Padding(0, area.Right, area.Bottom, area.Left),
							s.Shadow(s.BoxShadow{Y: -4, Blur: 18, Color: pal.Color(app.TokenBgRail).Alpha(0.42)}),
						)
					}),
					s.Y(offset.Get),
					s.Dynamic(func() s.Attr {
						if raised.Get() {
							return s.TranslatePercent(0, 0)
						}
						return s.TranslatePercent(0, 100)
					}),
					ui.Animate(&ui.Transition{Animation: ui.Snappy, Pose: true}),
				).OnClick(func() {}).Children(func() {
					m.workspaceGrabber(offset, closeSheet)
					m.workspacePanel(false)
				})
			})
		})
	})
}

func (m *Model) workspaceGrabber(offset *ui.Signal[float32], dismiss func()) {
	var startY float32
	var dragging bool
	ui.Row().Label("Workspace drag handle").Style(
		s.Width(s.Fill), s.Height(24), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
		s.Cursor(s.CursorGrab),
	).OnPointer(func(event ui.PointerEvent) {
		switch event.Kind {
		case ui.PointerPress:
			if event.Button == 0 {
				startY, dragging = event.Window.Y, true
			}
		case ui.PointerMove:
			if dragging {
				offset.Set(max(0, event.Window.Y-startY))
			}
		case ui.PointerRelease:
			if dragging && event.Window.Y-startY >= 64 {
				dismiss()
			}
			dragging = false
			offset.Set(0)
		case ui.PointerCancel:
			dragging = false
			offset.Set(0)
		}
	}).Children(func() {
		ui.Box().Style(s.Width(36), s.Height(4), s.Radius(2), s.NoShrink(true),
			s.Background(func() s.Color { return m.pal.Get().Color(app.TokenTextMuted).Alpha(0.5) }))
	})
}

// Narrow tablets share space with the stage and navigation. At the standard
// 1024 DIP layout the Workspace keeps its full 360 DIP width.
func workspacePanelWidth(windowWidth float32) float32 {
	return min(360, max(268, windowWidth-railWidth-sidebarWidth-320))
}

func (m *Model) tabletWorkspacePanel() {
	window := ui.Current().Size()
	ui.Show(func() bool { return m.workspace.pane.Get() != workspaceClosed }, func() {
		ui.Column().Label("Workspace right sidebar").Style(
			s.Dynamic(func() s.Attr { return s.Width(workspacePanelWidth(window.Get().Width)) }),
			s.Height(s.Fill), s.NoShrink(true), s.MinHeight(0), s.Overflow(s.Clip),
			s.Background(m.tok(app.TokenBgCanvas)), s.BorderWidth(0, 0, 0, 1), s.BorderColor(m.mobileSoftBorder()),
		).Children(func() { m.workspacePanel(true) })
	})
}

func (m *Model) workspacePanel(tablet bool) {
	closeLabel := "Close workspace"
	if tablet {
		closeLabel = "Close workspace panel"
	}
	ui.Column().Style(
		s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Stretch),
		s.Background(m.tok(app.TokenBgCanvas)),
	).Children(func() {
		ui.Column().Style(
			s.Width(s.Fill), s.NoShrink(true), s.Padding(6, 12, 8, 12), s.Gap(7),
			s.Background(m.tok(app.TokenBgRail)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.mobileSoftBorder()),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				for _, pane := range workspacePanes {
					m.workspaceChoice(pane, true)
				}
				m.headerRoundButton(closeLabel, "close", m.tok(app.TokenBgSurface), func() { m.workspace.pane.Set(workspaceClosed) })
			})
			m.workspaceProjectPicker()
		})
		ui.DynamicOn(m.workspace.pane.Get, func(pane workspacePane) {
			if pane == workspaceClosed {
				return
			}
			ui.Column().Label(pane.label()+" workspace").Style(
				s.Width(s.Fill), s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Align(s.Stretch),
			).Children(func() {
				if pane == workspaceFiles {
					m.workspaceFilesView(tablet)
				} else {
					m.workspaceTerminalView(tablet)
				}
			})
		})
	})
}

func (m *Model) workspaceProjectPicker() {
	projects := func() []app.ProjectOption { m.rev.Get(); return m.ctl.Agent().Projects() }
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Text("Project").Style(s.FontSize(12), s.NoShrink(true), s.TextColor(m.tok(app.TokenTextMuted)))
		ui.Show(func() bool { return len(projects()) > 1 }, func() {
			ui.SelectNamed(m.workspace.project, func() []string {
				var ids []string
				for _, project := range projects() {
					ids = append(ids, project.ID)
				}
				return ids
			}, func(id string) string { return m.workspaceProjectName(id) }).Label("Workspace project").
				Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(38))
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
