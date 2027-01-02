package studio

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
)

// openShell opens the terminal of a session and waits until its shell runs.
func openShell(t *testing.T) (*wtFake, *Model, *ui.Tester) {
	t.Helper()
	fake := newWTFake(t, worktreeDir(t, "project", "root.txt"))
	fake.addSession(daemonlink.Session{ID: "sess-a", Title: "First session"})
	fake.addSession(daemonlink.Session{ID: "sess-b", Title: "Second session"})
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	click(t, tt, "Open a surface")
	click(t, tt, "Terminal")
	waitRunning(t, model, tt)
	return fake, model, tt
}

func waitRunning(t *testing.T, model *Model, tt *ui.Tester) {
	t.Helper()
	waitUntil(t, tt, 5*time.Second, func() bool {
		status, _ := model.Terminal().Status()
		return status == termRunning
	}, "the shell running")
	tt.Frame()
}

func TestASessionKeepsSeveralTerminals(t *testing.T) {
	fake, model, tt := openShell(t)
	first := model.Terminal()
	click(t, tt, "New terminal tab")
	waitRunning(t, model, tt)
	second := model.Terminal()
	if second == first {
		t.Fatal("the new tab shows the terminal of the first one")
	}
	if got := len(fake.recorded("pty.start")); got != 2 {
		t.Fatalf("pty.start was called %d times, want 2", got)
	}
	for _, call := range fake.recorded("pty.start") {
		if call.params["sessionId"] != "sess-a" {
			t.Errorf("a tab started with %v, want the open session", call.params)
		}
	}
	click(t, tt, "Terminal 1")
	if model.Terminal() != first {
		t.Fatal("pressing the first tab did not show its terminal")
	}
	click(t, tt, "Terminal 2")

	// Another session has tabs of its own, and this one comes back as it was.
	selectWorktreeSession(t, model, "sess-b")
	tt.Frame()
	if got := len(model.terminalTabs(model.terminalKey())); got > 1 {
		t.Fatalf("another session shows %d tabs of its own", got)
	}
	selectWorktreeSession(t, model, "sess-a")
	tt.Frame()
	if model.Terminal() != second {
		t.Fatal("the session did not come back to the tab it was left on")
	}
	if len(fake.endedPTYs()) != 0 || len(fake.closedPTYs()) != 0 {
		t.Fatal("switching tabs or sessions ended a shell")
	}
}

func TestClosingATerminalTabEndsItsShellAlone(t *testing.T) {
	fake, model, tt := openShell(t)
	first := model.Terminal()
	click(t, tt, "New terminal tab")
	waitRunning(t, model, tt)
	click(t, tt, "Close Terminal 2")
	waitUntil(t, tt, 5*time.Second, func() bool { return slices.Contains(fake.closedPTYs(), "pty-2") }, "the daemon told to end the second shell")
	if slices.Contains(fake.closedPTYs(), "pty-1") {
		t.Fatal("closing one tab ended the shell of the other")
	}
	if model.Terminal() != first || len(model.terms) != 1 {
		t.Fatalf("the pane did not turn to the tab that is left (%d terminals)", len(model.terms))
	}
	click(t, tt, "Close Terminal 1")
	waitUntil(t, tt, 5*time.Second, func() bool { return slices.Contains(fake.closedPTYs(), "pty-1") }, "the daemon told to end the last shell")
	tt.Frame()
	if len(model.terms) != 0 {
		t.Fatalf("closing the last tab left %d terminals", len(model.terms))
	}
	if model.shell.Deck().Active() == deck.TabTerminal {
		t.Fatal("the terminal panel stayed open without a terminal")
	}
	if got := len(fake.recorded("pty.start")); got != 2 {
		t.Fatalf("closing started a shell: pty.start was called %d times", got)
	}
}

func TestClosingASessionEndsEveryTerminalOfIt(t *testing.T) {
	fake, model, tt := openShell(t)
	click(t, tt, "New terminal tab")
	waitRunning(t, model, tt)
	model.closeTerminalForSession("sess-a")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(fake.closedPTYs()) == 2 }, "both shells ended")
}

func TestPasteIsBracketedWhenTheProgramAsks(t *testing.T) {
	fake, model, tt := openShell(t)
	term := model.Terminal()
	_, _ = term.screen.Write([]byte("\x1b[?2004h"))
	tt.SetClipboard("one\r\ntwo\x1b[201~\nthree")
	term.el.Focus()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyV)
	want := "\x1b[200~one\rtwo[201~\rthree\x1b[201~"
	waitUntil(t, tt, 5*time.Second, func() bool { return fake.typed("pty-1") == want }, "the bracketed paste")
	if term.pasting != "" {
		t.Error("a bracketed paste asked first")
	}
}

func TestPasteOfSeveralLinesAsksWhenItWouldRun(t *testing.T) {
	fake, model, tt := openShell(t)
	term := model.Terminal()
	tt.SetClipboard("rm a\nrm b\n")
	click(t, tt, "Paste into the terminal")
	tt.Frame()
	if !tt.HasText("Paste 2 lines?") {
		t.Fatalf("no question about the lines: %q", tt.Texts())
	}
	click(t, tt, "Cancel paste")
	term.paste("echo hi")
	waitUntil(t, tt, 5*time.Second, func() bool { return fake.typed("pty-1") == "echo hi" }, "the single line alone")
	click(t, tt, "Paste into the terminal")
	tt.Frame()
	click(t, tt, "Paste all lines")
	waitUntil(t, tt, 5*time.Second, func() bool { return fake.typed("pty-1") == "echo hirm a\rrm b\r" }, "the confirmed lines")
}

func TestALongPasteArrivesWholeAndInOrder(t *testing.T) {
	fake, model, tt := openShell(t)
	text := strings.Repeat("0123456789", 20_000)
	model.Terminal().paste(text)
	model.Terminal().write([]byte("end"))
	waitUntil(t, tt, 10*time.Second, func() bool { return fake.typed("pty-1") == text+"end" }, "the long paste")
}

func TestCopyTakesTheSelectionOrEverything(t *testing.T) {
	fake, model, tt := openShell(t)
	term := model.Terminal()
	_, _ = term.screen.Write([]byte("hello world\r\nsecond"))
	tt.Frame()
	click(t, tt, "Copy the selection or all terminal text")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.Clipboard() == "hello world\nsecond" }, "the whole terminal copied")

	pane, ok := tt.Find("Terminal screen")
	if !ok {
		pane = term.el.Bounds()
	}
	at := func(col, row float32) ui.Point {
		return ui.Point{X: pane.X + terminalPadding + col*term.cellW, Y: pane.Y + terminalPadding + (row+0.5)*term.cellH}
	}
	tt.Drag(at(6.5, 0), at(10.5, 0))
	tt.Frame()
	if got := term.selection(); got != "world" {
		t.Fatalf("the drag selected %q, want world", got)
	}
	tt.Key(ui.Cmd, ui.KeyC)
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.Clipboard() == "world" }, "the selection copied")
	if got := fake.typed("pty-1"); got != "" {
		t.Fatalf("copying typed %q into the shell", got)
	}
	// Without a selection the key is the interrupt again where Ctrl is the
	// command key.
	if ui.Cmd == ui.Ctrl {
		tt.Key(ui.Ctrl, ui.KeyC)
		waitUntil(t, tt, 5*time.Second, func() bool { return fake.typed("pty-1") == "\x03" }, "the interrupt")
	}
}
