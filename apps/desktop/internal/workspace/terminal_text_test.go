package workspace

import (
	"fmt"
	"strings"
	"testing"
)

func TestScreenTextJoinsWrappedLines(t *testing.T) {
	s := NewScreen(5, 4, nil)
	_, _ = s.Write([]byte("abcdefgh\r\nxy  \r\nabcd\u4e16z"))
	if got, want := s.AllText(), "abcdefgh\nxy\nabcd\u4e16z"; got != want {
		t.Errorf("AllText() = %q, want %q", got, want)
	}
	if got := s.TextBetween(CellPos{Line: 1, Col: 1}, CellPos{Line: 0, Col: 3}); got != "defg" {
		t.Errorf("a selection made backwards over a wrap = %q, want defg", got)
	}
}

func TestSelectedLinesKeepTheirNumberWhileOutputScrolls(t *testing.T) {
	s := NewScreen(10, 2, nil)
	_, _ = s.Write([]byte("first\r\nsecond"))
	at := CellPos{Line: s.TopLine(0)}
	end := CellPos{Line: at.Line, Col: 9}
	for i := range 50 {
		_, _ = fmt.Fprintf(s, "\r\nmore %d", i)
	}
	if got := s.TextBetween(at, end); got != "first" {
		t.Errorf("the line reads %q after scrolling, want first", got)
	}
	for i := range MaxScrollback {
		_, _ = fmt.Fprintf(s, "\r\nmore %d", i)
	}
	if got := s.TextBetween(at, end); got != "" {
		t.Errorf("a line that is gone reads %q", got)
	}
}

func TestPasteCannotLeaveItsBrackets(t *testing.T) {
	text := CleanPaste("a\r\nb\x1b[201~\u009b201~\x03\tc")
	if text != "a\nb[201~201~\tc" {
		t.Fatalf("CleanPaste = %q", text)
	}
	sent := string(PasteBytes(text, true))
	if strings.Count(sent, "\x1b") != 2 || !strings.HasPrefix(sent, pasteStart) || !strings.HasSuffix(sent, pasteEnd) {
		t.Errorf("PasteBytes = %q", sent)
	}
	if got := string(PasteBytes("a\nb", false)); got != "a\rb" {
		t.Errorf("a plain paste = %q", got)
	}
}
