package mobileui

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// ErrNoController reports a Model built without a controller.
var ErrNoController = errors.New("mobileui: controller is required")

// Hooks are told about the operator's kill switch decisions, so the host can
// forward them to the broker. Every hook runs on the UI goroutine after the
// controller recorded the change; a nil hook is skipped.
type Hooks struct {
	// OnHalt is called once the kill switch was confirmed.
	OnHalt func()
	// OnResume is called once an engaged kill switch was released.
	OnResume func()
}

// Options configure a Model.
type Options struct {
	// Hooks receive the operator's kill switch decisions.
	Hooks Hooks
	// Async runs blocking work such as a session read or an answer round
	// trip. Nil starts a goroutine. Tests pass a function that runs the work
	// in place.
	Async func(func())
	// Now is the clock the controller's kill switch runs on, which times the
	// repaint after its confirmation window. Nil uses time.Now.
	Now func() time.Time
	// Connect pairs the phone with a broker from the pairing sheet. Nil hides
	// the pairing controls, as for a host that paired from its command line.
	Connect func(PairRequest) error
	// SelectSession opens one agent session through the host, which loads its
	// transcript and live state into the controller.
	SelectSession func(ctx context.Context, sessionID string) error
	// Answer sends one answer to a permission question of an agent.
	Answer func(ctx context.Context, req app.AnswerRequest) error
	// Stop asks the daemon to stop the running turn of one session.
	Stop func(ctx context.Context, req app.StopRequest) error
	// CreateSession opens a new agent session through the host and returns it
	// as the broker stored it. Nil hides the new session page.
	CreateSession func(ctx context.Context, req app.CreateRequest) (client.Session, error)
	// AgentOptions asks the broker which models and which reasoning effort an
	// agent offers in a project. Nil says no broker can be asked, and the new
	// session page says so instead of drawing a picker nobody filled.
	AgentOptions func(ctx context.Context, req app.SessionOptionsRequest) ([]app.SessionOption, error)
	// SendMessage posts one plain text message of the operator to a session.
	// Nil hides the composer of the Agent tab.
	SendMessage func(ctx context.Context, req app.SendRequest) error
	// Steer hands one steering message to the turn a session is running now
	// without ending it. Nil hides the steer action of the composer.
	Steer func(ctx context.Context, req app.SteerRequest) error
	// GenUI carries the GenUI actions of the decision cards to the broker. Nil
	// releases the optimistic lock and says that no broker is paired.
	GenUI GenUISender
	// Workspace callbacks use the same controller as the paired session.
	ListFiles      func(context.Context, string) (client.ProjectFilesResult, error)
	ReadFile       func(context.Context, string, string) (client.ProjectFileContent, error)
	StartTerminal  func(context.Context, string, uint16, uint16) error
	WriteTerminal  func(context.Context, []byte) error
	ResizeTerminal func(context.Context, uint16, uint16) error
	CloseTerminal  func(context.Context) error
}

// LinkState is what the header shows about the broker connection.
type LinkState struct {
	// Label is the short status, for example "Connected".
	Label string
	// Online reports whether events are flowing.
	Online bool
}

// Model is the MyGo view of the companion client. It holds no state of its
// own beyond what is on screen: every row, card and meter is read from the
// internal/app controller, and every tap calls a controller method. Events
// that change the controller from another goroutine reach the view through
// Changed.
type Model struct {
	accentDraft *accentInput
	ctl         *app.Controller
	opts        Options

	rev                      *ui.Signal[uint64]
	tab                      *ui.Signal[int]
	pal                      *ui.Signal[*Palette]
	link                     *ui.Signal[LinkState]
	notice                   *ui.Signal[string]
	sidebarQuery             *ui.Signal[string]
	inboxClosed              [3]bool
	sessionsExpanded         bool
	inboxQuery, inboxSession *ui.Signal[string]
	openingChat              bool
	pair                     *pairing

	// newSession holds the fields of the new session sheet and composer the
	// line the operator is writing to the agent. Both live on the model, so a
	// repaint of the screen keeps what was typed.
	newSession *newSessionForm
	composer   *composer

	// hiveSelectedWork names the room the operator tapped on the hive map,
	// whether it carries a running bee or sits idle, so the info bar opens for
	// a task that has no bee yet.
	hiveSelectedWork *ui.Signal[string]
	// settingsOpen is the settings sheet: the kill switch, the accent colour
	// and the pairing entry.
	settingsOpen *ui.Signal[bool]
	// drawerOpen controls the phone slide-out sidebar drawer.
	drawerOpen  *ui.Signal[bool]
	swipeStart  ui.Point
	swipeActive bool
	// botDraft is the message the operator is writing to the selected bot on
	// the tablet chat stage.
	botDraft  *ui.Signal[string]
	workspace *workspaceView
	// hiveFit is the transform the last painted hive canvas used to centre the
	// map, and hiveCard the floating card it drew, so a tap maps back through
	// the same scale and a tap on the card never reaches the map under it.
	hiveFit  hiveFit
	hiveCard *ui.Element

	// The header signals belong to the UI goroutine. A host hook runs on
	// whichever goroutine caused the effect and often before a frame exists, so
	// what it records waits here until the view can show it: the pending values
	// are read through atomics and applied once the view is mounted.
	linkPending   atomic.Pointer[LinkState]
	noticePending atomic.Pointer[string]
	mounted       atomic.Bool

	post    atomic.Pointer[func(func())]
	pending atomic.Bool

	after      func(time.Duration, func()) func()
	now        func() time.Time
	killMu     sync.Mutex
	killExpiry func()

	genuiMu    sync.Mutex
	genuiForms map[string]*genuiForm
}

// NewModel binds a view to a controller.
func NewModel(ctl *app.Controller, opts Options) (*Model, error) {
	if ctl == nil {
		return nil, ErrNoController
	}
	if opts.Async == nil {
		opts.Async = func(fn func()) { go fn() }
	}
	return &Model{
		ctl:          ctl,
		opts:         opts,
		rev:          ui.NewSignal[uint64](0),
		tab:          ui.NewSignal(tabIndex(ctl.ActiveTab())),
		pal:          ui.NewSignal(NewPalette(ctl.Theme())),
		accentDraft:  newAccentInput(NewPalette(ctl.Theme()).Color(app.TokenAccentHoney)),
		link:         ui.NewSignal(LinkState{Label: "Offline"}),
		notice:       ui.NewSignal(""),
		sidebarQuery: ui.NewSignal(""),
		inboxQuery:   ui.NewSignal(""), inboxSession: ui.NewSignal(""),
		pair: newPairing(),

		newSession:       newSessionFormState(),
		composer:         newComposerState(),
		hiveSelectedWork: ui.NewSignal(""),
		settingsOpen:     ui.NewSignal(false),
		drawerOpen:       ui.NewSignal(false),
		botDraft:         ui.NewSignal(""),
		workspace:        newWorkspaceView(),
		now:              opts.Now,
	}, nil
}

// Controller returns the controller the view renders.
func (m *Model) Controller() *app.Controller { return m.ctl }

// Changed tells the view that the controller changed. It is safe to call from
// any goroutine, for example from the event stream handler.
func (m *Model) Changed() {
	if m.pending.Swap(true) {
		return
	}
	if post := m.post.Load(); post != nil {
		(*post)(m.flushChanged)
	}
}

func (m *Model) flushChanged() {
	if m.pending.Swap(false) {
		m.bump()
	}
}

// SetLink updates the connection status in the header. It is safe to call
// from any goroutine: the signal of the header is only written on the UI
// goroutine, once a frame can hold it.
func (m *Model) SetLink(state LinkState) {
	m.linkPending.Store(&state)
	if post := m.post.Load(); post != nil {
		(*post)(func() {
			m.link.Set(state)
			if !state.Online && m.ctl.Usage().KillSwitch().Armed() {
				m.cancelKillSwitch()
			}
		})
	}
}

// SetNotice shows a one-line notice under the header, or hides it when text
// is empty. It is safe to call from any goroutine, under the same rule as
// SetLink.
func (m *Model) SetNotice(text string) {
	m.noticePending.Store(&text)
	if post := m.post.Load(); post != nil {
		(*post)(func() { m.notice.Set(text) })
	}
}

// Notice returns the notice line the header shows, empty when it shows none.
func (m *Model) Notice() string {
	if !m.mounted.Load() {
		// No frame holds the header yet: the notice a hook recorded is what the
		// first frame will show.
		if notice := m.noticePending.Load(); notice != nil {
			return *notice
		}
		return ""
	}
	return m.notice.Peek()
}

// Link returns the broker connection status the header shows.
func (m *Model) Link() LinkState {
	if !m.mounted.Load() {
		if link := m.linkPending.Load(); link != nil {
			return *link
		}
		return LinkState{Label: "Offline"}
	}
	return m.link.Peek()
}

// applyHeader hands the header the values a hook recorded before the view
// existed. It runs as a posted callback, outside the render that mounted the
// view, because a signal is written outside a component body.
func (m *Model) applyHeader() {
	if link := m.linkPending.Load(); link != nil {
		m.link.Set(*link)
	}
	if notice := m.noticePending.Load(); notice != nil {
		m.notice.Set(*notice)
	}
}

// SelectTab switches the bottom tab bar through the controller.
func (m *Model) SelectTab(tab app.Tab) error {
	if err := m.ctl.SelectTab(tab); err != nil {
		return err
	}
	m.tab.Set(tabIndex(tab))
	return nil
}

// ApplyTheme switches the controller to another theme and repaints the view.
func (m *Model) ApplyTheme(theme app.Theme) error {
	if err := m.ctl.SetTheme(theme); err != nil {
		return err
	}
	old := accentHex(m.Palette().Color(app.TokenAccentHoney))
	m.pal.Set(paletteWithAccent(theme, m.Palette().accent))
	if m.accentDraft.text.Peek() == old {
		m.accentDraft.reset(accentHex(m.Palette().Color(app.TokenAccentHoney)))
	}
	return nil
}

// Palette returns the palette the view paints with.
func (m *Model) Palette() *Palette { return m.pal.Peek() }

// onUI runs fn on the UI goroutine once the view is mounted, or right away
// before that, when no frame can be running.
func (m *Model) onUI(fn func()) {
	if post := m.post.Load(); post != nil {
		(*post)(fn)
		return
	}
	fn()
}

// bump re-reads the controller in every view that depends on it.
func (m *Model) bump() {
	m.rev.Set(m.rev.Peek() + 1)
}

// tok binds a colour attribute to a semantic token of the active palette.
func (m *Model) tok(token app.Token) func() s.Color {
	return func() s.Color { return m.pal.Get().Color(token) }
}

// tabletBreakpoint is the window width (in DIPs) at which the companion switches
// from the phone single-column layout to the desktop-aligned rail + split pane.
const tabletBreakpoint = 720

// headerHeight leaves 4+ DIP breathing room around the 44 DIP touch targets
// plus the 1 DIP hairline bottom border.
const headerHeight = 54

// stageHeaderHeight matches the stage header of the desktop Studio.
const stageHeaderHeight = 48

// sidebarWidth is the 248 DIP master column of the desktop Studio sidebar. The
// tablet workspace keeps it resident on every destination, so the sheet never
// jumps when the operator moves between them.
const sidebarWidth = 248

// sheetCorner is the radius of the top left corner of the Studio sheet, which
// tucks under the title bar and the rail as the desktop Studio sheet does.
const sheetCorner = 10

// sidebarRowHeight is the single line of the Studio sidebar: the desktop Studio
// keeps every channel, session and bot on one 32 DIP row.
const sidebarRowHeight = 32

// The project rail of the desktop Studio carries no captions, so its two
// destinations are named for assistive technology only.
const (
	railBotDMLabel      = "Direct messages"
	railProjectLabel    = "Hive project"
	railProjectInitials = "HC"
)

// Navigation geometry, in DIPs. Both navigations draw their icons in a square
// of one size, the 24 unit grid the line icons of icons.go are drawn on, and
// keep their counters in the corner of that square which no stroke of the
// glyph reaches.
const (
	// tabIconSize is the side of the square a destination icon is drawn in.
	tabIconSize = 24
	// tabIconClear is how far the drawn glyph of a destination stops short of
	// the right edge of that square: the widest of the four glyphs inks 20.75
	// of the 24 units, so a counter starting this far in covers no stroke.
	tabIconClear = 3
	// tabBarHeight fits the icon square, the 4 DIP gap and the title of a
	// destination into the touch target of the phone bar.
	tabBarHeight = 64
	// tabIndicatorWidth and tabIndicatorHeight size the mark above the open
	// destination on the phone bar.
	tabIndicatorWidth  = 36
	tabIndicatorHeight = 4
	// railWidth is the 64 DIP project rail of the desktop Studio.
	railWidth = 64
	// railSlotSize is the square of one rail slot: the 40 DIP destination tile
	// of the desktop Studio.
	railSlotSize = 40
	// railSlotRadius is the corner of a rail slot.
	railSlotRadius = 9
	// railIndicatorWidth and railIndicatorHeight size the mark tucked half out
	// of the left edge of the rail, matching the desktop Studio rail.
	railIndicatorWidth  = 8
	railIndicatorHeight = 28
	// railDividerWidth and railDividerHeight size the short rule between the
	// groups of the rail.
	railDividerWidth  = 24
	railDividerHeight = 1
)

// View is the window content. On phone widths it uses a de-containerized
// edge-to-edge single column with a bottom tab bar; on tablet widths (>= 720)
// it switches to a desktop-aligned rail and master-detail split workspace.
func (m *Model) View() {
	c := ui.Current()
	post := c.Post
	m.post.Store(&post)
	m.after = c.After
	if !m.mounted.Swap(true) {
		c.Post(m.applyHeader)
	}
	if m.pending.Load() {
		c.Post(m.flushChanged)
	}
	ui.Watch(m.pal.Get, func(p, _ *Palette) {
		if p != nil {
			c.SetTheme(p.UITheme())
		}
	})
	ui.Watch(func() string { m.rev.Get(); return m.ctl.Agent().SelectedSessionID() }, func(next, old string) {
		if old != "" {
			m.composer.drafts[old] = m.composer.text.Peek()
		}
		if old != "" || next != "" && m.composer.drafts[next] != "" {
			m.composer.text.Set(m.composer.drafts[next])
		}
	})
	ui.Watch(m.tab.Get, func(i, _ int) {
		tabs := app.TabValues()
		if i >= 0 && i < len(tabs) {
			_ = m.ctl.SelectTab(tabs[i])
		}
	})
	ui.Watch(func() string {
		m.rev.Get()
		bot, ok := m.ctl.Bots().Selected()
		if !ok {
			return ""
		}
		return bot.ID
	}, func(next, old string) {
		if old != "" {
			_ = m.ctl.Bots().SetDraft(old, m.botDraft.Peek())
		}
		if next == "" {
			m.botDraft.Set("")
			return
		}
		m.botDraft.Set(m.ctl.Bots().Draft(next))
	})

	size := c.Size()
	isTablet := func() bool { return size.Get().Width >= tabletBreakpoint }

	ui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill), s.Font(mobileRoundedFontFamily),
		s.Background(m.tok(app.TokenBgCanvas)), s.TextColor(m.tok(app.TokenTextPrimary)),
	).Children(func() {
		// The phone keeps the taller header that names the open destination;
		// the tablet workspace starts straight at the rail and stage.
		ui.DynamicOn(isTablet, func(tablet bool) {
			if tablet {
				return
			}
			m.header()
		})
		// The second tap is always outside the first target, above scrolling content.
		ui.Dynamic(func() {
			m.link.Get()
			state := m.killState()
			if state != app.KillSwitchIdle {
				m.killSwitch(state)
			}
		})
		m.noticeView()
		ui.DynamicOn(isTablet, func(tablet bool) {
			ui.Dynamic(func() {
				// The new session page stands where the conversation stands, so
				// the conversation someone was reading never shows through the
				// form, on a phone and on a tablet alike.
				if m.newSession.open.Get() && m.opts.CreateSession != nil {
					m.newSessionPage()
					return
				}
				if tablet {
					m.tabletWorkspace()
					return
				}
				m.phoneWorkspace()
			})
		})
	})
	m.pairingSheet()
	m.settingsSheet()
	m.phoneSidebarDrawer()
	m.mountWorkspace(isTablet)
}

// phoneWorkspace renders the single-column de-containerized phone body and the
// bottom tab bar. Swiping right opens the slide-out sidebar drawer. The Hive
// tab keeps the full-bleed 3D map, Agent shows the clean chat stream with the
// compact permission card docked above the composer, and Bots shows either the
// selected bot's chat or the phone inbox list.
func (m *Model) phoneWorkspace() {
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).OnPointer(m.handlePhoneSwipe).Children(func() {
		ui.DynamicOn(m.tab.Get, func(i int) {
			switch tabAt(i) {
			case app.TabBots:
				m.phoneInbox()
			case app.TabHive:
				ui.Box().Label("Hive stage").Style(
					s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip),
				).Children(m.hiveView)
			case app.TabAgent:
				ui.ScrollView().FollowEnd().Label("Tab content").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(8, 0, 16, 0)).Children(m.agentView)
				})
				m.permissionDock(false)
			case app.TabUsage:
				ui.ScrollView().Label("Tab content").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, 20, 0)).Children(m.usageView)
				})
			}
		})
		m.agentComposer()
	})
	m.tabBar()
}

// tabletWorkspace keeps the Studio stage mounted beside the resident
// navigation and the optional right-hand Workspace panel.
func (m *Model) tabletWorkspace() {
	ui.Row().Label("Tablet workspace").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
		m.tabletRail()
		ui.Row().Label("Tab content").Style(
			s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip), s.Align(s.Stretch),
			s.Background(m.tok(app.TokenBgCanvas)),
			s.BorderWidth(0, 0, 0, 1), s.BorderColor(m.mobileSoftBorder()),
		).Children(func() {
			ui.Show(func() bool {
				return tabAt(m.tab.Get()) != app.TabAgent || m.workspace.pane.Get() == workspaceClosed || !m.workspace.hideSidebar.Get()
			}, m.studioSidebar)
			ui.Column().Label("Studio stage").Style(
				s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip), s.Align(s.Stretch),
			).Children(func() {
				ui.DynamicOn(m.tab.Get, func(tab int) {
					switch tabAt(tab) {
					case app.TabBots:
						m.botsTabletStage()
					case app.TabHive:
						m.hiveTabletStage()
					case app.TabAgent:
						m.agentTabletStage()
					case app.TabUsage:
						m.usageTabletStage()
					}
				})
			})
			m.tabletWorkspacePanel()
		})
	})
}

// stageMeasure is the readable measure of a tablet stage: the desktop Studio
// caps its stage content so a wide window never stretches a form or a card
// edge to edge.
const stageMeasure = 720

// isTabletWidth reports whether the window is wide enough for the desktop
// aligned tablet workspace.
func isTabletWidth() bool {
	return ui.Current().Size().Get().Width >= tabletBreakpoint
}

// tabletRail renders the desktop Studio project rail: a 64 DIP column on BgRail
// with no captions and no right rule, holding the bot direct message slot, the
// project badge and the settings control at the foot. The open destination is
// marked by a bar that sits half out of the left edge of its slot.
func (m *Model) tabletRail() {
	ui.Column().Role(ui.RoleTabList).Label("Destinations").Style(
		s.Width(railWidth), s.Height(s.Fill), s.NoShrink(true), s.Padding(8, 0), s.Gap(8), s.Align(s.Center),
		s.Background(m.tok(app.TokenBgRail)),
	).Children(func() {
		m.railSlot(railBotDMLabel,
			func() bool { return tabAt(m.tab.Get()) == app.TabBots },
			func() { m.tab.Set(tabIndex(app.TabBots)) },
			func() {
				m.iconInk(botIcon, 20, func() s.Color { return m.pal.Get().Color(app.TokenTextSecondary) })
			},
			func() int64 { return m.ctl.TabItems()[tabIndex(app.TabBots)].Badge },
		)
		m.railDivider()
		m.railSlot(railProjectLabel,
			func() bool { return tabAt(m.tab.Get()) == app.TabHive },
			func() { m.tab.Set(tabIndex(app.TabHive)) },
			func() {
				ui.Text(railProjectInitials).Style(
					s.FontSize(15), s.FontWeight(s.Bold), s.SingleLine(true),
					s.TextColor(m.tok(app.TokenTextSecondary)),
				)
			},
			func() int64 { return 0 },
		)
		ui.Spacer()
		m.railDivider()
		m.railSettingsButton()
	})
}

// railSlot is one destination of the project rail: a 40 DIP tile centred in a
// full-width rail row, with the desktop Studio indicator pill tucked half out
// of the window edge (never overlapping the tile) and an unread counter in the
// corner of the tile. It carries no caption under the tile.
func (m *Model) railSlot(label string, active func() bool, onClick func(), content func(), badge func() int64) {
	ui.Row().Style(
		s.Width(s.Fill), s.Height(railSlotSize), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center),
	).Children(func() {
		ui.Show(active, func() {
			ui.Box().Label("Active tab indicator").Style(
				s.Position(s.Absolute), s.Left(-4), s.Top((railSlotSize-railIndicatorHeight)/2),
				s.Width(railIndicatorWidth), s.Height(railIndicatorHeight), s.Radius(4),
				s.Background(m.tok(app.TokenAccentHoney)),
			)
		})
		el := ui.Column().Role(ui.RoleTab).Checked(active).Label(label).Style(
			s.Width(railSlotSize), s.Height(railSlotSize), s.NoShrink(true),
			s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
			s.Radius(railSlotRadius), mobileJellyDiscMotion(),
			s.Background(func() s.Color {
				pal := m.pal.Get()
				if active() {
					return pal.Color(app.TokenAccentHoney).Alpha(0.16).Over(pal.Color(app.TokenBgSurface))
				}
				return pal.Color(app.TokenBgSurface)
			}),
		).OnClick(onClick)
		el.Children(func() {
			content()
			ui.Dynamic(func() {
				m.rev.Get()
				if label := badgeLabel(badge()); label != "" {
					m.cooledBadge(label, app.TokenBgRail).Style(
						s.Position(s.Absolute), s.Right(-5), s.Bottom(-3),
					)
				}
			})
		})
	})
}

// railDivider separates the groups of the project rail with space rather than
// a short rule.
func (m *Model) railDivider() {
	ui.Box().Style(s.Width(railDividerWidth), s.Height(railDividerHeight), s.NoShrink(true))
}

// railSettingsButton is the quiet control at the foot of the rail, where the
// desktop Studio keeps its settings entry: it opens the settings sheet.
func (m *Model) railSettingsButton() {
	btn := ui.Row().Role(ui.RoleButton).Label("Settings").Style(
		s.Width(railSlotSize), s.Height(railSlotSize), s.NoShrink(true), s.Radius(railSlotRadius),
		s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), mobileJellyDiscMotion(),
	).OnClick(m.OpenSettings)
	btn.Children(func() {
		m.iconInk(settingsIcon, 22, func() s.Color { return m.pal.Get().Color(app.TokenTextSecondary) })
	})
}

// iconInk draws one line icon at the given size in a colour the caller reads
// from the palette, and repaints it when the palette changes.
func (m *Model) iconInk(draw func(*ui.Painter, ui.Rect, s.Color), size float32, ink func() s.Color) {
	if draw == nil {
		return
	}
	icon := ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true))
	icon.Draw(func(p *ui.Painter, r ui.Rect) {
		draw(p, r, ui.Untrack(ink))
	})
	ui.Effect(func() {
		ink()
		icon.Repaint()
	})
}

// studioSidebar is the resident 248 DIP Studio sidebar of the desktop: one
// column shared by every destination, so the sheet never jumps when the
// operator moves between them.
func (m *Model) studioSidebar() {
	size := ui.Current().Size()
	ui.Column().Label("Sidebar").Style(
		s.Dynamic(func() s.Attr {
			width := float32(sidebarWidth)
			if m.workspace.pane.Get() != workspaceClosed {
				window := size.Get().Width
				width = min(width, max(142, window-railWidth-workspacePanelWidth(window)-300))
			}
			return s.Width(width)
		}), s.NoShrink(true), s.Height(s.Fill),
		s.Background(m.tok(app.TokenBgSidebar)),
		s.BorderWidth(0, 1, 0, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		m.sidebarSearchRow()
		ui.ScrollView().Label("Sidebar list").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, 8, 0)).Children(func() {
				ui.Dynamic(func() {
					m.rev.Get()
					m.sidebarChannels()
					q := strings.ToLower(strings.TrimSpace(m.sidebarQuery.Get()))
					sessions := m.sidebarSessions(q)
					bots := m.sidebarBots(q)
					if q != "" && !sessions && !bots {
						m.sidebarSection("No matches")
					}
				})
			})
		})
		m.sidebarUsageBar()
	})
}

// Filter the two lists locally without changing the active conversation.
func (m *Model) sidebarSearchRow() {
	ui.Row().Style(s.Width(s.Fill), s.Height(stageHeaderHeight), s.NoShrink(true), s.Align(s.Center), s.Padding(0, 8), s.Gap(6),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok(app.TokenBorderHairline))).Children(func() {
		m.iconInk(searchIcon, 16, func() s.Color { return m.pal.Get().Color(app.TokenTextMuted) })
		ui.TextInput(m.sidebarQuery).Capitalize(ui.CapitalizeNone).Autocorrect(false).Label("Search sessions and bots").Placeholder("Search sessions and bots").
			Style(s.Grow(1), s.MinWidth(0), s.Height(36), s.FontSize(14), s.Radius(mobileCornerPill), s.Padding(0, 10))
	})
}

// sidebarChannels are the overview channels of the Studio sidebar: the hex map,
// the bots and the usage meters, each on a full-bleed 32 DIP row.
func (m *Model) sidebarChannels() {
	m.sidebarChannel(app.TabHive, "Hex Map", app.TabHive.Title(), 0)
	m.sidebarChannel(app.TabBots, "Bots", app.TabBots.Title(), m.ctl.TabItems()[tabIndex(app.TabBots)].Badge)
	m.sidebarChannel(app.TabAgent, "Agent", app.TabAgent.Title(), m.ctl.TabItems()[tabIndex(app.TabAgent)].Badge)
	m.sidebarChannel(app.TabUsage, "Usage", app.TabUsage.Title(), 0)
	m.sidebarSection("Workspace")
	for _, pane := range workspacePanes {
		m.sidebarDestination(pane.label(), pane.label(), 0,
			func() bool { return tabAt(m.tab.Get()) == app.TabAgent && m.workspace.pane.Get() == pane },
			func() {
				if tabAt(m.tab.Peek()) == app.TabAgent && m.workspace.pane.Peek() == pane {
					m.workspace.pane.Set(workspaceClosed)
				} else {
					m.tab.Set(tabIndex(app.TabAgent))
					m.openWorkspace(pane)
				}
			},
			func(_ func() s.Color) { m.jellyIconView(pane.icon(), 18) },
		)
	}
}

// sidebarChannel draws one overview channel: the line icon of the destination,
// its title and the unread counter, on a full-bleed row with no rounded box.
func (m *Model) sidebarChannel(tab app.Tab, title, label string, badge int64) {
	idx := tabIndex(tab)
	m.sidebarDestination(title, label, badge,
		func() bool { return m.tab.Get() == idx },
		func() { m.tab.Set(idx) },
		func(ink func() s.Color) { m.iconInk(tabIcon(tab), 18, ink) },
	)
}

func (m *Model) sidebarDestination(title, label string, badge int64, selected func() bool, activate func(), icon func(func() s.Color)) {
	ink := func() s.Color {
		pal := m.pal.Get()
		if selected() {
			return pal.Color(app.TokenTextPrimary)
		}
		return pal.Color(app.TokenTextSecondary)
	}
	row := ui.Row().Role(ui.RoleTab).Checked(selected).Label(label).Style(
		s.Margin(1, 8), s.Height(sidebarRowHeight), s.NoShrink(true), s.Padding(0, 10), s.Gap(9),
		s.Radius(mobileCornerControl), s.Align(s.Center), s.Cursor(s.CursorPointer), mobileJellyRowMotion(),
		s.Background(func() s.Color {
			if selected() {
				return m.selectionFill()
			}
			return s.Transparent
		}),
	).OnClick(activate)
	row.Children(func() {
		icon(ink)
		ui.Text(title).Style(s.FontSize(13), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(ink))
		if text := badgeLabel(badge); text != "" {
			m.cooledBadge(text, app.TokenBgSidebar)
		}
	})
}

// sidebarSection is the quiet heading of one group of the Studio sidebar.
func (m *Model) sidebarSection(text string) {
	ui.Row().Style(s.Width(s.Fill), s.Height(sidebarRowHeight), s.NoShrink(true), s.Padding(0, 16), s.Align(s.Center)).Children(func() {
		ui.Text(text).Style(
			s.FontSize(11), s.FontWeight(s.Semibold), s.LetterSpacing(0.4), s.SingleLine(true),
			s.Grow(1), s.MinWidth(0), s.TextColor(m.tok(app.TokenTextMuted)),
		)
	})
}

// sidebarSessions lists the agent sessions on single 32 DIP rows: the status
// dot, the session name and the questions waiting for an answer. A tap opens
// the session on the agent stage.
func (m *Model) sidebarSessions(query string) bool {
	agent := m.ctl.Agent()
	selectedID := agent.SelectedSessionID()
	botIDs := make(map[string]bool)
	for _, bot := range m.ctl.Bots().Bots() {
		botIDs[bot.ID] = true
	}
	found := false
	for _, session := range agent.Sessions() {
		if botIDs[session.ID] {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(sessionTitle(session)), query) {
			continue
		}
		if !found {
			m.sidebarSection("Sessions")
			found = true
		}
		state, hasState := agent.StateOf(session.ID)
		m.sidebarSessionRow(session, state, hasState, session.ID == selectedID)
	}
	return found
}

// sidebarSessionRow is one single-line session row of the Studio sidebar.
func (m *Model) sidebarSessionRow(session client.Session, state client.SessionState, hasState bool, selected bool) {
	title := sessionTitle(session)
	status := sessionStatus(session, state, hasState)
	active := func() bool {
		return selected && tabAt(m.tab.Get()) == app.TabAgent
	}
	row := ui.Row().Role(ui.RoleButton).Label("Session "+title).Style(
		s.Margin(1, 8), s.Height(sidebarRowHeight), s.NoShrink(true), s.Padding(0, 10), s.Gap(8),
		s.Radius(mobileCornerControl), s.Align(s.Center), s.Cursor(s.CursorPointer), mobileJellyRowMotion(),
		s.Background(func() s.Color {
			if active() {
				return m.selectionFill()
			}
			return s.Transparent
		}),
	).OnClick(func() {
		m.tab.Set(tabIndex(app.TabAgent))
		m.selectSession(session.ID)
	})
	row.Checked(active)
	row.Children(func() {
		ui.Box().Style(
			s.Width(7), s.Height(7), s.Radius(4), s.NoShrink(true),
			s.Background(m.tok(sessionStatusToken(status))),
		)
		ui.Text(title).Style(s.FontSize(13), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
		if hasState {
			if text := badgeLabel(int64(len(state.Permissions))); text != "" {
				m.cooledBadge(text, app.TokenBgSidebar)
			}
		}
	})
}

// sidebarBots lists the bots of the broker on single 32 DIP rows under the
// quiet heading of the group. A tap opens the bot on the bots stage.
func (m *Model) sidebarBots(query string) bool {
	bots := m.ctl.Bots()
	rows := bots.Rows()
	if query != "" {
		matches := make([]app.BotRow, 0, len(rows))
		for _, row := range rows {
			if strings.Contains(strings.ToLower(row.Bot.Name), query) {
				matches = append(matches, row)
			}
		}
		rows = matches
	}
	if len(rows) == 0 {
		if query == "" && tabAt(m.tab.Get()) == app.TabBots {
			m.emptyState(botsEmptyTitle, m.botsEmptySidebarDetail())
		}
		return false
	}
	ui.Row().Label(botsHeaderLabel).Style(
		s.Width(s.Fill), s.Height(sidebarRowHeight), s.NoShrink(true), s.Padding(0, 16), s.Gap(8), s.Align(s.Center),
	).Children(func() {
		ui.Text("Bots").Style(
			s.FontSize(11), s.FontWeight(s.Semibold), s.LetterSpacing(0.4), s.SingleLine(true),
			s.Grow(1), s.MinWidth(0), s.TextColor(m.tok(app.TokenTextMuted)),
		)
		if label := bots.BadgeLabel(); query == "" && label != "" {
			ui.Text("Unread "+label).Style(
				s.FontSize(11), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true),
				s.TextColor(m.tok(app.TokenTextMuted)),
			)
		}
	})
	for _, row := range rows {
		m.sidebarBotRow(row)
	}
	return true
}

// sidebarBotRow is one prominent bot contact row of the Studio sidebar with a
// circular portrait, bot name, role/status subtitle and unread badge.
func (m *Model) sidebarBotRow(row app.BotRow) {
	id := row.Bot.ID
	active := func() bool {
		return row.Selected && tabAt(m.tab.Get()) == app.TabBots
	}
	el := ui.Row().Role(ui.RoleButton).Label("Bot "+row.Bot.Name).Style(
		s.Margin(2, 8), s.MinHeight(50), s.NoShrink(true), s.Padding(7, 10), s.Gap(10),
		s.Radius(mobileCornerCard), s.Align(s.Center), s.Cursor(s.CursorPointer), mobileJellyRowMotion(),
		s.Background(func() s.Color {
			if active() {
				return m.selectionFill()
			}
			return s.Transparent
		}),
	).OnClick(func() {
		if err := m.ctl.Bots().Select(id); err != nil {
			return
		}
		m.tab.Set(tabIndex(app.TabBots))
		m.bump()
	})
	el.Checked(active)
	el.Children(func() {
		m.portrait(34, row.StatusToken, mascotKind(app.BeeCard{Name: row.Bot.Name, Role: row.Bot.Role}))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Basis(0), s.Gap(2)).Children(func() {
			ui.Text(row.Bot.Name).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.SingleLine(true))
			ui.Text(botDetail(row.Bot)).Style(s.FontSize(11), s.SingleLine(true), s.TextColor(m.tok(app.TokenTextMuted)))
		})
		if text := badgeLabel(row.Unread); text != "" {
			m.cooledBadge(text, app.TokenBgSidebar)
		}
	})
}

// sidebarUsageBar is the desktop Studio usage handle at the foot of the
// sidebar: how full the context window is and whether events are flowing. A
// tap opens the Usage tab.
func (m *Model) sidebarUsageBar() {
	ui.Column().Role(ui.RoleButton).Label("Usage bar").Style(
		s.Width(s.Fill), s.NoShrink(true), s.Padding(10, 16), s.Gap(8),
		s.Background(m.tok(app.TokenBgSidebar)),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
		s.Cursor(s.CursorPointer),
	).OnClick(func() { m.tab.Set(tabIndex(app.TabUsage)) }).Children(func() {
		ui.Dynamic(func() {
			m.rev.Get()
			meter := m.ctl.Usage().Context()
			ui.Row().Label("Broker status").Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Width(7), s.Height(7), s.NoShrink(true), s.Radius(4), s.Background(func() s.Color {
					if m.link.Get().Online {
						return m.pal.Get().Color(app.TokenStatusSuccess)
					}
					return m.pal.Get().Color(app.TokenTextMuted)
				}))
				ui.Text(func() string { return m.link.Get().Label }).Style(
					s.FontSize(11), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
					s.TextColor(m.tok(app.TokenTextMuted)),
				)
			})
			if meter.MaxTokens <= 0 {
				return
			}
			ui.Row().Label("Broker status").Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
					m.compactTrack(meter.Percent, meter.Fill, meter.Track)
				})
				ui.Text(percentLabel(meter.Percent)+" context").Style(
					s.FontSize(11), s.FontFeatures("tnum"), s.NoShrink(true), s.SingleLine(true),
					s.TextColor(m.tok(app.TokenTextSecondary)),
				)
			})
		})
	})
}

// stageHeader is the desktop Studio stage header: the line icon and the title
// of the open view, a hairline divider, the quiet summary of what it holds and
// the contextual actions at the right edge.
func (m *Model) stageHeader(tab app.Tab, title string, summary func(), actions func()) {
	ui.Row().Label("Stage header").Style(
		s.Width(s.Fill), s.Height(stageHeaderHeight), s.NoShrink(true), s.Align(s.Center),
		s.Padding(0, 16), s.Gap(8),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		m.iconInk(tabIcon(tab), 18, func() s.Color { return m.pal.Get().Color(app.TokenTextMuted) })
		ui.Text(title).Style(
			s.FontSize(15), s.FontWeight(s.Semibold), s.SingleLine(true), s.NoShrink(true),
		)
		ui.Box().Style(s.Width(1), s.Height(16), s.NoShrink(true), s.Background(m.tok(app.TokenBorderHairline)))
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(8), s.Align(s.Center)).Children(func() {
			if summary != nil {
				summary()
			}
		})
		if actions != nil {
			actions()
		}
	})
}

// panelShadow is the desktop Studio shadow of a panel that floats above the
// window: a soft lift on the daylight theme and a deeper one on the dark.
func (m *Model) panelShadow() s.Attr {
	return s.Dynamic(func() s.Attr {
		pal := m.pal.Get()
		if pal.Dark {
			return s.Shadow(
				s.BoxShadow{Y: 4, Blur: 14, Color: pal.Color(app.TokenBgRail).Alpha(0.42)},
				s.BoxShadow{Y: 12, Blur: 32, Color: pal.Color(app.TokenBgRail).Alpha(0.58)},
			)
		}
		return s.Shadow(
			s.BoxShadow{Y: 2, Blur: 8, Color: pal.Color(app.TokenTextPrimary).Alpha(0.08)},
			s.BoxShadow{Y: 10, Blur: 28, Color: pal.Color(app.TokenTextPrimary).Alpha(0.14)},
		)
	})
}

// countLabel names a count with the singular or plural noun that fits it.
func countLabel(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// header shows the title of the tab and the broker connection. The title
// starts at the left edge of the content, because centred between the ends of
// the bar it would sit beside the middle of the screen, and the connection
// text would push it further with every state.
func (m *Model) header() {
	safe := ui.Current().SafeArea()
	ui.Row().Style(
		s.Width(s.Fill), s.Height(headerHeight), s.NoShrink(true), s.Align(s.Center),
		s.Padding(0, 4), s.Gap(0), s.Background(m.tok(app.TokenBgRail)),
	).Children(func() {
		// The bar goes on under the status bar and the camera cutout: the
		// root of the window keeps the header itself below them.
		ui.Box().Style(s.Dynamic(func() s.Attr {
			return s.Of(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(s.Percent(100)),
				s.Height(safe.Get().Top), s.Background(m.tok(app.TokenBgRail)))
		}))
		m.headerRoundButton("Open sidebar", "panel-left", m.tok(app.TokenBgSurface), func() { m.drawerOpen.Set(true) })
		ui.Text(func() string { return tabTitle(m.tab.Get()) }).Style(
			s.FontSize(17), s.FontWeight(s.Semibold), s.SingleLine(true), s.MinWidth(0), s.Margin(0, 0, 0, 2),
		)
		m.linkView()
		ui.Show(func() bool { return tabAt(m.tab.Get()) == app.TabAgent }, func() {
			for _, pane := range workspacePanes {
				m.headerRoundButton(pane.label(), pane.icon(), m.tok(app.TokenBgSurface), func() { m.openWorkspace(pane) })
			}
		})
		m.pairButton()
	})
}

// headerRoundButton is one 44 DIP borderless icon action in the phone header.
// The accessible label keeps the full action wording while the face carries
// only a full-colour Jelly icon without a heavy circular container.
func (m *Model) headerRoundButton(label, icon string, _ func() s.Color, onClick func()) ui.Element {
	return ui.Row().Role(ui.RoleButton).Label(label).Style(
		s.MinWidth(44), s.MinHeight(44), s.NoShrink(true), s.Radius(mobileCornerControl),
		s.Align(s.Center), s.Justify(s.Center),
		s.Cursor(s.CursorPointer), mobileJellyPress(),
	).OnClick(onClick).Children(func() {
		m.jellyIconView(icon, 20)
	})
}

// linkView shows the broker connection status in the header as one quiet
// dot and a short state, leaving the round safety controls their full room.
func (m *Model) linkView() {
	ui.Row().Label("Broker status").Style(
		s.Grow(1), s.MinWidth(0), s.Justify(s.End), s.Gap(6), s.Align(s.Center),
		s.Dynamic(func() s.Attr {
			hasRight := tabAt(m.tab.Get()) == app.TabAgent || (m.opts.Connect != nil && !m.link.Get().Online)
			if hasRight {
				return s.Margin(0, 2, 0, 0)
			}
			return s.Margin(0, 12, 0, 0)
		}),
	).Children(func() {
		ui.Box().Style(s.Width(7), s.Height(7), s.NoShrink(true), s.Radius(4), s.Background(func() s.Color {
			if m.link.Get().Online {
				return m.pal.Get().Color(app.TokenStatusSuccess)
			}
			return m.pal.Get().Color(app.TokenTextMuted)
		}))
		ui.Text(func() string { return m.link.Get().Label }).Style(
			s.FontSize(11), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok(app.TokenTextMuted)),
		)
	})
}

// noticeView shows the last stream notice, when there is one.
func (m *Model) noticeView() {
	ui.Show(func() bool { return m.notice.Get() != "" }, func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(4, 16), s.Gap(8), s.Align(s.Center), s.NoShrink(true),
			s.Background(m.tok(app.TokenBgSurface)),
			s.BorderColor(m.tok(app.TokenBorderHairline)), s.BorderWidth(0, 0, 1, 0),
		).Children(func() {
			ui.Text(m.notice).Style(s.FontSize(13), s.LineHeight(1.4), s.MaxLines(3), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok(app.TokenTextPrimary)))
			ui.Button("Dismiss").Style(touchTarget(), s.FontSize(12)).OnClick(func() { m.notice.Set("") })
		})
	})
}

// phoneTabOrder defines the four equal quarters of the phone bottom bar:
// Bots inbox (carrying the unread badge), Agent, Hive and Usage.
var phoneTabOrder = []app.Tab{app.TabBots, app.TabAgent, app.TabHive, app.TabUsage}

// tabBar gives every destination an equal quarter of the bar, so the four
// targets stay the same width whatever a badge holds. The first slot opens
// the inbox, followed by
// Agent, Hive and Usage.
func (m *Model) tabBar() {
	safe := ui.Current().SafeArea()
	ui.Row().Role(ui.RoleTabList).Label("Destinations").Hidden(func() bool { return safe.Get().Bottom > 120 }).Style(
		s.Width(s.Fill), s.NoShrink(true), s.Background(m.tok(app.TokenBgRail)),
	).Children(func() {
		ui.Box().Style(s.Dynamic(func() s.Attr {
			return s.Of(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(s.Percent(100)), s.Height(safe.Get().Bottom), s.Background(m.tok(app.TokenBgRail)))
		}))
		for _, tab := range phoneTabOrder {
			t := tab
			idx := tabIndex(t)
			selected := func() bool { return !m.drawerOpen.Get() && m.tab.Get() == idx }
			ink := func() s.Color {
				pal := m.pal.Get()
				if selected() {
					return pal.Color(app.TokenAccentHoney)
				}
				return pal.Color(app.TokenTextSecondary)
			}
			caption := t.Title()
			ui.Column().Role(ui.RoleTab).Checked(selected).Label(t.Title()).Style(
				s.Basis(0), s.Grow(1), s.MinWidth(0), s.Height(tabBarHeight), s.Gap(4),
				s.Align(s.Center), s.Justify(s.Center),
				s.Cursor(s.CursorPointer), mobileJellyRowMotion(),
			).OnClick(func() {
				if t == app.TabBots {
					m.inboxSession.Set("")
				}
				m.drawerOpen.Set(false)
				m.tab.Set(idx)
			}).Children(func() {
				ui.Show(selected, func() {
					ui.Box().Label("Active tab indicator").Style(
						s.Position(s.Absolute), s.Left(9), s.Right(9), s.Top(6), s.Bottom(6),
						s.Radius(mobileCornerControl),
						s.Background(func() s.Color {
							return m.pal.Get().Color(app.TokenAccentHoney).Alpha(0.14).Over(m.pal.Get().Color(app.TokenBgElevated))
						}),
					)
				})
				m.tabIcon(t, idx, ink, app.TokenBgSurface, tabIconSize, nil)
				ui.Text(caption).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(ink), s.SingleLine(true))
			})
		}
	})
}

// tabIcon draws the full-colour Jelly glyph of one destination in a square
// centred in the tile, with the unread counter in the corner no glyph reaches.
func (m *Model) tabIcon(tab app.Tab, idx int, ink func() s.Color, surface app.Token, size float32, fill func() s.Color) {
	inset := (size - tabIconSize) / 2
	icon := ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true))
	if fill != nil {
		icon.Style(s.Radius(size/4), s.Background(fill))
	}
	icon.Children(func() {
		m.jellyIconView(tabJellyIcon(tab), tabIconSize)
	})
	ui.Effect(func() { ink(); icon.Repaint() })
	icon.Children(func() {
		ui.DynamicOn(func() string { m.rev.Get(); return badgeLabel(m.ctl.TabItems()[idx].Badge) }, func(badge string) {
			if badge != "" {
				m.cooledBadge(badge, surface).Style(
					s.Position(s.Absolute), s.Top(inset-6), s.Left(inset+tabIconSize-tabIconClear),
				)
			}
		})
	})
}

// cooledBadge draws a subdued tint-and-shade counter badge with tabular digits,
// aligned with the desktop studio sidebar and rail badges. Its 18 DIP floor
// keeps a single digit a round counter and lines every count up on the same
// baseline in the corner of an icon, instead of letting a lone digit smear to
// the left.
func (m *Model) cooledBadge(label string, surface app.Token) ui.Element {
	pill := ui.Row().Label(label).Style(
		s.MinWidth(18), s.Height(18), s.Radius(9), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(m.cooledBadgeBg(surface)),
		s.BorderWidth(1), s.BorderColor(m.cooledBadgeBorder),
	)
	if len(label) <= 1 {
		pill.Style(s.Width(18))
	} else {
		pill.Style(s.Padding(0, 5))
	}
	pill.Children(func() {
		ui.Text(label).Style(
			s.FontSize(10), s.FontWeight(s.Semibold), s.FontFeatures("tnum"),
			s.SingleLine(true), s.NoWrap(true), s.TextColor(m.cooledBadgeInk),
		)
	})
	return pill
}

// badgeLabel renders a tab badge counter, empty when hidden.
func badgeLabel(count int64) string {
	switch {
	case count <= 0:
		return ""
	case count > app.BadgeLabelCap:
		return "99+"
	default:
		return strconv.FormatInt(count, 10)
	}
}

// tabIndex returns the bar position of a tab.
func tabIndex(tab app.Tab) int {
	for i, t := range app.TabValues() {
		if t == tab {
			return i
		}
	}
	return 0
}

// tabAt returns the tab at a bar position.
func tabAt(i int) app.Tab {
	tabs := app.TabValues()
	if i < 0 || i >= len(tabs) {
		return tabs[0]
	}
	return tabs[i]
}

// tabTitle returns the header title of a bar position.
func tabTitle(i int) string { return tabAt(i).Title() }

// hairline keeps vertical rhythm between sections without drawing a hard
// structural rule: distance and soft surface changes now do the grouping.
func (m *Model) hairline() {
	ui.Box().Style(s.Width(s.Fill), s.Height(8), s.NoShrink(true))
}

// sectionLabel names one group of content using space and quiet ink, with no
// bounding box or dividing rule.
func (m *Model) sectionLabel(text string) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(14, 16, 6, 16), s.Align(s.Center)).Children(func() {
		ui.Text(text).Style(
			s.FontSize(12), s.FontWeight(s.Semibold), s.LetterSpacing(0.3), s.SingleLine(true),
			s.TextColor(m.tok(app.TokenTextMuted)),
		)
	})
}

// emptyState draws the quiet placeholder of an empty screen.
func (m *Model) emptyState(title, detail string) {
	m.emptyJellyState("sparkles", title, detail, "", nil)
}
