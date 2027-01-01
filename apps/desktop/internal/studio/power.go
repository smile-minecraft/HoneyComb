package studio

import (
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
)

// browserIdleTimeout is how long the panel keeps a page the window has not
// shown. A page nothing looks at is memory the window does not need: past that
// time the panel releases its web view (Release) and the web content process
// behind it goes with it. Ninety seconds is long enough that a person switching
// to another surface and back finds the page it was on, and short enough that a
// window left open on a conversation holds no page of the web.
const browserIdleTimeout = 90 * time.Second

// SetDormant tells the model whether its window is in the background: hidden to
// the menu bar, minimized, or behind another application.
//
// A dormant window animates nothing. Nothing is painted while it sleeps and no
// one sees a repaint, so the stage asks for no animation frames and draws what
// it shows once, at the pose it stands in: an idle window of Studio paints zero
// frames a second, and a window in the background lays out and paints none at
// all until it comes back.
func (m *Model) SetDormant(on bool) {
	if m.dormant == on {
		return
	}
	m.dormant = on
	m.refresh()
}

// Dormant reports whether the window is in the background.
func (m *Model) Dormant() bool { return m.dormant }

// SweepIdle gives back what the window holds for something nothing looks at any
// more: the web view of a Browser panel that has not shown its page for
// browserIdleTimeout. The window's timer calls it while the window runs, whether
// or not it is in the background, and it does nothing when there is nothing to
// release.
func (m *Model) SweepIdle() {
	if m.browserReleaseIdle(m.now()) {
		m.refresh()
	}
}

// browserActive reports whether the panel has a page on screen: the deck shows
// the Browser tab, the deck is open and the window is not in the background. A
// panel that is not active holds a page nothing looks at.
func (m *Model) browserActive() bool {
	shell := m.read()
	return shell.Deck().Active() == deck.TabBrowser && !shell.DeckHidden() && !shell.Deck().Collapsed() && !m.Dormant()
}

// browserReleaseIdle releases the panel's web view when nothing has shown the
// page for browserIdleTimeout, and reports whether it released one.
//
// A page on its way is not idle: it may finish while the panel is off screen, and
// a page that is still loading is the one the user asked for. A project document
// the panel shows covers the page without closing it, so the page stays while
// the document is the thing on screen.
func (m *Model) browserReleaseIdle(now time.Time) bool {
	if m.web == nil || m.web.view == nil || m.web.document {
		return false
	}
	if m.web.state.Loading() {
		return false
	}
	if m.browserActive() {
		// The panel shows its page: the page is kept, and the time it has gone
		// unlooked at starts again from now.
		m.web.seen = now
		return false
	}
	if now.Sub(m.web.seen) < browserIdleTimeout {
		return false
	}
	m.releaseBrowserView()
	return true
}
