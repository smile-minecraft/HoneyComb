package app

import (
	"strings"
)

// Modifiers is the modifier key bit set of a key event.
type Modifiers uint8

// Modifier bits. ModCmd is Command on macOS and Control elsewhere, so one
// binding works on all three platforms.
const (
	ModCmd Modifiers = 1 << iota
	ModCtrl
	ModShift
	ModAlt
)

// Palette actions the shell dispatches when a binding matches.
const (
	ActionOpenPalette         = "palette.open"
	ActionEscape              = "surface.escape"
	ActionNextDeckTab         = "deck.nextTab"
	ActionPrevDeckTab         = "deck.prevTab"
	ActionOpenBrowser         = "deck.openBrowser"
	ActionOpenTerminal        = "deck.openTerminal"
	ActionOpenFiles           = "deck.openFiles"
	ActionOpenDiff            = "deck.openDiff"
	ActionOpenPullRequest     = "deck.openPullRequest"
	ActionOpenLinkedItems     = "deck.openLinkedItems"
	ActionOpenDevice          = "deck.openDevice"
	ActionOpenSideChat        = "deck.openSideChat"
	ActionToggleSidebar       = "shell.toggleSidebar"
	ActionToggleUsage         = "shell.toggleUsage"
	ActionOpenSettings        = "settings.open"
	ActionToggleNotifications = "notifications.toggle"
	ActionStageHexMap         = "stage.hexMap"
	ActionStageKanban         = "stage.kanban"
	ActionStageConversation   = "stage.conversation"
	ActionZoomIn              = "view.zoomIn"
	ActionZoomOut             = "view.zoomOut"
	ActionZoomReset           = "view.zoomReset"
	ActionOpenOnboarding      = "app.onboarding"
	// ActionAppearanceEmergencyReset is the emergency recovery shortcut: it
	// restores the appearance defaults when a setting that took effect at once
	// left the interface hard to use.
	ActionAppearanceEmergencyReset = "appearance.emergencyReset"
)

// KeyEvent is one normalized keyboard event from the host window.
type KeyEvent struct {
	// Key is the printable key or named key such as "escape" or "tab".
	Key string `json:"key"`
	// Modifiers carries the modifier keys held during the event.
	Modifiers Modifiers `json:"modifiers"`
	// TextInputFocused reports whether a text input owns the keyboard.
	TextInputFocused bool `json:"textInputFocused"`
	// Repeat reports an auto-repeated key press.
	Repeat bool `json:"repeat,omitempty"`
}

// Binding is one row of the shortcut matrix.
type Binding struct {
	ID               string `json:"id"`
	Chord            string `json:"chord"`
	Title            string `json:"title"`
	Category         string `json:"category,omitempty"`
	Action           string `json:"action"`
	AllowInTextInput bool   `json:"allowInTextInput"`
}

// Keymap is the shortcut matrix of the Studio window.
type Keymap struct {
	bindings []Binding
	index    map[string]int
}

// keyAliases normalizes named keys the host may report in several spellings.
var keyAliases = map[string]string{
	"esc":        "escape",
	"return":     "enter",
	"spacebar":   "space",
	" ":          "space",
	"del":        "delete",
	"backspace2": "backspace",
	"arrowright": "right",
	"arrowleft":  "left",
	"arrowup":    "up",
	"arrowdown":  "down",
	"pagedown":   "pagedown",
}

// DefaultKeymap builds the shortcut matrix: the command palette chord, escape,
// tab cycling, the eight single key surface shortcuts, the pane toggles and the
// stage view keys.
func DefaultKeymap() *Keymap {
	bindings := []Binding{
		{ID: "palette.open", Chord: "mod+k", Title: "Open the command palette", Category: "Navigate", Action: ActionOpenPalette, AllowInTextInput: true},
		{ID: "surface.escape", Chord: "escape", Title: "Close the overlay or clear the selection", Category: "Navigate", Action: ActionEscape, AllowInTextInput: true},
		{ID: "deck.nextTab", Chord: "mod+alt+]", Title: "Next deck tab", Category: "Deck", Action: ActionNextDeckTab, AllowInTextInput: true},
		{ID: "deck.prevTab", Chord: "mod+alt+[", Title: "Previous deck tab", Category: "Deck", Action: ActionPrevDeckTab, AllowInTextInput: true},
		{ID: "deck.nextTabCtrl", Chord: "mod+tab", Title: "Next deck tab", Category: "Deck", Action: ActionNextDeckTab, AllowInTextInput: true},
		{ID: "deck.prevTabCtrl", Chord: "mod+shift+tab", Title: "Previous deck tab", Category: "Deck", Action: ActionPrevDeckTab, AllowInTextInput: true},
		{ID: "deck.openBrowser", Chord: "b", Title: "Open the browser surface", Category: "Surfaces", Action: ActionOpenBrowser},
		{ID: "deck.openTerminal", Chord: "t", Title: "Open the terminal surface", Category: "Surfaces", Action: ActionOpenTerminal},
		{ID: "deck.openFiles", Chord: "f", Title: "Open the files surface", Category: "Surfaces", Action: ActionOpenFiles},
		{ID: "deck.openDiff", Chord: "d", Title: "Open the diff surface", Category: "Surfaces", Action: ActionOpenDiff},
		{ID: "deck.openPullRequest", Chord: "p", Title: "Open the pull request surface", Category: "Surfaces", Action: ActionOpenPullRequest},
		{ID: "deck.openLinkedItems", Chord: "l", Title: "Open the linked items surface", Category: "Surfaces", Action: ActionOpenLinkedItems},
		{ID: "deck.openDevice", Chord: "m", Title: "Open the device surface", Category: "Surfaces", Action: ActionOpenDevice},
		{ID: "deck.openSideChat", Chord: "s", Title: "Open the side chat surface", Category: "Surfaces", Action: ActionOpenSideChat},
		{ID: "shell.toggleSidebar", Chord: "mod+b", Title: "Collapse or expand the sidebar", Category: "Layout", Action: ActionToggleSidebar, AllowInTextInput: true},
		{ID: "shell.toggleUsage", Chord: "mod+j", Title: "Expand or collapse the usage drawer", Category: "Layout", Action: ActionToggleUsage, AllowInTextInput: true},
		{ID: "settings.open", Chord: "mod+,", Title: "Open the settings window", Category: "Navigate", Action: ActionOpenSettings, AllowInTextInput: true},
		{ID: "notifications.toggle", Chord: "mod+shift+n", Title: "Open the notification center", Category: "Navigate", Action: ActionToggleNotifications, AllowInTextInput: true},
		{ID: "stage.hexMap", Chord: "1", Title: "Show the hex map", Category: "Stage", Action: ActionStageHexMap},
		{ID: "stage.kanban", Chord: "2", Title: "Show the kanban board", Category: "Stage", Action: ActionStageKanban},
		{ID: "stage.conversation", Chord: "3", Title: "Show the conversation", Category: "Stage", Action: ActionStageConversation},
		{ID: "stage.hexMapCmd", Chord: "mod+1", Title: "Show the hex map", Category: "Stage", Action: ActionStageHexMap, AllowInTextInput: true},
		{ID: "stage.kanbanCmd", Chord: "mod+2", Title: "Show the kanban board", Category: "Stage", Action: ActionStageKanban, AllowInTextInput: true},
		{ID: "stage.conversationCmd", Chord: "mod+3", Title: "Show the conversation", Category: "Stage", Action: ActionStageConversation, AllowInTextInput: true},
		{ID: "view.zoomIn", Chord: "mod+=", Title: "Zoom the interface in", Category: "View", Action: ActionZoomIn, AllowInTextInput: true},
		{ID: "view.zoomInPlus", Chord: "mod++", Title: "Zoom the interface in", Category: "View", Action: ActionZoomIn, AllowInTextInput: true},
		{ID: "view.zoomOut", Chord: "mod+-", Title: "Zoom the interface out", Category: "View", Action: ActionZoomOut, AllowInTextInput: true},
		{ID: "view.zoomReset", Chord: "mod+0", Title: "Reset the interface zoom", Category: "View", Action: ActionZoomReset, AllowInTextInput: true},
		// The emergency recovery chord is allowed while a text input owns the
		// keyboard: the recovery of the interface must not depend on the
		// interface it recovers.
		{ID: "appearance.emergencyReset", Chord: "mod+alt+shift+0", Title: "Restore the default appearance", Category: "View", Action: ActionAppearanceEmergencyReset, AllowInTextInput: true},
		{ID: "onboarding.open", Chord: "mod+shift+o", Title: "Open the welcome wizard", Category: "Navigate", Action: ActionOpenOnboarding, AllowInTextInput: true},
	}
	keymap := &Keymap{index: make(map[string]int, len(bindings))}
	for _, binding := range bindings {
		keymap.index[binding.Chord] = len(keymap.bindings)
		keymap.bindings = append(keymap.bindings, binding)
	}
	return keymap
}

// Bindings returns the shortcut matrix in declaration order.
func (m *Keymap) Bindings() []Binding {
	return append([]Binding(nil), m.bindings...)
}

// Resolve matches a key event against the matrix. Bindings that would swallow
// typing are skipped while a text input owns the keyboard, so the surface
// single-key shortcuts never fire mid-sentence.
func (m *Keymap) Resolve(event KeyEvent) (Binding, bool) {
	chord := ChordOf(event)
	if chord == "" {
		return Binding{}, false
	}
	index, ok := m.index[chord]
	if !ok {
		return Binding{}, false
	}
	binding := m.bindings[index]
	if event.TextInputFocused && !binding.AllowInTextInput {
		return Binding{}, false
	}
	return binding, true
}

// ChordOf normalizes a key event into its chord name, such as "mod+k" or
// "mod+alt+]". Cmd and Ctrl both fold into "mod" so one matrix serves macOS and
// Windows and Linux.
func ChordOf(event KeyEvent) string {
	raw := strings.ToLower(event.Key)
	key := strings.TrimSpace(raw)
	if alias, ok := keyAliases[key]; ok && key != "" {
		key = alias
	} else if key == "" {
		// The space bar arrives as a single blank character, so its alias has to
		// be matched before the key is trimmed away.
		alias, ok := keyAliases[raw]
		if !ok {
			return ""
		}
		key = alias
	}
	parts := make([]string, 0, 4)
	if event.Modifiers&(ModCmd|ModCtrl) != 0 {
		parts = append(parts, "mod")
	}
	if event.Modifiers&ModAlt != 0 {
		parts = append(parts, "alt")
	}
	if event.Modifiers&ModShift != 0 {
		parts = append(parts, "shift")
	}
	parts = append(parts, key)
	return strings.Join(parts, "+")
}

// HasCommandModifier reports whether an event carries Cmd or Ctrl.
func (e KeyEvent) HasCommandModifier() bool {
	return e.Modifiers&(ModCmd|ModCtrl) != 0
}
