package app

import (
	"errors"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
)

// pluginViewFor finds one row of the plugin manager list.
func pluginViewFor(t *testing.T, shell *Shell, id string) PluginView {
	t.Helper()
	for _, view := range shell.Settings().Plugins() {
		if view.ID == id {
			return view
		}
	}
	t.Fatalf("the plugin manager has no row for %q", id)
	return PluginView{}
}

func TestSettingsListsPresetsBeforeScannedThemes(t *testing.T) {
	shell := newTestShell(t)
	options := shell.Settings().Themes()
	if len(options) < 3 {
		t.Fatalf("the theme list holds %d entries, want the presets plus the scanned theme", len(options))
	}
	if options[0].Source != theme.SourcePreset {
		t.Fatalf("the first theme must be a built-in preset, got %q", options[0].Source)
	}
	if options[0].ID != theme.PresetMidnightPlumDarkID {
		t.Fatalf("the first theme = %q, want %q", options[0].ID, theme.PresetMidnightPlumDarkID)
	}
	scanned := -1
	preset := -1
	for i, option := range options {
		if option.Source == theme.SourceCustom && scanned < 0 {
			scanned = i
		}
		if option.Source == theme.SourcePreset && preset < 0 {
			preset = i
		}
		if option.Active {
			if option.ID != shell.Settings().ActiveTheme().ID {
				t.Fatalf("theme %q is flagged active but the controller reports %q", option.ID, shell.Settings().ActiveTheme().ID)
			}
		}
	}
	if scanned < 0 || preset < 0 {
		t.Fatalf("the theme list must contain both presets (%d) and scanned themes (%d)", preset, scanned)
	}
	if preset > scanned {
		t.Fatal("built-in presets must be listed before scanned themes")
	}
}

func TestSettingsHotSwitchKeepsFourPanesInStep(t *testing.T) {
	shell := newTestShell(t)
	before := shell.ThemeGeneration()
	update, err := shell.Settings().SelectTheme(theme.PresetDaylightHoneycombID)
	if err != nil {
		t.Fatalf("SelectTheme failed: %v", err)
	}
	if update.Generation <= before {
		t.Fatalf("theme generation = %d, want it to advance past %d", update.Generation, before)
	}
	if update.Palette == nil || update.Palette.AccentHoney == "" {
		t.Fatalf("the theme update carries no palette: %+v", update)
	}
	if shell.ActivePalette() != update.Palette {
		t.Fatal("the shell must repaint with the palette the settings window published")
	}
	if shell.Deck().Editor().Highlighter().Rules() == nil {
		t.Fatal("the deck editor must keep its token rules after a hot switch")
	}
}

func TestSettingsPluginManagerSummarizesMinimalPermissions(t *testing.T) {
	shell := newTestShell(t)
	notes := pluginViewFor(t, shell, "board-notes")
	if !notes.Enabled {
		t.Fatal("an installed plugin starts enabled")
	}
	if notes.Trusted {
		t.Fatal("a plugin starts untrusted until the user confirms workspace trust")
	}
	if !notes.Permissions.Minimal || notes.Permissions.RequiresTrust {
		t.Fatalf("a UI-only plugin must be minimal and need no trust: %+v", notes.Permissions)
	}
	if notes.Permissions.Total != 2 {
		t.Fatalf("board-notes permission total = %d, want 2", notes.Permissions.Total)
	}
	if notes.Channels != 1 || notes.Surfaces != 1 || notes.UsageActions != 1 || notes.Commands != 1 {
		t.Fatalf("board-notes contributions = %+v", notes)
	}
	for _, group := range notes.Permissions.Groups {
		if group.Class == PermissionWorkspace && len(group.Items) != 0 {
			t.Fatalf("a UI-only plugin must request no workspace permissions, got %v", group.Items)
		}
	}

	deploy := pluginViewFor(t, shell, "deploy-bridge")
	if !deploy.Permissions.RequiresTrust {
		t.Fatal("a plugin with workspace and network permissions must require trust")
	}
	if deploy.Permissions.Minimal {
		t.Fatal("a plugin with workspace and network permissions is not minimal")
	}
	if deploy.Permissions.Total != 4 {
		t.Fatalf("deploy-bridge permission total = %d, want 4", deploy.Permissions.Total)
	}
	workspaceItems := []string{}
	for _, group := range deploy.Permissions.Groups {
		if group.Class == PermissionWorkspace {
			workspaceItems = group.Items
		}
	}
	if len(workspaceItems) != 2 || workspaceItems[0] != "read-worktree" || workspaceItems[1] != "write-dist" {
		t.Fatalf("workspace permissions must be listed in sorted order, got %v", workspaceItems)
	}
}

func TestSettingsPluginEnableNeedsWorkspaceTrust(t *testing.T) {
	shell := newTestShell(t)
	settings := shell.Settings()
	if err := settings.SetPluginEnabled("deploy-bridge", false); err != nil {
		t.Fatalf("disabling a trusted-needing plugin must always be allowed: %v", err)
	}
	if err := settings.SetPluginEnabled("deploy-bridge", true); !errors.Is(err, ErrPluginNotTrusted) {
		t.Fatalf("enabling an untrusted plugin returned %v, want %v", err, ErrPluginNotTrusted)
	}
	if pluginViewFor(t, shell, "deploy-bridge").Enabled {
		t.Fatal("a rejected enable must leave the plugin disabled")
	}
	if err := settings.TrustPlugin("deploy-bridge"); err != nil {
		t.Fatalf("TrustPlugin failed: %v", err)
	}
	if err := settings.SetPluginEnabled("deploy-bridge", true); err != nil {
		t.Fatalf("enabling a trusted plugin failed: %v", err)
	}
	if !pluginViewFor(t, shell, "deploy-bridge").Enabled {
		t.Fatal("the plugin must be enabled after the trust confirmation")
	}
	if err := settings.SetPluginEnabled("ghost-plugin", true); !errors.Is(err, ErrUnknownPlugin) {
		t.Fatalf("an unknown plugin returned %v, want %v", err, ErrUnknownPlugin)
	}
	if err := settings.TrustPlugin("ghost-plugin"); !errors.Is(err, ErrUnknownPlugin) {
		t.Fatalf("trusting an unknown plugin returned %v, want %v", err, ErrUnknownPlugin)
	}
}

func TestSettingsPluginStateSurvivesRestart(t *testing.T) {
	shell := newTestShell(t)
	if err := shell.Settings().SetPluginEnabled("board-notes", false); err != nil {
		t.Fatalf("disabling board-notes failed: %v", err)
	}
	if err := shell.Settings().TrustPlugin("deploy-bridge"); err != nil {
		t.Fatalf("TrustPlugin failed: %v", err)
	}
	if err := shell.Shutdown(); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	reopened, err := NewShell(testShellOptionsFrom(t, shell.ConfigPath()))
	if err != nil {
		t.Fatalf("reopen NewShell failed: %v", err)
	}
	if pluginViewFor(t, reopened, "board-notes").Enabled {
		t.Fatal("a disabled plugin must stay disabled across a restart")
	}
	if !pluginViewFor(t, reopened, "deploy-bridge").Trusted {
		t.Fatal("a workspace trust confirmation must persist")
	}
	if _, ok := reopened.Index().Lookup("plugin:board-notes:notes.open"); ok {
		t.Fatal("a disabled plugin must not contribute commands to the palette")
	}
	if _, ok := reopened.Index().Lookup("plugin:deploy-bridge:deploy.now"); !ok {
		t.Fatal("an enabled plugin must still contribute its commands")
	}
	for _, manifest := range reopened.Settings().EnabledPlugins() {
		if manifest.ID == "board-notes" {
			t.Fatal("EnabledPlugins must skip the disabled plugin")
		}
	}
}

func TestSettingsUninstallDropsThePluginRow(t *testing.T) {
	shell := newTestShell(t)
	before := len(shell.Settings().Plugins())
	if err := shell.Settings().UninstallPlugin("board-notes"); err != nil {
		t.Fatalf("UninstallPlugin failed: %v", err)
	}
	if got := len(shell.Settings().Plugins()); got != before-1 {
		t.Fatalf("the plugin list holds %d rows, want %d", got, before-1)
	}
	for _, view := range shell.Settings().Plugins() {
		if view.ID == "board-notes" {
			t.Fatal("the uninstalled plugin must disappear from the list")
		}
	}
	if err := shell.Settings().UninstallPlugin("board-notes"); !errors.Is(err, ErrUnknownPlugin) {
		t.Fatalf("uninstalling twice returned %v, want %v", err, ErrUnknownPlugin)
	}
	if err := shell.Settings().SetPluginEnabled("deploy-bridge", false); err != nil {
		t.Fatalf("the index must stay usable after an uninstall: %v", err)
	}
}

func TestNewSettingsControllerRejectsBadInputs(t *testing.T) {
	registry, err := theme.NewRegistry(theme.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry failed: %v", err)
	}
	if _, err := NewSettingsController(nil, nil, SettingsConfig{}, fixedClock); err == nil {
		t.Fatal("a nil registry must be rejected")
	}
	duplicate := testPlugins()
	if _, err := NewSettingsController(registry, duplicate, SettingsConfig{}, fixedClock); err != nil {
		t.Fatalf("a valid plugin list must be accepted: %v", err)
	}
	if _, err := NewSettingsController(registry, append(duplicate, duplicate[0]), SettingsConfig{}, fixedClock); err == nil {
		t.Fatal("a duplicate plugin id must be rejected")
	}
	if _, err := NewSettingsController(registry, nil, SettingsConfig{ThemeID: "no-such-theme"}, fixedClock); err == nil {
		t.Fatal("an unknown persisted theme must be rejected")
	}
}
