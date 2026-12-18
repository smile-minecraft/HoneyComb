package app

import (
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// Platform identifies the host windowing system.
type Platform string

// Supported host platforms.
const (
	PlatformMacOS   Platform = "macos"
	PlatformWindows Platform = "windows"
	PlatformLinux   Platform = "linux"
)

// DetectPlatform maps a GOOS value onto a host platform.
func DetectPlatform(goos string) Platform {
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "darwin", "ios":
		return PlatformMacOS
	case "windows":
		return PlatformWindows
	default:
		return PlatformLinux
	}
}

// MenuItem is one entry of the system menu bar or of the tray menu. The same
// entry type drives the macOS menu bar and the Windows and Linux tray, so both
// surfaces always offer the same actions.
type MenuItem struct {
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	Shortcut  string     `json:"shortcut,omitempty"`
	Action    string     `json:"action,omitempty"`
	Enabled   bool       `json:"enabled"`
	Checked   bool       `json:"checked,omitempty"`
	Separator bool       `json:"separator,omitempty"`
	Submenu   []MenuItem `json:"submenu,omitempty"`
}

// TrayModel is the system tray presentation of the Studio shell.
type TrayModel struct {
	Tooltip       string     `json:"tooltip"`
	ActiveBees    int        `json:"activeBees"`
	PendingReview int        `json:"pendingReview"`
	HasAlert      bool       `json:"hasAlert"`
	Badge         string     `json:"badge,omitempty"`
	Items         []MenuItem `json:"items"`
}

// SystemMenuModel is the unified menu model of the desktop shell: the macOS
// menu bar plus the Windows and Linux tray, both rendered from one state.
type SystemMenuModel struct {
	Platform Platform   `json:"platform"`
	MenuBar  []MenuItem `json:"menuBar"`
	Tray     TrayModel  `json:"tray"`
}

// MenuState is the shell state the menu and tray are rendered from.
type MenuState struct {
	Platform          Platform `json:"platform"`
	ActiveBees        int      `json:"activeBees"`
	PendingReview     int      `json:"pendingReview"`
	Unread            int64    `json:"unread"`
	HasAlert          bool     `json:"hasAlert"`
	ThemeName         string   `json:"themeName"`
	StageView         string   `json:"stageView"`
	PaletteOpen       bool     `json:"paletteOpen"`
	NotificationsOpen bool     `json:"notificationsOpen"`
	PluginCount       int      `json:"pluginCount"`
	DeckWidth         int      `json:"deckWidth"`
}

// item is a small helper that builds an enabled menu entry.
func item(id, title, shortcut, action string) MenuItem {
	return MenuItem{ID: id, Title: title, Shortcut: shortcut, Action: action, Enabled: true}
}

// separator is a menu divider.
func separator() MenuItem { return MenuItem{Separator: true} }

// Lookup walks the menu bar and returns the item with the given id.
func (m SystemMenuModel) Lookup(id string) (MenuItem, bool) {
	return findMenuItem(m.MenuBar, id)
}

// findMenuItem searches a menu tree for an id.
func findMenuItem(items []MenuItem, id string) (MenuItem, bool) {
	for _, entry := range items {
		if entry.ID == id {
			return entry, true
		}
		if found, ok := findMenuItem(entry.Submenu, id); ok {
			return found, true
		}
	}
	return MenuItem{}, false
}

// BuildSystemMenu renders the menu bar and the tray from the shell state.
func BuildSystemMenu(state MenuState) SystemMenuModel {
	platform := state.Platform
	if platform == "" {
		platform = PlatformLinux
	}
	bees := state.ActiveBees
	if bees < 0 {
		bees = 0
	}
	pending := state.PendingReview
	if pending < 0 {
		pending = 0
	}
	badge := ""
	switch {
	case state.Unread > 0:
		badge = fmt.Sprintf("%d", state.Unread)
	case pending > 0:
		badge = fmt.Sprintf("%d", pending)
	}
	notificationsTitle := "Notification center"
	if state.Unread > 0 {
		notificationsTitle = fmt.Sprintf("Notification center (%d unread)", state.Unread)
	}
	themeName := strings.TrimSpace(state.ThemeName)
	if themeName == "" {
		themeName = "Theme"
	}
	surfaces := []MenuItem{
		item("surface.browser", "Browser", "B", ActionOpenBrowser),
		item("surface.terminal", "Terminal", "T", ActionOpenTerminal),
		item("surface.files", "Files", "F", ActionOpenFiles),
		item("surface.diff", "Diff", "D", ActionOpenDiff),
		item("surface.pullRequest", "Pull Request", "P", ActionOpenPullRequest),
		item("surface.linkedItems", "Linked Items", "L", ActionOpenLinkedItems),
		item("surface.device", "Device", "M", ActionOpenDevice),
		item("surface.sideChat", "Side Chat", "S", ActionOpenSideChat),
	}
	stageItems := []MenuItem{
		{ID: "stage.hexMap", Title: "Hex Map", Shortcut: "1", Action: ActionStageHexMap, Enabled: true, Checked: state.StageView == string(stage.ViewHexMap)},
		{ID: "stage.kanban", Title: "Kanban", Shortcut: "2", Action: ActionStageKanban, Enabled: true, Checked: state.StageView == string(stage.ViewKanban)},
		{ID: "stage.conversation", Title: "Conversation", Shortcut: "3", Action: ActionStageConversation, Enabled: true, Checked: state.StageView == string(stage.ViewConversation)},
	}
	menuBar := []MenuItem{
		{
			ID: "menu.app", Title: "HoneyComb Studio", Enabled: true,
			Submenu: []MenuItem{
				item("app.settings", "Settings...", "Cmd/Ctrl+,", ActionOpenSettings),
				separator(),
				item("app.quit", "Quit HoneyComb Studio", "Cmd/Ctrl+Q", "shell.quit"),
			},
		},
		{
			ID: "menu.view", Title: "View", Enabled: true,
			Submenu: []MenuItem{
				{ID: "view.sidebar", Title: "Sidebar", Shortcut: "Cmd/Ctrl+B", Action: ActionToggleSidebar, Enabled: true},
				{ID: "view.usage", Title: "Usage drawer", Shortcut: "Cmd/Ctrl+J", Action: ActionToggleUsage, Enabled: true},
				separator(),
				item("view.palette", "Command Palette", "Cmd/Ctrl+K", ActionOpenPalette),
				item("view.notifications", notificationsTitle, "Cmd/Ctrl+Shift+N", ActionToggleNotifications),
			},
		},
		{ID: "menu.stage", Title: "Stage", Enabled: true, Submenu: stageItems},
		{ID: "menu.surfaces", Title: "Surfaces", Enabled: true, Submenu: surfaces},
		{
			ID: "menu.theme", Title: "Theme", Enabled: true,
			Submenu: []MenuItem{
				{ID: "theme.current", Title: themeName, Enabled: false},
				separator(),
				item("theme.settings", "Change theme...", "", ActionOpenSettings),
			},
		},
	}
	tooltip := fmt.Sprintf("HoneyComb Studio - %d active bees, %d pending review", bees, pending)
	if state.Unread > 0 {
		tooltip = fmt.Sprintf("%s, %d unread", tooltip, state.Unread)
	}
	trayItems := []MenuItem{
		{ID: "tray.status", Title: fmt.Sprintf("%d active bees", bees), Enabled: false},
		{ID: "tray.review", Title: fmt.Sprintf("%d pending review", pending), Enabled: false},
		separator(),
		item("tray.palette", "Command Palette", "Cmd/Ctrl+K", ActionOpenPalette),
		item("tray.notifications", notificationsTitle, "Cmd/Ctrl+Shift+N", ActionToggleNotifications),
		{ID: "tray.surfaces", Title: "Surfaces", Enabled: true, Submenu: surfaces},
		{ID: "tray.stage", Title: "Stage", Enabled: true, Submenu: stageItems},
		separator(),
		item("tray.settings", "Settings...", "Cmd/Ctrl+,", ActionOpenSettings),
		item("tray.quit", "Quit HoneyComb Studio", "Cmd/Ctrl+Q", "shell.quit"),
	}
	return SystemMenuModel{
		Platform: platform,
		MenuBar:  menuBar,
		Tray: TrayModel{
			Tooltip:       tooltip,
			ActiveBees:    bees,
			PendingReview: pending,
			HasAlert:      state.HasAlert || state.Unread > 0 || pending > 0,
			Badge:         badge,
			Items:         trayItems,
		},
	}
}
