package studio

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
)

// browserWindowWithClock mounts the Studio window on the Browser surface with a
// fake host and a clock the test moves, so a page can be left unlooked at for
// minutes in no time at all.
func browserWindowWithClock(t *testing.T) (*Model, *ui.Tester, *fakeBrowserHost, *movingClock) {
	t.Helper()
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	t.Cleanup(model.Close)
	clock := moveClock(model)
	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)
	host := &fakeBrowserHost{}
	model.SetBrowserHost(host)
	model.act(func() error { return model.shell.Deck().Activate(deck.TabBrowser) })
	tt.Frame()
	return model, tt, host, clock
}

// TestTheBrowserPanelMakesItsWebViewOnlyForAPage covers the lazy half of the
// panel: a window that never opened an address of the web holds no web view, and
// the view is made when the first one is opened.
func TestTheBrowserPanelMakesItsWebViewOnlyForAPage(t *testing.T) {
	ui.TakeTurn(t)
	model, tt, host, _ := browserWindowWithClock(t)
	tt.Frame()
	tt.Advance(100 * time.Millisecond)
	if len(host.views) != 0 {
		t.Errorf("the Browser surface made %d web views before an address was opened, want none", len(host.views))
	}
	model.browserSubmit("example.com")
	tt.Frame()
	if len(host.views) != 1 {
		t.Fatalf("opening an address made %d web views, want 1", len(host.views))
	}
	if host.view().destroys != 0 {
		t.Error("the panel destroyed the view it just made")
	}
}

// TestTheBrowserPanelReleasesAPageNothingHasShownForAWhile covers the idle half:
// a page the panel does not show for a while is released, which destroys its
// view and gives back the memory of the web content process behind it, while a
// page the panel shows is kept, and a page still loading is kept too.
func TestTheBrowserPanelReleasesAPageNothingHasShownForAWhile(t *testing.T) {
	ui.TakeTurn(t)
	model, tt, host, clock := browserWindowWithClock(t)
	model.browserSubmit("example.com")
	host.finish()
	tt.Frame()
	view := host.view()
	if view == nil {
		t.Fatal("opening an address made no web view")
	}

	// The panel shows the page: the sweep keeps it, however long it is open.
	clock.pass(time.Hour)
	tt.Frame()
	model.SweepIdle()
	if view.destroys != 0 {
		t.Fatalf("the page the panel shows was released after %v of being on screen", time.Hour)
	}

	// Another tab: nothing looks at the page any more, and it is kept for a
	// while, so a person who comes straight back finds it where they left it.
	click(t, tt, "Files")
	tt.Frame()
	clock.pass(browserIdleTimeout / 2)
	model.SweepIdle()
	if view.destroys != 0 {
		t.Fatalf("the page was released after %v off screen, want it kept for %v", browserIdleTimeout/2, browserIdleTimeout)
	}

	// Past the timeout: the view is stopped and destroyed, and the panel holds
	// no page.
	clock.pass(browserIdleTimeout)
	model.SweepIdle()
	if view.stops != 1 || view.destroys != 1 {
		t.Fatalf("the page released after %v off screen was stopped %d times and destroyed %d times, want once each", browserIdleTimeout, view.stops, view.destroys)
	}
	if model.web.view != nil {
		t.Error("the panel still holds the view it released")
	}
	if got := model.web.state.Address(); got != "" {
		t.Errorf("the panel still shows %q as its page", got)
	}
	// What the person followed is still in the address bar, so nothing is lost.
	if got := model.web.draft.Peek(); !strings.Contains(got, "example.com") {
		t.Errorf("the address bar holds %q, want the address the page was opened at", got)
	}
}

// TestTheBrowserPanelKeepsAPageOnItsWay covers the page that is still loading
// while the panel is off screen: it is the page the person asked for, and it
// may finish while they are away.
func TestTheBrowserPanelKeepsAPageOnItsWay(t *testing.T) {
	ui.TakeTurn(t)
	model, tt, host, clock := browserWindowWithClock(t)
	model.browserSubmit("example.com")
	tt.Frame()
	view := host.view()
	if view == nil || !model.web.state.Loading() {
		t.Fatal("the panel is not loading the address it was given")
	}
	click(t, tt, "Files")
	tt.Frame()
	clock.pass(browserIdleTimeout * 2)
	model.SweepIdle()
	if view.destroys != 0 {
		t.Fatal("a page on its way was released while it was still loading")
	}
	// Once it has loaded, off screen and past the timeout, it goes.
	host.finish()
	tt.Frame()
	clock.pass(browserIdleTimeout)
	model.SweepIdle()
	if view.destroys != 1 {
		t.Errorf("the loaded page off screen was destroyed %d times, want once", view.destroys)
	}
}

// TestTheBrowserPanelReleasesAPageWhenTheWindowGoesToTheBackground covers the
// window that is left in the background: it shows no page, so the page it holds
// is released like one behind another tab.
func TestTheBrowserPanelReleasesAPageWhenTheWindowGoesToTheBackground(t *testing.T) {
	ui.TakeTurn(t)
	model, tt, host, clock := browserWindowWithClock(t)
	model.browserSubmit("example.com")
	host.finish()
	tt.Frame()
	view := host.view()
	model.SetDormant(true)
	tt.Frame()
	clock.pass(browserIdleTimeout)
	model.SweepIdle()
	if view.destroys != 1 {
		t.Errorf("the page of a window in the background was destroyed %d times after %v, want once", view.destroys, browserIdleTimeout)
	}
	// A window that comes back opens the address again with a new view.
	model.SetDormant(false)
	tt.Frame()
	model.browserReload()
	tt.Frame()
	if len(host.views) != 2 {
		t.Fatalf("reloading the address made %d views in all, want the released page to open in a new one", len(host.views))
	}
	if got := host.view().loads; len(got) != 1 || !strings.Contains(got[0], "example.com") {
		t.Errorf("the new view loaded %q, want the address the released page was on", got)
	}
}
