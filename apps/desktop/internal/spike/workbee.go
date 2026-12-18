package spike

import (
	"fmt"
	"math"
	"strings"
)

// WorkBeeGlyph is the monochrome line-art vector the sub-agent marker on the
// task map is drawn from. It is stroke-only with a 1.5 DIP line width; the
// colour comes from the palette token BeeGlyph, so the glyph follows the theme.
type WorkBeeGlyph struct {
	ViewBoxWidth  float64
	ViewBoxHeight float64
	StrokeWidth   float64
	Paths         []string
}

// DefaultWorkBeeGlyph returns the canonical 24x24 WorkBee glyph: head, thorax
// stripes, two wings, antennae and the tail, all drawn as stroked paths.
func DefaultWorkBeeGlyph() WorkBeeGlyph {
	return WorkBeeGlyph{
		ViewBoxWidth:  24,
		ViewBoxHeight: 24,
		StrokeWidth:   1.5,
		Paths: []string{
			"M10.2 4.6 a1.8 1.8 0 1 1 3.6 0 a1.8 1.8 0 1 1 -3.6 0",
			"M11.1 3.2 L9.9 1.7",
			"M12.9 3.2 L14.1 1.7",
			"M12 6.6 L15.5 9 L15.5 14 L12 16.4 L8.5 14 L8.5 9 Z",
			"M8.5 11.2 L15.5 11.2",
			"M8.6 13.1 L15.4 13.1",
			"M8.5 9.6 C5.9 8.2 4.4 9.4 4.9 11.2 C5.4 12.9 7.2 12.9 8.5 11.6",
			"M15.5 9.6 C18.1 8.2 19.6 9.4 19.1 11.2 C18.6 12.9 16.8 12.9 15.5 11.6",
			"M12 16.4 L12 19.3",
		},
	}
}

// Validate rejects a glyph the renderer could not draw safely: a wrong stroke
// width, an empty path list, a path that does not start with a move command,
// or a character outside the SVG path alphabet.
func (g WorkBeeGlyph) Validate() error {
	if g.StrokeWidth != 1.5 {
		return fmt.Errorf("workbee glyph: stroke width = %g, want 1.5", g.StrokeWidth)
	}
	if g.ViewBoxWidth <= 0 || g.ViewBoxHeight <= 0 {
		return fmt.Errorf("workbee glyph: viewBox = %gx%g, want positive", g.ViewBoxWidth, g.ViewBoxHeight)
	}
	if len(g.Paths) == 0 {
		return fmt.Errorf("workbee glyph: no paths")
	}
	for i, path := range g.Paths {
		if !strings.HasPrefix(path, "M") {
			return fmt.Errorf("workbee glyph: path %d must start with a move command", i)
		}
		for _, r := range path {
			if !isPathRune(r) {
				return fmt.Errorf("workbee glyph: path %d holds an unsupported character %q", i, string(r))
			}
		}
	}
	return nil
}

// SVG renders the glyph as a self-contained document. The stroke colour is
// currentColor so no colour value is baked into the resource.
func (g WorkBeeGlyph) SVG() string {
	var out strings.Builder
	fmt.Fprintf(&out, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %g %g" fill="none" stroke="currentColor" stroke-width="%g" stroke-linecap="round" stroke-linejoin="round">`,
		g.ViewBoxWidth, g.ViewBoxHeight, g.StrokeWidth)
	for _, path := range g.Paths {
		fmt.Fprintf(&out, `<path d="%s"/>`, path)
	}
	out.WriteString("</svg>")
	return out.String()
}

// Fit returns the rectangle the glyph occupies when it sits centered in a cell
// and is scaled so its square bounding box stays margin DIPs inside the hexagon.
// The binding constraint is the diagonal edge of the hexagon: a square with half
// extent h fits once h*(1+sqrt(3)) <= sqrt(3)*radius.
func (g WorkBeeGlyph) Fit(layout HexLayout, cell Axial, margin float64) Rect {
	if !layout.Valid() || g.ViewBoxWidth <= 0 || g.ViewBoxHeight <= 0 {
		return Rect{}
	}

	center := layout.Center(cell)
	half := layout.Radius*sqrt3/(1+sqrt3) - margin
	if half <= 0 {
		return Rect{X: center.X, Y: center.Y}
	}

	scale := (2 * half) / math.Max(g.ViewBoxWidth, g.ViewBoxHeight)
	width := g.ViewBoxWidth * scale
	height := g.ViewBoxHeight * scale
	return Rect{X: center.X - width/2, Y: center.Y - height/2, W: width, H: height}
}

func isPathRune(r rune) bool {
	switch {
	case r >= '0' && r <= '9':
		return true
	case r >= 'a' && r <= 'z':
		return true
	case r >= 'A' && r <= 'Z':
		return true
	case r == ' ' || r == ',' || r == '.' || r == '-' || r == '+':
		return true
	default:
		return false
	}
}
