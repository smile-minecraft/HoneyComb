package studio

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Each of the three visible cube faces owns two adjacent edges. The outside
// and the aperture share the same tangent points, even on a small map.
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

func paintRoomShell(p *ui.Painter, pal *Palette, cx, cy, r float32, tint, status s.Color, urgent bool, pulse float32) float32 {
	inner := r * .74
	outer := hexVertices(cx, cy, r)
	shell := roundedRoom(outer)
	if urgent {
		// Subtle breathing halo on blocked or awaiting-review rooms so abnormal
		// nodes stand out immediately against calmer running cells.
		outerHalo := roundedRoom(hexVertices(cx, cy, r*1.012))
		p.StrokePath(&outerHalo, r*.058, status.Alpha(0.08+0.14*pulse))
		innerHalo := roundedRoom(hexVertices(cx, cy, r*.994))
		p.StrokePath(&innerHalo, r*.042, status.Alpha(0.18+0.22*pulse))
	}
	p.FillPath(&shell, pal.Surface.Mix(tint, .36))
	p.ClipPath(&shell, func() {
		// The joins are at the two shoulders and the bottom point. Leave the
		// other three corners continuous so the bevel reads as three bent rails.
		for i, light := range [3]float32{.78, .26, .42} {
			a, b, c := outer[(2*i+5)%6], outer[2*i], outer[2*i+1]
			face := quadPath(a, b, c, hexPt{cx, cy})
			p.FillPath(&face, pal.Surface.Mix(tint, light))
		}
	})
	lip := roundedRoom(hexVertices(cx, cy, r*.983))
	lipWidth := r * .028
	if urgent {
		lipWidth = r * .036
	}
	p.StrokePath(&lip, lipWidth, status)
	return inner
}

// One continuous slot follows the upper bevel, clear of both nameplates.
func roomTrack(cx, cy, r float32) ui.Path {
	v := hexVertices(cx, cy, r*.87)
	a, b, c := v[5], v[0], v[1]
	from, to := lerpHexPt(b, a, .88), lerpHexPt(b, c, .88)
	u, w := lerpHexPt(b, a, .105), lerpHexPt(b, c, .105)
	var track ui.Path
	track.MoveTo(from.x, from.y).LineTo(u.x, u.y).QuadTo(b.x, b.y, w.x, w.y).LineTo(to.x, to.y).Cap(ui.RoundCap).Join(ui.RoundJoin)
	return track
}

func paintRoomGauge(p *ui.Painter, pal *Palette, cx, cy, r, ratio float32, tint, signal s.Color) {
	width := r * .072
	track := roomTrack(cx, cy, r)
	p.StrokePath(&track, width*1.28, pal.Rail.Mix(tint, .17).Alpha(.45))
	p.StrokePath(&track, width, pal.Surface.Mix(tint, .4))
	if ratio > 0 {
		track.Trim(0, ratio)
		p.StrokePath(&track, width, signal)
	}
}

// roomDecor is the lens finish of one room. Every lens paints the same 3D
// room; the decor carries what a projection changes: the colour the cavity and
// the furnishings mix from, the shell and rim colour, the alert halo, the
// optional top gauge and the two lower bevel labels.
type roomDecor struct {
	tint     s.Color
	shell    s.Color
	rim      s.Color
	urgent   bool
	gauge    float32
	signal   s.Color
	hasGauge bool
	left     string
	right    string
	tabular  bool
}

// roomStateTint is the colour a room's tile state gives its furnishings.
func roomStateTint(pal *Palette, tile protocol.HexTile) s.Color {
	tint := tokenColor(pal, stage.TileStyleFor(tile.State).Stroke, 1)
	if tile.State == protocol.HexTileOpen {
		tint = pal.Muted
	}
	return tint
}

// paintStandbyRoom paints a vacant room: the same three-face shell, cavity and
// workstation a staffed room has, finished with the lens decor. The task title
// stays in the card, so the room carries only the lens labels.
func (m *Model) paintStandbyRoom(p *ui.Painter, pal *Palette, tile protocol.HexTile, cx, cy, r float32, decor roomDecor, pulse float32) {
	inner := paintRoomShell(p, pal, cx, cy, r, decor.shell, decor.rim, decor.urgent, pulse)
	v := hexVertices(cx, cy, inner)
	center := hexPt{cx, cy}
	cavity := roundedRoom(v)
	p.FillPath(&cavity, pal.Canvas.Mix(decor.tint, .13))
	p.ClipPath(&cavity, func() {
		wall := quadPath(v[0], v[1], v[2], center)
		floor := quadPath(center, v[2], v[3], v[4])
		p.FillPath(&wall, pal.Canvas.Mix(decor.tint, .23))
		p.FillPath(&floor, pal.Surface.Mix(decor.tint, .36))
	})
	p.Transform(ui.Matrix{A: r / 100, D: r / 100, X: cx, Y: cy}, func() {
		paintWorkstation(p, pal, tile.State, decor.tint)
	})
	if decor.hasGauge {
		paintRoomGauge(p, pal, cx, cy, r, decor.gauge, decor.shell, decor.signal)
	}
	m.bevelLabel(p, pal, decor.left, cx, cy, r, -1, false)
	m.bevelLabel(p, pal, decor.right, cx, cy, r, 1, decor.tabular)
}

// Work in local cube coordinates so the furnishings share a vanishing
// point and stay proportional when the map fits a dense plan.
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
	// A recessed window on the left wall and its light across the desk.
	shade := pal.Canvas.Mix(tint, .26)
	light := pal.Surface.Mix(tint, .66)
	pane := light.Mix(pal.Review, .32)
	plane(shade, hexPt{-53, -35}, hexPt{-15, -57}, hexPt{-15, -19}, hexPt{-53, 3})
	plane(pane, hexPt{-50, -33}, hexPt{-18, -51.5}, hexPt{-18, -21}, hexPt{-50, -2.5})
	p.Line(-34, -43, -34, -11, 2.5, shade)
	var mullion ui.Path
	mullion.MoveTo(-51, -17).LineTo(-17, -36.6)
	p.StrokePath(&mullion, 2.5, shade)
	plane(light, hexPt{-55, 3}, hexPt{-14, -21}, hexPt{-10, -18}, hexPt{-51, 6})
	// The desktop and two differently lit front edges.
	plane(pal.Surface.Mix(tint, .48), hexPt{-53, 14}, hexPt{0, -17}, hexPt{53, 14}, hexPt{0, 45})
	plane(shade, hexPt{-53, 14}, hexPt{0, 45}, hexPt{0, 53}, hexPt{-53, 22})
	plane(pal.Surface.Mix(tint, .34), hexPt{0, 45}, hexPt{53, 14}, hexPt{53, 22}, hexPt{0, 53})
	plane(pane.Alpha(.25), hexPt{-48, 11}, hexPt{-18, -6}, hexPt{27, 20}, hexPt{-3, 37})
	if state == protocol.HexTileOpen {
		// Closed laptop, hinge and a ceramic planter with three leaves.
		plane(shade, hexPt{-36, 15}, hexPt{-9, -1}, hexPt{22, 17}, hexPt{-5, 33})
		plane(light, hexPt{-36, 11}, hexPt{-9, -5}, hexPt{22, 13}, hexPt{-5, 29})
		disc(-7, 12, 3.5, shade)
		plane(pal.Surface, hexPt{13, -8}, hexPt{35, -8}, hexPt{32, 9}, hexPt{16, 9})
		p.Fill(ui.Rect{X: 11, Y: -10, W: 26, H: 6}, pal.TextSecondary, 2)
		var leaves ui.Path
		leaves.MoveTo(24, -10).QuadTo(6, -9, 5, -26).QuadTo(21, -26, 24, -10)
		leaves.MoveTo(24, -10).QuadTo(25, -27, 43, -30).QuadTo(41, -12, 24, -10)
		p.FillPath(&leaves, pal.Success)
		leaves.Reset().MoveTo(24, -10).QuadTo(12, -28, 23, -40).QuadTo(34, -29, 24, -10)
		p.FillPath(&leaves, pal.Success.Mix(pal.Text, .24))
		return
	}
	// The inbox holds completed work. Loose review sheets keep their lens,
	// and a task without a live worker still has a terminal or warning.
	if state == protocol.HexTileDone {
		plane(shade, hexPt{-33, -9}, hexPt{0, 10}, hexPt{0, 35}, hexPt{-33, 16})
		plane(light, hexPt{0, 10}, hexPt{33, -9}, hexPt{33, 16}, hexPt{0, 35})
		plane(tint.Mix(pal.Surface, .24), hexPt{-33, -9}, hexPt{0, -28}, hexPt{33, -9}, hexPt{0, 10})
		plane(pal.Surface, hexPt{9, 12}, hexPt{24, 3}, hexPt{24, 8}, hexPt{9, 17})
		disc(-19, 6, 15, pal.Canvas)
		p.Image(iconSVG("check"), ui.Rect{X: -32, Y: -7, W: 26, H: 26}, ui.Contain)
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
	icon := "search"
	if state == protocol.HexTileBlocked {
		icon = "warning"
	} else if state == protocol.HexTileInProgress {
		icon = "terminal"
	}
	disc(16, -8, 23, pal.Canvas)
	p.Image(iconSVG(icon), ui.Rect{X: -3, Y: -27, W: 38, H: 38}, ui.Contain)
}
