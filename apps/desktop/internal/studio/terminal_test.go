package studio

import (
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// shownSize is the size of the screen the terminal draws.
func shownSize(term *terminalSession) termSize {
	cols, rows := term.screen.Size()
	return termSize{cols, rows}
}

// TestAShellIsToldTheSizeThePanelTookWhileItOpened opens the terminal panel on
// a daemon that is slow to answer: the panel measures itself meanwhile, and the
// shell has to end up as large as the screen it is drawn on.
func TestAShellIsToldTheSizeThePanelTookWhileItOpened(t *testing.T) {
	fake := newWTFake(t, worktreeDir(t, "project", "root.txt"))
	fake.addSession(daemonlink.Session{ID: "sess-a", Title: "Root session"})
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	fake.hold()
	click(t, tt, "Open a surface")
	click(t, tt, "Terminal")
	fake.waitHeld(t)
	tt.Frame()
	term := model.Terminal()
	shown := shownSize(term)
	if shown == (termSize{80, 24}) {
		t.Fatalf("the panel took the size the shell starts with, %v, so this test shows nothing", shown)
	}
	fake.release()
	waitUntil(t, tt, 5*time.Second, func() bool {
		status, _ := term.Status()
		return status == termRunning
	}, "the shell running")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return fake.lastSize("pty-1") == shownSize(term)
	}, "the shell told the size the panel shows")
}

// TestASignInIsToldTheSizeThePanelTookWhileItOpened is the same for the
// terminal an account signs in on.
func TestASignInIsToldTheSizeThePanelTookWhileItOpened(t *testing.T) {
	fake := newWTFake(t, worktreeDir(t, "project", "root.txt"))
	model, tt := fake.openWindow(t)
	term := newTerminal(model)
	term.cellW, term.cellH = 8, 16
	fake.hold()
	term.startAccount("acc-1", nil)
	fake.waitHeld(t)
	term.fit(cellsRect(term, 51, 38))
	fake.release()
	waitUntil(t, tt, 5*time.Second, func() bool {
		return fake.lastSize("pty-1") == termSize{51, 38}
	}, "the sign-in told the size the panel shows")
	term.close()
}

// cellsRect is a pane that holds cols by rows cells of term.
func cellsRect(term *terminalSession, cols, rows int) ui.Rect {
	return ui.Rect{
		W: 2*terminalPadding + (float32(cols)+0.5)*term.cellW,
		H: 2*terminalPadding + (float32(rows)+0.5)*term.cellH,
	}
}

// TestDraggingThePanelLeavesTheShellAtTheLastSize resizes a running shell many
// times in a row, as dragging the divider does.
func TestDraggingThePanelLeavesTheShellAtTheLastSize(t *testing.T) {
	fake := newWTFake(t, worktreeDir(t, "project", "root.txt"))
	model, tt := fake.openWindow(t)
	term := newTerminal(model)
	term.cellW, term.cellH = 8, 16
	term.start()
	waitUntil(t, tt, 5*time.Second, func() bool {
		status, _ := term.Status()
		return status == termRunning
	}, "the shell running")
	for cols := 40; cols <= 140; cols++ {
		term.fit(cellsRect(term, cols, 30))
	}
	last := termSize{140, 30}
	waitUntil(t, tt, 5*time.Second, func() bool {
		return fake.lastSize("pty-1") == last
	}, "the shell told the last size")
	// Whatever is still on its way must not put an older size back.
	time.Sleep(200 * time.Millisecond)
	if got := fake.lastSize("pty-1"); got != last {
		t.Fatalf("the shell ends at %v, want the last size %v (told %v)", got, last, fake.toldSizes("pty-1"))
	}
	term.close()
}

// slowSizes is a pseudo-terminal whose first resize takes until it is let go.
type slowSizes struct {
	mu      sync.Mutex
	told    []termSize
	started chan struct{}
	release chan struct{}
}

func newSlowSizes() *slowSizes {
	return &slowSizes{started: make(chan struct{}), release: make(chan struct{})}
}

func (s *slowSizes) resize(cols, rows int) error {
	s.mu.Lock()
	first := len(s.told) == 0
	s.told = append(s.told, termSize{cols, rows})
	s.mu.Unlock()
	if first {
		close(s.started)
		<-s.release
	}
	return nil
}

func (s *slowSizes) sizes() []termSize {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]termSize(nil), s.told...)
}

// waitSizes waits until sizes are what the pseudo-terminal was told.
func waitSizes(t *testing.T, s *slowSizes, want ...termSize) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := s.sizes()
		if len(got) == len(want) {
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("told %v, want %v", got, want)
				}
			}
			return
		}
		if len(got) > len(want) || time.Now().After(deadline) {
			t.Fatalf("told %v, want %v", got, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestASlowResizeIsFollowedByTheNewestSizeAlone holds the first size on its
// way: the sizes asked for meanwhile do not wait in line, do not hold up the
// window, and only the newest follows.
func TestASlowResizeIsFollowedByTheNewestSizeAlone(t *testing.T) {
	slow := newSlowSizes()
	sizer := newPTYSizer(slow.resize, termSize{80, 24})
	sizer.set(termSize{80, 24})
	if got := slow.sizes(); len(got) != 0 {
		t.Fatalf("told %v, want nothing for the size it already has", got)
	}
	sizer.set(termSize{60, 30})
	<-slow.started
	for cols := 61; cols <= 90; cols++ {
		sizer.set(termSize{cols, 30})
	}
	if got := slow.sizes(); len(got) != 1 {
		t.Fatalf("told %v while the first is on its way, want one at a time", got)
	}
	close(slow.release)
	waitSizes(t, slow, termSize{60, 30}, termSize{90, 30})
}

// TestASizeThatComesBackIsToldAgain returns to the size the shell had while
// another one is on its way: the shell has to be told to go back.
func TestASizeThatComesBackIsToldAgain(t *testing.T) {
	slow := newSlowSizes()
	sizer := newPTYSizer(slow.resize, termSize{80, 24})
	sizer.set(termSize{60, 30})
	<-slow.started
	sizer.set(termSize{80, 24})
	close(slow.release)
	waitSizes(t, slow, termSize{60, 30}, termSize{80, 24})
}

// TestARestartedShellIsNotToldTheSizesOfTheOneBefore restarts a terminal and
// checks the new shell gets its own size while the old one gets nothing more.
func TestARestartedShellIsNotToldTheSizesOfTheOneBefore(t *testing.T) {
	fake := newWTFake(t, worktreeDir(t, "project", "root.txt"))
	model, tt := fake.openWindow(t)
	term := newTerminal(model)
	term.cellW, term.cellH = 8, 16
	running := func() bool {
		status, _ := term.Status()
		return status == termRunning
	}
	term.start()
	waitUntil(t, tt, 5*time.Second, running, "the first shell")
	term.fit(cellsRect(term, 100, 30))
	waitUntil(t, tt, 5*time.Second, func() bool { return fake.lastSize("pty-1") == termSize{100, 30} }, "the first shell told its size")
	term.close()
	term.setStatus(termIdle, "")
	term.start()
	term.fit(cellsRect(term, 51, 38))
	waitUntil(t, tt, 5*time.Second, running, "the second shell")
	waitUntil(t, tt, 5*time.Second, func() bool { return fake.lastSize("pty-2") == termSize{51, 38} }, "the second shell told its size")
	if got := fake.lastSize("pty-1"); got != (termSize{100, 30}) {
		t.Errorf("the shell that was replaced was told %v", got)
	}
	term.close()
}
