package app

import (
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// surfaceByAction maps a keyboard action onto the deck surface it opens.
var surfaceByAction = map[string]string{
	ActionOpenBrowser:     deck.SurfaceIDBrowser,
	ActionOpenTerminal:    deck.SurfaceIDTerminal,
	ActionOpenFiles:       deck.SurfaceIDFiles,
	ActionOpenDiff:        deck.SurfaceIDDiff,
	ActionOpenPullRequest: deck.SurfaceIDPullRequest,
	ActionOpenLinkedItems: deck.SurfaceIDLinkedItems,
	ActionOpenDevice:      deck.SurfaceIDDevice,
	ActionOpenSideChat:    deck.SurfaceIDSideChat,
}

// KeyResult reports how the shell handled one key event.
type KeyResult struct {
	Handled   bool       `json:"handled"`
	Action    string     `json:"action,omitempty"`
	Query     string     `json:"query,omitempty"`
	CommandID string     `json:"commandId,omitempty"`
	Tab       deck.TabID `json:"tab,omitempty"`
	View      string     `json:"view,omitempty"`
	// Scale is the interface zoom factor after a zoom action.
	Scale float64 `json:"scale,omitempty"`
}

// registerCommands fills the palette index with the built-in navigation, the
// surface shortcuts, the theme switches and every command a plugin contributed.
func (s *Shell) registerCommands() {
	index := NewPalette()
	locale := i18n.Normalize(s.settings.Locale())
	tr := func(text string) string { return i18n.T(locale, text) }
	tf := func(text string, args ...any) string { return i18n.Tf(locale, text, args...) }
	register := func(command Command) {
		// Ids come from the built-in table and from plugin contributions, so a
		// duplicate can only come from a malformed manifest that settings
		// validation already rejected.
		_ = index.Register(command)
	}
	view := func(id, title, shortcut string, target stage.View) {
		register(Command{
			ID: id, Title: title, Category: "Stage", Keybinding: shortcut,
			Run: func() error { return s.SetStageView(target) },
		})
	}
	view("stage.hexMap", tr("Show Hex Map"), "1", stage.ViewHexMap)
	view("stage.kanban", tr("Show Kanban Board"), "2", stage.ViewKanban)
	view("stage.conversation", tr("Show Conversation"), "3", stage.ViewConversation)

	surfaces := []struct {
		id, title, key, surface string
	}{
		{"surface.browser", tr("Open Browser Surface"), "B", deck.SurfaceIDBrowser},
		{"surface.terminal", tr("Open Terminal Surface"), "T", deck.SurfaceIDTerminal},
		{"surface.files", tr("Open Files Surface"), "F", deck.SurfaceIDFiles},
		{"surface.diff", tr("Open Diff Surface"), "D", deck.SurfaceIDDiff},
		{"surface.pullRequest", tr("Open Pull Request Surface"), "P", deck.SurfaceIDPullRequest},
		{"surface.linkedItems", tr("Open Linked Items Surface"), "L", deck.SurfaceIDLinkedItems},
		{"surface.device", tr("Open Device Surface"), "M", deck.SurfaceIDDevice},
		{"surface.sideChat", tr("Open Side Chat Surface"), "S", deck.SurfaceIDSideChat},
	}
	for _, surface := range surfaces {
		target := surface.surface
		register(Command{
			ID: surface.id, Title: surface.title, Category: "Surfaces", Keybinding: surface.key,
			Run: func() error {
				_, err := s.deck.OpenSurface(target)
				return err
			},
		})
	}
	register(Command{
		ID: "layout.toggleSidebar", Title: tr("Toggle Sidebar"), Category: "Layout", Keybinding: "Cmd/Ctrl+B",
		Run: func() error {
			_, err := s.ToggleSidebar()
			return err
		},
	})
	register(Command{
		ID: "layout.toggleUsage", Title: tr("Toggle Usage Drawer"), Category: "Layout", Keybinding: "Cmd/Ctrl+J",
		Run: func() error {
			_, err := s.ToggleUsage()
			return err
		},
	})
	register(Command{
		ID: "layout.toggleDeck", Title: tr("Toggle Deck"), Category: "Layout",
		Run: func() error {
			_, err := s.ToggleDeck()
			return err
		},
	})
	register(Command{
		ID: "notifications.open", Title: tr("Open Notification Center"), Category: "Navigate", Keybinding: "Cmd/Ctrl+Shift+N",
		Run: func() error {
			s.ToggleNotifications()
			return nil
		},
	})
	register(Command{
		ID: "settings.open", Title: tr("Open Settings"), Category: "Navigate", Keybinding: "Cmd/Ctrl+,",
		Run: func() error {
			s.OpenSettings()
			return nil
		},
	})
	register(Command{
		ID: "view.zoomIn", Title: tr("Zoom In"), Category: "View", Keybinding: "Cmd/Ctrl+=",
		Run: func() error {
			_, err := s.ZoomIn()
			return err
		},
	})
	register(Command{
		ID: "view.zoomOut", Title: tr("Zoom Out"), Category: "View", Keybinding: "Cmd/Ctrl+-",
		Run: func() error {
			_, err := s.ZoomOut()
			return err
		},
	})
	register(Command{
		ID: "view.zoomReset", Title: tr("Reset Zoom"), Category: "View", Keybinding: "Cmd/Ctrl+0",
		Run: func() error {
			_, err := s.ZoomReset()
			return err
		},
	})
	register(Command{
		ID: "app.onboarding", Title: tr("Open Welcome Wizard"), Category: "Appearance", Keybinding: "Cmd/Ctrl+Shift+O",
		Run: func() error {
			s.OpenOnboarding()
			return nil
		},
	})
	register(Command{
		ID: "theme.preserveHoney", Title: tr("Toggle Amber Accent Lock"), Category: "Appearance",
		Run: func() error {
			_, err := s.SetPreserveHoneyAccent(!s.settings.PreserveHoneyAccent())
			return err
		},
	})
	for _, option := range s.settings.Themes() {
		themeID := option.ID
		register(Command{
			ID: "theme.select." + themeID, Title: tf("Theme: %s", option.Name), Category: "Appearance",
			Run: func() error {
				_, err := s.SelectTheme(themeID)
				return err
			},
		})
	}
	for _, manifest := range s.settings.EnabledPlugins() {
		pluginID := manifest.ID
		for _, contributed := range manifest.Contributes.Commands {
			category := strings.TrimSpace(contributed.Category)
			if category == "" {
				category = manifest.Name
			}
			register(Command{
				ID:         "plugin:" + pluginID + ":" + contributed.ID,
				Title:      contributed.Title,
				Category:   category,
				Keybinding: contributed.Keybinding,
				PluginID:   pluginID,
			})
		}
	}
	s.index = index
}

// HandleKey routes one keyboard event through the palette overlay when it is
// open and through the shortcut matrix otherwise.
func (s *Shell) HandleKey(event KeyEvent) (KeyResult, error) {
	if s.palette != nil && s.palette.IsOpen() {
		if result, handled, err := s.handlePaletteKey(event); handled {
			return result, err
		}
	}
	binding, ok := s.keymap.Resolve(event)
	if !ok {
		return KeyResult{}, nil
	}
	return s.dispatchAction(binding.Action)
}

// handlePaletteKey consumes the keys the palette overlay owns: escape, enter,
// the arrow keys, backspace and plain typing. Any other chord falls through to
// the shortcut matrix.
func (s *Shell) handlePaletteKey(event KeyEvent) (KeyResult, bool, error) {
	if event.HasCommandModifier() || event.Modifiers&ModAlt != 0 {
		return KeyResult{}, false, nil
	}
	rawKey := event.Key
	if rawKey == " " || strings.EqualFold(strings.TrimSpace(rawKey), "space") {
		s.palette.AppendQuery(" ")
		return KeyResult{Handled: true, Action: "palette.type", Query: s.palette.Query()}, true, nil
	}
	key := strings.ToLower(strings.TrimSpace(rawKey))
	switch key {
	case "":
		return KeyResult{}, false, nil
	case "escape", "esc":
		s.palette.Close()
		return KeyResult{Handled: true, Action: ActionEscape}, true, nil
	case "enter", "return":
		command, err := s.palette.Accept()
		return KeyResult{Handled: true, Action: "palette.accept", CommandID: command.ID}, true, err
	case "up", "arrowup":
		s.palette.Move(-1)
		return KeyResult{Handled: true, Action: "palette.up"}, true, nil
	case "down", "arrowdown":
		s.palette.Move(1)
		return KeyResult{Handled: true, Action: "palette.down"}, true, nil
	case "backspace", "delete":
		s.palette.Backspace()
		return KeyResult{Handled: true, Action: "palette.backspace", Query: s.palette.Query()}, true, nil
	}
	if len([]rune(event.Key)) == 1 {
		s.palette.AppendQuery(event.Key)
		return KeyResult{Handled: true, Action: "palette.type", Query: s.palette.Query()}, true, nil
	}
	return KeyResult{}, false, nil
}

// dispatchAction executes one shortcut matrix action.
func (s *Shell) dispatchAction(action string) (KeyResult, error) {
	switch action {
	case ActionOpenPalette:
		s.palette.Open()
		return KeyResult{Handled: true, Action: action}, nil
	case ActionEscape:
		switch {
		case s.palette.IsOpen():
			s.palette.Close()
		case s.notifications.IsOpen():
			s.notifications.Close()
		case s.settingsOpen:
			s.settingsOpen = false
		default:
			s.stage.Key("escape")
		}
		return KeyResult{Handled: true, Action: action}, nil
	case ActionNextDeckTab:
		tab, err := s.cycleDeckTab(1)
		return KeyResult{Handled: true, Action: action, Tab: tab}, err
	case ActionPrevDeckTab:
		tab, err := s.cycleDeckTab(-1)
		return KeyResult{Handled: true, Action: action, Tab: tab}, err
	case ActionToggleSidebar:
		_, err := s.ToggleSidebar()
		return KeyResult{Handled: true, Action: action}, err
	case ActionToggleUsage:
		_, err := s.ToggleUsage()
		return KeyResult{Handled: true, Action: action}, err
	case ActionOpenSettings:
		s.OpenSettings()
		return KeyResult{Handled: true, Action: action}, nil
	case ActionZoomIn:
		update, err := s.ZoomIn()
		return KeyResult{Handled: true, Action: action, Scale: update.UIScale}, err
	case ActionZoomOut:
		update, err := s.ZoomOut()
		return KeyResult{Handled: true, Action: action, Scale: update.UIScale}, err
	case ActionZoomReset:
		update, err := s.ZoomReset()
		return KeyResult{Handled: true, Action: action, Scale: update.UIScale}, err
	case ActionOpenOnboarding:
		s.OpenOnboarding()
		return KeyResult{Handled: true, Action: action}, nil
	case ActionToggleNotifications:
		s.ToggleNotifications()
		return KeyResult{Handled: true, Action: action}, nil
	case ActionStageHexMap:
		if err := s.SetStageView(stage.ViewHexMap); err != nil {
			return KeyResult{Handled: true, Action: action}, err
		}
		return KeyResult{Handled: true, Action: action, View: string(stage.ViewHexMap)}, nil
	case ActionStageKanban:
		if err := s.SetStageView(stage.ViewKanban); err != nil {
			return KeyResult{Handled: true, Action: action}, err
		}
		return KeyResult{Handled: true, Action: action, View: string(stage.ViewKanban)}, nil
	case ActionStageConversation:
		if err := s.SetStageView(stage.ViewConversation); err != nil {
			return KeyResult{Handled: true, Action: action}, err
		}
		return KeyResult{Handled: true, Action: action, View: string(stage.ViewConversation)}, nil
	}
	surfaceID, ok := surfaceByAction[action]
	if !ok {
		return KeyResult{}, fmt.Errorf("app: unknown shortcut action %q", action)
	}
	tab, err := s.deck.OpenSurface(surfaceID)
	if err != nil {
		return KeyResult{Handled: true, Action: action}, err
	}
	return KeyResult{Handled: true, Action: action, Tab: tab.ID}, nil
}

// cycleDeckTab moves the active tab delta positions with wrap-around.
func (s *Shell) cycleDeckTab(delta int) (deck.TabID, error) {
	tabs := s.deck.Tabs()
	if len(tabs) == 0 {
		return s.deck.Active(), nil
	}
	active := s.deck.Active()
	index := 0
	for i, tab := range tabs {
		if tab.ID == active {
			index = i
			break
		}
	}
	next := ((index+delta)%len(tabs) + len(tabs)) % len(tabs)
	if err := s.deck.Activate(tabs[next].ID); err != nil {
		return active, err
	}
	return tabs[next].ID, nil
}
