package browser

import (
	"errors"
	"strings"
	"testing"
)

func TestStateFollowsAPageThatLoads(t *testing.T) {
	var s State
	if s.Started() || s.Loading() || s.Address() != "" {
		t.Fatalf("a new state = %+v, want it idle", s)
	}
	s.Begin("https://example.com/")
	if !s.Started() || !s.Loading() || s.Address() != "https://example.com/" {
		t.Fatalf("after Begin = %+v, want it loading the address", s)
	}
	s.Commit("https://example.com/final")
	if s.Address() != "https://example.com/final" {
		t.Errorf("address after Commit = %q, want the address navigated to", s.Address())
	}
	s.SetTitle("  Example\n  Domain  ")
	s.Finish()
	s.History(true, false)
	if s.Loading() || s.Failure() != "" || s.Refusal() != "" {
		t.Errorf("after Finish = %+v, want it settled", s)
	}
	if s.Title() != "Example Domain" {
		t.Errorf("title = %q, want it cleaned", s.Title())
	}
	if !s.CanGoBack() || s.CanGoForward() {
		t.Errorf("history = back %v forward %v, want back only", s.CanGoBack(), s.CanGoForward())
	}
}

func TestStateShowsWhyAPageDidNotLoad(t *testing.T) {
	var s State
	s.Begin("https://example.com/")
	s.Fail("https://example.com/", "the host did not answer")
	if s.Loading() {
		t.Error("a failed page is still loading")
	}
	if got := s.Failure(); !strings.Contains(got, "https://example.com/") || !strings.Contains(got, "the host did not answer") {
		t.Errorf("failure = %q, want the address and what the engine said", got)
	}
	s.Begin("https://example.com/")
	if s.Failure() != "" {
		t.Errorf("failure after Begin = %q, want it cleared", s.Failure())
	}
	s.Fail("https://example.com/", "")
	if got := s.Failure(); got != "https://example.com/ did not load." {
		t.Errorf("failure without a detail = %q", got)
	}
}

func TestStateShowsWhyANavigationWasRefused(t *testing.T) {
	var s State
	s.Begin("https://example.com/")
	s.Refuse(CheckTopLevel("file:///etc/passwd"))
	if s.Loading() {
		t.Error("a refused navigation is still loading")
	}
	if got := s.Refusal(); !strings.Contains(got, "file: is blocked") {
		t.Errorf("refusal = %q, want the blocked scheme", got)
	}
	if s.Failure() != "" {
		t.Errorf("failure = %q, want none: nothing was loaded", s.Failure())
	}
}

func TestStateSaysWhenADownloadWasStopped(t *testing.T) {
	var s State
	s.RefuseDownload("report.pdf")
	if got := s.Notice(); !strings.Contains(got, "report.pdf") || !strings.Contains(got, "Download blocked") {
		t.Errorf("notice = %q, want the download named and stopped", got)
	}
	s.RefuseDownload("")
	if got := s.Notice(); !strings.Contains(got, "Download blocked") || strings.Contains(got, "\n") {
		t.Errorf("notice without a name = %q", got)
	}
	s.Begin("https://example.com/")
	if s.Notice() != "" {
		t.Errorf("notice after Begin = %q, want it cleared", s.Notice())
	}
	s.RefuseDownload("a.txt")
	s.DismissNotice()
	if s.Notice() != "" {
		t.Errorf("notice after DismissNotice = %q, want it cleared", s.Notice())
	}
}

// TestStateSaysWhenTheBrowsingDataWasCleared keeps the notice of what the
// panel did to one line of text.
func TestStateSaysWhenTheBrowsingDataWasCleared(t *testing.T) {
	var s State
	s.Notify("Browsing data cleared: the cookies and site data of this panel are gone.")
	if got := s.Notice(); !strings.Contains(got, "Browsing data cleared") {
		t.Errorf("notice = %q, want it to say the data is gone", got)
	}
	s.Notify("Browsing data was not cleared: disk full\nsecond line")
	if got := s.Notice(); strings.Contains(got, "\n") {
		t.Errorf("notice = %q, want one line", got)
	}
	s.DismissNotice()
	if s.Notice() != "" {
		t.Errorf("notice after DismissNotice = %q, want it cleared", s.Notice())
	}
}

// TestStateKeepsExternalTextOnOneLine keeps a page's own words from being
// anything but text: a title or an address that holds markup or control
// characters is shown as the characters it is.
func TestStateKeepsExternalTextOnOneLine(t *testing.T) {
	var s State
	s.Begin("https://example.com/")
	s.Commit("https://example.com/\u0007x")
	if strings.ContainsAny(s.Address(), "\n\r\u0007") {
		t.Errorf("address = %q, want no control characters", s.Address())
	}
	s.SetTitle("<script>alert(1)</script>\nsecond line")
	if strings.ContainsAny(s.Title(), "\n") {
		t.Errorf("title = %q, want one line", s.Title())
	}
	if got := s.Title(); got != "<script>alert(1)</script> second line" {
		t.Errorf("title = %q, want the page's own text, unread", got)
	}
	long := strings.Repeat("x", 400)
	s.SetTitle(long)
	if len([]rune(s.Title())) > 124 {
		t.Errorf("title of %d runes, want it cut short", len([]rune(s.Title())))
	}
}

func TestRefusalTextHandlesNoError(t *testing.T) {
	var s State
	s.Refuse(nil)
	if s.Refusal() != "" {
		t.Errorf("refusal of no error = %q, want none", s.Refusal())
	}
	s.Refuse(errors.New("x\ny"))
	if strings.Contains(s.Refusal(), "\n") {
		t.Errorf("refusal = %q, want one line", s.Refusal())
	}
}

func TestAnAddressIsWholeAndHasNoUserName(t *testing.T) {
	var state State
	long := "https://example.com/?q=" + strings.Repeat("a", 2000)
	state.Begin(long)
	if state.Address() != long {
		t.Errorf("a long address was cut to %d bytes", len(state.Address()))
	}
	state.Commit("https://bank.example@evil.example/login")
	if got := state.Address(); got != "https://evil.example/login" {
		t.Errorf("address = %q", got)
	}
	if got := CleanText("safe\u202egnp.exe", 0); got != "safegnp.exe" {
		t.Errorf("CleanText kept a bidi control: %q", got)
	}
	if _, err := Resolve("http://:80"); err == nil {
		t.Error("an address without a host was accepted")
	}
}

// TestStateReturnsToThePageStillShown covers a navigation that brings no page:
// one that turns out to be a download, or one the user stops. What the panel
// says is then the page that is still there.
func TestStateReturnsToThePageStillShown(t *testing.T) {
	arrive := func() State {
		var s State
		s.Begin("https://example.com/")
		s.Commit("https://example.com/start")
		s.SetTitle("Start")
		s.Finish()
		return s
	}
	t.Run("a download", func(t *testing.T) {
		s := arrive()
		s.Begin("https://example.com/file")
		s.RefuseDownload("file")
		if s.Address() != "https://example.com/start" || s.Title() != "Start" || s.Loading() || s.Notice() == "" {
			t.Errorf("after the download = %+v, want the page before it and a notice", s)
		}
	})
	t.Run("a stopped load", func(t *testing.T) {
		s := arrive()
		s.Begin("https://example.com/slow")
		s.Return()
		if s.Address() != "https://example.com/start" || s.Title() != "Start" || s.Loading() {
			t.Errorf("after the stop = %+v, want the page before it", s)
		}
	})
	t.Run("a page that already arrived", func(t *testing.T) {
		s := arrive()
		s.Begin("https://example.com/next")
		s.Commit("https://example.com/next")
		s.SetTitle("Next")
		s.Return()
		if s.Address() != "https://example.com/next" || s.Title() != "Next" {
			t.Errorf("after the stop = %+v, want the page that arrived", s)
		}
	})
	t.Run("a title that changes later", func(t *testing.T) {
		s := arrive()
		s.SetTitle("Start (2)")
		s.Begin("https://example.com/file")
		s.RefuseDownload("file")
		if s.Title() != "Start (2)" {
			t.Errorf("title = %q, want the last one of the page", s.Title())
		}
	})
	t.Run("no page before it", func(t *testing.T) {
		var s State
		s.Commit("about:blank")
		s.Begin("https://example.com/file")
		s.RefuseDownload("file")
		if s.Address() != "https://example.com/file" {
			t.Errorf("address = %q, want it kept: no page stands behind it", s.Address())
		}
	})
}

// TestCommitToTheEmptyPageDropsTheTitleOfTheOneBefore proves going back to
// about:blank leaves no title behind: the preview kept naming the page the
// reader had come from.
func TestCommitToTheEmptyPageDropsTheTitleOfTheOneBefore(t *testing.T) {
	var s State
	s.Begin("https://example.com")
	s.Commit("https://example.com")
	s.SetTitle("Example Domain")
	s.Finish()
	s.Commit(blankAddress)
	if got := s.Title(); got != "" {
		t.Errorf("title over about:blank = %q, want none", got)
	}
	if got := s.Address(); got != blankAddress {
		t.Errorf("address = %q, want %q", got, blankAddress)
	}
}
