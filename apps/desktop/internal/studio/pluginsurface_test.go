package studio

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// reviewNotesSurface is the plugin surface the demo workspace contributes.
const reviewNotesSurface = "review-notes"

// openReviewNotesSurface opens the plugin-contributed surface of the demo
// workspace in the deck, as the plugin channel of the sidebar does.
func openReviewNotesSurface(t *testing.T, model *Model, tt *ui.Tester) *pluginSurface {
	t.Helper()
	model.act(func() error {
		_, err := model.shell.Deck().OpenSurface(reviewNotesSurface)
		return err
	})
	tt.Frame()
	sf := model.pluginSurfaces[reviewNotesSurface]
	if sf == nil {
		t.Fatalf("the plugin surface %q did not open (texts %q)", reviewNotesSurface, tt.Texts())
	}
	return sf
}

// TestPluginSurfacePaneKeepsTheLastEventLineOutOfAReleasedWindow checks the
// pane records the events it handles for the window's diagnostics without
// showing them to the person using it: the line names the node and action ids
// of the plugin, which say nothing to them.
func TestPluginSurfacePaneKeepsTheLastEventLineOutOfAReleasedWindow(t *testing.T) {
	model, tt := newTestWindow(t)
	sf := openReviewNotesSurface(t, model, tt)

	click(t, tt, "Refresh (0)")
	tt.Frame()
	if !strings.Contains(sf.lastEvent, "scorecard.open") {
		t.Fatalf("last event = %q, want the click recorded", sf.lastEvent)
	}
	if containsRenderedText(tt.Texts(), "Last event") {
		t.Errorf("the pane shows the diagnostics line to the person using the window: %q", tt.Texts())
	}
	if !tt.HasText("Refresh (1)") {
		t.Errorf("the demo surface did not take the click (texts %q)", tt.Texts())
	}
}

// TestPluginSurfacePaneShowsTheLastEventLineInDebugMode checks the diagnostics
// line is there when the window was started with them on, so a surface that
// answers an event wrongly can still be traced.
func TestPluginSurfacePaneShowsTheLastEventLineInDebugMode(t *testing.T) {
	t.Setenv(envStudioDebug, "1")
	model, tt := newTestWindow(t)
	openReviewNotesSurface(t, model, tt)

	click(t, tt, "Refresh (0)")
	tt.Frame()
	if !containsRenderedText(tt.Texts(), "Last event: click refresh-btn (scorecard.open)") {
		t.Errorf("the diagnostics line is missing with the diagnostics on: %q", tt.Texts())
	}
}
