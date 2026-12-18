package spike

import (
	"fmt"
	"strings"
	"time"
)

// BenchmarkResult holds one headless measurement of a probe hot path.
type BenchmarkResult struct {
	Name         string        `json:"name"`
	Iterations   int           `json:"iterations"`
	Total        time.Duration `json:"totalNs"`
	PerOp        time.Duration `json:"perOpNs"`
	Budget       time.Duration `json:"budgetNs,omitempty"`
	WithinBudget bool          `json:"withinBudget"`
}

// String renders one measurement row.
func (b BenchmarkResult) String() string {
	if b.Budget > 0 {
		return fmt.Sprintf("  %-18s %8d ops  %10s/op  budget %s  within=%t", b.Name, b.Iterations, b.PerOp, b.Budget, b.WithinBudget)
	}
	return fmt.Sprintf("  %-18s %8d ops  %10s/op", b.Name, b.Iterations, b.PerOp)
}

// RenderBenchmarks formats a benchmark table for a terminal.
func RenderBenchmarks(results []BenchmarkResult) string {
	lines := make([]string, 0, len(results)+1)
	lines = append(lines, "HoneyComb desktop technical spike headless benchmarks")
	for _, result := range results {
		lines = append(lines, result.String())
	}
	return strings.Join(lines, "\n") + "\n"
}

// RunHeadlessBenchmarks measures the three hot paths the technical spike shell depends
// on: the theme hot switch, hexagonal hit testing and diff viewport slicing.
func RunHeadlessBenchmarks() []BenchmarkResult {
	return []BenchmarkResult{
		benchmarkThemeSwitch(200),
		benchmarkHexHitTest(200000),
		benchmarkDiffViewport(200000),
	}
}

func benchmarkThemeSwitch(iterations int) BenchmarkResult {
	registry, err := NewRegistryWithPresets()
	if err != nil {
		return BenchmarkResult{Name: "theme-switch", WithinBudget: false}
	}

	names := []string{"light", "dark"}
	result := BenchmarkResult{Name: "theme-switch", Iterations: iterations, Budget: SwitchBudget, WithinBudget: true}
	start := time.Now()
	for i := 0; i < iterations; i++ {
		elapsed, switchErr := registry.Switch(names[i%len(names)])
		if switchErr != nil {
			result.WithinBudget = false
			break
		}
		if elapsed > result.Budget {
			result.WithinBudget = false
		}
	}
	result.Total = time.Since(start)
	if iterations > 0 {
		result.PerOp = result.Total / time.Duration(iterations)
	}
	return result
}

func benchmarkHexHitTest(iterations int) BenchmarkResult {
	layout := HexLayout{Origin: Point{X: 400, Y: 300}, Radius: DefaultHexCellRadius}
	hive := NewHoneycombMap(layout, DefaultHoneycombCells)
	bounds := hive.Bounds().Inset(-DefaultHexCellRadius)
	random := newLCG(0x5eed)

	hits := 0
	start := time.Now()
	for i := 0; i < iterations; i++ {
		point := Point{
			X: bounds.X + random.next()*bounds.W,
			Y: bounds.Y + random.next()*bounds.H,
		}
		if _, _, ok := hive.CellAt(point); ok {
			hits++
		}
	}
	total := time.Since(start)

	result := BenchmarkResult{Name: "hex-hit-test", Iterations: iterations, Total: total, WithinBudget: hits > 0}
	if iterations > 0 {
		result.PerOp = total / time.Duration(iterations)
	}
	return result
}

func benchmarkDiffViewport(iterations int) BenchmarkResult {
	doc := SyntheticDiff("apps/desktop/internal/spike/layout.go", 1000)
	random := newLCG(0xd1ff)

	rows := 0
	start := time.Now()
	for i := 0; i < iterations; i++ {
		scroll := random.next() * float64(len(doc.Lines)) * DiffLineHeight
		first, last, ok := doc.VisibleRows(DiffLineHeight, 640, scroll)
		if ok {
			rows += last - first + 1
		}
	}
	total := time.Since(start)

	result := BenchmarkResult{Name: "diff-viewport", Iterations: iterations, Total: total, WithinBudget: rows > 0}
	if iterations > 0 {
		result.PerOp = total / time.Duration(iterations)
	}
	return result
}

// lcg is a tiny deterministic generator so benchmarks sample the same points
// on every run without depending on the math/rand global source.
type lcg struct {
	state uint64
}

func newLCG(seed uint64) *lcg {
	return &lcg{state: seed}
}

func (l *lcg) next() float64 {
	l.state = l.state*6364136223846793005 + 1442695040888963407
	return float64(l.state>>11) / float64(uint64(1)<<53)
}
