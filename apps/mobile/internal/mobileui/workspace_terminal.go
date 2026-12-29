package mobileui

import (
	"context"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
)

type terminalSize struct{ cols, rows uint16 }

type workspaceTerminalView struct {
	command *ui.Signal[string]
	busy    *ui.Signal[bool]
	sending *ui.Signal[bool]
	err     *ui.Signal[string]
}

func newWorkspaceTerminalView() *workspaceTerminalView {
	return &workspaceTerminalView{
		command: ui.NewSignal(""),
		busy:    ui.NewSignal(false),
		sending: ui.NewSignal(false),
		err:     ui.NewSignal(""),
	}
}

func (m *Model) workspaceTerminalView(tablet bool) {
	view := m.workspace.terminal
	model := m.ctl.Workspace()
	terminal := func() app.TerminalState { m.rev.Get(); return model.Terminal() }
	ownProject := func() bool {
		id := m.workspace.project.Get()
		return id != "" && terminal().ProjectID == id
	}
	running := func() bool {
		return m.link.Get().Online && ownProject() && terminal().Status == app.TerminalRunning && !view.busy.Get()
	}
	ctx := ui.Current()
	size := func() terminalSize {
		window, safe := ctx.Size().Get(), ctx.SafeArea().Get()
		width, height := window.Width-safe.Left-safe.Right, window.Height-safe.Top-safe.Bottom
		if tablet {
			width = workspacePanelWidth(window.Width)
		} else {
			height -= window.Height * (1 - workspaceSheetFraction)
		}
		return terminalSize{
			cols: uint16(max(12, min(240, int((width-56)/8)))),
			rows: uint16(max(4, min(100, int((height-256)/18)))),
		}
	}

	type viewport struct {
		id string
		terminalSize
	}
	var cancelResize context.CancelFunc
	if m.opts.ResizeTerminal != nil {
		ui.Watch(func() viewport {
			if running() {
				return viewport{terminal().PTYID, size()}
			}
			return viewport{}
		}, func(next, _ viewport) {
			if cancelResize != nil {
				cancelResize()
			}
			if next.id == "" {
				return
			}
			req, cancel := context.WithCancel(context.Background())
			cancelResize = cancel
			post := ctx.Post
			m.opts.Async(func() {
				err := m.opts.ResizeTerminal(req, next.cols, next.rows)
				post(func() {
					if req.Err() == nil && err != nil {
						view.err.Set(err.Error())
					}
					cancel()
				})
			})
		})
		ui.OnCleanup(func() {
			if cancelResize != nil {
				cancelResize()
			}
		})
	}

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(10, 16, 14, 16), s.Gap(8)).Children(func() {
		m.workspaceTerminalStatus(terminal, size)
		ui.ScrollView().FollowEnd().Label("Terminal output").Style(
			s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Radius(mobileCornerControl),
			s.Background(m.tok(app.TokenBgDeck)), s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
		).Children(func() {
			ui.Text(func() string {
				state := terminal()
				if !ownProject() && state.PTYID != "" {
					return "Terminal open in " + m.workspaceProjectName(state.ProjectID) + "."
				}
				if ownProject() {
					if output := model.TerminalOutput(); output != "" {
						return output
					}
				}
				if !m.link.Get().Online {
					return "Connect to your broker to start a terminal."
				}
				if m.workspace.project.Get() == "" {
					return "Register a project in Studio to open a terminal."
				}
				if state.Status == app.TerminalRunning && ownProject() {
					return "Waiting for output…"
				}
				return "Start a terminal in the selected project."
			}).Style(
				s.Width(s.Fill), s.Padding(12, 12), s.Font(workspaceMonoFont), s.FontSize(13), s.LineHeight(1.44),
				s.TextColor(m.tok(app.TokenTextPrimary)),
			)
		})
		m.workspaceTerminalInput(running, ownProject)
	})
}

func (m *Model) workspaceTerminalStatus(terminal func() app.TerminalState, size func() terminalSize) {
	view := m.workspace.terminal
	type terminalHeader struct {
		state  app.TerminalState
		online bool
		busy   bool
	}
	ui.DynamicOn(func() terminalHeader {
		return terminalHeader{terminal(), m.link.Get().Online, view.busy.Get()}
	}, func(header terminalHeader) {
		state := header.state
		label, ink := "Ready", app.TokenTextMuted
		switch {
		case !header.online:
			label = "Offline"
		case state.Status == app.TerminalConnecting:
			label, ink = "Connecting…", app.TokenStatusReview
		case state.Status == app.TerminalRunning:
			label, ink = "Running", app.TokenStatusSuccess
		case state.Status == app.TerminalExited:
			label = fmt.Sprintf("Exited (%d)", state.ExitCode)
		case state.Status == app.TerminalError:
			label, ink = "Terminal error", app.TokenSignalRed
		}
		ui.Row().Label("Terminal status").Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.NoShrink(true), s.Background(m.tok(ink)))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				ui.Text(label).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.SingleLine(true))
				if state.Title != "" {
					ui.Text(state.Title).Style(s.FontSize(11), s.SingleLine(true), s.MinWidth(0), s.TextColor(m.tok(app.TokenTextMuted)))
				}
			})
			start := "Start"
			if state.Status != app.TerminalIdle {
				start = "Restart"
			}
			m.workspaceButton(start, func() {
				project := m.workspace.project.Peek()
				dims := size()
				m.terminalAction(view.busy, func(ctx context.Context) error {
					return m.opts.StartTerminal(ctx, project, dims.cols, dims.rows)
				}, func() { view.command.Set("") })
			}).Disabled(func() bool {
				return m.opts.StartTerminal == nil || !header.online || header.busy || m.workspace.project.Get() == ""
			})
			if state.PTYID != "" {
				m.workspaceButton("Close", func() {
					m.terminalAction(view.busy, m.opts.CloseTerminal, func() { view.command.Set("") })
				}).Label("Close terminal").Disabled(m.opts.CloseTerminal == nil || header.busy)
			}
		})
		ui.Show(func() bool { return firstNonempty(state.Error, view.err.Get()) != "" }, func() {
			ui.Text(func() string { return firstNonempty(state.Error, view.err.Get()) }).
				Style(s.Width(s.Fill), s.NoShrink(true), s.FontSize(12), s.TextColor(m.tok(app.TokenSignalRed)))
		})
	})
}

func (m *Model) workspaceTerminalInput(running, ownProject func() bool) {
	view := m.workspace.terminal
	canSend := func() bool { return m.opts.WriteTerminal != nil && running() && !view.sending.Get() }
	send := func() {
		command := view.command.Peek()
		if !canSend() || strings.TrimSpace(command) == "" {
			return
		}
		input := command
		if !strings.HasSuffix(input, "\n") {
			input += "\n"
		}
		m.terminalAction(view.sending, func(ctx context.Context) error {
			return m.opts.WriteTerminal(ctx, []byte(input))
		}, func() {
			if view.command.Peek() == command {
				view.command.Set("")
			}
		})
	}
	ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(6)).Children(func() {
		for _, key := range []struct{ label, input string }{{"Tab", "\t"}, {"Ctrl+C", "\x03"}} {
			m.textButton(key.label, func() {
				m.terminalAction(view.sending, func(ctx context.Context) error {
					return m.opts.WriteTerminal(ctx, []byte(key.input))
				}, nil)
			}).Style(touchTarget(), s.Background(m.tok(app.TokenBgSurface))).Disabled(func() bool { return !canSend() })
		}
		m.workspaceButton("Clear", func() {
			m.ctl.Workspace().ClearTerminalOutput()
			m.bump()
		}).Label("Clear terminal output").Disabled(func() bool { return !ownProject() })
	})
	ui.Row().Style(
		s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 4, 0, 8), s.Align(s.Center),
		s.Radius(mobileCornerControl), s.Background(m.tok(app.TokenBgSurface)),
		s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
	).Children(func() {
		ui.TextInput(view.command).Capitalize(ui.CapitalizeNone).Autocorrect(false).OnSubmit(send).
			Label("Terminal command").Placeholder("Enter a command").
			Style(s.Grow(1), s.MinWidth(0), touchTarget(), s.Font(workspaceMonoFont), s.FontSize(13),
				s.Padding(0, 4), s.BorderWidth(0), s.Background(s.Transparent)).
			Disabled(func() bool { return !running() || m.opts.WriteTerminal == nil })
		m.workspaceIconButton("Send terminal command", workspaceSendGlyph, send).Disabled(func() bool {
			return !canSend() || strings.TrimSpace(view.command.Get()) == ""
		})
	})
}

func (m *Model) terminalAction(busy *ui.Signal[bool], operation func(context.Context) error, success func()) {
	if busy.Peek() || operation == nil {
		return
	}
	busy.Set(true)
	m.workspace.terminal.err.Set("")
	post := ui.Current().Post
	m.opts.Async(func() {
		err := operation(context.Background())
		post(func() {
			if err != nil {
				m.workspace.terminal.err.Set(err.Error())
			} else if success != nil {
				success()
			}
			busy.Set(false)
			m.bump()
		})
	})
}

func workspaceSendGlyph(p *ui.Painter, r ui.Rect, ink s.Color) {
	polyline(p, r, ink, true, [2]float32{3, 10}, [2]float32{21, 3}, [2]float32{14, 21}, [2]float32{10, 14})
	polyline(p, r, ink, false, [2]float32{10, 14}, [2]float32{21, 3})
}
