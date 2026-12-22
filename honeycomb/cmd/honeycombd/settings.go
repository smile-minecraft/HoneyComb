package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/secretstore"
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
	Theme string      `json:"theme,omitempty"`
	Bot   botSettings `json:"bot,omitempty"`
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
	state   settingsState
	secrets *secretstore.Store
	// plaintext is whether settings.json holds credentials of its own: an
	// older version wrote them, and the encrypted store could not take them
	// over yet. Until it does, the file is their only copy.
	plaintext bool
	// absorbed is whether memory took over what the encrypted store holds, so
	// reading a setting does not read the store again.
	absorbed bool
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
func loadSettings(path string, options ...settingsOption) (*settingsStore, error) {
	loadOptions := settingsLoadOptions{}
	for _, option := range options {
		if option != nil {
			option(&loadOptions)
		}
	}
	store := &settingsStore{
		path:    path,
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
	store.plaintext = len(collectStateSecrets(state)) > 0
	if err := store.hydrateSecrets(&state); err != nil {
		return nil, err
	}
	store.state = state
	return store, nil
}

// hydrateSecrets loads the stored credentials into memory and moves plaintext
// ones into the encrypted store. It leaves both files alone while the store can
// not be read: the settings may hold the only copy of the credentials.
func (s *settingsStore) hydrateSecrets(state *settingsState) error {
	if s.secrets == nil || !s.secrets.Status().Ready {
		return nil
	}
	s.absorbed = s.absorbStoredSecrets(state, settingsState{})
	if !s.secrets.Status().Ready {
		return nil
	}
	if s.plaintext {
		// PutMany reads back what it wrote before the plaintext goes.
		if err := s.secrets.PutMany(collectStateSecrets(*state)); err != nil {
			return fmt.Errorf("honeycombd: migrate credentials: %w", err)
		}
		if err := writeSettingsFile(s.path, sanitizeSettingsState(*state)); err != nil {
			return err
		}
		s.plaintext = false
		for i := range state.Subscriptions {
			if state.Subscriptions[i].credential() != "" {
				state.Subscriptions[i].CredentialStored = true
			}
		}
	}
	s.pruneOrphanPlanSecrets(*state)
	return nil
}

// absorbStoredSecrets takes the credentials of the store that state does not
// have into it, and reports whether it could read them all. What memory holds is
// newer than the store: a credential that previous has and state does not was
// removed, and stays removed. The caller ensures the store is ready.
func (s *settingsStore) absorbStoredSecrets(state *settingsState, previous settingsState) bool {
	complete := true
	take := func(id string, apply func(raw string) error) {
		raw, err := s.secrets.Get(id)
		if err == nil {
			err = apply(raw)
		}
		if err != nil && !errors.Is(err, secretstore.ErrNotFound) {
			// A damaged entry must not stop the daemon from starting; the plan
			// keeps its needs-reentry marker instead.
			complete = false
		}
	}
	for i := range state.Subscriptions {
		plan := &state.Subscriptions[i]
		before := storedSubscriptionPlan{}
		for _, candidate := range previous.Subscriptions {
			if candidate.ID == plan.ID {
				before = candidate
			}
		}
		take(planSecretID(plan.ID), func(raw string) error { return applyPlanSecret(plan, before, raw) })
	}
	takeToken := func(id string, token *string, before string) {
		if *token != "" || before != "" {
			return
		}
		take(id, func(raw string) error {
			*token = raw
			return nil
		})
	}
	takeToken(botDiscordSecretID, &state.Bot.Discord.Token, previous.Bot.Discord.Token)
	takeToken(botTelegramSecretID, &state.Bot.Telegram.Token, previous.Bot.Telegram.Token)
	return complete
}

// refreshSecretsLocked retries loading the credential store when the master key
// was missing, and takes over what became readable. Callers must hold s.mu and
// have a writable settings store.
func (s *settingsStore) refreshSecretsLocked() error {
	if s.secrets == nil || (!s.secrets.Status().Ready && !s.secrets.Refresh()) {
		return nil
	}
	if s.absorbed && !s.plaintext {
		return nil
	}
	return s.hydrateSecrets(&s.state)
}

// refreshStoredSecretsLocked is the read-only variant of refreshSecretsLocked:
// it writes no file.
func (s *settingsStore) refreshStoredSecretsLocked() {
	if s.secrets == nil || (!s.secrets.Status().Ready && !s.secrets.Refresh()) {
		return
	}
	if !s.absorbed {
		s.absorbed = s.absorbStoredSecrets(&s.state, settingsState{})
	}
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

// applyPlanSecret adds the stored credential payload to a plan. What the plan
// already has stays, and what it had before and lost does not come back.
func applyPlanSecret(plan *storedSubscriptionPlan, before storedSubscriptionPlan, raw string) error {
	var secret planSecret
	if err := json.Unmarshal([]byte(raw), &secret); err != nil {
		return err
	}
	if plan.credential() == "" && before.credential() == "" {
		plan.APIKey = secret.APIKey
		plan.AccessToken = secret.AccessToken
	}
	if len(plan.ExtraHeaders) == 0 && len(before.ExtraHeaders) == 0 {
		plan.ExtraHeaders = copyStringMap(secret.ExtraHeaders)
	}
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
	if err := s.persistTransition(previous, &next); err != nil {
		return err
	}
	s.state = next
	return nil
}

// persistLocked writes the state atomically. Callers must hold s.mu.
func (s *settingsStore) persistLocked() error {
	return s.persistTransition(s.state, &s.state)
}

// persistTransition writes settings.json, and the credentials next to it.
//
// One rule keeps them from getting lost: settings.json leaves its credentials
// out only once the encrypted store holds every credential of memory. Each write
// stores them all, not only the changed ones, so it does not matter how the
// store came to be readable or what it held. Credentials that are gone leave the
// store after settings.json no longer refers to them.
func (s *settingsStore) persistTransition(previous settingsState, next *settingsState) error {
	if s.secrets == nil {
		return writeSettingsFile(s.path, sanitizeSettingsState(*next))
	}
	before := collectStateSecrets(previous)
	entered := false
	for id, value := range collectStateSecrets(*next) {
		if old, ok := before[id]; !ok || old != value {
			entered = true
		}
	}
	stored, complete, err := s.storeSecrets(previous, next, entered)
	if err != nil {
		return err
	}
	toWrite := sanitizeSettingsState(*next)
	// A store that can not be written leaves credentials in memory. The ones
	// that came from settings.json have no other copy and stay there; the ones
	// that came from the encrypted file must not reach it.
	plaintext := s.plaintext && !stored && len(collectStateSecrets(*next)) > 0
	if plaintext {
		toWrite = *next
	}
	if err := writeSettingsFile(s.path, toWrite); err != nil {
		return err
	}
	s.plaintext = plaintext
	if stored {
		s.absorbed = complete
		s.dropStoredSecrets(before, *next)
	}
	return nil
}

// storeSecrets completes next with what only the store has, and writes every
// credential of next to it. stored is false when the store can not be read and
// giving up on what it holds might lose something; complete is whether next has
// everything the store held.
func (s *settingsStore) storeSecrets(previous settingsState, next *settingsState, entered bool) (stored, complete bool, err error) {
	for attempt := 0; ; attempt++ {
		if s.secrets.Status().Ready {
			complete = s.absorbStoredSecrets(next, previous)
			if err = s.secrets.PutMany(collectStateSecrets(*next)); err == nil && s.secrets.Status().Ready {
				return true, complete, nil
			}
		}
		status := s.secrets.Status()
		if status.Ready || attempt > 0 {
			return false, false, fmt.Errorf("honeycombd: store credentials: %w", err)
		}
		// The store is unreadable, maybe only since now. A credential somebody
		// enters is a reason to start a new one, and so is a damaged file whose
		// credentials are all in memory.
		if !entered && (!s.absorbed || status.State != secretstore.StateCorrupt) {
			return false, false, nil
		}
		if _, err := s.secrets.Recover(); err != nil {
			return false, false, fmt.Errorf("honeycombd: recover credential store: %w", err)
		}
	}
}

// dropStoredSecrets removes the credentials from the store that memory gave up,
// and the ones of plans that are gone. An entry nobody could read stays. It is
// best effort: the next start removes what is left of a plan.
func (s *settingsStore) dropStoredSecrets(before map[string]string, state settingsState) {
	held := collectStateSecrets(state)
	for id := range before {
		if _, ok := held[id]; !ok {
			_ = s.secrets.Delete(id)
		}
	}
	s.pruneOrphanPlanSecrets(state)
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
