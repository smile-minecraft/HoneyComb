package browser

import "github.com/egoist/mygo/ui"

// Hooks are what a web view reports to the panel that shows it. Every one of
// them runs on the window's thread, as the panel's own clicks do.
type Hooks struct {
	// Navigate decides a top-level navigation the page asked for. Returning
	// false cancels it; the panel then shows why.
	Navigate func(address string) bool
	// OpenWindow reports a window.open() or a click on a target="_blank"
	// link. The view opens no window of its own: the panel opens an http
	// or https address in the panel itself and refuses anything else.
	// Returning false leaves the request denied.
	OpenWindow func(address string) bool
	// Download decides a download. Returning false cancels it; the panel
	// then shows why.
	Download func(name string) bool
	// Title reports the page's title.
	Title func(title string)
	// Address reports the address the page navigated to.
	Address func(address string)
	// Finished reports a page that finished loading.
	Finished func()
	// Failed reports a page that did not load.
	Failed func(address, detail string)
}

// View is the system web view the Browser panel drives: the page it shows and
// the moves a browser makes on it.
//
// The panel makes one through a Host, which the window provides. A window
// without one, as a test or a headless render, has none and shows the panel's
// Markdown and HTML preview in its place.
type View interface {
	// Native is what ui.WebView shows, the view the window made.
	Native() ui.NativeWebView
	// Load opens an address the panel has already checked.
	Load(address string) error
	Back()
	Forward()
	Reload()
	Stop()
	CanGoBack() bool
	CanGoForward() bool
	URL() string
	IsLoading() bool
	// SetZoom draws the page at factor times its size, 1 being its own. The
	// page lays out in the room it has divided by factor, so a page drawn
	// smaller sees a wider window.
	SetZoom(factor float64)
	// Destroy closes the page and its view. The window closing does it too.
	Destroy()
}

// Host makes the panel's web views and hands addresses to the system browser.
type Host interface {
	// NewView makes a web view whose page is nobody's own: it calls no Go
	// function, sees no app content and gets no permission.
	NewView(h Hooks) (View, error)
	// OpenExternal opens an address in the system browser.
	OpenExternal(address string) error
	// ClearBrowsingData deletes the cookies, the storage and the caches the
	// panel's pages kept. The panel's pages have a store of their own, so
	// nothing of another app's or another browser's data is touched.
	ClearBrowsingData() error
}
