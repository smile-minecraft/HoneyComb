package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// settingsPath builds the settings file path of a fresh data directory.
func settingsPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), settingsFileName)
}

// TestLoadSettingsDefaults pins the default theme of a data directory that has
// never been configured.
func TestLoadSettingsDefaults(t *testing.T) {
	path := settingsPath(t)
	store, err := loadSettings(path)
	if err != nil {
		t.Fatalf("loadSettings() error = %v", err)
	}
	if got := store.Theme(); got != DefaultThemeID {
		t.Fatalf("Theme() = %q, want %q", got, DefaultThemeID)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("loadSettings() created %s, want it to stay untouched", path)
	}
}

// TestSettingsRoundTrip pins the persistence of the theme, including the
// owner-only permissions of the file.
func TestSettingsRoundTrip(t *testing.T) {
	path := settingsPath(t)
	store, err := loadSettings(path)
	if err != nil {
		t.Fatalf("loadSettings() error = %v", err)
	}
	if err := store.SetTheme("honeycomb-light"); err != nil {
		t.Fatalf("SetTheme() error = %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	// Windows synthesises file modes from the read-only bit only; the file
	// lives in the user's data directory, whose ACL grants other accounts no
	// access.
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("settings mode = %v, want 0600", perm)
		}
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("stat %s.tmp = %v, want no temporary file left behind", path, err)
	}

	reloaded, err := loadSettings(path)
	if err != nil {
		t.Fatalf("loadSettings() after reload error = %v", err)
	}
	if got := reloaded.Theme(); got != "honeycomb-light" {
		t.Fatalf("Theme() after reload = %q, want honeycomb-light", got)
	}
}

// TestSetThemeRefusesAnUnknownTheme proves the store keeps the previous theme.
func TestSetThemeRefusesAnUnknownTheme(t *testing.T) {
	store, err := loadSettings(settingsPath(t))
	if err != nil {
		t.Fatalf("loadSettings() error = %v", err)
	}
	if err := store.SetTheme("neon"); err == nil {
		t.Fatal("SetTheme(neon) succeeded, want a refusal")
	}
	if got := store.Theme(); got != DefaultThemeID {
		t.Fatalf("Theme() = %q, want the unchanged %q", got, DefaultThemeID)
	}
}

// TestCorruptSettingsFileIsReported proves a damaged file is surfaced instead of
// silently replaced by defaults.
func TestCorruptSettingsFileIsReported(t *testing.T) {
	path := settingsPath(t)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write settings: %v", err)
	}
	if _, err := loadSettings(path); err == nil {
		t.Fatal("loadSettings() of a corrupt file succeeded, want an error")
	}
}

// TestUnknownStoredThemeFallsBackToTheDefault pins the fallback of a theme the
// daemon no longer ships.
func TestUnknownStoredThemeFallsBackToTheDefault(t *testing.T) {
	path := settingsPath(t)
	raw := `{"theme":"neon"}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatalf("write settings: %v", err)
	}
	store, err := loadSettings(path)
	if err != nil {
		t.Fatalf("loadSettings() error = %v", err)
	}
	if got := store.Theme(); got != DefaultThemeID {
		t.Fatalf("Theme() = %q, want the default %q", got, DefaultThemeID)
	}
}

// TestRemoteGatewaySettingsAreOffByDefaultAndStored pins the persisted switch of
// the listener of paired devices: off until someone sets it, the default address
// when none is named, and a round trip through the file.
func TestRemoteGatewaySettingsAreOffByDefaultAndStored(t *testing.T) {
	path := settingsPath(t)
	store, err := loadSettings(path)
	if err != nil {
		t.Fatalf("loadSettings() error = %v", err)
	}
	if got := store.RemoteGateway(); got.Enabled || got.Address != DefaultRemoteGatewayAddress {
		t.Fatalf("RemoteGateway() of a fresh data directory = %+v, want it off at %q", got, DefaultRemoteGatewayAddress)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("reading the setting created %s, want it to stay untouched", path)
	}

	if err := store.SetRemoteGateway(true, ""); err != nil {
		t.Fatalf("SetRemoteGateway() error = %v", err)
	}
	if got := store.RemoteGateway(); !got.Enabled || got.Address != DefaultRemoteGatewayAddress {
		t.Fatalf("RemoteGateway() after setting the default address = %+v", got)
	}

	reloaded, err := loadSettings(path)
	if err != nil {
		t.Fatalf("loadSettings() after reload error = %v", err)
	}
	if got := reloaded.RemoteGateway(); !got.Enabled || got.Address != DefaultRemoteGatewayAddress {
		t.Fatalf("RemoteGateway() after reload = %+v, want it on at %q", got, DefaultRemoteGatewayAddress)
	}
}

// TestSetRemoteGatewayRefusesAnAddressOutsideLoopback proves a stored setting is
// always one the daemon can serve: the gateway refuses every other address, and
// the store keeps what it had.
func TestSetRemoteGatewayRefusesAnAddressOutsideLoopback(t *testing.T) {
	path := settingsPath(t)
	store, err := loadSettings(path)
	if err != nil {
		t.Fatalf("loadSettings() error = %v", err)
	}
	if err := store.SetRemoteGateway(true, "127.0.0.1:7799"); err != nil {
		t.Fatalf("SetRemoteGateway() error = %v", err)
	}
	for _, addr := range []string{"0.0.0.0:7799", "::", "192.168.1.20:7799", "unix:///tmp/honeycombd.sock", "not-an-address"} {
		if err := store.SetRemoteGateway(true, addr); err == nil {
			t.Errorf("SetRemoteGateway(%q) succeeded, want a refusal", addr)
		}
		if got := store.RemoteGateway(); got.Address != "127.0.0.1:7799" {
			t.Fatalf("RemoteGateway() after refusing %q = %+v, want the unchanged address", addr, got)
		}
	}
	reloaded, err := loadSettings(path)
	if err != nil {
		t.Fatalf("loadSettings() after reload error = %v", err)
	}
	if got := reloaded.RemoteGateway(); !got.Enabled || got.Address != "127.0.0.1:7799" {
		t.Fatalf("RemoteGateway() after reload = %+v, want the address the file holds", got)
	}
}

// TestBotSettingsAreCopied proves the bot configuration a caller reads cannot be
// mutated through the returned maps.
func TestBotSettingsAreCopied(t *testing.T) {
	path := settingsPath(t)
	store, err := loadSettings(path)
	if err != nil {
		t.Fatalf("loadSettings() error = %v", err)
	}
	store.mu.Lock()
	store.state.Bot = botSettings{
		Discord:  discordSettings{Enabled: true, Token: "token", Channels: map[string]string{"work": "chan-work"}},
		Telegram: telegramSettings{Enabled: true, Token: "token", ChatID: 42, Topics: map[string]int{"life": 7}},
	}
	store.mu.Unlock()

	first := store.Bot()
	first.Discord.Channels["work"] = "mutated"
	first.Telegram.Topics["life"] = 99
	second := store.Bot()
	if second.Discord.Channels["work"] != "chan-work" {
		t.Fatalf("Discord channels = %+v, want them unchanged", second.Discord.Channels)
	}
	if second.Telegram.Topics["life"] != 7 {
		t.Fatalf("Telegram topics = %+v, want them unchanged", second.Telegram.Topics)
	}
}

func TestThemeCatalogIncludesProtocolThemes(t *testing.T) {
	catalog := themeCatalog()
	if len(catalog) == 0 || catalog[0] != "honeycomb-dark" {
		t.Fatalf("themeCatalog() = %v, want honeycomb-dark first", catalog)
	}
	have := map[string]bool{}
	for _, id := range catalog {
		have[id] = true
	}
	for _, id := range protocol.ThemeCatalogIDs() {
		if !have[id] {
			t.Errorf("themeCatalog() missing protocol theme %q", id)
		}
	}
}
