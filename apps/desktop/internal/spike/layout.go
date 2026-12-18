package spike

import (
	"errors"
	"fmt"
	"strings"
)

// Shell dimensions of the four-column layout, in DIPs.
const (
	RailWidth                 = 64.0
	RailButtonSize            = 42.0
	RailButtonRadius          = 12.0
	RailButtonGap             = 10.0
	RailSlotCount             = 6
	ChannelWidth              = 248.0
	ChannelHeaderHeight       = 32.0
	ChannelRowHeight          = 28.0
	UsageDrawerCollapsed      = 56.0
	UsageDrawerExpanded       = 220.0
	UsageDrawerRadius         = 14.0
	CenterMinWidth            = 480.0
	RightPanelMinWidth        = 420.0
	RightPanelMaxWidth        = 560.0
	RightPanelDefaultWidth    = 480.0
	DiffLineHeight            = 18.0
	DefaultRightSurfaceRows   = 32
	DefaultTerminalScrollback = 2000
)

// Point is a position in DIPs.
type Point struct {
	X float64
	Y float64
}

// Rect is an axis-aligned rectangle in DIPs.
type Rect struct {
	X float64
	Y float64
	W float64
	H float64
}

// Right returns the x coordinate of the right edge.
func (r Rect) Right() float64 { return r.X + r.W }

// Bottom returns the y coordinate of the bottom edge.
func (r Rect) Bottom() float64 { return r.Y + r.H }

// Center returns the middle point of the rectangle.
func (r Rect) Center() Point {
	return Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
}

// Contains reports whether a point falls inside the rectangle, edges included.
func (r Rect) Contains(p Point) bool {
	return p.X >= r.X && p.X <= r.Right() && p.Y >= r.Y && p.Y <= r.Bottom()
}

// Intersects reports whether two rectangles share any area.
func (r Rect) Intersects(other Rect) bool {
	if r.W <= 0 || r.H <= 0 || other.W <= 0 || other.H <= 0 {
		return false
	}
	return r.X < other.Right() && other.X < r.Right() && r.Y < other.Bottom() && other.Y < r.Bottom()
}

// Inset shrinks the rectangle by d on every side.
func (r Rect) Inset(d float64) Rect {
	return Rect{X: r.X + d, Y: r.Y + d, W: r.W - 2*d, H: r.H - 2*d}
}

// LayoutMetrics are the configurable inputs of the four-column shell.
type LayoutMetrics struct {
	WindowWidth  float64
	WindowHeight float64

	RailWidth    float64
	RailSlots    int
	ChannelWidth float64

	RightPanelWidth float64

	UsageExpandedHeight float64
}

// DefaultLayoutMetrics returns the technical spike reference metrics for a window size.
// The right panel defaults to the middle of its 420..560 DIP range.
func DefaultLayoutMetrics(width, height float64) LayoutMetrics {
	return LayoutMetrics{
		WindowWidth:         width,
		WindowHeight:        height,
		RailWidth:           RailWidth,
		RailSlots:           RailSlotCount,
		ChannelWidth:        ChannelWidth,
		RightPanelWidth:     RightPanelDefaultWidth,
		UsageExpandedHeight: UsageDrawerExpanded,
	}
}

// Layout is the computed geometry of one frame of the shell.
type Layout struct {
	Metrics       LayoutMetrics
	UsageExpanded bool

	Rail             Rect
	RailButtons      []Rect
	RailButtonRadius float64

	Channel       Rect
	ChannelPinned Rect
	ChannelAgents Rect

	UsageDrawer       Rect
	UsageDrawerRadius float64

	Center     Rect
	RightPanel Rect
}

// ComputeLayout places the rail, the channel column, the center canvas and the
// right panel side by side. The right panel is clamped into its 420..560 DIP
// range and yields width first so the center canvas keeps CenterMinWidth.
func ComputeLayout(m LayoutMetrics, usageExpanded bool) Layout {
	railWidth := m.RailWidth
	if railWidth <= 0 {
		railWidth = RailWidth
	}
	channelWidth := m.ChannelWidth
	if channelWidth <= 0 {
		channelWidth = ChannelWidth
	}

	rightWidth := clampFloat(m.RightPanelWidth, RightPanelMinWidth, RightPanelMaxWidth)
	if spare := m.WindowWidth - railWidth - channelWidth - CenterMinWidth; rightWidth > spare {
		rightWidth = clampFloat(spare, RightPanelMinWidth, RightPanelMaxWidth)
	}
	centerWidth := m.WindowWidth - railWidth - channelWidth - rightWidth

	layout := Layout{
		Metrics:           m,
		UsageExpanded:     usageExpanded,
		Rail:              Rect{X: 0, Y: 0, W: railWidth, H: m.WindowHeight},
		RailButtonRadius:  RailButtonRadius,
		Channel:           Rect{X: railWidth, Y: 0, W: channelWidth, H: m.WindowHeight},
		UsageDrawerRadius: UsageDrawerRadius,
		Center:            Rect{X: railWidth + channelWidth, Y: 0, W: centerWidth, H: m.WindowHeight},
		RightPanel:        Rect{X: m.WindowWidth - rightWidth, Y: 0, W: rightWidth, H: m.WindowHeight},
	}

	layout.RailButtons = railButtons(layout.Rail, m.RailSlots)

	drawerHeight := UsageDrawerCollapsed
	if usageExpanded {
		drawerHeight = clampFloat(m.UsageExpandedHeight, UsageDrawerCollapsed, m.WindowHeight-ChannelHeaderHeight)
	}
	layout.UsageDrawer = Rect{
		X: layout.Channel.X,
		Y: layout.Channel.Bottom() - drawerHeight,
		W: layout.Channel.W,
		H: drawerHeight,
	}

	sectionTop := layout.Channel.Y + ChannelHeaderHeight
	sectionBottom := layout.UsageDrawer.Y
	pinnedHeight := clampFloat((sectionBottom-sectionTop)*0.42, ChannelRowHeight, sectionBottom-sectionTop-ChannelRowHeight)
	layout.ChannelPinned = Rect{
		X: layout.Channel.X,
		Y: sectionTop,
		W: layout.Channel.W,
		H: pinnedHeight,
	}
	layout.ChannelAgents = Rect{
		X: layout.Channel.X,
		Y: layout.ChannelPinned.Bottom(),
		W: layout.Channel.W,
		H: sectionBottom - layout.ChannelPinned.Bottom(),
	}

	return layout
}

// railButtons stacks 42x42 rounded slots from the top of the rail, keeping the
// first slot flush with the rail padding used by the design.
func railButtons(rail Rect, slots int) []Rect {
	if slots < 1 {
		return nil
	}
	padding := (rail.W - RailButtonSize) / 2
	if padding < 0 {
		padding = 0
	}
	fit := int((rail.H - 2*padding + RailButtonGap) / (RailButtonSize + RailButtonGap))
	if fit < 1 {
		return nil
	}
	if slots > fit {
		slots = fit
	}

	buttons := make([]Rect, 0, slots)
	for i := 0; i < slots; i++ {
		buttons = append(buttons, Rect{
			X: rail.X + padding,
			Y: rail.Y + padding + float64(i)*(RailButtonSize+RailButtonGap),
			W: RailButtonSize,
			H: RailButtonSize,
		})
	}
	return buttons
}

// Validate reports every invariant the four-column shell must keep.
func (l Layout) Validate() error {
	var problems []string
	width := l.Metrics.WindowWidth
	height := l.Metrics.WindowHeight

	if width <= 0 || height <= 0 {
		problems = append(problems, "window size must be positive")
	}
	if l.Rail.W != RailWidth {
		problems = append(problems, fmt.Sprintf("rail width = %g, want %g", l.Rail.W, RailWidth))
	}
	if l.Channel.W != ChannelWidth {
		problems = append(problems, fmt.Sprintf("channel width = %g, want %g", l.Channel.W, ChannelWidth))
	}
	if l.RailButtonRadius != RailButtonRadius {
		problems = append(problems, fmt.Sprintf("rail button radius = %g, want %g", l.RailButtonRadius, RailButtonRadius))
	}
	if l.RailButtons == nil && l.Metrics.RailSlots > 0 {
		problems = append(problems, "rail slots were requested but none fit")
	}
	for i, button := range l.RailButtons {
		if button.W != RailButtonSize || button.H != RailButtonSize {
			problems = append(problems, fmt.Sprintf("rail button %d size = %gx%g, want %gx%g", i, button.W, button.H, RailButtonSize, RailButtonSize))
		}
		if !l.Rail.Contains(button.Center()) || button.X < l.Rail.X || button.Right() > l.Rail.Right() {
			problems = append(problems, fmt.Sprintf("rail button %d escapes the rail", i))
		}
		if i > 0 && button.Y < l.RailButtons[i-1].Bottom() {
			problems = append(problems, fmt.Sprintf("rail button %d overlaps the slot above", i))
		}
	}
	if l.Rail.Right() != l.Channel.X {
		problems = append(problems, "channel column does not start at the rail edge")
	}
	if l.Channel.Right() != l.Center.X {
		problems = append(problems, "center canvas does not start at the channel edge")
	}
	if l.Center.Right() != l.RightPanel.X {
		problems = append(problems, "right panel does not start at the center edge")
	}
	if l.RightPanel.Right() != width {
		problems = append(problems, fmt.Sprintf("right panel ends at %g, want %g", l.RightPanel.Right(), width))
	}
	if l.RightPanel.W < RightPanelMinWidth || l.RightPanel.W > RightPanelMaxWidth {
		problems = append(problems, fmt.Sprintf("right panel width = %g, want %g..%g", l.RightPanel.W, RightPanelMinWidth, RightPanelMaxWidth))
	}
	if l.Center.W < CenterMinWidth {
		problems = append(problems, fmt.Sprintf("center canvas width = %g, want at least %g", l.Center.W, CenterMinWidth))
	}
	for name, rect := range map[string]Rect{
		"rail":        l.Rail,
		"channel":     l.Channel,
		"center":      l.Center,
		"right panel": l.RightPanel,
	} {
		if rect.Y != 0 || rect.H != height {
			problems = append(problems, fmt.Sprintf("%s spans y=%g..%g, want 0..%g", name, rect.Y, rect.Bottom(), height))
		}
	}
	if l.Rail.Intersects(l.Channel) || l.Channel.Intersects(l.Center) || l.Center.Intersects(l.RightPanel) {
		problems = append(problems, "columns overlap")
	}
	if !l.ChannelContains(l.UsageDrawer) {
		problems = append(problems, "usage drawer escapes the channel column")
	}
	if l.UsageDrawer.Bottom() != height {
		problems = append(problems, fmt.Sprintf("usage drawer bottom = %g, want %g", l.UsageDrawer.Bottom(), height))
	}
	minDrawer := UsageDrawerCollapsed
	if l.UsageExpanded {
		minDrawer = l.Metrics.UsageExpandedHeight
	}
	if l.UsageDrawer.H < minDrawer {
		problems = append(problems, fmt.Sprintf("usage drawer height = %g, want at least %g", l.UsageDrawer.H, minDrawer))
	}
	if l.UsageDrawer.W != ChannelWidth || l.UsageDrawer.X != l.Channel.X {
		problems = append(problems, "usage drawer must span the channel column")
	}
	if !l.ChannelContains(l.ChannelPinned) {
		problems = append(problems, "pinned section escapes the channel column")
	}
	if !l.ChannelContains(l.ChannelAgents) {
		problems = append(problems, "agent section escapes the channel column")
	}
	if l.ChannelPinned.Intersects(l.ChannelAgents) {
		problems = append(problems, "channel sections overlap")
	}
	if l.ChannelAgents.Intersects(l.UsageDrawer) {
		problems = append(problems, "agent section overlaps the usage drawer")
	}

	if len(problems) > 0 {
		return errors.New("layout violations: " + strings.Join(problems, "; "))
	}
	return nil
}

// ChannelContains reports whether rect sits inside the channel column.
func (l Layout) ChannelContains(rect Rect) bool {
	return rect.X >= l.Channel.X && rect.Right() <= l.Channel.Right() &&
		rect.Y >= l.Channel.Y && rect.Bottom() <= l.Channel.Bottom()
}

// DiffLineKind classifies one row of a unified diff.
type DiffLineKind int

const (
	// DiffContext is an unchanged line shown on both sides.
	DiffContext DiffLineKind = iota
	// DiffAdded is a line the change introduces.
	DiffAdded
	// DiffRemoved is a line the change drops.
	DiffRemoved
)

// String names the line kind for reports.
func (k DiffLineKind) String() string {
	switch k {
	case DiffAdded:
		return "added"
	case DiffRemoved:
		return "removed"
	default:
		return "context"
	}
}

// DiffLine is one row of a diff document.
type DiffLine struct {
	Kind  DiffLineKind
	OldNo int
	NewNo int
	Text  string
}

// DiffDocument is the diff model the right-hand editor surface renders.
type DiffDocument struct {
	Path  string
	Lines []DiffLine
}

// DiffStats counts the rows of a diff document by kind.
type DiffStats struct {
	Added   int
	Removed int
	Context int
}

// Total returns the number of rows.
func (s DiffStats) Total() int { return s.Added + s.Removed + s.Context }

// SyntheticDiff builds a deterministic diff document of exactly lines rows, so
// the 1000-line surface can be measured without a git repository.
func SyntheticDiff(path string, lines int) DiffDocument {
	if lines < 0 {
		lines = 0
	}

	doc := DiffDocument{Path: path, Lines: make([]DiffLine, 0, lines)}
	oldNo, newNo := 1, 1
	for i := 0; i < lines; i++ {
		row := DiffLine{Text: fmt.Sprintf("// synthetic row %04d: handleRequest(ctx, request) error", i+1)}
		switch i % 11 {
		case 3:
			row.Kind = DiffRemoved
			row.OldNo = oldNo
			oldNo++
		case 4:
			row.Kind = DiffAdded
			row.NewNo = newNo
			newNo++
		default:
			row.Kind = DiffContext
			row.OldNo = oldNo
			row.NewNo = newNo
			oldNo++
			newNo++
		}
		doc.Lines = append(doc.Lines, row)
	}
	return doc
}

// Stats counts the rows by kind.
func (d DiffDocument) Stats() DiffStats {
	var stats DiffStats
	for _, line := range d.Lines {
		switch line.Kind {
		case DiffAdded:
			stats.Added++
		case DiffRemoved:
			stats.Removed++
		default:
			stats.Context++
		}
	}
	return stats
}

// VisibleRows returns the inclusive row range a viewport paints for a scroll
// offset, so the surface only lays out the lines in view.
func (d DiffDocument) VisibleRows(lineHeight, viewportHeight, scrollY float64) (first, last int, ok bool) {
	if lineHeight <= 0 || viewportHeight <= 0 || len(d.Lines) == 0 {
		return 0, 0, false
	}
	if scrollY < 0 {
		scrollY = 0
	}

	first = int(scrollY / lineHeight)
	last = int((scrollY+viewportHeight)/lineHeight) - 1
	if first >= len(d.Lines) {
		return 0, 0, false
	}
	if last < first {
		last = first
	}
	if last >= len(d.Lines) {
		last = len(d.Lines) - 1
	}
	return first, last, true
}

// SurfaceKind names the tabs the right-hand workspace hosts.
type SurfaceKind string

const (
	// SurfaceDiff shows the editor diff view.
	SurfaceDiff SurfaceKind = "diff"
	// SurfaceTerminal shows the native PTY terminal.
	SurfaceTerminal SurfaceKind = "terminal"
	// SurfacePreview shows the web preview.
	SurfacePreview SurfaceKind = "preview"
	// SurfaceChecks shows the verification checks.
	SurfaceChecks SurfaceKind = "checks"
)

// TerminalStream models the bounded scrollback the PTY surface keeps while the
// real terminal is still a placeholder.
type TerminalStream struct {
	Rows       int
	Cols       int
	scrollback int

	lines []string
}

// NewTerminalStream creates a terminal placeholder with a bounded scrollback.
func NewTerminalStream(rows, cols, scrollback int) *TerminalStream {
	if scrollback < 1 {
		scrollback = DefaultTerminalScrollback
	}
	return &TerminalStream{Rows: rows, Cols: cols, scrollback: scrollback}
}

// WriteLine appends one line and drops the oldest line past the scrollback.
func (t *TerminalStream) WriteLine(line string) {
	if len(line) > t.Cols && t.Cols > 0 {
		line = line[:t.Cols]
	}
	t.lines = append(t.lines, line)
	if len(t.lines) > t.scrollback {
		t.lines = t.lines[len(t.lines)-t.scrollback:]
	}
}

// Lines returns the retained scrollback.
func (t *TerminalStream) Lines() []string { return t.lines }

// Scrollback returns the configured scrollback bound.
func (t *TerminalStream) Scrollback() int { return t.scrollback }

// IMEProbeState models what a native text field reports to the system input
// method while composing Traditional Chinese Bopomofo input: the committed
// runes, the marked composition runes and the caret index in runes.
type IMEProbeState struct {
	committed   []rune
	composition []rune
	caret       int
}

// Insert appends committed text at the caret.
func (s *IMEProbeState) Insert(text string) {
	if text == "" {
		return
	}
	runes := []rune(text)
	inserted := make([]rune, 0, len(s.committed)+len(runes))
	inserted = append(inserted, s.committed[:s.caret]...)
	inserted = append(inserted, runes...)
	inserted = append(inserted, s.committed[s.caret:]...)
	s.committed = inserted
	s.caret += len(runes)
}

// Compose replaces the marked text with the composition string the IME sends.
func (s *IMEProbeState) Compose(text string) {
	s.composition = []rune(text)
}

// EndComposition commits the composition and clears the marked range. An empty
// commit keeps the composition text, which is what macOS reports on confirm.
func (s *IMEProbeState) EndComposition(commit string) {
	if commit == "" {
		commit = string(s.composition)
	}
	s.composition = nil
	s.Insert(commit)
}

// Backspace deletes one rune of the marked composition while composing, and
// one committed rune otherwise. It reports whether anything was deleted.
func (s *IMEProbeState) Backspace() bool {
	if len(s.composition) > 0 {
		s.composition = s.composition[:len(s.composition)-1]
		return true
	}
	if s.caret <= 0 || len(s.committed) == 0 {
		return false
	}
	next := make([]rune, 0, len(s.committed)-1)
	next = append(next, s.committed[:s.caret-1]...)
	next = append(next, s.committed[s.caret:]...)
	s.committed = next
	s.caret--
	return true
}

// Text returns the committed text followed by the marked composition.
func (s *IMEProbeState) Text() string {
	return string(s.committed) + string(s.composition)
}

// Committed returns the committed text only.
func (s *IMEProbeState) Committed() string { return string(s.committed) }

// Composition returns the marked composition text.
func (s *IMEProbeState) Composition() string { return string(s.composition) }

// Caret returns the caret index in runes from the start of the text.
func (s *IMEProbeState) Caret() int { return s.caret }

func clampFloat(v, low, high float64) float64 {
	if high < low {
		high = low
	}
	if v < low {
		return low
	}
	if v > high {
		return high
	}
	return v
}
