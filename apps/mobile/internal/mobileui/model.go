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
	"github.com/egoist/mygo/ui/mobile"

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
	ctl  *app.Controller
	opts Options

	rev    *ui.Signal[uint64]
	tab    *ui.Signal[int]
	pal    *ui.Signal[*Palette]
	link   *ui.Signal[LinkState]
	notice *ui.Signal[string]
	pair   *pairing

	// newSession holds the fields of the new session sheet and composer the
	// line the operator is writing to the agent. Both live on the model, so a
	// repaint of the screen keeps what was typed.
	newSession *newSessionForm
	composer   *composer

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

		newSession: newSessionFormState(),
		composer:   newComposerState(),
		now:        opts.Now,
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

// View is the window content: the header, the screen of the selected tab, the
// bottom tab bar and the pairing sheet above them.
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

	ui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(m.tok(app.TokenBgCanvas)), s.TextColor(m.tok(app.TokenTextPrimary)),
	).Children(func() {
		m.header()
		m.noticeView()
		ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(12, 16, 24, 16), s.Gap(12)).Children(func() {
				ui.DynamicOn(m.tab.Get, func(i int) {
					switch tabAt(i) {
					case app.TabBots:
						m.botsView()
					case app.TabHive:
						m.hiveView()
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
	})
	m.pairingSheet()
	m.newSessionSheet()
}

// headerHeight leaves room around the 44 DIP pair button.
const headerHeight = 56

// header shows the title of the tab and the broker connection. The title
// starts at the left edge of the content, because centred between the ends of
// the bar it would sit beside the middle of the screen, and the connection
// text would push it further with every state.
func (m *Model) header() {
	safe := ui.Current().SafeArea()
	ui.Row().Style(
		s.Width(s.Fill), s.Height(headerHeight), s.NoShrink(true), s.Align(s.Center),
		s.Padding(0, 16), s.Gap(12), s.Background(m.tok(app.TokenBgRail)),
	).Children(func() {
		// The bar goes on under the status bar and the camera cutout: the
		// root of the window keeps the header itself below them.
		ui.Box().Style(s.Dynamic(func() s.Attr {
			return s.Of(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(s.Percent(100)),
				s.Height(safe.Get().Top), s.Background(m.tok(app.TokenBgRail)))
		}))
		ui.Text(func() string { return tabTitle(m.tab.Get()) }).Style(
			s.FontSize(20), s.FontWeight(s.Semibold), s.MaxLines(1), s.Grow(1),
		)
		m.linkView()
	})
}

// linkView shows the broker connection status in the header.
func (m *Model) linkView() {
	ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(func() s.Color {
			if m.link.Get().Online {
				return m.pal.Get().Color(app.TokenStatusSuccess)
			}
			return m.pal.Get().Color(app.TokenTextMuted)
		}))
		ui.Text(func() string { return m.link.Get().Label }).Style(
			s.FontSize(12), s.NoWrap(true), s.TextColor(m.tok(app.TokenTextSecondary)),
		)
		m.pairButton()
	})
}

// noticeView shows the last stream notice, when there is one.
func (m *Model) noticeView() {
	ui.Show(func() bool { return m.notice.Get() != "" }, func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(8, 16), s.Gap(8),
			s.Background(m.tok(app.TokenBgElevated)),
			s.BorderColor(m.tok(app.TokenBorderHairline)), s.BorderWidth(0, 0, 1, 0),
		).Children(func() {
			ui.Text(m.notice).Style(s.FontSize(12), s.Grow(1), s.TextColor(m.tok(app.TokenSignalRed)))
			ui.Button("Dismiss").OnClick(func() { m.notice.Set("") })
		})
	})
}

// tabBar shows the bottom tab bar. It is made anew when a badge changes,
// because a bar button takes its badge when it is made.
func (m *Model) tabBar() {
	ui.DynamicOn(func() string {
		m.rev.Get()
		key := ""
		for _, item := range m.ctl.TabItems() {
			key += badgeLabel(item.Badge) + "|"
		}
		return key
	}, func(string) {
		items := m.ctl.TabItems()
		buttons := make([]mobile.BarButton, 0, len(items))
		for _, item := range items {
			buttons = append(buttons, mobile.BarButton{
				Label: item.Title,
				Icon:  tabIcon(item.Tab),
				Badge: badgeLabel(item.Badge),
			})
		}
		mobile.BottomBar(m.tab, buttons...)
	})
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

// card draws the shared surface of a card.
func (m *Model) card() ui.Element {
	return ui.Column().Style(
		s.Width(s.Fill), s.Padding(14), s.Gap(8), s.Radius(12),
		s.Background(m.tok(app.TokenBgSurface)),
		s.BorderWidth(1), s.BorderColor(m.tok(app.TokenBorderDefault)),
	)
}

// sectionLabel draws a small uppercase-free section header.
func (m *Model) sectionLabel(text string) {
	ui.Text(text).Style(
		s.FontSize(12), s.FontWeight(s.Semibold), s.LetterSpacing(0.4),
		s.TextColor(m.tok(app.TokenTextMuted)),
	)
}

// emptyState draws the quiet placeholder of an empty screen.
func (m *Model) emptyState(title, detail string) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(32, 8), s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Text(title).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(m.tok(app.TokenTextSecondary)))
		ui.Text(detail).Style(s.FontSize(13), s.TextAlign(s.Center), s.TextColor(m.tok(app.TokenTextMuted)))
	})
}
