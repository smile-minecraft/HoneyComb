package studio

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// checkControls reports what can be pressed in the window and what the
// keyboard or a screen reader would not find: an element without a name, one
// that Tab passes by, and one that does not say what it is.
func checkControls(t *testing.T, tt *ui.Tester, where string) {
	t.Helper()
	tt.Frame()
	press := pressAction(t)
	infos := tt.AccessAll()
	nodes := tt.Access().Nodes
	if len(infos) != len(nodes) {
		t.Fatalf("%s: %d elements read as %d", where, len(nodes), len(infos))
	}
	for i, info := range infos {
		if uint32(nodes[i].Actions)&press == 0 || info.Name == "Stage" {
			// The stage is one drawing that takes presses as a whole.
			continue
		}
		switch {
		case info.Name == "":
			t.Errorf("%s: a control at %+v has no name", where, info.Bounds)
		case info.Role == ui.RoleGroup || info.Role == ui.RoleText:
			t.Errorf("%s: %q can be pressed and does not say that it is a button", where, info.Name)
		case !info.Focusable && !info.Disabled:
			t.Errorf("%s: %q can be pressed and does not take the focus", where, info.Name)
		}
	}
}

// pressAction is the action of an element that can be pressed.
func pressAction(t *testing.T) (press uint32) {
	t.Helper()
	tt := ui.NewTesterWith(func() { ui.Box().Label("probe").OnClick(func() {}) }, 100, 100, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	for _, node := range tt.Access().Nodes {
		if node.Label == "probe" {
			press = uint32(node.Actions)
		}
	}
	if press == 0 {
		t.Fatal("the probe can not be pressed")
	}
	return press
}

func TestEveryControlIsReachableWithoutAPointer(t *testing.T) {
	model, tt, _ := newIntellectTestWindow(t)
	shell := model.Shell()
	for _, view := range []stage.View{stage.ViewHexMap, stage.ViewKanban, stage.ViewConversation} {
		if err := model.ShowView(view); err != nil {
			t.Fatal(err)
		}
		checkControls(t, tt, string(view))
	}
	for _, surface := range shell.Deck().Surfaces().Entries() {
		if _, err := shell.Deck().OpenSurface(surface.ID); err != nil {
			t.Fatal(err)
		}
		model.refresh()
		checkControls(t, tt, "deck "+surface.Title)
	}
	model.surfaceMenuOpen.Set(true)
	checkControls(t, tt, "surface menu")
	model.surfaceMenuOpen.Set(false)
	press(t, tt, "Toggle usage drawer")
	checkControls(t, tt, "usage drawer")
	for _, page := range settingsPages {
		model.openSettingsPage(page.ID)
		checkControls(t, tt, "settings "+page.ID)
	}
	shell.CloseSettings()
	model.OpenOnboarding()
	checkControls(t, tt, "setup")
	press(t, tt, "Skip the setup wizard")
	model.openPalette()
	checkControls(t, tt, "command palette")
}

// focused names the element that has the keyboard.
func focused(tt *ui.Tester) string {
	for _, info := range tt.AccessAll() {
		if info.Focused {
			return info.Name
		}
	}
	return ""
}

func key(tt *ui.Tester, k ui.Key) {
	tt.Key(0, k)
	tt.Frame()
}

func TestArrowsMoveThroughTheSidebar(t *testing.T) {
	model, tt, _ := newIntellectTestWindow(t)
	if err := tt.Focus("Hex Map"); err != nil {
		t.Fatal(err)
	}
	key(tt, ui.KeyDown)
	if got := focused(tt); got != "Task Board" {
		t.Fatalf("the arrow leads to %q, want the next channel", got)
	}
	key(tt, ui.KeyEnter)
	if got := model.Shell().Stage().View(); got != stage.ViewKanban {
		t.Errorf("Enter opens %s", got)
	}
	if got := focused(tt); got != "Task Board" {
		t.Errorf("Enter moves the focus to %q", got)
	}
	if err := tt.Focus("studio-native-app"); err != nil {
		t.Fatal(err)
	}
	key(tt, ui.KeyEnter)
	if got := focused(tt); got != "Message composer" {
		t.Errorf("a conversation opens with the focus on %q, want the composer", got)
	}
}

func TestPanelsTakeTheKeyboardAndGiveItBack(t *testing.T) {
	model, tt, _ := newIntellectTestWindow(t)
	shell := model.Shell()
	for name, panel := range map[string]struct {
		open  func()
		first string
		isOut func() bool
	}{
		"settings": {
			open:  func() { model.openSettingsPage(settingsTabAppearance) },
			first: "Open the Appearance settings page",
			isOut: func() bool { return !shell.SettingsOpen() },
		},
		"notifications": {
			open:  func() { model.act(func() error { shell.OpenNotifications(); return nil }) },
			first: "Mark all read",
			isOut: func() bool { return !shell.Notifications().IsOpen() },
		},
	} {
		panel.open()
		tt.Frame()
		key(tt, ui.KeyTab)
		if got := focused(tt); got != panel.first {
			t.Errorf("%s: Tab leads to %q, want %q", name, got, panel.first)
		}
		key(tt, ui.KeyEscape)
		if !panel.isOut() {
			t.Errorf("%s: Escape leaves it open", name)
		}
		if got := focused(tt); got != "Stage" {
			t.Errorf("%s: the focus is on %q after Escape", name, got)
		}
	}

	model.OpenOnboarding()
	tt.Frame()
	key(tt, ui.KeyEnter)
	if !shell.Onboarding().IsOpen() {
		t.Error("Enter skips the setup nobody has read yet")
	}
}
