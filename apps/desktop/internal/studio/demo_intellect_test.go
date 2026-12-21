package studio

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
)

// TestDemoIntellectFindingIsOnlyOfferedByTheDemoWorkspace proves the window mode
// gates the demo finding and the payload the window carries does not: a window
// that is not on the demo workspace never puts the demo finding in the
// suggestion slot, and the demo window does.
func TestDemoIntellectFindingIsOnlyOfferedByTheDemoWorkspace(t *testing.T) {
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	t.Cleanup(model.Close)
	if model.demo.Directive.DedupeKey == "" {
		t.Fatal("the demo workspace carries no Intellect finding to offer")
	}

	// A window that is not on the demo workspace does not offer the finding,
	// even while it still carries the demo payload.
	model.mode = ModeLive
	model.loadIntellectDemo()
	if active := model.Shell().Intellect().Active(); len(active) != 0 {
		t.Fatalf("a window off the demo workspace offered the demo finding: %+v", active)
	}

	// The demo window offers it.
	model.mode = ModeDemo
	model.loadIntellectDemo()
	active := model.Shell().Intellect().Active()
	if len(active) != 1 || active[0].DedupeKey != model.demo.Directive.DedupeKey {
		t.Fatalf("the demo window offered %+v, want the demo finding %q", active, model.demo.Directive.DedupeKey)
	}
}
