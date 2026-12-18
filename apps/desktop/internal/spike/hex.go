// Package spike holds the technical spike for the HoneyComb Studio
// desktop shell. Every probe here is pure Go: no cgo, no SQLite driver and no
// third-party module, so the package builds for darwin, linux and windows with
// CGO_ENABLED=0.
//
// The probes cover the five technical spike risks: the 50-cell hexagonal task map
// geometry and hit testing, the VS Code theme hot switch, the four-column
// layout metrics with the 1000-line diff model, the Traditional Chinese IME
// composition state, and the zero-cgo cross build.
package spike

import (
	"fmt"
	"math"
)

// sqrt3 is the ratio used by every pointy-top hex conversion.
const sqrt3 = 1.7320508075688772

// Axial identifies a cell on a hexagonal grid in axial coordinates. The third
// cube coordinate is derived, so Q+R+S is always zero.
type Axial struct {
	Q int
	R int
}

// S returns the derived cube coordinate.
func (a Axial) S() int { return -a.Q - a.R }

// Neighbors lists the six adjacent cells in a stable order: east, north-east,
// north-west, west, south-west, south-east.
func (a Axial) Neighbors() [6]Axial {
	return [6]Axial{
		{Q: a.Q + 1, R: a.R},
		{Q: a.Q + 1, R: a.R - 1},
		{Q: a.Q, R: a.R - 1},
		{Q: a.Q - 1, R: a.R},
		{Q: a.Q - 1, R: a.R + 1},
		{Q: a.Q, R: a.R + 1},
	}
}

// Distance returns the number of steps between two cells.
func (a Axial) Distance(b Axial) int {
	dq := a.Q - b.Q
	dr := a.R - b.R
	ds := a.S() - b.S()
	return (absInt(dq) + absInt(dr) + absInt(ds)) / 2
}

// HexLayout maps axial coordinates to DIPs on a pointy-top grid. Radius is the
// circumradius of a cell, the distance from the cell center to a corner.
type HexLayout struct {
	Origin Point
	Radius float64
}

// Valid reports whether the layout can be used for geometry math.
func (l HexLayout) Valid() bool {
	return l.Radius > 0 && !math.IsNaN(l.Radius) && !math.IsInf(l.Radius, 0)
}

// Center returns the pixel center of a cell.
func (l HexLayout) Center(a Axial) Point {
	x := l.Radius * sqrt3 * (float64(a.Q) + float64(a.R)/2)
	y := l.Radius * 1.5 * float64(a.R)
	return Point{X: l.Origin.X + x, Y: l.Origin.Y + y}
}

// Corners returns the six corners of a cell, starting at the top corner and
// continuing clockwise: top, upper right, lower right, bottom, lower left,
// upper left.
func (l HexLayout) Corners(a Axial) [6]Point {
	c := l.Center(a)
	var corners [6]Point
	for i := range corners {
		angle := -math.Pi/2 + (math.Pi/3)*float64(i)
		corners[i] = Point{
			X: c.X + l.Radius*math.Cos(angle),
			Y: c.Y + l.Radius*math.Sin(angle),
		}
	}
	return corners
}

// Contains reports whether the pixel point falls inside the cell. A pointy-top
// hexagon is the intersection of three slabs: the vertical one at sqrt(3)/2 of
// the circumradius and the two diagonal ones at (sqrt(3)/2) of the circumradius
// along the (1, sqrt(3)) normals, which combine into |dx| + sqrt(3)|dy|.
func (l HexLayout) Contains(a Axial, p Point) bool {
	if !l.Valid() {
		return false
	}

	center := l.Center(a)
	dx := math.Abs(p.X - center.X)
	dy := math.Abs(p.Y - center.Y)

	const epsilon = 1e-9
	if dx > l.Radius*sqrt3/2+epsilon || dy > l.Radius+epsilon {
		return false
	}
	return dx+sqrt3*dy <= sqrt3*l.Radius+epsilon
}

// fractional converts a pixel point to fractional axial coordinates.
func (l HexLayout) fractional(p Point) (float64, float64) {
	if l.Radius <= 0 {
		return 0, 0
	}
	x := (p.X - l.Origin.X) / l.Radius
	y := (p.Y - l.Origin.Y) / l.Radius
	return sqrt3/3*x - y/3, 2.0 / 3.0 * y
}

// At returns the cell that owns the pixel point.
func (l HexLayout) At(p Point) Axial {
	fq, fr := l.fractional(p)
	return roundAxial(fq, fr)
}

// roundAxial rounds fractional axial coordinates to the nearest cell using cube
// rounding, so the result is always a valid cell of the grid.
func roundAxial(fq, fr float64) Axial {
	fs := -fq - fr
	rq := math.Round(fq)
	rr := math.Round(fr)
	rs := math.Round(fs)

	dq := math.Abs(rq - fq)
	dr := math.Abs(rr - fr)
	ds := math.Abs(rs - fs)

	switch {
	case dq > dr && dq > ds:
		rq = -rr - rs
	case dr > ds:
		rr = -rq - rs
	}

	return Axial{Q: int(rq), R: int(rr)}
}

// HoneycombMap is a fixed cluster of tightly packed cells around the origin.
type HoneycombMap struct {
	Layout HexLayout
	Cells  []Axial

	index map[Axial]int
}

// NewHoneycombMap packs count cells around the origin: complete rings first,
// then the remaining cells of the first ring that is only partly filled. Cells
// are laid out in a deterministic walk order, so the cluster is contiguous.
func NewHoneycombMap(layout HexLayout, count int) HoneycombMap {
	if count < 1 {
		count = 1
	}

	cells := make([]Axial, 0, count)
	for ring := 0; len(cells) < count; ring++ {
		ringCells := ringAxial(ring)
		remaining := count - len(cells)
		if remaining >= len(ringCells) {
			cells = append(cells, ringCells...)
			continue
		}
		cells = append(cells, ringCells[:remaining]...)
	}

	index := make(map[Axial]int, len(cells))
	for i, cell := range cells {
		index[cell] = i
	}

	return HoneycombMap{Layout: layout, Cells: cells, index: index}
}

// ringAxial returns the cells of one ring in walk order, starting at the
// south-west corner of the ring.
func ringAxial(ring int) []Axial {
	if ring <= 0 {
		return []Axial{{}}
	}

	steps := [6]Axial{
		{Q: 1, R: 0},
		{Q: 1, R: -1},
		{Q: 0, R: -1},
		{Q: -1, R: 0},
		{Q: -1, R: 1},
		{Q: 0, R: 1},
	}

	cells := make([]Axial, 0, 6*ring)
	current := Axial{Q: -ring, R: ring}
	for _, step := range steps {
		for i := 0; i < ring; i++ {
			cells = append(cells, current)
			current = Axial{Q: current.Q + step.Q, R: current.R + step.R}
		}
	}

	return cells
}

// Len returns the number of cells in the map.
func (m HoneycombMap) Len() int { return len(m.Cells) }

// IndexOf returns the position of a cell in the map, if the cell exists.
func (m HoneycombMap) IndexOf(a Axial) (int, bool) {
	index, ok := m.index[a]
	return index, ok
}

// CellAt returns the map cell that owns the pixel point. Points that land on a
// cell outside the cluster report no hit.
func (m HoneycombMap) CellAt(p Point) (int, Axial, bool) {
	if !m.Layout.Valid() {
		return -1, Axial{}, false
	}
	cell := m.Layout.At(p)
	index, ok := m.index[cell]
	if !ok {
		return -1, cell, false
	}
	return index, cell, true
}

// Bounds returns the bounding box of the cluster.
func (m HoneycombMap) Bounds() Rect {
	if len(m.Cells) == 0 || !m.Layout.Valid() {
		return Rect{}
	}

	halfWidth := m.Layout.Radius * sqrt3 / 2
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, cell := range m.Cells {
		center := m.Layout.Center(cell)
		minX = math.Min(minX, center.X-halfWidth)
		maxX = math.Max(maxX, center.X+halfWidth)
		minY = math.Min(minY, center.Y-m.Layout.Radius)
		maxY = math.Max(maxY, center.Y+m.Layout.Radius)
	}

	return Rect{X: minX, Y: minY, W: maxX - minX, H: maxY - minY}
}

// CenterIn returns a copy of the map whose cluster is centered inside r.
func (m HoneycombMap) CenterIn(r Rect) HoneycombMap {
	bounds := m.Bounds()
	if bounds.W == 0 || bounds.H == 0 {
		return m
	}
	center := r.Center()
	m.Layout.Origin = Point{
		X: m.Layout.Origin.X + center.X - (bounds.X + bounds.W/2),
		Y: m.Layout.Origin.Y + center.Y - (bounds.Y + bounds.H/2),
	}
	return m
}

// CellLabel is the stable task label rendered inside a cell.
func CellLabel(index int) string {
	return fmt.Sprintf("task-%02d", index+1)
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
