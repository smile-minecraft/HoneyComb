package mobileui

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
)

// iconStroke is the line width of the tab icons, matching the 1.5 px line
// icons of the design system on a 24 px grid.
const iconStroke = 1.5

// tabIcon returns the line icon of a bottom tab. The icons are drawn as
// vector lines in the bar's colour: the companion carries no emoji and no
// bitmap glyphs.
func tabIcon(tab app.Tab) func(p *ui.Painter, r ui.Rect, color s.Color) {
	switch tab {
	case app.TabBots:
		return botIcon
	case app.TabHive:
		return hiveIcon
	case app.TabAgent:
		return agentIcon
	case app.TabUsage:
		return usageIcon
	}
	return nil
}

// grid maps a point of the 24 unit icon grid into r.
func grid(r ui.Rect, x, y float32) (float32, float32) {
	return r.X + x*r.W/24, r.Y + y*r.H/24
}

// polyline strokes the points of the icon grid as one line, with the round
// caps and joins a path has by default.
func polyline(p *ui.Painter, r ui.Rect, color s.Color, closed bool, points ...[2]float32) {
	if len(points) < 2 {
		return
	}
	path := new(ui.Path)
	x, y := grid(r, points[0][0], points[0][1])
	path.MoveTo(x, y)
	for _, pt := range points[1:] {
		x, y = grid(r, pt[0], pt[1])
		path.LineTo(x, y)
	}
	if closed {
		path.Close()
	}
	p.StrokePath(path, iconStroke, color)
}

// botIcon is a rounded robot head with two eyes and an antenna.
func botIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	polyline(p, r, color, true, [2]float32{5, 8}, [2]float32{19, 8}, [2]float32{19, 19}, [2]float32{5, 19})
	polyline(p, r, color, false, [2]float32{12, 8}, [2]float32{12, 4})
	polyline(p, r, color, false, [2]float32{9, 13}, [2]float32{9, 14})
	polyline(p, r, color, false, [2]float32{15, 13}, [2]float32{15, 14})
}

// hiveIcon is an upright hexagon.
func hiveIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	pts := make([][2]float32, 6)
	for i := range pts {
		angle := (-90 + float64(60*i)) * math.Pi / 180
		pts[i] = [2]float32{12 + 8.5*float32(math.Cos(angle)), 12 + 8.5*float32(math.Sin(angle))}
	}
	polyline(p, r, color, true, pts...)
}

// agentIcon is a speech bubble with two lines of transcript.
func agentIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	polyline(p, r, color, true, [2]float32{4, 5}, [2]float32{20, 5}, [2]float32{20, 17}, [2]float32{12, 17}, [2]float32{8, 20}, [2]float32{8, 17}, [2]float32{4, 17})
	polyline(p, r, color, false, [2]float32{8, 10}, [2]float32{16, 10})
	polyline(p, r, color, false, [2]float32{8, 13.5}, [2]float32{13, 13.5})
}

// searchIcon is a magnifier: a ring and its handle.
func searchIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	ring := new(ui.Path)
	x, y := grid(r, 10.5, 10.5)
	ring.Circle(x, y, 6*r.W/24)
	p.StrokePath(ring, iconStroke, color)
	polyline(p, r, color, false, [2]float32{15, 15}, [2]float32{20, 20})
}

// settingsIcon is a gear: the hub, the rim and the eight teeth around it.
func settingsIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	cx, cy := grid(r, 12, 12)
	hub := new(ui.Path)
	hub.Circle(cx, cy, 3*r.W/24)
	p.StrokePath(hub, iconStroke, color)
	rim := new(ui.Path)
	rim.Circle(cx, cy, 7*r.W/24)
	p.StrokePath(rim, iconStroke, color)
	for i := 0; i < 8; i++ {
		angle := float64(i) * math.Pi / 4
		inner := [2]float32{12 + 7*float32(math.Cos(angle)), 12 + 7*float32(math.Sin(angle))}
		outer := [2]float32{12 + 9.5*float32(math.Cos(angle)), 12 + 9.5*float32(math.Sin(angle))}
		polyline(p, r, color, false, inner, outer)
	}
}

// panelRightIcon is a window with its deck column at the right edge.
func panelRightIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	polyline(p, r, color, true, [2]float32{4, 5}, [2]float32{20, 5}, [2]float32{20, 19}, [2]float32{4, 19})
	polyline(p, r, color, false, [2]float32{14.5, 5}, [2]float32{14.5, 19})
}

// usageIcon is three meter bars of rising height.
func usageIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	polyline(p, r, color, false, [2]float32{6, 19}, [2]float32{6, 13})
	polyline(p, r, color, false, [2]float32{12, 19}, [2]float32{12, 8})
	polyline(p, r, color, false, [2]float32{18, 19}, [2]float32{18, 4})
}

// reloadStroke is the line width of the reload glyph, thinner than the tab
// icons so it reads at the 11 px measure of a reset pill.
const reloadStroke = 1.3

// reloadIcon is the reset countdown glyph of a quota bar: a 270 degree arc with
// an arrowhead at its tip. It is a vector path like every other glyph of the
// companion, never a text symbol.
func reloadIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	radius := min(r.W, r.H) * 0.34
	if radius <= 0 {
		return
	}
	const steps = 20
	arc := new(ui.Path)
	for i := 0; i <= steps; i++ {
		angle := 270 * float64(i) / steps * math.Pi / 180
		x := cx + radius*float32(math.Cos(angle))
		y := cy + radius*float32(math.Sin(angle))
		if i == 0 {
			arc.MoveTo(x, y)
		} else {
			arc.LineTo(x, y)
		}
	}
	p.StrokePath(arc, reloadStroke, color)
	// The arrowhead closes the sweep at the top of the ring, pointing into the
	// quarter the arc leaves open.
	tipX, tipY := cx, cy-radius
	barb := radius * 0.55
	head := new(ui.Path)
	head.MoveTo(tipX-barb, tipY-barb)
	head.LineTo(tipX, tipY)
	head.LineTo(tipX-barb, tipY+barb)
	p.StrokePath(head, reloadStroke, color)
}
