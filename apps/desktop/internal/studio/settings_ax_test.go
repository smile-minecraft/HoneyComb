package studio

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
)

// TestDataDirectoryShowsOneSeparator proves the data directory the General page
// shows is the path the file system reads: a directory handed over with a
// repeated separator, the way a shell variable built from $TMPDIR is, is not
// shown with two slashes in a row.
func TestDataDirectoryShowsOneSeparator(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	tt.Frame()
	model.daemon.DataDir = "/Users/smile/Library//Application Support/honeycomb//data"
	model.openSettingsPage(settingsTabGeneral)
	tt.Frame()

	want := "/Users/smile/Library/Application Support/honeycomb/data"
	if got := model.DataDir(); got != want {
		t.Fatalf("DataDir() = %q, want %q", got, want)
	}
	if !tt.HasText(want) {
		t.Errorf("the General page does not show the cleaned data directory %q: %q", want, tt.Texts())
	}
	if tt.HasText("/Users/smile/Library//Application Support/honeycomb//data") {
		t.Errorf("the General page shows the data directory with a doubled slash: %q", tt.Texts())
	}
}

// TestSettingsTabsAreNamedInTheActiveLanguage proves the tabs of the settings
// page say what they open in the language the window runs in, including what
// assistive technology reads, so a zh-TW window never reads an English tab
// name.
func TestSettingsTabsAreNamedInTheActiveLanguage(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	model.setLocale(i18n.LocaleZhTW)
	model.openSettingsPage(settingsTabGeneral)
	tt.Frame()

	for _, page := range settingsPages {
		key := page.Label
		name := i18n.T(i18n.LocaleZhTW, key)
		if name == key {
			continue
		}
		if want := i18n.Tf(i18n.LocaleZhTW, "Open the %s settings page", name); !tt.HasText(want) {
			t.Errorf("the settings tab for %q is not named %q in zh-TW: %q", key, want, tt.Texts())
		}
		if tt.HasText("Open the " + key + " settings page") {
			t.Errorf("the settings tab for %q is still named in English: %q", key, tt.Texts())
		}
	}
	if got := i18n.T(i18n.LocaleZhTW, "Open the %s settings page"); got != "開啟 %s 設定頁" {
		t.Errorf("zh-TW tab name = %q, want %q", got, "開啟 %s 設定頁")
	}
}
