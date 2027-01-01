package app

import "testing"

// The emergency recovery chord of the appearance settings: a person who cannot
// read or reach the interface any more restores it with one chord, and the
// chord works while a text input owns the keyboard.
func TestTheEmergencyShortcutRestoresTheAppearance(t *testing.T) {
	shell := newTestShell(t)
	if _, err := shell.SetUIScale(MaxUIScale); err != nil {
		t.Fatalf("SetUIScale(%v) failed: %v", MaxUIScale, err)
	}
	oversized := FontSettings{
		UIFontFamily:       "Inter",
		CodeFontFamily:     "Fira Code",
		TerminalFontFamily: "Fira Code",
		UIFontSize:         MaxUIFontSize,
		CodeFontSize:       MaxCodeFontSize,
		TerminalFontSize:   MaxTerminalFontSize,
	}
	if _, err := shell.SetFonts(oversized); err != nil {
		t.Fatalf("SetFonts failed: %v", err)
	}

	result, err := shell.HandleKey(chordEvent(ModCmd|ModAlt|ModShift, "0", true))
	if err != nil {
		t.Fatalf("the emergency chord failed: %v", err)
	}
	if result.Action != ActionAppearanceEmergencyReset {
		t.Fatalf("the emergency chord ran %q, want %q", result.Action, ActionAppearanceEmergencyReset)
	}
	if result.Scale != DefaultUIScale {
		t.Fatalf("the emergency chord restored the scale to %v, want %v", result.Scale, DefaultUIScale)
	}
	appearance := shell.Appearance()
	if appearance.UIScale != DefaultUIScale {
		t.Fatalf("UIScale = %v, want %v", appearance.UIScale, DefaultUIScale)
	}
	if appearance.UIFontFamily != DefaultUIFontFamily || appearance.CodeFontFamily != DefaultCodeFontFamily || appearance.TerminalFontFamily != DefaultTerminalFontFamily {
		t.Fatalf("the font families were not restored: %+v", appearance)
	}
	if appearance.UIFontSize != DefaultUIFontSize || appearance.CodeFontSize != DefaultCodeFontSize || appearance.TerminalFontSize != DefaultTerminalFontSize {
		t.Fatalf("the font sizes were not restored: %+v", appearance)
	}
	if got := shell.UIScale(); got != DefaultUIScale {
		t.Fatalf("the shell scale = %v, want %v", got, DefaultUIScale)
	}
}

// The emergency chord is a binding of the shortcut matrix like every other one,
// and it is allowed while a text input owns the keyboard: the recovery of the
// interface never depends on the interface it recovers.
func TestTheEmergencyShortcutIsBoundInTheShortcutMatrix(t *testing.T) {
	matrix := DefaultKeymap()
	var binding Binding
	found := false
	for _, candidate := range matrix.Bindings() {
		if candidate.Action == ActionAppearanceEmergencyReset {
			binding = candidate
			found = true
		}
	}
	if !found {
		t.Fatal("the shortcut matrix has no emergency appearance reset binding")
	}
	if !binding.AllowInTextInput {
		t.Fatalf("%q is not allowed while a text input owns the keyboard", binding.Chord)
	}
	resolved, ok := matrix.Resolve(KeyEvent{Key: "0", Modifiers: ModCmd | ModAlt | ModShift, TextInputFocused: true})
	if !ok || resolved.Action != ActionAppearanceEmergencyReset {
		t.Fatalf("the chord resolved to %+v (ok = %v), want %q", resolved, ok, ActionAppearanceEmergencyReset)
	}
	if partial, ok := matrix.Resolve(KeyEvent{Key: "0", Modifiers: ModCmd | ModAlt}); ok && partial.Action == ActionAppearanceEmergencyReset {
		t.Fatal("a chord that only holds two modifiers triggered the emergency reset")
	}
}
