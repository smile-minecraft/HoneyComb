package workspace

import "strings"

// pasteStart and pasteEnd surround what is pasted into a program that asked for
// bracketed paste.
const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// CellPos is a cell of everything a screen keeps: Line counts from the first
// line the terminal ever scrolled away, so it names the same line while output
// goes on.
type CellPos struct{ Line, Col int }

// Before reports whether p comes before q.
func (p CellPos) Before(q CellPos) bool {
	return p.Line < q.Line || p.Line == q.Line && p.Col < q.Col
}

// TopLine is the line the view scrolled back by offset starts with.
func (s *Screen) TopLine(offset int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.altActive {
		offset = 0
	}
	return s.dropped + len(s.scrollback) - clampSize(offset, 0, len(s.scrollback))
}

// TextBetween is the text from one cell to another, both included. A line the
// screen wrapped comes back as the one line it was.
func (s *Screen) TextBetween(from, to CellPos) string {
	if to.Before(from) {
		from, to = to, from
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.textLocked(from, to)
}

// AllText is everything the screen keeps: the scrollback and the live screen.
func (s *Screen) AllText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	last := s.dropped + len(s.scrollback) + len(s.grid()) - 1
	return strings.TrimRight(s.textLocked(CellPos{Line: s.dropped}, CellPos{Line: last, Col: s.cols}), "\n")
}

// WordAt is the run of cells around a cell that holds no blank.
func (s *Screen) WordAt(at CellPos) (from, to CellPos) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.rowLocked(at.Line)
	blankAt := func(x int) bool {
		return x < 0 || x >= len(row) || !row[x].Continuation && (row[x].R == ' ' || row[x].R == 0)
	}
	from, to = at, at
	if blankAt(at.Col) {
		return from, to
	}
	for !blankAt(from.Col - 1) {
		from.Col--
	}
	for !blankAt(to.Col + 1) {
		to.Col++
	}
	return from, to
}

func (s *Screen) rowLocked(line int) []Cell {
	line -= s.dropped
	if line < 0 {
		return nil
	}
	if line < len(s.scrollback) {
		return s.scrollback[line]
	}
	if line -= len(s.scrollback); line < len(s.grid()) {
		return s.grid()[line]
	}
	return nil
}

func (s *Screen) textLocked(from, to CellPos) string {
	var out strings.Builder
	first := max(from.Line, s.dropped)
	last := min(to.Line, s.dropped+len(s.scrollback)+len(s.grid())-1)
	for line := first; line <= last; line++ {
		row := s.rowLocked(line)
		start, end := 0, len(row)
		if line == from.Line {
			start = clampSize(from.Col, 0, len(row))
			if start < len(row) && row[start].Continuation && start > 0 {
				start--
			}
		}
		if line == to.Line {
			end = clampSize(to.Col+1, start, len(row))
		}
		wrapped := end == len(row) && len(row) > 0 && row[len(row)-1].Wrapped
		if wrapped {
			for _, cell := range row[start:end] {
				if cell.Continuation || cell.Wrapped && cell.R == 0 {
					continue
				}
				if cell.R == 0 {
					cell.R = ' '
				}
				out.WriteRune(cell.R)
			}
			continue
		}
		out.WriteString(RowText(row[start:end]))
		if line < last {
			out.WriteByte('\n')
		}
	}
	return out.String()
}

// CleanPaste is text as a terminal may be given it: without the control
// characters a page can hide in it, which could end a bracketed paste early and
// have the rest run as commands.
func CleanPaste(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r >= 0x7f && r < 0xa0 {
			return -1
		}
		return r
	}, text)
}

// PasteBytes is what a terminal sends for a paste of clean text. Inside the
// brackets a program takes the line breaks as text instead of as Enter.
func PasteBytes(text string, bracketed bool) []byte {
	text = strings.ReplaceAll(text, "\n", "\r")
	if bracketed {
		text = pasteStart + text + pasteEnd
	}
	return []byte(text)
}
