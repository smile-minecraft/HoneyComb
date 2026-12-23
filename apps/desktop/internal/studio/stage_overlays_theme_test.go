package studio

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// emojiRune reports whether r is one of the code points a pictograph font would
// paint as an emoji. The desktop shell draws its own glyphs in one colour, so
// no overlay text may carry one.
func emojiRune(r rune) bool {
	switch {
	case r >= 0x1F000 && r <= 0x1FAFF:
		return true
	case r >= 0x2600 && r <= 0x27BF:
		return true
	case r == 0xFE0F || r == 0x200D:
		return true
	}
	return false
}

// TestStageOverlaysCarryNoEmoji paints every native overlay the stage hosts
// over the demo, and checks no text any of them draws is an emoji: the hex
// card popover with its GenUI diagnostics, the work inspector, the spot widget
// parameter card, and the notification center with its alert micro actions.
func TestStageOverlaysCarryNoEmoji(t *testing.T) {
	model, tt := newTestWindow(t)
	hex := overlayHexArtifact(t, overlayWorkID)
	spot := spotWidgetArtifact(t)
	notification := notificationActionArtifact(t, "n-blocked")
	for _, artifact := range []protocol.UIArtifact{hex, spot, notification} {
		if !model.genui.Upsert("", artifact) {
			t.Fatalf("the feed refused %s", artifact.ID)
		}
	}

	check := func(where string) {
		t.Helper()
		for _, text := range tt.Texts() {
			for _, r := range text {
				if emojiRune(r) {
					t.Errorf("%s paints an emoji %q in %q", where, string(r), text)
				}
			}
		}
	}

	overlayHexCard(t, model, tt)
	if _, ok := tt.Find("Hex card popover"); !ok {
		t.Fatal("the hex card popover is not painted")
	}
	check("the hex card popover")

	// The inspector lives on the task board: expand a card and Inspect it.
	if err := model.ShowView(stage.ViewKanban); err != nil {
		t.Fatalf("ShowView(kanban): %v", err)
	}
	var card stage.KanbanCard
	for _, column := range model.Shell().Stage().Kanban().Columns() {
		if column.Status == protocol.WorkStatusReview && len(column.Cards) > 0 {
			card = column.Cards[0]
		}
	}
	if card.Item.ID == "" {
		t.Fatal("the review column of the demo board has no card")
	}
	overlayExpandCard(t, model, tt, card)
	click(t, tt, "Inspect")
	tt.Frame()
	if _, ok := tt.Find("Work inspector"); !ok {
		t.Fatal("the work inspector is not painted")
	}
	check("the work inspector")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	openSpotPalette(t, model, tt, "depth")
	click(t, tt, "Spot widget: "+spot.Title)
	tt.Frame()
	if _, ok := tt.Find("Spot widget"); !ok {
		t.Fatal("the spot widget card is not painted")
	}
	check("the spot widget card")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	click(t, tt, "Notifications")
	tt.Frame()
	if !tt.HasText("Notification center") {
		t.Fatal("the notification center is not painted")
	}
	check("the notification center")
}

// TestStageOverlaysRepaintOnThemeHotSwitch proves the native overlays read the
// live palette: switching the theme to daylight repaints the hex card popover
// the stage hosts without closing it, and the panel gets lighter with the
// palette rather than keeping the dark paint it opened with.
func TestStageOverlaysRepaintOnThemeHotSwitch(t *testing.T) {
	model, tt := newTestWindow(t)
	if !model.genui.Upsert("", overlayHexArtifact(t, overlayWorkID)) {
		t.Fatal("the feed refused the hex popover artifact")
	}
	overlayHexCard(t, model, tt)
	popover, ok := tt.Find("Hex card popover")
	if !ok {
		t.Fatal("the hex card popover is not painted")
	}
	probe := func() int {
		img := tt.Image()
		// A pixel in the panel's top right padding, away from text and pills.
		return luminance(img.RGBAAt(int(popover.X+popover.W-6), int(popover.Y+8)))
	}
	before := probe()

	click(t, tt, "Settings")
	if !model.Shell().SettingsOpen() {
		t.Fatal("settings did not open")
	}
	click(t, tt, "Open the Appearance settings page")
	click(t, tt, "Theme Daylight Honeycomb")
	click(t, tt, "Close settings")
	tt.Frame()
	if _, ok := tt.Find("Hex card popover"); !ok {
		t.Fatal("the theme switch closed the hex card popover")
	}
	after := probe()
	if after <= before+40 {
		t.Errorf("the popover did not repaint with the daylight palette: before %d after %d", before, after)
	}
}
