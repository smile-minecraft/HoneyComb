package workspace

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/text/width"
)

// Colour values of a terminal cell. A value below zero is the theme's default
// colour, 0 to 255 is an xterm palette index, and TrueColor marks a 24-bit
// RGB value in the low bits.
const (
	DefaultColor int32 = -1
	TrueColor    int32 = 1 << 24
)

// MaxScrollback is how many lines scrolled off the top a screen keeps.
const MaxScrollback = 2000

// Cell is one character cell of the terminal grid. A wide character fills
// two cells: the first holds the rune, the second is a continuation.
type Cell struct {
	R            rune
	FG, BG       int32
	Bold         bool
	Inverse      bool
	Continuation bool
	// Wrapped marks the last cell of a row whose line goes on in the next row.
	Wrapped bool
}

// blank is the empty cell.
func blank() Cell { return Cell{R: ' ', FG: DefaultColor, BG: DefaultColor} }

// Span is a run of cells sharing one style, for drawing.
type Span struct {
	Text    string
	Col     int
	Width   int
	FG, BG  int32
	Bold    bool
	Inverse bool
}

// parser states of the escape sequence machine.
type parseState int

const (
	stateGround parseState = iota
	stateEscape
	stateCSI
	stateOSC
	stateOSCEscape
	stateCharset
)

// Screen is an xterm-compatible terminal screen model: it parses the byte
// stream of a pseudo-terminal (UTF-8 text, C0 controls, CSI and OSC
// sequences, SGR colours, the alternate screen and scroll regions) into a grid
// of cells the deck draws natively. It is safe for concurrent use.
type Screen struct {
	mu sync.Mutex

	cols, rows int
	main       [][]Cell
	alt        [][]Cell
	altActive  bool
	scrollback [][]Cell
	// dropped counts the lines that left the scrollback for good, so a line
	// keeps its number while the screen scrolls.
	dropped int

	cx, cy           int
	savedX, savedY   int
	wrapPending      bool
	cursorHidden     bool
	top, bottom      int
	pen              Cell
	state            parseState
	params           []byte
	osc              []byte
	partial          []byte
	title            string
	reply            func([]byte)
	written          int
	bracketedPasting bool
}

// NewScreen builds a blank screen of cols by rows cells. reply, which may be
// nil, receives the answers to device queries such as the cursor position.
func NewScreen(cols, rows int, reply func([]byte)) *Screen {
	s := &Screen{reply: reply}
	s.resize(clampSize(cols, 2, 1000), clampSize(rows, 1, 1000))
	s.pen = blank()
	return s
}

func clampSize(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// newGrid allocates rows of blank cells.
func newGrid(cols, rows int) [][]Cell {
	grid := make([][]Cell, rows)
	for y := range grid {
		grid[y] = newRow(cols)
	}
	return grid
}

func newRow(cols int) []Cell {
	row := make([]Cell, cols)
	for x := range row {
		row[x] = blank()
	}
	return row
}

// Size reports the grid size in cells.
func (s *Screen) Size() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cols, s.rows
}

// Resize changes the grid size, keeping the text that still fits.
func (s *Screen) Resize(cols, rows int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resize(clampSize(cols, 2, 1000), clampSize(rows, 1, 1000))
}

func (s *Screen) resize(cols, rows int) {
	// fit carries the main grid over, pushing rows that no longer fit into the
	// scrollback; the alternate grid is always redrawn by its program.
	fit := func(grid [][]Cell) [][]Cell {
		next := newGrid(cols, rows)
		offset := 0
		if len(grid) > rows {
			offset = len(grid) - rows
			for _, row := range grid[:offset] {
				s.pushScrollback(row)
			}
		}
		for y := 0; y < rows && y+offset < len(grid); y++ {
			copy(next[y], grid[y+offset])
			for x := len(grid[y+offset]); x < cols; x++ {
				next[y][x] = blank()
			}
		}
		if offset > 0 {
			s.cy -= offset
		}
		return next
	}
	if s.main == nil {
		s.main = newGrid(cols, rows)
		s.alt = newGrid(cols, rows)
	} else {
		s.main = fit(s.main)
		s.alt = newGrid(cols, rows)
	}
	s.cols, s.rows = cols, rows
	s.top, s.bottom = 0, rows-1
	s.cx = clampSize(s.cx, 0, cols-1)
	s.cy = clampSize(s.cy, 0, rows-1)
	s.wrapPending = false
}

// grid reports the active grid.
func (s *Screen) grid() [][]Cell {
	if s.altActive {
		return s.alt
	}
	return s.main
}

// Title reports the last window title the program set.
func (s *Screen) Title() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.title
}

// Cursor reports the cursor cell and whether it is shown.
func (s *Screen) Cursor() (int, int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cx, s.cy, !s.cursorHidden
}

// Written reports how many bytes the screen consumed.
func (s *Screen) Written() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.written
}

// AltScreen reports whether a full-screen program switched to the alternate
// screen.
func (s *Screen) AltScreen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.altActive
}

// Write feeds terminal output into the screen.
func (s *Screen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.written += len(p)
	data := p
	if len(s.partial) > 0 {
		data = append(append([]byte(nil), s.partial...), p...)
		s.partial = nil
	}
	for i := 0; i < len(data); {
		b := data[i]
		if s.state != stateGround || b < 0x80 {
			s.feedByte(b)
			i++
			continue
		}
		if !utf8.FullRune(data[i:]) {
			s.partial = append(s.partial, data[i:]...)
			break
		}
		r, size := utf8.DecodeRune(data[i:])
		s.print(r)
		i += size
	}
	return len(p), nil
}

// feedByte advances the escape sequence machine by one byte.
func (s *Screen) feedByte(b byte) {
	switch s.state {
	case stateGround:
		s.ground(b)
	case stateEscape:
		s.escape(b)
	case stateCSI:
		if b >= 0x40 && b <= 0x7e {
			s.csi(b)
			s.state = stateGround
			return
		}
		if len(s.params) < 64 {
			s.params = append(s.params, b)
		}
	case stateOSC:
		switch b {
		case 0x07:
			s.endOSC()
		case 0x1b:
			s.state = stateOSCEscape
		default:
			if len(s.osc) < 4096 {
				s.osc = append(s.osc, b)
			}
		}
	case stateOSCEscape:
		s.endOSC()
		if b != '\\' {
			s.escape(b)
		}
	case stateCharset:
		s.state = stateGround
	}
}

// ground handles a byte outside any sequence.
func (s *Screen) ground(b byte) {
	switch b {
	case 0x1b:
		s.state = stateEscape
	case '\r':
		s.cx, s.wrapPending = 0, false
	case '\n', 0x0b, 0x0c:
		s.lineFeed()
	case 0x08:
		if s.cx > 0 {
			s.cx--
		}
		s.wrapPending = false
	case '\t':
		next := (s.cx/8 + 1) * 8
		s.cx = clampSize(next, 0, s.cols-1)
		s.wrapPending = false
	case 0x07, 0x00, 0x0e, 0x0f:
	default:
		if b >= 0x20 && b < 0x7f {
			s.print(rune(b))
		}
	}
}

// escape handles the byte after ESC.
func (s *Screen) escape(b byte) {
	s.state = stateGround
	switch b {
	case '[':
		s.state = stateCSI
		s.params = s.params[:0]
	case ']':
		s.state = stateOSC
		s.osc = s.osc[:0]
	case '(', ')', '*', '+':
		s.state = stateCharset
	case '7':
		s.savedX, s.savedY = s.cx, s.cy
	case '8':
		s.cx, s.cy = s.savedX, s.savedY
	case 'D':
		s.lineFeed()
	case 'E':
		s.cx = 0
		s.lineFeed()
	case 'M':
		if s.cy == s.top {
			s.scrollDown(1)
		} else if s.cy > 0 {
			s.cy--
		}
	case 'c':
		s.reset()
	}
}

// reset returns the screen to its power-on state.
func (s *Screen) reset() {
	s.main = newGrid(s.cols, s.rows)
	s.alt = newGrid(s.cols, s.rows)
	s.altActive = false
	s.cx, s.cy = 0, 0
	s.top, s.bottom = 0, s.rows-1
	s.pen = blank()
	s.cursorHidden = false
	s.wrapPending = false
}

// endOSC applies an operating system command; only window titles matter.
func (s *Screen) endOSC() {
	s.state = stateGround
	body := string(s.osc)
	if code, text, ok := strings.Cut(body, ";"); ok && (code == "0" || code == "2") {
		s.title = text
	}
}

// RuneWidth reports how many cells a rune fills: two for East Asian wide and
// full-width characters and for emoji, zero for combining marks, one otherwise.
func RuneWidth(r rune) int {
	switch {
	case r == 0:
		return 0
	case r >= 0x0300 && r <= 0x036f, r >= 0x200b && r <= 0x200f, r >= 0xfe00 && r <= 0xfe0f:
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}

// print writes one rune at the cursor.
func (s *Screen) print(r rune) {
	width := RuneWidth(r)
	if width == 0 {
		return
	}
	if s.wrapPending {
		s.grid()[s.cy][s.cols-1].Wrapped = true
		s.cx = 0
		s.lineFeed()
		s.wrapPending = false
	}
	if width == 2 && s.cx == s.cols-1 {
		// The cell holds nothing the program wrote: the character that did not
		// fit starts the next row.
		gap := s.styled(0)
		gap.Wrapped = true
		s.grid()[s.cy][s.cx] = gap
		s.cx = 0
		s.lineFeed()
	}
	row := s.grid()[s.cy]
	s.clearWide(row, s.cx)
	row[s.cx] = s.styled(r)
	if width == 2 {
		s.clearWide(row, s.cx+1)
		cont := s.styled(0)
		cont.Continuation = true
		row[s.cx+1] = cont
	}
	s.cx += width
	if s.cx >= s.cols {
		s.cx = s.cols - 1
		s.wrapPending = true
	}
}

// clearWide blanks the other half of a wide character overwritten at x.
func (s *Screen) clearWide(row []Cell, x int) {
	if x < 0 || x >= len(row) {
		return
	}
	if row[x].Continuation && x > 0 {
		row[x-1] = s.styled(' ')
	} else if x+1 < len(row) && row[x+1].Continuation {
		row[x+1] = s.styled(' ')
	}
}

// styled makes a cell in the current pen.
func (s *Screen) styled(r rune) Cell {
	cell := s.pen
	cell.R = r
	cell.Continuation, cell.Wrapped = false, false
	return cell
}

// lineFeed moves the cursor down one line, scrolling the region at its end.
func (s *Screen) lineFeed() {
	s.wrapPending = false
	if s.cy == s.bottom {
		s.scrollUp(1)
		return
	}
	if s.cy < s.rows-1 {
		s.cy++
	}
}

// pushScrollback keeps a line scrolled off the main screen.
func (s *Screen) pushScrollback(row []Cell) {
	s.scrollback = append(s.scrollback, append([]Cell(nil), row...))
	if len(s.scrollback) > MaxScrollback {
		s.dropped += len(s.scrollback) - MaxScrollback
		s.scrollback = append([][]Cell(nil), s.scrollback[len(s.scrollback)-MaxScrollback:]...)
	}
}

// scrollUp scrolls the region up by n lines.
func (s *Screen) scrollUp(n int) {
	grid := s.grid()
	for i := 0; i < n; i++ {
		if s.top == 0 && !s.altActive {
			s.pushScrollback(grid[s.top])
		}
		copy(grid[s.top:s.bottom], grid[s.top+1:s.bottom+1])
		grid[s.bottom] = newRow(s.cols)
	}
}

// scrollDown scrolls the region down by n lines.
func (s *Screen) scrollDown(n int) {
	grid := s.grid()
	for i := 0; i < n; i++ {
		copy(grid[s.top+1:s.bottom+1], grid[s.top:s.bottom])
		grid[s.top] = newRow(s.cols)
	}
}

// csiParams parses the numeric parameters of a CSI sequence.
func (s *Screen) csiParams() (bool, []int) {
	raw := string(s.params)
	private := strings.HasPrefix(raw, "?") || strings.HasPrefix(raw, ">")
	raw = strings.TrimLeft(raw, "?>=")
	if raw == "" {
		return private, nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == ';' || r == ':' })
	out := make([]int, 0, len(parts))
	for _, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil {
			n = 0
		}
		out = append(out, n)
	}
	return private, out
}

// param reports the i-th parameter, or def when absent or zero.
func param(params []int, i, def int) int {
	if i < len(params) && params[i] > 0 {
		return params[i]
	}
	return def
}

// csi applies one control sequence.
func (s *Screen) csi(final byte) {
	private, params := s.csiParams()
	switch final {
	case 'm', 'n', 'c', 'h', 'l', 'p', 'q', 's', 't':
		// Colours, modes, queries and cursor shapes leave the cursor where it is, so a line
		// that is full still wraps before its next character.
	default:
		s.wrapPending = false
	}
	grid := s.grid()
	switch final {
	case 'A':
		s.cy = clampSize(s.cy-param(params, 0, 1), 0, s.rows-1)
	case 'B', 'e':
		s.cy = clampSize(s.cy+param(params, 0, 1), 0, s.rows-1)
	case 'C', 'a':
		s.cx = clampSize(s.cx+param(params, 0, 1), 0, s.cols-1)
	case 'D':
		s.cx = clampSize(s.cx-param(params, 0, 1), 0, s.cols-1)
	case 'E':
		s.cx, s.cy = 0, clampSize(s.cy+param(params, 0, 1), 0, s.rows-1)
	case 'F':
		s.cx, s.cy = 0, clampSize(s.cy-param(params, 0, 1), 0, s.rows-1)
	case 'G', '`':
		s.cx = clampSize(param(params, 0, 1)-1, 0, s.cols-1)
	case 'd':
		s.cy = clampSize(param(params, 0, 1)-1, 0, s.rows-1)
	case 'H', 'f':
		s.cy = clampSize(param(params, 0, 1)-1, 0, s.rows-1)
		s.cx = clampSize(param(params, 1, 1)-1, 0, s.cols-1)
	case 'J':
		s.eraseDisplay(param(params, 0, 0))
	case 'K':
		s.eraseLine(grid[s.cy], param(params, 0, 0))
	case 'X':
		n := param(params, 0, 1)
		for x := s.cx; x < s.cx+n && x < s.cols; x++ {
			grid[s.cy][x] = s.styled(' ')
		}
	case 'P':
		n := clampSize(param(params, 0, 1), 1, s.cols-s.cx)
		row := grid[s.cy]
		copy(row[s.cx:], row[s.cx+n:])
		for x := s.cols - n; x < s.cols; x++ {
			row[x] = s.styled(' ')
		}
	case '@':
		n := clampSize(param(params, 0, 1), 1, s.cols-s.cx)
		row := grid[s.cy]
		copy(row[s.cx+n:], row[s.cx:s.cols-n])
		for x := s.cx; x < s.cx+n; x++ {
			row[x] = s.styled(' ')
		}
	case 'L':
		if s.cy >= s.top && s.cy <= s.bottom {
			top := s.top
			s.top = s.cy
			s.scrollDown(param(params, 0, 1))
			s.top = top
		}
	case 'M':
		if s.cy >= s.top && s.cy <= s.bottom {
			top := s.top
			s.top = s.cy
			alt := s.altActive
			s.altActive = true
			s.scrollUp(param(params, 0, 1))
			s.altActive = alt
			s.top = top
		}
	case 'S':
		s.scrollUp(param(params, 0, 1))
	case 'T':
		s.scrollDown(param(params, 0, 1))
	case 'r':
		top := param(params, 0, 1) - 1
		bottom := param(params, 1, s.rows) - 1
		if top < bottom && bottom < s.rows {
			s.top, s.bottom = top, bottom
			s.cx, s.cy = 0, 0
		}
	case 's':
		s.savedX, s.savedY = s.cx, s.cy
	case 'u':
		s.cx, s.cy = s.savedX, s.savedY
	case 'm':
		s.sgr(params)
	case 'h', 'l':
		if private {
			s.mode(params, final == 'h')
		}
	case 'n':
		if !private && param(params, 0, 0) == 6 {
			s.send(fmt.Sprintf("\x1b[%d;%dR", s.cy+1, s.cx+1))
		} else if param(params, 0, 0) == 5 {
			s.send("\x1b[0n")
		}
	case 'c':
		if !private {
			s.send("\x1b[?1;2c")
		}
	}
}

// send answers a device query.
func (s *Screen) send(answer string) {
	if s.reply != nil {
		s.reply([]byte(answer))
	}
}

// mode applies DEC private mode switches.
func (s *Screen) mode(params []int, on bool) {
	for _, p := range params {
		switch p {
		case 25:
			s.cursorHidden = !on
		case 1049, 1047, 47:
			if on == s.altActive {
				continue
			}
			if on {
				s.savedX, s.savedY = s.cx, s.cy
				s.alt = newGrid(s.cols, s.rows)
				s.altActive = true
			} else {
				s.altActive = false
				s.cx, s.cy = s.savedX, s.savedY
			}
			s.top, s.bottom = 0, s.rows-1
			s.wrapPending = false
		case 2004:
			s.bracketedPasting = on
		}
	}
}

// BracketedPaste reports whether the program asked for bracketed paste.
func (s *Screen) BracketedPaste() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bracketedPasting
}

// eraseDisplay clears part of the screen.
func (s *Screen) eraseDisplay(mode int) {
	grid := s.grid()
	switch mode {
	case 0:
		s.eraseLine(grid[s.cy], 0)
		for y := s.cy + 1; y < s.rows; y++ {
			grid[y] = newRow(s.cols)
		}
	case 1:
		s.eraseLine(grid[s.cy], 1)
		for y := 0; y < s.cy; y++ {
			grid[y] = newRow(s.cols)
		}
	case 2, 3:
		for y := range grid {
			grid[y] = newRow(s.cols)
		}
		if mode == 3 {
			s.dropped += len(s.scrollback)
			s.scrollback = nil
		}
	}
}

// eraseLine clears part of one line.
func (s *Screen) eraseLine(row []Cell, mode int) {
	from, to := s.cx, s.cols
	switch mode {
	case 1:
		from, to = 0, s.cx+1
	case 2:
		from, to = 0, s.cols
	}
	for x := from; x < to && x < len(row); x++ {
		row[x] = s.styled(' ')
	}
}

// sgr applies select graphic rendition parameters.
func (s *Screen) sgr(params []int) {
	if len(params) == 0 {
		params = []int{0}
	}
	for i := 0; i < len(params); i++ {
		p := params[i]
		switch {
		case p == 0:
			s.pen = blank()
		case p == 1:
			s.pen.Bold = true
		case p == 22:
			s.pen.Bold = false
		case p == 7:
			s.pen.Inverse = true
		case p == 27:
			s.pen.Inverse = false
		case p >= 30 && p <= 37:
			s.pen.FG = int32(p - 30)
		case p == 39:
			s.pen.FG = DefaultColor
		case p >= 40 && p <= 47:
			s.pen.BG = int32(p - 40)
		case p == 49:
			s.pen.BG = DefaultColor
		case p >= 90 && p <= 97:
			s.pen.FG = int32(p - 90 + 8)
		case p >= 100 && p <= 107:
			s.pen.BG = int32(p - 100 + 8)
		case p == 38 || p == 48:
			color, used := extendedColor(params[i+1:])
			i += used
			if p == 38 {
				s.pen.FG = color
			} else {
				s.pen.BG = color
			}
		}
	}
}

// extendedColor parses the 256-colour and true-colour forms after 38 or 48.
func extendedColor(rest []int) (int32, int) {
	if len(rest) >= 2 && rest[0] == 5 {
		return int32(clampSize(rest[1], 0, 255)), 2
	}
	if len(rest) >= 4 && rest[0] == 2 {
		r, g, b := clampSize(rest[1], 0, 255), clampSize(rest[2], 0, 255), clampSize(rest[3], 0, 255)
		return TrueColor | int32(r<<16|g<<8|b), 4
	}
	return DefaultColor, len(rest)
}

// View returns the rows shown when the view is scrolled back by offset lines:
// zero shows the live screen.
func (s *Screen) View(offset int) [][]Cell {
	s.mu.Lock()
	defer s.mu.Unlock()
	grid := s.grid()
	if s.altActive {
		offset = 0
	}
	offset = clampSize(offset, 0, len(s.scrollback))
	out := make([][]Cell, 0, s.rows)
	history := s.scrollback[len(s.scrollback)-offset:]
	for _, row := range history {
		out = append(out, append([]Cell(nil), row...))
	}
	for y := 0; len(out) < s.rows && y < len(grid); y++ {
		out = append(out, append([]Cell(nil), grid[y]...))
	}
	return out
}

// Scrollback reports how many lines can be scrolled back.
func (s *Screen) Scrollback() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.altActive {
		return 0
	}
	return len(s.scrollback)
}

// Spans groups one row into runs of equal style for drawing.
func Spans(row []Cell) []Span {
	var out []Span
	var b strings.Builder
	current := Span{Col: -1}
	flush := func() {
		if current.Col >= 0 && current.Width > 0 {
			current.Text = b.String()
			out = append(out, current)
		}
		b.Reset()
	}
	for x, cell := range row {
		if cell.Continuation {
			if current.Col >= 0 {
				current.Width++
			}
			continue
		}
		if current.Col < 0 || cell.FG != current.FG || cell.BG != current.BG || cell.Bold != current.Bold || cell.Inverse != current.Inverse {
			flush()
			current = Span{Col: x, FG: cell.FG, BG: cell.BG, Bold: cell.Bold, Inverse: cell.Inverse}
		}
		r := cell.R
		if r == 0 {
			r = ' '
		}
		b.WriteRune(r)
		current.Width++
	}
	flush()
	return out
}

// RowText reports the text of one row with trailing blanks trimmed.
func RowText(row []Cell) string {
	var b strings.Builder
	for _, cell := range row {
		if cell.Continuation {
			continue
		}
		r := cell.R
		if r == 0 {
			r = ' '
		}
		b.WriteRune(r)
	}
	return strings.TrimRight(b.String(), " ")
}

// Text reports the live screen as text, one line per row, trailing blank
// lines trimmed.
func (s *Screen) Text() string {
	rows := s.View(0)
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		lines = append(lines, RowText(row))
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}

// A GridRun is a piece of a line that is drawn at its own column.
type GridRun struct {
	Text string
	// Col is the column the run starts at, counted from the start of the line,
	// and Width how many cells it fills.
	Col, Width int
}

// GridRuns splits a line into the pieces that keep to the cells when they are
// drawn. Only ASCII is sure to be as wide as its cells: every other character
// may come from another font, with an advance that moves all that follows, so it
// is a run of its own. A character without a width joins the one before it.
func GridRuns(text string) []GridRun {
	var out []GridRun
	col, ascii := 0, false
	for _, r := range text {
		cells := RuneWidth(r)
		switch {
		case len(out) > 0 && (cells == 0 || ascii && r < utf8.RuneSelf):
			last := &out[len(out)-1]
			last.Text += string(r)
			last.Width += cells
		default:
			out = append(out, GridRun{Text: string(r), Col: col, Width: cells})
			ascii = r < utf8.RuneSelf
		}
		col += cells
	}
	return out
}

// ColumnOf reports the cell column where rune index i of a row's text
// starts, counting wide characters as two cells.
func ColumnOf(text string, i int) int {
	col := 0
	for n, r := range []rune(text) {
		if n >= i {
			break
		}
		col += RuneWidth(r)
	}
	return col
}

// KeyBytes maps a named key to the bytes a terminal sends for it.
func KeyBytes(name string, ctrl bool) []byte {
	switch name {
	case "enter":
		return []byte{'\r'}
	case "backspace":
		return []byte{0x7f}
	case "tab":
		return []byte{'\t'}
	case "escape":
		return []byte{0x1b}
	case "up":
		return []byte("\x1b[A")
	case "down":
		return []byte("\x1b[B")
	case "right":
		return []byte("\x1b[C")
	case "left":
		return []byte("\x1b[D")
	case "home":
		return []byte("\x1b[H")
	case "end":
		return []byte("\x1b[F")
	case "delete":
		return []byte("\x1b[3~")
	case "pageup":
		return []byte("\x1b[5~")
	case "pagedown":
		return []byte("\x1b[6~")
	}
	if ctrl && len(name) == 1 {
		c := name[0]
		if c >= 'a' && c <= 'z' {
			return []byte{c - 'a' + 1}
		}
	}
	return nil
}
