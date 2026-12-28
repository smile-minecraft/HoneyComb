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
	// as the broker stored it. Nil hides the new session sheet.
	CreateSession func(ctx context.Context, req app.CreateRequest) (client.Session, error)
	// SendMessage posts one plain text message of the operator to a session.
	// Nil hides the composer of the Agent tab.
	SendMessage func(ctx context.Context, req app.SendRequest) error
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
	accentDraft *accentInput
	ctl         *app.Controller
	opts        Options

	rev                                   *ui.Signal[uint64]
	tab                                   *ui.Signal[int]
	pal                                   *ui.Signal[*Palette]
	link                                  *ui.Signal[LinkState]
	notice                                *ui.Signal[string]
	sidebarQuery                          *ui.Signal[string]
	inboxQuery, inboxFilter, inboxSession *ui.Signal[string]
	openingChat                           bool
	pair                                  *pairing

	// newSession holds the fields of the new session sheet and composer the
	// line the operator is writing to the agent. Both live on the model, so a
	// repaint of the screen keeps what was typed.
	newSession *newSessionForm
	composer   *composer

	// hiveSelectedWork names the room the operator tapped on the hive map,
	// whether it carries a running bee or sits idle, so the info bar opens for
	// a task that has no bee yet.
	hiveSelectedWork *ui.Signal[string]
	// hiveLens is the projection lens of the 3D hex map: one of the four lenses
	// the desktop Studio offers, so the companion never shows a lesser map.
	hiveLens *ui.Signal[hiveLens]
	// deckPref is the operator's choice for the collapsible deck: 0 follows the
	// window width, 1 opens the deck and -1 closes it.
	deckPref *ui.Signal[int]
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
		inboxQuery:   ui.NewSignal(""), inboxFilter: ui.NewSignal("All"), inboxSession: ui.NewSignal(""),
		pair: newPairing(),

		newSession:       newSessionFormState(),
		composer:         newComposerState(),
		hiveSelectedWork: ui.NewSignal(""),
		hiveLens:         ui.NewSignal(hiveLensStatus),
		deckPref:         ui.NewSignal(0),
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
	m.pal.Set(paletteWithAccent(theme, m.Palette().accent))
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

// tabletTitleBarHeight is the 36 DIP title bar of the desktop Studio, which
// the tablet workspace wears instead of the taller phone header.
const tabletTitleBarHeight = 36

// stageHeaderHeight matches the stage header of the desktop Studio.
const stageHeaderHeight = 48

// sidebarWidth is the 248 DIP master column of the desktop Studio sidebar. The
// tablet workspace keeps it resident on every destination, so the sheet never
// jumps when the operator moves between them.
const sidebarWidth = 248

// deckWidth is the collapsible deck at the right edge of the sheet: the task
// deck of the desktop Studio in tablet measure.
const deckWidth = 268

// deckBreakpoint is the window width at which the deck opens by default, so a
// tablet in landscape shows the whole desktop workspace and a narrow one keeps
// the stage for the map.
const deckBreakpoint = 960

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
	tabBarHeight = 56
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
	// railIndicatorWidth and railIndicatorHeight size the mark that sits half
	// out of the left edge of the open rail slot.
	railIndicatorWidth  = 8
	railIndicatorHeight = 32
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
	if m.pending.Swap(false) {
		c.Post(m.bump)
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

	size := c.Size()
	isTablet := func() bool { return size.Get().Width >= tabletBreakpoint }

	ui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill), s.Font(mobileRoundedFontFamily),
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
	m.newSessionSheet()
}

// phoneWorkspace renders the single-column de-containerized phone body and the
// bottom tab bar. The Hive tab is the one exception: its 3D map fills the
// whole stage between the header and the tab bar, so it is never wrapped in a
// scrolling column that would shrink the canvas to the height of its content.
func (m *Model) phoneWorkspace() {
	ui.DynamicOn(m.tab.Get, func(i int) {
		if tabAt(i) == app.TabBots {
			m.phoneInbox()
			return
		}
		if tabAt(i) == app.TabHive {
			ui.Box().Label("Hive stage").Style(
				s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip),
			).Children(m.hiveView)
			return
		}
		ui.ScrollView().Label("Tab content").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, 20, 0)).Children(func() {
				switch tabAt(i) {
				case app.TabAgent:
					m.agentView()
				case app.TabUsage:
					m.usageView()
				}
			})
		})
	})
	m.agentComposer()
	m.tabBar()
}

// tabletWorkspace mirrors the desktop Studio: the 64 DIP project rail beside a
// Studio sheet with a rounded top left corner that holds the resident sidebar,
// the stage and the collapsible deck.
func (m *Model) tabletWorkspace() {
	ui.Row().Label("Tablet workspace").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
		m.tabletRail()
		ui.Row().Label("Tab content").Style(
			s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip),
			s.Radius(sheetCorner, 0, 0, 0),
			s.Background(m.tok(app.TokenBgCanvas)),
			s.BorderWidth(1, 0, 0, 1), s.BorderColor(m.tok(app.TokenBorderHairline)),
		).Children(func() {
			m.studioSidebar()
			ui.DynamicOn(m.tab.Get, func(i int) {
				switch tabAt(i) {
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

// deckOpen reports whether the collapsible deck is showing: the operator's
// choice wins and a fresh window follows its width.
func (m *Model) deckOpen(width float32) bool {
	switch m.deckPref.Get() {
	case 1:
		return true
	case -1:
		return false
	}
	return width >= deckBreakpoint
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

// railSlot is one destination of the project rail: a 40 DIP tile with the
// desktop Studio indicator bar at the window edge and an unread counter in the
// corner of the tile. It carries no caption under the tile.
func (m *Model) railSlot(label string, active func() bool, onClick func(), content func(), badge func() int64) {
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
		ui.Show(active, func() {
			ui.Box().Label("Active tab indicator").Style(
				s.Position(s.Absolute), s.Left(-4), s.Top((railSlotSize-railIndicatorHeight)/2),
				s.Width(railIndicatorWidth), s.Height(railIndicatorHeight), s.Radius(4),
				s.Background(m.tok(app.TokenAccentHoney)),
			)
		})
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
}

// railDivider is the short rule that separates the groups of the project rail.
func (m *Model) railDivider() {
	ui.Box().Style(
		s.Width(railDividerWidth), s.Height(railDividerHeight), s.NoShrink(true),
		s.Background(m.tok(app.TokenBorderDefault)),
	)
}

// railSettingsButton is the quiet control at the foot of the rail, where the
// desktop Studio keeps its settings entry: it opens the pairing sheet.
func (m *Model) railSettingsButton() {
	btn := ui.Row().Role(ui.RoleButton).Label("Settings").Style(
		s.Width(railSlotSize), s.Height(railSlotSize), s.NoShrink(true), s.Radius(railSlotRadius),
		s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), mobileJellyDiscMotion(),
	).OnClick(m.OpenPairing)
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

// tabletTitleBar is the 36 DIP desktop Studio title strip: the workspace name
// centred between two equal gutters, with the broker status and the compact
// window-level controls at the right. The phone keeps its own taller header,
// which names the open destination instead.
func (m *Model) tabletTitleBar() {
	ui.Row().Label("Title bar").Style(
		s.Width(s.Fill), s.Height(tabletTitleBarHeight), s.NoShrink(true), s.Align(s.Center),
		s.Padding(0, 12), s.Gap(8),
		s.Background(m.tok(app.TokenBgRail)),
	).Children(func() {
		ui.Box().Style(s.Grow(1), s.Basis(0), s.MinWidth(0))
		ui.Text("HoneyComb").Style(
			s.FontSize(13), s.FontWeight(s.Semibold), s.SingleLine(true), s.NoShrink(true),
			s.TextColor(m.tok(app.TokenTextSecondary)),
		)
		ui.Row().Style(
			s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(8), s.Align(s.Center), s.Justify(s.End),
		).Children(func() {
			// Usage already has a dedicated action beside the meters.
			ui.Show(func() bool {
				return tabAt(m.tab.Get()) != app.TabUsage && m.killState() == app.KillSwitchIdle
			}, func() {
				ui.Button("Halt").Label("Arm emergency halt").Style(
					s.Height(24), s.Padding(0, 10), s.Radius(mobileCornerPill), s.NoShrink(true),
					s.FontSize(12), s.FontWeight(s.Medium), mobileJellyTap(),
					s.TextColor(m.dangerInk), s.Background(m.tint(app.TokenSignalRed, 0.12)),
				).OnClick(m.armKillSwitch)
			})
			m.pairCompactButton()
		})
	})
}

// pairCompactButton is the title bar pairing control: a 24 DIP button that
// only shows while the companion is not connected to a broker.
func (m *Model) pairCompactButton() {
	if m.opts.Connect == nil {
		return
	}
	ui.Show(func() bool { return !m.link.Get().Online }, func() {
		ui.Button("Pair").Label("Pair with broker").Style(
			s.Height(24), s.Padding(0, 10), s.Radius(mobileCornerPill), s.NoShrink(true),
			s.FontSize(12), s.FontWeight(s.Medium), mobileJellyTap(),
			s.TextColor(m.tok(app.TokenTextPrimary)),
			s.Background(m.tok(app.TokenBgSurface)),
			s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
		).OnClick(m.OpenPairing)
	})
}

// studioSidebar is the resident 248 DIP Studio sidebar of the desktop: one
// column shared by every destination, so the sheet never jumps when the
// operator moves between them.
func (m *Model) studioSidebar() {
	ui.Column().Label("Sidebar").Style(
		s.Width(sidebarWidth), s.NoShrink(true), s.Height(s.Fill),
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
			Style(s.Grow(1), s.MinWidth(0), s.Height(32), s.FontSize(12), s.Radius(mobileCornerControl), s.Padding(0, 10))
	})
}

// sidebarChannels are the overview channels of the Studio sidebar: the hex map,
// the bots and the usage meters, each on a full-bleed 32 DIP row.
func (m *Model) sidebarChannels() {
	m.sidebarChannel(app.TabHive, "Hex Map", app.TabHive.Title(), 0)
	m.sidebarChannel(app.TabBots, "Bots", app.TabBots.Title(), m.ctl.TabItems()[tabIndex(app.TabBots)].Badge)
	m.sidebarChannel(app.TabAgent, "Agent", app.TabAgent.Title(), m.ctl.TabItems()[tabIndex(app.TabAgent)].Badge)
	m.sidebarChannel(app.TabUsage, "Usage", app.TabUsage.Title(), 0)
}

// sidebarChannel draws one overview channel: the line icon of the destination,
// its title and the unread counter, on a full-bleed row with no rounded box.
func (m *Model) sidebarChannel(tab app.Tab, title, label string, badge int64) {
	idx := tabIndex(tab)
	selected := func() bool { return m.tab.Get() == idx }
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
	).OnClick(func() { m.tab.Set(idx) })
	row.Children(func() {
		m.iconInk(tabIcon(tab), 18, ink)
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
	found := false
	for _, session := range agent.Sessions() {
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
	row := ui.Row().Role(ui.RoleButton).Label("Session "+title).Style(
		s.Margin(1, 8), s.Height(sidebarRowHeight), s.NoShrink(true), s.Padding(0, 10), s.Gap(8),
		s.Radius(mobileCornerControl), s.Align(s.Center), s.Cursor(s.CursorPointer), mobileJellyRowMotion(),
		s.Background(func() s.Color {
			if selected && tabAt(m.tab.Get()) == app.TabAgent {
				return m.selectionFill()
			}
			return s.Transparent
		}),
	).OnClick(func() {
		m.tab.Set(tabIndex(app.TabAgent))
		m.selectSession(session.ID)
	})
	row.Checked(func() bool { return selected && tabAt(m.tab.Get()) == app.TabAgent })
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

// sidebarBotRow is one single-line bot row of the Studio sidebar.
func (m *Model) sidebarBotRow(row app.BotRow) {
	id := row.Bot.ID
	el := ui.Row().Role(ui.RoleButton).Label("Bot "+row.Bot.Name).Style(
		s.Margin(1, 8), s.Height(sidebarRowHeight), s.NoShrink(true), s.Padding(0, 10), s.Gap(8),
		s.Radius(mobileCornerControl), s.Align(s.Center), s.Cursor(s.CursorPointer), mobileJellyRowMotion(),
		s.Background(func() s.Color {
			if row.Selected && tabAt(m.tab.Get()) == app.TabBots {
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
	el.Checked(func() bool { return row.Selected && tabAt(m.tab.Get()) == app.TabBots })
	el.Children(func() {
		ui.Box().Style(
			s.Width(7), s.Height(7), s.Radius(4), s.NoShrink(true),
			s.Background(m.tok(row.StatusToken)),
		)
		ui.Text(row.Bot.Name).Style(s.FontSize(13), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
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
				touchTarget(), s.Radius(mobileCornerPill), s.FontSize(13), s.FontWeight(s.Medium),
				s.TextColor(m.dangerInk), s.Background(m.tint(app.TokenSignalRed, 0.12)),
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
				s.Align(s.Center), s.Justify(s.Center), mobileJellyRowMotion(),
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
