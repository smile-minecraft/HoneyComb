package studio

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/browser"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
)

// fakeBrowserHost makes the Browser panel's web views in a test. Its view
// records what the panel asks of it, and reports back what a page reports.
type fakeBrowserHost struct {
	hooks browser.Hooks
	views []*fakeBrowserView
	err   error
	// clears counts the times the panel cleared its browsing data.
	clears int
}

// NewView makes the view the panel drives, or the error a window without a
// system web view returns.
func (h *fakeBrowserHost) NewView(hooks browser.Hooks) (browser.View, error) {
	if h.err != nil {
		return nil, h.err
	}
	h.hooks = hooks
	view := &fakeBrowserView{native: &ui.TestWebView{}}
	h.views = append(h.views, view)
	return view, nil
}

// OpenExternal opens an address in the system browser, which in a test is
// nothing to do: the panel opens it through its context.
func (h *fakeBrowserHost) OpenExternal(string) error { return nil }

// ClearBrowsingData counts the times the panel clears the data of its pages.
func (h *fakeBrowserHost) ClearBrowsingData() error {
	h.clears++
	return nil
}

// view is the view the panel drives.
func (h *fakeBrowserHost) view() *fakeBrowserView {
	if len(h.views) == 0 {
		return nil
	}
	return h.views[len(h.views)-1]
}

// finish reports the page the panel loaded as loaded.
func (h *fakeBrowserHost) finish() {
	if v := h.view(); v != nil {
		v.loading = false
	}
	h.hooks.Finished()
}

// fail reports the page the panel loaded as failed.
func (h *fakeBrowserHost) fail(address, detail string) {
	if v := h.view(); v != nil {
		v.loading = false
	}
	h.hooks.Failed(address, detail)
}

// title reports the page's own title.
func (h *fakeBrowserHost) title(title string) { h.hooks.Title(title) }

// navigate reports a top-level navigation the page asked for, as a click on a
// link does.
func (h *fakeBrowserHost) navigate(address string) bool {
	if !h.hooks.Navigate(address) {
		return false
	}
	h.hooks.Address(address)
	return true
}

// openWindow reports a window.open() or a click on a target="_blank" link.
func (h *fakeBrowserHost) openWindow(address string) bool { return h.hooks.OpenWindow(address) }

// download reports a download the page started.
func (h *fakeBrowserHost) download(name string) bool { return h.hooks.Download(name) }

// fakeBrowserView is the panel's web view in a test.
type fakeBrowserView struct {
	native     *ui.TestWebView
	loads      []string
	backs      int
	forwards   int
	reloads    int
	stops      int
	destroys   int
	canBack    bool
	canForward bool
	url        string
	loading    bool
	zoom       float64
}

func (v *fakeBrowserView) Native() ui.NativeWebView { return v.native }

func (v *fakeBrowserView) Load(address string) error {
	v.loads = append(v.loads, address)
	v.url = address
	v.loading = true
	return nil
}

func (v *fakeBrowserView) Back()    { v.backs++; v.loading = false }
func (v *fakeBrowserView) Forward() { v.forwards++; v.loading = false }
func (v *fakeBrowserView) Reload()  { v.reloads++; v.loading = true }
func (v *fakeBrowserView) Stop()    { v.stops++; v.loading = false }

func (v *fakeBrowserView) CanGoBack() bool        { return v.canBack }
func (v *fakeBrowserView) CanGoForward() bool     { return v.canForward }
func (v *fakeBrowserView) URL() string            { return v.url }
func (v *fakeBrowserView) IsLoading() bool        { return v.loading }
func (v *fakeBrowserView) SetZoom(factor float64) { v.zoom = factor }
func (v *fakeBrowserView) Destroy()               { v.destroys++ }

// openBrowserPanel mounts the Studio window with a fake host and shows the
// Browser surface.
func openBrowserPanel(t *testing.T) (*Model, *ui.Tester, *fakeBrowserHost) {
	t.Helper()
	host := &fakeBrowserHost{}
	model, tt := openBrowserPanelWith(t, host)
	return model, tt, host
}

// openBrowserPanelWith mounts the Studio window on the Browser surface with the
// host a test hands it.
func openBrowserPanelWith(t *testing.T, host *fakeBrowserHost) (*Model, *ui.Tester) {
	t.Helper()
	model, tt := newTestWindow(t)
	model.SetBrowserHost(host)
	model.act(func() error { return model.shell.Deck().Activate(deck.TabBrowser) })
	tt.Frame()
	if got := model.shell.Deck().Active(); got != deck.TabBrowser {
		t.Fatalf("active deck tab = %q, want the browser", got)
	}
	return model, tt
}

// syncBrowserHistory reports a change of the page history the way the panel
// learns of one: it records what the page can reach, then updates the window so
// the toolbar offers the new history on the next frame.
func syncBrowserHistory(model *Model) {
	model.browserSyncHistory()
	model.refresh()
}

// webPagePoint is a point inside the web view the panel shows.
func webPagePoint(t *testing.T, tt *ui.Tester) ui.Point {
	t.Helper()
	box, ok := tt.Find("Web page")
	if !ok {
		t.Fatalf("the web view is not on the screen (texts %q)", tt.Texts())
	}
	return ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2}
}

// pageAreaPoint is a point inside the area the panel shows a page in, whether
// or not a view stands there.
func pageAreaPoint(t *testing.T, tt *ui.Tester) ui.Point {
	t.Helper()
	box, ok := tt.Find("Browser page")
	if !ok {
		t.Fatalf("the page area is not on the screen (texts %q)", tt.Texts())
	}
	return ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2}
}

func TestBrowserPanelOpensAWebAddressAndKeepsItsPageAcrossTabs(t *testing.T) {
	model, tt, host := openBrowserPanel(t)

	model.browserSubmit("example.com")
	tt.Frame()
	if len(host.views) != 1 {
		t.Fatalf("views made = %d, want 1", len(host.views))
	}
	view := host.view()
	if len(view.loads) != 1 || view.loads[0] != "https://example.com" {
		t.Fatalf("loads = %q, want https://example.com", view.loads)
	}
	if got := model.web.draft.Peek(); got != "https://example.com" {
		t.Errorf("address bar = %q, want the address opened", got)
	}
	if !tt.HasText("Loading example.com...") {
		t.Errorf("loading line is missing (texts %q)", tt.Texts())
	}
	host.title("Example Domain")
	host.finish()
	tt.Frame()
	if tt.HasText("Loading example.com...") {
		t.Error("loading line stays after the page loaded")
	}
	if !tt.HasText("Example Domain") {
		t.Errorf("page title is missing (texts %q)", tt.Texts())
	}
	point := webPagePoint(t, tt)
	if got := tt.WebViewAt(point); got != ui.NativeWebView(view.native) {
		t.Fatalf("web view at the page = %v, want the panel's view", got)
	}

	// Another deck tab hides the page, and coming back shows the same page.
	click(t, tt, "Files")
	tt.Frame()
	if got := tt.WebViewAt(point); got != nil {
		t.Errorf("web view at the page = %v, want it hidden on another tab", got)
	}
	click(t, tt, "Browser")
	tt.Frame()
	if got := tt.WebViewAt(point); got != ui.NativeWebView(view.native) {
		t.Fatalf("web view at the page after coming back = %v, want the panel's view", got)
	}
	if len(host.views) != 1 || len(view.loads) != 1 {
		t.Errorf("views = %d, loads = %q, want the same view, loaded once", len(host.views), view.loads)
	}
}

func TestBrowserPanelHidesThePageWhenTheDeckCollapses(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	host.finish()
	tt.Frame()
	point := webPagePoint(t, tt)
	if tt.WebViewAt(point) == nil {
		t.Fatal("web view at the page = nil, want it shown")
	}
	click(t, tt, "Deck")
	tt.Frame()
	if got := tt.WebViewAt(point); got != nil {
		t.Errorf("web view at the page = %v, want it hidden with the deck", got)
	}
	click(t, tt, "Deck")
	tt.Frame()
	if got := tt.WebViewAt(point); got == nil {
		t.Error("web view at the page = nil after the deck came back")
	}
}

// TestBrowserPanelHidesThePageUnderAnOverlay covers the drawers and dialogs
// that open over the deck: where one stands, the page does not show and does
// not take the pointer.
func TestBrowserPanelHidesThePageUnderAnOverlay(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	host.finish()
	tt.Frame()
	page, ok := tt.Find("Browser page")
	if !ok {
		t.Fatalf("the page area is not on the screen (texts %q)", tt.Texts())
	}
	click(t, tt, "Notifications")
	tt.Frame()
	notes, ok := tt.Find("Notification center")
	if !ok || notes.X+notes.W > page.X || tt.WebViewAt(notes.Center()) != nil {
		t.Fatalf("notification panel should sit beside the bell: %+v", notes)
	}
	click(t, tt, "Notifications")
	click(t, tt, "Settings")
	tt.Frame()
	panel, ok := tt.Find("Settings body")
	if !ok {
		t.Fatalf("settings body not found (texts %q)", tt.Texts())
	}
	overlap, ok := overlapCenter(page, panel)
	if !ok {
		t.Fatalf("the settings panel %+v does not overlap the browser page %+v", panel, page)
	}
	if got := tt.WebViewAt(overlap); got != nil {
		t.Errorf("web view under settings = %v, want it covered", got)
	}
}

// overlapCenter returns a point inside both boxes.
func overlapCenter(a, b ui.Rect) (ui.Point, bool) {
	left := a.X
	if b.X > left {
		left = b.X
	}
	top := a.Y
	if b.Y > top {
		top = b.Y
	}
	right := a.X + a.W
	if b.X+b.W < right {
		right = b.X + b.W
	}
	bottom := a.Y + a.H
	if b.Y+b.H < bottom {
		bottom = b.Y + b.H
	}
	if right <= left || bottom <= top {
		return ui.Point{}, false
	}
	return ui.Point{X: (left + right) / 2, Y: (top + bottom) / 2}, true
}

func TestBrowserPanelStopsAndReloadsThePage(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	tt.Frame()
	if !tt.HasText("Stop loading") {
		t.Errorf("the loading page shows no Stop control (texts %q)", tt.Texts())
	}
	click(t, tt, "Stop loading")
	tt.Frame()
	view := host.view()
	if view.stops != 1 {
		t.Errorf("stops = %d, want 1", view.stops)
	}
	if model.web.state.Loading() {
		t.Error("the page is still loading after Stop")
	}
	if !tt.HasText("Reload") {
		t.Errorf("the stopped page shows no Reload control (texts %q)", tt.Texts())
	}
	click(t, tt, "Reload")
	if view.reloads != 1 {
		t.Errorf("reloads = %d, want 1", view.reloads)
	}
	if !model.web.state.Loading() {
		t.Error("the reloading page is not loading")
	}
}

// TestBrowserPanelIgnoresTheLoadItStopped keeps a cancelled load from being
// reported as a page that failed.
func TestBrowserPanelIgnoresTheLoadItStopped(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	tt.Frame()
	click(t, tt, "Stop loading")
	host.fail("https://example.com", "cancelled")
	tt.Frame()
	if tt.HasText("Page did not load") {
		t.Errorf("a stopped load is reported as a failure (texts %q)", tt.Texts())
	}
}

func TestBrowserPanelShowsWhyAPageDidNotLoadAndTriesAgain(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	host.fail("https://example.com", "the host did not answer")
	tt.Frame()
	if !tt.HasText("Page did not load") {
		t.Errorf("failure card is missing (texts %q)", tt.Texts())
	}
	if !tt.HasText("https://example.com did not load: the host did not answer") {
		t.Errorf("failure sentence is missing (texts %q)", tt.Texts())
	}
	if tt.WebViewAt(pageAreaPoint(t, tt)) != nil {
		t.Error("the web view shows over the failure card")
	}
	click(t, tt, "Try again")
	if got := host.view().loads; len(got) != 2 || got[1] != "https://example.com" {
		t.Errorf("loads after Try again = %q, want the address again", got)
	}
}

func TestBrowserPanelRefusesEverySchemeButTheWeb(t *testing.T) {
	for _, tc := range []struct {
		address string
		want    string
	}{
		{"file:///etc/passwd", "file: is blocked"},
		{"javascript:alert(1)", "javascript: is blocked"},
		{"data:text/html,<h1>hi</h1>", "data: is blocked"},
		{"honeycomb://session/1", "honeycomb: is blocked"},
	} {
		model, tt, host := openBrowserPanel(t)
		model.browserSubmit(tc.address)
		tt.Frame()
		if !tt.HasText("Address blocked") {
			t.Errorf("%q: refusal card is missing (texts %q)", tc.address, tt.Texts())
		}
		if !tt.HasText(tc.want) {
			t.Errorf("%q: refusal = %q, want %q shown", tc.address, tt.Texts(), tc.want)
		}
		if len(host.views) != 0 {
			t.Errorf("%q: views made = %d, want none", tc.address, len(host.views))
		}
	}
}

// TestBrowserPanelRefusesANavigationThePageAskedFor covers a link, a script
// and a redirect: the page asks, the panel decides.
func TestBrowserPanelRefusesANavigationThePageAskedFor(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	host.finish()
	tt.Frame()
	if host.navigate("file:///etc/passwd") {
		t.Fatal("a navigation to a local file was allowed")
	}
	tt.Frame()
	if !tt.HasText("Address blocked") || !tt.HasText("file: is blocked") {
		t.Errorf("refusal of a link to a local file is missing (texts %q)", tt.Texts())
	}
	if !host.navigate("https://example.com/other") {
		t.Fatal("a navigation to a web page was refused")
	}
	tt.Frame()
	if got := model.web.state.Address(); got != "https://example.com/other" {
		t.Errorf("address = %q, want the page navigated to", got)
	}
	if got := model.web.draft.Peek(); got != "https://example.com/other" {
		t.Errorf("address bar = %q, want it following the page", got)
	}
}

func TestBrowserPanelOpensANewWindowInThePanel(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	host.finish()
	tt.Frame()
	if !host.openWindow("https://example.com/next") {
		t.Fatal("a window.open() of a web page was not taken by the panel")
	}
	tt.Frame()
	if len(host.views) != 1 {
		t.Errorf("views = %d, want one: the new window opens in the panel", len(host.views))
	}
	if got := host.view().loads; len(got) != 2 || got[1] != "https://example.com/next" {
		t.Errorf("loads = %q, want the new address in the panel", got)
	}
	if host.openWindow("file:///etc/passwd") {
		t.Fatal("a window.open() of a local file was taken")
	}
	tt.Frame()
	if !tt.HasText("Address blocked") {
		t.Errorf("refusal of a window.open() to a local file is missing (texts %q)", tt.Texts())
	}
}

func TestBrowserPanelStopsDownloadsAndSaysSo(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	host.finish()
	tt.Frame()
	if host.download("report.pdf") {
		t.Fatal("a download was allowed")
	}
	tt.Frame()
	if !tt.HasText("Download blocked: report.pdf. The browser panel keeps downloads off; use the system browser for that file.") {
		t.Errorf("download notice is missing (texts %q)", tt.Texts())
	}
}

func TestBrowserPanelShowsNoSystemWebViewWhenTheWindowHasNone(t *testing.T) {
	host := &fakeBrowserHost{err: errors.New("no WebView2 runtime on this machine")}
	model, tt := openBrowserPanelWith(t, host)
	model.browserSubmit("example.com")
	tt.Frame()
	if !tt.HasText("No system web view") {
		t.Errorf("unavailable card is missing (texts %q)", tt.Texts())
	}
	if !tt.HasText(strings.TrimSpace("no WebView2 runtime on this machine")) && !containsText(tt.Texts(), "no WebView2 runtime on this machine") {
		t.Errorf("what the window said is missing (texts %q)", tt.Texts())
	}
	if !tt.HasText("Open in system browser") {
		t.Errorf("no way to open the address elsewhere (texts %q)", tt.Texts())
	}
}

// containsText reports whether one of the texts holds want.
func containsText(texts []string, want string) bool {
	for _, text := range texts {
		if strings.Contains(text, want) {
			return true
		}
	}
	return false
}

func TestBrowserPanelOpensTheAddressInTheSystemBrowser(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	host.finish()
	tt.Frame()
	click(t, tt, "Open in system browser")
	if got := tt.OpenedURLs(); len(got) != 1 || got[0] != "https://example.com" {
		t.Errorf("opened = %q, want https://example.com", got)
	}
}

func TestBrowserPanelSelectsTheWholeAddressOnFocus(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	host.finish()
	tt.Frame()
	if err := tt.Focus("Address"); err != nil {
		t.Fatalf("Focus(Address): %v", err)
	}
	tt.Type("x")
	tt.Frame()
	if got := model.web.draft.Peek(); got != "x" {
		t.Errorf("address bar after typing = %q, want the whole address replaced", got)
	}
}

func TestBrowserPanelToolbarStaysOnOneLineInANarrowWindow(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	host.finish()
	tt.Resize(900, 700)
	tt.Frame()
	body, ok := tt.Find("Browser body")
	if !ok {
		t.Fatalf("the panel body is not on the screen (texts %q)", tt.Texts())
	}
	controls := []string{"Back", "Forward", "Reload", "Address", "Open in system browser"}
	left := float32(0)
	for i, name := range controls {
		box, ok := tt.Find(name)
		if !ok {
			t.Fatalf("%s is not on the screen (texts %q)", name, tt.Texts())
		}
		if box.X < body.X-0.5 || box.X+box.W > body.X+body.W+0.5 {
			t.Errorf("%s spans %.0f..%.0f, outside the panel at %.0f..%.0f", name, box.X, box.X+box.W, body.X, body.X+body.W)
		}
		if box.W <= 0 {
			t.Errorf("%s has no width", name)
		}
		if i > 0 && box.X < left {
			t.Errorf("%s starts at %.0f, inside the control before it at %.0f", name, box.X, left)
		}
		if i > 0 {
			first, _ := tt.Find(controls[0])
			if dy := (box.Y + box.H/2) - (first.Y + first.H/2); dy > 8 || dy < -8 {
				t.Errorf("%s is %.0f px off the line of the toolbar", name, dy)
			}
		}
		left = box.X + box.W
	}
}

func TestBrowserPanelGoesBackAndForward(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	host.finish()
	tt.Frame()
	view := host.view()
	view.canBack, view.canForward = true, true
	syncBrowserHistory(model)
	tt.Frame()
	click(t, tt, "Back")
	if view.backs != 1 {
		t.Errorf("backs = %d, want 1", view.backs)
	}
	click(t, tt, "Forward")
	if view.forwards != 1 {
		t.Errorf("forwards = %d, want 1", view.forwards)
	}
}

// TestBrowserPanelHistoryButtonsFollowThePageHistory checks the toolbar offers
// only the history the page can reach: with nothing before or after the page
// both buttons are disabled and a press does nothing, and each one comes on as
// the page gains a step in its direction.
func TestBrowserPanelHistoryButtonsFollowThePageHistory(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	host.finish()
	tt.Frame()
	view := host.view()
	disabled := func(name string) bool {
		t.Helper()
		info, ok := tt.AccessNamed(name)
		if !ok {
			t.Fatalf("%s is not on the screen (texts %q)", name, tt.Texts())
		}
		return info.Disabled
	}
	if !disabled("Back") || !disabled("Forward") {
		t.Fatal("the history buttons can be pressed on the first page the panel opens")
	}
	_ = tt.Click("Back")
	_ = tt.Click("Forward")
	tt.Frame()
	if view.backs != 0 || view.forwards != 0 {
		t.Fatalf("backs = %d, forwards = %d, want no press to reach a page with no history", view.backs, view.forwards)
	}

	view.canBack = true
	syncBrowserHistory(model)
	tt.Frame()
	if disabled("Back") {
		t.Error("Back stays disabled with a page before this one")
	}
	if !disabled("Forward") {
		t.Error("Forward came on with nothing after this page")
	}

	view.canForward = true
	syncBrowserHistory(model)
	tt.Frame()
	if disabled("Forward") {
		t.Error("Forward stays disabled with a page after this one")
	}
	click(t, tt, "Forward")
	if view.forwards != 1 {
		t.Errorf("forwards = %d, want 1", view.forwards)
	}
}

func TestBrowserPanelKeepsThePreviewForProjectDocuments(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("README.md")
	tt.Frame()
	if len(host.views) != 0 {
		t.Errorf("views = %d, want none: a project file is no web page", len(host.views))
	}
	if model.ws.preview.Source != "README.md" {
		t.Errorf("preview source = %q, want README.md", model.ws.preview.Source)
	}
	if model.browserWebMode() {
		t.Error("the panel shows a page for a project document")
	}
}

func TestBrowserPanelClearsTheBrowsingDataOfItsPages(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	host.finish()
	tt.Frame()
	click(t, tt, "Clear browsing data")
	if host.clears != 1 {
		t.Errorf("clears = %d, want 1", host.clears)
	}
	tt.Frame()
	if !tt.HasText("Browsing data cleared: the cookies and site data of this panel are gone.") {
		t.Errorf("what clearing the data said is missing (texts %q)", tt.Texts())
	}
	click(t, tt, "Dismiss notice")
	tt.Frame()
	if tt.HasText("Browsing data cleared: the cookies and site data of this panel are gone.") {
		t.Errorf("the notice stayed after it was dismissed (texts %q)", tt.Texts())
	}
}

func TestBrowserPanelClosesItsViewWithTheWindow(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	tt.Frame()
	model.Close()
	if got := host.view().destroys; got != 1 {
		t.Errorf("destroys = %d, want 1", got)
	}
}

func TestBrowserPanelShowsADocumentOverThePageAndGoesBack(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	host.finish()
	model.browserSubmit("README.md")
	tt.Frame()
	if model.browserWebMode() || model.ws.preview.Source != "README.md" || model.web.draft.Peek() != "README.md" {
		t.Fatalf("web mode = %v, preview = %q, address = %q", model.browserWebMode(), model.ws.preview.Source, model.web.draft.Peek())
	}
	// The page behind it does not take the panel back by itself.
	host.navigate("https://example.com/next")
	tt.Frame()
	if model.browserWebMode() || model.web.draft.Peek() != "README.md" {
		t.Errorf("the page behind the document came forward at %q", model.web.draft.Peek())
	}
	click(t, tt, "Back")
	if !model.browserWebMode() || model.web.draft.Peek() != "https://example.com/next" || host.view().backs != 0 {
		t.Errorf("web mode = %v, address = %q, backs = %d", model.browserWebMode(), model.web.draft.Peek(), host.view().backs)
	}
}

func TestBrowserPanelHasNoSystemBrowserForADocument(t *testing.T) {
	model, tt, _ := openBrowserPanel(t)
	model.browserSubmit("README.md")
	tt.Frame()
	model.browserOpenExternal()
	if got := tt.OpenedURLs(); len(got) != 0 {
		t.Errorf("a project document opened %q", got)
	}
}

func TestBrowserPanelLeavesTheAddressBarToWhoTypes(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	model.web.draft.Set("exam")
	host.navigate("https://example.com/next")
	tt.Frame()
	if got := model.web.draft.Peek(); got != "exam" {
		t.Errorf("address bar = %q, want what the user types", got)
	}
}

func TestBrowserPanelIsAtThePageAfterADownloadWasStopped(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	host.finish()
	model.browserAllowNavigation("https://example.com/big.zip")
	host.download("big.zip")
	host.fail("https://example.com/big.zip", "frame load interrupted")
	tt.Frame()
	state := model.web.state
	if state.Loading() || state.Failure() != "" || state.Notice() == "" || state.Address() != "https://example.com" {
		t.Errorf("loading = %v, failure = %q, notice = %q, address = %q", state.Loading(), state.Failure(), state.Notice(), state.Address())
	}
}
