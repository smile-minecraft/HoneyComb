package browser

import (
	"fmt"
	"net/url"
	"strings"
)

// State is what the Browser panel shows of its page. It holds no signal and
// no window: the panel sets it from what its view reports and draws it, and
// the tests of the panel's states set it the way the panel does.
type State struct {
	address    string
	title      string
	loading    bool
	failure    string
	refusal    string
	notice     string
	canBack    bool
	canForward bool
	started    bool
	// shown is the page the web view shows, which is not the one address and
	// title name while another is on its way. pending is set in that time.
	shown   shownPage
	pending bool
}

// shownPage is a page that arrived: where it is, and what it calls itself.
type shownPage struct{ address, title string }

// arrived reports whether the page is one a person opened, rather than the
// empty page a view starts with.
func (p shownPage) arrived() bool { return p.address != "" && p.address != "about:blank" }

// Address is the address the panel shows: what the page is at, or what the
// panel was last asked to open.
func (s State) Address() string { return s.address }

// Title is the page's own title, cleaned for display.
func (s State) Title() string { return s.title }

// Loading reports whether a page is on its way.
func (s State) Loading() bool { return s.loading }

// Failure is why the last page did not load, or "".
func (s State) Failure() string { return s.failure }

// Refusal is why the panel refused a navigation, or "".
func (s State) Refusal() string { return s.refusal }

// Notice is what the panel tells the user of something it stopped, such as a
// download, or "".
func (s State) Notice() string { return s.notice }

// CanGoBack reports whether the page has a page before it.
func (s State) CanGoBack() bool { return s.canBack }

// CanGoForward reports whether the page has a page after it.
func (s State) CanGoForward() bool { return s.canForward }

// Started reports whether the panel opened anything yet: before that it shows
// what the panel is for.
func (s State) Started() bool { return s.started }

// Begin records a navigation the panel started itself.
func (s *State) Begin(address string) {
	s.address = CleanText(address, 0)
	s.title = ""
	s.loading = true
	s.failure = ""
	s.refusal = ""
	s.notice = ""
	s.started = true
	s.pending = true
}

// blankAddress is the page a view starts on. Going back to it leaves no page
// of its own behind.
const blankAddress = "about:blank"

// Commit records the address a page navigated to: the view shows it now.
func (s *State) Commit(address string) {
	s.address = CleanText(withoutUser(address), 0)
	s.started = true
	// The empty page names nothing, so the title of the page the reader came
	// from goes with it: a preview that kept "Example Domain" over about:blank
	// named a page that is not on screen.
	if s.address == blankAddress {
		s.title = ""
	}
	s.settle()
}

// settle takes the page the address and the title name as the one shown.
func (s *State) settle() {
	s.shown = shownPage{address: s.address, title: s.title}
	s.pending = false
}

// SetTitle records the page's own title, cleaned for display.
func (s *State) SetTitle(title string) {
	s.title = CleanText(title, 120)
	if !s.pending {
		s.shown.title = s.title
	}
}

// Return gives up the page that was on its way: the address and the title are
// those of the page still shown. With no page before it they stay, so the
// address can be opened somewhere else.
func (s *State) Return() {
	s.loading = false
	if s.pending && s.shown.arrived() {
		s.address, s.title = s.shown.address, s.shown.title
	}
	s.pending = false
}

// History records whether the page can go back and forward.
func (s *State) History(back, forward bool) {
	s.canBack, s.canForward = back, forward
}

// Finish records a page that finished loading.
func (s *State) Finish() {
	s.loading = false
	s.failure = ""
	s.refusal = ""
	s.settle()
}

// Fail records a page that did not load, with what the engine said.
func (s *State) Fail(address, detail string) {
	s.loading = false
	s.failure = loadFailure(address, detail)
	s.refusal = ""
	s.started = true
}

// Refuse records a navigation the panel did not allow.
func (s *State) Refuse(err error) {
	s.loading = false
	s.failure = ""
	s.refusal = refusalText(err)
	s.started = true
}

// RefuseDownload records a download the panel stopped. The navigation that
// became the download brought no page, so the page before it is still shown.
func (s *State) RefuseDownload(name string) {
	s.Return()
	clean := CleanText(name, 80)
	if clean == "" {
		s.notice = "Download blocked: the browser panel keeps downloads off. Use the system browser for that file."
		return
	}
	s.notice = fmt.Sprintf("Download blocked: %s. The browser panel keeps downloads off; use the system browser for that file.", clean)
}

// Notify records what the panel did, as it does when it clears the browsing
// data.
func (s *State) Notify(text string) { s.notice = CleanText(text, 200) }

// DismissNotice clears the notice of something the panel stopped.
func (s *State) DismissNotice() { s.notice = "" }

// withoutUser drops the user name of an address: what stands before the @ can
// look like the host.
func withoutUser(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.User == nil {
		return address
	}
	u.User = nil
	return u.String()
}

// loadFailure is the sentence the panel shows for a page that did not load.
func loadFailure(address, detail string) string {
	target := CleanText(address, 120)
	if target == "" {
		target = "the page"
	}
	detail = CleanText(detail, 160)
	if detail == "" {
		return fmt.Sprintf("%s did not load.", strings.TrimSuffix(target, "."))
	}
	return fmt.Sprintf("%s did not load: %s", target, strings.TrimSuffix(detail, "."))
}

// refusalText is the sentence the panel shows for a refused navigation.
func refusalText(err error) string {
	if err == nil {
		return ""
	}
	return CleanText(err.Error(), 240)
}
