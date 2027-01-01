package browser

// Release closes a web view the panel no longer shows: it stops the load on its
// way and destroys the view.
//
// Destroying is what gives the memory back. MyGo makes the view final, so a
// page nothing looks at any more is not kept: destroying it stops the load, drops
// the page's script message handlers, takes the navigation and UI delegates off
// the view, releases its page and its data store, and lets the web content
// process of the page go. A panel that opens an address again makes a new view.
//
// The panel releases a view when the window closes and when the page has not
// been on screen for IdleTimeout, so a window someone left open on another
// surface holds no page of the web.
func Release(v View) {
	if v == nil {
		return
	}
	// Stopping first tells the page it is ending rather than failing: a load
	// the engine cancels after the view is gone can be reported as a failure.
	v.Stop()
	v.Destroy()
}
