package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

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

// DefaultRemoteGatewayAddress is the loopback address honeycombd serves the
// authenticated listener of paired devices on when the setting names none.
const DefaultRemoteGatewayAddress = "127.0.0.1:7727"

// remoteGatewaySettings is the stored form of the remote listener switch. It
// is off in a data directory nobody configured, and its address is always a
// loopback one: the gateway refuses anything else.
type remoteGatewaySettings struct {
	Enabled bool   `json:"enabled,omitempty"`
	Address string `json:"address,omitempty"`
}

// themeCatalog lists every theme id theme.set accepts. The palette of each id
// belongs to the user interface; the daemon only records which one is active.
//
// The catalogue is the one of pkg/protocol, which every shell of the product
// renders from, so a theme the user picked here is a theme the phone and the
// desktop know too. The retired spellings that still resolve to one of its
// palettes stay accepted, and the default id leads the list, so a data
// directory that persisted an older id keeps its theme.
func themeCatalog() []string {
	palettes := protocol.ThemeCatalog()
	ids := make([]string, 0, len(palettes)+2)
	ids = append(ids, DefaultThemeID)
	for _, palette := range palettes {
		if !slices.Contains(ids, palette.ID) {
			ids = append(ids, palette.ID)
		}
	}
	aliases := protocol.ThemeAliases()
	retired := make([]string, 0, len(aliases))
	for id := range aliases {
		retired = append(retired, id)
	}
	slices.Sort(retired)
	for _, id := range retired {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// validTheme reports whether id is a theme the daemon knows.
func validTheme(id string) bool {
	return slices.Contains(themeCatalog(), id)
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
	// RemoteGateway is the loopback listener a paired device reaches this
	// daemon on. It stays off until someone switches it on over the local
	// socket, and a daemon started with -addr ignores it.
	RemoteGateway remoteGatewaySettings `json:"remoteGateway,omitempty"`
	// CustomAgents are the ACP agents the user registered. Every start replays
	// them into the provider matrix and the agent catalog.
	CustomAgents []acp.CustomAgentSpec `json:"customAgents,omitempty"`
	// Subscriptions are the stored token plans and Magpie gateways.
	Subscriptions []storedSubscriptionPlan `json:"subscriptions,omitempty"`
	// WorkBeeModel is the subscription model WorkBee runs with. Empty means no
	// selection.
	WorkBeeModel string `json:"workbeeModel,omitempty"`
	// AgentDispatchOff keeps the agents from handing work to each other. The
	// zero value leaves it on.
	AgentDispatchOff bool `json:"agentDispatchOff,omitempty"`
	// RemovedCredentials names the credentials the user removed or replaced
	// while the encrypted store could not be written. It still holds them, and
	// they must not come back once it can be read.
	RemovedCredentials []string `json:"removedCredentials,omitempty"`
	// PromptInjection is the policy honeycombd injects into an agent session:
	// whether it injects at all, the language the agent answers in and the
	// custom instructions that ride along. A settings.json of an earlier
	// version has no such field, which reads as the default policy.
	PromptInjection *protocol.PromptInjectionPolicy `json:"promptInjection,omitempty"`
	// SwarmQuota is the two-pool concurrency quota of a swarm run: WorkBee
	// workers and peer agents, each per session and overall. A settings.json of
	// an earlier version has none, which reads as the default quota.
	SwarmQuota *protocol.SwarmConcurrencyPolicy `json:"swarmQuota,omitempty"`
	// ResourceBudgetVersion counts the resource budget writes this data directory
	// accepted, so a caller that read a budget can tell whether another one wrote
	// in between.
	ResourceBudgetVersion int64 `json:"resourceBudgetVersion,omitempty"`

	// ResourceBudget is the machine-wide resource budget: how long idle agents
	// and upstream MCP connections may live, how much of a tool result the broker
	// forwards, how many heavy commands run at once and which shared caches are
	// on. A settings.json of an earlier version has none, which reads as the
	// default budget.
	ResourceBudget *protocol.ResourceBudgetPolicy `json:"resourceBudget,omitempty"`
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
	// configOnce opens the unified config service of this data directory on
	// first use, and configErr remembers why it could not be opened, so every
	// caller sees the same failure instead of the daemon opening a second store
	// on one directory.
	configOnce sync.Once
	configSvc  *configService
	configErr  error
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
	s.absorbed = s.absorbStoredSecrets(state)
	if !s.secrets.Status().Ready {
		return nil
	}
	if !s.plaintext && len(state.RemovedCredentials) == 0 {
		s.pruneOrphanPlanSecrets(*state)
		return nil
	}
	// The store reads back what it wrote before the plaintext goes.
	if err := s.replaceStoredSecrets(state); err != nil {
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
	return nil
}

// absorbStoredSecrets takes the credentials of the store that state does not
// have into it, and reports whether it could read them all. What memory holds is
// newer than the store, and what the user removed stays removed. The caller
// ensures the store is ready.
func (s *settingsStore) absorbStoredSecrets(state *settingsState) bool {
	removed := map[string]bool{}
	for _, name := range state.RemovedCredentials {
		removed[name] = true
	}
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
		take(planSecretID(plan.ID), func(raw string) error { return applyPlanSecret(plan, removed, raw) })
	}
	takeToken := func(id string, token *string) {
		if *token != "" || removed[id] {
			return
		}
		take(id, func(raw string) error {
			*token = raw
			return nil
		})
	}
	takeToken(botDiscordSecretID, &state.Bot.Discord.Token)
	takeToken(botTelegramSecretID, &state.Bot.Telegram.Token)
	return complete
}

// The credential fields of a plan, as RemovedCredentials names them.
const (
	fieldAPIKey       = "#apiKey"
	fieldAccessToken  = "#accessToken"
	fieldExtraHeaders = "#extraHeaders"
)

// missingCredentialFields names the credential fields plan does not have.
func missingCredentialFields(plan storedSubscriptionPlan) []string {
	var out []string
	if plan.APIKey == "" {
		out = append(out, planSecretID(plan.ID)+fieldAPIKey)
	}
	if plan.AccessToken == "" {
		out = append(out, planSecretID(plan.ID)+fieldAccessToken)
	}
	if len(plan.ExtraHeaders) == 0 {
		out = append(out, planSecretID(plan.ID)+fieldExtraHeaders)
	}
	return out
}

// importPlan stores a complete plan. It takes the place of a plan with its id,
// so a credential it does not have is gone, even one that only the encrypted
// store knows.
func (s *settingsState) importPlan(plan storedSubscriptionPlan) {
	s.Subscriptions = replaceStoredPlan(s.Subscriptions, plan)
	s.RemovedCredentials = append(s.RemovedCredentials, missingCredentialFields(plan)...)
}

// noteRemovedCredentials records in next what the user removed or replaced
// since previous.
func noteRemovedCredentials(previous settingsState, next *settingsState) {
	removed := next.RemovedCredentials
	for _, before := range previous.Subscriptions {
		index, ok := findStoredPlan(next.Subscriptions, before.ID)
		if !ok {
			removed = append(removed, missingCredentialFields(storedSubscriptionPlan{ID: before.ID})...)
			continue
		}
		plan := &next.Subscriptions[index]
		missing := missingCredentialFields(before)
		for _, field := range missingCredentialFields(*plan) {
			if !slices.Contains(missing, field) {
				removed = append(removed, field)
			}
		}
		// A new key takes the place of a token, and the other way round.
		if plan.credential() != "" && (plan.APIKey != before.APIKey || plan.AccessToken != before.AccessToken) {
			for _, field := range missingCredentialFields(*plan) {
				if !strings.HasSuffix(field, fieldExtraHeaders) {
					removed = append(removed, field)
				}
			}
		}
		if before.credential() != "" && plan.credential() == "" {
			plan.CredentialStored = false
		}
	}
	for _, plan := range next.Subscriptions {
		// A new plan has nothing to do with an old one of the same name.
		if _, known := findStoredPlan(previous.Subscriptions, plan.ID); !known {
			removed = append(removed, missingCredentialFields(plan)...)
		}
	}
	if previous.Bot.Discord.Token != "" && next.Bot.Discord.Token == "" {
		removed = append(removed, botDiscordSecretID)
	}
	if previous.Bot.Telegram.Token != "" && next.Bot.Telegram.Token == "" {
		removed = append(removed, botTelegramSecretID)
	}
	slices.Sort(removed)
	next.RemovedCredentials = slices.Compact(removed)
}

// replaceStoredSecrets makes the store hold every credential of state and none
// the user removed, in one write. An entry nobody could read stays.
func (s *settingsStore) replaceStoredSecrets(state *settingsState) error {
	gone := map[string]bool{}
	for _, name := range state.RemovedCredentials {
		// The id of a plan may have a # of its own; the field comes last.
		if field := strings.LastIndex(name, "#"); field >= 0 {
			name = name[:field]
		}
		gone[name] = true
	}
	if err := s.secrets.Replace(collectStateSecrets(*state), func(id string) bool {
		return gone[id] || orphanPlanSecret(*state, id)
	}); err != nil {
		return err
	}
	state.RemovedCredentials = nil
	return nil
}

// orphanPlanSecret reports whether id is the entry of a plan that is gone.
func orphanPlanSecret(state settingsState, id string) bool {
	planID, ok := strings.CutPrefix(id, planSecretPrefix)
	if !ok {
		return false
	}
	_, known := findStoredPlan(state.Subscriptions, planID)
	return !known
}

// refreshSecretsLocked retries loading the credential store when the master key
// was missing, and takes over what became readable. Callers must hold s.mu and
// have a writable settings store.
func (s *settingsStore) refreshSecretsLocked() error {
	if s.secrets == nil || (!s.secrets.Status().Ready && !s.secrets.Refresh()) {
		return nil
	}
	if s.absorbed && !s.plaintext && len(s.state.RemovedCredentials) == 0 {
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
		s.absorbed = s.absorbStoredSecrets(&s.state)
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
	_ = s.secrets.Replace(nil, func(id string) bool { return orphanPlanSecret(state, id) })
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

// applyPlanSecret adds the stored credential payload to a plan, field by field.
// What the plan already has stays, and what the user removed does not come back.
func applyPlanSecret(plan *storedSubscriptionPlan, removed map[string]bool, raw string) error {
	var secret planSecret
	if err := json.Unmarshal([]byte(raw), &secret); err != nil {
		return err
	}
	id := planSecretID(plan.ID)
	if plan.APIKey == "" && !removed[id+fieldAPIKey] {
		plan.APIKey = secret.APIKey
	}
	if plan.AccessToken == "" && !removed[id+fieldAccessToken] {
		plan.AccessToken = secret.AccessToken
	}
	if len(plan.ExtraHeaders) == 0 && !removed[id+fieldExtraHeaders] {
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

// RemoteGateway reports the stored remote listener setting. An address nobody
// set reads as DefaultRemoteGatewayAddress, so a caller always has one to show.
func (s *settingsStore) RemoteGateway() remoteGatewaySettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.state.RemoteGateway
	out.Address = strings.TrimSpace(out.Address)
	if out.Address == "" {
		out.Address = DefaultRemoteGatewayAddress
	}
	return out
}

// SetRemoteGateway records the remote listener setting. An empty address means
// DefaultRemoteGatewayAddress, and an address the gateway would refuse - a
// wildcard or any other non-loopback one - is refused here, before the file is
// written, so a stored setting is always one this daemon can serve.
func (s *settingsStore) SetRemoteGateway(enabled bool, address string) error {
	addr := strings.TrimSpace(address)
	if addr == "" {
		addr = DefaultRemoteGatewayAddress
	}
	if err := validateRemoteGatewayAddr(addr); err != nil {
		return err
	}
	return s.applySettings(func(state *settingsState) {
		state.RemoteGateway = remoteGatewaySettings{Enabled: enabled, Address: addr}
	})
}

// AgentDispatch reports whether agents may hand work to each other.
func (s *settingsStore) AgentDispatch() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.state.AgentDispatchOff
}

// SetAgentDispatch records whether agents may hand work to each other.
func (s *settingsStore) SetAgentDispatch(enabled bool) error {
	return s.applySettings(func(state *settingsState) {
		state.AgentDispatchOff = !enabled
	})
}

// promptInjection reports the prompt injection policy of the data directory in
// its normalized form. A data directory nobody configured, and a settings.json
// of an earlier version that has no such field, read as the default policy.
func (s *settingsStore) promptInjection() protocol.PromptInjectionPolicy {
	s.mu.Lock()
	defer s.mu.Unlock()
	return resolvePromptInjection(s.state.PromptInjection)
}

// setPromptInjection validates policy and persists it in one atomic write. A
// policy the protocol refuses is refused here too, so settings.json never holds
// one this daemon would not apply.
func (s *settingsStore) setPromptInjection(policy protocol.PromptInjectionPolicy) error {
	if err := policy.Validate(); err != nil {
		return err
	}
	normalized := policy.Normalize()
	return s.applySettings(func(state *settingsState) {
		state.PromptInjection = clonePromptInjection(&normalized)
	})
}

// swarmQuota reports the two-pool concurrency quota of the data directory in
// its normalized form, so a zero quota already carries the default the daemon
// applies. A settings.json of an earlier version that has none reads as the
// default quota of both pools.
func (s *settingsStore) swarmQuota() protocol.SwarmConcurrencyPolicy {
	s.mu.Lock()
	defer s.mu.Unlock()
	return resolveSwarmQuota(s.state.SwarmQuota)
}

// setSwarmQuota validates quota and persists it in one atomic write. A quota
// outside the hard ceilings of either pool is refused before the file is
// written.
func (s *settingsStore) setSwarmQuota(quota protocol.SwarmConcurrencyPolicy) error {
	if err := quota.Validate(); err != nil {
		return err
	}
	normalized := quota.Normalize()
	return s.applySettings(func(state *settingsState) {
		state.SwarmQuota = cloneSwarmQuota(&normalized)
	})
}

// resourceBudget reports the resource budget of the data directory in its
// normalized form, so a zero budget already carries the default the daemon
// applies. A settings.json of an earlier version that has none reads as the
// default budget.
func (s *settingsStore) resourceBudget() protocol.ResourceBudgetPolicy {
	s.mu.Lock()
	defer s.mu.Unlock()
	return resolveResourceBudget(s.state.ResourceBudget)
}

// errResourceBudgetConflict reports a budget write that expected a version the
// store no longer holds, which means another writer changed the budget since it
// was read.
var errResourceBudgetConflict = errors.New("honeycombd: the resource budget changed since it was read")

// setResourceBudget validates budget and persists it in one atomic write. A
// budget the protocol refuses is refused here too, so settings.json never holds
// one this daemon would not apply.
func (s *settingsStore) setResourceBudget(budget protocol.ResourceBudgetPolicy) error {
	_, err := s.setResourceBudgetAt(budget, resourceBudgetAnyVersion)
	return err
}

// resourceBudgetAnyVersion is the expected version of a write that replaces the
// budget as it stands.
const resourceBudgetAnyVersion = int64(-1)

// setResourceBudgetAt validates budget and persists it in one atomic write,
// which bumps the version of the budget. When expectedVersion names a version
// the store no longer holds the write is refused with errResourceBudgetConflict
// and the stored budget is left as it is, so two writers changing two fields of
// one budget do not lose each other's change.
func (s *settingsStore) setResourceBudgetAt(budget protocol.ResourceBudgetPolicy, expectedVersion int64) (int64, error) {
	if err := budget.Validate(); err != nil {
		return 0, err
	}
	normalized := budget.Normalize()
	var version int64
	err := s.Update(func(state *settingsState) error {
		if expectedVersion != resourceBudgetAnyVersion && state.ResourceBudgetVersion != expectedVersion {
			return errResourceBudgetConflict
		}
		state.ResourceBudget = cloneResourceBudget(&normalized)
		state.ResourceBudgetVersion++
		version = state.ResourceBudgetVersion
		return nil
	})
	if err != nil {
		return 0, err
	}
	return version, nil
}

// resourceBudgetVersion is the version of the stored budget.
func (s *settingsStore) resourceBudgetVersion() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.ResourceBudgetVersion
}

// resolveResourceBudget fills the defaults of a stored budget: an absent one
// reads as the default budget, and a zero field of a present one resolves to its
// default.
func resolveResourceBudget(stored *protocol.ResourceBudgetPolicy) protocol.ResourceBudgetPolicy {
	if stored == nil {
		return protocol.DefaultResourceBudgetPolicy()
	}
	return stored.Normalize()
}

// cloneResourceBudget copies a stored resource budget. Normalize returns a copy
// that holds flags of its own, so two clones never share one.
func cloneResourceBudget(in *protocol.ResourceBudgetPolicy) *protocol.ResourceBudgetPolicy {
	if in == nil {
		return nil
	}
	out := in.Normalize()
	return &out
}

// resolvePromptInjection fills the defaults of a stored policy: an absent one
// reads as the default policy, and a present one is normalized so an unset flag
// or an empty language already carries its default.
func resolvePromptInjection(stored *protocol.PromptInjectionPolicy) protocol.PromptInjectionPolicy {
	if stored == nil {
		return protocol.DefaultPromptInjectionPolicy()
	}
	return stored.Normalize()
}

// resolveSwarmQuota fills the defaults of a stored quota: an absent one reads
// as the default quota, and a zero field of a present one resolves to its
// default.
func resolveSwarmQuota(stored *protocol.SwarmConcurrencyPolicy) protocol.SwarmConcurrencyPolicy {
	if stored == nil {
		return protocol.DefaultSwarmConcurrencyPolicy()
	}
	return stored.Normalize()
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
// store came to be readable or what it held. Credentials the user removed leave
// it in the same write, and are remembered in settings.json until then.
func (s *settingsStore) persistTransition(previous settingsState, next *settingsState) error {
	if s.secrets == nil {
		return writeSettingsFile(s.path, sanitizeSettingsState(*next))
	}
	noteRemovedCredentials(previous, next)
	stored, complete, err := s.storeSecrets(next, enteredCredential(previous, *next))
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
	}
	return nil
}

// enteredCredential reports whether next has a credential previous did not have.
// Removing one is not entering one.
func enteredCredential(previous, next settingsState) bool {
	differs := func(value, before string) bool { return value != "" && value != before }
	for _, plan := range next.Subscriptions {
		before := storedSubscriptionPlan{}
		if index, ok := findStoredPlan(previous.Subscriptions, plan.ID); ok {
			before = previous.Subscriptions[index]
		}
		if differs(plan.APIKey, before.APIKey) || differs(plan.AccessToken, before.AccessToken) {
			return true
		}
		for name, value := range plan.ExtraHeaders {
			if differs(value, before.ExtraHeaders[name]) {
				return true
			}
		}
	}
	return differs(next.Bot.Discord.Token, previous.Bot.Discord.Token) ||
		differs(next.Bot.Telegram.Token, previous.Bot.Telegram.Token)
}

// storeSecrets completes next with what only the store has, and writes every
// credential of next to it. stored is false when the store can not be read and
// giving up on what it holds might lose something; complete is whether next has
// everything the store held.
func (s *settingsStore) storeSecrets(next *settingsState, entered bool) (stored, complete bool, err error) {
	for attempt := 0; ; attempt++ {
		if s.secrets.Status().Ready {
			complete = s.absorbStoredSecrets(next)
			if s.secrets.Status().Ready {
				if err = s.replaceStoredSecrets(next); err == nil {
					return true, complete, nil
				}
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
	out.RemovedCredentials = append([]string(nil), in.RemovedCredentials...)
	out.PromptInjection = clonePromptInjection(in.PromptInjection)
	out.SwarmQuota = cloneSwarmQuota(in.SwarmQuota)
	out.ResourceBudget = cloneResourceBudget(in.ResourceBudget)
	return out
}

// clonePromptInjection copies a stored prompt injection policy. Normalize
// returns a copy that holds flags of its own, so two clones never share one.
func clonePromptInjection(in *protocol.PromptInjectionPolicy) *protocol.PromptInjectionPolicy {
	if in == nil {
		return nil
	}
	out := in.Normalize()
	return &out
}

// cloneSwarmQuota copies a stored swarm concurrency quota.
func cloneSwarmQuota(in *protocol.SwarmConcurrencyPolicy) *protocol.SwarmConcurrencyPolicy {
	if in == nil {
		return nil
	}
	out := *in
	return &out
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
