package studio

import (
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The map has activity snapshots, not message receipts. A single rotating
// exchange illustrates cooperation without inventing a delivery event.
type flightPoint struct{ x, y float32 }
type hiveFlights struct {
	lead    flightPoint
	active  bool
	workers []flightPoint
}

func (f *hiveFlights) add(x, y float32, lead bool, role string, status protocol.WorkBeeStatus) {
	if status != protocol.WorkBeeStatusRunning && status != protocol.WorkBeeStatusReviewing {
		return
	}
	if lead || strings.EqualFold(role, protocol.RunRoleLead) {
		f.lead = flightPoint{x, y}
		f.active = true
	} else {
		f.workers = append(f.workers, flightPoint{x, y})
	}
}

func (f *hiveFlights) route(ms int64) (from, to flightPoint, t float32, reply bool) {
	const leg = 1800
	worker := f.workers[ms/(leg*2)%int64(len(f.workers))]
	from, to = f.lead, worker
	reply = ms/leg%2 != 0
	if reply {
		from, to = to, from
	}
	return from, to, float32(ms%leg) / 1400, reply
}

// Bend each leg to its own left. The tangent turns the nose as it flies.
func paperArc(a, b flightPoint, t float32) (flightPoint, flightPoint) {
	dx, dy := b.x-a.x, b.y-a.y
	bend := .6 * t * (1 - t)
	u, v := dx+dy*.6*(1-2*t), dy-dx*.6*(1-2*t)
	length := max(.001, float32(math.Hypot(float64(u), float64(v))))
	return flightPoint{a.x + dx*t + dy*bend, a.y + dy*t - dx*bend}, flightPoint{u / length, v / length}
}

func (f *hiveFlights) paint(p *ui.Painter, ms int64, radius float32, outbound, inbound, paper, shadow s.Color) bool {
	if !f.active || len(f.workers) == 0 || ms <= 0 || radius < 18 || p.ReduceMotion() {
		return false
	}
	a, b, t, reply := f.route(ms)
	if t >= 1 {
		return true
	}
	ink := outbound
	if reply {
		ink = inbound
	}
	alpha := min(1, t*6, (1-t)*6)
	size := min(14, max(7, radius*.18))
	for i := 1; i <= 6; i++ {
		u := t - float32(i)*.047
		if u < 0 {
			break
		}
		q, _ := paperArc(a, b, u)
		d := size * (.26 - .023*float32(i))
		p.Fill(ui.Rect{X: q.x - d/2, Y: q.y - d/2, W: d, H: d}, ink.Alpha(alpha*(1-float32(i)/7)), d/2)
	}
	c, v := paperArc(a, b, t)
	point := func(x, y float32) (float32, float32) {
		return c.x + size*(x*v.x-y*v.y), c.y + size*(x*v.y+y*v.x)
	}
	var plane ui.Path
	plane.MoveTo(point(1, 0))
	plane.LineTo(point(-.9, -.72))
	plane.LineTo(point(-.51, 0))
	plane.LineTo(point(-.9, .72))
	plane.Close()
	p.StrokePath(&plane, 3, shadow.Alpha(.85*alpha))
	p.FillPath(&plane, paper.Alpha(alpha))
	var wing ui.Path
	wing.MoveTo(point(1, 0))
	wing.LineTo(point(-.51, 0))
	wing.LineTo(point(-.9, .72))
	wing.Close()
	p.FillPath(&wing, ink.Alpha(alpha))
	return true
}
