package studio

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestCommandPaletteRevealsSelectedRowAt150Percent(t *testing.T) {
	model, tt := newTestWindow(t)
	tt.Resize(1100, 680)
	tt.SetScale(1.5)
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()

	palette := model.Shell().Palette()
	matches := palette.Matches()
	if len(matches) < 12 {
		t.Fatalf("fixture needs a scrollable list, got %d commands", len(matches))
	}
	check := func() {
		t.Helper()
		results, ok := tt.Find("Command results")
		rowName := matches[palette.Cursor()].Command.Title
		row, found := tt.AccessNamed(rowName)
		full, _ := tt.Find(rowName)
		if !ok || !found || row.Bounds.H < full.H-0.5 || row.Bounds.H <= 0 || !insideBox(row.Bounds, results) {
			t.Fatalf("selected row %d (%q) is not fully shown: %+v in %+v", palette.Cursor(), rowName, row.Bounds, results)
		}
		hint, ok := tt.Find("Up/Down to move")
		if !ok || results.Y+results.H > hint.Y {
			t.Fatalf("result area %+v overlaps the keyboard hints %+v", results, hint)
		}
	}
	check()
	for i := 1; i < len(matches); i++ {
		tt.Key(0, ui.KeyDown)
		tt.Frame()
		if palette.Cursor() != i {
			t.Fatalf("Down: cursor = %d, want %d", palette.Cursor(), i)
		}
		check()
	}
	for i := len(matches) - 2; i >= 0; i-- {
		tt.Key(0, ui.KeyUp)
		tt.Frame()
		check()
	}
	results, _ := tt.Find("Command results")
	tt.Scroll(results.Center(), 0, 2400)
	tt.Frame()
	last := matches[len(matches)-1].Command.Title
	if err := tt.Click(last); err != nil {
		t.Fatalf("last command is unreachable by mouse after scrolling: %v", err)
	}
	if palette.IsOpen() {
		t.Fatal("clicking the last command did not accept it")
	}
}

// TestCommandPaletteFitsAShortWindow proves the results of the palette stay
// above its keyboard hints and the panel stays inside the window, so the last
// row of the list is never half hidden behind the hint row.
func TestCommandPaletteFitsAShortWindow(t *testing.T) {
	model, tt := newTestWindow(t)
	for _, size := range [][2]float32{{1280, 800}, {1100, 680}, {980, 560}, {900, 520}} {
		tt.Resize(size[0], size[1])
		tt.Frame()
		tt.Key(ui.Cmd, ui.KeyK)
		tt.Frame()
		if !model.Shell().Palette().IsOpen() {
			t.Fatalf("size %v: the palette did not open", size)
		}
		panel, ok := tt.Find("Command palette")
		if !ok {
			t.Fatalf("size %v: the palette panel is missing", size)
		}
		results, ok := tt.Find("Command results")
		hints, found := tt.Find("Up/Down to move")
		if !ok || !found {
			t.Fatalf("size %v: the palette results or hints are missing", size)
		}
		if results.Y+results.H > hints.Y+0.5 {
			t.Errorf("size %v: the results %+v run under the keyboard hints %+v", size, results, hints)
		}
		if panel.Y < 0 || panel.Y+panel.H > size[1]+0.5 {
			t.Errorf("size %v: the palette panel %+v runs outside the window", size, panel)
		}
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
	}
}
