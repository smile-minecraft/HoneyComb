//go:build mygo

// The MyGo window probe. It is behind the mygo build tag because the MyGo
// release that carries this native UI API (github.com/egoist/mygo
// v1.0.0-beta.14) requires go >= 1.27.3 while this workspace pins go 1.27.1 in
// go.work, and workspace mode needs go.work.sum entries for the new module
// graph. MeasuredMyGoFindings records the measurements behind that decision.

package spike

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// MyGoProbeWindow describes the native window the technical spike probe opens.
type MyGoProbeWindow struct {
	Title  string
	Width  int
	Height int
	State  string
}

// DefaultMyGoProbeWindow returns the reference window of the probe.
func DefaultMyGoProbeWindow() MyGoProbeWindow {
	metrics := DefaultLayoutMetrics(1440, 900)
	return MyGoProbeWindow{
		Title:  "HoneyComb Studio Technical Spike",
		Width:  int(metrics.WindowWidth),
		Height: int(metrics.WindowHeight),
		State:  "spike",
	}
}

// MyGoWindowOptions turns the probe window into MyGo window options.
func MyGoWindowOptions(window MyGoProbeWindow, report SpikeReport) mygo.WindowOptions {
	return mygo.WindowOptions{
		Title:    window.Title,
		Width:    window.Width,
		Height:   window.Height,
		StateKey: window.State,
		Content:  ui.View(func() { myGoProbeView(window, report) }),
	}
}

// myGoProbeView builds the four-column shell: the 64 DIP rail, the 248 DIP
// channel column with the usage drawer, the hexagonal task map canvas and the
// right panel with the 1000 line diff and the terminal placeholder.
func myGoProbeView(window MyGoProbeWindow, report SpikeReport) {
	metrics := DefaultLayoutMetrics(float64(window.Width), float64(window.Height))
	layout := ComputeLayout(metrics, false)
	palette := myGoPalette("dark")

	usageExpanded := ui.NewSignal(false)
	imeText := ui.NewSignal("")
	terminalLines := ui.NewSignal("workbee@honeycomb:~$ ")

	hive := NewHoneycombMap(HexLayout{Radius: DefaultHexCellRadius}, DefaultHoneycombCells)
	glyph := DefaultWorkBeeGlyph()

	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(myGoColor(palette.Canvas)),
	).Children(func() {
		myGoRail(palette, layout)
		myGoChannel(palette, layout, usageExpanded, imeText)
		myGoHexCanvas(palette, layout, hive, glyph, report)
		myGoRightPanel(palette, layout, terminalLines)
	})
}

// myGoRail paints the 64 DIP rail with its 42 DIP rounded slots.
func myGoRail(palette Palette, layout Layout) {
	ui.Column().Style(
		s.Width(s.Length(layout.Rail.W)),
		s.Height(s.Fill),
		s.Background(myGoColor(palette.Rail)),
		s.Padding(11),
		s.Gap(RailButtonGap),
	).Children(func() {
		for i := range layout.RailButtons {
			fill := palette.SurfaceRaised
			if i == 0 {
				fill = palette.Accent
			}
			ui.Box().Style(
				s.Width(RailButtonSize),
				s.Height(RailButtonSize),
				s.Background(myGoColor(fill)),
				s.Radius(RailButtonRadius),
			)
		}
	})
}

// myGoChannel paints the 248 DIP channel column: the pinned project section,
// the agent sessions and the usage drawer that expands upwards from the bottom.
func myGoChannel(palette Palette, layout Layout, usageExpanded *ui.Signal[bool], imeText *ui.Signal[string]) {
	ui.Column().Style(
		s.Width(s.Length(layout.Channel.W)),
		s.Height(s.Fill),
		s.Background(myGoColor(palette.Channel)),
	).Children(func() {
		ui.Column().Style(
			s.Height(s.Length(layout.ChannelPinned.H)),
			s.Padding(12),
			s.Gap(6),
		).Children(func() {
			ui.Text("Project overview").Style(s.FontSize(12), s.TextColor(myGoColor(palette.TextMuted)))
			ui.Text("Pinned channels").Style(s.FontSize(13), s.TextColor(myGoColor(palette.Text)))
		})

		ui.Column().Style(
			s.Grow(1),
			s.Padding(12),
			s.Gap(8),
		).Children(func() {
			ui.Text("Main agent sessions").Style(s.FontSize(12), s.TextColor(myGoColor(palette.TextMuted)))
			ui.TextArea(imeText).
				Label("IME probe").
				Placeholder("Type with the Bopomofo input method here").
				Style(s.Width(s.Fill), s.MinHeight(96), s.Background(myGoColor(palette.SurfaceRaised)))
			ui.Button("Toggle usage").OnClick(func() {
				usageExpanded.Update(func(current bool) bool { return !current })
			})
		})

		ui.Box().Style(
			s.Width(s.Fill),
			s.Height(s.Length(layout.UsageDrawer.H)),
			s.Background(myGoColor(palette.SurfaceOverlay)),
			s.Radius(UsageDrawerRadius),
			s.Padding(12),
		).Children(func() {
			ui.Text("Usage").Style(s.FontSize(12), s.TextColor(myGoColor(palette.TextMuted)))
			ui.Text(fmt.Sprintf("expanded=%t", usageExpanded.Get())).Style(s.FontSize(13), s.TextColor(myGoColor(palette.Text)))
		})
	})
}

// myGoHexCanvas paints the hexagonal task map: every cell tile and label lands
// on the center the axial geometry computes, and the WorkBee glyph box shows
// where the vector resource is fitted inside a cell.
func myGoHexCanvas(palette Palette, layout Layout, hive HoneycombMap, glyph WorkBeeGlyph, report SpikeReport) {
	drawn := hive.CenterIn(layout.Center)
	const tileSize = 32.0
	const tileRadius = 8

	ui.Box().Style(
		s.Grow(1),
		s.Height(s.Fill),
		s.Background(myGoColor(palette.Canvas)),
		s.Overflow(s.Clip),
	).Draw(func(painter *ui.Painter, rect ui.Rect) {
		for index, cell := range drawn.Cells {
			center := drawn.Layout.Center(cell)
			fill := palette.HexCell
			if index == 0 {
				fill = palette.HexCellActive
			}
			tile := ui.Rect{X: float32(center.X - tileSize/2), Y: float32(center.Y - tileSize/2), W: tileSize, H: tileSize}
			painter.Fill(tile, myGoColor(fill), tileRadius)
			painter.Border(tile, myGoColor(palette.HexCellBorder), 1, tileRadius)
			label := painter.ShapeText(CellLabel(index), s.FontSize(10), 0)
			painter.Text(label, tile.X+4, tile.Y+9, myGoColor(palette.Text))
		}

		outline := glyph.Fit(drawn.Layout, drawn.Cells[0], 6)
		glyphBox := ui.Rect{X: float32(outline.X), Y: float32(outline.Y), W: float32(outline.W), H: float32(outline.H)}
		painter.Border(glyphBox, myGoColor(palette.BeeGlyph), float32(glyph.StrokeWidth), 0)
		caption := fmt.Sprintf("WorkBee glyph %d paths, %d cells, %d hit misses", len(glyph.Paths), drawn.Len(), report.HexHitMisses)
		painter.Text(painter.ShapeText(caption, s.FontSize(11), 0), rect.X+16, rect.Y+20, myGoColor(palette.TextMuted))
	})
}

// myGoRightPanel paints the 420..560 DIP right panel: the header, the 1000 line
// diff view and the terminal placeholder.
func myGoRightPanel(palette Palette, layout Layout, terminalLines *ui.Signal[string]) {
	document := SyntheticDiff("apps/desktop/internal/spike/layout.go", 1000)
	oldBuffer := editor.NewBuffer(diffText(document, DiffRemoved))
	newBuffer := editor.NewBuffer(diffText(document, DiffAdded))
	language := editor.LanguageFor("layout.go")
	oldBuffer.SetLanguage(language)
	newBuffer.SetLanguage(language)
	diff := &editor.DiffState{Old: oldBuffer, New: newBuffer}
	stats := document.Stats()

	ui.Column().Style(
		s.Width(s.Length(layout.RightPanel.W)),
		s.Height(s.Fill),
		s.Background(myGoColor(palette.Surface)),
	).Children(func() {
		ui.Column().Style(s.Padding(12), s.Gap(6)).Children(func() {
			ui.Text(document.Path).Style(s.FontSize(13), s.TextColor(myGoColor(palette.Text)))
			summary := fmt.Sprintf("%d lines, +%d -%d", len(document.Lines), stats.Added, stats.Removed)
			ui.Text(summary).Style(s.FontSize(11), s.TextColor(myGoColor(palette.TextMuted)))
		})
		editor.DiffView(diff).Style(s.Grow(1), s.Width(s.Fill))
		ui.Column().Style(
			s.Height(160),
			s.Padding(12),
			s.Gap(6),
			s.Background(myGoColor(palette.SurfaceRaised)),
		).Children(func() {
			ui.Text("Terminal placeholder").Style(s.FontSize(12), s.TextColor(myGoColor(palette.TextMuted)))
			ui.TextArea(terminalLines).Style(s.Grow(1), s.Width(s.Fill))
		})
	})
}

// diffText joins the rows one side of the diff shows, so the buffer holds the
// same 1000 rows the headless model measures: the old side keeps removed and
// context rows, the new side keeps added and context rows.
func diffText(document DiffDocument, changed DiffLineKind) string {
	lines := make([]string, 0, len(document.Lines))
	for _, line := range document.Lines {
		if line.Kind == changed || line.Kind == DiffContext {
			lines = append(lines, line.Text)
		}
	}
	return strings.Join(lines, "\n")
}

// myGoPalette resolves the palette the probe window paints with.
func myGoPalette(name string) Palette {
	registry, err := NewRegistryWithPresets()
	if err != nil {
		return Palette{}
	}
	if _, err := registry.Switch(name); err != nil {
		return Palette{}
	}
	theme := registry.Active()
	if theme == nil {
		return Palette{}
	}
	return theme.Palette
}

// myGoColor converts a palette token into the MyGo style colour, falling back
// to the MyGo text token when the hex value cannot be parsed.
func myGoColor(color Color) s.Color {
	parsed, err := s.ParseHex(color.Hex())
	if err != nil {
		return s.Palette.Text
	}
	return parsed
}
