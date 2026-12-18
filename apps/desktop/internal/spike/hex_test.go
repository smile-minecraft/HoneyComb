package spike

import (
	"math"
	"testing"
)

func TestNewHoneycombMapPacksFiftyUniqueCells(t *testing.T) {
	layout := HexLayout{Origin: Point{X: 300, Y: 200}, Radius: DefaultHexCellRadius}
	hive := NewHoneycombMap(layout, DefaultHoneycombCells)

	if got := hive.Len(); got != DefaultHoneycombCells {
		t.Fatalf("cell count = %d, want %d", got, DefaultHoneycombCells)
	}

	seen := make(map[Axial]int, hive.Len())
	for i, cell := range hive.Cells {
		if previous, duplicate := seen[cell]; duplicate {
			t.Fatalf("cell %v repeats at indexes %d and %d", cell, previous, i)
		}
		seen[cell] = i

		index, ok := hive.IndexOf(cell)
		if !ok || index != i {
			t.Fatalf("IndexOf(%v) = %d, %t; want %d, true", cell, index, ok, i)
		}
		if ring := (Axial{}).Distance(cell); ring > 4 {
			t.Fatalf("cell %v sits in ring %d, want ring 4 at most", cell, ring)
		}
	}

	rings := make(map[int]int, 5)
	for _, cell := range hive.Cells {
		rings[(Axial{}).Distance(cell)]++
	}
	wantRings := map[int]int{0: 1, 1: 6, 2: 12, 3: 18, 4: 13}
	for ring, want := range wantRings {
		if rings[ring] != want {
			t.Fatalf("ring %d holds %d cells, want %d", ring, rings[ring], want)
		}
	}

	for _, cell := range hive.Cells {
		if (Axial{}).Distance(cell) > 2 {
			continue
		}
		for _, neighbor := range cell.Neighbors() {
			if _, ok := hive.IndexOf(neighbor); !ok {
				t.Fatalf("cell %v misses neighbour %v", cell, neighbor)
			}
		}
	}
}

func TestAxialNeighborsAndDistance(t *testing.T) {
	origin := Axial{}
	for _, neighbor := range origin.Neighbors() {
		if got := origin.Distance(neighbor); got != 1 {
			t.Fatalf("Distance(origin, %v) = %d, want 1", neighbor, got)
		}
		if sum := neighbor.Q + neighbor.R + neighbor.S(); sum != 0 {
			t.Fatalf("neighbour %v cube sum = %d, want 0", neighbor, sum)
		}
	}

	cases := []struct {
		name string
		from Axial
		to   Axial
		want int
	}{
		{name: "same cell", from: Axial{Q: 2, R: -1}, to: Axial{Q: 2, R: -1}, want: 0},
		{name: "one step east", from: origin, to: Axial{Q: 1}, want: 1},
		{name: "two steps north west", from: origin, to: Axial{Q: -2, R: 1}, want: 2},
		{name: "across the cluster", from: Axial{Q: -2, R: 2}, to: Axial{Q: 1, R: -1}, want: 3},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := testCase.from.Distance(testCase.to); got != testCase.want {
				t.Fatalf("Distance(%v, %v) = %d, want %d", testCase.from, testCase.to, got, testCase.want)
			}
		})
	}
}

func TestHexLayoutCenterAtRoundTrip(t *testing.T) {
	layout := HexLayout{Origin: Point{X: 120, Y: 90}, Radius: 36}
	cells := []Axial{{}, {Q: 1}, {Q: 0, R: 1}, {Q: -1, R: 1}, {Q: 3, R: -4}, {Q: -5, R: 2}}
	for _, cell := range cells {
		center := layout.Center(cell)
		if got := layout.At(center); got != cell {
			t.Fatalf("At(Center(%v)) = %v, want %v", cell, got, cell)
		}
		if !layout.Contains(cell, center) {
			t.Fatalf("Contains(%v, its center) = false, want true", cell)
		}
	}
}

func TestHexLayoutCornersAreRegular(t *testing.T) {
	layout := HexLayout{Origin: Point{X: 200, Y: 200}, Radius: 44}
	cell := Axial{Q: 1, R: -1}
	center := layout.Center(cell)
	corners := layout.Corners(cell)

	for i, corner := range corners {
		distance := math.Hypot(corner.X-center.X, corner.Y-center.Y)
		if math.Abs(distance-layout.Radius) > 1e-9 {
			t.Fatalf("corner %d sits %g from the center, want %g", i, distance, layout.Radius)
		}
		next := corners[(i+1)%len(corners)]
		side := math.Hypot(next.X-corner.X, next.Y-corner.Y)
		if math.Abs(side-layout.Radius) > 1e-9 {
			t.Fatalf("side %d has length %g, want %g", i, side, layout.Radius)
		}
	}

	if corners[0].Y >= center.Y {
		t.Fatalf("first corner sits at y=%g, want above the center y=%g", corners[0].Y, center.Y)
	}
}

func TestHoneycombHitTestingCoversEveryCell(t *testing.T) {
	layout := HexLayout{Origin: Point{X: 360, Y: 280}, Radius: DefaultHexCellRadius}
	hive := NewHoneycombMap(layout, DefaultHoneycombCells)
	offsets := hexSampleOffsets(layout.Radius)

	for index, cell := range hive.Cells {
		center := layout.Center(cell)
		points := make([]Point, 0, len(offsets)+1)
		points = append(points, center)
		for _, offset := range offsets {
			points = append(points, Point{X: center.X + offset.X, Y: center.Y + offset.Y})
		}

		for _, point := range points {
			hitIndex, hitCell, ok := hive.CellAt(point)
			if !ok || hitIndex != index || hitCell != cell {
				t.Fatalf("sample %+v of cell %d (%v) hit index %d cell %v ok=%t", point, index, cell, hitIndex, hitCell, ok)
			}
			if !layout.Contains(cell, point) {
				t.Fatalf("Contains(%v, %+v) = false, want true", cell, point)
			}
		}
	}
}

func TestHoneycombHitTestingRejectsPointsOutsideTheCluster(t *testing.T) {
	layout := HexLayout{Origin: Point{X: 360, Y: 280}, Radius: DefaultHexCellRadius}
	hive := NewHoneycombMap(layout, DefaultHoneycombCells)
	bounds := hive.Bounds()

	cases := []struct {
		name  string
		point Point
	}{
		{name: "far north west", point: Point{X: bounds.X - 4*layout.Radius, Y: bounds.Y - 4*layout.Radius}},
		{name: "far south east", point: Point{X: bounds.Right() + 4*layout.Radius, Y: bounds.Bottom() + 4*layout.Radius}},
		{name: "above the cluster", point: Point{X: bounds.Center().X, Y: bounds.Y - 4*layout.Radius}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if index, cell, ok := hive.CellAt(testCase.point); ok {
				t.Fatalf("CellAt(%+v) hit index %d cell %v, want no hit", testCase.point, index, cell)
			}
		})
	}
}

func TestHexLayoutAtAlwaysOwnsItsPoint(t *testing.T) {
	layout := HexLayout{Origin: Point{X: 360, Y: 280}, Radius: DefaultHexCellRadius}
	random := newLCG(0xa11ce)
	for i := 0; i < 2000; i++ {
		point := Point{X: random.next() * 900, Y: random.next() * 700}
		cell := layout.At(point)
		if !layout.Contains(cell, point) {
			t.Fatalf("At(%+v) = %v, but the cell does not contain the point", point, cell)
		}
	}
}

func TestHoneycombBoundsAndCenterIn(t *testing.T) {
	layout := HexLayout{Origin: Point{X: 0, Y: 0}, Radius: 40}
	hive := NewHoneycombMap(layout, DefaultHoneycombCells)
	bounds := hive.Bounds()

	if bounds.W <= 0 || bounds.H <= 0 {
		t.Fatalf("bounds = %+v, want a positive box", bounds)
	}
	for _, cell := range hive.Cells {
		center := layout.Center(cell)
		if !bounds.Contains(center) {
			t.Fatalf("center %+v of cell %v escapes the bounds %+v", center, cell, bounds)
		}
	}

	target := Rect{X: 100, Y: 50, W: 600, H: 400}
	centered := hive.CenterIn(target)
	centeredBounds := centered.Bounds()
	if math.Abs(centeredBounds.Center().X-target.Center().X) > 1e-6 ||
		math.Abs(centeredBounds.Center().Y-target.Center().Y) > 1e-6 {
		t.Fatalf("centered bounds %+v, want the center at %+v", centeredBounds, target.Center())
	}
	if centered.Len() != hive.Len() {
		t.Fatalf("CenterIn changed the cell count: %d, want %d", centered.Len(), hive.Len())
	}
}

func TestCellLabelIsStable(t *testing.T) {
	cases := []struct {
		index int
		want  string
	}{
		{index: 0, want: "task-01"},
		{index: 9, want: "task-10"},
		{index: 49, want: "task-50"},
	}
	for _, testCase := range cases {
		if got := CellLabel(testCase.index); got != testCase.want {
			t.Fatalf("CellLabel(%d) = %q, want %q", testCase.index, got, testCase.want)
		}
	}
}

func BenchmarkHoneycombCellAt(b *testing.B) {
	layout := HexLayout{Origin: Point{X: 360, Y: 280}, Radius: DefaultHexCellRadius}
	hive := NewHoneycombMap(layout, DefaultHoneycombCells)
	bounds := hive.Bounds().Inset(-DefaultHexCellRadius)
	random := newLCG(0xbeef)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		point := Point{X: bounds.X + random.next()*bounds.W, Y: bounds.Y + random.next()*bounds.H}
		hive.CellAt(point)
	}
}

func BenchmarkHexLayoutCorners(b *testing.B) {
	layout := HexLayout{Origin: Point{X: 360, Y: 280}, Radius: DefaultHexCellRadius}
	hive := NewHoneycombMap(layout, DefaultHoneycombCells)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, cell := range hive.Cells {
			_ = layout.Corners(cell)
		}
	}
}
