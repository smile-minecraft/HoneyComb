package studio

import (
	"context"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/intellect"
)

// TestDemoIntellectFindingIsWithdrawnWhenTheWindowTurnsLive proves a demo window
// that attaches to a running daemon takes the demo finding back out of the
// suggestion slot: the live window speaks of what its daemon published, and the
// demo board's finding never outlives the demo workspace.
func TestDemoIntellectFindingIsWithdrawnWhenTheWindowTurnsLive(t *testing.T) {
	model, tt, clock := newDemoAcceptanceWindow(t)

	// The demo window explains its own finding once the debounce ran out.
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()
	if !tt.HasText("Intellect suggestion") || !hasTextWith(tt, demoIntellectReasonPhrase) {
		t.Fatalf("the demo window paints no suggestion strip before the daemon came up (texts %q)", tt.Texts())
	}

	_, link, _, _, _ := startSeededDaemon(t, false)
	if err := model.AttachLink(context.Background(), link); err != nil {
		t.Fatalf("AttachLink: %v", err)
	}
	if model.Mode() != ModeLive {
		t.Fatalf("mode after AttachLink = %v, want live", model.Mode())
	}
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()
	if active := model.Shell().Intellect().Active(); len(active) != 0 {
		t.Fatalf("the live window still holds %+v, want only what its daemon published", active)
	}
	if suggestion, ok := model.Shell().Intellect().Suggestion(); ok {
		t.Fatalf("the live window offers %+v, want no demo finding", suggestion)
	}
	if tt.HasText("Intellect suggestion") || hasTextWith(tt, demoIntellectReasonPhrase) {
		t.Fatalf("the live window still paints the demo suggestion (texts %q)", tt.Texts())
	}
}
