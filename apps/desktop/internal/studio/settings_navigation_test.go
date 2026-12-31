package studio

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSettingsSearchRoutesAndThemeGallery(t *testing.T) {
	m, tt := newTestWindow(t)
	tt.Frame()
	press(t, tt, "Settings")
	press(t, tt, "Search settings")
	tt.Type("Colour")
	tt.Frame()
	press(t, tt, "Find settings: Colour theme")
	if _, ok := tt.Find("Theme Midnight Plum Dark"); !ok {
		t.Fatal("theme gallery not found")
	}
	press(t, tt, "Theme Daylight Honeycomb")
	if got := m.shell.Settings().ActiveTheme().Name; got != "Daylight Honeycomb" {
		t.Fatalf("selected theme = %q", got)
	}
	press(t, tt, "Search settings")
	tt.Type("Swarm")
	tt.Frame()
	press(t, tt, "Find settings: Swarm concurrency")
	if _, ok := tt.Find("Settings page agents"); !ok || !m.sectionIs("Swarm concurrency") {
		t.Fatal("agent settings not opened")
	}
}

func TestSettingsKeyboardSearchAndEditorDismissal(t *testing.T) {
	m, tt := newTestWindow(t)
	press(t, tt, "Settings")
	key(tt, ui.KeySlash)
	if _, ok := tt.Find("Settings query"); !ok {
		t.Fatal("slash did not open settings search")
	}
	tt.Type("API Keys")
	tt.Frame()
	key(tt, ui.KeyEnter)
	if _, ok := tt.Find("API key base URL"); !ok {
		t.Fatal("search did not open the API key form")
	}
	if err := tt.Focus("API key base URL"); err != nil {
		t.Fatal(err)
	}
	key(tt, ui.KeySlash)
	if m.settingsNav.searching.Peek() {
		t.Fatal("slash in URL opened search")
	}
	key(tt, ui.KeyEscape)
	if m.settingsNav.linking.Peek() || !m.shell.SettingsOpen() {
		t.Fatal("Escape must close only the account editor")
	}
	press(t, tt, "Open settings profile")
	if _, ok := tt.Find("Choose avatar"); !ok {
		t.Fatal("profile shortcut did not open avatar controls")
	}
}

func TestSettingsAgentFilter(t *testing.T) {
	m, tt := liveRegistryModel(t)
	press(t, tt, "Settings")
	press(t, tt, "Open the Agents settings page")
	press(t, tt, "Filter agents: Installed")
	if m.settingsNav.filter.Peek() != "Installed" {
		t.Fatal("filter did not change")
	}
	press(t, tt, "Filter agents")
	tt.Type("nonexistent-agent-42")
	tt.Frame()
	if !tt.HasText("No matching agents") {
		t.Fatal("missing empty state")
	}
}
