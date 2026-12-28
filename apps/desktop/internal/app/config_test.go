package app

import (
	"os"
	"path/filepath"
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
