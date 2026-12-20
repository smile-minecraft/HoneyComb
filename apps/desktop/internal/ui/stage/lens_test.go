package stage

import (
	"errors"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testLensData is the desktop data the projection reads in the tests below:
// task-a and task-b carry a risk, task-c waits on two work items of which one
// finished, task-b carries a token count, and nothing else is known.
func testLensData() LensData {
	return LensData{
		Risk: map[string]protocol.RiskLevel{
			"task-a": protocol.RiskHigh,
			"task-b": protocol.RiskMedium,
		},
		DependsOn: map[string][]string{
			"task-c": {"task-a", "task-b"},
		},
		Done: map[string]bool{
			"task-a": true,
		},
		Tokens: map[string]int64{
			"task-b": 12400,
		},
	}
}

func TestLensValuesAndLabels(t *testing.T) {
	lenses := LensValues()
	if len(lenses) != 4 {
		t.Fatalf("LensValues() returned %d lenses, want the four projections", len(lenses))
	}
	want := map[Lens]string{
		LensStatus:       "Status",
		LensRisk:         "Risk",
		LensTokenCost:    "Token Cost",
		LensCriticalPath: "Critical Path",
	}
	for _, lens := range lenses {
		if !lens.IsValid() {
			t.Fatalf("lens %q is not valid", lens)
		}
		if got := lens.Label(); got != want[lens] {
			t.Fatalf("lens %q label = %q, want %q", lens, got, want[lens])
		}
	}
	if Lens("profit").IsValid() {
		t.Fatal("an undefined lens reported valid")
	}
	if got := Lens("profit").Label(); got != "" {
		t.Fatalf("an undefined lens labelled %q, want empty", got)
	}
}

func TestHexMapLensProjectsTheDesktopData(t *testing.T) {
	view := NewHexMapView()
	view.Apply(testHexSnapshot())
	view.SetBounds(Rect{X: 0, Y: 0, Width: 1200, Height: 800})
	view.SetLensData(testLensData())

	taskA := protocol.AxialCoord{Q: 0, R: 0}
	taskB := protocol.AxialCoord{Q: 1, R: 0}
	taskC := protocol.AxialCoord{Q: 0, R: 1}
	taskD := protocol.AxialCoord{Q: 1, R: -1}

	if err := view.SetLens(LensRisk); err != nil {
		t.Fatalf("SetLens(risk) error = %v", err)
	}
	high, ok := view.Cell(taskA)
	if !ok {
		t.Fatal("the risk lens lost the tile of task-a")
	}
	if !high.Known || high.Label != "high" || !high.Alert || high.Token != TokenDanger {
		t.Fatalf("risk cell of task-a = %+v, want the high risk alert", high)
	}
	if open, _ := view.Cell(taskD); open.Known || open.Text() != LensNoData {
		t.Fatalf("a tile without risk data = %+v, want the explicit no data cell", open)
	}

	if err := view.SetLens(LensTokenCost); err != nil {
		t.Fatalf("SetLens(token cost) error = %v", err)
	}
	if cell, _ := view.Cell(taskB); !cell.Known || cell.Label != "12.4k" {
		t.Fatalf("token cost cell of task-b = %+v, want 12.4k", cell)
	}
	if cell, _ := view.Cell(taskA); cell.Known || cell.Text() != LensNoData {
		t.Fatalf("a tile without token data = %+v, want the explicit no data cell", cell)
	}

	if err := view.SetLens(LensCriticalPath); err != nil {
		t.Fatalf("SetLens(critical path) error = %v", err)
	}
	if cell, _ := view.Cell(taskD); !cell.Known || cell.Label != "blocked" || !cell.Alert {
		t.Fatalf("critical path cell of the blocked tile = %+v, want the blocked alert", cell)
	}
	if cell, _ := view.Cell(taskC); !cell.Known || cell.Label != "waiting 1" || !cell.Alert {
		t.Fatalf("critical path cell of task-c = %+v, want one outstanding dependency", cell)
	}
	if cell, _ := view.Cell(taskA); cell.Known {
		t.Fatalf("a tile without dependency data = %+v, want the explicit no data cell", cell)
	}
}

func TestHexMapLensRenderAnnotatesTiles(t *testing.T) {
	bounds := Rect{X: 0, Y: 0, Width: 1200, Height: 800}
	view := NewHexMapView()
	view.Apply(testHexSnapshot())
	view.SetBounds(bounds)
	view.SetLensData(testLensData())

	resting := view.Render(0)
	if got := len(commandsWithTag(resting, "hex.lens.label")); got != 0 {
		t.Fatalf("the status lens annotated %d tiles, want none", got)
	}
	if got := len(commandsWithTag(resting, "hex.tile.done")); got != 1 {
		t.Fatalf("the status lens rendered %d done tiles, want the state paint", got)
	}

	if err := view.SetLens(LensRisk); err != nil {
		t.Fatalf("SetLens(risk) error = %v", err)
	}
	projected := view.Render(0)
	assertCommandsUseTokens(t, projected)
	assertCommandGeometry(t, projected, bounds)
	if got := len(commandsWithTag(projected, "hex.tile.lens.risk")); got != len(view.Snapshot().Tiles) {
		t.Fatalf("the risk lens painted %d tiles, want %d", got, len(view.Snapshot().Tiles))
	}
	labels := commandsWithTag(projected, "hex.lens.label")
	if len(labels) != len(view.Snapshot().Tiles) {
		t.Fatalf("the risk lens annotated %d tiles, want %d", len(labels), len(view.Snapshot().Tiles))
	}
	noData := 0
	for _, label := range labels {
		if label.Text == LensNoData {
			noData++
		}
	}
	if noData != len(view.Snapshot().Tiles)-2 {
		t.Fatalf("the risk lens labelled %d tiles no data, want every tile without a risk level", noData)
	}

	if got := len(commandsWithTag(projected, "hex.tile.done")); got != 0 {
		t.Fatalf("the risk lens kept %d state painted tiles, want the lens paint", got)
	}
}

func TestSetLensRefusesAnUnknownLens(t *testing.T) {
	view := NewHexMapView()
	view.Apply(testHexSnapshot())
	view.SetBounds(Rect{X: 0, Y: 0, Width: 1200, Height: 800})
	if view.Lens() != LensStatus {
		t.Fatalf("a new hex map draws %q, want the status lens", view.Lens())
	}
	err := view.SetLens(Lens("profit"))
	if !errors.Is(err, ErrUnknownLens) {
		t.Fatalf("SetLens(profit) error = %v, want ErrUnknownLens", err)
	}
	if view.Lens() != LensStatus {
		t.Fatalf("a refused lens changed the projection to %q", view.Lens())
	}
	if err := view.SetLens(LensStatus); err != nil {
		t.Fatalf("SetLens(status) error = %v", err)
	}
}

func TestSetLensDataCopiesTheMaps(t *testing.T) {
	data := testLensData()
	view := NewHexMapView()
	view.Apply(testHexSnapshot())
	view.SetBounds(Rect{X: 0, Y: 0, Width: 1200, Height: 800})
	view.SetLensData(data)
	data.Risk["task-a"] = protocol.RiskLow
	data.DependsOn["task-c"] = nil
	data.Tokens["task-b"] = 0

	if err := view.SetLens(LensRisk); err != nil {
		t.Fatalf("SetLens(risk) error = %v", err)
	}
	if cell, _ := view.Cell(protocol.AxialCoord{Q: 0, R: 0}); cell.Label != "high" {
		t.Fatalf("the view kept a reference to the caller's map: risk = %q", cell.Label)
	}
}

func TestCompactTokens(t *testing.T) {
	tests := []struct {
		tokens int64
		want   string
	}{
		{0, "0"},
		{999, "999"},
		{1000, "1.0k"},
		{12400, "12.4k"},
		{1_000_000, "1.0M"},
	}
	for _, tc := range tests {
		if got := compactTokens(tc.tokens); got != tc.want {
			t.Fatalf("compactTokens(%d) = %q, want %q", tc.tokens, got, tc.want)
		}
	}
}
