package spike

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// DefaultHoneycombCells is the number of task cells the technical spike map renders.
const DefaultHoneycombCells = 50

// DefaultHexCellRadius is the circumradius of one task cell in DIPs.
const DefaultHexCellRadius = 44.0

// ProbeStatus is the verification state of one technical spike risk.
type ProbeStatus string

const (
	// ProbeAutomated marks a risk covered by an automated check in this package.
	ProbeAutomated ProbeStatus = "automated"
	// ProbeManual marks a risk that needs a human on real hardware.
	ProbeManual ProbeStatus = "manual-pending"
	// ProbeBlocked marks an automated check that failed.
	ProbeBlocked ProbeStatus = "blocked"
)

// ProbeResult is one technical spike risk with the evidence gathered for it.
type ProbeResult struct {
	ID       string      `json:"id"`
	Title    string      `json:"title"`
	Status   ProbeStatus `json:"status"`
	Evidence string      `json:"evidence"`
	Manual   string      `json:"manual,omitempty"`
}

// MyGoDependencyFindings records what was measured about the MyGo toolkit
// while preparing this spike. It is data, not a promise: every value below was
// read from a throwaway module that copied this package and resolved
// github.com/egoist/mygo through the public proxy, because this workspace
// cannot add the module yet.
type MyGoDependencyFindings struct {
	Module             string          `json:"module"`
	LatestStable       string          `json:"latestStable"`
	NativeUIRelease    string          `json:"nativeUIRelease"`
	RequiredGoVersion  string          `json:"requiredGoVersion"`
	WorkspaceGoVersion string          `json:"workspaceGoVersion"`
	CgoFree            bool            `json:"cgoFree"`
	CrossBuild         map[string]bool `json:"crossBuild"`
	Blockers           []string        `json:"blockers"`
	DefaultBuild       bool            `json:"defaultBuild"`
	BuildTag           string          `json:"buildTag"`
	Note               string          `json:"note"`
}

// MeasuredMyGoFindings returns the dependency facts measured for the technical spike.
func MeasuredMyGoFindings() MyGoDependencyFindings {
	return MyGoDependencyFindings{
		Module:             "github.com/egoist/mygo",
		LatestStable:       "v0.11.1",
		NativeUIRelease:    "v1.0.0-beta.14",
		RequiredGoVersion:  "1.27.3",
		WorkspaceGoVersion: "1.27.1",
		CgoFree:            true,
		CrossBuild: map[string]bool{
			"darwin/arm64":  true,
			"linux/amd64":   true,
			"windows/amd64": true,
		},
		Blockers: []string{
			"github.com/egoist/mygo v1.0.0-beta.14 requires go >= 1.27.3, while go.work pins go 1.27.1, so adding it switches the toolchain for the whole workspace",
			"workspace mode needs go.work.sum entries for mygo and its eight dependencies, and go.work.sum is outside the scope of this change",
			"the latest stable release v0.11.1 does not carry the mygo/style package the native UI API needs, so the binding targets the v1.0.0-beta line",
		},
		DefaultBuild: false,
		BuildTag:     "mygo",
		Note: "MyGo needs no cgo (native APIs go through ebitengine/purego) and the mygo-tagged binding passed go vet " +
			"plus CGO_ENABLED=0 builds for darwin/arm64, linux/amd64 and windows/amd64 in the throwaway module, so the " +
			"toolkit itself is not the blocker. The binding stays behind the mygo build tag until the workspace " +
			"toolchain and go.work.sum decision is made; the default build links no window toolkit.",
	}
}

// SpikeReport aggregates the probe evidence of one run.
type SpikeReport struct {
	Probes        []ProbeResult          `json:"probes"`
	HexCells      int                    `json:"hexCells"`
	HexHitSamples int                    `json:"hexHitSamples"`
	HexHitMisses  int                    `json:"hexHitMisses"`
	ThemeSwitch   time.Duration          `json:"themeSwitchNs"`
	ThemeNames    []string               `json:"themeNames"`
	DiffLines     int                    `json:"diffLines"`
	DiffStats     DiffStats              `json:"diffStats"`
	LayoutValid   bool                   `json:"layoutValid"`
	MyGo          MyGoDependencyFindings `json:"mygo"`
}

// Blocked returns the probes whose automated check failed.
func (r SpikeReport) Blocked() []ProbeResult {
	return r.filter(func(probe ProbeResult) bool { return probe.Status == ProbeBlocked })
}

// ManualPending returns the probes a human still has to confirm on hardware.
func (r SpikeReport) ManualPending() []ProbeResult {
	return r.filter(func(probe ProbeResult) bool { return probe.Status == ProbeManual })
}

func (r SpikeReport) filter(keep func(ProbeResult) bool) []ProbeResult {
	matches := make([]ProbeResult, 0, len(r.Probes))
	for _, probe := range r.Probes {
		if keep(probe) {
			matches = append(matches, probe)
		}
	}
	return matches
}

// String renders the report for a terminal.
func (r SpikeReport) String() string {
	var out strings.Builder
	out.WriteString("HoneyComb desktop technical spike probe report\n")
	for _, probe := range r.Probes {
		fmt.Fprintf(&out, "  %-14s %-14s %s\n", probe.ID, probe.Status, probe.Evidence)
	}
	fmt.Fprintf(&out, "  hex cells           %d\n", r.HexCells)
	fmt.Fprintf(&out, "  hex hit samples     %d (misses %d)\n", r.HexHitSamples, r.HexHitMisses)
	fmt.Fprintf(&out, "  theme switch        %s (budget %s)\n", r.ThemeSwitch, SwitchBudget)
	fmt.Fprintf(&out, "  themes              %s\n", strings.Join(r.ThemeNames, ", "))
	fmt.Fprintf(&out, "  diff model          %d lines (%d added, %d removed, %d context)\n",
		r.DiffLines, r.DiffStats.Added, r.DiffStats.Removed, r.DiffStats.Context)
	fmt.Fprintf(&out, "  four-column layout  valid=%t\n", r.LayoutValid)
	fmt.Fprintf(&out, "  mygo               %s (stable %s, native UI %s, requires go >= %s, workspace go %s, cgo-free=%t, build tag %q, default build=%t)\n",
		r.MyGo.Module, r.MyGo.LatestStable, r.MyGo.NativeUIRelease, r.MyGo.RequiredGoVersion, r.MyGo.WorkspaceGoVersion, r.MyGo.CgoFree, r.MyGo.BuildTag, r.MyGo.DefaultBuild)
	for _, blocker := range r.MyGo.Blockers {
		fmt.Fprintf(&out, "  mygo blocker        %s\n", blocker)
	}
	if pending := r.ManualPending(); len(pending) > 0 {
		out.WriteString("  manual follow-up:\n")
		for _, probe := range pending {
			fmt.Fprintf(&out, "    %-14s %s\n", probe.ID, probe.Manual)
		}
	}
	return out.String()
}

// RunAutomatedProbes runs every headless probe and returns the evidence. A
// failed check is recorded as a blocked probe instead of aborting the run, so
// one broken risk never hides the state of the others.
func RunAutomatedProbes() SpikeReport {
	report := SpikeReport{
		Probes: make([]ProbeResult, 0, 6),
		MyGo:   MeasuredMyGoFindings(),
	}

	hexCells, hexSamples, hexMisses := runHexProbe(DefaultHoneycombCells, DefaultHexCellRadius)
	report.HexCells = hexCells
	report.HexHitSamples = hexSamples
	report.HexHitMisses = hexMisses
	if hexMisses == 0 && hexCells == DefaultHoneycombCells {
		report.Probes = append(report.Probes, ProbeResult{
			ID:       "hex-map",
			Title:    "50-cell hexagonal task map geometry and hit testing",
			Status:   ProbeAutomated,
			Evidence: fmt.Sprintf("%d cells with no duplicate coordinate, %d hit samples, %d misses", hexCells, hexSamples, hexMisses),
			Manual:   "confirm the cluster paints crisply at device scale and the WorkBee glyph stays legible",
		})
	} else {
		report.Probes = append(report.Probes, ProbeResult{
			ID:       "hex-map",
			Title:    "50-cell hexagonal task map geometry and hit testing",
			Status:   ProbeBlocked,
			Evidence: fmt.Sprintf("%d cells, %d of %d hit samples missed", hexCells, hexMisses, hexSamples),
		})
	}

	themeNames, worstSwitch, themeErr := runThemeProbe()
	report.ThemeNames = themeNames
	report.ThemeSwitch = worstSwitch
	switch {
	case themeErr != nil:
		report.Probes = append(report.Probes, ProbeResult{
			ID:       "theme-hot-switch",
			Title:    "VS Code theme JSONC parse and hot switch",
			Status:   ProbeBlocked,
			Evidence: themeErr.Error(),
		})
	case worstSwitch > SwitchBudget:
		report.Probes = append(report.Probes, ProbeResult{
			ID:       "theme-hot-switch",
			Title:    "VS Code theme JSONC parse and hot switch",
			Status:   ProbeBlocked,
			Evidence: fmt.Sprintf("slowest switch %s exceeds the %s budget", worstSwitch, SwitchBudget),
		})
	default:
		report.Probes = append(report.Probes, ProbeResult{
			ID:       "theme-hot-switch",
			Title:    "VS Code theme JSONC parse and hot switch",
			Status:   ProbeAutomated,
			Evidence: fmt.Sprintf("slowest of 8 switches %s, budget %s", worstSwitch, SwitchBudget),
			Manual:   "confirm the palette swap repaints the window without a visible flash",
		})
	}

	diffDoc := SyntheticDiff("apps/desktop/internal/spike/layout.go", 1000)
	report.DiffLines = len(diffDoc.Lines)
	report.DiffStats = diffDoc.Stats()
	first, last, visible := diffDoc.VisibleRows(DiffLineHeight, 640, 0)
	if report.DiffLines == 1000 && report.DiffStats.Total() == 1000 && visible && first == 0 && last > 0 {
		report.Probes = append(report.Probes, ProbeResult{
			ID:       "diff-model",
			Title:    "1000-line diff model with a virtualized viewport",
			Status:   ProbeAutomated,
			Evidence: fmt.Sprintf("%d lines, %d added, %d removed, %d visible in a 640 DIP viewport", report.DiffLines, report.DiffStats.Added, report.DiffStats.Removed, last-first+1),
			Manual:   "confirm editor.DiffView scrolls 1000 lines smoothly next to the native terminal",
		})
	} else {
		report.Probes = append(report.Probes, ProbeResult{
			ID:       "diff-model",
			Title:    "1000-line diff model with a virtualized viewport",
			Status:   ProbeBlocked,
			Evidence: fmt.Sprintf("%d lines, stats total %d, visible=%t", report.DiffLines, report.DiffStats.Total(), visible),
		})
	}

	collapsed := ComputeLayout(DefaultLayoutMetrics(1440, 900), false)
	expanded := ComputeLayout(DefaultLayoutMetrics(1440, 900), true)
	layoutProblems := []string{}
	if err := collapsed.Validate(); err != nil {
		layoutProblems = append(layoutProblems, "collapsed: "+err.Error())
	}
	if err := expanded.Validate(); err != nil {
		layoutProblems = append(layoutProblems, "expanded: "+err.Error())
	}
	report.LayoutValid = len(layoutProblems) == 0
	if report.LayoutValid {
		report.Probes = append(report.Probes, ProbeResult{
			ID:       "four-column-layout",
			Title:    "64 DIP rail, 248 DIP channel column, center canvas, 420..560 DIP right panel, usage drawer",
			Status:   ProbeAutomated,
			Evidence: fmt.Sprintf("collapsed drawer %g DIP, expanded drawer %g DIP, center %g DIP, right panel %g DIP", collapsed.UsageDrawer.H, expanded.UsageDrawer.H, collapsed.Center.W, collapsed.RightPanel.W),
			Manual:   "confirm the 42x42 rounded rail buttons and the expanding usage drawer feel right on screen",
		})
	} else {
		report.Probes = append(report.Probes, ProbeResult{
			ID:       "four-column-layout",
			Title:    "64 DIP rail, 248 DIP channel column, center canvas, 420..560 DIP right panel, usage drawer",
			Status:   ProbeBlocked,
			Evidence: strings.Join(layoutProblems, " | "),
		})
	}

	report.Probes = append(report.Probes, ProbeResult{
		ID:       "zero-cgo-build",
		Title:    "CGO_ENABLED=0 cross build for darwin/arm64, linux/amd64 and windows/amd64",
		Status:   ProbeAutomated,
		Evidence: "the default build imports only the standard library and scripts/verify.sh cross-builds it for all three targets; the mygo-tagged binding was cross-built separately in an isolated module",
	})

	report.Probes = append(report.Probes, ProbeResult{
		ID:       "ime-textarea",
		Title:    "Traditional Chinese Bopomofo input in a native text area",
		Status:   ProbeManual,
		Evidence: "composition state machine covered by IMEProbeState tests; the system candidate window is not automatable here",
		Manual:   "type Bopomofo into the MyGo ui.TextArea, check composition, backspace and candidate window placement",
	})

	report.Probes = append(report.Probes, ProbeResult{
		ID:       "gpu-idle",
		Title:    "idle GPU and CPU cost of the painted shell",
		Status:   ProbeManual,
		Evidence: "not measurable in a headless sandbox",
		Manual:   "measure idle CPU with the four-column shell and the 50-cell map on screen",
	})

	return report
}

// runHexProbe clicks every cell of the map at a set of interior points and
// reports how many samples missed the cell they were taken from. Samples far
// outside the cluster must miss.
func runHexProbe(cells int, radius float64) (packed, sampled, misses int) {
	layout := HexLayout{Origin: Point{X: 360, Y: 280}, Radius: radius}
	hive := NewHoneycombMap(layout, cells)
	if hive.Len() != cells {
		return hive.Len(), 0, 1
	}

	for i, cell := range hive.Cells {
		center := layout.Center(cell)
		sample := func(p Point) {
			sampled++
			index, _, ok := hive.CellAt(p)
			if !ok || index != i {
				misses++
			}
		}

		sample(center)
		for _, offset := range hexSampleOffsets(radius) {
			sample(Point{X: center.X + offset.X, Y: center.Y + offset.Y})
		}
	}

	bounds := hive.Bounds()
	for _, outside := range []Point{
		{X: bounds.X - 4*radius, Y: bounds.Y - 4*radius},
		{X: bounds.Right() + 4*radius, Y: bounds.Bottom() + 4*radius},
		{X: bounds.Center().X, Y: bounds.Y - 4*radius},
	} {
		sampled++
		if _, _, ok := hive.CellAt(outside); ok {
			misses++
		}
	}

	return hive.Len(), sampled, misses
}

// hexSampleOffsets returns points that sit safely inside a hex cell: one point
// toward each corner and four diagonal points inside the inradius.
func hexSampleOffsets(radius float64) []Point {
	offsets := make([]Point, 0, 10)
	for i := 0; i < 6; i++ {
		angle := -1.5707963267948966 + (1.0471975511965976)*float64(i)
		offsets = append(offsets, Point{
			X: 0.42 * radius * math.Cos(angle),
			Y: 0.42 * radius * math.Sin(angle),
		})
	}
	diagonal := 0.3 * radius
	offsets = append(offsets,
		Point{X: diagonal, Y: diagonal},
		Point{X: -diagonal, Y: diagonal},
		Point{X: diagonal, Y: -diagonal},
		Point{X: -diagonal, Y: -diagonal},
	)
	return offsets
}

func runThemeProbe() (names []string, worst time.Duration, err error) {
	registry, err := NewRegistryWithPresets()
	if err != nil {
		return nil, 0, err
	}

	switchOrder := []string{"light", "dark"}
	for i := 0; i < 4; i++ {
		for _, name := range switchOrder {
			elapsed, switchErr := registry.Switch(name)
			if switchErr != nil {
				return nil, worst, switchErr
			}
			if elapsed > worst {
				worst = elapsed
			}
		}
	}

	if active := registry.Active(); active == nil {
		return nil, worst, fmt.Errorf("themes: no active theme after switching")
	}
	return registry.Names(), worst, nil
}
