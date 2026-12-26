package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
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

func TestShellLoadsExternalLanguagePacks(t *testing.T) {
	t.Cleanup(func() {
		if _, err := i18n.LoadExternal(i18n.ScanOptions{}); err != nil {
			t.Errorf("restore default registry: %v", err)
		}
	})
	root := t.TempDir()
	localesDir := filepath.Join(root, "locales")
	writeTestLocalePack(t, localesDir, "ko", "ko", "한국어", "Korean", `{"Settings": "설정"}`)
	opts := testShellOptions(t)
	opts.ConfigPath = filepath.Join(root, "studio.json")
	shell, err := NewShell(opts)
	if err != nil {
		t.Fatalf("NewShell failed: %v", err)
	}

	plugins := shell.LocalePlugins()
	found := false
	for _, plugin := range plugins {
		if plugin.Code == i18n.Locale("ko") {
			found = true
			if plugin.Source != i18n.SourceLocalDir {
				t.Errorf("ko source = %q, want %q", plugin.Source, i18n.SourceLocalDir)
			}
		}
	}
	if !found {
		t.Fatalf("LocalePlugins() = %+v, want ko from the derived locales folder", plugins)
	}

	update, err := shell.SetLocale("ko-KR")
	if err != nil {
		t.Fatalf("SetLocale(ko-KR): %v", err)
	}
	if update.Locale != "ko" || shell.Locale() != "ko" {
		t.Fatalf("SetLocale(ko-KR) = %q, shell.Locale() = %q, want ko", update.Locale, shell.Locale())
	}
	if got := i18n.T(i18n.Locale("ko"), "Settings"); got != "설정" {
		t.Errorf("T(ko, Settings) = %q, want 설정", got)
	}
	persisted, err := LoadConfig(shell.ConfigPath())
	if err != nil {
		t.Fatalf("LoadConfig after SetLocale: %v", err)
	}
	if persisted.Settings.Locale != "ko" {
		t.Fatalf("persisted Locale = %q, want ko", persisted.Settings.Locale)
	}

	// A restart keeps the external locale because packs load before config.
	restarted, err := NewShell(opts)
	if err != nil {
		t.Fatalf("NewShell restart: %v", err)
	}
	if restarted.Locale() != "ko" {
		t.Fatalf("restarted Locale() = %q, want ko", restarted.Locale())
	}
}

func TestShellLoadsPluginContributedLocales(t *testing.T) {
	t.Cleanup(func() {
		if _, err := i18n.LoadExternal(i18n.ScanOptions{}); err != nil {
			t.Errorf("restore default registry: %v", err)
		}
	})
	root := t.TempDir()
	pluginDir := filepath.Join(root, "plugins", "fr-pack")
	if err := os.MkdirAll(filepath.Join(pluginDir, "locales"), 0o755); err != nil {
		t.Fatalf("mkdir plugin: %v", err)
	}
	manifest := `{
  "id": "com.example.fr-pack",
  "name": "French Locale Pack",
  "version": "1.4.0",
  "runtime": "sobek",
  "entry": "main.js",
  "contributes": {
    "locales": [
      {
        "id": "com.example.fr-pack.fr",
        "locale": "fr",
        "nativeLabel": "Français",
        "englishName": "French",
        "aliases": ["fr-fr"],
        "fallback": "en",
        "path": "locales/fr.json"
      }
    ]
  }
}`
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write plugin manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "locales", "fr.json"), []byte(`{"Settings": "Paramètres"}`), 0o644); err != nil {
		t.Fatalf("write fr messages: %v", err)
	}
	opts := testShellOptions(t)
	opts.ConfigPath = filepath.Join(root, "studio.json")
	shell, err := NewShell(opts)
	if err != nil {
		t.Fatalf("NewShell failed: %v", err)
	}
	var fr []i18n.LanguagePlugin
	for _, plugin := range shell.LocalePlugins() {
		if plugin.Code == i18n.Locale("fr") {
			fr = append(fr, plugin)
		}
	}
	if len(fr) != 1 {
		t.Fatalf("locale plugins for fr = %+v, want exactly one", fr)
	}
	if fr[0].Source != i18n.SourcePlugin || fr[0].Version != "1.4.0" {
		t.Errorf("fr plugin = %+v", fr[0])
	}
	if _, err := shell.SetLocale("fr"); err != nil {
		t.Fatalf("SetLocale(fr): %v", err)
	}
	if shell.Locale() != "fr" {
		t.Fatalf("Locale() = %q, want fr", shell.Locale())
	}
}

func TestShellReloadLocalesPicksUpAndDropsPacks(t *testing.T) {
	t.Cleanup(func() {
		if _, err := i18n.LoadExternal(i18n.ScanOptions{}); err != nil {
			t.Errorf("restore default registry: %v", err)
		}
	})
	root := t.TempDir()
	localesDir := filepath.Join(root, "locales")
	if err := os.MkdirAll(localesDir, 0o755); err != nil {
		t.Fatalf("mkdir locales: %v", err)
	}
	opts := testShellOptions(t)
	opts.ConfigPath = filepath.Join(root, "studio.json")
	shell, err := NewShell(opts)
	if err != nil {
		t.Fatalf("NewShell failed: %v", err)
	}
	builtins, err := shell.ReloadLocales()
	if err != nil {
		t.Fatalf("ReloadLocales empty: %v", err)
	}
	if len(builtins) != 4 {
		t.Fatalf("built-in language plugins = %d, want 4", len(builtins))
	}

	writeTestLocalePack(t, localesDir, "ko", "ko", "한국어", "Korean", `{"Settings": "설정"}`)
	reloaded, err := shell.ReloadLocales()
	if err != nil {
		t.Fatalf("ReloadLocales with ko: %v", err)
	}
	if len(reloaded) != 5 {
		t.Fatalf("reloaded language plugins = %d, want 5", len(reloaded))
	}
	if _, err := shell.SetLocale("ko"); err != nil {
		t.Fatalf("SetLocale(ko): %v", err)
	}

	// Removing the pack makes the active external locale fall back to English.
	if err := os.RemoveAll(filepath.Join(localesDir, "ko")); err != nil {
		t.Fatalf("remove ko pack: %v", err)
	}
	dropped, err := shell.ReloadLocales()
	if err != nil {
		t.Fatalf("ReloadLocales after removal: %v", err)
	}
	if len(dropped) != 4 {
		t.Fatalf("language plugins after removal = %d, want 4", len(dropped))
	}
	if shell.Locale() != "en" {
		t.Fatalf("Locale() after removing pack = %q, want en", shell.Locale())
	}
	persisted, err := LoadConfig(shell.ConfigPath())
	if err != nil {
		t.Fatalf("LoadConfig after reload: %v", err)
	}
	if persisted.Settings.Locale != "en" {
		t.Fatalf("persisted Locale after removal = %q, want en", persisted.Settings.Locale)
	}
}

func TestSettingsControllerReloadLocalesNotifiesFallback(t *testing.T) {
	t.Cleanup(func() {
		if _, err := i18n.LoadExternal(i18n.ScanOptions{}); err != nil {
			t.Errorf("restore default registry: %v", err)
		}
	})
	root := t.TempDir()
	localesDir := filepath.Join(root, "locales")
	writeTestLocalePack(t, localesDir, "ko", "ko", "한국어", "Korean", `{"Settings": "설정"}`)
	registry, err := theme.NewRegistry(theme.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry failed: %v", err)
	}
	controller, err := NewSettingsController(registry, nil, SettingsConfig{}, fixedClock)
	if err != nil {
		t.Fatalf("NewSettingsController failed: %v", err)
	}
	controller.localeScan = i18n.ScanOptions{LocalesDir: localesDir}
	if err := os.RemoveAll(localesDir); err != nil {
		t.Fatalf("remove locales: %v", err)
	}
	// A stale locale from an earlier scan normalizes to the default on reload.
	controller.appearance.locale = "ko"
	var updates []AppearanceUpdate
	controller.SubscribeAppearance(func(update AppearanceUpdate) {
		updates = append(updates, update)
	})
	plugins, err := controller.ReloadLocales()
	if err != nil {
		t.Fatalf("ReloadLocales failed: %v", err)
	}
	if len(plugins) != 4 {
		t.Fatalf("plugins = %d, want 4 built-ins", len(plugins))
	}
	if controller.Locale() != "en" {
		t.Fatalf("Locale() = %q, want en after stale pack removal", controller.Locale())
	}
	if len(updates) != 1 || updates[0].Locale != "en" {
		t.Fatalf("appearance updates = %+v, want one fallback update to en", updates)
	}
}
