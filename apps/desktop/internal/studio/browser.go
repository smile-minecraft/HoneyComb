package studio

import (
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/browser"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
)

// browserPanel is the state of the Browser surface: the system web view that
// shows a web page, or the Markdown and HTML preview where the window has no
// web view.
//
// The page lives on the window and not in the element tree, so switching deck
// tabs, collapsing the deck or opening a dialog hides the page and keeps it.
type browserPanel struct {
	// host makes the panel's web views. It is nil in a window that has
	// none: a headless render or a test.
	host browser.Host
	// view is the panel's web view, made the first time the panel opens
	// an address.
	view browser.View
	// state is what the panel shows of the page.
	state browser.State
	// draft is the address bar. It lives on the window, not in the element
	// tree, so a navigation the page starts by itself never clears what the
	// user is typing.
	draft *ui.Signal[string]
	// shown is what the panel itself last put in the address bar. While draft
	// still says that, nobody is typing.
	shown string
	// document is set while a project document covers the page. The page stays
	// open behind it.
	document bool
	// unavailable is why the window could not make its web view, or "".
	unavailable string
	// zoom is how large the page is drawn, 1 being its own size.
	zoom float64
	// docsOpen is whether the list of project documents shows.
	docsOpen *ui.Signal[bool]
	// stopping is set while the panel stops a page itself, so the load the
	// engine cancels is not reported as a failure.
	stopping bool
	// seen is when the panel last had its page on screen, or opened it. A page
	// nothing has shown for browserIdleTimeout is released (browserReleaseIdle).
	seen time.Time
}

// newBrowserPanel returns the panel of a window that has no web view yet.
func newBrowserPanel() *browserPanel {
	return &browserPanel{draft: ui.NewSignal(""), docsOpen: ui.NewSignal(false)}
}

// SetBrowserHost gives the model the window that makes the panel's web views.
// A window without one, as a headless render, keeps the Markdown and HTML
// preview in place of a page.
func (m *Model) SetBrowserHost(host browser.Host) {
	m.web.host = host
	m.refresh()
}

// browserWebMode reports whether the panel shows a page rather than its
// preview: a web view is open, or the panel refused or could not open one.
func (m *Model) browserWebMode() bool {
	return !m.web.document && (m.web.view != nil || m.web.unavailable != "" || m.web.state.Refusal() != "")
}

// browserShowAddress puts an address of the panel in the address bar.
func (m *Model) browserShowAddress(address string) {
	m.web.shown = address
	m.web.draft.Set(address)
}

// browserUncover shows the page again that a project document covers. It
// reports whether one did.
func (m *Model) browserUncover() bool {
	if !m.web.document || m.web.view == nil {
		return false
	}
	m.web.document = false
	m.browserShowAddress(m.web.state.Address())
	m.refresh()
	return true
}

// resetBrowserDocument leaves the preview mode when the window switches
// project: a project document of the project left must not cover the browser
// of the next one.
func (m *Model) resetBrowserDocument() {
	if !m.web.document {
		return
	}
	m.web.document = false
	address := m.web.state.Address()
	if address == "" {
		address = m.shell.Deck().Browser().URL()
	}
	if address == "about:blank" {
		address = ""
	}
	m.browserShowAddress(address)
}

// browserPane draws the Browser surface: the toolbar, the project documents and
// the page, or the Markdown and HTML preview where the window has no web view.
func (m *Model) browserPane() {
	m.watchIntellectTextInput(m.web.draft)
	m.browserSyncDraft()
	ui.Row().Style(
		s.Height(44), s.Align(s.Center), s.NoShrink(true), s.Padding(0, 8), s.Gap(4),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		m.browserHistoryButton("arrow-left", "Back", m.browserCanGoBack, m.browserBack)
		m.browserHistoryButton("arrow-right", "Forward", m.browserCanGoForward, m.browserForward)
		ui.Dynamic(func() {
			m.read()
			if m.browserWebMode() && m.web.state.Loading() {
				m.browserToolbarButton("close", "Stop loading", m.browserStop)
				return
			}
			m.browserToolbarButton("reload", "Reload", m.browserReload)
		})
		field := ui.TextInput(m.web.draft).
			Placeholder("example.com or README.md").
			OnSubmit(func() { m.browserSubmit(m.web.draft.Peek()) })
		field.Label("Address").Style(m.uiText(12), s.MinHeight(32), s.Grow(1), s.MinWidth(0))
		field.OnFocus(func(in bool) {
			if in {
				field.SetTextSelection(0, utf8.RuneCountInString(m.web.draft.Peek()))
			}
		})
		ui.Dynamic(func() {
			m.read()
			m.web.draft.Get()
			if m.browserExternalAddress() != "" {
				m.browserToolbarButton("external-link", "Open in system browser", m.browserOpenExternal)
			}
		})
	})
	m.browserSubRow()
	// Both bodies are built with the deck content and only one shows, so a
	// page keeps its state while the preview shows and the other way round.
	ui.Column().Label("Browser body").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Label("Browser preview").Hidden(func() bool {
			m.read()
			return m.browserWebMode()
		}).Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			m.browserPreviewBody()
		})
		ui.Column().Label("Browser page").Hidden(func() bool {
			m.read()
			return !m.browserWebMode()
		}).Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			m.browserWebBody()
		})
	})
}

// Keep the full hit target while leaving the toolbar transparent at rest.
func (m *Model) browserToolbarButton(icon, label string, onClick func()) ui.Element {
	button := asButton(ui.Row()).Label(label).Tooltip(label).Style(
		s.Width(iconButtonSize), s.Height(iconButtonSize), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
	).OnClick(onClick)
	m.hoverFill(button, 5)
	button.Children(func() { m.iconView(icon, 18, "textPrimary") })
	return button
}

// browserNeverActive is the active state of a button that is never pressed in.
func browserNeverActive() bool { return false }

// browserHistoryButton draws the Back or Forward button of the toolbar. The
// button is pressable only while the page has a step to go to in its
// direction, so the toolbar never offers a press that does nothing.
func (m *Model) browserHistoryButton(icon, label string, can func() bool, onClick func()) {
	button := m.browserToolbarButton(icon, label, onClick)
	button.Disabled(func() bool {
		m.read()
		return !can()
	})
}

// browserCanGoBack reports whether the Back button has somewhere to go: the
// page before this one, or the project document that covers the page.
func (m *Model) browserCanGoBack() bool {
	if m.web.view == nil {
		return false
	}
	return m.web.document || m.web.state.CanGoBack()
}

// browserCanGoForward reports whether the Forward button has somewhere to go.
// A project document covers the page, so there is nothing to go forward to
// until the document is put away.
func (m *Model) browserCanGoForward() bool {
	if m.web.view == nil || m.web.document {
		return false
	}
	return m.web.state.CanGoForward()
}

// browserSubRow draws the project documents the panel previews, and the width
// the panel shows a page or a preview in.
func (m *Model) browserSubRow() {
	ui.Row().Style(
		s.MinHeight(40), s.NoShrink(true), s.Padding(4, 12), s.Wrap(true), s.Gap(4), s.Align(s.Center),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		m.browserDocsMenu()
		ui.Spacer()
		for _, viewport := range deck.BrowserViewportValues() {
			vp := viewport
			m.textButton(strings.ToUpper(string(vp[:1]))+string(vp[1:]), func() bool {
				m.read()
				return m.shell.Deck().Browser().Viewport() == vp
			}, func() {
				m.act(func() error { return m.shell.Deck().Browser().SetViewport(vp) })
			}).Label("Width: " + string(vp))
		}
		if m.web.host != nil {
			// Only a window with a web view keeps site data of its own.
			m.textButtonDyn(m.tDyn("Clear data"), browserNeverActive, m.browserClearData).Label("Clear browsing data")
		}
	})
}

// browserDocsMenu draws the button that lists the project documents the panel
// can preview. A list keeps every name whole however narrow the panel is.
func (m *Model) browserDocsMenu() {
	open := m.web.docsOpen
	button := m.textButtonDyn(m.tDyn("Docs"), open.Get, func() { open.Set(!open.Peek()) }).Label("Project documents").Expanded(open)
	button.Hidden(func() bool {
		m.read()
		return len(m.previewDocFiles()) == 0
	})
	button.Children(func() { m.iconView("chevron-down", 12, "textMuted") })
	ui.Popover(button, open, func(panel ui.Element) {
		panel.Label("Project documents to preview").Style(
			s.Width(280), s.Padding(6), s.Gap(0), s.Radius(cornerControl), s.Background(m.tok("bgElevated")),
			s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")), m.panelShadow(),
		)
		for _, doc := range m.previewDocFiles() {
			p := doc
			m.browserDocRow(p, func() {
				open.Set(false)
				m.navigatePreview(p)
			})
		}
	}, ui.Placement{Side: ui.SideBottom, Align: s.Start, Offset: 6})
}

// browserDocRow draws one document of the list, marked while it is the one the
// panel shows.
func (m *Model) browserDocRow(path string, pick func()) {
	shown := !m.browserWebMode() && m.ws.preview.Source == path
	m.pickerRow(path, shown, pick).Label("Preview " + path)
}

// browserSyncDraft fills an empty address bar with what the panel shows.
func (m *Model) browserSyncDraft() {
	if m.web.draft.Peek() != "" {
		return
	}
	address := m.web.state.Address()
	if address == "" && m.web.document {
		// The document covers the page the deck's browser holds, so clearing
		// the address bar goes back to that page rather than to the document.
		address = m.shell.Deck().Browser().URL()
	}
	if address == "" {
		address = m.ws.preview.Source
	}
	if address == "" {
		address = m.shell.Deck().Browser().URL()
	}
	if address != "" && address != "about:blank" {
		m.browserShowAddress(address)
	}
}

// browserSubmit opens what the user typed in the address bar: a web address in
// the panel's web view, or a project file in the preview.
func (m *Model) browserSubmit(raw string) {
	address := strings.TrimSpace(raw)
	if address == "" {
		return
	}
	if m.browserIsAddress(address) {
		m.browserOpen(address)
		return
	}
	m.navigatePreview(address)
}

// browserIsAddress reports whether address names a web page rather than a
// project file: an http or https address, an address of another scheme the
// panel refuses with a sentence, or a host that is no file of the project.
func (m *Model) browserIsAddress(address string) bool {
	if scheme := browser.Scheme(address); scheme != "" {
		return true
	}
	return !m.projectHasFile(address) && browser.LooksLikeHost(address)
}

// projectHasFile reports whether path names a file of the open project, or of
// the demo workspace when no project is open.
func (m *Model) projectHasFile(path string) bool {
	path = strings.TrimPrefix(strings.TrimSpace(path), "/")
	if path == "" {
		return false
	}
	if m.ws.root == "" {
		_, ok := m.demo.Contents[path]
		return ok
	}
	info, err := os.Stat(filepath.Join(m.ws.root, filepath.FromSlash(path)))
	return err == nil && !info.IsDir()
}

// browserOpen opens a web address in the panel's web view, or shows why it
// cannot. It reports false when the window has no system web view, and the
// panel keeps its preview.
func (m *Model) browserOpen(address string) bool {
	if m.web.host == nil {
		return false
	}
	m.web.stopping, m.web.document = false, false
	resolved, err := browser.Resolve(address)
	if err != nil {
		m.web.state.Refuse(err)
		m.refresh()
		return true
	}
	if !m.browserMakeView() {
		// The panel shows why the window has no web view, and what the
		// address is worth in the system browser.
		m.web.state.Begin(resolved)
		m.browserShowAddress(resolved)
		m.refresh()
		return true
	}
	m.web.state.Begin(resolved)
	m.browserShowAddress(resolved)
	// The page is the one the panel has just opened: its time unlooked at
	// starts here.
	m.browserSeen()
	if err := m.web.view.Load(resolved); err != nil {
		m.web.state.Fail(resolved, err.Error())
	}
	m.browserSyncHistory()
	m.refresh()
	return true
}

// browserMakeView makes the panel's web view the first time the panel opens an
// address, or records why the window has none.
func (m *Model) browserMakeView() bool {
	if m.web.view != nil {
		return true
	}
	view, err := m.web.host.NewView(browser.Hooks{
		Navigate:   m.browserAllowNavigation,
		OpenWindow: m.browserOpenWindow,
		Download:   m.browserRefuseDownload,
		Title:      m.browserTitle,
		Address:    m.browserCommitted,
		Finished:   m.browserFinished,
		Failed:     m.browserFailed,
	})
	if err != nil {
		m.web.unavailable = browser.CleanText(err.Error(), 200)
		m.refresh()
		return false
	}
	m.web.view, m.web.zoom = view, 1
	m.web.unavailable = ""
	return true
}

// browserBack goes to the page before this one, or from a project document back
// to the page it covers.
func (m *Model) browserBack() {
	if m.web.view == nil || m.browserUncover() {
		return
	}
	m.web.view.Back()
	m.browserSyncHistory()
	m.refresh()
}

// browserForward goes to the page after this one.
func (m *Model) browserForward() {
	if m.web.view == nil || m.web.document {
		return
	}
	m.web.view.Forward()
	m.browserSyncHistory()
	m.refresh()
}

// browserReload loads the page again, or the preview the panel shows while it
// has no page.
func (m *Model) browserReload() {
	if m.web.view == nil || m.web.document {
		// A web address whose view was released opens again, rather than
		// falling back to the preview of a document it never was.
		if address := strings.TrimSpace(m.web.draft.Peek()); m.web.host != nil && !m.web.document && address != "" && m.browserIsAddress(address) {
			if m.browserOpen(address) {
				return
			}
		}
		m.reloadPreview()
		return
	}
	m.web.stopping = false
	m.web.state.Begin(m.web.state.Address())
	m.web.view.Reload()
	m.refresh()
}

// reloadPreview loads the preview address again: the panel's reload before it
// has a page, and in a window with no system web view.
func (m *Model) reloadPreview() {
	address := strings.TrimSpace(m.web.draft.Peek())
	m.act(func() error {
		m.shell.Deck().Browser().Reload()
		return nil
	})
	if address != "" && address != "about:blank" {
		m.navigatePreview(address)
	}
}

// browserStop stops the page that is on its way.
func (m *Model) browserStop() {
	if m.web.view == nil {
		return
	}
	m.web.stopping = true
	m.web.view.Stop()
	m.web.state.Return()
	m.browserFollow(m.web.state.Address())
	m.browserSyncHistory()
	m.refresh()
}

// browserRetry opens the address the panel shows again, after a page that did
// not load.
func (m *Model) browserRetry() {
	address := m.web.state.Address()
	if address == "" {
		address = strings.TrimSpace(m.web.draft.Peek())
	}
	if !m.browserOpen(address) {
		m.navigatePreview(address)
	}
}

// browserExternalAddress is the web address the system browser can open for the
// panel: the page, or one in the address bar. A project document has none.
func (m *Model) browserExternalAddress() string {
	if m.browserWebMode() && m.web.state.Address() != "" {
		return m.web.state.Address()
	}
	if address := strings.TrimSpace(m.web.draft.Peek()); address != "" && m.browserIsAddress(address) {
		return address
	}
	return ""
}

// browserOpenExternal opens the address the panel shows in the system browser.
func (m *Model) browserOpenExternal() {
	address := m.browserExternalAddress()
	if address == "" {
		return
	}
	resolved, err := browser.Resolve(address)
	if err != nil {
		m.web.state.Refuse(err)
		m.refresh()
		return
	}
	if m.ctx == nil {
		return
	}
	m.ctx.OpenURL(resolved)
}

// browserAllowNavigation decides a top-level navigation the page asked for: a
// link, a script's navigation or a redirect. Only http, https and about:blank
// go ahead.
func (m *Model) browserAllowNavigation(address string) bool {
	if err := browser.CheckTopLevel(address); err != nil {
		m.web.state.Refuse(err)
		m.refresh()
		return false
	}
	m.web.stopping = false
	m.web.state.Begin(address)
	m.refresh()
	return true
}

// browserOpenWindow opens a window the page asked for in the panel itself: an
// http or https address loads here, and anything else is refused. No window of
// its own is ever opened.
func (m *Model) browserOpenWindow(address string) bool {
	if err := browser.CheckTopLevel(address); err != nil {
		m.web.state.Refuse(err)
		m.refresh()
		return false
	}
	if m.web.view == nil {
		return false
	}
	m.web.stopping = false
	m.web.state.Begin(address)
	m.browserFollow(m.web.state.Address())
	if err := m.web.view.Load(address); err != nil {
		m.web.state.Fail(address, err.Error())
	}
	m.browserSyncHistory()
	m.refresh()
	return true
}

// browserRefuseDownload stops a download the page started and says so.
func (m *Model) browserRefuseDownload(name string) bool {
	// The engine reports the navigation that became the download as failed. The
	// page it started from is still there. No stop is pending afterwards: a
	// failure that arrives when no load is in flight belongs to a navigation the
	// panel already settled.
	m.web.stopping = false
	m.web.state.RefuseDownload(name)
	// The engine still names the address of the download as its own here, so
	// where the panel is comes from the page that arrived last.
	m.browserFollow(m.web.state.Address())
	m.browserSyncHistory()
	m.refresh()
	return false
}

// browserFollow keeps the address bar at the page, unless the user is typing in
// it or a project document shows.
func (m *Model) browserFollow(address string) {
	if !m.web.document && m.web.draft.Peek() == m.web.shown {
		m.browserShowAddress(address)
	}
}

// browserClearData deletes the cookies, the storage and the caches the
// panel's pages kept, and says what it did.
func (m *Model) browserClearData() {
	if m.web.host == nil {
		return
	}
	if err := m.web.host.ClearBrowsingData(); err != nil {
		m.web.state.Notify(m.tf("Browsing data was not cleared: %s", err.Error()))
		m.refresh()
		return
	}
	m.web.state.Notify(m.t("Browsing data cleared: the cookies and site data of this panel are gone."))
	m.refresh()
}

// browserDismissNotice clears what the panel told the user of something it
// stopped, such as a download.
func (m *Model) browserDismissNotice() {
	m.web.state.DismissNotice()
	m.refresh()
}

// browserTitle records the page's own title, cleaned for display.
func (m *Model) browserTitle(title string) {
	m.web.state.SetTitle(title)
	m.refresh()
}

// browserCommitted records the address the page navigated to. An address the
// panel does not allow, as one a redirect reached, stops the page there.
func (m *Model) browserCommitted(address string) {
	if err := browser.CheckTopLevel(address); err != nil {
		m.web.state.Refuse(err)
		if m.web.view != nil {
			m.web.view.Stop()
		}
		m.refresh()
		return
	}
	m.web.state.Commit(address)
	m.browserFollow(m.web.state.Address())
	m.browserSyncHistory()
	m.refresh()
}

// browserFinished records a page that finished loading.
func (m *Model) browserFinished() {
	m.web.stopping = false
	m.web.state.Finish()
	m.browserSyncHistory()
	m.refresh()
}

// browserFailed records a page that did not load. A load the panel stopped, and
// one another navigation replaced, are not failures.
func (m *Model) browserFailed(address, detail string) {
	if m.web.stopping {
		m.web.stopping = false
		return
	}
	if !m.web.state.Loading() {
		// The panel is not waiting for a page: a failure of a load it stopped
		// or of a download it refused leaves the page where it is.
		return
	}
	if m.web.view != nil && m.web.view.IsLoading() {
		return
	}
	m.web.state.Fail(address, detail)
	m.browserSyncHistory()
	m.refresh()
}

// browserSyncHistory records whether the page can go back and forward.
func (m *Model) browserSyncHistory() {
	if m.web.view == nil {
		m.web.state.History(false, false)
		return
	}
	m.web.state.History(m.web.view.CanGoBack(), m.web.view.CanGoForward())
}

// closeBrowserView closes the panel's web view, as the window closes.
func (m *Model) closeBrowserView() { m.releaseBrowserView() }

// releaseBrowserView stops and destroys the panel's web view and leaves the panel
// as a window that shows no page: the address stays in the address bar, so
// nothing the user typed or followed is lost, and the next address opens a new
// view. The page's data stays in the panel's own session, so a page opened again
// finds the person signed in where they left off.
func (m *Model) releaseBrowserView() {
	if m.web.view == nil {
		return
	}
	browser.Release(m.web.view)
	m.web.view, m.web.zoom, m.web.stopping, m.web.document = nil, 0, false, false
	m.web.state = browser.State{}
}

// browserSeen notes that the panel has its page, which keeps the view it shows.
// A panel on another tab, a folded deck and a window in the background all stop
// showing it, and the view is released once nothing has shown it for
// browserIdleTimeout (browserReleaseIdle).
func (m *Model) browserSeen() { m.web.seen = m.now() }

// browserNoticeRow shows what the panel told the user of something it stopped
// or did, such as a refused download or cleared browsing data. Both the web
// view and the document preview show it.
func (m *Model) browserNoticeRow() {
	ui.Dynamic(func() {
		m.read()
		notice := m.web.state.Notice()
		if notice == "" {
			return
		}
		ui.Row().Style(
			s.NoShrink(true), s.Padding(6, 10), s.Gap(8),
			s.Background(m.tok("bgElevated")), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
			ui.Text(notice).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
			m.textButtonDyn(m.tDyn("Dismiss"), browserNeverActive, m.browserDismissNotice).Label("Dismiss notice")
		})
	})
}

// The widths a page is shown at, in CSS pixels: those of a current phone and of
// a tablet held upright, which the breakpoints of a responsive page are set by.
const (
	browserMobileWidth = 390
	browserTabletWidth = 768
	// browserFrameBorder is the line around the page, and browserFrameInset the
	// room around that. The narrowest deck still shows a phone at its full width.
	browserFrameBorder = 1
	browserFrameInset  = 12
)

// browserDeviceWidth is the width the page is shown at, or 0 while it takes the
// width of the panel.
func (m *Model) browserDeviceWidth() float32 {
	switch m.read().Deck().Browser().Viewport() {
	case deck.BrowserViewportMobile:
		return browserMobileWidth
	case deck.BrowserViewportTablet:
		return browserTabletWidth
	}
	return 0
}

// browserFrameWidth is the width of the frame around a page of the chosen
// device. A panel that is narrower holds the frame to its own width.
func (m *Model) browserFrameWidth() s.Length {
	if width := m.browserDeviceWidth(); width > 0 {
		return s.Px(width + 2*browserFrameBorder)
	}
	return s.Fill
}

// browserZoom is how large a page is drawn so that it lays out as wide as the
// device while it stands in room pixels. It is never enlarged.
func browserZoom(room, device float32) float64 {
	if device <= 0 || room <= 0 || room >= device {
		return 1
	}
	return float64(room) / float64(device)
}

// browserFit zooms the page to the room it stands in, so that it sees the width
// of the chosen device even where the panel is narrower. The page grows with the
// interface around it, which the web view does not do by itself.
func (m *Model) browserFit(room float32) {
	zoom := browserZoom(room, m.browserDeviceWidth()) * float64(m.ctx.Zoom())
	if m.web.view == nil || room <= 0 || zoom == m.web.zoom {
		return
	}
	m.web.zoom = zoom
	m.web.view.SetZoom(zoom)
}

// browserWidthNote says how wide the page in frame is. A web page that does not
// fit is drawn smaller and keeps the width of the device; a document of the
// project is not, and says how much of that width there is.
func (m *Model) browserWidthNote(frame ui.Element, zooms bool) {
	size := frame.Size()
	note := func() (text, more string) {
		room := size.Get().Width - 2*browserFrameBorder
		if room <= 0 {
			return "", ""
		}
		device := m.browserDeviceWidth()
		switch {
		case device <= 0 || room >= device:
			return m.tf("%.0f px", room), ""
		case zooms:
			return m.tf("%.0f px at %.0f%%", device, 100*browserZoom(room, device)),
				m.t("The page is drawn smaller to fit. Widen the panel to see it larger.")
		}
		return m.tf("%.0f of %.0f px", room, device), m.t("Widen the panel to see the full width.")
	}
	ui.Text(func() string { text, _ := note(); return text }).
		Tooltip(func() string { _, more := note(); return more }).
		Style(m.metaText(), s.NoShrink(true), s.NoWrap(true), s.TextColor(m.tok("textMuted")))
}

// browserWebBody draws the page: the system web view, or what stands in for it
// while it loads, fails or is refused.
func (m *Model) browserWebBody() {
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Padding(browserFrameInset), s.Align(s.Center), s.Background(m.tok("bgCanvas"))).Children(func() {
		frame := ui.Column().Label("Browser frame")
		frame.Style(
			s.Width(m.browserFrameWidth), s.MaxWidth(s.Percent(100)), s.Grow(1), s.MinHeight(0), s.Radius(cornerControl), s.Overflow(s.Clip),
			s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
		).Children(func() {
			ui.Row().Style(s.Height(28), s.NoShrink(true), s.Padding(0, 10), s.Gap(6), s.Background(m.tok("bgElevated"))).Children(func() {
				ui.Text(func() string {
					m.read()
					if title := m.web.state.Title(); title != "" {
						return title
					}
					return browser.CleanText(m.web.state.Address(), 300)
				}).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textMuted")))
				m.browserWidthNote(frame, true)
			})
			m.browserNoticeRow()
			ui.Dynamic(func() {
				m.read()
				if m.web.state.Loading() && m.web.view != nil {
					ui.Row().Style(s.Height(24), s.NoShrink(true), s.Padding(0, 10), s.Background(m.tok("bgElevated"))).Children(func() {
						ui.Text(func() string { return m.tf("Loading %s...", browserPageHost(m.web.state.Address())) }).Style(m.metaText(), s.SingleLine(true), s.TextColor(m.tok("textMuted")))
					})
				}
			})
			ui.Dynamic(func() {
				m.read()
				switch {
				case m.web.unavailable != "":
					m.browserCard("No system web view", m.tf("Web pages open in the system's own web view: WebView2 on Windows and WebKitGTK on Linux. This machine has none, so the panel keeps its preview. %s", m.web.unavailable), func() {
						m.textButtonDyn(m.tDyn("Open in system browser"), browserNeverActive, m.browserOpenExternal)
					})
				case m.web.state.Refusal() != "":
					m.browserCard("Address blocked", m.web.state.Refusal(), func() {
						ui.Text(m.tDyn("Enter an http or https address to open a page here.")).Style(m.metaText(), s.MinWidth(0), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
					})
				case m.web.state.Failure() != "":
					m.browserCard("Page did not load", m.web.state.Failure(), func() {
						m.textButtonDyn(m.tDyn("Try again"), browserNeverActive, m.browserRetry)
						m.textButtonDyn(m.tDyn("Open in system browser"), browserNeverActive, m.browserOpenExternal)
					})
				case m.web.view == nil:
					m.browserCard("Browse the web", "Enter a web address to open it here. Pages load in the system web view, as nobody's own: they get no permission, open no window and save no download.", nil)
				default:
					page := ui.WebView(m.web.view.Native()).Label("Web page")
					page.Style(s.Grow(1), s.MinHeight(0))
					size := page.Size()
					ui.Effect(func() { m.browserFit(size.Get().Width) })
				}
			})
		})
	})
}

// browserCard draws one state of the page: what happened, and what answers it.
func (m *Model) browserCard(title, detail string, actions func()) {
	ui.ScrollView().Label(title).Style(s.Grow(1), s.MinHeight(0), s.Padding(16)).Children(func() {
		ui.Column().Style(
			s.Padding(12), s.Radius(cornerControl), s.Gap(8),
			s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
		).Children(func() {
			ui.Text(m.tDyn(title)).Style(m.uiText(13), s.FontWeight(s.Semibold), s.SingleLine(false), s.TextColor(m.tok("textPrimary")))
			if detail != "" {
				ui.Text(m.tDyn(detail)).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
			}
			if actions != nil {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(actions)
			}
		})
	})
}

// browserPageHost is the host of an address, for the loading line.
func browserPageHost(address string) string {
	rest := address
	if i := strings.Index(rest, "://"); i >= 0 {
		rest = rest[i+3:]
	}
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	if rest == "" {
		return "the page"
	}
	return browser.CleanText(rest, 60)
}

// browserPreviewBody draws the Markdown and HTML preview: the view the panel
// keeps for project documents, and for every address in a window that has no
// system web view.
func (m *Model) browserPreviewBody() {
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Padding(browserFrameInset), s.Align(s.Center), s.Background(m.tok("bgCanvas"))).Children(func() {
		frame := ui.Column().Label("Preview frame")
		frame.Style(
			s.Width(m.browserFrameWidth), s.MaxWidth(s.Percent(100)), s.Grow(1), s.MinHeight(0), s.Radius(cornerControl), s.Overflow(s.Clip), s.Background(m.tok("bgSurface")),
			s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
		).Children(func() {
			ui.Row().Style(s.Height(28), s.NoShrink(true), s.Padding(0, 10), s.Gap(6), s.Background(m.tok("bgElevated"))).Children(func() {
				for i := 0; i < 3; i++ {
					ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(m.tok("borderDefault")))
				}
				ui.Text(func() string {
					m.read()
					if m.ws.preview.Source != "" {
						return m.ws.preview.Source
					}
					return m.shell.Deck().Browser().URL()
				}).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textMuted")))
				m.browserWidthNote(frame, false)
			})
			m.browserNoticeRow()
			ui.ScrollView().Label("Preview document").Style(s.Grow(1), s.MinHeight(0), s.Padding(16)).Children(func() {
				ui.Dynamic(func() {
					m.read()
					m.pal.Get()
					if m.ws.loading {
						ui.Text(m.tDyn("Loading preview...")).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
						return
					}
					if m.ws.prevErr != "" {
						ui.Column().Style(
							s.Padding(12), s.Radius(cornerControl), s.Gap(4),
							s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("signalRed")),
						).Children(func() {
							ui.Text(m.tDyn("Preview unavailable")).Style(m.uiText(12), s.FontWeight(s.Semibold), s.TextColor(m.tok("signalRed")))
							ui.Text(m.ws.prevErr).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
						})
						return
					}
					if m.ws.preview.Markdown != "" {
						ui.Row().Style(s.Gap(8), s.Padding(0, 0, 8, 0)).Children(func() {
							if m.ws.preview.Title != "" {
								ui.Text(m.ws.preview.Title).Style(m.uiText(14), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
							}
							if kind := previewKindLabel(string(m.ws.preview.Kind)); kind != "" {
								ui.Text(kind).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
							}
							if m.ws.preview.Status > 0 {
								ui.Text(func() string { return m.tf("HTTP %d", m.ws.preview.Status) }).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
							}
						})
						m.markdownView(m.ws.preview.Markdown, m.ws.prevImages)
						return
					}
					ui.Column().Style(s.Gap(10)).Children(func() {
						ui.Text("HoneyComb").Style(m.uiText(20), s.FontWeight(s.Bold), s.TextColor(m.tok("accentHoney")))
						ui.Text(m.tDyn("Web pages and the Markdown and HTML files of the project.")).Style(m.uiText(13), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
						ui.Text(m.tDyn("Enter a web address (such as localhost:3000) or a project file path (such as README.md).")).
							Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
					})
				})
			})
		})
	})
}

// previewKindLabel formats a preview kind in normal case.
func previewKindLabel(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "html":
		return "HTML"
	case "markdown":
		return "Markdown"
	case "text":
		return "Text"
	case "":
		return ""
	default:
		k := strings.TrimSpace(kind)
		return strings.ToUpper(k[:1]) + k[1:]
	}
}
