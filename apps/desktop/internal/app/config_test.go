package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
)

// writeTestLocalePack writes a minimal standalone language pack under
// localesDir/<dir>/.
func writeTestLocalePack(t *testing.T, localesDir, dir, locale, nativeLabel, englishName, messages string) {
	t.Helper()
	packDir := filepath.Join(localesDir, dir)
	if err := os.MkdirAll(packDir, 0o755); err != nil {
		t.Fatalf("mkdir locale pack: %v", err)
	}
	manifest := `{
  "id": "com.example.` + locale + `",
  "locale": "` + locale + `",
  "nativeLabel": "` + nativeLabel + `",
  "englishName": "` + englishName + `",
  "aliases": ["` + locale + `-xx"],
  "fallback": "en",
  "version": "1.0.0",
  "maintainers": ["Test Maintainer"],
  "messages": "messages.json"
}`
	if err := os.WriteFile(filepath.Join(packDir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "messages.json"), []byte(messages), 0o644); err != nil {
		t.Fatalf("write messages: %v", err)
	}
}

// TestNormalizeUserAvatarKeepsOnlyPathsInsideTheSettingsFolder proves a stored
// avatar reference can never name a picture outside the folder of the settings
// file, and that the settings file of an older build keeps loading without one.
func TestNormalizeUserAvatarKeepsOnlyPathsInsideTheSettingsFolder(t *testing.T) {
	cases := map[string]string{
		"":                        "",
		"   ":                     "",
		".":                       "",
		"avatars/user-avatar.png": "avatars/user-avatar.png",
		"  avatars//user.png  ":   "avatars/user.png",
		"../user.png":             "",
		"avatars/../../user.png":  "",
		"/etc/passwd":             "",
		"C:" + string(os.PathSeparator) + "Users" + string(os.PathSeparator) + "me.png": "",
	}
	for input, want := range cases {
		if got := normalizeUserAvatar(input); got != want {
			t.Errorf("normalizeUserAvatar(%q) = %q, want %q", input, got, want)
		}
	}
	cfg := SettingsConfig{UserAvatar: "  avatars/user-avatar.png "}.normalize()
	if cfg.UserAvatar != "avatars/user-avatar.png" {
		t.Errorf("normalized UserAvatar = %q, want the avatar inside the settings folder", cfg.UserAvatar)
	}

	settingsPath := filepath.FromSlash("/data/honeycomb/studio.json")
	want := filepath.Join(filepath.FromSlash("/data/honeycomb"), "avatars", "user-avatar.png")
	if got := UserAvatarPath(settingsPath, "avatars/user-avatar.png"); got != want {
		t.Errorf("UserAvatarPath = %q, want %q", got, want)
	}
	if got := UserAvatarPath(settingsPath, ""); got != "" {
		t.Errorf("UserAvatarPath without an avatar = %q, want empty", got)
	}
	if got := UserAvatarPath("", "avatars/user-avatar.png"); got != "" {
		t.Errorf("UserAvatarPath without a settings file = %q, want empty", got)
	}
	if got := UserAvatarPath(settingsPath, "../elsewhere.png"); got != "" {
		t.Errorf("UserAvatarPath outside the settings folder = %q, want empty", got)
	}
}

// TestSettingsFileWithoutAvatarStillLoads proves a settings file written before
// the avatar existed loads as it always did, and re-saving it keeps the avatar
// field out of the file while no avatar is chosen.
func TestSettingsFileWithoutAvatarStillLoads(t *testing.T) {
	path := writeConfigFile(t, `{
  "version": 1,
  "layout": {"windowWidth": 1440, "windowHeight": 900, "sidebarWidth": 248, "deckWidth": 480, "stageView": "hexmap"},
  "settings": {
    "themeId": "", "uiScale": 1.1, "uiFontFamily": "Inter",
    "codeFontFamily": "SF Mono", "terminalFontFamily": "Menlo",
    "uiFontSize": 14, "codeFontSize": 13, "terminalFontSize": 13,
    "backgroundRun": false, "onboardingCompleted": true, "locale": "en"
  }
}`)
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig of a settings file without an avatar failed: %v", err)
	}
	if cfg.Settings.UserAvatar != "" {
		t.Fatalf("UserAvatar = %q, want none on a settings file that never had one", cfg.Settings.UserAvatar)
	}
	if cfg.Settings.CodeFontFamily != "SF Mono" || cfg.Settings.UIFontSize != 14 {
		t.Fatalf("the rest of the settings did not survive: %+v", cfg.Settings)
	}
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved settings: %v", err)
	}
	if strings.Contains(string(raw), "userAvatar") {
		t.Errorf("a settings file with no avatar must not carry an empty avatar field: %s", raw)
	}
	cropped := cfg
	cropped.Settings.UserAvatar = "avatars/user-avatar.png"
	if err := SaveConfig(path, cropped); err != nil {
		t.Fatalf("SaveConfig with an avatar: %v", err)
	}
	reloaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig of a settings file with an avatar failed: %v", err)
	}
	if reloaded.Settings.UserAvatar != "avatars/user-avatar.png" {
		t.Errorf("UserAvatar after a round trip = %q, want the stored reference", reloaded.Settings.UserAvatar)
	}
}

func TestLocaleScanOptions(t *testing.T) {
	// Derived directories follow the host separator, so build the expectations
	// the same way the product code does instead of hardcoding slashes.
	wantLocales := filepath.FromSlash("/data/honeycomb/locales")
	wantPlugins := filepath.FromSlash("/data/honeycomb/plugins")
	derived := LocaleScanOptions("/data/honeycomb/studio.json", "", "")
	if derived.LocalesDir != wantLocales {
		t.Errorf("LocalesDir = %q, want %q", derived.LocalesDir, wantLocales)
	}
	if derived.PluginsDir != wantPlugins {
		t.Errorf("PluginsDir = %q, want %q", derived.PluginsDir, wantPlugins)
	}
	partial := LocaleScanOptions("/data/honeycomb/studio.json", "/custom/locales", "")
	if partial.LocalesDir != "/custom/locales" || partial.PluginsDir != wantPlugins {
		t.Errorf("partial overrides = %+v", partial)
	}
	explicit := LocaleScanOptions("/data/honeycomb/studio.json", "/a/locales", "/b/plugins")
	if explicit.LocalesDir != "/a/locales" || explicit.PluginsDir != "/b/plugins" {
		t.Errorf("explicit overrides = %+v", explicit)
	}
	empty := LocaleScanOptions("", "", "")
	if empty.LocalesDir != "" || empty.PluginsDir != "" {
		t.Errorf("empty scan options = %+v", empty)
	}
	if got := LocaleScanOptions("", "/a/locales", ""); got.LocalesDir != "/a/locales" || got.PluginsDir != "" {
		t.Errorf("explicit without config path = %+v", got)
	}
}

func TestNormalizeLocaleUsesLoadedLanguagePlugins(t *testing.T) {
	t.Cleanup(func() {
		if _, err := i18n.LoadExternal(i18n.ScanOptions{}); err != nil {
			t.Errorf("restore default registry: %v", err)
		}
	})
	localesDir := filepath.Join(t.TempDir(), "locales")
	writeTestLocalePack(t, localesDir, "ko", "ko", "한국어", "Korean", `{"Settings": "설정"}`)
	if _, err := i18n.LoadExternal(i18n.ScanOptions{LocalesDir: localesDir}); err != nil {
		t.Fatalf("LoadExternal: %v", err)
	}
	if got := normalizeLocale("ko-KR"); got != "ko" {
		t.Fatalf("normalizeLocale(ko-KR) = %q, want ko", got)
	}
	cfg := SettingsConfig{Locale: "ko"}.normalize()
	if cfg.Locale != "ko" {
		t.Fatalf("normalized Locale = %q, want ko", cfg.Locale)
	}

	path := filepath.Join(t.TempDir(), "studio.json")
	if err := SaveConfig(path, Config{Settings: cfg}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if loaded.Settings.Locale != "ko" {
		t.Fatalf("loaded Locale = %q, want ko", loaded.Settings.Locale)
	}

	// Once the pack disappears the saved code folds back to English.
	if _, err := i18n.LoadExternal(i18n.ScanOptions{}); err != nil {
		t.Fatalf("reload without packs: %v", err)
	}
	if got := normalizeLocale("ko"); got != "en" {
		t.Fatalf("normalizeLocale(ko) without pack = %q, want en", got)
	}
}
