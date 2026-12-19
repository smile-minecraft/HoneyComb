package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Files honeycombd keeps inside its data directory.
const (
	settingsFileName = "settings.json"
	socketFileName   = "honeycombd.sock"
	databaseFileName = "honeycomb.db"
	pluginsDirName   = "plugins"
	brokerDirName    = "broker"
)

// DefaultThemeID is the theme honeycombd reports before anyone sets one.
const DefaultThemeID = "honeycomb-dark"

// themeCatalog lists every theme id theme.set accepts. The palette of each id
// belongs to the user interface; the daemon only records which one is active.
var themeCatalog = []string{"honeycomb-dark", "honeycomb-light", "honeycomb-contrast"}

// validTheme reports whether id is a theme the daemon knows.
func validTheme(id string) bool {
	for _, known := range themeCatalog {
		if id == known {
			return true
		}
	}
	return false
}

// botSettings is the optional bot configuration of the daemon. Every adapter
// stays off until its token is present, so a data directory without one starts
// fully offline.
type botSettings struct {
	Discord  discordSettings  `json:"discord,omitempty"`
	Telegram telegramSettings `json:"telegram,omitempty"`
}

// discordSettings configures the Discord adapter.
type discordSettings struct {
	Enabled    bool              `json:"enabled,omitempty"`
	Token      string            `json:"token,omitempty"`
	GuildID    string            `json:"guildId,omitempty"`
	Channels   map[string]string `json:"channels,omitempty"`
	AllowUsers []string          `json:"allowUsers,omitempty"`
}

// telegramSettings configures the Telegram adapter.
type telegramSettings struct {
	Enabled    bool           `json:"enabled,omitempty"`
	Token      string         `json:"token,omitempty"`
	ChatID     int64          `json:"chatId,omitempty"`
	Topics     map[string]int `json:"topics,omitempty"`
	AllowUsers []string       `json:"allowUsers,omitempty"`
}

// settingsState is the on-disk shape of settings.json.
type settingsState struct {
	Theme string                           `json:"theme,omitempty"`
	Badge *protocol.NotificationBadgeState `json:"badge,omitempty"`
	Bot   botSettings                      `json:"bot,omitempty"`
}

// settingsStore owns settings.json. Every write goes through a temporary file
// and a rename, so a crash leaves either the old file or the new one.
type settingsStore struct {
	mu    sync.Mutex
	path  string
	now   func() time.Time
	state settingsState
}

// loadSettings reads settings.json. A missing file yields the defaults, while a
// corrupt file is reported instead of silently replaced.
func loadSettings(path string, now func() time.Time) (*settingsStore, error) {
	if now == nil {
		now = time.Now
	}
	store := &settingsStore{path: path, now: now, state: settingsState{Theme: DefaultThemeID}}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return store, nil
		}
		return nil, fmt.Errorf("honeycombd: read settings: %w", err)
	}
	if len(raw) == 0 {
		return store, nil
	}
	var state settingsState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, fmt.Errorf("honeycombd: decode settings %s: %w", path, err)
	}
	if state.Badge != nil {
		if verr := state.Badge.Validate(); verr != nil {
			return nil, fmt.Errorf("honeycombd: settings %s holds an invalid badge: %w", path, verr)
		}
	}
	store.state = state
	return store, nil
}

// Theme reports the active theme id, falling back to DefaultThemeID when the
// stored value is empty or unknown.
func (s *settingsStore) Theme() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if validTheme(s.state.Theme) {
		return s.state.Theme
	}
	return DefaultThemeID
}

// SetTheme validates id and persists it.
func (s *settingsStore) SetTheme(id string) error {
	if !validTheme(id) {
		return fmt.Errorf("theme %q is unknown", id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.state.Theme
	s.state.Theme = id
	if err := s.persistLocked(); err != nil {
		s.state.Theme = previous
		return err
	}
	return nil
}

// Badge reports the stored badge projection. A data directory without one
// starts with every counter at zero and an updatedAt of the current time, which
// is what the read model store validates.
func (s *settingsStore) Badge() protocol.NotificationBadgeState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Badge != nil {
		return cloneBadge(*s.state.Badge)
	}
	return protocol.NotificationBadgeState{UpdatedAt: s.now().UTC()}
}

// SetBadge validates state and persists it.
func (s *settingsStore) SetBadge(state protocol.NotificationBadgeState) error {
	if err := state.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.state.Badge
	stored := state
	stored.ByDomain = copyCounts(state.ByDomain)
	stored.ByProject = copyCounts(state.ByProject)
	stored.ByChannel = copyCounts(state.ByChannel)
	s.state.Badge = &stored
	if err := s.persistLocked(); err != nil {
		s.state.Badge = previous
		return err
	}
	return nil
}

// Bot reports the bot configuration of the data directory.
func (s *settingsStore) Bot() botSettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.state.Bot
	out.Discord.Channels = copyStringMap(out.Discord.Channels)
	out.Telegram.Topics = copyIntMap(out.Telegram.Topics)
	out.Discord.AllowUsers = append([]string(nil), out.Discord.AllowUsers...)
	out.Telegram.AllowUsers = append([]string(nil), out.Telegram.AllowUsers...)
	return out
}

// persistLocked writes the state atomically. Callers must hold s.mu.
func (s *settingsStore) persistLocked() error {
	if dir := filepath.Dir(s.path); dir != "" {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("honeycombd: create settings directory: %w", err)
		}
	}
	raw, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return fmt.Errorf("honeycombd: encode settings: %w", err)
	}
	raw = append(raw, '\n')
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("honeycombd: write settings: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("honeycombd: replace settings: %w", err)
	}
	return nil
}

// cloneBadge copies the badge projection, including its counter maps.
func cloneBadge(n protocol.NotificationBadgeState) protocol.NotificationBadgeState {
	n.ByDomain = copyCounts(n.ByDomain)
	n.ByProject = copyCounts(n.ByProject)
	n.ByChannel = copyCounts(n.ByChannel)
	return n
}

// copyCounts copies a counter map.
func copyCounts(in map[string]int64) map[string]int64 {
	if in == nil {
		return nil
	}
	out := make(map[string]int64, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

// copyStringMap copies a string map.
func copyStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

// copyIntMap copies an integer map.
func copyIntMap(in map[string]int) map[string]int {
	if in == nil {
		return nil
	}
	out := make(map[string]int, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}
