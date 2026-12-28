package stage

import (
	"strings"
	"testing"
	"time"
)

func TestTextWidthScalesWithFontSizeAndDensity(t *testing.T) {
	if got := textWidth("", 12); got != 0 {
		t.Fatalf("textWidth(empty) = %v, want 0", got)
	}
	small := textWidth("Open", FontSizeMeta)
	large := textWidth("Open", FontSizeTitle)
	if small <= 0 || large <= small {
		t.Fatalf("textWidth(Open) = %v at meta size and %v at title size, want a positive increase", small, large)
	}
	latin := textWidth("aaaa", FontSizeMeta)
	wide := textWidth("測試文字", FontSizeMeta)
	if wide <= latin {
		t.Fatalf("CJK width = %v vs Latin width = %v, want CJK to measure wider", wide, latin)
	}
	mixed := textWidth("Open 開", FontSizeMeta)
	if mixed <= textWidth("Open", FontSizeMeta) {
		t.Fatalf("mixed width = %v, want the trailing CJK rune to add width", mixed)
	}
}

func TestTruncateTextWidthFitsItsSlot(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		maxWidth float64
		wantText string
	}{
		{name: "empty", text: "", maxWidth: 120, wantText: ""},
		{name: "spaces only", text: "   ", maxWidth: 120, wantText: ""},
		{name: "trimmed", text: "  Open  ", maxWidth: 120, wantText: "Open"},
		{name: "fits", text: "Open", maxWidth: 120, wantText: "Open"},
		{name: "cuts latin", text: "Rebuild the responsive lane layout", maxWidth: 80, wantText: "Rebuild the..."},
		{name: "cuts cjk", text: "修復看板破圖問題並確保文字裁切正確", maxWidth: 80, wantText: "修復看板破..."},
		{name: "no width", text: "Open", maxWidth: 0, wantText: ""},
		{name: "narrower than the ellipsis", text: "Open", maxWidth: 8, wantText: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := truncateTextWidth(test.text, test.maxWidth, FontSizeMeta)
			if got != test.wantText {
				t.Fatalf("truncateTextWidth(%q, %v) = %q, want %q", test.text, test.maxWidth, got, test.wantText)
			}
			if measured := textWidth(got, FontSizeMeta); measured > test.maxWidth+kanbanGeometryEpsilon {
				t.Fatalf("truncateTextWidth(%q, %v) = %q measuring %v, wider than the slot", test.text, test.maxWidth, got, measured)
			}
			if got == "" {
				return
			}
			if strings.HasSuffix(got, " ...") {
				t.Fatalf("truncateTextWidth(%q, %v) = %q, want no space before the ellipsis", test.text, test.maxWidth, got)
			}
			head := strings.TrimSuffix(got, "...")
			if !strings.HasPrefix(strings.TrimSpace(test.text), head) {
				t.Fatalf("truncateTextWidth(%q, %v) = %q, want a prefix of the input", test.text, test.maxWidth, got)
			}
		})
	}
}

func TestTruncateTextWidthNeverWidensInput(t *testing.T) {
	texts := []string{
		"Locate in Hex Map",
		"independent-reviewer-bot",
		"Vet stays clean across the stage package and every dependent module",
		"修復看板在窄視窗下的破圖問題並且確保所有文字都能正確裁切",
		"mixed 混合 text 內容 with spaces",
	}
	for _, text := range texts {
		for _, maxWidth := range []float64{12, 24, 48, 96, 192, 384} {
			got := truncateTextWidth(text, maxWidth, FontSizeMeta)
			if measured := textWidth(got, FontSizeMeta); measured > maxWidth+kanbanGeometryEpsilon {
				t.Fatalf("truncateTextWidth(%q, %v) = %q measuring %v, wider than the slot", text, maxWidth, got, measured)
			}
			if textWidth(text, FontSizeMeta) <= maxWidth && got != strings.TrimSpace(text) {
				t.Fatalf("truncateTextWidth(%q, %v) = %q, want the full text when it fits", text, maxWidth, got)
			}
		}
	}
}

func TestIntersectRectReportsOverlap(t *testing.T) {
	base := Rect{X: 10, Y: 10, Width: 100, Height: 40}
	inner := Rect{X: 20, Y: 20, Width: 20, Height: 10}
	if got, ok := intersectRect(base, inner); !ok || got != inner {
		t.Fatalf("intersectRect(outer, inner) = %+v, %v, want the inner rect", got, ok)
	}
	if _, ok := intersectRect(base, Rect{X: 110, Y: 10, Width: 40, Height: 40}); ok {
		t.Fatalf("touching rects must not report an overlap")
	}
	if _, ok := intersectRect(base, Rect{X: 200, Y: 200, Width: 10, Height: 10}); ok {
		t.Fatalf("disjoint rects must not report an overlap")
	}
	if _, ok := intersectRect(base, Rect{}); ok {
		t.Fatalf("an empty rect must not report an overlap")
	}
	got, ok := intersectRect(base, Rect{X: 50, Y: 30, Width: 100, Height: 100})
	if !ok {
		t.Fatalf("partially overlapping rects must report an overlap")
	}
	want := Rect{X: 50, Y: 30, Width: 60, Height: 20}
	if got != want {
		t.Fatalf("intersectRect = %+v, want %+v", got, want)
	}
}

func TestClampRangeBoundsItsValue(t *testing.T) {
	tests := []struct {
		value, low, high, want float64
	}{
		{value: 5, low: 0, high: 10, want: 5},
		{value: -5, low: 0, high: 10, want: 0},
		{value: 15, low: 0, high: 10, want: 10},
		{value: 5, low: 10, high: 0, want: 10},
	}
	for _, test := range tests {
		if got := clampRange(test.value, test.low, test.high); got != test.want {
			t.Fatalf("clampRange(%v, %v, %v) = %v, want %v", test.value, test.low, test.high, got, test.want)
		}
	}
}

// TestFormatClockShowsATimestampInTheLocalZone proves a timestamp the daemon
// wrote in UTC is shown at the hour the person reading it has on their own
// clock, whatever zone that is.
func TestFormatClockShowsATimestampInTheLocalZone(t *testing.T) {
	saved := time.Local
	t.Cleanup(func() { time.Local = saved })
	time.Local = time.FixedZone("Test+08", 8*60*60)

	utc := time.Date(2026, 3, 14, 1, 5, 0, 0, time.UTC)
	if got, want := FormatClock(utc), "09:05"; got != want {
		t.Fatalf("FormatClock(%s) = %q, want %q: the timestamp is not read in the local zone", utc, got, want)
	}
	if got, want := FormatClock(utc.In(time.Local)), "09:05"; got != want {
		t.Fatalf("FormatClock(%s) = %q, want %q: a timestamp already in the local zone must keep its hour", utc.In(time.Local), got, want)
	}

	time.Local = time.FixedZone("Test-05", -5*60*60)
	if got, want := FormatClock(utc), "20:05"; got != want {
		t.Fatalf("FormatClock(%s) in a zone behind UTC = %q, want %q", utc, got, want)
	}
	if got := FormatClock(time.Time{}); got != "" {
		t.Fatalf("FormatClock(a zero timestamp) = %q, want no clock at all", got)
	}
}
