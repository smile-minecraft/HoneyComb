package spike

import (
	"strings"
	"testing"
)

func TestDefaultWorkBeeGlyphValidates(t *testing.T) {
	glyph := DefaultWorkBeeGlyph()
	if err := glyph.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want nil", err)
	}
	if glyph.StrokeWidth != 1.5 {
		t.Fatalf("stroke width = %g, want 1.5", glyph.StrokeWidth)
	}
	if glyph.ViewBoxWidth != 24 || glyph.ViewBoxHeight != 24 {
		t.Fatalf("viewBox = %gx%g, want 24x24", glyph.ViewBoxWidth, glyph.ViewBoxHeight)
	}
	if len(glyph.Paths) < 6 {
		t.Fatalf("path count = %d, want the full line-art bee", len(glyph.Paths))
	}
}

func TestWorkBeeGlyphRejectsUnsafePaths(t *testing.T) {
	cases := []struct {
		name  string
		glyph WorkBeeGlyph
	}{
		{
			name:  "wrong stroke width",
			glyph: WorkBeeGlyph{ViewBoxWidth: 24, ViewBoxHeight: 24, StrokeWidth: 2, Paths: []string{"M0 0 L1 1"}},
		},
		{
			name:  "no paths",
			glyph: WorkBeeGlyph{ViewBoxWidth: 24, ViewBoxHeight: 24, StrokeWidth: 1.5},
		},
		{
			name:  "path without a move command",
			glyph: WorkBeeGlyph{ViewBoxWidth: 24, ViewBoxHeight: 24, StrokeWidth: 1.5, Paths: []string{"L1 1"}},
		},
		{
			name:  "path with markup",
			glyph: WorkBeeGlyph{ViewBoxWidth: 24, ViewBoxHeight: 24, StrokeWidth: 1.5, Paths: []string{"M0 0 L1 1 ><script>"}},
		},
		{
			name:  "empty viewBox",
			glyph: WorkBeeGlyph{StrokeWidth: 1.5, Paths: []string{"M0 0 L1 1"}},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if err := testCase.glyph.Validate(); err == nil {
				t.Fatalf("Validate() = nil, want an error")
			}
		})
	}
}

func TestWorkBeeGlyphSVGIsStrokeOnly(t *testing.T) {
	glyph := DefaultWorkBeeGlyph()
	svg := glyph.SVG()

	for _, want := range []string{
		`fill="none"`,
		`stroke="currentColor"`,
		`stroke-width="1.5"`,
		`viewBox="0 0 24 24"`,
	} {
		if !strings.Contains(svg, want) {
			t.Fatalf("SVG is missing %s:\n%s", want, svg)
		}
	}
	if got := strings.Count(svg, "<path"); got != len(glyph.Paths) {
		t.Fatalf("path elements = %d, want %d", got, len(glyph.Paths))
	}
	if strings.Contains(svg, "#") {
		t.Fatalf("SVG bakes a colour value: %s", svg)
	}
	for _, r := range svg {
		if r > 0x7f {
			t.Fatalf("SVG holds a non-ASCII character %q", string(r))
		}
	}
}

func TestWorkBeeGlyphFitsInsideEveryCell(t *testing.T) {
	layout := HexLayout{Origin: Point{X: 360, Y: 280}, Radius: DefaultHexCellRadius}
	hive := NewHoneycombMap(layout, DefaultHoneycombCells)
	glyph := DefaultWorkBeeGlyph()

	for index, cell := range hive.Cells {
		fitted := glyph.Fit(layout, cell, 6)
		if fitted.W <= 0 || fitted.H <= 0 {
			t.Fatalf("cell %d fit = %+v, want a positive box", index, fitted)
		}
		if fitted.W != fitted.H {
			t.Fatalf("cell %d fit = %gx%g, want a square", index, fitted.W, fitted.H)
		}
		if fitted.W < layout.Radius*0.9 {
			t.Fatalf("cell %d fit = %g wide, want a glyph that fills the cell", index, fitted.W)
		}
		for _, corner := range []Point{
			{X: fitted.X, Y: fitted.Y},
			{X: fitted.Right(), Y: fitted.Y},
			{X: fitted.X, Y: fitted.Bottom()},
			{X: fitted.Right(), Y: fitted.Bottom()},
		} {
			if !layout.Contains(cell, corner) {
				t.Fatalf("cell %d glyph corner %+v escapes the cell", index, corner)
			}
		}
	}
}
