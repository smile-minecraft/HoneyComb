package pty

import (
	"strings"
	"testing"
)

func TestOSCParserSinglePacket(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		wantOut   string
		wantTitle string
	}{
		{
			name:      "osc2 bel terminated",
			input:     "hi\x1b]2;My Window\x07there",
			wantOut:   "hithere",
			wantTitle: "My Window",
		},
		{
			name:      "osc0 st terminated",
			input:     "\x1b]0;Icon Title\x1b\\body",
			wantOut:   "body",
			wantTitle: "Icon Title",
		},
		{
			name:      "osc1 ignored",
			input:     "\x1b]1;icon\x07x",
			wantOut:   "x",
			wantTitle: "",
		},
		{
			name:      "osc52 ignored",
			input:     "\x1b]52;c;aGVsbG8=\x07y",
			wantOut:   "y",
			wantTitle: "",
		},
		{
			name:      "csi passes through",
			input:     "\x1b[31mred\x1b[0m",
			wantOut:   "\x1b[31mred\x1b[0m",
			wantTitle: "",
		},
		{
			name:      "plain text only",
			input:     "hello world",
			wantOut:   "hello world",
			wantTitle: "",
		},
		{
			name:      "unterminated sequence held",
			input:     "a\x1b]2;partial",
			wantOut:   "a",
			wantTitle: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewOSCParser()
			out, titles := p.Feed([]byte(tc.input))
			if string(out) != tc.wantOut {
				t.Fatalf("output = %q, want %q", out, tc.wantOut)
			}
			got := ""
			if len(titles) > 0 {
				got = titles[0]
			}
			if got != tc.wantTitle {
				t.Fatalf("title = %q, want %q", got, tc.wantTitle)
			}
		})
	}
}

func TestOSCParserByteByByte(t *testing.T) {
	// Splitting at every byte boundary must equal one-shot parsing, including
	// splits inside the ESC ] introducer and the ESC \ terminator.
	input := "pre\x1b]2;Split Title\x1b\\mid\x1b]0;Second\x07post"

	p := NewOSCParser()
	var out []byte
	var titles []string
	for i := 0; i < len(input); i++ {
		o, ts := p.Feed([]byte(input[i : i+1]))
		out = append(out, o...)
		titles = append(titles, ts...)
	}
	if string(out) != "premidpost" {
		t.Fatalf("output = %q, want %q", out, "premidpost")
	}
	if len(titles) != 2 || titles[0] != "Split Title" || titles[1] != "Second" {
		t.Fatalf("titles = %v, want [Split Title Second]", titles)
	}
}

func TestOSCParserLongTitleTruncated(t *testing.T) {
	long := strings.Repeat("a", 3000)
	p := NewOSCParser()
	out, titles := p.Feed([]byte("\x1b]2;" + long + "\x07ok"))
	if string(out) != "ok" {
		t.Fatalf("output = %q, want ok", out)
	}
	if len(titles) != 1 {
		t.Fatalf("titles = %d, want 1", len(titles))
	}
	if len(titles[0]) != MaxTitleBytes {
		t.Fatalf("title length = %d, want %d", len(titles[0]), MaxTitleBytes)
	}
}

func TestOSCParserOversizeSequenceDiscardedAndResumes(t *testing.T) {
	// A sequence far beyond the buffer cap is dropped entirely, and parsing
	// resumes cleanly at its terminator.
	huge := strings.Repeat("b", 20000)
	p := NewOSCParser()
	out, titles := p.Feed([]byte("\x1b]2;" + huge + "\x07after"))
	if string(out) != "after" {
		t.Fatalf("output = %q, want after", out)
	}
	if len(titles) != 0 {
		t.Fatalf("titles = %v, want none for discarded sequence", titles)
	}
	out, titles = p.Feed([]byte("\x1b]2;New\x07!"))
	if string(out) != "!" || len(titles) != 1 || titles[0] != "New" {
		t.Fatalf("resumed parse: out=%q titles=%v", out, titles)
	}
}
