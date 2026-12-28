package mobileui

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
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
	// GenUI carries the GenUI actions of the decision cards to the broker. Nil
	// releases the optimistic lock and says that no broker is paired.
	GenUI GenUISender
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
	ctl  *app.Controller
	opts Options

	rev    *ui.Signal[uint64]
	tab    *ui.Signal[int]
	pal    *ui.Signal[*Palette]
	link   *ui.Signal[LinkState]
	notice *ui.Signal[string]
	pair   *pairing

	// hiveSelectedWork names the room the operator tapped on the hive map,
	// whether it carries a running bee or sits idle, so the info bar opens for
	// a task that has no bee yet.
	hiveSelectedWork *ui.Signal[string]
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
		ctl:    ctl,
		opts:   opts,
		rev:    ui.NewSignal[uint64](0),
		tab:    ui.NewSignal(tabIndex(ctl.ActiveTab())),
		pal:    ui.NewSignal(NewPalette(ctl.Theme())),
		link:   ui.NewSignal(LinkState{Label: "Offline"}),
		notice: ui.NewSignal(""),
		pair:   newPairing(),

		hiveSelectedWork: ui.NewSignal(""),
		now:              opts.Now,
	}, nil
}

// Controller returns the controller the view renders.
func (m *Model) Controller() *app.Controller { return m.ctl }

// Changed tells the view that the controller changed. It is safe to call from
// any goroutine, for example from the event stream handler.
func (m *Model) Changed() {
	if post := m.post.Load(); post != nil {
		(*post)(m.bump)
		return
	}
	m.pending.Store(true)
	// The view may have mounted between the load and the store: hand the
	// pending refresh to it rather than leave it for the next change.
	if post := m.post.Load(); post != nil && m.pending.Swap(false) {
		(*post)(m.bump)
	}
}

// SetLink updates the connection status in the header. It is safe to call
// from any goroutine: the signal of the header is only written on the UI
// goroutine, once a frame can hold it.
func (m *Model) SetLink(state LinkState) {
	m.linkPending.Store(&state)
	if post := m.post.Load(); post != nil {
		(*post)(func() { m.link.Set(state) })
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
	m.pal.Set(NewPalette(theme))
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

// tabletTitleBarHeight is the desktop-aligned title strip of the tablet
// workspace: the 36 DIP title bar of the desktop Studio plus the room the 44
// DIP touch targets of the halt and pair controls need to stay reachable.
const tabletTitleBarHeight = 44

// stageHeaderHeight matches the stage header of the desktop Studio.
const stageHeaderHeight = 48

// sidebarWidth is the master column of the tablet workspace, aligned with the
// sidebar rhythm of the desktop Studio.
const sidebarWidth = 240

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
	tabBarHeight = 56
	// tabIndicatorWidth and tabIndicatorHeight size the mark above the open
	// destination on the phone bar.
	tabIndicatorWidth  = 32
	tabIndicatorHeight = 3
	// railWidth holds a centred icon tile with its caption and a counter
	// beside the split workspace of a tablet.
	railWidth = 76
	// railItemHeight fits the icon tile and the caption of a rail item.
	railItemHeight = 56 + 8
	// railTileSize is the tile a rail item fills behind its icon: the glyph
	// keeps the tabIconSize square centred in it.
	railTileSize = 40
	// railIndicatorWidth and railIndicatorHeight size the mark at the window
	// edge of the open destination on the rail.
	railIndicatorWidth  = 4
	railIndicatorHeight = 28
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
	if m.pending.Swap(false) {
		c.Post(m.bump)
	}
	ui.Watch(m.pal.Get, func(p, _ *Palette) {
		if p != nil {
			c.SetTheme(p.UITheme())
		}
	})
	ui.Watch(m.tab.Get, func(i, _ int) {
		tabs := app.TabValues()
		if i >= 0 && i < len(tabs) {
			_ = m.ctl.SelectTab(tabs[i])
		}
	})

	size := c.Size()
	isTablet := func() bool { return size.Get().Width >= tabletBreakpoint }

	ui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(m.tok(app.TokenBgCanvas)), s.TextColor(m.tok(app.TokenTextPrimary)),
	).Children(func() {
		// The phone keeps the taller header that names the open destination;
		// the tablet wears the compact desktop title bar instead.
		ui.DynamicOn(isTablet, func(tablet bool) {
			if tablet {
				m.tabletTitleBar()
				return
			}
			m.header()
		})
		// The second tap is always outside the first target, above scrolling content.
		ui.DynamicOn(m.killState, func(state app.KillSwitchState) {
			if state != app.KillSwitchIdle {
				m.killSwitch(state)
			}
		})
		m.noticeView()
		ui.DynamicOn(isTablet, func(tablet bool) {
			if tablet {
				m.tabletWorkspace()
				return
			}
			m.phoneWorkspace()
		})
	})
	m.pairingSheet()
}

// phoneWorkspace renders the single-column de-containerized phone body and the
// bottom tab bar. The Hive tab is the one exception: its 3D map fills the
// whole stage between the header and the tab bar, so it is never wrapped in a
// scrolling column that would shrink the canvas to the height of its content.
func (m *Model) phoneWorkspace() {
	ui.DynamicOn(m.tab.Get, func(i int) {
		if tabAt(i) == app.TabHive {
			ui.Box().Label("Hive stage").Style(
				s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip),
			).Children(m.hiveView)
			return
		}
		ui.ScrollView().Label("Tab content").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, 20, 0)).Children(func() {
				switch tabAt(i) {
				case app.TabBots:
					m.botsView()
				case app.TabAgent:
					m.agentView()
				case app.TabUsage:
					m.usageView()
				}
			})
		})
	})
	m.tabBar()
}

// tabletWorkspace mirrors the desktop Studio layout: a compact left rail on
// BgRail paired with a BgSidebar master column and BgCanvas detail stage.
func (m *Model) tabletWorkspace() {
	ui.Row().Label("Tablet workspace").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
		m.tabletRail()
		ui.Box().Label("Tab content").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
			ui.DynamicOn(m.tab.Get, func(i int) {
				switch tabAt(i) {
				case app.TabBots:
					m.botsTabletView()
				case app.TabHive:
					m.hiveTabletView()
				case app.TabAgent:
					m.agentTabletView()
				case app.TabUsage:
					m.usageTabletView()
				}
			})
		})
	})
}

// tabletRail renders the desktop-aligned left navigation rail on tablets. The
// rail names every destination under its icon, as the desktop studio sidebar
// does, tints the tile of the open one with honey and marks it at the window
// edge of the rail, so a destination reads without hovering it.
func (m *Model) tabletRail() {
	ui.Column().Role(ui.RoleTabList).Label("Destinations").Style(
		s.Width(railWidth), s.Height(s.Fill), s.NoShrink(true), s.Padding(8, 0), s.Gap(8), s.Align(s.Center),
		s.Background(m.tok(app.TokenBgRail)),
		s.BorderWidth(0, 1, 0, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		for i, tab := range app.TabValues() {
			idx := i
			t := tab
			selected := func() bool { return m.tab.Get() == idx }
			ink := func() s.Color {
				pal := m.pal.Get()
				if selected() {
					return pal.Color(app.TokenAccentHoney)
				}
				return pal.Color(app.TokenTextSecondary)
			}
			tile := func() s.Color {
				if selected() {
					pal := m.pal.Get()
					return pal.Color(app.TokenAccentHoney).Alpha(0.12).Over(pal.Color(app.TokenBgSurface))
				}
				return s.Transparent
			}
			ui.Column().Role(ui.RoleTab).Checked(selected).Label(t.Title()).Style(
				s.Width(s.Fill), s.Height(railItemHeight), s.NoShrink(true), s.Gap(4),
				s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
			).OnClick(func() { m.tab.Set(idx) }).Children(func() {
				ui.Show(selected, func() {
					ui.Box().Label("Active tab indicator").Style(
						s.Position(s.Absolute), s.Left(0), s.Top((railItemHeight-railIndicatorHeight)/2),
						s.Width(railIndicatorWidth), s.Height(railIndicatorHeight), s.Radius(2),
						s.Background(m.tok(app.TokenAccentHoney)),
					)
				})
				m.tabIcon(t, idx, ink, app.TokenBgRail, railTileSize, tile)
				ui.Text(t.Title()).Label("Rail caption "+t.Title()).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(ink), s.SingleLine(true))
			})
		}
		ui.Spacer()
		m.railStatusButton()
	})
}

// railStatusButton is the quiet control at the foot of the rail, where the
// desktop Studio keeps its settings entry: the broker link state, and the
// pairing sheet while the companion is not connected.
func (m *Model) railStatusButton() {
	ui.Column().Role(ui.RoleButton).Label("Rail status").Style(
		s.Width(railWidth-16), s.Height(44), s.NoShrink(true), s.Gap(2),
		s.Align(s.Center), s.Justify(s.Center), s.Radius(8),
		s.Cursor(s.CursorPointer),
	).OnClick(m.OpenPairing).Children(func() {
		ui.Box().Style(s.Width(8), s.Height(8), s.NoShrink(true), s.Radius(4), s.Background(func() s.Color {
			if m.link.Get().Online {
				return m.pal.Get().Color(app.TokenStatusSuccess)
			}
			return m.pal.Get().Color(app.TokenTextMuted)
		}))
		ui.Text(func() string {
			if m.link.Get().Online {
				return "Link"
			}
			return "Pair"
		}).Style(s.FontSize(10), s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(m.tok(app.TokenTextSecondary)))
	})
}

// tabletTitleBar is the desktop Studio title strip: the workspace name centred
// between two equal gutters, with the broker status and the window-level
// controls at the right. The phone keeps its own taller header, which names
// the open destination instead.
func (m *Model) tabletTitleBar() {
	ui.Row().Label("Title bar").Style(
		s.Width(s.Fill), s.Height(tabletTitleBarHeight), s.NoShrink(true), s.Align(s.Center),
		s.Padding(0, 12), s.Gap(8),
		s.Background(m.tok(app.TokenBgRail)),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		ui.Box().Style(s.Grow(1), s.Basis(0), s.MinWidth(0))
		ui.Text("HoneyComb").Style(
			s.FontSize(13), s.FontWeight(s.Semibold), s.SingleLine(true), s.NoShrink(true),
			s.TextColor(m.tok(app.TokenTextSecondary)),
		)
		ui.Row().Style(
			s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(8), s.Align(s.Center), s.Justify(s.End),
		).Children(func() {
			m.linkView()
			// Usage already has a dedicated action beside the meters.
			ui.Show(func() bool {
				return tabAt(m.tab.Get()) != app.TabUsage && m.killState() == app.KillSwitchIdle
			}, func() {
				ui.Button("Halt").Label("Arm emergency halt").Style(
					touchTarget(), s.FontSize(13), s.FontWeight(s.Medium),
					s.TextColor(m.dangerInk), s.Background(s.Transparent),
					s.BorderWidth(1), s.BorderColor(m.tint(app.TokenSignalRed, 0.20)),
				).OnClick(m.armKillSwitch)
			})
			m.pairButton()
		})
	})
}

// tabletSidebar is the master column of a tablet workspace: the desktop Studio
// sidebar surface with its hairline right edge, a scrolling list and the usage
// bar pinned to the bottom.
func (m *Model) tabletSidebar(list func()) {
	ui.Column().Label("Sidebar").Style(
		s.Width(sidebarWidth), s.NoShrink(true), s.Height(s.Fill),
		s.Background(m.tok(app.TokenBgSidebar)),
		s.BorderWidth(0, 1, 0, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		ui.ScrollView().Label("Sidebar list").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, 8, 0)).Children(list)
		})
		m.sidebarUsageBar()
	})
}

// sidebarUsageBar is the desktop Studio usage handle at the foot of the
// sidebar: how full the context window is and whether events are flowing. A
// tap opens the Usage tab.
func (m *Model) sidebarUsageBar() {
	ui.Column().Role(ui.RoleButton).Label("Usage bar").Style(
		s.Width(s.Fill), s.NoShrink(true), s.Padding(10, 16), s.Gap(8),
		s.Background(m.tok(app.TokenBgSurface)),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
		s.Cursor(s.CursorPointer),
	).OnClick(func() { m.tab.Set(tabIndex(app.TabUsage)) }).Children(func() {
		ui.Dynamic(func() {
			m.rev.Get()
			meter := m.ctl.Usage().Context()
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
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
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
					m.track(meter.Percent, meter.Fill, meter.Track)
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
		m.stageIcon(tab, 18)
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

// stageIcon draws the line icon of one destination at the head of a stage
// header, in the muted ink the desktop Studio uses for it.
func (m *Model) stageIcon(tab app.Tab, size float32) {
	draw := tabIcon(tab)
	if draw == nil {
		return
	}
	icon := ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true))
	icon.Draw(func(p *ui.Painter, r ui.Rect) {
		draw(p, r, m.pal.Peek().Color(app.TokenTextMuted))
	})
	ui.Effect(func() {
		m.pal.Get()
		icon.Repaint()
	})
}

// panelShadow is the desktop Studio shadow of a panel that floats above the
// window: a soft lift on the daylight theme and a deeper one on the dark.
func (m *Model) panelShadow() s.Attr {
	return s.Dynamic(func() s.Attr {
		pal := m.pal.Get()
		color := pal.Color(app.TokenTextPrimary).Alpha(0.16)
		if pal.Dark {
			color = pal.Color(app.TokenBgRail).Alpha(0.64)
		}
		return s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: color})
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
		s.Padding(0, 16), s.Gap(8), s.Background(m.tok(app.TokenBgRail)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		// The bar goes on under the status bar and the camera cutout: the
		// root of the window keeps the header itself below them.
		ui.Box().Style(s.Dynamic(func() s.Attr {
			return s.Of(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(s.Percent(100)),
				s.Height(safe.Get().Top), s.Background(m.tok(app.TokenBgRail)))
		}))
		ui.Text(func() string { return tabTitle(m.tab.Get()) }).Style(
			s.FontSize(16), s.FontWeight(s.Semibold), s.SingleLine(true), s.NoShrink(true),
		)
		m.linkView()
		// Usage already has a dedicated action beside the meters.
		ui.Show(func() bool {
			return tabAt(m.tab.Get()) != app.TabUsage && m.killState() == app.KillSwitchIdle
		}, func() {
			ui.Button("Halt").Label("Arm emergency halt").Style(
				touchTarget(), s.FontSize(13), s.FontWeight(s.Medium),
				s.TextColor(m.dangerInk), s.Background(s.Transparent),
				s.BorderWidth(1), s.BorderColor(m.tint(app.TokenSignalRed, 0.20)),
			).OnClick(m.armKillSwitch)
		})
		m.pairButton()
	})
}

// linkView shows the broker connection status in the header as one quiet
// line: the dot says whether events flow and the status ends in an ellipsis
// where the bar runs out of room, so even a long broker name leaves the
// controls beside it their full targets.
func (m *Model) linkView() {
	ui.Row().Label("Broker status").Style(s.Grow(1), s.MinWidth(0), s.Justify(s.End), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Box().Style(s.Width(7), s.Height(7), s.NoShrink(true), s.Radius(4), s.Background(func() s.Color {
			if m.link.Get().Online {
				return m.pal.Get().Color(app.TokenStatusSuccess)
			}
			return m.pal.Get().Color(app.TokenTextMuted)
		}))
		ui.Text(func() string { return m.link.Get().Label }).Style(
			s.FontSize(12), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok(app.TokenTextSecondary)),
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

// tabBar gives every destination an equal quarter of the bar, so the four
// targets stay the same width whatever a badge holds. The counter of a
// destination sits in the corner of its icon square that no stroke of the
// glyph reaches, so even 99+ covers no icon and moves neither the icon nor the
// title.
func (m *Model) tabBar() {
	safe := ui.Current().SafeArea()
	ui.Row().Role(ui.RoleTabList).Label("Destinations").Hidden(func() bool { return safe.Get().Bottom > 120 }).Style(
		s.Width(s.Fill), s.NoShrink(true), s.Background(m.tok(app.TokenBgRail)), s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		ui.Box().Style(s.Dynamic(func() s.Attr {
			return s.Of(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(s.Percent(100)), s.Height(safe.Get().Bottom), s.Background(m.tok(app.TokenBgRail)))
		}))
		for i, tab := range app.TabValues() {
			idx := i
			t := tab
			selected := func() bool { return m.tab.Get() == idx }
			ink := func() s.Color {
				pal := m.pal.Get()
				if selected() {
					return pal.Color(app.TokenAccentHoney)
				}
				return pal.Color(app.TokenTextSecondary)
			}
			ui.Column().Role(ui.RoleTab).Checked(selected).Label(t.Title()).Style(
				s.Basis(0), s.Grow(1), s.MinWidth(0), s.Height(tabBarHeight), s.Gap(4),
				s.Align(s.Center), s.Justify(s.Center),
			).OnClick(func() { m.tab.Set(idx) }).Children(func() {
				ui.Show(selected, func() {
					ui.Row().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Justify(s.Center)).Children(func() {
						ui.Box().Label("Active tab indicator").Style(
							s.Width(tabIndicatorWidth), s.Height(tabIndicatorHeight), s.Radius(2),
							s.Background(m.tok(app.TokenAccentHoney)),
						)
					})
				})
				m.tabIcon(t, idx, ink, app.TokenBgRail, tabIconSize, nil)
				ui.Text(t.Title()).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(ink), s.SingleLine(true))
			})
		}
	})
}

// tabIcon draws the line icon of one destination in a square tile of side
// size, with the unread counter of the destination in the corner of the icon
// square that no stroke of the glyph reaches. The glyph always fills the
// tabIconSize square centred in the tile, so a padded tile and a bare square
// draw the same icon. A nil fill leaves the tile bare, as the phone bar does.
func (m *Model) tabIcon(tab app.Tab, idx int, ink func() s.Color, surface app.Token, size float32, fill func() s.Color) {
	inset := (size - tabIconSize) / 2
	icon := ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true))
	if fill != nil {
		icon.Style(s.Radius(size/4), s.Background(fill))
	}
	draw := tabIcon(tab)
	icon.Draw(func(p *ui.Painter, r ui.Rect) {
		draw(p, ui.Rect{X: r.X + inset, Y: r.Y + inset, W: tabIconSize, H: tabIconSize}, ui.Untrack(ink))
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
	return ui.Text(label).Style(
		s.FontSize(10), s.FontWeight(s.Semibold), s.FontFeatures("tnum"),
		s.Padding(1, 3), s.MinWidth(18), s.TextAlign(s.Center),
		s.Radius(9), s.NoWrap(true), s.NoShrink(true),
		s.Background(m.cooledBadgeBg(surface)),
		s.BorderWidth(1), s.BorderColor(m.cooledBadgeBorder),
		s.TextColor(m.cooledBadgeInk),
	)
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

// hairline draws a full-width 1px structural divider.
func (m *Model) hairline() {
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(m.tok(app.TokenBorderHairline)))
}

// sectionLabel draws a desktop-aligned section heading inside edge-to-edge
// lists without wrapping items in redundant cards. The heading is one step
// above the meta text of the desktop studio and uses secondary ink rather than
// the muted ink of a caption, so a group reads before the rows under it.
func (m *Model) sectionLabel(text string) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(12, 16, 4, 16), s.Align(s.Center)).Children(func() {
		ui.Text(text).Style(
			s.FontSize(12), s.FontWeight(s.Semibold), s.LetterSpacing(0.4), s.SingleLine(true),
			s.TextColor(m.tok(app.TokenTextSecondary)),
		)
	})
}

// emptyState draws the quiet placeholder of an empty screen.
func (m *Model) emptyState(title, detail string) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(40, 24), s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(m.tok(app.TokenTextSecondary)))
		ui.Text(detail).Style(s.FontSize(13), s.LineHeight(1.45), s.TextAlign(s.Center), s.TextColor(m.tok(app.TokenTextMuted)))
	})
}
