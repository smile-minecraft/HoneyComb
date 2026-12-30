package stage

import (
	"math"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func almostEqual(a, b, tolerance float64) bool {
	return math.Abs(a-b) <= tolerance
}

func TestHexMapEmptyStateCard(t *testing.T) {
	bounds := Rect{X: 20, Y: 40, Width: 900, Height: 600}
	view := NewHexMapView()
	view.SetBounds(bounds)
	commands := view.Render(0)
	assertCommandsUseTokens(t, commands)
	assertCommandGeometry(t, commands, bounds)
	for _, tag := range []string{"hex.empty", "hex.empty.title", "hex.empty.body", "hex.empty.hint", "hex.empty.badge", "hex.empty.badge.core"} {
		if got := len(commandsWithTag(commands, tag)); got != 1 {
			t.Fatalf("%s rendered %d times, want 1", tag, got)
		}
	}
	if got := len(commandsWithTag(commands, "hex.ambient")); got != 0 {
		t.Fatalf("an unplanned map rendered %d ambient tiles, want the empty state only", got)
	}
	card := commandsWithTag(commands, "hex.empty")[0].Rect
	if !almostEqual(card.Center().X, bounds.Center().X, 1) || !almostEqual(card.Center().Y, bounds.Center().Y, 1) {
		t.Fatalf("empty state card %+v is not centered on the map %+v", card, bounds)
	}
	for _, command := range commandsWithTag(commands, "hex.empty.body") {
		if measured := textWidth(command.Text, command.FontSize); measured > command.Rect.Width+kanbanGeometryEpsilon {
			t.Fatalf("empty state body measures %v, wider than its slot %v", measured, command.Rect.Width)
		}
	}

	tiny := NewHexMapView()
	tinyBounds := Rect{Width: 180, Height: 120}
	tiny.SetBounds(tinyBounds)
	tinyCommands := tiny.Render(0)
	assertCommandsUseTokens(t, tinyCommands)
	assertCommandGeometry(t, tinyCommands, tinyBounds)

	unbounded := NewHexMapView()
	if got := unbounded.Render(0); len(got) != 0 {
		t.Fatalf("a map without bounds rendered %d commands, want none", len(got))
	}
}

func TestHexLayoutCenterAndVertices(t *testing.T) {
	layout := HexLayout{Radius: 60, Origin: Point{X: 300, Y: 200}}
	tests := []struct {
		name  string
		coord protocol.AxialCoord
		want  Point
	}{
		{name: "origin", coord: protocol.AxialCoord{Q: 0, R: 0}, want: Point{X: 300, Y: 200}},
		{name: "east", coord: protocol.AxialCoord{Q: 1, R: 0}, want: Point{X: 300 + 60*hexSqrt3, Y: 200}},
		{name: "south east", coord: protocol.AxialCoord{Q: 1, R: 1}, want: Point{X: 300 + 60*hexSqrt3*1.5, Y: 200 + 90}},
		{name: "south", coord: protocol.AxialCoord{Q: 0, R: 1}, want: Point{X: 300 + 30*hexSqrt3, Y: 200 + 90}},
		{name: "south west", coord: protocol.AxialCoord{Q: -1, R: 1}, want: Point{X: 300 - 30*hexSqrt3, Y: 200 + 90}},
		{name: "north west", coord: protocol.AxialCoord{Q: 0, R: -1}, want: Point{X: 300 - 30*hexSqrt3, Y: 200 - 90}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := layout.Center(test.coord)
			if !almostEqual(got.X, test.want.X, 1e-9) || !almostEqual(got.Y, test.want.Y, 1e-9) {
				t.Fatalf("Center(%+v) = %+v, want %+v", test.coord, got, test.want)
			}
		})
	}

	vertices := layout.Vertices(Point{X: 100, Y: 100})
	if len(vertices) != 6 {
		t.Fatalf("expected six vertices, got %d", len(vertices))
	}
	top := vertices[0]
	if !almostEqual(top.X, 100, 1e-9) || !almostEqual(top.Y, 40, 1e-9) {
		t.Fatalf("first vertex should be the pointy top at (100, 40), got %+v", top)
	}
	for i, vertex := range vertices {
		if distance := vertex.Distance(Point{X: 100, Y: 100}); !almostEqual(distance, 60, 1e-6) {
			t.Fatalf("vertex %d sits at %v from the center, want 60", i, distance)
		}
	}
}

func TestHexLayoutContainsNoMissedClicks(t *testing.T) {
	layout := HexLayout{Radius: 50, Origin: Point{X: 400, Y: 300}}
	center := Point{X: 400, Y: 300}

	if !layout.Contains(center, center) {
		t.Fatalf("the hexagon center must hit")
	}
	for i := 0; i < 6; i++ {
		angle := -math.Pi/2 + float64(i)*math.Pi/3
		direction := Point{X: math.Cos(angle), Y: math.Sin(angle)}
		for _, factor := range []float64{0.25, 0.5, 0.7, 0.949} {
			point := center.Add(direction.X*50*factor, direction.Y*50*factor)
			if !layout.Contains(center, point) {
				t.Fatalf("point %v at %vR along vertex %d must be inside the hexagon", point, factor, i)
			}
		}
	}
	for i := 0; i < 6; i++ {
		angle := -math.Pi/2 + float64(i)*math.Pi/3
		point := center.Add(math.Cos(angle)*55, math.Sin(angle)*55)
		if layout.Contains(center, point) {
			t.Fatalf("point %v beyond vertex %d must be outside the hexagon", point, i)
		}
	}
	// The edge midpoints sit at the inradius; points one pixel beyond must miss.
	for i := 0; i < 6; i++ {
		angle := float64(i) * math.Pi / 3
		direction := Point{X: math.Cos(angle), Y: math.Sin(angle)}
		inside := center.Add(direction.X*43, direction.Y*43)
		outside := center.Add(direction.X*51, direction.Y*51)
		if !layout.Contains(center, inside) {
			t.Fatalf("point %v just inside the edge normal %d must hit", inside, i)
		}
		if layout.Contains(center, outside) {
			t.Fatalf("point %v just outside the edge normal %d must miss", outside, i)
		}
	}
}

func TestHexMapLayoutCentersAndFitsViewport(t *testing.T) {
	viewport := Rect{X: 0, Y: 0, Width: 1200, Height: 800}
	snapshot := testHexSnapshot()
	layout := HexMapLayout(snapshot.Tiles, viewport)
	if layout.Radius < hexRadiusMin || layout.Radius > hexRadiusDefault {
		t.Fatalf("radius %v outside [%v, %v]", layout.Radius, hexRadiusMin, hexRadiusDefault)
	}
	minX, maxX := math.Inf(1), math.Inf(-1)
	minY, maxY := math.Inf(1), math.Inf(-1)
	for _, tile := range snapshot.Tiles {
		center := layout.Center(tile.Coord)
		minX = math.Min(minX, center.X)
		maxX = math.Max(maxX, center.X)
		minY = math.Min(minY, center.Y)
		maxY = math.Max(maxY, center.Y)
		for _, vertex := range layout.Vertices(center) {
			if vertex.X < viewport.X || vertex.X > viewport.Right() || vertex.Y < viewport.Y || vertex.Y > viewport.Bottom() {
				t.Fatalf("vertex %v of tile %v escapes the viewport %+v", vertex, tile.Coord, viewport)
			}
		}
	}
	if !almostEqual(midpoint(minX, maxX), viewport.Center().X, 1e-6) {
		t.Fatalf("tiles center x at %v, want %v", midpoint(minX, maxX), viewport.Center().X)
	}
	if !almostEqual(midpoint(minY, maxY), viewport.Center().Y, 1e-6) {
		t.Fatalf("tiles center y at %v, want %v", midpoint(minY, maxY), viewport.Center().Y)
	}

	empty := HexMapLayout(nil, viewport)
	if empty.Radius != hexRadiusDefault || empty.Origin != viewport.Center() {
		t.Fatalf("empty plan layout = %+v, want default radius at viewport center", empty)
	}

	small := HexMapLayout(snapshot.Tiles, Rect{X: 0, Y: 0, Width: 80, Height: 80})
	if small.Radius != hexRadiusMin {
		t.Fatalf("small viewport radius = %v, want the minimum %v", small.Radius, hexRadiusMin)
	}
}

func TestAmbientRingFadesOutward(t *testing.T) {
	viewport := Rect{X: 0, Y: 0, Width: 1200, Height: 800}
	snapshot := testHexSnapshot()
	layout := HexMapLayout(snapshot.Tiles, viewport)
	ambient := AmbientRing(snapshot.Tiles, layout, ambientRingDepth)

	occupied := make(map[protocol.AxialCoord]bool, len(snapshot.Tiles))
	for _, tile := range snapshot.Tiles {
		occupied[tile.Coord] = true
	}
	ring1 := make(map[protocol.AxialCoord]bool)
	for _, tile := range snapshot.Tiles {
		for _, neighbor := range axialNeighbors(tile.Coord) {
			if !occupied[neighbor] {
				ring1[neighbor] = true
			}
		}
	}
	seen := make(map[protocol.AxialCoord]bool, len(ambient))
	for _, tile := range ambient {
		if occupied[tile.Coord] {
			t.Fatalf("ambient ring overlaps occupied tile %+v", tile.Coord)
		}
		if seen[tile.Coord] {
			t.Fatalf("ambient ring repeats tile %+v", tile.Coord)
		}
		seen[tile.Coord] = true
		if tile.Depth < 1 || tile.Depth > ambientRingDepth {
			t.Fatalf("ambient tile %+v has depth %d outside [1, %d]", tile.Coord, tile.Depth, ambientRingDepth)
		}
		wantCenter := layout.Center(tile.Coord)
		if tile.Center != wantCenter {
			t.Fatalf("ambient tile %+v center = %v, want %v", tile.Coord, tile.Center, wantCenter)
		}
		if tile.Depth == 1 && !almostEqual(tile.Opacity, ambientBaseOpacity, 1e-12) {
			t.Fatalf("depth 1 opacity = %v, want %v", tile.Opacity, ambientBaseOpacity)
		}
		if tile.Depth == 2 && !almostEqual(tile.Opacity, ambientBaseOpacity/2, 1e-12) {
			t.Fatalf("depth 2 opacity = %v, want %v", tile.Opacity, ambientBaseOpacity/2)
		}
	}
	for coord := range ring1 {
		tile, ok := findAmbient(ambient, coord)
		if !ok {
			t.Fatalf("neighbour %+v of an occupied tile is missing from the ambient ring", coord)
		}
		if tile.Depth != 1 {
			t.Fatalf("neighbour %+v has depth %d, want 1", coord, tile.Depth)
		}
	}

	// Ring depth two must contain every neighbour of ring one that is neither
	// occupied nor part of ring one.
	ring2 := make(map[protocol.AxialCoord]bool)
	for coord := range ring1 {
		for _, neighbor := range axialNeighbors(coord) {
			if occupied[neighbor] || ring1[neighbor] {
				continue
			}
			ring2[neighbor] = true
		}
	}
	for coord := range ring2 {
		tile, ok := findAmbient(ambient, coord)
		if !ok || tile.Depth != 2 {
			t.Fatalf("second ring tile %+v = %+v (found %v), want depth 2", coord, tile, ok)
		}
	}
	for _, tile := range ambient {
		if tile.Depth == 2 && !ring2[tile.Coord] {
			t.Fatalf("depth 2 ambient tile %+v is not adjacent to the first ring", tile.Coord)
		}
	}

	again := AmbientRing(snapshot.Tiles, layout, ambientRingDepth)
	if len(again) != len(ambient) {
		t.Fatalf("ambient ring is not deterministic: %d then %d tiles", len(ambient), len(again))
	}
	for i := range ambient {
		if again[i] != ambient[i] {
			t.Fatalf("ambient ring order differs at %d: %+v then %+v", i, ambient[i], again[i])
		}
	}

	single := AmbientRing([]protocol.HexTile{{Coord: protocol.AxialCoord{Q: 0, R: 0}}}, layout, 2)
	depth1, depth2 := 0, 0
	for _, tile := range single {
		switch tile.Depth {
		case 1:
			depth1++
		case 2:
			depth2++
		default:
			t.Fatalf("single tile ambient depth = %d", tile.Depth)
		}
	}
	if depth1 != 6 || depth2 != 12 {
		t.Fatalf("single tile ambient ring has %d depth 1 and %d depth 2 tiles, want 6 and 12", depth1, depth2)
	}
	if AmbientRing(nil, layout, 2) != nil || AmbientRing(snapshot.Tiles, layout, 0) != nil {
		t.Fatalf("ambient ring must be nil without tiles or depth")
	}
}

func findAmbient(tiles []AmbientTile, coord protocol.AxialCoord) (AmbientTile, bool) {
	for _, tile := range tiles {
		if tile.Coord == coord {
			return tile, true
		}
	}
	return AmbientTile{}, false
}

func TestTileStyleForStates(t *testing.T) {
	palette := testPalette()
	tests := []struct {
		name            string
		state           protocol.HexTileState
		wantFill        Token
		wantFillOpacity float64
		wantStroke      Token
		wantStrokeWidth float64
	}{
		{name: "done emerald", state: protocol.HexTileDone, wantFill: TokenSuccess, wantFillOpacity: 0.34, wantStroke: TokenSuccess, wantStrokeWidth: 1.5},
		{name: "in progress honey", state: protocol.HexTileInProgress, wantFill: TokenHoney, wantFillOpacity: 0.28, wantStroke: TokenHoney, wantStrokeWidth: 1.5},
		{name: "review blue border", state: protocol.HexTileReview, wantFill: TokenSurface, wantFillOpacity: 1, wantStroke: TokenReview, wantStrokeWidth: 2},
		{name: "blocked red border", state: protocol.HexTileBlocked, wantFill: TokenSurface, wantFillOpacity: 1, wantStroke: TokenDanger, wantStrokeWidth: 2},
		{name: "open faint", state: protocol.HexTileOpen, wantFill: TokenSurface, wantFillOpacity: 0.55, wantStroke: TokenHairline, wantStrokeWidth: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			style := TileStyleFor(test.state)
			if style.State != test.state {
				t.Fatalf("state = %q, want %q", style.State, test.state)
			}
			if style.Fill != test.wantFill || style.Stroke != test.wantStroke {
				t.Fatalf("fill/stroke = %q/%q, want %q/%q", style.Fill, style.Stroke, test.wantFill, test.wantStroke)
			}
			if style.FillOpacity != test.wantFillOpacity || style.StrokeWidth != test.wantStrokeWidth {
				t.Fatalf("fillOpacity/strokeWidth = %v/%v, want %v/%v", style.FillOpacity, style.StrokeWidth, test.wantFillOpacity, test.wantStrokeWidth)
			}
			for _, token := range []Token{style.Fill, style.Stroke, style.Text} {
				if !token.Valid() {
					t.Fatalf("style token %q is not defined", token)
				}
				if _, ok := token.Resolve(palette); !ok {
					t.Fatalf("style token %q does not resolve", token)
				}
			}
		})
	}
}

func TestBeeAnimationVariants(t *testing.T) {
	tests := []struct {
		name          string
		variant       protocol.BeeVisualVariant
		wantAnimated  bool
		wantPaused    bool
		wantAmplitude float64
		wantFloatMs   float64
		wantWingMs    float64
		wantBody      Token
		wantBadge     Token
	}{
		{name: "worker amber", variant: protocol.BeeVisualWorkerAmber, wantAnimated: true, wantPaused: false, wantAmplitude: beeWorkerFloatAmplitude, wantFloatMs: beeWorkerFloatPeriodMs, wantWingMs: beeWorkerWingPeriodMs, wantBody: TokenHoney, wantBadge: TokenNone},
		{name: "reviewer blue", variant: protocol.BeeVisualReviewerBlue, wantAnimated: true, wantPaused: false, wantAmplitude: beeReviewerFloatAmplitude, wantFloatMs: beeReviewerFloatPeriodMs, wantWingMs: beeReviewerWingPeriodMs, wantBody: TokenReview, wantBadge: TokenNone},
		{name: "halted gray", variant: protocol.BeeVisualHaltedGray, wantAnimated: false, wantPaused: true, wantAmplitude: 0, wantFloatMs: 0, wantWingMs: 0, wantBody: TokenTextMuted, wantBadge: TokenBadgePaused},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			bee := protocol.WorkBeeInstance{Variant: test.variant}
			animation := BeeAnimationFor(bee)
			if animation.Variant != test.variant {
				t.Fatalf("variant = %q, want %q", animation.Variant, test.variant)
			}
			if animation.Animated != test.wantAnimated || animation.Paused != test.wantPaused {
				t.Fatalf("animated/paused = %v/%v, want %v/%v", animation.Animated, animation.Paused, test.wantAnimated, test.wantPaused)
			}
			if animation.FloatAmplitude != test.wantAmplitude || animation.FloatPeriodMs != test.wantFloatMs || animation.WingPeriodMs != test.wantWingMs {
				t.Fatalf("motion = (%v, %v, %v), want (%v, %v, %v)", animation.FloatAmplitude, animation.FloatPeriodMs, animation.WingPeriodMs, test.wantAmplitude, test.wantFloatMs, test.wantWingMs)
			}
			style := BeeStyleFor(test.variant)
			if style.Body != test.wantBody || style.Wing != test.wantBody {
				t.Fatalf("body/wing = %q/%q, want %q", style.Body, style.Wing, test.wantBody)
			}
			if style.Paused != test.wantPaused {
				t.Fatalf("style paused = %v, want %v", style.Paused, test.wantPaused)
			}
			if test.wantBadge == TokenNone {
				if style.Badge != TokenNone || animation.PauseBadge != TokenNone {
					t.Fatalf("moving bee must not carry a pause badge, got %q/%q", style.Badge, animation.PauseBadge)
				}
			} else if style.Badge != test.wantBadge || animation.PauseBadge != test.wantBadge {
				t.Fatalf("pause badge = %q/%q, want %q", style.Badge, animation.PauseBadge, test.wantBadge)
			}
			if !test.wantAnimated {
				for _, timeMs := range []int64{0, 1, 700, 123456} {
					if animation.FloatOffset(timeMs) != 0 {
						t.Fatalf("halted bee floats at %dms", timeMs)
					}
					if animation.WingPhase(timeMs) != 0 {
						t.Fatalf("halted bee flaps at %dms", timeMs)
					}
				}
			}
		})
	}

	worker := BeeAnimationFor(protocol.WorkBeeInstance{Variant: protocol.BeeVisualWorkerAmber})
	if offset := worker.FloatOffset(0); !almostEqual(offset, 0, 1e-9) {
		t.Fatalf("worker offset at 0ms = %v, want 0", offset)
	}
	if offset := worker.FloatOffset(int64(worker.FloatPeriodMs / 4)); !almostEqual(offset, beeWorkerFloatAmplitude, 1e-9) {
		t.Fatalf("worker offset at a quarter period = %v, want %v", offset, beeWorkerFloatAmplitude)
	}
	reviewer := BeeAnimationFor(protocol.WorkBeeInstance{Variant: protocol.BeeVisualReviewerBlue})
	if offset := reviewer.FloatOffset(0); !almostEqual(offset, beeReviewerFloatAmplitude, 1e-9) {
		t.Fatalf("reviewer phase offset at 0ms = %v, want %v", offset, beeReviewerFloatAmplitude)
	}
	if worker.WingPhase(0) != reviewer.WingPhase(0)-0.5 && !almostEqual(worker.WingPhase(0), 0, 1e-12) {
		t.Fatalf("worker wing phase at 0ms = %v, want 0", worker.WingPhase(0))
	}
	if !almostEqual(reviewer.WingPhase(0), 0.5, 1e-12) {
		t.Fatalf("reviewer wing phase at 0ms = %v, want 0.5", reviewer.WingPhase(0))
	}
	for _, timeMs := range []int64{0, 7, 123, 1600, 99991} {
		for _, animation := range []BeeAnimation{worker, reviewer} {
			phase := animation.WingPhase(timeMs)
			if phase < 0 || phase >= 1 {
				t.Fatalf("wing phase %v at %dms outside [0, 1)", phase, timeMs)
			}
		}
	}
}

func TestPlacePopupAvoidsCanvasEdges(t *testing.T) {
	cardWidth, cardHeight := 264.0, 180.0
	tests := []struct {
		name       string
		bounds     Rect
		target     Rect
		wantSide   PopupSide
		mayOverlap bool
	}{
		{name: "center prefers right", bounds: Rect{Width: 1200, Height: 800}, target: Rect{X: 500, Y: 350, Width: 104, Height: 104}, wantSide: PopupRight},
		{name: "right edge flips left", bounds: Rect{Width: 1200, Height: 800}, target: Rect{X: 1060, Y: 350, Width: 104, Height: 104}, wantSide: PopupLeft},
		{name: "left edge keeps right", bounds: Rect{Width: 1200, Height: 800}, target: Rect{X: 4, Y: 350, Width: 104, Height: 104}, wantSide: PopupRight},
		{name: "bottom edge flips above", bounds: Rect{Width: 1200, Height: 500}, target: Rect{X: 548, Y: 380, Width: 104, Height: 104}, wantSide: PopupAbove},
		{name: "top edge flips below", bounds: Rect{Width: 1200, Height: 500}, target: Rect{X: 548, Y: 4, Width: 104, Height: 104}, wantSide: PopupBelow},
		{name: "narrow canvas uses below", bounds: Rect{Width: 300, Height: 800}, target: Rect{X: 98, Y: 380, Width: 104, Height: 104}, wantSide: PopupBelow},
		{name: "tiny canvas falls back to clamped right", bounds: Rect{Width: 200, Height: 400}, target: Rect{X: 48, Y: 150, Width: 104, Height: 104}, wantSide: PopupRight, mayOverlap: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			anchor := PlacePopup(test.bounds, test.target, cardWidth, cardHeight)
			if anchor.Side != test.wantSide {
				t.Fatalf("side = %q, want %q (rect %+v)", anchor.Side, test.wantSide, anchor.Rect)
			}
			if anchor.Anchor != test.target.Center() {
				t.Fatalf("anchor = %v, want target center %v", anchor.Anchor, test.target.Center())
			}
			safe := test.bounds.Inset(popupMargin)
			rect := anchor.Rect
			if rect.X < safe.X-1e-9 || rect.Y < safe.Y-1e-9 || rect.Right() > safe.Right()+1e-9 || rect.Bottom() > safe.Bottom()+1e-9 {
				t.Fatalf("popup %+v escapes the padded canvas %+v", rect, safe)
			}
			if rect.Width > cardWidth+1e-9 || rect.Height > cardHeight+1e-9 {
				t.Fatalf("popup %+v grew past its natural size", rect)
			}
			// Whenever a side fits, the card must not cover the selected target.
			if !test.mayOverlap && rect.Contains(test.target.Center()) {
				t.Fatalf("popup %+v covers the selected target %+v", rect, test.target)
			}
			switch test.wantSide {
			case PopupRight:
				if anchor.Rect.X != test.target.Right()+popupGap && test.bounds.Width >= 300 {
					t.Fatalf("right popup starts at %v, want %v", anchor.Rect.X, test.target.Right()+popupGap)
				}
			case PopupLeft, PopupBelow, PopupAbove:
				// The fully fitting cases keep the exact gap on the chosen side.
				if test.bounds.Width >= 300 {
					switch test.wantSide {
					case PopupLeft:
						if anchor.Rect.Right() != test.target.X-popupGap {
							t.Fatalf("left popup ends at %v, want %v", anchor.Rect.Right(), test.target.X-popupGap)
						}
					case PopupBelow:
						if anchor.Rect.Y != test.target.Bottom()+popupGap {
							t.Fatalf("below popup starts at %v, want %v", anchor.Rect.Y, test.target.Bottom()+popupGap)
						}
					case PopupAbove:
						if anchor.Rect.Bottom() != test.target.Y-popupGap {
							t.Fatalf("above popup ends at %v, want %v", anchor.Rect.Bottom(), test.target.Y-popupGap)
						}
					}
				}
			}
		})
	}
}

func newTestHexMap(t *testing.T) *HexMapView {
	t.Helper()
	view := NewHexMapView()
	view.SetBounds(Rect{X: 0, Y: 0, Width: 1200, Height: 800})
	view.Apply(testHexSnapshot())
	return view
}

func TestHexMapClickShowsCardAndActions(t *testing.T) {
	view := newTestHexMap(t)
	layout := view.Layout()

	// Clicking the WorkBee marker selects the bee and opens its card.
	beeCenter := layout.Center(protocol.AxialCoord{Q: 1, R: 0})
	out := view.Click(beeCenter)
	if !out.Handled || !out.Changed || out.Action != ActionSelectWork {
		t.Fatalf("bee click outcome = %+v, want a handled select_work", out)
	}
	if out.WorkID != "task-b" || out.RunID != "run-worker" {
		t.Fatalf("bee click selected %q/%q, want task-b/run-worker", out.WorkID, out.RunID)
	}
	selection := view.Selection()
	if selection.Kind != SelectionBee || selection.Coord != (protocol.AxialCoord{Q: 1, R: 0}) || selection.WorkID != "task-b" {
		t.Fatalf("selection = %+v, want the task-b bee", selection)
	}
	card, ok := view.Card()
	if !ok {
		t.Fatalf("bee click must open the info card")
	}
	if card.Title != "WorkBee Amber" || card.Role != protocol.RunRoleWorker || card.CurrentStep != "Wiring kanban columns" {
		t.Fatalf("card = %+v, want the bee name, role, and step", card)
	}
	if card.ElapsedMs != 580000 || card.ElapsedLabel != "9m 40s" {
		t.Fatalf("card elapsed = %d/%q, want 580000/9m 40s", card.ElapsedMs, card.ElapsedLabel)
	}
	wantRows := map[string]string{
		"Role":    protocol.RunRoleWorker,
		"Task":    "Kanban board",
		"Step":    "Wiring kanban columns",
		"State":   string(protocol.HexTileInProgress),
		"Elapsed": "9m 40s",
	}
	gotRows := make(map[string]string, len(card.Rows))
	for _, row := range card.Rows {
		gotRows[row.Label] = row.Value
	}
	for label, want := range wantRows {
		if gotRows[label] != want {
			t.Fatalf("card row %q = %q, want %q", label, gotRows[label], want)
		}
	}
	if len(card.Actions) != 2 || card.Actions[0].Label != "Diff" || card.Actions[0].Panel != DeckPanelDiff || card.Actions[1].Label != "Terminal" || card.Actions[1].Panel != DeckPanelTerminal {
		t.Fatalf("card actions = %+v, want Diff and Terminal deck jumps", card.Actions)
	}
	popup, ok := view.Popup()
	if !ok {
		t.Fatalf("bee click must resolve a popup anchor")
	}
	if popup.Rect != card.Rect {
		t.Fatalf("popup rect %+v differs from card rect %+v", popup.Rect, card.Rect)
	}
	safe := (Rect{X: 0, Y: 0, Width: 1200, Height: 800}).Inset(popupMargin)
	if card.Rect.X < safe.X || card.Rect.Y < safe.Y || card.Rect.Right() > safe.Right() || card.Rect.Bottom() > safe.Bottom() {
		t.Fatalf("info card %+v escapes the canvas", card.Rect)
	}

	// Clicking the Diff action jumps to the right-hand deck.
	diffOut := view.Click(card.Actions[0].Rect.Center())
	if !diffOut.Handled || diffOut.Action != ActionOpenDeck || diffOut.Panel != DeckPanelDiff {
		t.Fatalf("Diff click outcome = %+v, want open_deck diff", diffOut)
	}
	if diffOut.WorkID != "task-b" || diffOut.RunID != "run-worker" {
		t.Fatalf("Diff click targets %q/%q, want task-b/run-worker", diffOut.WorkID, diffOut.RunID)
	}
	terminalOut := view.Click(card.Actions[1].Rect.Center())
	if terminalOut.Action != ActionOpenDeck || terminalOut.Panel != DeckPanelTerminal {
		t.Fatalf("Terminal click outcome = %+v, want open_deck terminal", terminalOut)
	}

	// Clicking the card body keeps the selection.
	bodyOut := view.Click(Point{X: card.Rect.X + infoCardPadding + 4, Y: card.Rect.Y + infoCardPadding + 4})
	if !bodyOut.Handled || bodyOut.Changed || bodyOut.Action != ActionNone {
		t.Fatalf("card body click outcome = %+v, want handled with no change", bodyOut)
	}
	if view.Selection().Kind == SelectionNone {
		t.Fatalf("card body click must keep the selection")
	}

	// A click on empty canvas collapses the card.
	blankOut := view.Click(Point{X: 1190, Y: 10})
	if !blankOut.Handled || !blankOut.Changed || blankOut.Action != ActionClearSelection {
		t.Fatalf("blank click outcome = %+v, want clear_selection", blankOut)
	}
	if _, ok := view.Card(); ok {
		t.Fatalf("blank click must close the info card")
	}
	if _, ok := view.Popup(); ok {
		t.Fatalf("blank click must clear the popup anchor")
	}
	if view.Selection().Kind != SelectionNone {
		t.Fatalf("blank click must clear the selection")
	}

	// Escape collapses an open card and is a no-op without one.
	view.Click(beeCenter)
	escOut := view.Key(KeyEscape)
	if !escOut.Handled || !escOut.Changed || escOut.Action != ActionClearSelection {
		t.Fatalf("escape outcome = %+v, want clear_selection", escOut)
	}
	escAgain := view.Key(KeyEscape)
	if !escAgain.Handled || escAgain.Changed {
		t.Fatalf("second escape outcome = %+v, want handled without change", escAgain)
	}
	fresh := newTestHexMap(t)
	if out := fresh.Click(Point{X: 1190, Y: 10}); out.Handled || out.Changed {
		t.Fatalf("blank click without a selection = %+v, want an unhandled miss", out)
	}
}

func TestHexMapClickHitsEveryTile(t *testing.T) {
	view := newTestHexMap(t)
	layout := view.Layout()
	for _, geo := range view.tiles {
		target := geo.Tile
		offsets := []Point{
			geo.Center,
		}
		for i := 0; i < 6; i++ {
			angle := -math.Pi/2 + float64(i)*math.Pi/3
			offsets = append(offsets, geo.Center.Add(math.Cos(angle)*layout.Radius*0.55, math.Sin(angle)*layout.Radius*0.55))
			offsets = append(offsets, geo.Center.Add(math.Cos(angle)*layout.Radius*0.88, math.Sin(angle)*layout.Radius*0.88))
		}
		for _, point := range offsets {
			view.ClearSelection()
			out := view.Click(point)
			if !out.Handled || out.WorkID != target.WorkID {
				t.Fatalf("click at %v hit %q (handled=%v), want tile %q", point, out.WorkID, out.Handled, target.WorkID)
			}
			if view.Selection().Coord != target.Coord {
				t.Fatalf("click at %v selected %+v, want tile %+v", point, view.Selection().Coord, target.Coord)
			}
		}
		// Clicks at vertex radius stay on the tile as well.
		for i := 0; i < 6; i++ {
			angle := -math.Pi/2 + float64(i)*math.Pi/3
			point := geo.Center.Add(math.Cos(angle)*layout.Radius*0.9, math.Sin(angle)*layout.Radius*0.9)
			view.ClearSelection()
			if out := view.Click(point); out.WorkID != target.WorkID {
				t.Fatalf("vertex-near click at %v hit %q, want %q", point, out.WorkID, target.WorkID)
			}
		}
		// A tile without a bee opens a card with the tile title and no role row.
		if target.Bee == nil {
			view.ClearSelection()
			view.Click(geo.Center)
			card, ok := view.Card()
			if !ok {
				t.Fatalf("tile %q click must open a card", target.WorkID)
			}
			if card.Title != target.ShortTitle {
				t.Fatalf("tile card title = %q, want %q", card.Title, target.ShortTitle)
			}
			if card.Role != "" {
				t.Fatalf("tile card without a bee must not carry a role, got %q", card.Role)
			}
		}
		// A click on the tile body outside the bee still selects the tile.
		bodyOffset := geo.Center.Add(layout.Radius*0.62, 0)
		view.ClearSelection()
		tileOut := view.Click(bodyOffset)
		if !tileOut.Handled || tileOut.Action != ActionSelectWork || tileOut.WorkID != target.WorkID {
			t.Fatalf("tile body click at %v outcome = %+v, want select_work %q", bodyOffset, tileOut, target.WorkID)
		}
		wantKind := SelectionTile
		if target.Bee != nil {
			wantKind = SelectionTile
		}
		if view.Selection().Kind != wantKind {
			t.Fatalf("tile body click selection kind = %q, want %q", view.Selection().Kind, wantKind)
		}
	}
}

func TestHexMapSelectWorkLocatesTile(t *testing.T) {
	view := newTestHexMap(t)
	if !view.SelectWork("task-c") {
		t.Fatalf("SelectWork(task-c) must find the tile")
	}
	selection := view.Selection()
	if selection.Kind != SelectionTile || selection.Coord != (protocol.AxialCoord{Q: 0, R: 1}) || selection.WorkID != "task-c" {
		t.Fatalf("selection = %+v, want tile task-c", selection)
	}
	card, ok := view.Card()
	if !ok || card.Title != "Conversation" || card.State != protocol.HexTileReview {
		t.Fatalf("card = %+v (open=%v), want the Conversation tile", card, ok)
	}
	if !view.SelectWork("task-b") {
		t.Fatalf("SelectWork(task-b) must find the tile")
	}
	if selection := view.Selection(); selection.Kind != SelectionBee || selection.RunID != "run-worker" {
		t.Fatalf("selection = %+v, want the bee of task-b", selection)
	}
	before := view.Selection()
	if view.SelectWork("task-missing") {
		t.Fatalf("SelectWork(task-missing) must report a miss")
	}
	if view.Selection() != before {
		t.Fatalf("a missed locate must not change the selection")
	}
	if view.SelectWork("") || view.SelectWork("   ") {
		t.Fatalf("SelectWork with a blank id must report a miss")
	}
}

func TestHexMapRenderTokensAndBeeMotion(t *testing.T) {
	view := newTestHexMap(t)
	commands := view.Render(0)
	assertCommandsUseTokens(t, commands)

	ambientCommands := commandsWithTag(commands, "hex.ambient")
	if len(ambientCommands) != len(view.Ambient()) {
		t.Fatalf("rendered %d ambient hexes, want %d", len(ambientCommands), len(view.Ambient()))
	}
	ambient := view.Ambient()
	for i, command := range ambientCommands {
		if command.Fill != TokenSurface || !almostEqual(command.FillOpacity, ambient[i].Opacity, 1e-12) {
			t.Fatalf("ambient[%d] fill = %q/%v, want %q/%v", i, command.Fill, command.FillOpacity, TokenSurface, ambient[i].Opacity)
		}
		if command.Kind != DrawPolygon || len(command.Points) != 6 {
			t.Fatalf("ambient[%d] = %+v, want a six-point polygon", i, command)
		}
	}
	if len(ambient) < 2 {
		t.Fatalf("expected an ambient ring around the plan, got %d tiles", len(ambient))
	}
	if ambient[0].Opacity <= ambient[len(ambient)-1].Opacity {
		t.Fatalf("ambient ring opacity must fade outward: %v then %v", ambient[0].Opacity, ambient[len(ambient)-1].Opacity)
	}

	dones := commandsWithTag(commands, "hex.tile.done")
	if len(dones) != 1 || dones[0].Fill != TokenSuccess || dones[0].Stroke != TokenSuccess {
		t.Fatalf("done tiles = %+v, want one emerald tile", dones)
	}
	inProgress := commandsWithTag(commands, "hex.tile.in_progress")
	if len(inProgress) != 1 || inProgress[0].Fill != TokenHoney || inProgress[0].Stroke != TokenHoney {
		t.Fatalf("in-progress tiles = %+v, want one honey tile", inProgress)
	}
	review := commandsWithTag(commands, "hex.tile.review")
	if len(review) != 1 || review[0].Stroke != TokenReview || review[0].StrokeWidth != 2 {
		t.Fatalf("review tiles = %+v, want one blue-bordered tile", review)
	}
	blocked := commandsWithTag(commands, "hex.tile.blocked")
	if len(blocked) != 1 || blocked[0].Stroke != TokenDanger || blocked[0].StrokeWidth != 2 {
		t.Fatalf("blocked tiles = %+v, want one red-bordered tile", blocked)
	}
	open := commandsWithTag(commands, "hex.tile.open")
	if len(open) != 1 || open[0].Stroke != TokenHairline || open[0].FillOpacity != 0.55 {
		t.Fatalf("open tiles = %+v, want one faint tile", open)
	}

	// The worker bee floats with the expected offset and carries no pause badge.
	layouts := view.Layout()
	beeCenter := layouts.Center(protocol.AxialCoord{Q: 1, R: 0})
	workerAnimation := BeeAnimationFor(protocol.WorkBeeInstance{Variant: protocol.BeeVisualWorkerAmber})
	const sampleMs = 400
	bodies := commandsWithTag(commandsWithTag(view.Render(sampleMs), "bee.body"), "bee.body")
	if len(bodies) != 1 {
		t.Fatalf("expected one bee body, got %d", len(bodies))
	}
	wantY := beeCenter.Y + workerAnimation.FloatOffset(sampleMs)
	if !almostEqual(bodies[0].Center.Y, wantY, 1e-9) || !almostEqual(bodies[0].Center.X, beeCenter.X, 1e-9) {
		t.Fatalf("bee body center = %v, want %v", bodies[0].Center, Point{X: beeCenter.X, Y: wantY})
	}
	if bodies[0].Fill != TokenHoney {
		t.Fatalf("worker bee body fill = %q, want %q", bodies[0].Fill, TokenHoney)
	}
	if pauses := commandsWithTag(view.Render(sampleMs), "bee.pause"); len(pauses) != 0 {
		t.Fatalf("moving bee must not render a pause badge, got %d", len(pauses))
	}
	if commandsWithTag(view.Render(sampleMs), "bee.wing")[0].Fill != TokenHoney {
		t.Fatalf("worker wing must share the honey token")
	}

	// A halted reviewer is gray, frozen, and carries the pause badge.
	halted := testHexSnapshot()
	haltedBee := protocol.WorkBeeInstance{
		RunID:       "run-halted",
		Name:        "Halted Reviewer",
		Role:        protocol.RunRoleReviewer,
		Variant:     protocol.BeeVisualHaltedGray,
		TaskID:      "task-b",
		CurrentStep: "Waiting for review",
		Status:      protocol.WorkBeeStatusPaused,
		ElapsedMs:   92000,
	}
	halted.Tiles[1].Bee = &haltedBee
	haltedView := NewHexMapView()
	haltedView.SetBounds(Rect{X: 0, Y: 0, Width: 1200, Height: 800})
	haltedView.Apply(halted)
	first := commandsWithTag(haltedView.Render(0), "bee.body")
	second := commandsWithTag(haltedView.Render(123456), "bee.body")
	if len(first) != 1 || len(second) != 1 {
		t.Fatalf("expected one halted bee body, got %d and %d", len(first), len(second))
	}
	if first[0].Center != second[0].Center {
		t.Fatalf("halted bee moved: %v then %v", first[0].Center, second[0].Center)
	}
	if first[0].Fill != TokenTextMuted {
		t.Fatalf("halted bee body fill = %q, want %q", first[0].Fill, TokenTextMuted)
	}
	pauses := commandsWithTag(haltedView.Render(0), "bee.pause")
	if len(pauses) != 1 || pauses[0].Fill != TokenBadgePaused {
		t.Fatalf("halted bee pause badge = %+v, want one %q badge", pauses, TokenBadgePaused)
	}
	if body := commandsWithTag(haltedView.Render(0), "bee.body")[0]; body.Fill == TokenHoney {
		t.Fatalf("halted bee must not use the honey token")
	}

	// Selection renders the ring plus the card and its actions.
	view.SelectWork("task-b")
	selected := view.Render(0)
	assertCommandsUseTokens(t, selected)
	if rings := commandsWithTag(selected, "hex.selected"); len(rings) != 1 || rings[0].Stroke != TokenHoney {
		t.Fatalf("selection ring = %+v, want one honey outline", rings)
	}
	cardCommands := commandsWithTag(selected, "hex.card")
	if len(cardCommands) != 1 || cardCommands[0].Fill != TokenElevated {
		t.Fatalf("card commands = %+v, want one elevated card", cardCommands)
	}
	labels := commandsWithTag(selected, "hex.card.action.label")
	gotLabels := make([]string, 0, len(labels))
	for _, label := range labels {
		gotLabels = append(gotLabels, label.Text)
	}
	if len(gotLabels) != 2 || gotLabels[0] != "Diff" || gotLabels[1] != "Terminal" {
		t.Fatalf("card action labels = %v, want [Diff Terminal]", gotLabels)
	}
	titles := commandsWithTag(selected, "hex.card.title")
	if len(titles) != 1 || titles[0].Text != "WorkBee Amber" {
		t.Fatalf("card title command = %+v, want WorkBee Amber", titles)
	}
}

// lensTestSnapshot returns the shared fixture with a WorkBee that has spent
// part of its budget, so the token cost lens has a measure to show.
func lensTestSnapshot() protocol.PlanHexMapSnapshot {
	snapshot := testHexSnapshot()
	bee := *snapshot.Tiles[1].Bee
	bee.Steps = 9
	bee.MaxSteps = 30
	bee.ContextPercent = 52
	snapshot.Tiles[1].Bee = &bee
	return snapshot
}

// lensTestData gives every task of the fixture a risk level.
func lensTestData() LensData {
	return LensData{Risk: map[string]protocol.RiskLevel{
		"task-a": protocol.RiskLow,
		"task-b": protocol.RiskHigh,
		"task-c": protocol.RiskMedium,
		"task-d": protocol.RiskHigh,
		"task-e": protocol.RiskLow,
	}}
}

// lensRingsByWork indexes the lens rings of one render by work id.
func lensRingsByWork(commands []DrawCommand) map[string]Token {
	out := map[string]Token{}
	for _, command := range commandsWithTag(commands, "hex.lens.ring") {
		out[command.WorkID] = command.Stroke
	}
	return out
}

// lensLabelsByWork indexes the lens badges of one render by work id.
func lensLabelsByWork(commands []DrawCommand) map[string]string {
	out := map[string]string{}
	for _, command := range commandsWithTag(commands, "hex.lens.label") {
		out[command.WorkID] = command.Text
	}
	return out
}

// coordOfWork returns the axial coordinate of one task of the map.
func coordOfWork(view *HexMapView, workID string) (protocol.AxialCoord, bool) {
	for _, geo := range view.tiles {
		if geo.Tile.WorkID == workID {
			return geo.Tile.Coord, true
		}
	}
	return protocol.AxialCoord{}, false
}

// TestHexMapLensesDecorateEveryRoom proves the four lenses of the work map:
// the status lens leaves every room to its tile state, and each analytic lens
// draws one ring per room it has a measure for, plus the badge that says the
// measure out loud.
func TestHexMapLensesDecorateEveryRoom(t *testing.T) {
	tests := []struct {
		name   string
		lens   Lens
		rings  map[string]Token
		labels map[string]string
	}{
		{
			name:   "status leaves the rooms to their state",
			lens:   LensStatus,
			rings:  map[string]Token{},
			labels: map[string]string{},
		},
		{
			name: "risk colours every room by its work item",
			lens: LensRisk,
			rings: map[string]Token{
				"task-a": TokenSuccess,
				"task-b": TokenDanger,
				"task-c": TokenHoney,
				"task-d": TokenDanger,
				"task-e": TokenSuccess,
			},
			labels: map[string]string{
				"task-a": "low",
				"task-b": "high",
				"task-c": "medium",
				"task-d": "high",
				"task-e": "low",
			},
		},
		{
			name:   "token cost measures the room a WorkBee is spending on",
			lens:   LensTokenCost,
			rings:  map[string]Token{"task-b": TokenHoney},
			labels: map[string]string{"task-b": "52%"},
		},
		{
			name: "critical path marks every room that still gates the plan",
			lens: LensCriticalPath,
			rings: map[string]Token{
				"task-b": TokenHoney,
				"task-c": TokenHoney,
				"task-d": TokenDanger,
				"task-e": TokenTextSecondary,
			},
			labels: map[string]string{
				"task-b": "9/30",
				"task-d": "blocked",
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			view := NewHexMapView()
			view.SetBounds(Rect{X: 0, Y: 0, Width: 1200, Height: 800})
			view.Apply(lensTestSnapshot())
			view.SetLensData(lensTestData())
			view.SetLens(test.lens)
			if view.Lens() != test.lens {
				t.Fatalf("lens = %q, want %q", view.Lens(), test.lens)
			}
			commands := view.Render(0)
			assertCommandsUseTokens(t, commands)
			assertCommandGeometry(t, commands, Rect{X: 0, Y: 0, Width: 1200, Height: 800})

			rings := lensRingsByWork(commands)
			if len(rings) != len(test.rings) {
				t.Fatalf("lens rings = %v, want %v", rings, test.rings)
			}
			for workID, want := range test.rings {
				if rings[workID] != want {
					t.Errorf("ring of %q = %q, want %q", workID, rings[workID], want)
				}
			}
			labels := lensLabelsByWork(commands)
			if len(labels) != len(test.labels) {
				t.Fatalf("lens labels = %v, want %v", labels, test.labels)
			}
			for workID, want := range test.labels {
				if labels[workID] != want {
					t.Errorf("label of %q = %q, want %q", workID, labels[workID], want)
				}
			}
			// Every badge sits on the room it measures and stays readable.
			for _, command := range commandsWithTag(commands, "hex.lens.label") {
				coord, ok := coordOfWork(view, command.WorkID)
				if !ok {
					t.Fatalf("badge %q names a room the map does not hold", command.WorkID)
				}
				center := view.Layout().Center(coord)
				if !almostEqual(command.Rect.Center().X, center.X, 1e-9) || !almostEqual(command.Rect.Center().Y, center.Y, 1e-9) {
					t.Errorf("badge of %q sits at %v, want the room center %v", command.WorkID, command.Rect.Center(), center)
				}
				if command.FontSize < lensBadgeFontMin || command.FontSize > lensBadgeFontMax {
					t.Errorf("badge font size = %v, want it inside [%v, %v]", command.FontSize, lensBadgeFontMin, lensBadgeFontMax)
				}
			}
		})
	}
}

// TestHexMapLensMarksUnknownMeasures proves a lens never invents a measure: a
// task with no risk on record and a room without a WorkBee stay unmarked.
func TestHexMapLensMarksUnknownMeasures(t *testing.T) {
	view := NewHexMapView()
	view.SetBounds(Rect{X: 0, Y: 0, Width: 1200, Height: 800})
	view.Apply(testHexSnapshot())
	view.SetLens(LensRisk)
	if rings := lensRingsByWork(view.Render(0)); len(rings) != 0 {
		t.Fatalf("risk lens without samples marked %v, want no ring", rings)
	}
	view.SetLens(LensTokenCost)
	if rings := lensRingsByWork(view.Render(0)); len(rings) != 0 {
		t.Fatalf("token cost lens marked %v, want no ring for a WorkBee that spent nothing", rings)
	}
	view.SetLens(Lens("nonsense"))
	if view.Lens() != LensStatus {
		t.Fatalf("an unknown lens must fall back to the status lens, got %q", view.Lens())
	}
	if rings := lensRingsByWork(view.Render(0)); len(rings) != 0 {
		t.Fatalf("the status lens marked %v, want no ring", rings)
	}
}

// TestHexMapLensDataAreCopied proves the map keeps its own copy of the
// samples, so a caller may reuse the map it handed over.
func TestHexMapLensDataAreCopied(t *testing.T) {
	data := lensTestData()
	view := NewHexMapView()
	view.SetLensData(data)
	delete(data.Risk, "task-b")
	data.Risk["task-z"] = protocol.RiskHigh
	got := view.LensData()
	if got.Risk["task-b"] != protocol.RiskHigh {
		t.Fatalf("risk of task-b = %q, want it kept", got.Risk["task-b"])
	}
	if _, ok := got.Risk["task-z"]; ok {
		t.Fatalf("a risk added after the call leaked into the map")
	}
	got.Risk["task-b"] = protocol.RiskLow
	if view.LensData().Risk["task-b"] != protocol.RiskHigh {
		t.Fatalf("editing the returned data changed the map")
	}
	view.SetLensData(LensData{})
	if len(view.LensData().Risk) != 0 {
		t.Fatalf("clearing the data must leave none behind")
	}
}

// TestHexMapLensValuesArePlainASCII keeps the badge words and the header words
// of the four lenses free of decorative glyphs.
func TestHexMapLensValuesArePlainASCII(t *testing.T) {
	for _, lens := range LensValues() {
		assertASCII(t, "lens "+string(lens), string(lens))
		assertASCII(t, "lens label "+string(lens), lens.Label())
	}
	if got := len(LensValues()); got != 4 {
		t.Fatalf("lens count = %d, want the four lenses", got)
	}
	LensValues()[0] = Lens("mutated")
	if LensValues()[0] != LensStatus {
		t.Fatalf("LensValues must return a copy")
	}
}

// TestHexMapKeyArrowKeysWalkTheFocus proves the arrow keys move the keyboard
// focus room by room: the first key focuses the first room in paint order, each
// further key steps along its axis, and an axis with no room keeps the focus.
func TestHexMapKeyArrowKeysWalkTheFocus(t *testing.T) {
	tests := []struct {
		name       string
		keys       []string
		wantCoord  protocol.AxialCoord
		wantWorkID string
		wantMoved  bool
	}{
		{
			name:       "the first arrow key focuses the first room",
			keys:       []string{HexKeyLeft},
			wantCoord:  protocol.AxialCoord{Q: 1, R: -1},
			wantWorkID: "task-d",
			wantMoved:  true,
		},
		{
			name:       "down steps to the room below on the same column",
			keys:       []string{HexKeyLeft, HexKeyDown},
			wantCoord:  protocol.AxialCoord{Q: 1, R: 0},
			wantWorkID: "task-b",
			wantMoved:  true,
		},
		{
			name:       "left walks the row of the focused room",
			keys:       []string{HexKeyLeft, HexKeyDown, HexKeyLeft},
			wantCoord:  protocol.AxialCoord{Q: 0, R: 0},
			wantWorkID: "task-a",
			wantMoved:  true,
		},
		{
			name:       "down walks on from the origin to the room beneath it",
			keys:       []string{HexKeyLeft, HexKeyDown, HexKeyLeft, HexKeyDown},
			wantCoord:  protocol.AxialCoord{Q: 0, R: 1},
			wantWorkID: "task-c",
			wantMoved:  true,
		},
		{
			name:       "up walks back to the room above",
			keys:       []string{HexKeyLeft, HexKeyDown, HexKeyUp},
			wantCoord:  protocol.AxialCoord{Q: 1, R: -1},
			wantWorkID: "task-d",
			wantMoved:  true,
		},
		{
			name:       "an axis with no room keeps the focus",
			keys:       []string{HexKeyLeft, HexKeyDown, HexKeyLeft, HexKeyLeft},
			wantCoord:  protocol.AxialCoord{Q: 0, R: 0},
			wantWorkID: "task-a",
			wantMoved:  false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			view := newTestHexMap(t)
			var out Outcome
			for _, key := range test.keys {
				out = view.Key(key)
				if !out.Handled {
					t.Fatalf("key %q was not handled", key)
				}
			}
			if out.Changed != test.wantMoved {
				t.Fatalf("last key changed = %v, want %v", out.Changed, test.wantMoved)
			}
			coord, focused := view.Focus()
			if !focused {
				t.Fatalf("the arrow keys left no focus")
			}
			if coord != test.wantCoord {
				t.Fatalf("focus = %+v, want %+v", coord, test.wantCoord)
			}
			if out.WorkID != test.wantWorkID {
				t.Fatalf("outcome work id = %q, want %q", out.WorkID, test.wantWorkID)
			}
			commands := view.Render(0)
			assertCommandsUseTokens(t, commands)
			assertCommandGeometry(t, commands, Rect{X: 0, Y: 0, Width: 1200, Height: 800})
			if rings := commandsWithTag(commands, "hex.focus"); len(rings) != 1 || rings[0].Stroke != TokenHoney {
				t.Fatalf("focus ring = %+v, want one honey outline", rings)
			}
		})
	}
}

// TestHexMapKeyFocusStepsOverEmptyRooms proves a key walks past the empty cells
// of a sparse plan instead of stopping at the first gap.
func TestHexMapKeyFocusStepsOverEmptyRooms(t *testing.T) {
	snapshot := protocol.PlanHexMapSnapshot{
		ProjectID: "proj-1",
		PlanID:    "plan-1",
		PlanTitle: "Sparse plan",
		UpdatedAt: testNow,
		Tiles: []protocol.HexTile{
			{Coord: protocol.AxialCoord{Q: 0, R: 0}, WorkID: "task-a", ShortTitle: "Hex map", State: protocol.HexTileDone},
			{Coord: protocol.AxialCoord{Q: 2, R: 0}, WorkID: "task-b", ShortTitle: "Kanban board", State: protocol.HexTileOpen},
		},
	}
	view := NewHexMapView()
	view.SetBounds(Rect{X: 0, Y: 0, Width: 1200, Height: 800})
	view.Apply(snapshot)
	view.Key(HexKeyRight)
	if coord, _ := view.Focus(); coord != (protocol.AxialCoord{Q: 0, R: 0}) {
		t.Fatalf("the first room focused = %+v, want the origin", coord)
	}
	out := view.Key(HexKeyRight)
	if !out.Changed || out.WorkID != "task-b" {
		t.Fatalf("right key outcome = %+v, want the room two cells away", out)
	}
	if coord, _ := view.Focus(); coord != (protocol.AxialCoord{Q: 2, R: 0}) {
		t.Fatalf("focus = %+v, want the room at q=2", coord)
	}
}

// TestHexMapKeyEnterOpensTheFocusedCard proves Enter opens the info card of the
// room the arrow keys moved to, and that the first Enter of an unfocused map
// opens the card of the first room in paint order.
func TestHexMapKeyEnterOpensTheFocusedCard(t *testing.T) {
	view := newTestHexMap(t)
	out := view.Key(KeyEnter)
	if !out.Handled || !out.Changed || out.Action != ActionSelectWork || out.WorkID != "task-d" {
		t.Fatalf("first Enter outcome = %+v, want the first room selected", out)
	}
	card, open := view.Card()
	if !open || card.Title != "Blocked path" || card.State != protocol.HexTileBlocked {
		t.Fatalf("card = %+v (open=%v), want the blocked room", card, open)
	}

	view.ClearSelection()
	view.Key(HexKeyLeft)
	view.Key(HexKeyDown)
	out = view.Key(KeyEnter)
	if !out.Handled || !out.Changed || out.Action != ActionSelectWork {
		t.Fatalf("Enter outcome = %+v, want the focused room selected", out)
	}
	if out.WorkID != "task-b" || out.RunID != "run-worker" {
		t.Fatalf("Enter selected %q/%q, want task-b/run-worker", out.WorkID, out.RunID)
	}
	card, open = view.Card()
	if !open || card.Title != "WorkBee Amber" || card.Role != protocol.RunRoleWorker {
		t.Fatalf("card = %+v (open=%v), want the WorkBee of the focused room", card, open)
	}
	if selection := view.Selection(); selection.Kind != SelectionTile || selection.Coord != (protocol.AxialCoord{Q: 1, R: 0}) {
		t.Fatalf("selection = %+v, want the focused tile", selection)
	}
}

// TestHexMapKeyEscapeDropsTheFocus proves Escape takes the focus ring away with
// the info card, so a keyboard user can leave the map again.
func TestHexMapKeyEscapeDropsTheFocus(t *testing.T) {
	view := newTestHexMap(t)
	view.Key(HexKeyLeft)
	if _, focused := view.Focus(); !focused {
		t.Fatalf("the arrow key must focus a room")
	}
	out := view.Key(KeyEscape)
	if !out.Handled || !out.Changed || out.Action != ActionClearSelection {
		t.Fatalf("Escape outcome = %+v, want the focus cleared", out)
	}
	if _, focused := view.Focus(); focused {
		t.Fatalf("Escape must drop the focus ring")
	}
	if rings := commandsWithTag(view.Render(0), "hex.focus"); len(rings) != 0 {
		t.Fatalf("focus ring = %+v, want none", rings)
	}
	if again := view.Key(KeyEscape); !again.Handled || again.Changed {
		t.Fatalf("a second Escape outcome = %+v, want handled with no change", again)
	}
}

// TestHexMapFocusDropsWithItsRoom proves a focus whose room leaves the plan is
// dropped instead of pointing at an empty cell.
func TestHexMapFocusDropsWithItsRoom(t *testing.T) {
	view := newTestHexMap(t)
	view.Key(HexKeyLeft)
	if coord, _ := view.Focus(); coord != (protocol.AxialCoord{Q: 1, R: -1}) {
		t.Fatalf("focus = %+v, want the first room", coord)
	}
	snapshot := testHexSnapshot()
	snapshot.Tiles = snapshot.Tiles[:1]
	view.Apply(snapshot)
	if _, focused := view.Focus(); focused {
		t.Fatalf("a focus whose room left the plan must be dropped")
	}
	if rings := commandsWithTag(view.Render(0), "hex.focus"); len(rings) != 0 {
		t.Fatalf("focus ring = %+v, want none", rings)
	}
}

// TestHexMapKeyIgnoresTypedText proves the map answers only the keys it owns.
func TestHexMapKeyIgnoresTypedText(t *testing.T) {
	view := newTestHexMap(t)
	for _, key := range []string{"a", "1", KeyBackspace, ""} {
		if out := view.Key(key); out.Handled {
			t.Fatalf("key %q outcome = %+v, want it left to the host", key, out)
		}
	}
}
