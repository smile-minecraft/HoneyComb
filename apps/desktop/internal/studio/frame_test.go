package studio

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

func sizedWindow(t *testing.T, width, height float32) (*Model, *ui.Tester) {
	t.Helper()
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(model.Close)
	tt := ui.NewTesterWith(model.View, width, height, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)
	return model, tt
}

func box(t *testing.T, tt *ui.Tester, name string) ui.Rect {
	t.Helper()
	found, ok := tt.Find(name)
	if !ok {
		t.Fatalf("%q is not on screen", name)
	}
	return found
}

// sessionNamed returns the id of the session with that title.
func sessionNamed(t *testing.T, model *Model, title string) string {
	t.Helper()
	for _, session := range model.Shell().Sessions() {
		if session.Title == title {
			return session.ID
		}
	}
	t.Fatalf("no session is called %q", title)
	return ""
}

func TestStageHeaderFitsAtEveryWidth(t *testing.T) {
	for _, collapsed := range []bool{false, true} {
		for _, width := range []float32{960, 1100, 1200, 1366, 1512, 1920} {
			t.Run(fmt.Sprintf("width %v deck collapsed %t", width, collapsed), func(t *testing.T) {
				model, tt := sizedWindow(t, width, 800)
				if collapsed {
					click(t, tt, "Deck")
				}
				tt.Frame()
				header := box(t, tt, "Stage header")
				inOrder := func(edge float32, names ...string) {
					t.Helper()
					for _, name := range names {
						button := box(t, tt, name)
						if button.X < edge {
							t.Errorf("%s starts at %v, over what ends at %v", name, button.X, edge)
						}
						if edge = button.X + button.W; edge > header.X+header.W {
							t.Errorf("%s ends at %v, outside the header that ends at %v", name, edge, header.X+header.W)
						}
					}
				}
				inOrder(header.X, "Deck")
				buttons := []string{"Branch diff", "Toggle terminal", "Deck"}
				model.act(func() error {
					_, err := model.Shell().SelectChannel(sessionNamed(t, model, "theme-engine-review"))
					if err != nil {
						t.Fatal(err)
					}
					return err
				})
				tt.Frame()
				header = box(t, tt, "Stage header")
				if !collapsed && width < 1200 {
					if !model.shell.DeckHidden() || header.X+header.W < width-1 {
						t.Fatalf("conversation did not reclaim deck space: %+v", header)
					}
				}
				if _, found := tt.Find("Auto-follow toggle"); found {
					t.Fatal("conversation topbar should not render persistent Auto-follow toggle")
				}
				if _, found := tt.Find("Mute Intellect"); found {
					t.Fatal("conversation topbar should not render persistent Mute Intellect toggle")
				}
				title := box(t, tt, "Stage title")
				inOrder(title.X+title.W, buttons...)
			})
		}
	}
}

func TestTitleBarKeepsClearOfTheWindowControls(t *testing.T) {
	model, tt := sizedWindow(t, 1200, 800)
	tt.SetTitleBar(ui.TitleBar{Height: 48, Left: 84, Bottom: 28, Right: 138})
	tt.Frame()
	if bell := box(t, tt, "Notifications"); bell.X+bell.W > 1200-138 {
		t.Errorf("the bell ends at %v, under the window buttons", bell.X+bell.W)
	}
	if add := box(t, tt, "Open a surface"); add.X+add.W > 1200-138 {
		t.Errorf("Open a surface ends at %v, under the right window controls", add.X+add.W)
	}
	// Collapsing the deck puts the Deck button at the right edge of the stage header;
	// it must still stay clear of right-side OS controls.
	click(t, tt, "Deck")
	tt.Frame()
	if deckBtn := box(t, tt, "Deck"); deckBtn.X+deckBtn.W > 1200-138 {
		t.Errorf("collapsed Deck button ends at %v, under the right window controls", deckBtn.X+deckBtn.W)
	}
	// Collapsing the sidebar puts Show sidebar at the left edge of the stage header;
	// it must stay clear of left-side macOS traffic lights.
	tt.Key(ui.Cmd, ui.KeyB)
	tt.Frame()
	if showSB := box(t, tt, "Show sidebar"); showSB.X < 84 {
		t.Errorf("Show sidebar starts at %v, under the left traffic lights (84)", showSB.X)
	}
	tt.ClickAt(ui.Point{X: 400, Y: 12})
	if tt.WindowDrags() != 1 {
		t.Errorf("a press on the title bar moved the window %d times, want 1", tt.WindowDrags())
	}
	click(t, tt, "Notifications")
	if !model.Shell().Notifications().IsOpen() {
		t.Error("the bell does not open the notifications")
	}
}

func TestStatusCardStaysReachableNextToACollapsedSidebar(t *testing.T) {
	model, tt := sizedWindow(t, 1200, 800)
	click(t, tt, "Toggle usage drawer")
	tt.Key(ui.Cmd, ui.KeyB)
	if _, ok := tt.Find("Usage drawer"); ok {
		t.Error("usage drawer stayed visible while the sidebar is collapsed")
	}
	settings := box(t, tt, "Settings")
	if settings.X+settings.W > app.RailWidth {
		t.Errorf("settings button = %+v, want it inside the rail", settings)
	}
	click(t, tt, "Settings")
	if !model.Shell().SettingsOpen() {
		t.Error("settings do not open while the sidebar is collapsed")
	}
}

// The sidebar is the only view switcher, so its selection has to follow the
// stage however the view changed.
func TestSidebarNamesWhatTheStageShows(t *testing.T) {
	model, tt := newTestWindow(t)
	selected := func() string { return model.Shell().Sidebar().SelectedID() }
	click(t, tt, "hivework-events")
	click(t, tt, "Stage title")
	for _, step := range []struct {
		key   ui.Key
		view  stage.View
		row   string
		title string
	}{
		{ui.Key1, stage.ViewHexMap, sidebar.ChannelHexMapID, "Hex Map"},
		{ui.Key2, stage.ViewKanban, sidebar.ChannelTaskBoardID, "Task Board"},
		{ui.Key3, stage.ViewConversation, "hivework-events", "hivework-events"},
	} {
		if err := tt.Focus("Stage"); err != nil {
			t.Fatal(err)
		}
		tt.Key(0, step.key)
		if model.Shell().Stage().View() != step.view || selected() != step.row {
			t.Errorf("shows %q with row %q, want %q with %q", model.Shell().Stage().View(), selected(), step.view, step.row)
		}
		if _, title := model.stageTitle(); title != step.title {
			t.Errorf("header says %q, want %q", title, step.title)
		}
	}

	// An empty conversation has no row, and every row leaves it again.
	model.act(model.startNewSession)
	tt.Frame()
	if model.Shell().Stage().View() != stage.ViewConversation || selected() != "" {
		t.Fatalf("new session shows %q with row %q", model.Shell().Stage().View(), selected())
	}
	click(t, tt, "Hex Map")
	if got := model.Shell().Stage().View(); got != stage.ViewHexMap {
		t.Errorf("Hex Map opened %q", got)
	}
}

func TestComposerGrowsAndSendsOnEnter(t *testing.T) {
	model, tt := newTestWindow(t)
	click(t, tt, "studio-native-app")
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	low := box(t, tt, "Message composer").H
	tt.Type("first")
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Type("second")
	if got := model.composerDraft.Peek(); got != "first\nsecond" {
		t.Fatalf("draft = %q, want two lines", got)
	}
	if high := box(t, tt, "Message composer").H; high <= low {
		t.Errorf("composer is %v high with two lines and %v with one", high, low)
	}
	before := len(model.Shell().Stage().Conversation().Entries())
	tt.Key(0, ui.KeyEnter)
	// The demo workspace answers the message it was given, so one send adds the
	// prompt and the answer to it.
	if got := len(model.Shell().Stage().Conversation().Entries()); got != before+2 {
		t.Errorf("Enter left %d entries, want %d", got, before+2)
	}
	tt.Key(0, ui.KeyEnter)
	if got := len(model.Shell().Stage().Conversation().Entries()); got != before+2 {
		t.Error("an empty composer sent a message")
	}
}

// Four panes do not fit into a small window. The stage keeps its room, and the
// sidebar comes back without the user having to know a shortcut.
func TestNarrowWindowKeepsTheStageReadable(t *testing.T) {
	model, tt := sizedWindow(t, 960, 700)
	if got := box(t, tt, "Stage").W; got < app.StageMinWidth {
		t.Errorf("stage is %v wide next to the deck, want at least %d", got, app.StageMinWidth)
	}
	if tt.HasText("Task Board") {
		t.Error("the sidebar takes room the stage needs")
	}
	click(t, tt, "Show sidebar")
	if !tt.HasText("Task Board") || !model.Shell().Deck().Collapsed() {
		t.Error("the sidebar did not come back in place of the deck")
	}
	click(t, tt, "Deck")
	if tt.HasText("Task Board") || !tt.HasText("Workspace deck") {
		t.Error("the deck did not take the place of the sidebar")
	}

	_, wide := sizedWindow(t, 1200, 700)
	if !wide.HasText("Task Board") || !wide.HasText("Workspace deck") {
		t.Error("a window with room for everything hides a pane")
	}
}

func TestComposerKeysDoNotSwitchStageView(t *testing.T) {
	model, tt := newTestWindow(t)
	click(t, tt, "studio-native-app")
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("Focus(Message composer): %v", err)
	}
	for _, step := range []struct {
		name string
		mods ui.Modifiers
		key  ui.Key
	}{
		{name: "key 1", mods: 0, key: ui.Key1},
		{name: "key 2", mods: 0, key: ui.Key2},
		{name: "key 3", mods: 0, key: ui.Key3},
		{name: "shift+2", mods: ui.Shift, key: ui.Key2},
	} {
		tt.Key(step.mods, step.key)
		if got := model.Shell().Stage().View(); got != stage.ViewConversation {
			t.Fatalf("%s while composer focused switched view to %q, want %q", step.name, got, stage.ViewConversation)
		}
	}
	tt.Type("@test 123")
	if got := model.Shell().Stage().View(); got != stage.ViewConversation {
		t.Fatalf("typing @test 123 switched view to %q, want %q", got, stage.ViewConversation)
	}
	if got := model.composerDraft.Peek(); got != "@test 123" {
		t.Fatalf("composer draft = %q, want %q", got, "@test 123")
	}
}

func TestCmdNumberShortcutsSwitchViewsFromComposer(t *testing.T) {
	model, tt := newTestWindow(t)
	click(t, tt, "studio-native-app")
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("Focus(Message composer): %v", err)
	}
	for _, step := range []struct {
		key  ui.Key
		view stage.View
	}{
		{key: ui.Key1, view: stage.ViewHexMap},
		{key: ui.Key2, view: stage.ViewKanban},
		{key: ui.Key3, view: stage.ViewConversation},
	} {
		tt.Key(ui.Cmd, step.key)
		if got := model.Shell().Stage().View(); got != step.view {
			t.Fatalf("Cmd+%v switched view to %q, want %q", step.key, got, step.view)
		}
	}
}

func TestCompactBoardJumpsAndConversationDeckOverride(t *testing.T) {
	model, tt := sizedWindow(t, 1100, 760)
	click(t, tt, "Task Board")
	click(t, tt, "Jump to Done")
	if model.shell.Stage().Kanban().ScrollX() == 0 {
		t.Fatal("jump did not scroll")
	}
	click(t, tt, "studio-native-app")
	if !model.shell.DeckHidden() {
		t.Fatal("files should make room for the conversation")
	}
	click(t, tt, "Deck")
	if model.shell.DeckHidden() {
		t.Fatal("explicit deck expansion was ignored")
	}
}

func TestTopbarBranchDiffAndTerminalShortcuts(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	click(t, tt, "studio-native-app")
	tt.Frame()
	if !model.shell.DeckHidden() {
		click(t, tt, "Deck")
		tt.Frame()
	}

	// Clicking the branch/diff capsule expands the Deck and opens Diff mode.
	click(t, tt, "Branch diff")
	tt.Frame()
	if model.shell.DeckHidden() {
		t.Fatal("Branch diff pill did not expand the deck")
	}
	if got := model.shell.Deck().Active(); got != deck.TabEditor {
		t.Fatalf("deck active tab = %q, want %q", got, deck.TabEditor)
	}
	if got := model.shell.Deck().Editor().Mode(); got != deck.EditorModeDiff {
		t.Fatalf("editor mode = %q, want %q", got, deck.EditorModeDiff)
	}

	// Clicking the terminal shortcut switches to Terminal, and clicking again collapses Deck.
	click(t, tt, "Toggle terminal")
	tt.Frame()
	if model.shell.DeckHidden() {
		t.Fatal("Toggle terminal button hid the deck instead of opening Terminal")
	}
	if got := model.shell.Deck().Active(); got != deck.TabTerminal {
		t.Fatalf("deck active tab = %q, want %q", got, deck.TabTerminal)
	}
	click(t, tt, "Toggle terminal")
	tt.Frame()
	if !model.shell.DeckHidden() {
		t.Fatal("second click on Toggle terminal did not collapse the deck")
	}
}
