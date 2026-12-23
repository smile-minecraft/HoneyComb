package app

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// chordEvent builds a key event from a chord name and a text-input flag.
func chordEvent(modifiers Modifiers, key string, textInput bool) KeyEvent {
	return KeyEvent{Key: key, Modifiers: modifiers, TextInputFocused: textInput}
}

func TestDefaultKeymapCoversTheShortcutMatrix(t *testing.T) {
	matrix := DefaultKeymap()
	bindings := matrix.Bindings()
	if len(bindings) == 0 {
		t.Fatal("the shortcut matrix is empty")
	}
	seenID := map[string]struct{}{}
	wantActions := map[string]string{
		"mod+k":         ActionOpenPalette,
		"escape":        ActionEscape,
		"mod+alt+]":     ActionNextDeckTab,
		"mod+alt+[":     ActionPrevDeckTab,
		"mod+tab":       ActionNextDeckTab,
		"mod+shift+tab": ActionPrevDeckTab,
		"b":             ActionOpenBrowser,
		"t":             ActionOpenTerminal,
		"f":             ActionOpenFiles,
		"d":             ActionOpenDiff,
		"p":             ActionOpenPullRequest,
		"l":             ActionOpenLinkedItems,
		"m":             ActionOpenDevice,
		"s":             ActionOpenSideChat,
		"mod+b":         ActionToggleSidebar,
		"mod+j":         ActionToggleUsage,
		"mod+,":         ActionOpenSettings,
		"mod+shift+n":   ActionToggleNotifications,
		"1":             ActionStageHexMap,
		"2":             ActionStageKanban,
		"3":             ActionStageConversation,
		"mod+1":         ActionStageHexMap,
		"mod+2":         ActionStageKanban,
		"mod+3":         ActionStageConversation,
	}
	byChord := map[string]Binding{}
	for _, binding := range bindings {
		if _, dup := seenID[binding.ID]; dup {
			t.Fatalf("duplicate binding id %q", binding.ID)
		}
		seenID[binding.ID] = struct{}{}
		if binding.Title == "" || binding.Action == "" {
			t.Fatalf("binding %q must carry a title and an action", binding.ID)
		}
		if _, dup := byChord[binding.Chord]; dup {
			t.Fatalf("chord %q is bound twice", binding.Chord)
		}
		byChord[binding.Chord] = binding
	}
	for chord, wantAction := range wantActions {
		binding, ok := byChord[chord]
		if !ok {
			t.Fatalf("the matrix is missing the %q binding", chord)
		}
		if binding.Action != wantAction {
			t.Fatalf("chord %q maps to %q, want %q", chord, binding.Action, wantAction)
		}
	}
}

func TestKeymapResolveFoldsCommandAndControl(t *testing.T) {
	matrix := DefaultKeymap()
	for _, modifiers := range []Modifiers{ModCmd, ModCtrl} {
		binding, ok := matrix.Resolve(chordEvent(modifiers, "k", true))
		if !ok {
			t.Fatalf("modifiers %v: the palette chord must resolve", modifiers)
		}
		if binding.Action != ActionOpenPalette {
			t.Fatalf("modifiers %v resolved to %q", modifiers, binding.Action)
		}
	}
	if _, ok := matrix.Resolve(chordEvent(0, "k", false)); ok {
		t.Fatal("a bare k must not open the palette")
	}
}

func TestKeymapSkipsSurfaceKeysInsideTextInput(t *testing.T) {
	matrix := DefaultKeymap()
	table := []struct {
		name      string
		event     KeyEvent
		wantOK    bool
		wantActio string
	}{
		{name: "surface key blocked in text input", event: chordEvent(0, "d", true), wantOK: false},
		{name: "surface key allowed outside text input", event: chordEvent(0, "d", false), wantOK: true, wantActio: ActionOpenDiff},
		{name: "stage key blocked in text input", event: chordEvent(0, "2", true), wantOK: false},
		{name: "cmd stage hex map allowed in text input", event: chordEvent(ModCmd, "1", true), wantOK: true, wantActio: ActionStageHexMap},
		{name: "cmd stage kanban allowed in text input", event: chordEvent(ModCmd, "2", true), wantOK: true, wantActio: ActionStageKanban},
		{name: "cmd stage conversation allowed in text input", event: chordEvent(ModCmd, "3", true), wantOK: true, wantActio: ActionStageConversation},
		{name: "palette chord still works in text input", event: chordEvent(ModCmd, "k", true), wantOK: true, wantActio: ActionOpenPalette},
		{name: "escape still closes overlays in text input", event: chordEvent(0, "esc", true), wantOK: true, wantActio: ActionEscape},
		{name: "unknown chord is not resolved", event: chordEvent(0, "z", false), wantOK: false},
	}
	for _, tc := range table {
		t.Run(tc.name, func(t *testing.T) {
			binding, ok := matrix.Resolve(tc.event)
			if ok != tc.wantOK {
				t.Fatalf("Resolve returned ok=%v, want %v", ok, tc.wantOK)
			}
			if tc.wantOK && binding.Action != tc.wantActio {
				t.Fatalf("Resolve returned action %q, want %q", binding.Action, tc.wantActio)
			}
		})
	}
}

func TestChordOfNormalizesAliasesAndModifiers(t *testing.T) {
	table := []struct {
		name  string
		event KeyEvent
		want  string
	}{
		{name: "escape alias", event: KeyEvent{Key: "Esc"}, want: "escape"},
		{name: "return alias", event: KeyEvent{Key: "Return"}, want: "enter"},
		{name: "space alias", event: KeyEvent{Key: " "}, want: "space"},
		{name: "delete alias", event: KeyEvent{Key: "Del"}, want: "delete"},
		{name: "arrow alias", event: KeyEvent{Key: "ArrowRight"}, want: "right"},
		{name: "modifier order", event: KeyEvent{Key: "K", Modifiers: ModShift | ModAlt | ModCmd}, want: "mod+alt+shift+k"},
		{name: "trimmed key", event: KeyEvent{Key: "  d  "}, want: "d"},
		{name: "empty key", event: KeyEvent{Key: "   "}, want: ""},
	}
	for _, tc := range table {
		t.Run(tc.name, func(t *testing.T) {
			if got := ChordOf(tc.event); got != tc.want {
				t.Fatalf("ChordOf = %q, want %q", got, tc.want)
			}
		})
	}
	if !(KeyEvent{Modifiers: ModCtrl}).HasCommandModifier() {
		t.Fatal("Ctrl must count as the command modifier")
	}
	if (KeyEvent{Modifiers: ModShift}).HasCommandModifier() {
		t.Fatal("Shift must not count as the command modifier")
	}
}

func TestShellHandleKeyDrivesPaletteAndSurfaces(t *testing.T) {
	shell := newTestShell(t)
	result, err := shell.HandleKey(chordEvent(ModCmd, "k", false))
	if err != nil {
		t.Fatalf("opening the palette failed: %v", err)
	}
	if !result.Handled || result.Action != ActionOpenPalette || !shell.Palette().IsOpen() {
		t.Fatalf("mod+k must open the palette, got %+v", result)
	}
	for _, r := range "kanban" {
		if _, err := shell.HandleKey(KeyEvent{Key: string(r), TextInputFocused: true}); err != nil {
			t.Fatalf("typing into the palette failed: %v", err)
		}
	}
	if shell.Palette().Query() != "kanban" {
		t.Fatalf("palette query = %q, want kanban", shell.Palette().Query())
	}
	accepted, err := shell.HandleKey(KeyEvent{Key: "enter"})
	if err != nil {
		t.Fatalf("accepting the palette command failed: %v", err)
	}
	if accepted.CommandID != "stage.kanban" {
		t.Fatalf("accepted command = %q, want stage.kanban", accepted.CommandID)
	}
	if shell.Palette().IsOpen() {
		t.Fatal("accepting a command must close the palette")
	}
	if shell.Stage().View() != stage.ViewKanban {
		t.Fatalf("stage view = %q, want %q", shell.Stage().View(), stage.ViewKanban)
	}

	escape, err := shell.HandleKey(chordEvent(ModCmd, "k", false))
	if err != nil || !escape.Handled {
		t.Fatalf("reopening the palette failed: %+v %v", escape, err)
	}
	if _, err := shell.HandleKey(KeyEvent{Key: "escape"}); err != nil {
		t.Fatalf("escape failed: %v", err)
	}
	if shell.Palette().IsOpen() {
		t.Fatal("escape must close the palette")
	}

	surface, err := shell.HandleKey(chordEvent(0, "d", false))
	if err != nil {
		t.Fatalf("diff surface shortcut failed: %v", err)
	}
	if surface.Action != ActionOpenDiff || surface.Tab == "" {
		t.Fatalf("d must open the diff surface, got %+v", surface)
	}
	if shell.Deck().Active() != deck.TabID(surface.Tab) {
		t.Fatalf("the diff surface must be the active deck tab, got %q", shell.Deck().Active())
	}

	if _, err := shell.HandleKey(chordEvent(0, "t", true)); err != nil {
		t.Fatalf("a surface key inside a text input must be ignored without error: %v", err)
	}
	if res, err := shell.HandleKey(chordEvent(0, "1", false)); err != nil || res.View != string(stage.ViewHexMap) {
		t.Fatalf("1 must switch the stage back to the hex map, got %+v %v", res, err)
	}
}
