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
)

// ErrNoController reports a Model built without a controller.
var ErrNoController = errors.New("mobileui: controller is required")

// DiffSource loads the unified diff text behind an approval card's diff link.
type DiffSource interface {
	FetchDiff(ctx context.Context, rawURL string) (string, error)
}

// Hooks are told about the operator's decisions, so the host can forward them
// to the broker. Every hook runs on the UI goroutine after the controller
// recorded the decision; a nil hook is skipped.
type Hooks struct {
	// OnDecision receives an approve or reject made on an approval card.
	OnDecision func(app.ApprovalDecision)
	// OnHalt is called once the kill switch was confirmed.
	OnHalt func()
	// OnResume is called once an engaged kill switch was released.
	OnResume func()
}

// Options configure a Model.
type Options struct {
	// Diffs loads diff text for the diff sheet. Nil shows the diff link only.
	Diffs DiffSource
	// Hooks receive the operator's decisions.
	Hooks Hooks
	// Async runs blocking work such as a diff download. Nil starts a
	// goroutine. Tests pass a function that runs the work in place.
	Async func(func())
	// Now is the clock the controller's kill switch runs on, which times the
	// repaint after its confirmation window. Nil uses time.Now.
	Now func() time.Time
	// Connect pairs the phone with a broker from the pairing sheet. Nil hides
	// the pairing controls, as for a host that paired from its command line.
	Connect func(PairRequest) error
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

	rev      *ui.Signal[uint64]
	tab      *ui.Signal[int]
	pal      *ui.Signal[*Palette]
	link     *ui.Signal[LinkState]
	notice   *ui.Signal[string]
	diffOpen *ui.Signal[bool]
	diff     *ui.Signal[*diffDoc]
	pair     *pairing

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
		ctl:      ctl,
		opts:     opts,
		rev:      ui.NewSignal[uint64](0),
		tab:      ui.NewSignal(tabIndex(ctl.ActiveTab())),
		pal:      ui.NewSignal(NewPalette(ctl.Theme())),
		link:     ui.NewSignal(LinkState{Label: "Offline"}),
		notice:   ui.NewSignal(""),
		diffOpen: ui.NewSignal(false),
		diff:     ui.NewSignal[*diffDoc](nil),
		pair:     newPairing(),
		now:      opts.Now,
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
// from any goroutine.
func (m *Model) SetLink(state LinkState) {
	m.onUI(func() { m.link.Set(state) })
}

// SetNotice shows a one-line notice under the header, or hides it when text
// is empty. It is safe to call from any goroutine.
func (m *Model) SetNotice(text string) {
	m.onUI(func() { m.notice.Set(text) })
}

// Notice returns the notice line the header shows, empty when it shows none.
func (m *Model) Notice() string { return m.notice.Peek() }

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

// bump re-reads the controller in every view that depends on it, and closes
// the diff sheet when the controller dropped it, as when the broker resolved
// the card on another device.
func (m *Model) bump() {
	m.rev.Set(m.rev.Peek() + 1)
	if m.diffOpen.Peek() && !m.ctl.Approvals().Sheet().Open {
		m.diffOpen.Set(false)
	}
}

// tok binds a colour attribute to a semantic token of the active palette.
func (m *Model) tok(token app.Token) func() s.Color {
	return func() s.Color { return m.pal.Get().Color(token) }
}

// View is the window content: the header, the screen of the selected tab, the
// bottom tab bar and the diff sheet above them.
func (m *Model) View() {
	c := ui.Current()
	post := c.Post
	m.post.Store(&post)
	m.after = c.After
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
	ui.Watch(m.diffOpen.Get, func(open, _ bool) {
		if !open {
			m.ctl.Approvals().CloseDiff()
		}
	})

	ui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(m.tok(app.TokenBgCanvas)), s.TextColor(m.tok(app.TokenTextPrimary)),
	).Children(func() {
		ui.DynamicOn(func() headerKey {
			return headerKey{tab: m.tab.Get(), pal: m.pal.Get()}
		}, func(k headerKey) {
			mobile.TopBar(mobile.TopBarOptions{
				Title:      tabTitle(k.tab),
				Background: k.pal.Color(app.TokenBgRail),
				Trailing:   m.linkView,
			})
		})
		m.noticeView()
		ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(12, 16, 24, 16), s.Gap(12)).Children(func() {
				ui.DynamicOn(m.tab.Get, func(i int) {
					switch tabAt(i) {
					case app.TabBots:
						m.botsView()
					case app.TabHive:
						m.hiveView()
					case app.TabApprovals:
						m.approvalsView()
					case app.TabUsage:
						m.usageView()
					}
				})
			})
		})
		m.tabBar()
	})
	m.diffSheet()
	m.pairingSheet()
}

// headerKey remakes the header when the tab or the theme changes.
type headerKey struct {
	tab int
	pal *Palette
}

// linkView shows the broker connection status in the header.
func (m *Model) linkView() {
	ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Padding(0, 12)).Children(func() {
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
		ui.Text(detail).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextMuted)))
	})
}
