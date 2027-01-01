package studioparts

import (
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
)

// TestParseColorReadsTheNotationsThemesUse pins the colour reading the window
// shares with the editor themes: the hex forms, rgb() and rgba(), and a refusal
// for anything else.
func TestParseColorReadsTheNotationsThemesUse(t *testing.T) {
	cases := []struct {
		in   string
		ok   bool
		want s.Color
	}{
		{"#E5A93B", true, s.RGB(0xE5, 0xA9, 0x3B)},
		{"#e5a93b", true, s.RGB(0xE5, 0xA9, 0x3B)},
		{"#abc", true, s.RGB(0xaa, 0xbb, 0xcc)},
		{"rgb(1, 2, 3)", true, s.RGB(1, 2, 3)},
		{"  rgb( 1 , 2 , 3 )  ", true, s.RGB(1, 2, 3)},
		{"", false, s.Color{}},
		{"blue", false, s.Color{}},
		{"#12345", false, s.Color{}},
		{"rgba(300,0,0,1)", false, s.Color{}},
		{"rgba(1,2,3,2)", false, s.Color{}},
		{"rgba(1,2)", false, s.Color{}},
		{"rgb(1,2,3,4,5)", false, s.Color{}},
		{"rgb(1.5, 2.4, 3.6)", true, s.RGB(2, 2, 4)},
	}
	for _, tc := range cases {
		got, ok := ParseColor(tc.in)
		if ok != tc.ok {
			t.Errorf("ParseColor(%q) ok = %v, want %v", tc.in, ok, tc.ok)
			continue
		}
		if ok && got != tc.want {
			t.Errorf("ParseColor(%q) = %+v, want %+v", tc.in, got, tc.want)
		}
	}
}

// TestParseColorKeepsTheAlphaOfRGBA pins that an rgba() colour keeps its alpha,
// which is what tells a preset apart from an opaque accent.
func TestParseColorKeepsTheAlphaOfRGBA(t *testing.T) {
	got, ok := ParseColor("rgba(210,200,240,0.06)")
	if !ok {
		t.Fatal("ParseColor(rgba(210,200,240,0.06)) was refused")
	}
	if got.R != 210 || got.G != 200 || got.B != 240 {
		t.Errorf("ParseColor() = %+v, want the three channels of the input", got)
	}
	if got.A == 255 {
		t.Errorf("ParseColor() alpha = %d, want the alpha of the input", got.A)
	}
	if opaque, ok := ParseColor("rgb(210,200,240)"); !ok || opaque.A != 255 {
		t.Errorf("ParseColor(rgb()) = %+v ok = %v, want an opaque colour", opaque, ok)
	}
}

// TestAccentHexRoundTripsThroughParseColor pins the accent field: what AccentHex
// writes is what ParseColor reads back, in upper case and without the alpha.
func TestAccentHexRoundTripsThroughParseColor(t *testing.T) {
	for _, raw := range []string{"#E5A93B", "#000000", "#FFFFFF", "#0A0B0C"} {
		parsed, ok := ParseColor(raw)
		if !ok {
			t.Fatalf("ParseColor(%q) was refused", raw)
		}
		if got := AccentHex(parsed); got != strings.ToUpper(raw) {
			t.Errorf("AccentHex(%q) = %q, want %q", raw, got, strings.ToUpper(raw))
		}
		if back, ok := ParseColor(AccentHex(parsed)); !ok || back != parsed {
			t.Errorf("ParseColor(AccentHex(%q)) = %+v ok = %v, want the colour it came from", raw, back, ok)
		}
	}
	if got := AccentHex(s.RGBA(1, 2, 3, 128)); got != "#010203" {
		t.Errorf("AccentHex(rgba) = %q, want #010203 without the alpha", got)
	}
}

// TestReadableOnPicksTheContrastingTextColour pins the readable text colour:
// dark text on a light colour and white text on a dark one, with the luminance
// threshold the window has always used.
func TestReadableOnPicksTheContrastingTextColour(t *testing.T) {
	dark := s.RGB(0x14, 0x10, 0x08)
	light := s.RGB(0xff, 0xff, 0xff)
	cases := []struct {
		name string
		on   s.Color
		want s.Color
	}{
		{"white", s.RGB(0xff, 0xff, 0xff), dark},
		{"honey", s.RGB(0xE5, 0xA9, 0x3B), dark},
		{"black", s.RGB(0x00, 0x00, 0x00), light},
		{"midnight", s.RGB(0x10, 0x14, 0x1c), light},
	}
	for _, tc := range cases {
		if got := ReadableOn(tc.on); got != tc.want {
			t.Errorf("ReadableOn(%s) = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}
