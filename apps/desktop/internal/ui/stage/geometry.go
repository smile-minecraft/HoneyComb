package stage

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// Point is a position on the stage canvas in device-independent pixels.
type Point struct {
	X float64
	Y float64
}

// Add returns the point translated by dx and dy.
func (p Point) Add(dx, dy float64) Point {
	return Point{X: p.X + dx, Y: p.Y + dy}
}

// Distance returns the Euclidean distance between p and o.
func (p Point) Distance(o Point) float64 {
	return math.Hypot(p.X-o.X, p.Y-o.Y)
}

// Rect is an axis-aligned rectangle on the stage canvas.
type Rect struct {
	X      float64
	Y      float64
	Width  float64
	Height float64
}

// Right returns the x coordinate of the right edge.
func (r Rect) Right() float64 { return r.X + r.Width }

// Bottom returns the y coordinate of the bottom edge.
func (r Rect) Bottom() float64 { return r.Y + r.Height }

// Center returns the center point of the rectangle.
func (r Rect) Center() Point {
	return Point{X: r.X + r.Width/2, Y: r.Y + r.Height/2}
}

// Contains reports whether p lies inside r, edges included.
func (r Rect) Contains(p Point) bool {
	return p.X >= r.X && p.X <= r.Right() && p.Y >= r.Y && p.Y <= r.Bottom()
}

// Inset shrinks r by d on every side, clamping at zero size.
func (r Rect) Inset(d float64) Rect {
	if d < 0 {
		d = 0
	}
	return Rect{
		X:      r.X + d,
		Y:      r.Y + d,
		Width:  math.Max(0, r.Width-2*d),
		Height: math.Max(0, r.Height-2*d),
	}
}

// Translate moves r by dx and dy without resizing it.
func (r Rect) Translate(dx, dy float64) Rect {
	return Rect{X: r.X + dx, Y: r.Y + dy, Width: r.Width, Height: r.Height}
}

// clampInto moves r so that it lies inside bounds, shrinking it when it is
// larger than bounds on either axis.
func (r Rect) clampInto(bounds Rect) Rect {
	if r.Width > bounds.Width {
		r.Width = bounds.Width
	}
	if r.Height > bounds.Height {
		r.Height = bounds.Height
	}
	if r.X < bounds.X {
		r.X = bounds.X
	}
	if r.X+r.Width > bounds.Right() {
		r.X = bounds.Right() - r.Width
	}
	if r.Y < bounds.Y {
		r.Y = bounds.Y
	}
	if r.Y+r.Height > bounds.Bottom() {
		r.Y = bounds.Bottom() - r.Height
	}
	return r
}

// normalizeRect turns any rectangle into one with non-negative extents.
func normalizeRect(r Rect) Rect {
	if r.Width < 0 {
		r.Width = 0
	}
	if r.Height < 0 {
		r.Height = 0
	}
	return r
}

// midpoint returns the midpoint between a and b.
func midpoint(a, b float64) float64 { return (a + b) / 2 }

// FormatDuration renders a millisecond duration as the compact label used by
// the WorkBee info card and the collapsed work group capsule, for example
// "45s", "9m 40s", or "1h 2m".
func FormatDuration(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	total := ms / 1000
	hours := total / 3600
	minutes := (total % 3600) / 60
	seconds := total % 60
	switch {
	case hours > 0 && minutes > 0:
		return fmt.Sprintf("%dh %dm", hours, minutes)
	case hours > 0:
		return fmt.Sprintf("%dh", hours)
	case minutes > 0 && seconds > 0:
		return fmt.Sprintf("%dm %ds", minutes, seconds)
	case minutes > 0:
		return fmt.Sprintf("%dm", minutes)
	default:
		return fmt.Sprintf("%ds", seconds)
	}
}

// FormatClock renders the wall-clock portion of a transcript timestamp as the
// person reading it sees their own clock: a timestamp that arrives in the UTC
// the daemon writes is shown in the local zone of the window.
func FormatClock(ts time.Time) string {
	if ts.IsZero() {
		return ""
	}
	return ts.Local().Format("15:04")
}

// runeLen returns the number of runes in s.
func runeLen(s string) int { return len([]rune(s)) }

// charAdvance approximates the advance width of one rune at fontSize.
func charAdvance(fontSize float64) float64 {
	if fontSize <= 0 {
		return 7
	}
	return fontSize * 0.56
}

// wrapText greedily wraps text into lines that fit maxWidth at fontSize. It
// honours explicit newlines and hard-splits words that are longer than a line.
func wrapText(text string, maxWidth, fontSize float64) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	maxChars := int(maxWidth / charAdvance(fontSize))
	if maxChars < 1 {
		maxChars = 1
	}
	lines := make([]string, 0, 4)
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	for _, paragraph := range strings.Split(normalized, "\n") {
		words := strings.Fields(paragraph)
		if len(words) == 0 {
			lines = append(lines, "")
			continue
		}
		current := words[0]
		for _, word := range words[1:] {
			if runeLen(current)+1+runeLen(word) <= maxChars {
				current += " " + word
				continue
			}
			lines = append(lines, current)
			current = word
		}
		lines = append(lines, current)
	}
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, splitLongLine(line, maxChars)...)
	}
	return out
}

// splitLongLine hard-splits line into chunks of at most maxChars runes.
func splitLongLine(line string, maxChars int) []string {
	runes := []rune(line)
	if len(runes) <= maxChars {
		return []string{line}
	}
	out := make([]string, 0, len(runes)/maxChars+1)
	for len(runes) > maxChars {
		out = append(out, string(runes[:maxChars]))
		runes = runes[maxChars:]
	}
	if len(runes) > 0 {
		out = append(out, string(runes))
	}
	return out
}

// wideRuneRanges lists the Unicode blocks whose glyphs advance twice as far
// as Latin text: CJK ideographs, kana, Hangul, fullwidth forms, and the
// pictographic blocks. Text measurement uses them so CJK titles truncate at
// the same visual width as Latin ones.
var wideRuneRanges = [][2]rune{
	{0x1100, 0x115f},
	{0x2e80, 0x303e},
	{0x3041, 0x33ff},
	{0x3400, 0x4dbf},
	{0x4e00, 0x9fff},
	{0xa000, 0xa4cf},
	{0xac00, 0xd7a3},
	{0xf900, 0xfaff},
	{0xfe30, 0xfe4f},
	{0xff00, 0xff60},
	{0xffe0, 0xffe6},
	{0x1f300, 0x1f9ff},
	{0x20000, 0x3fffd},
}

// isWideRune reports whether r advances at double width.
func isWideRune(r rune) bool {
	for _, span := range wideRuneRanges {
		if r >= span[0] && r <= span[1] {
			return true
		}
	}
	return false
}

// runeAdvance approximates the advance width of r at fontSize, on the generous
// side. The letters of a proportional typeface differ by a factor of three, so
// one average cuts a word of capitals short and leaves a gap after a narrow one.
func runeAdvance(r rune, fontSize float64) float64 {
	advance := charAdvance(fontSize)
	switch {
	case isWideRune(r):
		return advance * 2
	case strings.ContainsRune(" iljI.,:;'|!", r):
		return advance * 0.55
	case strings.ContainsRune("frt()[]/-", r):
		return advance * 0.75
	case strings.ContainsRune("mwMW@%", r):
		return advance * 1.65
	case r >= 'A' && r <= 'Z':
		return advance * 1.35
	case r == 's' || r == 'c' || r == 'z':
		return advance * 0.95
	default:
		return advance * 1.08
	}
}

// textWidth estimates the rendered width of value at fontSize, honouring the
// double-width advance of CJK runes. Layout code measures every label before
// placing it so text never overflows or overlaps a neighbouring slot.
func textWidth(value string, fontSize float64) float64 {
	width := 0.0
	for _, r := range value {
		width += runeAdvance(r, fontSize)
	}
	return width
}

// truncateTextWidth shortens text so it fits maxWidth at fontSize, marking the
// cut with three dots. It returns an empty string when not even the marker
// fits, so callers never draw a label wider than its slot.
func truncateTextWidth(text string, maxWidth, fontSize float64) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || maxWidth <= 0 {
		return ""
	}
	if textWidth(trimmed, fontSize) <= maxWidth {
		return trimmed
	}
	const ellipsis = "..."
	ellipsisWidth := textWidth(ellipsis, fontSize)
	if maxWidth <= ellipsisWidth {
		return ""
	}
	budget := maxWidth - ellipsisWidth
	var kept strings.Builder
	used := 0.0
	for _, r := range trimmed {
		advance := runeAdvance(r, fontSize)
		if used+advance > budget {
			break
		}
		kept.WriteRune(r)
		used += advance
	}
	clipped := strings.TrimRight(kept.String(), " ")
	if clipped == "" {
		return ""
	}
	return clipped + ellipsis
}

// intersectRect returns the overlap of a and b and reports whether it has a
// positive area. Layout code clips scrolled content with it.
func intersectRect(a, b Rect) (Rect, bool) {
	x1 := math.Max(a.X, b.X)
	y1 := math.Max(a.Y, b.Y)
	x2 := math.Min(a.Right(), b.Right())
	y2 := math.Min(a.Bottom(), b.Bottom())
	if x2 <= x1 || y2 <= y1 {
		return Rect{}, false
	}
	return Rect{X: x1, Y: y1, Width: x2 - x1, Height: y2 - y1}, true
}

// clampRange constrains value to the closed interval [low, high].
func clampRange(value, low, high float64) float64 {
	if high < low {
		high = low
	}
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

// truncateText shortens s to at most maxRunes runes, marking the cut with
// three dots so labels never overflow their allocated slot.
func truncateText(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

// firstNonEmpty returns the first trimmed non-empty value.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// wrapTextWidth breaks text into at most maxLines lines that fit maxWidth at
// fontSize, between words where it can and inside a word, or between CJK
// characters, where it must. What does not fit ends in three dots.
func wrapTextWidth(text string, maxWidth, fontSize float64, maxLines int) []string {
	rest := strings.Join(strings.Fields(text), " ")
	var lines []string
	for rest != "" && len(lines) < maxLines-1 && textWidth(rest, fontSize) > maxWidth {
		used, end, space := 0.0, 0, 0
		for i, r := range rest {
			used += runeAdvance(r, fontSize)
			if used > maxWidth {
				break
			}
			end = i + len(string(r))
			if r == ' ' || isWideRune(r) {
				space = end
			}
		}
		if end < len(rest) && rest[end] == ' ' {
			space = end
		}
		if space > 0 {
			end = space
		}
		if end == 0 {
			return lines
		}
		lines = append(lines, strings.TrimSpace(rest[:end]))
		rest = strings.TrimSpace(rest[end:])
	}
	if last := truncateTextWidth(rest, maxWidth, fontSize); last != "" {
		lines = append(lines, last)
	}
	return lines
}
