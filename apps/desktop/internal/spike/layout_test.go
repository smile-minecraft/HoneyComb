package spike

import (
	"fmt"
	"strings"
	"testing"
)

func TestComputeLayoutReferenceWindows(t *testing.T) {
	cases := []struct {
		name   string
		width  float64
		height float64
	}{
		{name: "laptop", width: 1440, height: 900},
		{name: "small laptop", width: 1280, height: 800},
		{name: "desktop", width: 1920, height: 1080},
		{name: "external display", width: 2560, height: 1440},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			for _, usageExpanded := range []bool{false, true} {
				layout := ComputeLayout(DefaultLayoutMetrics(testCase.width, testCase.height), usageExpanded)
				if err := layout.Validate(); err != nil {
					t.Fatalf("Validate(usageExpanded=%t) = %v, want nil", usageExpanded, err)
				}
				if layout.Rail.W != RailWidth {
					t.Fatalf("rail width = %g, want %g", layout.Rail.W, RailWidth)
				}
				if layout.Channel.W != ChannelWidth {
					t.Fatalf("channel width = %g, want %g", layout.Channel.W, ChannelWidth)
				}
				if layout.RightPanel.W < RightPanelMinWidth || layout.RightPanel.W > RightPanelMaxWidth {
					t.Fatalf("right panel width = %g, want %g..%g", layout.RightPanel.W, RightPanelMinWidth, RightPanelMaxWidth)
				}
				if layout.RightPanel.Right() != testCase.width {
					t.Fatalf("right panel ends at %g, want %g", layout.RightPanel.Right(), testCase.width)
				}
				if got := layout.Rail.W + layout.Channel.W + layout.Center.W + layout.RightPanel.W; got != testCase.width {
					t.Fatalf("columns sum to %g, want %g", got, testCase.width)
				}
			}
		})
	}
}

func TestComputeLayoutClampsRightPanelWidth(t *testing.T) {
	cases := []struct {
		name string
		want float64
	}{
		{name: "below the floor", want: RightPanelMinWidth},
		{name: "default", want: RightPanelDefaultWidth},
		{name: "above the ceiling", want: RightPanelMaxWidth},
	}
	requested := []float64{300, RightPanelDefaultWidth, 700}
	for i, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			metrics := DefaultLayoutMetrics(1440, 900)
			metrics.RightPanelWidth = requested[i]
			layout := ComputeLayout(metrics, false)
			if layout.RightPanel.W != testCase.want {
				t.Fatalf("right panel width = %g, want %g", layout.RightPanel.W, testCase.want)
			}
			if err := layout.Validate(); err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
		})
	}
}

func TestComputeLayoutRejectsImpossibleWindow(t *testing.T) {
	layout := ComputeLayout(DefaultLayoutMetrics(1024, 768), false)
	err := layout.Validate()
	if err == nil {
		t.Fatalf("Validate() = nil, want a center width violation")
	}
	if !strings.Contains(err.Error(), "center canvas width") {
		t.Fatalf("Validate() = %v, want it to name the center canvas width", err)
	}
}

func TestUsageDrawerExpandsUpwards(t *testing.T) {
	metrics := DefaultLayoutMetrics(1440, 900)
	collapsed := ComputeLayout(metrics, false)
	expanded := ComputeLayout(metrics, true)

	if collapsed.UsageDrawer.H != UsageDrawerCollapsed {
		t.Fatalf("collapsed drawer height = %g, want %g", collapsed.UsageDrawer.H, UsageDrawerCollapsed)
	}
	if expanded.UsageDrawer.H != UsageDrawerExpanded {
		t.Fatalf("expanded drawer height = %g, want %g", expanded.UsageDrawer.H, UsageDrawerExpanded)
	}
	if expanded.UsageDrawer.Y >= collapsed.UsageDrawer.Y {
		t.Fatalf("expanded drawer top = %g, want it above the collapsed top %g", expanded.UsageDrawer.Y, collapsed.UsageDrawer.Y)
	}
	if expanded.UsageDrawer.Bottom() != collapsed.UsageDrawer.Bottom() {
		t.Fatalf("drawer bottoms differ: %g and %g", expanded.UsageDrawer.Bottom(), collapsed.UsageDrawer.Bottom())
	}
	if expanded.ChannelAgents.H >= collapsed.ChannelAgents.H {
		t.Fatalf("agent section height = %g, want it shorter than %g while the drawer is open", expanded.ChannelAgents.H, collapsed.ChannelAgents.H)
	}
}

func TestRailButtonsAreRoundedRectangles(t *testing.T) {
	layout := ComputeLayout(DefaultLayoutMetrics(1440, 900), false)

	if len(layout.RailButtons) != RailSlotCount {
		t.Fatalf("rail button count = %d, want %d", len(layout.RailButtons), RailSlotCount)
	}
	if layout.RailButtonRadius != RailButtonRadius {
		t.Fatalf("rail button radius = %g, want %g", layout.RailButtonRadius, RailButtonRadius)
	}
	for i, button := range layout.RailButtons {
		if button.W != RailButtonSize || button.H != RailButtonSize {
			t.Fatalf("button %d = %gx%g, want %gx%g", i, button.W, button.H, RailButtonSize, RailButtonSize)
		}
		if button.X != (RailWidth-RailButtonSize)/2 {
			t.Fatalf("button %d x = %g, want %g", i, button.X, (RailWidth-RailButtonSize)/2)
		}
		if i > 0 {
			gap := button.Y - layout.RailButtons[i-1].Bottom()
			if gap != RailButtonGap {
				t.Fatalf("gap above button %d = %g, want %g", i, gap, RailButtonGap)
			}
		}
	}
}

func TestSyntheticDiffIsDeterministic(t *testing.T) {
	first := SyntheticDiff("apps/desktop/internal/spike/layout.go", 1000)
	second := SyntheticDiff("apps/desktop/internal/spike/layout.go", 1000)

	if len(first.Lines) != 1000 {
		t.Fatalf("line count = %d, want 1000", len(first.Lines))
	}
	stats := first.Stats()
	if stats.Total() != 1000 {
		t.Fatalf("stats total = %d, want 1000", stats.Total())
	}
	if stats.Added == 0 || stats.Removed == 0 || stats.Context == 0 {
		t.Fatalf("stats = %+v, want every kind present", stats)
	}
	if first.Lines[3].Kind != DiffRemoved {
		t.Fatalf("row 3 kind = %s, want removed", first.Lines[3].Kind)
	}
	if first.Lines[4].Kind != DiffAdded {
		t.Fatalf("row 4 kind = %s, want added", first.Lines[4].Kind)
	}
	for i := range first.Lines {
		if first.Lines[i] != second.Lines[i] {
			t.Fatalf("row %d differs between runs: %+v and %+v", i, first.Lines[i], second.Lines[i])
		}
		if first.Lines[i].Text == "" {
			t.Fatalf("row %d has no text", i)
		}
	}
	if first.Lines[0].OldNo != 1 || first.Lines[0].NewNo != 1 {
		t.Fatalf("first row numbers = %d/%d, want 1/1", first.Lines[0].OldNo, first.Lines[0].NewNo)
	}
}

func TestDiffVisibleRows(t *testing.T) {
	doc := SyntheticDiff("sample.go", 1000)
	cases := []struct {
		name        string
		lineHeight  float64
		viewport    float64
		scroll      float64
		wantFirst   int
		wantLast    int
		wantVisible bool
	}{
		{name: "top of the file", lineHeight: DiffLineHeight, viewport: 640, scroll: 0, wantFirst: 0, wantLast: 34, wantVisible: true},
		{name: "scrolled one screen", lineHeight: DiffLineHeight, viewport: 640, scroll: 640, wantFirst: 35, wantLast: 70, wantVisible: true},
		{name: "negative scroll clamps to the top", lineHeight: DiffLineHeight, viewport: 180, scroll: -50, wantFirst: 0, wantLast: 9, wantVisible: true},
		{name: "viewport taller than the file", lineHeight: DiffLineHeight, viewport: 100000, scroll: 0, wantFirst: 0, wantLast: 999, wantVisible: true},
		{name: "past the end of the file", lineHeight: DiffLineHeight, viewport: 640, scroll: 1000 * DiffLineHeight, wantVisible: false},
		{name: "no line height", lineHeight: 0, viewport: 640, scroll: 0, wantVisible: false},
		{name: "no viewport", lineHeight: DiffLineHeight, viewport: 0, scroll: 0, wantVisible: false},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			first, last, visible := doc.VisibleRows(testCase.lineHeight, testCase.viewport, testCase.scroll)
			if visible != testCase.wantVisible {
				t.Fatalf("visible = %t, want %t", visible, testCase.wantVisible)
			}
			if !visible {
				return
			}
			if first != testCase.wantFirst || last != testCase.wantLast {
				t.Fatalf("rows = %d..%d, want %d..%d", first, last, testCase.wantFirst, testCase.wantLast)
			}
		})
	}
}

func TestTerminalStreamKeepsBoundedScrollback(t *testing.T) {
	stream := NewTerminalStream(24, 40, 100)
	for i := 0; i < 150; i++ {
		stream.WriteLine(fmt.Sprintf("workbee@honeycomb:~$ step %03d", i))
	}

	lines := stream.Lines()
	if len(lines) != 100 {
		t.Fatalf("retained lines = %d, want 100", len(lines))
	}
	if !strings.Contains(lines[0], "step 050") {
		t.Fatalf("oldest retained line = %q, want step 050", lines[0])
	}
	if !strings.Contains(lines[len(lines)-1], "step 149") {
		t.Fatalf("newest line = %q, want step 149", lines[len(lines)-1])
	}
	if stream.Scrollback() != 100 {
		t.Fatalf("scrollback = %d, want 100", stream.Scrollback())
	}

	stream.WriteLine(strings.Repeat("x", 80))
	if got := len(stream.Lines()[len(stream.Lines())-1]); got != 40 {
		t.Fatalf("overlong line kept %d columns, want 40", got)
	}
}

func TestIMEProbeStateBopomofoComposition(t *testing.T) {
	cases := []struct {
		name       string
		steps      func(state *IMEProbeState)
		wantText   string
		wantCommit string
		wantCaret  int
	}{
		{
			name: "compose then commit the candidate",
			steps: func(state *IMEProbeState) {
				state.Compose("ㄋㄧˇ")
				state.EndComposition("你")
			},
			wantText:   "你",
			wantCommit: "你",
			wantCaret:  1,
		},
		{
			name: "backspace edits the marked composition first",
			steps: func(state *IMEProbeState) {
				state.Compose("ㄋㄧˇ")
				state.Backspace()
			},
			wantText:   "ㄋㄧ",
			wantCommit: "",
			wantCaret:  0,
		},
		{
			name: "confirm without a candidate keeps the marked text",
			steps: func(state *IMEProbeState) {
				state.Compose("ㄏㄠˇ")
				state.EndComposition("")
			},
			wantText:   "ㄏㄠˇ",
			wantCommit: "ㄏㄠˇ",
			wantCaret:  3,
		},
		{
			name: "typing continues after a commit",
			steps: func(state *IMEProbeState) {
				state.Insert("測試")
				state.Compose("ㄏㄠ")
				state.EndComposition("好")
			},
			wantText:   "測試好",
			wantCommit: "測試好",
			wantCaret:  3,
		},
		{
			name: "backspace when idle removes one committed rune",
			steps: func(state *IMEProbeState) {
				state.Insert("你好")
				state.Backspace()
			},
			wantText:   "你",
			wantCommit: "你",
			wantCaret:  1,
		},
		{
			name: "backspace on an empty field does nothing",
			steps: func(state *IMEProbeState) {
				state.Backspace()
			},
			wantText:   "",
			wantCommit: "",
			wantCaret:  0,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var state IMEProbeState
			testCase.steps(&state)

			if got := state.Text(); got != testCase.wantText {
				t.Fatalf("Text() = %q, want %q", got, testCase.wantText)
			}
			if got := state.Committed(); got != testCase.wantCommit {
				t.Fatalf("Committed() = %q, want %q", got, testCase.wantCommit)
			}
			if got := state.Caret(); got != testCase.wantCaret {
				t.Fatalf("Caret() = %d, want %d", got, testCase.wantCaret)
			}
		})
	}
}

func TestIMEProbeStateClearsCompositionAfterCommit(t *testing.T) {
	var state IMEProbeState
	state.Compose("ㄗㄨㄛˋ")
	if state.Composition() == "" {
		t.Fatalf("Composition() is empty while composing")
	}
	state.EndComposition("做")
	if state.Composition() != "" {
		t.Fatalf("Composition() = %q after commit, want empty", state.Composition())
	}
	if state.Text() != "做" {
		t.Fatalf("Text() = %q, want %q", state.Text(), "做")
	}
}

func BenchmarkDiffVisibleRows(b *testing.B) {
	doc := SyntheticDiff("sample.go", 1000)
	random := newLCG(0xfeed)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		scroll := random.next() * 1000 * DiffLineHeight
		doc.VisibleRows(DiffLineHeight, 640, scroll)
	}
}

func BenchmarkComputeLayout(b *testing.B) {
	metrics := DefaultLayoutMetrics(1440, 900)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ComputeLayout(metrics, i%2 == 0)
	}
}
