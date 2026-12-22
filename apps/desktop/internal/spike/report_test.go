package spike

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

func TestRunAutomatedProbesHasNoBlockedRisk(t *testing.T) {
	report := RunAutomatedProbes()

	for _, probe := range report.Blocked() {
		t.Errorf("probe %s is blocked: %s", probe.ID, probe.Evidence)
	}
	if report.HexCells != DefaultHoneycombCells {
		t.Fatalf("hex cells = %d, want %d", report.HexCells, DefaultHoneycombCells)
	}
	if report.HexHitSamples < DefaultHoneycombCells {
		t.Fatalf("hex hit samples = %d, want at least one per cell", report.HexHitSamples)
	}
	if report.HexHitMisses != 0 {
		t.Fatalf("hex hit misses = %d, want 0", report.HexHitMisses)
	}
	if len(report.ThemeNames) != 2 {
		t.Fatalf("theme names = %v, want the two presets", report.ThemeNames)
	}
	if report.ThemeSwitch < 0 {
		t.Fatalf("theme switch = %s, want a measured duration", report.ThemeSwitch)
	}
	if report.ThemeSwitch > SwitchBudget {
		t.Fatalf("theme switch = %s, budget is %s", report.ThemeSwitch, SwitchBudget)
	}
	if report.DiffLines != 1000 {
		t.Fatalf("diff lines = %d, want 1000", report.DiffLines)
	}
	if report.DiffStats.Total() != 1000 {
		t.Fatalf("diff stats total = %d, want 1000", report.DiffStats.Total())
	}
	if !report.LayoutValid {
		t.Fatalf("layout valid = false, want true")
	}
}

func TestRunAutomatedProbesCoversEverySpikeRisk(t *testing.T) {
	report := RunAutomatedProbes()

	wantIDs := []string{
		"hex-map",
		"theme-hot-switch",
		"diff-model",
		"four-column-layout",
		"zero-cgo-build",
		"ime-textarea",
		"gpu-idle",
	}
	seen := make(map[string]ProbeResult, len(report.Probes))
	for _, probe := range report.Probes {
		seen[probe.ID] = probe
		if probe.Title == "" || probe.Evidence == "" {
			t.Fatalf("probe %s is missing a title or evidence", probe.ID)
		}
	}
	for _, id := range wantIDs {
		if _, ok := seen[id]; !ok {
			t.Fatalf("probe %s is missing from the report", id)
		}
	}

	wantStatus := map[string]ProbeStatus{
		"hex-map":            ProbeAutomated,
		"theme-hot-switch":   ProbeAutomated,
		"diff-model":         ProbeAutomated,
		"four-column-layout": ProbeAutomated,
		"zero-cgo-build":     ProbeAutomated,
		"ime-textarea":       ProbeManual,
		"gpu-idle":           ProbeManual,
	}
	for id, status := range wantStatus {
		if got := seen[id].Status; got != status {
			t.Fatalf("probe %s status = %s, want %s", id, got, status)
		}
	}
}

func TestManualProbesNameWhatAHumanMustCheck(t *testing.T) {
	report := RunAutomatedProbes()
	pending := report.ManualPending()

	if len(pending) < 2 {
		t.Fatalf("manual probes = %d, want at least the IME and GPU checks", len(pending))
	}
	for _, probe := range pending {
		if probe.Manual == "" {
			t.Fatalf("manual probe %s does not say what a human must check", probe.ID)
		}
	}
}

func TestMeasuredMyGoFindings(t *testing.T) {
	findings := MeasuredMyGoFindings()

	if findings.Module != "github.com/egoist/mygo" {
		t.Fatalf("module = %q, want github.com/egoist/mygo", findings.Module)
	}
	if findings.LatestStable != "v0.11.1" || findings.NativeUIRelease != "v1.0.0-beta.14" {
		t.Fatalf("releases = %q / %q, want v0.11.1 / v1.0.0-beta.14", findings.LatestStable, findings.NativeUIRelease)
	}
	if findings.RequiredGoVersion != "1.27.3" || findings.WorkspaceGoVersion != "1.27.1" {
		t.Fatalf("go versions = %q / %q, want 1.27.3 / 1.27.1", findings.RequiredGoVersion, findings.WorkspaceGoVersion)
	}
	if !findings.CgoFree {
		t.Fatalf("cgo free = false, want true: the toolkit builds with CGO_ENABLED=0")
	}
	for _, target := range []string{"darwin/arm64", "linux/amd64", "windows/amd64"} {
		if !findings.CrossBuild[target] {
			t.Fatalf("cross build %s = false, want true", target)
		}
	}
	if len(findings.Blockers) < 2 {
		t.Fatalf("blockers = %v, want the toolchain and go.work.sum findings", findings.Blockers)
	}
	if findings.DefaultBuild {
		t.Fatalf("default build = true, want false: the binding stays behind the mygo build tag")
	}
	if findings.BuildTag != "mygo" {
		t.Fatalf("build tag = %q, want mygo", findings.BuildTag)
	}
	if !strings.Contains(findings.Note, "mygo") {
		t.Fatalf("note = %q, want it to explain the build tag", findings.Note)
	}
}

func TestReportRendersText(t *testing.T) {
	report := RunAutomatedProbes()
	text := report.String()

	for _, want := range []string{
		"HoneyComb desktop technical spike probe report",
		"hex-map",
		"theme-hot-switch",
		"four-column-layout",
		"theme switch",
		"diff model",
		"github.com/egoist/mygo",
		"manual follow-up:",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("report text is missing %q:\n%s", want, text)
		}
	}
}

func TestReportEncodesToJSON(t *testing.T) {
	report := RunAutomatedProbes()
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	var decoded SpikeReport
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if decoded.HexCells != report.HexCells || len(decoded.Probes) != len(report.Probes) {
		t.Fatalf("round trip changed the report: %+v", decoded)
	}
	if decoded.MyGo.Module != report.MyGo.Module {
		t.Fatalf("round trip changed the mygo findings: %+v", decoded.MyGo)
	}
}

func TestRunHeadlessBenchmarksStaysWithinBudget(t *testing.T) {
	results := RunHeadlessBenchmarks()
	if len(results) != 3 {
		t.Fatalf("benchmark count = %d, want 3", len(results))
	}
	for _, result := range results {
		if result.Iterations <= 0 {
			t.Fatalf("benchmark %s ran %d iterations", result.Name, result.Iterations)
		}
		// Windows advances its monotonic clock on clock interrupts, so a
		// benchmark shorter than one tick legitimately measures as 0 there.
		if runtime.GOOS != "windows" && (result.PerOp <= 0 || result.Total <= 0) {
			t.Fatalf("benchmark %s reported %s total and %s per op", result.Name, result.Total, result.PerOp)
		}
		if !result.WithinBudget {
			t.Fatalf("benchmark %s left its budget", result.Name)
		}
	}
}

func TestRenderBenchmarksListsEveryRow(t *testing.T) {
	results := RunHeadlessBenchmarks()
	text := RenderBenchmarks(results)

	if !strings.Contains(text, "HoneyComb desktop technical spike headless benchmarks") {
		t.Fatalf("render is missing the header:\n%s", text)
	}
	for _, result := range results {
		if !strings.Contains(text, result.Name) {
			t.Fatalf("render is missing %s:\n%s", result.Name, text)
		}
	}
}
