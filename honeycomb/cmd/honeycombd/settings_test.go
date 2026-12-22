package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// settingsPath builds the settings file path of a fresh data directory.
func settingsPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), settingsFileName)
}

// TestLoadSettingsDefaults pins the defaults of a data directory that has never
// been configured: the default theme and an empty badge stamped with the clock.
func TestLoadSettingsDefaults(t *testing.T) {
	path := settingsPath(t)
	store, err := loadSettings(path, func() time.Time { return testTime })
	if err != nil {
		t.Fatalf("loadSettings() error = %v", err)
	}
	if got := store.Theme(); got != DefaultThemeID {
		t.Fatalf("Theme() = %q, want %q", got, DefaultThemeID)
	}
	badge := store.Badge()
	if badge.TotalUnread != 0 || !badge.UpdatedAt.Equal(testTime) {
		t.Fatalf("Badge() = %+v, want an empty projection stamped with the clock", badge)
	}
	if err := badge.Validate(); err != nil {
		t.Fatalf("the default badge is invalid: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("loadSettings() created %s, want it to stay untouched", path)
	}
}

// TestSettingsRoundTrip pins the persistence of the theme and the badge
// projection, including the owner-only permissions of the file.
func TestSettingsRoundTrip(t *testing.T) {
	path := settingsPath(t)
	store, err := loadSettings(path, func() time.Time { return testTime })
	if err != nil {
		t.Fatalf("loadSettings() error = %v", err)
	}
	if err := store.SetTheme("honeycomb-light"); err != nil {
		t.Fatalf("SetTheme() error = %v", err)
	}
	want := protocol.NotificationBadgeState{
		TotalUnread: 3,
		BotDMUnread: 1,
		ByDomain:    map[string]int64{"work": 2, "life": 1},
		ByProject:   map[string]int64{"proj-a": 3},
		ByChannel:   map[string]int64{"chan-1": 1},
		HasAlert:    true,
		UpdatedAt:   testTime,
	}
	if err := store.SetBadge(want); err != nil {
		t.Fatalf("SetBadge() error = %v", err)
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

	reloaded, err := loadSettings(path, func() time.Time { return testTime.Add(time.Hour) })
	if err != nil {
		t.Fatalf("loadSettings() after reload error = %v", err)
	}
	if got := reloaded.Theme(); got != "honeycomb-light" {
		t.Fatalf("Theme() after reload = %q, want honeycomb-light", got)
	}
	got := reloaded.Badge()
	if got.TotalUnread != want.TotalUnread || got.BotDMUnread != want.BotDMUnread || !got.HasAlert {
		t.Fatalf("Badge() after reload = %+v, want %+v", got, want)
	}
	if got.ByDomain["work"] != 2 || got.ByProject["proj-a"] != 3 || got.ByChannel["chan-1"] != 1 {
		t.Fatalf("Badge() maps after reload = %+v, want %+v", got, want)
	}
	if !got.UpdatedAt.Equal(testTime) {
		t.Fatalf("Badge().UpdatedAt after reload = %v, want %v", got.UpdatedAt, testTime)
	}
}

// TestSetThemeRefusesAnUnknownTheme proves the store keeps the previous theme.
func TestSetThemeRefusesAnUnknownTheme(t *testing.T) {
	store, err := loadSettings(settingsPath(t), nil)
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

// TestSetBadgeRefusesAnInvalidProjection pins the validation of a badge write.
func TestSetBadgeRefusesAnInvalidProjection(t *testing.T) {
	store, err := loadSettings(settingsPath(t), nil)
	if err != nil {
		t.Fatalf("loadSettings() error = %v", err)
	}
	invalid := protocol.NotificationBadgeState{TotalUnread: -1, UpdatedAt: testTime}
	if err := store.SetBadge(invalid); err == nil {
		t.Fatal("SetBadge() with a negative counter succeeded, want a refusal")
	}
}

// TestCorruptSettingsFileIsReported proves a damaged file is surfaced instead of
// silently replaced by defaults.
func TestCorruptSettingsFileIsReported(t *testing.T) {
	path := settingsPath(t)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write settings: %v", err)
	}
	if _, err := loadSettings(path, nil); err == nil {
		t.Fatal("loadSettings() of a corrupt file succeeded, want an error")
	}

	invalidBadge := settingsPath(t)
	raw := `{"theme":"honeycomb-dark","badge":{"totalUnread":-4,"updatedAt":"2025-03-04T05:06:07Z"}}`
	if err := os.WriteFile(invalidBadge, []byte(raw), 0o600); err != nil {
		t.Fatalf("write settings: %v", err)
	}
	if _, err := loadSettings(invalidBadge, nil); err == nil {
		t.Fatal("loadSettings() of a file holding an invalid badge succeeded, want an error")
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
	store, err := loadSettings(path, nil)
	if err != nil {
		t.Fatalf("loadSettings() error = %v", err)
	}
	if got := store.Theme(); got != DefaultThemeID {
		t.Fatalf("Theme() = %q, want the default %q", got, DefaultThemeID)
	}
}

// TestBotSettingsAreCopied proves the bot configuration a caller reads cannot be
// mutated through the returned maps.
func TestBotSettingsAreCopied(t *testing.T) {
	path := settingsPath(t)
	store, err := loadSettings(path, nil)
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
