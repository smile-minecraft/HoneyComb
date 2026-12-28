package mobileui

import (
	"embed"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

//go:generate go run ../../../desktop/cmd/roomassets assets/rooms
//go:embed assets/rooms/*.svg
var rooms embed.FS
var roomImages sync.Map

// mobileMascotHexRadiusRatio is the desktop export ratio of the character art:
// its room walls fill 96% of the half width of the cavity, so the illustration
// meets the sculpted bevel rim pixel for pixel.
const mobileMascotHexRadiusRatio = 96.0 / 100.0

// hexPt is one point of the isometric room geometry, in points.
type hexPt struct{ x, y float32 }

// hexVertices returns the six vertices of an upright pointy-top hexagon,
// starting at the top vertex and stepping clockwise.
func hexVertices(cx, cy, r float32) [6]hexPt {
	var pts [6]hexPt
	for i := 0; i < 6; i++ {
		angle := -math.Pi/2 + float64(i)*math.Pi/3
		pts[i] = hexPt{
			x: cx + r*float32(math.Cos(angle)),
			y: cy + r*float32(math.Sin(angle)),
		}
	}
	return pts
}

// lerpHexPt interpolates between two room points.
func lerpHexPt(a, b hexPt, t float32) hexPt {
	return hexPt{
		x: a.x + (b.x-a.x)*t,
		y: a.y + (b.y-a.y)*t,
	}
}

// quadPath builds the closed quadrilateral a-b-c-d.
func quadPath(a, b, c, d hexPt) ui.Path {
	var path ui.Path
	path.MoveTo(a.x, a.y)
	path.LineTo(b.x, b.y)
	path.LineTo(c.x, c.y)
	path.LineTo(d.x, d.y)
	path.Close()
	return path
}

// roundedRoom rounds every corner of a hexagon with the same tangent points the
// desktop room uses, so the outer silhouette and the cavity share them even on
// a small map.
func roundedRoom(v [6]hexPt) ui.Path {
	var path ui.Path
	for i, b := range v {
		a := lerpHexPt(b, v[(i+5)%6], .076)
		c := lerpHexPt(b, v[(i+1)%6], .076)
		if i == 0 {
			path.MoveTo(a.x, a.y)
		} else {
			path.LineTo(a.x, a.y)
		}
		path.QuadTo(b.x, b.y, c.x, c.y)
	}
	path.Close()
	return path
}

// hiveAmbientDepth is how many rings of empty neighbour rooms the ambient
// honeycomb paints around the plan, matching the desktop stage.
const hiveAmbientDepth = 2

// ambientTile is one empty neighbour cell of the ambient honeycomb ring.
type ambientTile struct {
	coord protocol.AxialCoord
	depth int
}

// ambientNeighbors returns the six axial neighbours of coord in the fixed order
// the desktop stage walks them.
func ambientNeighbors(coord protocol.AxialCoord) [6]protocol.AxialCoord {
	directions := [6][2]int{{1, 0}, {1, -1}, {0, -1}, {-1, 0}, {-1, 1}, {0, 1}}
	var neighbors [6]protocol.AxialCoord
	for i, d := range directions {
		neighbors[i] = protocol.AxialCoord{Q: coord.Q + d[0], R: coord.R + d[1]}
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

// ambientRingTiles walks the axial neighbours of the occupied tiles breadth
// first and returns every empty cell up to depth, so the backdrop honeycomb
// shares the projection of the rooms it surrounds.
func ambientRingTiles(tiles []app.HexTileView, depth int) []ambientTile {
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
			for _, neighbor := range ambientNeighbors(coord) {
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
	ambient := make([]ambientTile, 0, len(distances))
	for coord, level := range distances {
		if level == 0 {
			continue
		}
		ambient = append(ambient, ambientTile{coord: coord, depth: level})
	}
	sort.Slice(ambient, func(i, j int) bool {
		if ambient[i].depth != ambient[j].depth {
			return ambient[i].depth < ambient[j].depth
		}
		return lessCoord(ambient[i].coord, ambient[j].coord)
	})
	return ambient
}

// ambientCenter projects one axial coordinate through the same transform the
// rooms use, so the backdrop honeycomb meets the plan edge for edge.
func ambientCenter(layout app.HiveLayout, coord protocol.AxialCoord, scale float32, origin ui.Point) (float32, float32) {
	tileWidth := math.Sqrt(3) * layout.Size
	tileHeight := 2 * layout.Size
	rawX := tileWidth * (float64(coord.Q) + float64(coord.R)/2)
	rawY := tileHeight * 0.75 * float64(coord.R)
	return origin.X + float32(rawX-layout.Offset.X)*scale, origin.Y + float32(rawY-layout.Offset.Y)*scale
}

// paintAmbientRing paints the fading honeycomb of empty neighbour rooms around
// the plan. Every cell shares the projection, the scale and the radius of the
// rooms it surrounds, so the backdrop reads as the surface the plan stands on
// instead of a pattern of its own.
func paintAmbientRing(p *ui.Painter, pal *Palette, layout app.HiveLayout, scale float32, origin ui.Point) {
	radius := float32(layout.Size)*scale - 2
	surface := pal.Color(app.TokenBgSurface)
	hairline := pal.Color(app.TokenBorderHairline)
	for _, ambient := range ambientRingTiles(layout.Tiles, hiveAmbientDepth) {
		cx, cy := ambientCenter(layout, ambient.coord, scale, origin)
		cell := roundedRoom(hexVertices(cx, cy, radius))
		if ambient.depth == 1 {
			p.FillPath(&cell, surface.Alpha(0.18))
			p.StrokePath(&cell, 1, hairline.Alpha(0.65))
			continue
		}
		p.FillPath(&cell, surface.Alpha(0.08))
		p.StrokePath(&cell, 1, hairline.Alpha(0.30))
	}
}

// paintRoomShell paints the sculpted 3D hexagonal housing of one room and
// returns the radius of its hollow cavity. The three visible faces are lit
// differently so the cell reads as a bent cube, and a selected room carries a
// warm honey ring outside the lip.
func paintRoomShell(p *ui.Painter, pal *Palette, cx, cy, r float32, tint, status s.Color, urgent, selected bool, pulse float32) float32 {
	inner := r * .74
	outer := hexVertices(cx, cy, r)
	shell := roundedRoom(outer)
	surface := pal.Color(app.TokenBgSurface)
	if urgent {
		// Subtle breathing halo on blocked or awaiting-review rooms so abnormal
		// nodes stand out immediately against calmer running cells.
		outerHalo := roundedRoom(hexVertices(cx, cy, r*1.012))
		p.StrokePath(&outerHalo, r*.058, status.Alpha(0.08+0.14*pulse))
		innerHalo := roundedRoom(hexVertices(cx, cy, r*.994))
		p.StrokePath(&innerHalo, r*.042, status.Alpha(0.18+0.22*pulse))
	}
	p.FillPath(&shell, surface.Mix(tint, .36))
	p.ClipPath(&shell, func() {
		// The joins are at the two shoulders and the bottom point. Leave the
		// other three corners continuous so the bevel reads as three bent rails.
		for i, light := range [3]float32{.78, .26, .42} {
			a, b, c := outer[(2*i+5)%6], outer[2*i], outer[2*i+1]
			face := quadPath(a, b, c, hexPt{cx, cy})
			p.FillPath(&face, surface.Mix(tint, light))
		}
	})
	lip := roundedRoom(hexVertices(cx, cy, r*.983))
	lipWidth := r * .028
	if urgent {
		lipWidth = r * .036
	}
	p.StrokePath(&lip, lipWidth, status)
	if selected {
		ring := roundedRoom(hexVertices(cx, cy, r*1.03))
		p.StrokePath(&ring, r*.05, pal.Color(app.TokenAccentHoney).Alpha(.92))
	}
	return inner
}

// paintRoomInterior paints the two lit walls and the floor of the hollow
// isometric room, so the cavity reads as a room instead of a flat sticker.
func paintRoomInterior(p *ui.Painter, pal *Palette, cx, cy, inner float32, tint s.Color) {
	v := hexVertices(cx, cy, inner)
	center := hexPt{cx, cy}
	cavity := roundedRoom(v)
	canvas := pal.Color(app.TokenBgCanvas)
	surface := pal.Color(app.TokenBgSurface)
	p.FillPath(&cavity, canvas.Mix(tint, .13))
	p.ClipPath(&cavity, func() {
		wall := quadPath(v[0], v[1], v[2], center)
		floor := quadPath(center, v[2], v[3], v[4])
		p.FillPath(&wall, canvas.Mix(tint, .23))
		p.FillPath(&floor, surface.Mix(tint, .36))
	})
}

// roomTrack is the one continuous slot that follows the upper bevel of a room,
// clear of both nameplates.
func roomTrack(cx, cy, r float32) ui.Path {
	v := hexVertices(cx, cy, r*.87)
	a, b, c := v[5], v[0], v[1]
	from, to := lerpHexPt(b, a, .88), lerpHexPt(b, c, .88)
	u, w := lerpHexPt(b, a, .105), lerpHexPt(b, c, .105)
	var track ui.Path
	track.MoveTo(from.x, from.y).LineTo(u.x, u.y).QuadTo(b.x, b.y, w.x, w.y).LineTo(to.x, to.y).Cap(ui.RoundCap).Join(ui.RoundJoin)
	return track
}

// paintRoomGauge paints the context or step budget of a running room along the
// upper bevel.
func paintRoomGauge(p *ui.Painter, pal *Palette, cx, cy, r, ratio float32, tint, signal s.Color) {
	width := r * .072
	track := roomTrack(cx, cy, r)
	p.StrokePath(&track, width*1.28, pal.Color(app.TokenBgRail).Mix(tint, .17).Alpha(.45))
	p.StrokePath(&track, width, pal.Color(app.TokenBgSurface).Mix(tint, .4))
	if ratio > 0 {
		track.Trim(0, ratio)
		p.StrokePath(&track, width, signal)
	}
}

// bevelProjection maps a label box onto a lower cube face: the baseline follows
// the face and vertical strokes stay parallel to the room posts.
func bevelProjection(cx, cy, r, side float32) ui.Matrix {
	const cos = .8660254
	return ui.Matrix{A: cos, B: -side * .5, D: 1, X: cx + side*cos*r*.5, Y: cy + r*.62}
}

// bevelLabel draws one crisp label directly on a lower cube face. Labels that
// would cross a seam are omitted.
func bevelLabel(p *ui.Painter, pal *Palette, label string, cx, cy, r, side float32, tabular bool) {
	if label == "" || r < 40 {
		return
	}
	extra := []s.Attr{s.FontWeight(s.Bold), s.SingleLine(true)}
	if tabular {
		extra = append(extra, s.FontFeatures("tnum"))
	}
	size := min(float32(14), max(float32(8), r*.155))
	layout := p.ShapeText(label, s.Of(append([]s.Attr{s.FontSize(size)}, extra...)...), 0)
	if layout.Width > r*.82 || layout.Height > r*.26 {
		return
	}
	x, y := -layout.Width/2, -layout.Height/2
	p.Transform(bevelProjection(cx, cy, r, side), func() {
		p.Text(layout, x, y, pal.Color(app.TokenTextPrimary))
	})
}

// roomIcon names one of the four small vector glyphs painted on a room badge.
type roomIcon int

const (
	roomIconCheck roomIcon = iota
	roomIconSearch
	roomIconWarning
	roomIconTerminal
)

// paintRoomIcon draws one badge glyph as vector strokes on a 24 unit grid
// mapped into rect. The companion carries no emoji and no bitmap glyphs.
func paintRoomIcon(p *ui.Painter, icon roomIcon, rect ui.Rect, color s.Color) {
	const stroke = 2.4
	at := func(x, y float32) (float32, float32) {
		return rect.X + x*rect.W/24, rect.Y + y*rect.H/24
	}
	line := func(points ...[2]float32) {
		if len(points) < 2 {
			return
		}
		var path ui.Path
		x, y := at(points[0][0], points[0][1])
		path.MoveTo(x, y)
		for _, pt := range points[1:] {
			x, y = at(pt[0], pt[1])
			path.LineTo(x, y)
		}
		p.StrokePath(&path, stroke, color)
	}
	switch icon {
	case roomIconCheck:
		if svg := loadIconSVG("check"); svg != nil {
			p.Image(svg, rect, ui.Contain)
			return
		}
		line([2]float32{5, 12.5}, [2]float32{10, 17.5}, [2]float32{19, 7})
	case roomIconSearch:
		if svg := loadIconSVG("search"); svg != nil {
			p.Image(svg, rect, ui.Contain)
			return
		}
		var lens ui.Path
		lx, ly := at(10.5, 10.5)
		lens.Circle(lx, ly, 6.2*rect.W/24)
		p.StrokePath(&lens, stroke, color)
		line([2]float32{15.2, 15.2}, [2]float32{20, 20})
	case roomIconWarning:
		if svg := loadIconSVG("warning"); svg != nil {
			p.Image(svg, rect, ui.Contain)
			return
		}
		line([2]float32{12, 3.5}, [2]float32{21, 20}, [2]float32{3, 20}, [2]float32{12, 3.5})
		line([2]float32{12, 9}, [2]float32{12, 14.5})
		line([2]float32{12, 17.4}, [2]float32{12, 17.5})
	case roomIconTerminal:
		line([2]float32{3.5, 5}, [2]float32{20.5, 5}, [2]float32{20.5, 19}, [2]float32{3.5, 19}, [2]float32{3.5, 5})
		line([2]float32{7, 9.5}, [2]float32{10.5, 12}, [2]float32{7, 14.5})
		line([2]float32{12.5, 14.5}, [2]float32{17, 14.5})
	}
}

// hiveLens is one projection lens of the 3D hex map, matching the four lenses
// of the desktop Studio.
type hiveLens int

// The four lenses of the hex map, in the order the switcher shows them.
const (
	hiveLensStatus hiveLens = iota
	hiveLensRisk
	hiveLensTokenCost
	hiveLensCriticalPath
)

// hiveLensValues returns the lenses in the order the switcher shows them.
func hiveLensValues() []hiveLens {
	return []hiveLens{hiveLensStatus, hiveLensRisk, hiveLensTokenCost, hiveLensCriticalPath}
}

// label is the full name of a lens, as the desktop segmented control prints it.
func (l hiveLens) label() string {
	switch l {
	case hiveLensRisk:
		return "Risk"
	case hiveLensTokenCost:
		return "Token Cost"
	case hiveLensCriticalPath:
		return "Critical Path"
	default:
		return "Status"
	}
}

// shortLabel is the phone form of a lens name, so all four lenses fit under
// the plan title of a narrow stage.
func (l hiveLens) shortLabel() string {
	switch l {
	case hiveLensRisk:
		return "Risk"
	case hiveLensTokenCost:
		return "Cost"
	case hiveLensCriticalPath:
		return "Path"
	default:
		return "Status"
	}
}

// roomDecor is the finished paint state of one room for the active lens: the
// shell and rim colours, whether it needs attention, the gauge along the upper
// bevel and the two bevel nameplates.
type roomDecor struct {
	tint         s.Color
	shell        s.Color
	rim          s.Color
	urgent       bool
	gauge        float32
	signal       s.Color
	hasGauge     bool
	left         string
	right        string
	leftTabular  bool
	rightTabular bool
}

// roomStateTint is the calm state colour of a room.
func roomStateTint(pal *Palette, tile app.HexTileView) s.Color {
	if tile.State == protocol.HexTileOpen {
		return pal.Color(app.TokenTextMuted)
	}
	return pal.Color(tile.Border)
}

// statusRoomDecor finishes a room for the status lens: the calm state-coloured
// standby room, or the sculpted room of a running bee with its capacity gauge.
func statusRoomDecor(pal *Palette, tile app.HexTileView, bee app.BeeCard, index int) roomDecor {
	tint := roomStateTint(pal, tile)
	if bee.RunID == "" {
		room := pal.Color(app.TokenBgSurface).Mix(tint, .46)
		rim := room
		urgent := false
		if tile.State == protocol.HexTileBlocked {
			rim = roomWarningColor(pal)
			urgent = true
		}
		return roomDecor{
			tint: tint, shell: room, rim: rim, urgent: urgent,
			left: fmt.Sprintf("%02d", index), leftTabular: true,
			right: roomStateLabel(tile.State),
		}
	}
	kind := mascotKind(bee)
	tint = mascotTint(pal, kind)
	ratio, budget, hasBudget := beeBudgetRatio(bee)
	signal := beeBudgetColor(pal, bee, ratio, tint)
	lead := bee.IsLead || strings.EqualFold(bee.Role, protocol.RunRoleLead)
	blocked, review := roomUrgent(tile, bee, ratio)
	urgent := blocked || review
	surface := pal.Color(app.TokenBgSurface)
	status := pal.Color(tile.Border)
	if lead && !blocked {
		status = pal.Color(app.TokenAccentHoney)
	}
	shellTint := tint
	switch {
	case blocked:
		status = roomWarningColor(pal)
	case review:
		status = pal.Color(app.TokenStatusReview)
	default:
		// Mute healthy running frames by ~28% so blocked or awaiting-review
		// rooms visually jump out on first scan.
		shellTint = tint.Mix(surface, 0.28)
		status = status.Mix(surface, 0.34)
	}
	decor := roomDecor{
		tint: shellTint, shell: shellTint, rim: status, urgent: urgent,
		gauge: ratio, signal: signal, hasGauge: hasBudget,
		left: mascotDisplayName(kind), rightTabular: true,
	}
	if hasBudget {
		decor.right = budget
	} else {
		decor.right = fmt.Sprintf("%02d", index)
	}
	return decor
}

// riskRoomDecor finishes a room for the risk lens: the shell warms towards the
// level, the rim carries the level colour and the lower right bevel states the
// level in one word, so the riskiest rooms read first.
func riskRoomDecor(pal *Palette, tile app.HexTileView, bee app.BeeCard) roomDecor {
	tint := roomStateTint(pal, tile)
	muted := pal.Color(app.TokenTextMuted)
	left := tile.ShortTitle
	if bee.RunID != "" {
		left = mascotDisplayName(mascotKind(bee))
	}
	decor := roomDecor{
		tint: muted, shell: pal.Color(app.TokenBgSurface).Mix(muted, .44), rim: muted,
		left: left, right: "--", rightTabular: true,
	}
	switch {
	case tile.State == protocol.HexTileBlocked || bee.Status == protocol.WorkBeeStatusBlocked || bee.ContextPercent >= 80:
		high := roomWarningColor(pal)
		decor.tint = high
		decor.shell = tint.Mix(high, .64)
		decor.rim = high
		decor.urgent = true
		decor.hasGauge = true
		decor.gauge = 1
		decor.signal = high
		decor.right = "HIGH"
	case tile.State == protocol.HexTileInProgress || tile.State == protocol.HexTileReview:
		medium := pal.Color(app.TokenAccentHoney).Mix(muted, .24)
		decor.tint = medium
		decor.shell = tint.Mix(medium, .48)
		decor.rim = medium
		decor.hasGauge = true
		decor.gauge = .60
		decor.signal = medium
		decor.right = "MED"
	default:
		low := pal.Color(app.TokenStatusSuccess).Mix(muted, .34)
		decor.tint = low
		decor.shell = tint.Mix(low, .44)
		decor.rim = low
		decor.hasGauge = true
		decor.gauge = .25
		decor.signal = low
		decor.right = "LOW"
	}
	return decor
}

// tokenRoomDecor finishes a room for the token cost lens: a room burning its
// context window glows with its heat and carries the gauge on its upper bevel,
// and a room without telemetry recedes into a calm grey room.
func tokenRoomDecor(pal *Palette, tile app.HexTileView, bee app.BeeCard) roomDecor {
	tint := roomStateTint(pal, tile)
	muted := pal.Color(app.TokenTextMuted)
	surface := pal.Color(app.TokenBgSurface)
	left := tile.ShortTitle
	if bee.RunID != "" {
		left = mascotDisplayName(mascotKind(bee))
	}
	decor := roomDecor{
		tint: muted.Mix(surface, .22), shell: surface.Mix(muted, .42), rim: muted.Mix(surface, .34),
		left: left, right: "--", rightTabular: true,
	}
	if bee.RunID == "" {
		return decor
	}
	ratio, budget, ok := beeBudgetRatio(bee)
	if !ok {
		return decor
	}
	decor.shell, decor.rim, decor.urgent = tokenHeatPaint(pal, ratio, .80, .55, tint)
	decor.tint = decor.rim
	decor.hasGauge = true
	decor.gauge = ratio
	decor.signal = decor.rim
	decor.right = budget
	return decor
}

// tokenHeatPaint maps a burn ratio to the shell, rim and alert state of a token
// cost room: coral red over the hot mark, warm gold over the warm mark, cool
// blue below.
func tokenHeatPaint(pal *Palette, heat, hotAt, warmAt float32, tint s.Color) (shell, rim s.Color, urgent bool) {
	muted := pal.Color(app.TokenTextMuted)
	switch {
	case heat >= hotAt:
		hot := roomWarningColor(pal)
		return tint.Mix(hot, .56), hot, true
	case heat >= warmAt:
		warm := pal.Color(app.TokenAccentHoney).Mix(muted, .18)
		return tint.Mix(warm, .42), warm, false
	default:
		cool := pal.Color(app.TokenStatusReview).Mix(muted, .22)
		return tint.Mix(cool, .34), cool, false
	}
}

// criticalRoomDecor finishes a room for the critical path lens: a blocked room
// shouts in coral red with a full gauge, and every other room recedes into a
// calm grey room so the chain stands out.
func criticalRoomDecor(pal *Palette, tile app.HexTileView, bee app.BeeCard) roomDecor {
	tint := roomStateTint(pal, tile)
	muted := pal.Color(app.TokenTextMuted)
	surface := pal.Color(app.TokenBgSurface)
	left := tile.ShortTitle
	if bee.RunID != "" {
		left = mascotDisplayName(mascotKind(bee))
	}
	decor := roomDecor{
		tint: muted.Mix(surface, .22), shell: surface.Mix(muted, .40), rim: muted.Mix(surface, .30),
		left: left, right: "--", rightTabular: true,
	}
	if tile.State != protocol.HexTileBlocked {
		return decor
	}
	blocked := roomWarningColor(pal)
	decor.tint = blocked
	decor.shell = tint.Mix(blocked, .58)
	decor.rim = blocked
	decor.urgent = true
	decor.hasGauge = true
	decor.gauge = 1
	decor.signal = blocked
	decor.right = "BLOCKED"
	return decor
}

// roomDecorFor finishes one room for the active lens.
func roomDecorFor(pal *Palette, tile app.HexTileView, bee app.BeeCard, index int, lens hiveLens) roomDecor {
	switch lens {
	case hiveLensRisk:
		return riskRoomDecor(pal, tile, bee)
	case hiveLensTokenCost:
		return tokenRoomDecor(pal, tile, bee)
	case hiveLensCriticalPath:
		return criticalRoomDecor(pal, tile, bee)
	default:
		return statusRoomDecor(pal, tile, bee, index)
	}
}

// paintRoom paints one room of the plan for the active lens: the sculpted
// shell, the lit interior or the character clipped to the cavity, the capacity
// gauge along the upper bevel and both bevel nameplates.
func paintRoom(p *ui.Painter, pal *Palette, tile app.HexTileView, bee app.BeeCard, cx, cy, r float32, selected bool, index int, pulse float32, lens hiveLens) {
	decor := roomDecorFor(pal, tile, bee, index, lens)
	inner := paintRoomShell(p, pal, cx, cy, r, decor.shell, decor.rim, decor.urgent, selected, pulse)
	if bee.RunID != "" {
		size := 2 * inner / mobileMascotHexRadiusRatio
		cavity := roundedRoom(hexVertices(cx, cy, inner))
		if glyph := roomGlyph(bee); glyph != nil {
			p.ClipPath(&cavity, func() {
				p.Image(glyph, ui.Rect{X: cx - size/2, Y: cy - size/2, W: size, H: size}, ui.Contain)
			})
		} else {
			paintRoomInterior(p, pal, cx, cy, inner, decor.tint)
		}
	} else {
		paintRoomInterior(p, pal, cx, cy, inner, decor.tint)
		p.Transform(ui.Matrix{A: r / 100, D: r / 100, X: cx, Y: cy}, func() {
			paintWorkstation(p, pal, tile.State, decor.tint)
		})
	}
	if decor.hasGauge {
		paintRoomGauge(p, pal, cx, cy, r, decor.gauge, decor.tint, decor.signal)
	}
	bevelLabel(p, pal, decor.left, cx, cy, r, -1, decor.leftTabular)
	bevelLabel(p, pal, decor.right, cx, cy, r, 1, decor.rightTabular)
}

// roomStateLabel is the compact state word printed on the lower-right bevel of
// a room without a live bee.
func roomStateLabel(state protocol.HexTileState) string {
	if state == protocol.HexTileInProgress {
		return "active"
	}
	return string(state)
}

// paintWorkstation paints the isometric furniture of one room in local cube
// coordinates, so every furnishing shares the same vanishing point and stays
// proportional when the map fits a dense plan.
func paintWorkstation(p *ui.Painter, pal *Palette, state protocol.HexTileState, tint s.Color) {
	plane := func(color s.Color, a, b, c, d hexPt) {
		path := quadPath(a, b, c, d)
		p.FillPath(&path, color)
	}
	disc := func(x, y, r float32, color s.Color) {
		var path ui.Path
		path.Circle(x, y, r)
		p.FillPath(&path, color)
	}
	canvas := pal.Color(app.TokenBgCanvas)
	surface := pal.Color(app.TokenBgSurface)
	review := pal.Color(app.TokenStatusReview)
	// A recessed window on the left wall and its light across the desk.
	shade := canvas.Mix(tint, .26)
	light := surface.Mix(tint, .66)
	pane := light.Mix(review, .32)
	plane(shade, hexPt{-53, -35}, hexPt{-15, -57}, hexPt{-15, -19}, hexPt{-53, 3})
	plane(pane, hexPt{-50, -33}, hexPt{-18, -51.5}, hexPt{-18, -21}, hexPt{-50, -2.5})
	p.Line(-34, -43, -34, -11, 2.5, shade)
	var mullion ui.Path
	mullion.MoveTo(-51, -17).LineTo(-17, -36.6)
	p.StrokePath(&mullion, 2.5, shade)
	plane(light, hexPt{-55, 3}, hexPt{-14, -21}, hexPt{-10, -18}, hexPt{-51, 6})
	// The desktop and its two differently lit front edges.
	plane(surface.Mix(tint, .48), hexPt{-53, 14}, hexPt{0, -17}, hexPt{53, 14}, hexPt{0, 45})
	plane(shade, hexPt{-53, 14}, hexPt{0, 45}, hexPt{0, 53}, hexPt{-53, 22})
	plane(surface.Mix(tint, .34), hexPt{0, 45}, hexPt{53, 14}, hexPt{53, 22}, hexPt{0, 53})
	plane(pane.Alpha(.25), hexPt{-48, 11}, hexPt{-18, -6}, hexPt{27, 20}, hexPt{-3, 37})
	if state == protocol.HexTileOpen {
		// Closed laptop, hinge and a ceramic planter with three leaves.
		plane(shade, hexPt{-36, 15}, hexPt{-9, -1}, hexPt{22, 17}, hexPt{-5, 33})
		plane(light, hexPt{-36, 11}, hexPt{-9, -5}, hexPt{22, 13}, hexPt{-5, 29})
		disc(-7, 12, 3.5, shade)
		plane(surface, hexPt{13, -8}, hexPt{35, -8}, hexPt{32, 9}, hexPt{16, 9})
		p.Fill(ui.Rect{X: 11, Y: -10, W: 26, H: 6}, pal.Color(app.TokenTextSecondary), 2)
		success := pal.Color(app.TokenStatusSuccess)
		var leaves ui.Path
		leaves.MoveTo(24, -10).QuadTo(6, -9, 5, -26).QuadTo(21, -26, 24, -10)
		leaves.MoveTo(24, -10).QuadTo(25, -27, 43, -30).QuadTo(41, -12, 24, -10)
		p.FillPath(&leaves, success)
		leaves.Reset().MoveTo(24, -10).QuadTo(12, -28, 23, -40).QuadTo(34, -29, 24, -10)
		p.FillPath(&leaves, success.Mix(pal.Color(app.TokenTextPrimary), .24))
		return
	}
	// The inbox holds completed work. Loose review sheets keep their lens, and
	// a task without a live worker still has a terminal or a warning.
	if state == protocol.HexTileDone {
		plane(shade, hexPt{-33, -9}, hexPt{0, 10}, hexPt{0, 35}, hexPt{-33, 16})
		plane(light, hexPt{0, 10}, hexPt{33, -9}, hexPt{33, 16}, hexPt{0, 35})
		plane(tint.Mix(surface, .24), hexPt{-33, -9}, hexPt{0, -28}, hexPt{33, -9}, hexPt{0, 10})
		plane(surface, hexPt{9, 12}, hexPt{24, 3}, hexPt{24, 8}, hexPt{9, 17})
		disc(-19, 6, 15, canvas)
		paintRoomIcon(p, roomIconCheck, ui.Rect{X: -32, Y: -7, W: 26, H: 26}, tint)
		return
	}
	for _, y := range []float32{15, 10, 5} {
		plane(shade, hexPt{-38, y}, hexPt{-6, y - 18}, hexPt{29, y + 2}, hexPt{-3, y + 21})
		plane(light, hexPt{-38, y - 2}, hexPt{-6, y - 20}, hexPt{29, y}, hexPt{-3, y + 19})
	}
	for _, y := range []float32{4, 10, 16} {
		var line ui.Path
		line.MoveTo(-21, y).LineTo(-6, y-9)
		p.StrokePath(&line, 2, shade)
	}
	icon := roomIconSearch
	if state == protocol.HexTileBlocked {
		icon = roomIconWarning
	} else if state == protocol.HexTileInProgress {
		icon = roomIconTerminal
	}
	disc(16, -8, 23, canvas)
	paintRoomIcon(p, icon, ui.Rect{X: -3, Y: -27, W: 38, H: 38}, tint)
}

// beeBudgetRatio returns the capacity gauge progress in [0, 1] and its compact
// label from context usage or step budget, as the desktop Studio does.
func beeBudgetRatio(bee app.BeeCard) (float32, string, bool) {
	if bee.ContextPercent > 0 {
		pct := bee.ContextPercent
		if pct > 100 {
			pct = 100
		}
		return float32(pct / 100.0), fmt.Sprintf("%.0f%%", pct), true
	}
	if bee.MaxSteps > 0 && bee.Steps >= 0 {
		ratio := float64(bee.Steps) / float64(bee.MaxSteps)
		if ratio > 1 {
			ratio = 1
		}
		return float32(ratio), fmt.Sprintf("%d/%d", bee.Steps, bee.MaxSteps), true
	}
	return 0, "", false
}

// roomWarningColor is the warm danger tone of a blocked or over budget room.
func roomWarningColor(pal *Palette) s.Color {
	return pal.Color(app.TokenSignalRed).Mix(pal.Color(app.TokenTextPrimary), .28).Mix(pal.Color(app.TokenBgCanvas), .12)
}

// beeBudgetColor maps the budget ratio and the role of a bee to a semantic
// palette colour.
func beeBudgetColor(pal *Palette, bee app.BeeCard, ratio float32, tint s.Color) s.Color {
	switch {
	case bee.Status == protocol.WorkBeeStatusBlocked || ratio >= 0.80:
		return roomWarningColor(pal)
	case bee.IsLead || strings.EqualFold(bee.Role, protocol.RunRoleLead):
		return pal.Color(app.TokenAccentBot)
	case bee.Status == protocol.WorkBeeStatusReviewing || strings.EqualFold(bee.Role, protocol.RunRoleReviewer):
		return pal.Color(app.TokenStatusReview)
	default:
		return tint.Mix(pal.Color(app.TokenTextPrimary), .24)
	}
}

// roomUrgent reports whether an occupied room needs immediate operator
// attention: blocked, over budget, or awaiting review.
func roomUrgent(tile app.HexTileView, bee app.BeeCard, ratio float32) (blocked, review bool) {
	if tile.State == protocol.HexTileBlocked || bee.Status == protocol.WorkBeeStatusBlocked || ratio >= 0.80 {
		return true, false
	}
	if tile.State == protocol.HexTileReview || bee.Status == protocol.WorkBeeStatusReviewing {
		return false, true
	}
	return false, false
}

// mascotKind resolves the character family of a bee from its model, name and
// role, in the same order the desktop Studio detects it.
func mascotKind(bee app.BeeCard) string {
	for _, candidate := range []string{bee.Model, bee.Name, bee.Role} {
		value := strings.ToLower(strings.TrimSpace(candidate))
		if value == "" {
			continue
		}
		switch {
		case strings.Contains(value, "gemini"), strings.Contains(value, "antigravity"),
			strings.Contains(value, "agy"), strings.Contains(value, "hydrogen"),
			strings.Contains(value, "neon"), strings.Contains(value, "carbon"):
			return "gemini"
		case strings.Contains(value, "claude"), strings.Contains(value, "anthropic"),
			strings.Contains(value, "opus"), strings.Contains(value, "sonnet"),
			strings.Contains(value, "haiku"):
			return "claude"
		case strings.Contains(value, "gpt"), strings.Contains(value, "openai"),
			strings.Contains(value, "codex"), strings.HasPrefix(value, "o1"),
			strings.HasPrefix(value, "o3"), strings.HasPrefix(value, "o4"):
			return "openai"
		case strings.Contains(value, "deepseek"):
			return "deepseek"
		case strings.Contains(value, "qwen"):
			return "qwen"
		case strings.Contains(value, "kimi"), strings.Contains(value, "moonshot"):
			return "kimi"
		case strings.Contains(value, "glm"), strings.Contains(value, "zhipu"):
			return "glm"
		}
	}
	return "default"
}

// mascotDisplayName is the short model label printed on the lower-left bevel.
func mascotDisplayName(kind string) string {
	switch kind {
	case "claude":
		return "Claude"
	case "openai":
		return "GPT"
	case "gemini":
		return "Gemini"
	case "deepseek":
		return "DeepSeek"
	case "qwen":
		return "Qwen"
	case "glm":
		return "GLM"
	case "kimi":
		return "Kimi"
	default:
		return "Agent"
	}
}

// mascotTint ties the character of a room to the active palette, exactly as the
// desktop Studio palette does.
func mascotTint(pal *Palette, kind string) s.Color {
	switch kind {
	case "claude":
		return pal.Color(app.TokenSignalRed).Mix(pal.Color(app.TokenAccentHoney), .48)
	case "openai":
		return pal.Color(app.TokenStatusSuccess)
	case "deepseek", "glm":
		return pal.Color(app.TokenStatusReview)
	case "qwen", "kimi":
		return pal.Color(app.TokenAccentBot)
	case "gemini":
		return pal.Color(app.TokenStatusReview).Mix(pal.Color(app.TokenAccentBot), .45)
	case "default":
		return pal.Color(app.TokenAccentHoney)
	default:
		return pal.Color(app.TokenTextMuted)
	}
}

// roomGlyph returns the cached desktop isometric character room SVG for a bee's
// model family, matching desktop Studio pixel for pixel.
func roomGlyph(bee app.BeeCard) *ui.SVG {
	kind := mascotKind(bee)
	if v, ok := roomImages.Load(kind); ok {
		return v.(*ui.SVG)
	}
	raw, err := rooms.ReadFile("assets/rooms/" + kind + ".svg")
	if err != nil {
		return nil
	}
	svg, err := ui.ParseSVG(raw)
	if err != nil {
		return nil
	}
	roomImages.Store(kind, svg)
	return svg
}
