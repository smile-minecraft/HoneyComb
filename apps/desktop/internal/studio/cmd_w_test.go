package studio

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
)

// pressCmdW presses the chord that puts away what the window has open in front
// of the work, and paints the frame that follows.
func pressCmdW(t *testing.T, tt *ui.Tester) {
	t.Helper()
	tt.Key(ui.Cmd, ui.KeyW)
	tt.Frame()
}

// TestCmdWClosesTheSettingsPanelBeforeTheDeck proves the chord closes the
// overlay the user sees and leaves the deck panel open, so the work behind the
// panel stays where it was.
func TestCmdWClosesTheSettingsPanelBeforeTheDeck(t *testing.T) {
	model, tt := newTestWindow(t)
	tt.Frame()
	shell := model.Shell()
	if shell.Deck().Collapsed() {
		t.Fatal("the window opens with a collapsed deck, so the chord has nothing to close")
	}

	model.openSettingsPage(settingsTabAppearance)
	tt.Frame()
	if !shell.SettingsOpen() {
		t.Fatal("the settings panel did not open")
	}

	pressCmdW(t, tt)
	if shell.SettingsOpen() {
		t.Error("Cmd+W left the settings panel open")
	}
	if shell.Deck().Collapsed() {
		t.Error("Cmd+W collapsed the deck while the settings panel was open")
	}
	if len(shell.Deck().EphemeralSurfaces()) == 0 {
		t.Error("Cmd+W closed the ephemeral deck tab under the settings panel")
	}
}

// TestCmdWClosesTheOverlaysBeforeTheDeck proves the chord works down the stack
// the window draws: an overlay goes first, the ephemeral deck tab next, and the
// deck panel itself only once nothing else is open.
func TestCmdWClosesTheOverlaysBeforeTheDeck(t *testing.T) {
	model, tt := newTestWindow(t)
	tt.Frame()
	shell := model.Shell()

	model.openSettingsPage(settingsTabAppearance)
	model.act(func() error {
		shell.OpenNotifications()
		return nil
	})
	tt.Frame()
	if !shell.SettingsOpen() || !shell.Notifications().IsOpen() {
		t.Fatalf("settings open = %v, notifications open = %v, want both", shell.SettingsOpen(), shell.Notifications().IsOpen())
	}

	pressCmdW(t, tt)
	if shell.SettingsOpen() {
		t.Error("Cmd+W left the settings panel open")
	}
	if !shell.Notifications().IsOpen() {
		t.Error("Cmd+W closed the notification center under the open settings panel")
	}
	if shell.Deck().Collapsed() {
		t.Error("Cmd+W collapsed the deck while an overlay was still open")
	}

	pressCmdW(t, tt)
	if shell.Notifications().IsOpen() {
		t.Error("the second Cmd+W left the notification center open")
	}
	if len(shell.Deck().EphemeralSurfaces()) == 0 {
		t.Error("the second Cmd+W closed the ephemeral deck tab while the notification center was open")
	}
	if shell.Deck().Collapsed() {
		t.Error("the second Cmd+W collapsed the deck while the notification center was open")
	}
}

// TestCmdWClosesTheStageOverlayBeforeTheDeck proves a native overlay of the
// stage counts as something the window has open: the chord puts the spot
// parameter card away before it reaches the deck.
func TestCmdWClosesTheStageOverlayBeforeTheDeck(t *testing.T) {
	model, tt := newTestWindow(t)
	artifact := spotWidgetArtifact(t)
	if !model.genui.Upsert("", artifact) {
		t.Fatal("the spot widget artifact was refused by the feed")
	}
	model.openSpotWidget(artifact.ID)
	tt.Frame()
	if got := model.spotWidgetID.Peek(); got != artifact.ID {
		t.Fatalf("spot widget = %q, want the card of %q", got, artifact.ID)
	}

	pressCmdW(t, tt)
	if got := model.spotWidgetID.Peek(); got != "" {
		t.Errorf("Cmd+W left the spot parameter card %q open", got)
	}
	if model.Shell().Deck().Collapsed() {
		t.Error("Cmd+W collapsed the deck while the stage overlay was open")
	}
}

// TestCmdWClosesTheEphemeralDeckTabBeforeTheDeck proves an agent surface in the
// deck is what the chord closes first, that the tabs the shell owns stay, and
// that the deck panel itself goes on the next press.
func TestCmdWClosesTheEphemeralDeckTabBeforeTheDeck(t *testing.T) {
	model, tt := newTestWindow(t)
	tt.Frame()
	shell := model.Shell()

	tabID := deck.EphemeralTabID(deck.DemoEphemeralArtifactID)
	if _, open := shell.Deck().Tab(tabID); !open {
		t.Fatalf("the demo deck holds no ephemeral tab (tabs %+v)", shell.Deck().Tabs())
	}
	coreTabs := coreDeckTabs(shell)

	pressCmdW(t, tt)
	if _, open := shell.Deck().Tab(tabID); open {
		t.Error("Cmd+W left the ephemeral deck tab open")
	}
	if shell.Deck().Collapsed() {
		t.Error("Cmd+W collapsed the deck before closing the ephemeral tab")
	}
	if kept := coreDeckTabs(shell); kept != coreTabs {
		t.Errorf("core deck tabs = %d after Cmd+W, want the %d it had", kept, coreTabs)
	}

	pressCmdW(t, tt)
	if !shell.Deck().Collapsed() {
		t.Error("Cmd+W did not collapse the deck once the ephemeral tab was gone")
	}
	// Nothing is left to close: the chord leaves the window as it stands
	// instead of opening the deck it just collapsed.
	pressCmdW(t, tt)
	if !shell.Deck().Collapsed() {
		t.Error("a further Cmd+W reopened the collapsed deck")
	}
}

// coreDeckTabs counts the deck tabs the shell owns, which the chord never
// closes: an ephemeral tab is the only one it reaches.
func coreDeckTabs(shell *app.Shell) int {
	tabs := 0
	for _, tab := range shell.Deck().Tabs() {
		if !tab.Ephemeral {
			tabs++
		}
	}
	return tabs
}
