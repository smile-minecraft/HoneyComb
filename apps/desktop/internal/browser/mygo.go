package browser

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// SessionName is the website data store of the browser panel. It is the app's
// own store: its cookies, storage and caches live apart from the app's pages
// and from every other browser on the machine.
const SessionName = "honeycomb-studio-browser"

// MyGoHost makes the browser panel's web views in one window.
type MyGoHost struct {
	win     *mygo.Window
	session *mygo.Session
}

// NewMyGoHost returns the host of the web views of win. The session it keeps
// its pages in is created here, once per window, and outlives them.
func NewMyGoHost(win *mygo.Window) *MyGoHost {
	return &MyGoHost{win: win, session: mygo.NewSession(SessionName)}
}

// NewView makes a web view of the panel. Its page is nobody's own: it calls no
// Go function, sees none of the app's content, gets no permission, opens no
// window of its own and saves no download. What it may do is what the hooks
// allow.
func (h *MyGoHost) NewView(hooks Hooks) (View, error) {
	view, err := h.win.NewWebView(mygo.WebViewOptions{
		URL: "about:blank",
		Page: mygo.PageOptions{
			Untrusted:       true,
			Session:         h.session,
			SwipeNavigation: true,
			PinchZoom:       true,
			ZoomControl:     true,
		},
	})
	if err != nil {
		return nil, err
	}
	page := view.Page()
	// The camera, the microphone, the location and notifications stay off:
	// the panel browses the web for the user, it does not ask for them.
	page.SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
	page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if hooks.OpenWindow != nil {
			hooks.OpenWindow(req.URL)
		}
		return nil
	})
	page.OnWillNavigate(func(e *mygo.NavigateEvent) {
		if hooks.Navigate != nil && !hooks.Navigate(e.URL) {
			e.PreventDefault()
		}
	})
	page.OnDidNavigate(func(address string) {
		if hooks.Address != nil {
			hooks.Address(address)
		}
	})
	page.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
		// The page's title belongs to the page: the window keeps its own.
		e.PreventDefault()
		if hooks.Title != nil {
			hooks.Title(e.Title)
		}
	})
	page.OnDidFinishLoad(func() {
		if hooks.Finished != nil {
			hooks.Finished()
		}
	})
	page.OnDidFailLoad(func(loadErr *mygo.LoadError) {
		if hooks.Failed != nil {
			hooks.Failed(loadErr.URL, loadErr.Description)
		}
	})
	page.OnWillDownload(func(e *mygo.DownloadEvent) {
		// The panel keeps downloads off: a file the page sends is not
		// something the user asked this window to save.
		e.PreventDefault()
		if hooks.Download != nil {
			hooks.Download(e.SuggestedName)
		}
	})
	return &mygoView{view: view}, nil
}

// OpenExternal opens an address in the system browser.
func (h *MyGoHost) OpenExternal(address string) error { return mygo.Shell.OpenExternal(address) }

// ClearBrowsingData deletes the cookies, the storage and the caches of the
// panel's session. The session is the app's own, so the data of every other
// app and of the system's browsers stays.
func (h *MyGoHost) ClearBrowsingData() error { return h.session.ClearData(mygo.SiteDataAll) }

// mygoView is the panel's web view, a *mygo.WebView and its page.
type mygoView struct{ view *mygo.WebView }

// Native is what ui.WebView shows.
func (v *mygoView) Native() ui.NativeWebView { return v.view }

// Load opens an address the panel has already checked.
func (v *mygoView) Load(address string) error { return v.view.Page().LoadURL(address) }

// Back goes to the page before this one.
func (v *mygoView) Back() { v.view.Page().GoBack() }

// Forward goes to the page after this one.
func (v *mygoView) Forward() { v.view.Page().GoForward() }

// Reload loads the page again.
func (v *mygoView) Reload() { v.view.Page().Reload() }

// Stop stops the page that is on its way.
func (v *mygoView) Stop() { v.view.Page().Stop() }

// CanGoBack reports whether the page has a page before it.
func (v *mygoView) CanGoBack() bool { return v.view.Page().CanGoBack() }

// CanGoForward reports whether the page has a page after it.
func (v *mygoView) CanGoForward() bool { return v.view.Page().CanGoForward() }

// URL is the address the page is at.
func (v *mygoView) URL() string { return v.view.Page().URL() }

// IsLoading reports whether a page is on its way.
func (v *mygoView) IsLoading() bool { return v.view.Page().IsLoading() }

// SetZoom draws the page at factor times its size.
func (v *mygoView) SetZoom(factor float64) { v.view.Page().SetZoomFactor(factor) }

// Destroy closes the page and its view.
func (v *mygoView) Destroy() { v.view.Destroy() }
