package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/secretstore"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Files honeycombd keeps inside its data directory.
const (
	settingsFileName = "settings.json"
	socketFileName   = "honeycombd.sock"
	databaseFileName = "honeycomb.db"
	pluginsDirName   = "plugins"
	brokerDirName    = "broker"
	// worktreesDirName holds the task worktrees the supervision tree derives, so
	// an isolated checkout never lands on the system disk.
	worktreesDirName = "worktrees"
	// tmpDirName holds the temp root of the ACP clients the daemon starts, so the
	// isolated MCP configuration of a provider CLI never lands in os.TempDir().
	tmpDirName = "tmp"
	// genuiDirName holds the persistent GenUI artifact store of the daemon.
	genuiDirName = "genui"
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
	// CustomAgents are the ACP agents the user registered. Every start replays
	// them into the provider matrix and the agent catalog.
	CustomAgents []acp.CustomAgentSpec `json:"customAgents,omitempty"`
	// Subscriptions are the stored token plans and Magpie gateways.
	Subscriptions []storedSubscriptionPlan `json:"subscriptions,omitempty"`
	// WorkBeeModel is the subscription model WorkBee runs with. Empty means no
	// selection.
	WorkBeeModel string `json:"workbeeModel,omitempty"`
}

// settingsStore owns settings.json. Every write goes through a temporary file
// and a rename, so a crash leaves either the old file or the new one. Provider
// credentials and bot tokens live in the encrypted secret store instead of the
// JSON file.
type settingsStore struct {
	mu      sync.Mutex
	path    string
	now     func() time.Time
	state   settingsState
	secrets *secretstore.Store
}

// settingsLoadOptions collects optional dependencies of loadSettings.
type settingsLoadOptions struct {
	secrets *secretstore.Store
}

// settingsOption configures loadSettings without changing existing callers.
type settingsOption func(*settingsLoadOptions)

// withSecretStore wires the encrypted credential store into settings loading.
func withSecretStore(store *secretstore.Store) settingsOption {
	return func(options *settingsLoadOptions) {
		options.secrets = store
	}
}

// loadSettings reads settings.json. A missing file yields the defaults, while a
// corrupt file is reported instead of silently replaced. When a secret store is
// supplied, plaintext credentials are migrated into it before returning.
func loadSettings(path string, now func() time.Time, options ...settingsOption) (*settingsStore, error) {
	if now == nil {
		now = time.Now
	}
	loadOptions := settingsLoadOptions{}
	for _, option := range options {
		if option != nil {
			option(&loadOptions)
		}
	}
	store := &settingsStore{
		path:    path,
		now:     now,
		state:   settingsState{Theme: DefaultThemeID},
		secrets: loadOptions.secrets,
	}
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
	if err := store.hydrateSecrets(&state, true); err != nil {
		return nil, err
	}
	store.state = state
	return store, nil
}

// hydrateSecrets migrates plaintext credentials into the encrypted store and
// loads stored credentials back into memory. It never writes an encrypted file
// or replaces plaintext credentials when the master key is unavailable.
func (s *settingsStore) hydrateSecrets(state *settingsState, settingsPresent bool) error {
	if s.secrets == nil {
		return nil
	}
	plaintext := collectStateSecrets(*state)
	if len(plaintext) > 0 {
		status := s.secrets.Status()
		if !status.Ready {
			// Keep both files untouched so a later start can still recover the
			// only copy of the credentials.
			return nil
		}
		if err := s.secrets.PutMany(plaintext); err != nil {
			return fmt.Errorf("honeycombd: migrate credentials: %w", err)
		}
		ids := make([]string, 0, len(plaintext))
		for id := range plaintext {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			got, err := s.secrets.Get(id)
			if err != nil {
				return fmt.Errorf("honeycombd: verify migrated credential %q: %w", id, err)
			}
			if got != plaintext[id] {
				return fmt.Errorf("honeycombd: verify migrated credential %q: value mismatch", id)
			}
		}
		if err := writeSettingsFile(s.path, sanitizeSettingsState(*state)); err != nil {
			return err
		}
		for i := range state.Subscriptions {
			if state.Subscriptions[i].credential() != "" {
				state.Subscriptions[i].CredentialStored = true
			}
		}
		if settingsPresent {
			s.pruneOrphanPlanSecrets(*state)
		}
		return nil
	}
	if !s.secrets.Status().Ready {
		return nil
	}
	s.restoreStoredSecrets(state)
	if settingsPresent {
		s.pruneOrphanPlanSecrets(*state)
	}
	return nil
}

// restoreStoredSecrets loads every stored plan and bot credential back into
// memory. The caller ensures the store is ready.
func (s *settingsStore) restoreStoredSecrets(state *settingsState) {
	for i := range state.Subscriptions {
		plan := &state.Subscriptions[i]
		raw, err := s.secrets.Get(planSecretID(plan.ID))
		if err != nil {
			if errors.Is(err, secretstore.ErrNotFound) {
				continue
			}
			// A damaged entry must not stop the daemon from starting; the
			// plan keeps its needs-reentry marker instead.
			continue
		}
		if err := applyPlanSecret(plan, raw); err != nil {
			continue
		}
	}
	if raw, err := s.secrets.Get(botDiscordSecretID); err == nil && raw != "" {
		state.Bot.Discord.Token = raw
	}
	if raw, err := s.secrets.Get(botTelegramSecretID); err == nil && raw != "" {
		state.Bot.Telegram.Token = raw
	}
}

// refreshSecretsLocked retries loading the credential store when the master
// key was missing and hydrates memory once it becomes readable. Callers must
// hold s.mu and have a writable settings store.
func (s *settingsStore) refreshSecretsLocked() error {
	if s.secrets == nil || s.secrets.Status().Ready {
		return nil
	}
	if !s.secrets.Refresh() {
		return nil
	}
	return s.hydrateSecrets(&s.state, true)
}

// refreshStoredSecretsLocked is the read-only variant of
// refreshSecretsLocked: it refreshes the store and restores credentials into
// memory without migrating or writing settings. Plaintext state already holds
// its credentials, so it is left for Update or credentials.status to migrate.
func (s *settingsStore) refreshStoredSecretsLocked() {
	if s.secrets == nil || s.secrets.Status().Ready {
		return
	}
	if len(collectStateSecrets(s.state)) > 0 {
		// Plaintext state still holds its credentials; leave it for
		// Update or credentials.status to migrate safely.
		return
	}
	if !s.secrets.Refresh() {
		return
	}
	s.restoreStoredSecrets(&s.state)
}

// RefreshSecrets retries loading a missing master key and hydrates stored
// credentials into memory when the store becomes readable again.
func (s *settingsStore) RefreshSecrets() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refreshSecretsLocked()
}

// pruneOrphanPlanSecrets removes encrypted entries whose plan is gone. It is
// best effort and only runs when the store is healthy.
func (s *settingsStore) pruneOrphanPlanSecrets(state settingsState) {
	ids, err := s.secrets.IDs()
	if err != nil {
		return
	}
	known := make(map[string]string, len(state.Subscriptions))
	for _, plan := range state.Subscriptions {
		known[planSecretID(plan.ID)] = plan.ID
	}
	for _, id := range ids {
		if !strings.HasPrefix(id, planSecretPrefix) {
			continue
		}
		if _, ok := known[id]; !ok {
			_ = s.secrets.Delete(id)
		}
	}
}

const (
	planSecretPrefix    = "plan/"
	botDiscordSecretID  = "bot/discord"
	botTelegramSecretID = "bot/telegram"
)

// planSecretID returns the encrypted entry id of one subscription plan.
func planSecretID(planID string) string {
	return planSecretPrefix + planID
}

// planSecret is the encrypted payload of one subscription plan.
type planSecret struct {
	APIKey       string            `json:"apiKey,omitempty"`
	AccessToken  string            `json:"accessToken,omitempty"`
	ExtraHeaders map[string]string `json:"extraHeaders,omitempty"`
}

// encodePlanSecret returns the serialized credential payload of a plan when it
// carries any secret material.
func encodePlanSecret(plan storedSubscriptionPlan) (string, bool) {
	if strings.TrimSpace(plan.APIKey) == "" && strings.TrimSpace(plan.AccessToken) == "" && len(plan.ExtraHeaders) == 0 {
		return "", false
	}
	raw, err := json.Marshal(planSecret{
		APIKey:       plan.APIKey,
		AccessToken:  plan.AccessToken,
		ExtraHeaders: copyStringMap(plan.ExtraHeaders),
	})
	if err != nil {
		return "", false
	}
	return string(raw), true
}

// applyPlanSecret restores the credential payload into a plan.
func applyPlanSecret(plan *storedSubscriptionPlan, raw string) error {
	var secret planSecret
	if err := json.Unmarshal([]byte(raw), &secret); err != nil {
		return err
	}
	plan.APIKey = secret.APIKey
	plan.AccessToken = secret.AccessToken
	plan.ExtraHeaders = copyStringMap(secret.ExtraHeaders)
	if plan.credential() != "" {
		plan.CredentialStored = true
	}
	return nil
}

// collectStateSecrets gathers every secret that must live only in the
// encrypted file.
func collectStateSecrets(state settingsState) map[string]string {
	out := map[string]string{}
	for _, plan := range state.Subscriptions {
		if raw, ok := encodePlanSecret(plan); ok {
			out[planSecretID(plan.ID)] = raw
		}
	}
	if token := state.Bot.Discord.Token; token != "" {
		out[botDiscordSecretID] = token
	}
	if token := state.Bot.Telegram.Token; token != "" {
		out[botTelegramSecretID] = token
	}
	return out
}

// sanitizeSettingsState returns a copy safe to write to settings.json: no
// API keys, access tokens, extra credential headers or bot tokens.
func sanitizeSettingsState(in settingsState) settingsState {
	out := cloneSettingsState(in)
	for i := range out.Subscriptions {
		plan := &out.Subscriptions[i]
		if plan.credential() != "" {
			plan.CredentialStored = true
		}
		plan.APIKey = ""
		plan.AccessToken = ""
		plan.ExtraHeaders = nil
	}
	out.Bot.Discord.Token = ""
	out.Bot.Telegram.Token = ""
	return out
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
	s.refreshStoredSecretsLocked()
	out := s.state.Bot
	out.Discord.Channels = copyStringMap(out.Discord.Channels)
	out.Telegram.Topics = copyIntMap(out.Telegram.Topics)
	out.Discord.AllowUsers = append([]string(nil), out.Discord.AllowUsers...)
	out.Telegram.AllowUsers = append([]string(nil), out.Telegram.AllowUsers...)
	return out
}

// CustomAgents reports the custom ACP agents of the data directory.
func (s *settingsStore) CustomAgents() []acp.CustomAgentSpec {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneCustomAgents(s.state.CustomAgents)
}

// SetCustomAgents replaces the stored custom ACP agents.
func (s *settingsStore) SetCustomAgents(specs []acp.CustomAgentSpec) error {
	return s.applySettings(func(state *settingsState) {
		state.CustomAgents = cloneCustomAgents(specs)
	})
}

// Subscriptions reports the stored subscription plans, credentials included.
// It exists for the daemon internals only: a read model never leaves the
// process with a raw credential.
func (s *settingsStore) Subscriptions() []storedSubscriptionPlan {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshStoredSecretsLocked()
	return cloneStoredPlans(s.state.Subscriptions)
}

// SetSubscriptions replaces the stored subscription plans.
func (s *settingsStore) SetSubscriptions(plans []storedSubscriptionPlan) error {
	return s.applySettings(func(state *settingsState) {
		state.Subscriptions = cloneStoredPlans(plans)
	})
}

// SetSubscriptionsAndModel replaces the stored subscription plans and the
// WorkBee model selection in one atomic write, which is what a delete needs
// when it also clears the selection.
func (s *settingsStore) SetSubscriptionsAndModel(plans []storedSubscriptionPlan, model string) error {
	return s.applySettings(func(state *settingsState) {
		state.Subscriptions = cloneStoredPlans(plans)
		state.WorkBeeModel = strings.TrimSpace(model)
	})
}

// WorkBeeModel reports the selected WorkBee model, empty when none is set.
func (s *settingsStore) WorkBeeModel() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.TrimSpace(s.state.WorkBeeModel)
}

// SetWorkBeeModel records the WorkBee model selection.
func (s *settingsStore) SetWorkBeeModel(model string) error {
	return s.applySettings(func(state *settingsState) {
		state.WorkBeeModel = strings.TrimSpace(model)
	})
}

// applySettings mutates the state under the lock and persists it atomically. A
// failed write restores the previous state, so a caller never observes a change
// the file does not hold.
func (s *settingsStore) applySettings(mutate func(*settingsState)) error {
	return s.Update(func(state *settingsState) error {
		mutate(state)
		return nil
	})
}

// Update runs mutate against a fresh clone of the persisted state under s.mu
// and atomically writes the result when mutate returns nil. Concurrent RPC
// handlers use Update so read-modify-write sequences never suffer lost updates.
func (s *settingsStore) Update(mutate func(*settingsState) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refreshSecretsLocked(); err != nil {
		return err
	}
	previous := cloneSettingsState(s.state)
	next := cloneSettingsState(s.state)
	if err := mutate(&next); err != nil {
		return err
	}
	if err := s.persistTransition(previous, next); err != nil {
		return err
	}
	s.state = next
	return nil
}

// persistLocked writes the state atomically. Callers must hold s.mu.
func (s *settingsStore) persistLocked() error {
	return s.persistTransition(s.state, s.state)
}

// persistTransition stores changed secrets before replacing settings.json and
// removes deleted secrets only after the settings file no longer references
// them, so an interrupted write never loses a credential.
func (s *settingsStore) persistTransition(previous, next settingsState) error {
	if s.secrets != nil {
		previousSecrets := collectStateSecrets(previous)
		nextSecrets := collectStateSecrets(next)
		changed := map[string]string{}
		for id, value := range nextSecrets {
			if old, ok := previousSecrets[id]; !ok || old != value {
				changed[id] = value
			}
		}
		if len(changed) > 0 {
			if !s.secrets.Status().Ready {
				// Retry before recovering: a master key that became readable
				// again must not be replaced.
				if !s.secrets.Refresh() {
					if err := s.secrets.Recover(); err != nil {
						return fmt.Errorf("honeycombd: recover credential store: %w", err)
					}
					// A fresh store has no entries, so keep every credential
					// still held in memory instead of only the changed ones.
					changed = nextSecrets
				}
			}
			if err := s.secrets.PutMany(changed); err != nil {
				return fmt.Errorf("honeycombd: store credentials: %w", err)
			}
		}
		ready := s.secrets.Status().Ready
		if ready {
			// A retried load may have brought the master key back after this
			// update was prepared, so restore every credential still stored.
			s.restoreStoredSecrets(&next)
			nextSecrets = collectStateSecrets(next)
		}
		toWrite := next
		if ready || len(nextSecrets) == 0 {
			toWrite = sanitizeSettingsState(next)
		}
		if err := writeSettingsFile(s.path, toWrite); err != nil {
			return err
		}
		if ready {
			removed := make([]string, 0)
			for id := range previousSecrets {
				if _, ok := nextSecrets[id]; !ok {
					removed = append(removed, id)
				}
			}
			sort.Strings(removed)
			for _, id := range removed {
				_ = s.secrets.Delete(id)
			}
		}
		return nil
	}
	return writeSettingsFile(s.path, sanitizeSettingsState(next))
}

// writeSettingsFile atomically replaces settings.json with the given state.
func writeSettingsFile(path string, state settingsState) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("honeycombd: create settings directory: %w", err)
		}
	}
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("honeycombd: encode settings: %w", err)
	}
	raw = append(raw, '\n')
	tmp := path + ".tmp"
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("honeycombd: write settings: %w", err)
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("honeycombd: write settings: %w", err)
	}
	if _, err := file.Write(raw); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("honeycombd: write settings: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("honeycombd: write settings: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("honeycombd: write settings: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("honeycombd: replace settings: %w", err)
	}
	return nil
}

// WorkBeeTarget reports the enabled subscription plan and concrete model id
// selected for WorkBee. The plan carries its loaded credential in memory.
func (s *settingsStore) WorkBeeTarget() (storedSubscriptionPlan, string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshStoredSecretsLocked()
	plan, model, ok := resolveSubscriptionModel(s.state.Subscriptions, s.state.WorkBeeModel)
	if !ok {
		return storedSubscriptionPlan{}, "", false
	}
	return plan.clone(), model.ID, true
}

// cloneSettingsState copies the whole stored state, so a failed write can put
// the previous one back.
func cloneSettingsState(in settingsState) settingsState {
	out := in
	if in.Badge != nil {
		badge := cloneBadge(*in.Badge)
		out.Badge = &badge
	}
	out.Bot.Discord = cloneDiscordSettings(in.Bot.Discord)
	out.Bot.Telegram = cloneTelegramSettings(in.Bot.Telegram)
	out.CustomAgents = cloneCustomAgents(in.CustomAgents)
	out.Subscriptions = cloneStoredPlans(in.Subscriptions)
	return out
}

// cloneDiscordSettings copies the Discord settings, including their maps.
func cloneDiscordSettings(in discordSettings) discordSettings {
	out := in
	out.Channels = copyStringMap(in.Channels)
	out.AllowUsers = append([]string(nil), in.AllowUsers...)
	return out
}

// cloneTelegramSettings copies the Telegram settings, including their maps.
func cloneTelegramSettings(in telegramSettings) telegramSettings {
	out := in
	out.Topics = copyIntMap(in.Topics)
	out.AllowUsers = append([]string(nil), in.AllowUsers...)
	return out
}

// cloneCustomAgents copies custom ACP agent specs, including their arguments and
// environment.
func cloneCustomAgents(in []acp.CustomAgentSpec) []acp.CustomAgentSpec {
	if in == nil {
		return nil
	}
	out := make([]acp.CustomAgentSpec, len(in))
	for i, spec := range in {
		out[i] = spec
		out[i].Args = append([]string(nil), spec.Args...)
		if spec.Env != nil {
			env := make(map[string]string, len(spec.Env))
			for key, value := range spec.Env {
				env[key] = value
			}
			out[i].Env = env
		}
	}
	return out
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
