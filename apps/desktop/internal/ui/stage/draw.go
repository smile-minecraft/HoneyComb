package stage

// DrawKind enumerates the declarative primitives a stage view emits.
type DrawKind string

const (
	// DrawRoundRect fills and strokes a rounded rectangle.
	DrawRoundRect DrawKind = "round_rect"
	// DrawPolygon fills and strokes a closed polygon.
	DrawPolygon DrawKind = "polygon"
	// DrawCircle fills and strokes a circle.
	DrawCircle DrawKind = "circle"
	// DrawText lays out a single line of text inside a rectangle.
	DrawText DrawKind = "text"
)

// TextAlign is the horizontal alignment of a text primitive.
type TextAlign string

const (
	// AlignLeft starts text at the left edge of its rectangle.
	AlignLeft TextAlign = "left"
	// AlignCenter centers text in its rectangle.
	AlignCenter TextAlign = "center"
	// AlignRight ends text at the right edge of its rectangle.
	AlignRight TextAlign = "right"
)

// Layer orders primitives from the background up.
const (
	LayerBackground = 0
	LayerAmbient    = 1
	LayerSurface    = 2
	LayerContent    = 3
	LayerOverlay    = 4
	LayerChrome     = 5
)

// Default text sizes used by stage primitives.
const (
	FontSizeTitle  = 14.0
	FontSizeBody   = 13.0
	FontSizeMeta   = 11.0
	FontSizeButton = 12.0
	FontSizeAvatar = 10.0
)

// DrawCommand is one declarative, token-styled drawing primitive. Views never
// emit colour literals: every paint field names a semantic Token that the host
// resolves against the active theme palette before handing it to a renderer.
type DrawCommand struct {
	WorkID       string // Task associated with a board portrait or owner caption.
	Kind         DrawKind
	Tag          string
	Layer        int
	Rect         Rect
	Points       []Point
	Center       Point
	Radius       float64
	CornerRadius float64
	Fill         Token
	FillOpacity  float64
	Stroke       Token
	StrokeWidth  float64
	Text         string
	TextToken    Token
	FontSize     float64
	Align        TextAlign
}

// roundRectCmd builds a rounded rectangle primitive.
func roundRectCmd(tag string, r Rect, corner float64, fill Token, fillOpacity float64, stroke Token, strokeWidth float64, layer int) DrawCommand {
	return DrawCommand{
		Kind:         DrawRoundRect,
		Tag:          tag,
		Layer:        layer,
		Rect:         r,
		CornerRadius: corner,
		Fill:         fill,
		FillOpacity:  fillOpacity,
		Stroke:       stroke,
		StrokeWidth:  strokeWidth,
	}
}

// polygonCmd builds a filled polygon primitive such as a hexagon.
func polygonCmd(tag string, points []Point, fill Token, fillOpacity float64, stroke Token, strokeWidth float64, layer int) DrawCommand {
	return DrawCommand{
		Kind:        DrawPolygon,
		Tag:         tag,
		Layer:       layer,
		Points:      points,
		Fill:        fill,
		FillOpacity: fillOpacity,
		Stroke:      stroke,
		StrokeWidth: strokeWidth,
	}
}

// circleCmd builds a circle primitive.
func circleCmd(tag string, center Point, radius float64, fill Token, fillOpacity float64, stroke Token, strokeWidth float64, layer int) DrawCommand {
	return DrawCommand{
		Kind:        DrawCircle,
		Tag:         tag,
		Layer:       layer,
		Center:      center,
		Radius:      radius,
		Fill:        fill,
		FillOpacity: fillOpacity,
		Stroke:      stroke,
		StrokeWidth: strokeWidth,
	}
}

// finalizeStageCommands drops primitives that carry no area, so a renderer
// never receives a zero-sized rectangle from a collapsed layout slot.
func finalizeStageCommands(commands []DrawCommand) []DrawCommand {
	out := make([]DrawCommand, 0, len(commands))
	for _, command := range commands {
		switch command.Kind {
		case DrawRoundRect, DrawText:
			if command.Rect.Width <= 0 || command.Rect.Height <= 0 {
				continue
			}
		}
		out = append(out, command)
	}
	return out
}

// textCmd builds a text primitive inside r. A non-positive fontSize falls back
// to the body size.
func textCmd(tag, value string, r Rect, token Token, fontSize float64, align TextAlign, layer int) DrawCommand {
	if fontSize <= 0 {
		fontSize = FontSizeBody
	}
	return DrawCommand{
		Kind:      DrawText,
		Tag:       tag,
		Layer:     layer,
		Rect:      r,
		Text:      value,
		TextToken: token,
		FontSize:  fontSize,
		Align:     align,
	}
}
