package studio

import (
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
)

// TestDesktopUIPolishAnnotations verifies the desktop Studio UI polish
// refinements: no dead top title bar strip, seamless Usage-to-plugin sidebar
// rhythm, Hex Map header free of Auto-follow/Hints, vector preview chevrons,
// and widened default deck.
func TestDesktopUIPolishAnnotations(t *testing.T) {
	model, tt := sizedWindow(t, 1440, 900)
	tt.Frame()

	// 1. No dead title bar strip; stage header begins at y = 0.
	if app.TitleBarHeight != 0 {
		t.Fatalf("app.TitleBarHeight = %d, want 0", app.TitleBarHeight)
	}
	if _, found := tt.Find("Title bar"); found {
		t.Fatal("dead Title bar element should be removed")
	}
	stageHeader := box(t, tt, "Stage header")
	if stageHeader.Y != 0 {
		t.Fatalf("Stage header Y = %.1f, want 0", stageHeader.Y)
	}

	// 2. Deck defaults to 480 DIP wide.
	deckBox := box(t, tt, "Workspace deck")
	assertApprox(t, "default deck width", deckBox.W, float32(app.DeckDefaultWidth))

	// 3. No 10px gap between Usage and plugin channel docs-hub.
	usageRow := box(t, tt, "Usage")
	pluginRow := box(t, tt, "docs-hub")
	if gap := pluginRow.Y - (usageRow.Y + usageRow.H); gap > 4 {
		t.Fatalf("gap between Usage and docs-hub = %.1f, want <= 4", gap)
	}

	// 4. Main topbar keeps Intellect toggles out of the header; secondary usage drawer holds them.
	if _, found := tt.Find("Auto-follow toggle"); found {
		t.Fatal("Hex Map header should not render Auto-follow toggle")
	}
	if _, found := tt.Find("Mute Intellect"); found {
		t.Fatal("Hex Map header should not render Hints toggle")
	}
	click(t, tt, "Task Board")
	if _, found := tt.Find("Auto-follow toggle"); found {
		t.Fatal("Task Board header should not render persistent Auto-follow toggle")
	}
	if _, found := tt.Find("Mute Intellect"); found {
		t.Fatal("Task Board header should not render persistent Hints toggle")
	}
	click(t, tt, "Toggle usage drawer")
	if _, found := tt.Find("Auto-follow toggle"); !found {
		t.Fatal("Usage drawer should expose Auto-follow toggle")
	}
	if _, found := tt.Find("Mute Intellect"); !found {
		t.Fatal("Usage drawer should expose Mute Intellect toggle")
	}
	click(t, tt, "Toggle usage drawer")

	// 5. Inline file preview toggle uses vector chevron icons rather than Unicode glyphs.
	// Return to Hex Map where the right-hand code deck is permitted.
	click(t, tt, "Hex Map")
	for _, txt := range tt.Texts() {
		if strings.ContainsAny(txt, "⌄⌃") {
			t.Fatalf("raw Unicode chevron glyph found in desktop texts: %q", txt)
		}
	}
	if _, found := tt.Find("Toggle preview"); !found {
		t.Fatal("Toggle preview button missing from inline file preview bar")
	}
	_ = model
}
