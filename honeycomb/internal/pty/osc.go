package pty

import "unicode/utf8"

// MaxTitleBytes caps a window title extracted from an OSC 0 / OSC 2 sequence.
// Titles longer than this are truncated instead of buffering unbounded input.
const MaxTitleBytes = 1024

// maxOSCBytes caps the raw bytes buffered for a single OSC sequence. Sequences
// longer than this are discarded until their terminator arrives.
const maxOSCBytes = 8192

type oscState uint8

const (
	oscGround oscState = iota
	oscEsc
	oscSeq
	oscSeqEsc
	oscDiscard
	oscDiscardEsc
)

// OSCParser is a streaming parser for OSC (operating system command) escape
// sequences embedded in terminal output. It strips OSC sequences from the
// output stream and reports window titles from OSC 0 and OSC 2 sequences.
//
// The parser is safe to feed one byte at a time: a sequence split across
// arbitrary chunk boundaries, including a split inside the ESC ] introducer
// or the ESC \ terminator, is reassembled correctly. A parser is not safe
// for concurrent use; feed it from a single reader goroutine.
type OSCParser struct {
	state oscState
	buf   []byte
}

// NewOSCParser returns a parser in the ground state.
func NewOSCParser() *OSCParser {
	return &OSCParser{state: oscGround}
}

// Feed consumes one chunk of output. It returns the output bytes with every
// OSC sequence removed, plus the window titles completed by this chunk (in
// order). Non-OSC escape sequences (for example CSI colour codes) pass
// through untouched.
func (p *OSCParser) Feed(data []byte) (output []byte, titles []string) {
	for _, b := range data {
		switch p.state {
		case oscGround:
			if b == 0x1b {
				p.state = oscEsc
			} else {
				output = append(output, b)
			}
		case oscEsc:
			if b == ']' {
				p.state = oscSeq
				p.buf = p.buf[:0]
			} else {
				output = append(output, 0x1b, b)
				p.state = oscGround
			}
		case oscSeq:
			switch {
			case b == 0x07:
				titles = appendTitle(titles, p.finish())
				p.state = oscGround
			case b == 0x1b:
				p.state = oscSeqEsc
			default:
				p.buf = append(p.buf, b)
				if len(p.buf) > maxOSCBytes {
					p.buf = p.buf[:0]
					p.state = oscDiscard
				}
			}
		case oscSeqEsc:
			switch b {
			case '\\':
				titles = appendTitle(titles, p.finish())
				p.state = oscGround
			case ']':
				p.buf = p.buf[:0]
				p.state = oscSeq
			case 0x07:
				titles = appendTitle(titles, p.finish())
				p.state = oscGround
			default:
				p.buf = append(p.buf, 0x1b, b)
				if len(p.buf) > maxOSCBytes {
					p.buf = p.buf[:0]
					p.state = oscDiscard
				} else {
					p.state = oscSeq
				}
			}
		case oscDiscard:
			switch b {
			case 0x07:
				p.state = oscGround
			case 0x1b:
				p.state = oscDiscardEsc
			}
		case oscDiscardEsc:
			switch b {
			case '\\':
				p.state = oscGround
			case ']':
				p.buf = p.buf[:0]
				p.state = oscSeq
			case 0x07:
				p.state = oscGround
			default:
				p.state = oscDiscard
			}
		}
	}
	return output, titles
}

func appendTitle(titles []string, title string) []string {
	if title == "" {
		return titles
	}
	return append(titles, title)
}

// finish parses the buffered sequence body. OSC 0 (icon name and window
// title) and OSC 2 (window title) carry the title after the first ';'.
// Other OSC codes produce no title.
func (p *OSCParser) finish() string {
	body := p.buf
	p.buf = p.buf[:0]
	semi := -1
	for i, b := range body {
		if b == ';' {
			semi = i
			break
		}
	}
	if semi < 0 {
		return ""
	}
	code := string(body[:semi])
	if code != "0" && code != "2" {
		return ""
	}
	return truncateTitle(string(body[semi+1:]))
}

// truncateTitle cuts s to at most MaxTitleBytes bytes on a rune boundary.
func truncateTitle(s string) string {
	if len(s) <= MaxTitleBytes {
		return s
	}
	s = s[:MaxTitleBytes]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
