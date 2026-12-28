package stage

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Hex map geometry and layout metrics.
const (
	hexSqrt3             = 1.7320508075688772
	hexRadiusDefault     = 100.0
	hexRadiusMin         = 22.0
	hexMapPadding        = 24.0
	ambientRingDepth     = 2
	ambientBaseOpacity   = 0.22
	beeHitFactor         = 0.45
	beeBodyFactor        = 0.34
	beeWingFillOpacity   = 0.35
	popupMargin          = 12.0
	popupGap             = 10.0
	infoCardWidth        = 264.0
	infoCardPadding      = 12.0
	infoCardTitleHeight  = 24.0
	infoCardRowHeight    = 20.0
	infoCardActionHeight = 30.0
	infoCardActionGap    = 8.0
	infoCardCorner       = 12.0
)

// Hex map empty-state metrics.
const (
	hexEmptyCardWidth  = 360.0
	hexEmptyCardHeight = 184.0
	hexEmptyBadge      = 22.0
	hexEmptyBadgeCore  = 9.0
	hexEmptyBadgeSpan  = 56.0
)

// Bee animation parameters per visual variant.
const (
	beeWorkerFloatAmplitude   = 3.2
	beeWorkerFloatPeriodMs    = 1600.0
	beeWorkerWingPeriodMs     = 220.0
	beeReviewerFloatAmplitude = 2.4
	beeReviewerFloatPeriodMs  = 2100.0
	beeReviewerWingPeriodMs   = 260.0
)

// HexLayout is the pointy-top axial layout of a plan hex map.
type HexLayout struct {
	Radius float64
	Origin Point
}

// Center returns the canvas position of an axial coordinate.
func (l HexLayout) Center(coord protocol.AxialCoord) Point {
	x := l.Origin.X + l.Radius*hexSqrt3*(float64(coord.Q)+float64(coord.R)/2)
	y := l.Origin.Y + l.Radius*1.5*float64(coord.R)
	return Point{X: x, Y: y}
}

// Vertices returns the six corner points of the hexagon centered at center.
func (l HexLayout) Vertices(center Point) []Point {
	points := make([]Point, 6)
	for i := range points {
		angle := -math.Pi/2 + float64(i)*math.Pi/3
		points[i] = Point{
			X: center.X + l.Radius*math.Cos(angle),
			Y: center.Y + l.Radius*math.Sin(angle),
		}
	}
	return points
}

// Contains reports whether p lies inside the pointy-top hexagon centered at
// center. Every edge is tested against the convex polygon, so no point inside
// a tile is missed by hit testing.
func (l HexLayout) Contains(center, p Point) bool {
	if math.Abs(p.Y-center.Y) > l.Radius {
		return false
	}
	if math.Abs(p.X-center.X) > l.Radius*hexSqrt3/2 {
		return false
	}
	vertices := l.Vertices(center)
	for i := range vertices {
		a := vertices[i]
		b := vertices[(i+1)%len(vertices)]
		if (b.X-a.X)*(p.Y-a.Y)-(b.Y-a.Y)*(p.X-a.X) < 0 {
			return false
		}
	}
	return true
}

// HexMapLayout computes the pointy-top layout that centers the plan tiles
// inside viewport, shrinking the hex radius until the whole plan fits.
func HexMapLayout(tiles []protocol.HexTile, viewport Rect) HexLayout {
	if len(tiles) == 0 {
		return HexLayout{Radius: hexRadiusDefault, Origin: viewport.Center()}
	}
	minUx, maxUx := math.Inf(1), math.Inf(-1)
	minUy, maxUy := math.Inf(1), math.Inf(-1)
	for _, tile := range tiles {
		ux := hexSqrt3 * (float64(tile.Coord.Q) + float64(tile.Coord.R)/2)
		uy := 1.5 * float64(tile.Coord.R)
		minUx = math.Min(minUx, ux)
		maxUx = math.Max(maxUx, ux)
		minUy = math.Min(minUy, uy)
		maxUy = math.Max(maxUy, uy)
	}
	widthUnits := (maxUx - minUx) + hexSqrt3
	heightUnits := (maxUy - minUy) + 2
	available := viewport.Inset(hexMapPadding)
	radius := hexRadiusDefault
	if widthUnits > 0 {
		radius = math.Min(radius, available.Width/widthUnits)
	}
	if heightUnits > 0 {
		radius = math.Min(radius, available.Height/heightUnits)
	}
	if radius < hexRadiusMin {
		radius = hexRadiusMin
	}
	center := viewport.Center()
	origin := Point{
		X: center.X - radius*midpoint(minUx, maxUx),
		Y: center.Y - radius*midpoint(minUy, maxUy),
	}
	return HexLayout{Radius: radius, Origin: origin}
}

// axialNeighbors returns the six axial neighbours of coord in fixed order.
func axialNeighbors(coord protocol.AxialCoord) []protocol.AxialCoord {
	directions := [6][2]int{{1, 0}, {1, -1}, {0, -1}, {-1, 0}, {-1, 1}, {0, 1}}
	neighbors := make([]protocol.AxialCoord, 0, len(directions))
	for _, d := range directions {
		neighbors = append(neighbors, protocol.AxialCoord{Q: coord.Q + d[0], R: coord.R + d[1]})
	}
	return neighbors
}

// lessCoord orders axial coordinates row by row.
func lessCoord(a, b protocol.AxialCoord) bool {
	if a.R != b.R {
		return a.R < b.R
	}
	return a.Q < b.Q
}

// sortCoords sorts axial coordinates row by row.
func sortCoords(coords []protocol.AxialCoord) {
	sort.Slice(coords, func(i, j int) bool { return lessCoord(coords[i], coords[j]) })
}

// AmbientTile is one fading backdrop hexagon of the ambient ring.
type AmbientTile struct {
	Coord   protocol.AxialCoord
	Center  Point
	Depth   int
	Opacity float64
}

// AmbientRing builds the fading backdrop ring around the occupied tiles. Tiles
// at depth 1 are the neighbours of occupied tiles and every further depth
// fades linearly, ending at ambientBaseOpacity/depth on the outer ring.
func AmbientRing(tiles []protocol.HexTile, layout HexLayout, depth int) []AmbientTile {
	if depth < 1 || len(tiles) == 0 {
		return nil
	}
	distances := make(map[protocol.AxialCoord]int, len(tiles))
	frontier := make([]protocol.AxialCoord, 0, len(tiles))
	for _, tile := range tiles {
		if _, seen := distances[tile.Coord]; seen {
			continue
		}
		distances[tile.Coord] = 0
		frontier = append(frontier, tile.Coord)
	}
	sortCoords(frontier)
	for level := 1; level <= depth; level++ {
		next := make([]protocol.AxialCoord, 0, len(frontier)*4)
		for _, coord := range frontier {
			for _, neighbor := range axialNeighbors(coord) {
				if _, seen := distances[neighbor]; seen {
					continue
				}
				distances[neighbor] = level
				next = append(next, neighbor)
			}
		}
		sortCoords(next)
		frontier = next
	}
	ambient := make([]AmbientTile, 0, len(distances))
	for coord, level := range distances {
		if level == 0 {
			continue
		}
		ambient = append(ambient, AmbientTile{
			Coord:   coord,
			Center:  layout.Center(coord),
			Depth:   level,
			Opacity: ambientBaseOpacity * float64(depth-level+1) / float64(depth),
		})
	}
	sort.Slice(ambient, func(i, j int) bool {
		if ambient[i].Depth != ambient[j].Depth {
			return ambient[i].Depth < ambient[j].Depth
		}
		return lessCoord(ambient[i].Coord, ambient[j].Coord)
	})
	return ambient
}

// TileStyle is the token styling of one hex tile state.
type TileStyle struct {
	State       protocol.HexTileState
	Fill        Token
	FillOpacity float64
	Stroke      Token
	StrokeWidth float64
	Text        Token
}

// TileStyleFor maps a tile state onto the semantic status colours of the
// stage design: emerald for sealed work, honey for work in flight, blue for
// review, red for blocked, and a faint neutral tile for open work.
func TileStyleFor(state protocol.HexTileState) TileStyle {
	switch state {
	case protocol.HexTileDone:
		return TileStyle{
			State:       state,
			Fill:        TokenSuccess,
			FillOpacity: 0.34,
			Stroke:      TokenSuccess,
			StrokeWidth: 1.5,
			Text:        TokenTextPrimary,
		}
	case protocol.HexTileInProgress:
		return TileStyle{
			State:       state,
			Fill:        TokenHoney,
			FillOpacity: 0.28,
			Stroke:      TokenHoney,
			StrokeWidth: 1.5,
			Text:        TokenTextPrimary,
		}
	case protocol.HexTileReview:
		return TileStyle{
			State:       state,
			Fill:        TokenSurface,
			FillOpacity: 1,
			Stroke:      TokenReview,
			StrokeWidth: 2,
			Text:        TokenTextPrimary,
		}
	case protocol.HexTileBlocked:
		return TileStyle{
			State:       state,
			Fill:        TokenSurface,
			FillOpacity: 1,
			Stroke:      TokenDanger,
			StrokeWidth: 2,
			Text:        TokenTextPrimary,
		}
	case protocol.HexTileOpen:
		return TileStyle{
			State:       state,
			Fill:        TokenSurface,
			FillOpacity: 0.55,
			Stroke:      TokenHairline,
			StrokeWidth: 1,
			Text:        TokenTextSecondary,
		}
	default:
		return TileStyle{
			State:       state,
			Fill:        TokenSurface,
			FillOpacity: 0.55,
			Stroke:      TokenHairline,
			StrokeWidth: 1,
			Text:        TokenTextSecondary,
		}
	}
}

// BeeAnimation describes the runtime motion parameters of a WorkBee marker.
type BeeAnimation struct {
	Variant           protocol.BeeVisualVariant
	Animated          bool
	Paused            bool
	FloatAmplitude    float64
	FloatPeriodMs     float64
	WingPeriodMs      float64
	FloatPhaseRadians float64
	WingPhaseOffset   float64
	PauseBadge        Token
}

// BeeAnimationFor returns the motion parameters of a WorkBee variant. Working
// and reviewing bees flap their wings and float with a phase offset; a halted
// bee is frozen and carries the pause badge token.
func BeeAnimationFor(bee protocol.WorkBeeInstance) BeeAnimation {
	switch bee.Variant {
	case protocol.BeeVisualWorkerAmber:
		return BeeAnimation{
			Variant:        bee.Variant,
			Animated:       true,
			FloatAmplitude: beeWorkerFloatAmplitude,
			FloatPeriodMs:  beeWorkerFloatPeriodMs,
			WingPeriodMs:   beeWorkerWingPeriodMs,
		}
	case protocol.BeeVisualReviewerBlue:
		return BeeAnimation{
			Variant:           bee.Variant,
			Animated:          true,
			FloatAmplitude:    beeReviewerFloatAmplitude,
			FloatPeriodMs:     beeReviewerFloatPeriodMs,
			WingPeriodMs:      beeReviewerWingPeriodMs,
			FloatPhaseRadians: math.Pi / 2,
			WingPhaseOffset:   0.5,
		}
	default:
		return BeeAnimation{
			Variant:    bee.Variant,
			Animated:   false,
			Paused:     true,
			PauseBadge: TokenBadgePaused,
		}
	}
}

// FloatOffset returns the vertical floating offset of the marker at timeMs. A
// halted bee never moves.
func (a BeeAnimation) FloatOffset(timeMs int64) float64 {
	if !a.Animated || a.FloatPeriodMs <= 0 {
		return 0
	}
	phase := float64(timeMs)/a.FloatPeriodMs*2*math.Pi + a.FloatPhaseRadians
	return a.FloatAmplitude * math.Sin(phase)
}

// WingPhase returns the wing beat phase in [0, 1) at timeMs. A halted bee
// keeps a still wing.
func (a BeeAnimation) WingPhase(timeMs int64) float64 {
	if !a.Animated || a.WingPeriodMs <= 0 {
		return 0
	}
	phase := float64(timeMs)/a.WingPeriodMs + a.WingPhaseOffset
	phase -= math.Floor(phase)
	if phase < 0 {
		phase++
	}
	return phase
}

// BeeStyle is the token styling of one WorkBee visual variant.
type BeeStyle struct {
	Variant protocol.BeeVisualVariant
	Body    Token
	Wing    Token
	Paused  bool
	Badge   Token
}

// BeeStyleFor maps a bee variant onto its tokens. A halted bee is gray and
// carries the pause badge token.
func BeeStyleFor(variant protocol.BeeVisualVariant) BeeStyle {
	switch variant {
	case protocol.BeeVisualWorkerAmber:
		return BeeStyle{Variant: variant, Body: TokenHoney, Wing: TokenHoney}
	case protocol.BeeVisualReviewerBlue:
		return BeeStyle{Variant: variant, Body: TokenReview, Wing: TokenReview}
	default:
		return BeeStyle{Variant: variant, Body: TokenTextMuted, Wing: TokenTextMuted, Paused: true, Badge: TokenBadgePaused}
	}
}

// SelectionKind tells whether the info card belongs to a hex tile or a WorkBee.
type SelectionKind string

const (
	// SelectionNone means nothing is selected.
	SelectionNone SelectionKind = ""
	// SelectionTile means a hex tile is selected.
	SelectionTile SelectionKind = "tile"
	// SelectionBee means a WorkBee marker is selected.
	SelectionBee SelectionKind = "bee"
)

// HexSelection records the selected tile or bee.
type HexSelection struct {
	Kind   SelectionKind
	Coord  protocol.AxialCoord
	WorkID string
	RunID  string
}

// PopupSide names the side of the selected target the info card sits on.
type PopupSide string

const (
	// PopupRight places the card right of the target.
	PopupRight PopupSide = "right"
	// PopupLeft places the card left of the target.
	PopupLeft PopupSide = "left"
	// PopupBelow places the card below the target.
	PopupBelow PopupSide = "below"
	// PopupAbove places the card above the target.
	PopupAbove PopupSide = "above"
)

// PopupAnchor is the resolved placement of the compact info card.
type PopupAnchor struct {
	Rect   Rect
	Side   PopupSide
	Anchor Point
}

// PlacePopup anchors a width-by-height card near target while avoiding the
// canvas edges. Sides are tried right, left, below, above; the first side
// whose card fits inside bounds without shifting wins. When no side fits, the
// preferred right placement is clamped inside the padded bounds.
func PlacePopup(bounds, target Rect, width, height float64) PopupAnchor {
	safe := bounds.Inset(popupMargin)
	if safe.Width <= 0 || safe.Height <= 0 {
		safe = normalizeRect(bounds)
	}
	center := target.Center()
	candidates := []struct {
		side PopupSide
		rect Rect
	}{
		{PopupRight, Rect{X: target.Right() + popupGap, Y: center.Y - height/2, Width: width, Height: height}},
		{PopupLeft, Rect{X: target.X - popupGap - width, Y: center.Y - height/2, Width: width, Height: height}},
		{PopupBelow, Rect{X: center.X - width/2, Y: target.Bottom() + popupGap, Width: width, Height: height}},
		{PopupAbove, Rect{X: center.X - width/2, Y: target.Y - popupGap - height, Width: width, Height: height}},
	}
	for _, candidate := range candidates {
		placed := candidate.rect.clampInto(safe)
		if placed == candidate.rect {
			return PopupAnchor{Rect: placed, Side: candidate.side, Anchor: center}
		}
	}
	return PopupAnchor{Rect: candidates[0].rect.clampInto(safe), Side: PopupRight, Anchor: center}
}

// CardRow is one label and value line of the compact info card.
type CardRow struct {
	Label string
	Value string
}

// InfoCard is the compact detail card shown beside a selected tile or bee.
type InfoCard struct {
	Selection    HexSelection
	Title        string
	Role         string
	CurrentStep  string
	State        protocol.HexTileState
	ElapsedMs    int64
	ElapsedLabel string
	Rows         []CardRow
	Actions      []Button
	Rect         Rect
}

// cardSize returns the natural width and height of an info card.
func cardSize(card InfoCard) (float64, float64) {
	height := 2*infoCardPadding + infoCardTitleHeight + float64(len(card.Rows))*infoCardRowHeight
	if len(card.Actions) > 0 {
		height += infoCardActionGap + infoCardActionHeight
	}
	return infoCardWidth, height
}

// layoutCardActions places the info card actions along its bottom edge.
func layoutCardActions(card *InfoCard) {
	if len(card.Actions) == 0 {
		return
	}
	inner := card.Rect.Inset(infoCardPadding)
	y := card.Rect.Bottom() - infoCardPadding - infoCardActionHeight
	gaps := infoCardActionGap * float64(len(card.Actions)-1)
	width := (inner.Width - gaps) / float64(len(card.Actions))
	for i := range card.Actions {
		card.Actions[i].Rect = Rect{
			X:      inner.X + float64(i)*(width+infoCardActionGap),
			Y:      y,
			Width:  width,
			Height: infoCardActionHeight,
		}
	}
}

// hexTileState caches the resolved geometry, bee, styling, and lens
// projection of one tile.
type hexTileState struct {
	Tile     protocol.HexTile
	Center   Point
	Vertices []Point
	Bee      *protocol.WorkBeeInstance
	Style    TileStyle
	Cell     LensCell
}

// HexMapView renders the WorkBee hexagonal work map of one plan.
type HexMapView struct {
	snapshot  protocol.PlanHexMapSnapshot
	bounds    Rect
	layout    HexLayout
	tiles     []hexTileState
	ambient   []AmbientTile
	selection HexSelection
	card      *InfoCard
	popup     *PopupAnchor
	lens      Lens
	lensData  LensData
}

// NewHexMapView returns an empty hex map view that draws the status lens.
func NewHexMapView() *HexMapView {
	v := &HexMapView{lens: LensStatus}
	v.rebuild()
	return v
}

// Apply replaces the plan snapshot and recomputes the map geometry.
func (v *HexMapView) Apply(snapshot protocol.PlanHexMapSnapshot) {
	v.snapshot = snapshot
	v.rebuild()
}

// Snapshot returns the last applied plan snapshot.
func (v *HexMapView) Snapshot() protocol.PlanHexMapSnapshot { return v.snapshot }

// SetBounds records the viewport and recomputes the map geometry.
func (v *HexMapView) SetBounds(bounds Rect) {
	v.bounds = normalizeRect(bounds)
	v.rebuild()
}

// Layout returns the current hex layout.
func (v *HexMapView) Layout() HexLayout { return v.layout }

// Rooms visits every task in paint order, including unstaffed tasks. Resolve
// the worker exactly as hit testing does, including the active-run fallback.
func (v *HexMapView) Rooms(yield func(Point, protocol.HexTile) bool) {
	for _, geo := range v.tiles {
		tile := geo.Tile
		tile.Bee = geo.Bee
		if !yield(geo.Center, tile) {
			return
		}
	}
}

// Ambient returns the fading backdrop ring in render order.
func (v *HexMapView) Ambient() []AmbientTile {
	return append([]AmbientTile(nil), v.ambient...)
}

// Selection returns the current selection.
func (v *HexMapView) Selection() HexSelection { return v.selection }

// Card returns the active info card while one is open.
func (v *HexMapView) Card() (InfoCard, bool) {
	if v.card == nil {
		return InfoCard{}, false
	}
	return *v.card, true
}

// Popup returns the resolved popup placement while a card is open.
func (v *HexMapView) Popup() (PopupAnchor, bool) {
	if v.popup == nil {
		return PopupAnchor{}, false
	}
	return *v.popup, true
}

// resolveBee returns the bee working a tile: the tile's own marker first, then
// the first active bee whose task matches the tile's work id.
func (v *HexMapView) resolveBee(tile protocol.HexTile) *protocol.WorkBeeInstance {
	if tile.Bee != nil {
		bee := *tile.Bee
		return &bee
	}
	if tile.WorkID == "" {
		return nil
	}
	for _, bee := range v.snapshot.ActiveBees {
		if bee.TaskID == tile.WorkID {
			matched := bee
			return &matched
		}
	}
	return nil
}

// rebuild recomputes the layout, ambient ring, tile geometry, and popup.
func (v *HexMapView) rebuild() {
	v.layout = HexMapLayout(v.snapshot.Tiles, v.bounds)
	v.ambient = AmbientRing(v.snapshot.Tiles, v.layout, ambientRingDepth)
	// A partial ambient cell would draw behind the lens toolbar or adjacent panes.
	r := v.layout.Radius
	v.ambient = slices.DeleteFunc(v.ambient, func(tile AmbientTile) bool {
		x, y := tile.Center.X, tile.Center.Y
		return x-r*hexSqrt3/2 < v.bounds.X || x+r*hexSqrt3/2 > v.bounds.Right() || y-r < v.bounds.Y || y+r > v.bounds.Bottom()
	})
	states := make([]hexTileState, 0, len(v.snapshot.Tiles))
	for _, tile := range v.snapshot.Tiles {
		center := v.layout.Center(tile.Coord)
		states = append(states, hexTileState{
			Tile:     tile,
			Center:   center,
			Vertices: v.layout.Vertices(center),
			Bee:      v.resolveBee(tile),
			Style:    TileStyleFor(tile.State),
			Cell:     projectLensCell(v.lens, tile, v.lensData),
		})
	}
	sort.SliceStable(states, func(i, j int) bool {
		return lessCoord(states[i].Tile.Coord, states[j].Tile.Coord)
	})
	v.tiles = states
	if v.selection.Kind != SelectionNone {
		if geo, ok := v.tileState(v.selection.Coord); ok {
			v.placeCard(geo)
			return
		}
	}
	v.clearCard()
}

// tileState returns the cached geometry of a tile coordinate.
func (v *HexMapView) tileState(coord protocol.AxialCoord) (hexTileState, bool) {
	for _, geo := range v.tiles {
		if geo.Tile.Coord == coord {
			return geo, true
		}
	}
	return hexTileState{}, false
}

// clearCard closes the info card.
func (v *HexMapView) clearCard() {
	v.card = nil
	v.popup = nil
}

// ClearSelection closes the info card and reports whether anything changed.
func (v *HexMapView) ClearSelection() bool {
	if v.selection.Kind == SelectionNone && v.card == nil {
		return false
	}
	v.selection = HexSelection{}
	v.clearCard()
	return true
}

// SelectWork selects the tile of workID, opens its info card, and reports
// whether a matching tile exists.
func (v *HexMapView) SelectWork(workID string) bool {
	workID = strings.TrimSpace(workID)
	if workID == "" {
		return false
	}
	for _, geo := range v.tiles {
		if geo.Tile.WorkID != workID {
			continue
		}
		kind := SelectionTile
		runID := ""
		if geo.Bee != nil {
			kind = SelectionBee
			runID = geo.Bee.RunID
		}
		v.selection = HexSelection{Kind: kind, Coord: geo.Tile.Coord, WorkID: geo.Tile.WorkID, RunID: runID}
		v.placeCard(geo)
		return true
	}
	return false
}

// beeAt returns the tile whose WorkBee marker contains p.
func (v *HexMapView) beeAt(p Point) (hexTileState, bool) {
	for _, geo := range v.tiles {
		if geo.Bee == nil {
			continue
		}
		if geo.Center.Distance(p) <= v.layout.Radius*beeHitFactor {
			return geo, true
		}
	}
	return hexTileState{}, false
}

// tileAt returns the tile whose hexagon contains p.
func (v *HexMapView) tileAt(p Point) (hexTileState, bool) {
	for _, geo := range v.tiles {
		if v.layout.Contains(geo.Center, p) {
			return geo, true
		}
	}
	return hexTileState{}, false
}

// TaskTitleAt uses the same tile hit area as Click without changing selection.
func (v *HexMapView) TaskTitleAt(p Point) string {
	if tile, ok := v.tileAt(p); ok {
		return firstNonEmpty(tile.Tile.ShortTitle, tile.Tile.WorkID)
	}
	return ""
}

// Click resolves one canvas click: the info card actions first, then WorkBee
// markers, then hex tiles, then empty canvas. Clicking empty canvas or the
// escape key collapses the info card.
func (v *HexMapView) Click(p Point) Outcome {
	if v.card != nil {
		if button, ok := buttonAt(v.card.Actions, p); ok {
			return Outcome{
				Handled: true,
				Action:  button.Action,
				Panel:   button.Panel,
				WorkID:  v.selection.WorkID,
				RunID:   v.selection.RunID,
			}
		}
		if v.card.Rect.Contains(p) {
			return Outcome{Handled: true}
		}
	}
	if geo, ok := v.beeAt(p); ok {
		return v.selectTile(geo, SelectionBee)
	}
	if geo, ok := v.tileAt(p); ok {
		return v.selectTile(geo, SelectionTile)
	}
	if v.ClearSelection() {
		return Outcome{Handled: true, Changed: true, Action: ActionClearSelection}
	}
	return Outcome{}
}

// selectTile selects a tile or its bee and opens the info card.
func (v *HexMapView) selectTile(geo hexTileState, kind SelectionKind) Outcome {
	runID := ""
	if geo.Bee != nil {
		runID = geo.Bee.RunID
	}
	v.selection = HexSelection{Kind: kind, Coord: geo.Tile.Coord, WorkID: geo.Tile.WorkID, RunID: runID}
	v.placeCard(geo)
	return Outcome{Handled: true, Changed: true, Action: ActionSelectWork, WorkID: geo.Tile.WorkID, RunID: runID}
}

// Key handles a key press while the hex map is active.
func (v *HexMapView) Key(key string) Outcome {
	if key != KeyEscape {
		return Outcome{}
	}
	if v.ClearSelection() {
		return Outcome{Handled: true, Changed: true, Action: ActionClearSelection}
	}
	return Outcome{Handled: true}
}

// placeCard builds the info card for geo and anchors it inside the canvas.
func (v *HexMapView) placeCard(geo hexTileState) {
	card := v.buildCard(geo)
	target := Rect{
		X:      geo.Center.X - v.layout.Radius,
		Y:      geo.Center.Y - v.layout.Radius,
		Width:  2 * v.layout.Radius,
		Height: 2 * v.layout.Radius,
	}
	width, height := cardSize(card)
	anchor := PlacePopup(v.bounds, target, width, height)
	// The native diagnostics grow downward. Prefer a free side even when
	// the card must slide vertically near the top or bottom of the canvas.
	safe := v.bounds.Inset(popupMargin)
	if safe.Height >= height && safe.Width >= width {
		// When neither side fits, keep the selected center exposed on
		// whichever side gives the room more space.
		if target.Right()+popupGap+width <= safe.Right() || (target.X-popupGap-width < safe.X && geo.Center.X <= safe.Center().X) {
			anchor.Side = PopupRight
			anchor.Rect.X = target.Right() + popupGap
		} else {
			anchor.Side = PopupLeft
			anchor.Rect.X = target.X - popupGap - width
		}
		anchor.Rect = anchor.Rect.clampInto(safe)
	}
	card.Rect = anchor.Rect
	layoutCardActions(&card)
	v.card = &card
	v.popup = &anchor
}

// buildCard fills the compact info card of a selected tile or bee.
func (v *HexMapView) buildCard(geo hexTileState) InfoCard {
	card := InfoCard{
		Selection: HexSelection{
			Kind:   v.selection.Kind,
			Coord:  geo.Tile.Coord,
			WorkID: geo.Tile.WorkID,
			RunID:  v.selection.RunID,
		},
		Title: geo.Tile.ShortTitle,
		State: geo.Tile.State,
	}
	if geo.Bee != nil {
		card.Selection.RunID = geo.Bee.RunID
		card.Title = firstNonEmpty(geo.Bee.Name, geo.Tile.ShortTitle)
		card.Role = geo.Bee.Role
		card.CurrentStep = geo.Bee.CurrentStep
		card.ElapsedMs = geo.Bee.ElapsedMs
	}
	card.ElapsedLabel = FormatDuration(card.ElapsedMs)
	rows := make([]CardRow, 0, 8)
	if card.Role != "" {
		rows = append(rows, CardRow{Label: "Role", Value: card.Role})
	}
	if geo.Bee != nil && strings.TrimSpace(geo.Bee.Model) != "" {
		rows = append(rows, CardRow{Label: "Model", Value: geo.Bee.Model})
	}
	rows = append(rows, CardRow{Label: "Task", Value: geo.Tile.ShortTitle})
	if card.CurrentStep != "" {
		rows = append(rows, CardRow{Label: "Step", Value: card.CurrentStep})
	}
	if geo.Bee != nil && geo.Bee.ContextPercent > 0 {
		rows = append(rows, CardRow{Label: "Context", Value: fmt.Sprintf("%.0f%%", geo.Bee.ContextPercent)})
	}
	if geo.Bee != nil && geo.Bee.MaxSteps > 0 {
		rows = append(rows, CardRow{Label: "Steps", Value: fmt.Sprintf("%d / %d", geo.Bee.Steps, geo.Bee.MaxSteps)})
	}
	rows = append(rows, CardRow{Label: "State", Value: string(geo.Tile.State)})
	rows = append(rows, CardRow{Label: "Elapsed", Value: card.ElapsedLabel})
	card.Rows = rows
	card.Actions = []Button{
		{Label: "Diff", Action: ActionOpenDeck, Panel: DeckPanelDiff, WorkID: geo.Tile.WorkID, Fill: TokenSurface, Text: TokenTextPrimary, Enabled: true},
		{Label: "Terminal", Action: ActionOpenDeck, Panel: DeckPanelTerminal, WorkID: geo.Tile.WorkID, Fill: TokenSurface, Text: TokenTextPrimary, Enabled: true},
	}
	return card
}

// Render emits the declarative draw commands of the hex map at timeMs. A plan
// without tiles renders the centered empty-state card instead of a bare canvas.
func (v *HexMapView) Render(timeMs int64) []DrawCommand {
	if len(v.tiles) == 0 {
		return v.emptyCommands()
	}
	commands := make([]DrawCommand, 0, len(v.ambient)+len(v.tiles)*9+4)
	for _, tile := range v.ambient {
		commands = append(commands, polygonCmd(
			"hex.ambient",
			v.layout.Vertices(tile.Center),
			TokenSurface,
			tile.Opacity,
			TokenHairline,
			1,
			LayerAmbient,
		))
	}
	for _, geo := range v.tiles {
		paint := tilePaintFor(geo, v.lens)
		commands = append(commands, polygonCmd(
			paint.tag,
			geo.Vertices,
			paint.fill,
			paint.fillOpacity,
			paint.stroke,
			paint.strokeWidth,
			LayerSurface,
		))
		// Status rooms show a worker or a vacant desk. The task title
		// remains available in the card and on each data lens.
		if v.lens == LensStatus {
			continue
		}
		r := v.layout.Radius
		line := min(16.0, r*.55)
		offset := line / 2
		if geo.Bee != nil {
			offset = r * .4
		}
		half := min(r*hexSqrt3/2, (r-offset-line/2)*hexSqrt3) - 4
		label := func(tag, text string, y float64, token Token) DrawCommand {
			rect := Rect{X: geo.Center.X - half, Y: geo.Center.Y + y - line/2, Width: 2 * half, Height: line}
			return textCmd(tag, truncateTextWidth(text, rect.Width, FontSizeMeta), rect, token, FontSizeMeta, AlignCenter, LayerContent)
		}
		commands = append(commands, label("hex.title", geo.Tile.ShortTitle, offset, paint.text))
		commands = append(commands, label("hex.lens.label", geo.Cell.Text(), -offset, lensLabelToken(geo.Cell)))
	}
	for _, geo := range v.tiles {
		if geo.Bee == nil {
			continue
		}
		commands = append(commands, v.beeCommands(geo, timeMs)...)
	}
	if v.selection.Kind != SelectionNone {
		if geo, ok := v.tileState(v.selection.Coord); ok {
			commands = append(commands, polygonCmd(
				"hex.selected",
				geo.Vertices,
				TokenNone,
				0,
				TokenHoney,
				2.5,
				LayerOverlay,
			))
		}
	}
	if v.card != nil {
		commands = append(commands, cardCommands(*v.card)...)
	}
	return commands
}

// emptyCommands builds the centered empty-state card shown while the active
// plan has no tiles.
func (v *HexMapView) emptyCommands() []DrawCommand {
	if v.bounds.Width <= 0 || v.bounds.Height <= 0 {
		return nil
	}
	width := math.Min(hexEmptyCardWidth, math.Max(0, v.bounds.Width-2*hexMapPadding))
	height := math.Min(hexEmptyCardHeight, math.Max(0, v.bounds.Height-2*hexMapPadding))
	if width < 96 || height < 72 {
		return nil
	}
	rect := Rect{
		X:      v.bounds.X + (v.bounds.Width-width)/2,
		Y:      v.bounds.Y + (v.bounds.Height-height)/2,
		Width:  width,
		Height: height,
	}
	commands := []DrawCommand{
		roundRectCmd("hex.empty", rect, infoCardCorner, TokenSurface, 1, TokenHairline, 1, LayerSurface),
	}
	rows := []kanbanEmptyRow{
		{"hex.empty.title", "No plan tiles yet", TokenTextPrimary, FontSizeTitle, 22},
		{"hex.empty.body", "Each task of a plan becomes a tile on this map.", TokenTextSecondary, FontSizeBody, 18},
		{"hex.empty.hint", "Start a session and ask for a plan.", TokenTextMuted, FontSizeMeta, 16},
	}
	badge := hexEmptyBadgeSpan
	included := rows
	for len(included) > 0 {
		if badge+kanbanEmptyRowsHeight(included) <= height {
			break
		}
		if len(included) > 1 {
			included = included[:len(included)-1]
			continue
		}
		if badge > 0 {
			badge = 0
			continue
		}
		included = nil
	}
	y := rect.Y + (height-(badge+kanbanEmptyRowsHeight(included)))/2
	if badge > 0 {
		center := Point{X: rect.Center().X, Y: y + hexEmptyBadge}
		layout := HexLayout{Radius: hexEmptyBadge}
		commands = append(commands,
			polygonCmd("hex.empty.badge", layout.Vertices(center), TokenHoney, 0.14, TokenHoney, 1.5, LayerContent),
			polygonCmd("hex.empty.badge.core", HexLayout{Radius: hexEmptyBadgeCore}.Vertices(center), TokenHoney, 0.28, TokenNone, 0, LayerContent),
		)
		y += badge
	}
	for _, row := range included {
		commands = append(commands, textCmd(
			row.tag,
			truncateTextWidth(row.text, rect.Width-2*kanbanPadding, row.size),
			Rect{X: rect.X + kanbanPadding, Y: y, Width: rect.Width - 2*kanbanPadding, Height: row.height},
			row.token,
			row.size,
			AlignCenter,
			LayerContent,
		))
		y += row.height
	}
	return finalizeStageCommands(commands)
}

// beeCommands builds the draw commands of one WorkBee marker at timeMs.
func (v *HexMapView) beeCommands(geo hexTileState, timeMs int64) []DrawCommand {
	if geo.Bee == nil {
		return nil
	}
	animation := BeeAnimationFor(*geo.Bee)
	style := BeeStyleFor(geo.Bee.Variant)
	offset := animation.FloatOffset(timeMs)
	center := Point{X: geo.Center.X, Y: geo.Center.Y + offset}
	radius := v.layout.Radius * beeBodyFactor
	commands := []DrawCommand{
		circleCmd("bee.body", center, radius, style.Body, 1, TokenHairline, 1, LayerContent+1),
		circleCmd(
			"bee.wing",
			Point{X: center.X - radius*0.7, Y: center.Y - radius*0.8},
			radius*0.42,
			style.Wing,
			beeWingFillOpacity,
			style.Wing,
			1,
			LayerContent+1,
		),
	}
	if style.Paused {
		badgeCenter := Point{X: center.X + radius*0.9, Y: center.Y - radius*0.9}
		commands = append(commands, circleCmd("bee.pause", badgeCenter, radius*0.36, style.Badge, 1, TokenHairline, 1, LayerContent+2))
	}
	return commands
}

// cardCommands builds the draw commands of the compact info card.
func cardCommands(card InfoCard) []DrawCommand {
	inner := card.Rect.Inset(infoCardPadding)
	commands := []DrawCommand{
		roundRectCmd("hex.card", card.Rect, infoCardCorner, TokenElevated, 1, TokenBorder, 1, LayerOverlay),
		textCmd(
			"hex.card.title",
			truncateText(card.Title, 28),
			Rect{X: inner.X, Y: inner.Y, Width: inner.Width, Height: infoCardTitleHeight},
			TokenTextPrimary,
			FontSizeTitle,
			AlignLeft,
			LayerOverlay,
		),
	}
	y := inner.Y + infoCardTitleHeight
	for _, row := range card.Rows {
		rowRect := Rect{X: inner.X, Y: y, Width: inner.Width, Height: infoCardRowHeight}
		commands = append(commands,
			textCmd("hex.card.row.label", row.Label, rowRect, TokenTextMuted, FontSizeMeta, AlignLeft, LayerOverlay),
			textCmd("hex.card.row.value", truncateText(row.Value, 28), rowRect, TokenTextSecondary, FontSizeButton, AlignRight, LayerOverlay),
		)
		y += infoCardRowHeight
	}
	for _, action := range card.Actions {
		fill := TokenSurface
		textToken := TokenTextPrimary
		if !action.Enabled {
			fill = TokenTrackBg
			textToken = TokenTextMuted
		}
		commands = append(commands,
			roundRectCmd("hex.card.action", action.Rect, 8, fill, 1, TokenHairline, 1, LayerOverlay),
			textCmd("hex.card.action.label", action.Label, action.Rect, textToken, FontSizeButton, AlignCenter, LayerOverlay),
		)
	}
	return commands
}
