package studio

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/intellect"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/workspace"
)

// Terminal geometry and style.
const (
	terminalFontSize = 12.5
	terminalPadding  = 10
)

// terminalText is the style of one terminal cell at the base size; the model
// resolves it through typography.go so it follows the terminal font settings.

// Terminal statuses the pane shows.
const (
	termIdle        = "idle"
	termConnecting  = "connecting"
	termRunning     = "running"
	termExited      = "exited"
	termUnavailable = "unavailable"
	termFailed      = "failed"
)

// terminalSession is the native terminal of the deck: a screen model fed by
// a daemon pseudo-terminal, drawn cell by cell on a canvas, typed into
// through the platform input methods so Chinese and other composed text
// lands at the cursor.
type terminalSession struct {
	m      *Model
	screen *workspace.Screen

	mu  sync.Mutex
	pty *daemonlink.PTY
	// sizer tells pty its size. It belongs to that one pseudo-terminal, so a
	// size still on its way to the shell of an earlier start never reaches the
	// one that replaced it.
	sizer *ptySizer
	// asked is the size the start the terminal is on asked the daemon for.
	asked    termSize
	status   string
	detail   string
	exitCode int

	// gen numbers the starts of this terminal: an answer that opens a
	// pseudo-terminal lands only when it belongs to the start the terminal is
	// on, and a start that is no longer on screen closes what comes back.
	gen int

	// composing is the text an input method is composing at the cursor.
	composing  string
	composeAt  int
	el         ui.Element
	origin     ui.Point
	cellW      float32
	cellH      float32
	measureKey string
	size       termSize
	scroll     int
	pending    atomic.Bool
	rev        *atomic.Uint64
	statusRev  *ui.Signal[uint64]
	// key ties the terminal to the session (or folder) whose shell it runs, so
	// switching sessions leaves the shells of the others alive.
	termKey   string
	sessionID string
	root      string
}

// termSize is the size of a terminal in cells.
type termSize struct{ cols, rows int }

// ptySizer tells one pseudo-terminal its size, off the window's thread and one
// size at a time: a size asked for while another is on its way waits, and only
// the newest that waits is sent. The last size the pseudo-terminal hears is
// therefore the last one the pane took.
type ptySizer struct {
	resize func(cols, rows int) error

	mu sync.Mutex
	// want is the newest size asked for, and has the one the pseudo-terminal
	// was told last.
	want, has termSize
	sending   bool
}

// newPTYSizer returns the sizer of a pseudo-terminal that was opened at size.
func newPTYSizer(resize func(cols, rows int) error, size termSize) *ptySizer {
	return &ptySizer{resize: resize, want: size, has: size}
}

// set asks for a size and returns at once.
func (z *ptySizer) set(size termSize) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.want = size
	if z.sending || z.want == z.has {
		return
	}
	z.sending = true
	go z.send()
}

// send tells the pseudo-terminal the newest size until it has it.
func (z *ptySizer) send() {
	z.mu.Lock()
	defer z.mu.Unlock()
	for z.want != z.has {
		size := z.want
		z.mu.Unlock()
		// A resize fails when the terminal is gone, and nothing is left to be
		// told then: the size counts as told, so the loop ends.
		_ = z.resize(size.cols, size.rows)
		z.mu.Lock()
		z.has = size
	}
	z.sending = false
}

// newTerminal builds an idle terminal over an 80 by 24 screen.
func newTerminal(m *Model) *terminalSession {
	t := &terminalSession{m: m, status: termIdle, size: termSize{80, 24}, rev: &atomic.Uint64{}, statusRev: ui.NewSignal(uint64(0))}
	t.screen = workspace.NewScreen(80, 24, func(answer []byte) { t.write(answer) })
	return t
}

// terminalKey names the terminal of the open session, or of the folder when no
// session is open.
func (m *Model) terminalKey() string {
	if session, ok := m.selectedSession(); ok {
		return "session:" + session.ID
	}
	return "dir:" + m.ws.root
}

// Terminal reports the terminal of the open session, creating it on first use.
func (m *Model) Terminal() *terminalSession {
	key := m.terminalKey()
	if m.term != nil && m.term.termKey == key {
		return m.term
	}
	if t := m.terms[key]; t != nil {
		m.term = t
		return t
	}
	t := newTerminal(m)
	t.termKey = key
	t.root = m.ws.root
	if session, ok := m.selectedSession(); ok {
		t.sessionID = session.ID
	}
	if m.terms == nil {
		m.terms = map[string]*terminalSession{}
	}
	m.terms[key] = t
	m.term = t
	return t
}

// syncTerminal points the deck at the terminal of the open session without
// creating one: a terminal the window opened before is shown again.
func (m *Model) syncTerminal() {
	if m.term != nil && m.term.termKey == m.terminalKey() {
		return
	}
	m.term = m.terms[m.terminalKey()]
}

// closeAllTerminals detaches and closes every terminal of the window.
func (m *Model) closeAllTerminals() {
	for key, t := range m.terms {
		t.close()
		delete(m.terms, key)
	}
	m.term = nil
}

// closeTerminalForSession detaches and closes the terminal of one session.
func (m *Model) closeTerminalForSession(sessionID string) {
	if sessionID == "" {
		return
	}
	key := "session:" + sessionID
	if t := m.terms[key]; t != nil {
		t.close()
		delete(m.terms, key)
		if m.term == t {
			m.term = nil
		}
	}
}

// terminalsDaemonLost tells every terminal that the daemon went away.
func (m *Model) terminalsDaemonLost() {
	for _, t := range m.terms {
		t.daemonLost()
	}
	if m.term == nil {
		return
	}
	if _, ok := m.terms[m.term.termKey]; !ok {
		m.term.daemonLost()
	}
}

// Screen reports the terminal's screen model.
func (t *terminalSession) Screen() *workspace.Screen { return t.screen }

// Status reports the terminal state and its detail.
func (t *terminalSession) Status() (string, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.status, t.detail
}

// Composing reports the text being composed at the cursor.
func (t *terminalSession) Composing() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.composing
}

// setStatus records the terminal state, and asks the pane to be built anew:
// what a sign-in offers follows the state it is in.
func (t *terminalSession) setStatus(status, detail string) {
	t.mu.Lock()
	t.status, t.detail = status, detail
	t.mu.Unlock()
	t.changed()
}

// start opens a shell on the daemon in the project root. A demo window has
// no daemon and says so instead of faking a shell.
func (t *terminalSession) start() {
	status, _ := t.Status()
	if status == termConnecting || status == termRunning {
		return
	}
	m := t.m
	if m.mode != ModeLive || m.live.link == nil {
		t.setStatus(termUnavailable, "The native terminal runs shells through the background service. Start the background service and reopen Studio to get a live shell.")
		return
	}
	link := m.live.link
	// The folder and the session of the shell are fixed at the start: a
	// conversation switch while the daemon opens it must not move it.
	root, sessionID := t.root, t.sessionID
	if sessionID == "" && t.termKey == m.terminalKey() {
		root = m.ws.root
	}
	if t.termKey == m.terminalKey() && m.ws.gone {
		status, detail := t.Status()
		if status != termFailed || detail != m.ws.goneReason {
			t.setStatus(termFailed, m.ws.goneReason)
			m.refresh()
		}
		return
	}
	if session, ok := m.selectedSession(); ok && t.termKey == "session:"+session.ID && sessionID == "" {
		sessionID = session.ID
	}
	t.setStatus(termConnecting, "Opening a shell through the background service")
	gen, size := t.beginStart(), t.size
	start := daemonlink.PTYStart{Cols: uint16(size.cols), Rows: uint16(size.rows)}
	if sessionID != "" {
		start.SessionID = sessionID
	} else {
		start.Dir = root
	}
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		pty, session, err := link.StartPTY(ctx, start, daemonlink.PTYHandlers{
			Output: func(data []byte) {
				if !t.on(gen) {
					return
				}
				_, _ = t.screen.Write(data)
				t.changed()
			},
			Title: func(_ string) {
				t.changed()
			},
			Exit: func(code int) {
				t.end(gen, code, fmt.Sprintf("Process exited with code %d", code))
			},
		})
		return func() {
			if err != nil {
				if !t.takes(gen) {
					return
				}
				t.setStatus(termFailed, "Could not open a shell: "+err.Error())
				m.refresh()
				return
			}
			if !t.adopt(pty, gen, "Shell "+session.ID+" in "+displayRoot(root)) {
				// The terminal was closed, started again, or its shell ended
				// before this answer landed: nothing on screen holds the
				// shell, so the daemon must not keep it either.
				_ = pty.Close()
				return
			}
			m.refresh()
		}
	})
}

// beginStart takes the number of one start of the terminal, which the answer
// of the daemon is matched against when it lands, and notes the size the start
// asks for.
func (t *terminalSession) beginStart() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.gen++
	t.exitCode = 0
	t.asked = t.size
	return t.gen
}

// takes reports whether the answer of the start numbered gen may still land:
// a terminal that was closed or started again, or whose process already
// ended, takes no answer.
func (t *terminalSession) takes(gen int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return gen == t.gen && t.status != termExited
}

// adopt gives the terminal the pseudo-terminal the daemon just opened, and
// tells it the size the pane took while it opened. It reports false, for the
// caller to close pty, when the answer does not belong to the start the
// terminal is on.
func (t *terminalSession) adopt(pty *daemonlink.PTY, gen int, detail string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if gen != t.gen || t.status == termExited {
		return false
	}
	t.pty, t.sizer = pty, newPTYSizer(pty.Resize, t.asked)
	t.sizer.set(t.size)
	t.status, t.detail = termRunning, detail
	return true
}

// on reports whether the terminal is still on the start numbered gen, so what
// the process of an earlier start has yet to say never reaches the screen of
// the one that replaced it.
func (t *terminalSession) on(gen int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return gen == t.gen
}

// end records that the process of the start numbered gen ended with code. It
// reports false, and changes nothing, when the terminal moved on from it.
func (t *terminalSession) end(gen, code int, detail string) bool {
	t.mu.Lock()
	if gen != t.gen {
		t.mu.Unlock()
		return false
	}
	t.status, t.exitCode, t.detail = termExited, code, detail
	t.pty, t.sizer = nil, nil
	t.mu.Unlock()
	t.changed()
	return true
}

// startAccount opens the sign-in of one added account in place of a shell:
// the daemon runs the command of the agent in the settings folder of the
// account and puts the variable of the account in its environment, so the
// credentials stay with the agent and never pass through HoneyComb. ended is
// called with the code the sign-in ended with, whichever way it ends.
func (t *terminalSession) startAccount(accountID string, ended func(code int)) {
	status, _ := t.Status()
	if status == termConnecting || status == termRunning {
		return
	}
	m := t.m
	if m.mode != ModeLive || m.live.link == nil {
		t.setStatus(termUnavailable, "The sign-in runs through the background service. Start the background service and reopen Studio to sign an account in.")
		return
	}
	t.setStatus(termConnecting, "Opening the sign-in through the background service")
	link := m.live.link
	gen, size := t.beginStart(), t.size
	// A sign-in that starts again shows its own output, not the one of the
	// attempt before it.
	t.mu.Lock()
	t.scroll = 0
	t.mu.Unlock()
	_, _ = t.screen.Write([]byte("[2J[H"))
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		pty, session, err := link.StartPTY(ctx, daemonlink.PTYStart{AccountID: accountID, Cols: uint16(size.cols), Rows: uint16(size.rows)}, daemonlink.PTYHandlers{
			Output: func(data []byte) {
				if !t.on(gen) {
					return
				}
				_, _ = t.screen.Write(data)
				t.changed()
			},
			Title: func(_ string) {
				t.changed()
			},
			Exit: func(code int) {
				if t.end(gen, code, fmt.Sprintf("The sign-in ended with code %d", code)) && ended != nil {
					ended(code)
				}
			},
		})
		return func() {
			if err != nil {
				if !t.takes(gen) {
					return
				}
				t.setStatus(termFailed, "Could not open the sign-in: "+err.Error())
				m.refresh()
				return
			}
			if !t.adopt(pty, gen, "Sign-in "+session.ID) {
				// The terminal was closed or started again, or the sign-in
				// ended, before this answer landed: nothing on screen holds
				// it, so the daemon must not keep it either.
				_ = pty.Close()
				return
			}
			m.refresh()
		}
	})
}

// displayRoot shortens a root for the status line.
func displayRoot(root string) string {
	if root == "" {
		return "the daemon's directory"
	}
	return root
}

// changed asks the window to repaint the terminal, once per frame however
// many output chunks arrive.
func (t *terminalSession) changed() {
	t.rev.Add(1)
	post := t.m.post
	if post == nil || !t.pending.CompareAndSwap(false, true) {
		return
	}
	post(func() {
		t.pending.Store(false)
		t.statusRev.Set(t.statusRev.Peek() + 1)
		t.el.Repaint()
	})
}

// write sends bytes to the shell.
func (t *terminalSession) write(data []byte) {
	t.mu.Lock()
	pty := t.pty
	t.mu.Unlock()
	if pty == nil || len(data) == 0 {
		return
	}
	go func() { _ = pty.Write(data) }()
}

// daemonLost ends a shell whose daemon is gone: it ended with it.
func (t *terminalSession) daemonLost() {
	if t == nil {
		return
	}
	if status, _ := t.Status(); status != termRunning && status != termConnecting {
		return
	}
	t.close()
	t.setStatus(termFailed, "The shell ended together with the background service.")
	t.changed()
}

// close detaches from the shell, and takes the number of the start it is on
// with it, so an answer that is still on its way lands nowhere and the daemon
// is told to close that shell.
func (t *terminalSession) close() {
	t.mu.Lock()
	t.gen++
	pty := t.pty
	t.pty, t.sizer = nil, nil
	t.mu.Unlock()
	if pty != nil {
		_ = pty.Close()
	}
}

// closeTerminal closes every terminal the window opened, and the sign-in
// terminal of an account, if one was open.
func (m *Model) closeTerminal() {
	m.closeAllTerminals()
	if m.signIn != nil {
		// A sign-in answer still on its way must not reopen the panel the
		// window is closing.
		m.accounts.signInAsked++
		m.signIn.term.close()
		m.signIn = nil
	}
}

// measure reads the monospace cell size once per theme or font change.
func (t *terminalSession) measure(p *ui.Painter) {
	key := t.m.terminalMeasureKey()
	if t.cellW > 0 && t.measureKey == key {
		return
	}
	t.measureKey = key
	layout := p.ShapeText("0123456789", t.m.terminalConstText(terminalFontSize), 0)
	t.cellW = layout.Width / 10
	t.cellH = float32(math.Ceil(float64(layout.Height) * 1.15))
	if t.cellW <= 0 {
		t.cellW, t.cellH = 7.5, 16
	}
}

// fit resizes the screen and the shell to the pane, in cells.
func (t *terminalSession) fit(r ui.Rect) {
	if t.cellW <= 0 {
		return
	}
	cols := int((r.W - 2*terminalPadding) / t.cellW)
	rows := int((r.H - 2*terminalPadding) / t.cellH)
	if cols < 10 || rows < 3 {
		return
	}
	size := termSize{cols, rows}
	if size == t.size {
		return
	}
	t.screen.Resize(cols, rows)
	t.mu.Lock()
	t.size = size
	if t.sizer != nil {
		t.sizer.set(size)
	}
	t.mu.Unlock()
	if post := t.m.post; post != nil {
		post(func() { t.statusRev.Set(t.statusRev.Peek() + 1) })
	}
}

// paint draws the screen, the cursor and the composition.
func (t *terminalSession) paint(p *ui.Painter, r ui.Rect) {
	pal := t.m.pal.Peek()
	t.measure(p)
	t.origin = ui.Point{X: r.X + terminalPadding, Y: r.Y + terminalPadding}
	t.fit(r)
	p.Fill(r, pal.Token("bgSurface"), 0)
	rows := t.screen.View(t.scroll)
	ox, oy := t.origin.X, t.origin.Y
	for y, row := range rows {
		top := oy + float32(y)*t.cellH
		for _, span := range workspace.Spans(row) {
			fg, bg := t.spanColors(pal, span)
			x := ox + float32(span.Col)*t.cellW
			if bg != nil {
				p.Fill(ui.Rect{X: x, Y: top, W: float32(span.Width) * t.cellW, H: t.cellH}, *bg, 0)
			}
			text := strings.TrimRight(span.Text, " ")
			if text == "" {
				continue
			}
			st := t.m.terminalConstText(terminalFontSize)
			if span.Bold {
				st = t.m.terminalConstText(terminalFontSize, s.FontWeight(s.Bold))
			}
			t.paintText(p, text, st, x, top+1, fg)
		}
	}
	cx, cy, visible := t.screen.Cursor()
	composing := t.Composing()
	if status, _ := t.Status(); status == termRunning && t.scroll == 0 && (visible || composing != "") {
		x := ox + float32(cx)*t.cellW
		top := oy + float32(cy)*t.cellH
		if composing != "" {
			width := float32(workspace.ColumnOf(composing, len([]rune(composing)))) * t.cellW
			p.Fill(ui.Rect{X: x, Y: top, W: width, H: t.cellH}, pal.Token("bgElevated"), 2)
			t.paintText(p, composing, t.m.terminalConstText(terminalFontSize), x, top+1, pal.Token("textPrimary"))
			p.Fill(ui.Rect{X: x, Y: top + t.cellH - 2, W: width, H: 1.5}, pal.Token("accentHoney"), 0)
		} else {
			p.Fill(ui.Rect{X: x, Y: top, W: t.cellW, H: t.cellH}, pal.Token("accentHoney"), 1)
		}
	}
}

// paintText draws text from x on with every character in its own cells. One
// that fills two cells sits in the middle of them.
func (t *terminalSession) paintText(p *ui.Painter, text string, st s.Attr, x, y float32, color s.Color) {
	for _, run := range workspace.GridRuns(text) {
		layout := p.ShapeText(run.Text, st, 0)
		left := x + float32(run.Col)*t.cellW
		if run.Width == 2 {
			left += max(0, (2*t.cellW-layout.Width)/2)
		}
		p.Text(layout, left, y, color)
	}
}

// spanColors resolves a span's colours on the active palette.
func (t *terminalSession) spanColors(pal *Palette, span workspace.Span) (s.Color, *s.Color) {
	fg := t.cellColor(pal, span.FG, "textPrimary")
	var bg *s.Color
	if span.BG != workspace.DefaultColor {
		c := t.cellColor(pal, span.BG, "bgSurface")
		bg = &c
	}
	if span.Inverse {
		inverted := fg
		background := pal.Token("bgSurface")
		if bg != nil {
			background = *bg
		}
		fg = background
		bg = &inverted
	}
	return fg, bg
}

// cellColor maps a cell colour onto the palette: the sixteen ANSI colours
// come from the theme, the 6x6x6 cube and grey ramp and true colours are
// computed.
func (t *terminalSession) cellColor(pal *Palette, value int32, fallback string) s.Color {
	switch {
	case value == workspace.DefaultColor:
		return pal.Token(fallback)
	case value&workspace.TrueColor != 0:
		return s.RGBA(uint8(value>>16), uint8(value>>8), uint8(value), 1)
	case value < 16:
		return pal.ANSI(int(value))
	case value < 232:
		v := int(value) - 16
		level := func(n int) uint8 {
			if n == 0 {
				return 0
			}
			return uint8(55 + n*40)
		}
		return s.RGBA(level(v/36), level((v/6)%6), level(v%6), 1)
	default:
		g := uint8(8 + (int(value)-232)*10)
		return s.RGBA(g, g, g, 1)
	}
}

// InsertText sends committed text, typed or composed, to the shell.
func (t *terminalSession) InsertText(text string, _ bool, _, _ int) {
	// The terminal owns the keyboard without a text input of its own, so this
	// is where typing in it reaches the Intellect: every commit renews the
	// cool down, and no automatic follow takes the terminal away mid-command.
	t.m.noteIntellectInput(intellect.FocusTerminal)
	t.mu.Lock()
	t.composing = ""
	t.mu.Unlock()
	t.scroll = 0
	t.write([]byte(strings.ReplaceAll(text, "\n", "\r")))
	t.el.Repaint()
}

// Compose shows what an input method composes at the cursor.
func (t *terminalSession) Compose(text string, caret int, _ bool, _, _ int) {
	t.mu.Lock()
	t.composing, t.composeAt = text, caret
	t.mu.Unlock()
	t.el.Repaint()
}

// EndComposition drops the composition when the terminal loses the focus.
func (t *terminalSession) EndComposition() {
	t.mu.Lock()
	t.composing = ""
	t.mu.Unlock()
	t.el.Repaint()
}

// TextInputState tells input methods where the cursor is, in the window, so
// the candidate window opens at the terminal cursor.
func (t *terminalSession) TextInputState() ui.TextInputState {
	cx, cy, _ := t.screen.Cursor()
	t.mu.Lock()
	composing, at := t.composing, t.composeAt
	t.mu.Unlock()
	offset := 0
	if composing != "" {
		offset = workspace.ColumnOf(composing, at)
	}
	cellW, cellH := t.cellW, t.cellH
	if cellW <= 0 {
		cellW, cellH = 7.5, 16
	}
	caret := ui.Rect{X: t.origin.X + float32(cx+offset)*cellW, Y: t.origin.Y + float32(cy)*cellH, W: 1, H: cellH}
	rows := t.screen.View(0)
	line := ""
	if cy < len(rows) {
		line = workspace.RowText(rows[cy])
	}
	index := len([]rune(line))
	return ui.TextInputState{Caret: caret, Text: line, Start: index, End: index}
}

// key sends the keys input methods do not type: Enter, arrows, editing keys
// and control chords.
func (t *terminalSession) key(k ui.KeyEvent) bool {
	if t.Composing() != "" {
		return false
	}
	name := ""
	switch k.Key {
	case ui.KeyEnter:
		name = "enter"
	case ui.KeyBackspace:
		name = "backspace"
	case ui.KeyTab:
		name = "tab"
	case ui.KeyEscape:
		name = "escape"
	case ui.KeyUp:
		name = "up"
	case ui.KeyDown:
		name = "down"
	case ui.KeyLeft:
		name = "left"
	case ui.KeyRight:
		name = "right"
	case ui.KeyHome:
		name = "home"
	case ui.KeyEnd:
		name = "end"
	case ui.KeyDelete:
		name = "delete"
	case ui.KeyPageUp:
		if k.Mods&ui.Shift != 0 {
			t.scrollBy(t.size.rows / 2)
			return true
		}
		name = "pageup"
	case ui.KeyPageDown:
		if k.Mods&ui.Shift != 0 {
			t.scrollBy(-t.size.rows / 2)
			return true
		}
		name = "pagedown"
	}
	ctrl := k.Mods&ui.Ctrl != 0 && k.Mods&ui.Super == 0
	if name == "" && ctrl && k.Key >= ui.KeyA && k.Key <= ui.KeyZ {
		name = string(rune('a' + int(k.Key-ui.KeyA)))
	}
	data := workspace.KeyBytes(name, ctrl)
	if data == nil {
		return false
	}
	// Enter, the arrows and the control chords are typing in the terminal
	// too: each one renews the cool down, so a long session at the prompt
	// never has the terminal taken away from it.
	t.m.noteIntellectInput(intellect.FocusTerminal)
	t.scroll = 0
	t.write(data)
	return true
}

// scrollBy moves the scrollback view.
func (t *terminalSession) scrollBy(lines int) {
	t.scroll += lines
	if t.scroll < 0 {
		t.scroll = 0
	}
	if max := t.screen.Scrollback(); t.scroll > max {
		t.scroll = max
	}
	t.el.Repaint()
}

// terminalPane draws the native terminal: a status bar over a focusable
// canvas that takes typed and composed text. While the sign-in of an added
// account runs, the panel shows that sign-in; the terminal the person uses
// stays open and the panel shows it again once the sign-in ends.
func (m *Model) terminalPane() {
	if signIn := m.signIn; signIn != nil {
		m.signInPane(signIn)
		return
	}
	term := m.Terminal()
	term.start()
	if status, detail := term.Status(); status == termUnavailable {
		ui.Column().Style(s.Width(s.Fill), s.Padding(18), s.Gap(12)).Children(func() {
			ui.Text(detail).Style(m.uiText(15, s.SingleLine(false)), s.TextColor(m.tok("textPrimary")))
			m.serviceRow("")
		})
		return
	}
	m.terminalStatusRow(term, func() {
		m.textButton("Restart", func() bool { return false }, func() {
			term.close()
			term.setStatus(termIdle, "")
			term.start()
			m.refresh()
		}).Label("Restart terminal")
	})
	m.terminalCanvas(term)
}

// terminalStatusRow draws the status line of a terminal: what it runs, how
// large it is, and the action beside them.
func (m *Model) terminalStatusRow(term *terminalSession, trailing func()) {
	ui.Row().Style(s.MinHeight(40), s.Align(s.Center), s.NoShrink(true), s.Padding(0, 12), s.Gap(8), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline"))).Children(func() {
		ui.Text(func() string {
			m.rev.Get()
			term.statusRev.Get()
			status, detail := term.Status()
			title := term.screen.Title()
			if title != "" && status == termRunning {
				return title + "  " + detail
			}
			if detail == "" {
				return status
			}
			return detail
		}).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textSecondary"))).TooltipTruncated()
		ui.Text(func() string {
			m.rev.Get()
			term.statusRev.Get()
			cols, rows := term.screen.Size()
			return fmt.Sprintf("%dx%d", cols, rows)
		}).Style(m.terminalText(11), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
		trailing()
	})
}

// signInPane draws the sign-in terminal of one added account: the agent and
// the account it is for, what the person does in it, and a way to close it or
// try it again once it failed. The terminal the person uses is untouched and
// comes back once the sign-in ends well.
func (m *Model) signInPane(signIn *signInSession) {
	term := signIn.term
	ui.Row().Style(s.MinHeight(40), s.Align(s.Center), s.NoShrink(true), s.Padding(0, 12), s.Gap(8), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline"))).Children(func() {
		ui.Text(func() string {
			m.rev.Get()
			term.statusRev.Get()
			label := signIn.title()
			if status, detail := term.Status(); (status == termFailed || status == termExited) && detail != "" {
				return label + "  " + detail
			}
			return label
		}).Style(m.metaText(), s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textSecondary")))
		ui.Dynamic(func() {
			// The sign-in may fail or end long after the pane was built, so
			// the second try appears with the state that asks for it.
			term.statusRev.Get()
			if status, _ := term.Status(); status == termFailed || status == termExited {
				m.textButton("Try again", func() bool { return false }, func() {
					m.retrySignIn(signIn)
				}).Label("Try the sign-in again")
			}
		})
		m.textButton("Close sign-in", func() bool { return false }, func() {
			m.closeSignIn()
		}).Label("Close the sign-in terminal")
	})
	if signIn.hint != "" {
		ui.Text(signIn.hint).Style(
			m.metaText(), s.SingleLine(false), s.NoShrink(true), s.Padding(6, 12), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
			s.TextColor(m.tok("textSecondary")),
		)
	}
	m.terminalCanvas(term)
}

// terminalCanvas is the focusable screen of one terminal: it draws the cells
// and takes typed and composed text.
func (m *Model) terminalCanvas(term *terminalSession) {
	el := ui.Box().Label("Terminal screen").Focusable().Role(ui.RoleTextField).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Cursor(s.CursorText), s.Background(m.tok("bgSurface")),
	)
	term.el = el
	el.TextClient(term).Draw(func(p *ui.Painter, r ui.Rect) {
		term.rev.Load()
		term.paint(p, r)
	}).OnKey(term.key).OnPointer(func(e ui.PointerEvent) {
		if e.Kind == ui.PointerPress {
			el.Focus()
		}
	}).OnScroll(func(e ui.ScrollEvent) bool {
		if term.cellH <= 0 {
			return false
		}
		lines := int(e.DY / term.cellH)
		if lines == 0 {
			return true
		}
		term.scrollBy(lines)
		return true
	})
	ui.Effect(func() {
		m.pal.Get()
		m.appearance()
		term.cellW = 0
		el.Repaint()
	})
}
