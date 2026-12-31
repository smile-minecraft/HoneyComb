package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/secretstore"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
	"github.com/zalando/go-keyring"
)

const (
	legacyAccessToken = "{{SECRET_qtma3qkj}}"
	legacyDiscord     = "{{SECRET_wv3joc7x}}"
	reenteredAPIKey   = "{{SECRET_kfpr5ivt}}"
	fallbackAPIKey    = "{{SECRET_rlrdkhpx}}"
	deleteAPIKey      = "{{SECRET_nnuyefye}}"
	deleteHeaderKey   = "{{SECRET_n5us3fna}}"
	workbeeAPIKey     = "{{SECRET_sdjcdpk3}}"
	brokerAPIKey      = "{{SECRET_k6jzs6uq}}"
)

type credentialFakeKeyring struct {
	mu     sync.Mutex
	values map[string]string
	getErr error
	setErr error
	delErr error
}

func newCredentialFakeKeyring() *credentialFakeKeyring {
	return &credentialFakeKeyring{values: map[string]string{}}
}

func (f *credentialFakeKeyring) key(service, user string) string {
	return service + "\x00" + user
}

func (f *credentialFakeKeyring) Get(service, user string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return "", f.getErr
	}
	value, ok := f.values[f.key(service, user)]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return value, nil
}

func (f *credentialFakeKeyring) Set(service, user, secret string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.setErr != nil {
		return f.setErr
	}
	f.values[f.key(service, user)] = secret
	return nil
}

func (f *credentialFakeKeyring) Delete(service, user string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.delErr != nil {
		return f.delErr
	}
	delete(f.values, f.key(service, user))
	return nil
}

func (f *credentialFakeKeyring) removeAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.values = map[string]string{}
}

func (f *credentialFakeKeyring) setUnavailable(unavailable bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if unavailable {
		f.getErr = errors.New("keyring unavailable")
		f.setErr = errors.New("keyring unavailable")
	} else {
		f.getErr = nil
		f.setErr = nil
	}
}

func credentialStoreOptions(kr secretstore.Keyring) *secretstore.Options {
	return &secretstore.Options{Keyring: kr, KeyringTimeout: time.Second}
}

func openCredentialStore(t *testing.T, dir string, kr secretstore.Keyring) *secretstore.Store {
	t.Helper()
	store, err := secretstore.Open(dir, *credentialStoreOptions(kr))
	if err != nil {
		t.Fatalf("secretstore.Open() error = %v", err)
	}
	return store
}

func legacyState() settingsState {
	return settingsState{
		Theme: DefaultThemeID,
		Subscriptions: []storedSubscriptionPlan{
			{
				ID:           "plan-openai",
				Name:         "OpenAI plan",
				Kind:         "openai",
				WireProtocol: "openai",
				BaseURL:      "https://gateway.example/v1",
				APIKey:       testAPIKey,
				ExtraHeaders: map[string]string{"X-Tenant": "smile"},
				Models:       []storedModelDescriptor{{ID: "gpt-plan"}},
				Enabled:      true,
				DefaultModel: "gpt-plan",
			},
			{
				ID:          "plan-gateway",
				Name:        "Gateway plan",
				Kind:        "anthropic",
				BaseURL:     "https://anthropic.example",
				AccessToken: legacyAccessToken,
				Models:      []storedModelDescriptor{{ID: "claude-plan"}},
				Enabled:     true,
			},
		},
		Bot: botSettings{
			Discord: discordSettings{Enabled: true, Token: legacyDiscord},
		},
		WorkBeeModel: "plan-openai/gpt-plan",
	}
}

func writeLegacySettings(t *testing.T, dir string, state settingsState) {
	t.Helper()
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatalf("json.Marshal(settings) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, settingsFileName), raw, 0o600); err != nil {
		t.Fatalf("WriteFile(settings.json) error = %v", err)
	}
}

func assertNoPlaintextUnder(t *testing.T, dir string, values ...string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		// Windows does not let anyone read the lock file of a running daemon.
		if entry.IsDir() || entry.Name() == dataLockFileName {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, value := range values {
			if value == "" {
				continue
			}
			if bytes.Contains(raw, []byte(value)) {
				t.Errorf("%s contains plaintext credential %q", path, value)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(%s) error = %v", dir, err)
	}
}

func TestLoadSettingsMigratesPlaintextCredentials(t *testing.T) {
	dir := t.TempDir()
	kr := newCredentialFakeKeyring()
	writeLegacySettings(t, dir, legacyState())
	store := openCredentialStore(t, dir, kr)
	settings, err := loadSettings(filepath.Join(dir, settingsFileName), withSecretStore(store))
	if err != nil {
		t.Fatalf("loadSettings() error = %v", err)
	}
	plans := settings.Subscriptions()
	if len(plans) != 2 {
		t.Fatalf("plans = %d, want 2", len(plans))
	}
	if plans[0].credential() != testAPIKey {
		t.Fatalf("migrated plan API key = %q", plans[0].credential())
	}
	if plans[0].ExtraHeaders["X-Tenant"] != "smile" {
		t.Fatalf("migrated extra headers = %v", plans[0].ExtraHeaders)
	}
	if plans[1].credential() != legacyAccessToken {
		t.Fatalf("migrated access token = %q", plans[1].credential())
	}
	if settings.state.Bot.Discord.Token != legacyDiscord {
		t.Fatalf("migrated discord token = %q", settings.state.Bot.Discord.Token)
	}
	raw, err := store.Get(planSecretID("plan-openai"))
	if err != nil {
		t.Fatalf("Get(plan secret) error = %v", err)
	}
	if !strings.Contains(raw, testAPIKey) {
		t.Fatal("plan secret payload does not hold the API key")
	}
	botToken, err := store.Get(botDiscordSecretID)
	if err != nil || botToken != legacyDiscord {
		t.Fatalf("Get(discord secret) = %q, %v", botToken, err)
	}
	settingsRaw, err := os.ReadFile(filepath.Join(dir, settingsFileName))
	if err != nil {
		t.Fatalf("ReadFile(settings.json) error = %v", err)
	}
	if !bytes.Contains(settingsRaw, []byte(`"credentialStored": true`)) {
		t.Fatalf("sanitized settings.json missing credentialStored: %s", settingsRaw)
	}
	if bytes.Contains(settingsRaw, []byte("apiKey")) || bytes.Contains(settingsRaw, []byte("accessToken")) || bytes.Contains(settingsRaw, []byte("token")) {
		t.Fatalf("settings.json still has a secret field: %s", settingsRaw)
	}
	assertNoPlaintextUnder(t, dir, testAPIKey, legacyAccessToken, legacyDiscord)

	// Reloading a fresh process keeps the credentials without any plaintext.
	store2 := openCredentialStore(t, dir, kr)
	settings2, err := loadSettings(filepath.Join(dir, settingsFileName), withSecretStore(store2))
	if err != nil {
		t.Fatalf("second loadSettings() error = %v", err)
	}
	if settings2.Subscriptions()[0].credential() != testAPIKey {
		t.Fatal("second load lost the API key")
	}
	if settings2.state.Bot.Discord.Token != legacyDiscord {
		t.Fatal("second load lost the discord token")
	}
	assertNoPlaintextUnder(t, dir, testAPIKey, legacyAccessToken, legacyDiscord)
}

func TestLoadSettingsConvergesFromEachMigrationInterruption(t *testing.T) {
	cases := []struct {
		name  string
		write bool
		setup func(t *testing.T, dir string, store *secretstore.Store)
	}{
		{
			name:  "legacy settings only",
			write: true,
			setup: func(t *testing.T, dir string, store *secretstore.Store) {},
		},
		{
			name:  "secrets written before settings rewrite",
			write: true,
			setup: func(t *testing.T, dir string, store *secretstore.Store) {
				state := legacyState()
				for _, plan := range state.Subscriptions {
					raw, ok := encodePlanSecret(plan)
					if !ok {
						t.Fatal("legacy plan has no secret")
					}
					if err := store.Set(planSecretID(plan.ID), raw); err != nil {
						t.Fatalf("Set() error = %v", err)
					}
				}
			},
		},
		{
			name:  "only one plan written before crash",
			write: true,
			setup: func(t *testing.T, dir string, store *secretstore.Store) {
				state := legacyState()
				raw, _ := encodePlanSecret(state.Subscriptions[0])
				if err := store.Set(planSecretID(state.Subscriptions[0].ID), raw); err != nil {
					t.Fatalf("Set() error = %v", err)
				}
			},
		},
		{
			name: "settings rewrite completed before hydration",
			setup: func(t *testing.T, dir string, store *secretstore.Store) {
				state := legacyState()
				for _, plan := range state.Subscriptions {
					raw, _ := encodePlanSecret(plan)
					if err := store.Set(planSecretID(plan.ID), raw); err != nil {
						t.Fatalf("Set() error = %v", err)
					}
				}
				if err := store.Set(botDiscordSecretID, state.Bot.Discord.Token); err != nil {
					t.Fatalf("Set(discord) error = %v", err)
				}
				writeLegacySettings(t, dir, sanitizeSettingsState(state))
			},
		},
		{
			name:  "leftover temporary files from interrupted writes",
			write: true,
			setup: func(t *testing.T, dir string, store *secretstore.Store) {
				state := legacyState()
				raw, err := json.MarshalIndent(sanitizeSettingsState(state), "", "  ")
				if err != nil {
					t.Fatalf("marshal: %v", err)
				}
				if err := os.WriteFile(filepath.Join(dir, settingsFileName+".tmp"), raw, 0o600); err != nil {
					t.Fatalf("WriteFile(settings tmp): %v", err)
				}
				if err := os.WriteFile(filepath.Join(dir, secretstore.FileName+".tmp"), []byte(`{"version":1}`), 0o600); err != nil {
					t.Fatalf("WriteFile(credentials tmp): %v", err)
				}
				rawPlan, _ := encodePlanSecret(state.Subscriptions[0])
				if err := store.Set(planSecretID(state.Subscriptions[0].ID), rawPlan); err != nil {
					t.Fatalf("Set() error = %v", err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			kr := newCredentialFakeKeyring()
			if tc.write {
				writeLegacySettings(t, dir, legacyState())
			}
			store := openCredentialStore(t, dir, kr)
			tc.setup(t, dir, store)
			settings, err := loadSettings(filepath.Join(dir, settingsFileName), withSecretStore(store))
			if err != nil {
				t.Fatalf("loadSettings() error = %v", err)
			}
			plans := settings.Subscriptions()
			if len(plans) != 2 || plans[0].credential() != testAPIKey || plans[1].credential() != legacyAccessToken {
				t.Fatalf("converged plans = %+v", plans)
			}
			if settings.state.Bot.Discord.Token != legacyDiscord {
				t.Fatalf("converged discord token = %q", settings.state.Bot.Discord.Token)
			}
			assertNoPlaintextUnder(t, dir, testAPIKey, legacyAccessToken, legacyDiscord)
			// Another restart converges to the same readable state.
			store2 := openCredentialStore(t, dir, kr)
			settings2, err := loadSettings(filepath.Join(dir, settingsFileName), withSecretStore(store2))
			if err != nil {
				t.Fatalf("second loadSettings() error = %v", err)
			}
			if settings2.Subscriptions()[0].credential() != testAPIKey || settings2.Subscriptions()[1].credential() != legacyAccessToken {
				t.Fatal("second restart lost migrated credentials")
			}
		})
	}
}

func TestKeyMissingDaemonStartsAndReportsNeedsReentry(t *testing.T) {
	dir := t.TempDir()
	kr := newCredentialFakeKeyring()
	store := openCredentialStore(t, dir, kr)
	state := legacyState()
	for _, plan := range state.Subscriptions {
		raw, _ := encodePlanSecret(plan)
		if err := store.Set(planSecretID(plan.ID), raw); err != nil {
			t.Fatalf("Set() error = %v", err)
		}
	}
	if err := store.Set(botDiscordSecretID, state.Bot.Discord.Token); err != nil {
		t.Fatalf("Set(discord) error = %v", err)
	}
	writeLegacySettings(t, dir, sanitizeSettingsState(state))
	beforeEnc, err := os.ReadFile(filepath.Join(dir, secretstore.FileName))
	if err != nil {
		t.Fatalf("ReadFile(credentials.enc) error = %v", err)
	}
	kr.removeAll()

	daemon, stop := startCredentialDaemon(t, dir, credentialStoreOptions(kr))
	status := mustCredentialsStatus(t, daemon.client)
	if status.Ready || status.State != "key_missing" || !status.NeedsReentry {
		t.Fatalf("credentials.status = %+v, want key_missing needsReentry", status)
	}
	if status.Message == "" {
		t.Fatal("credentials.status message is empty")
	}
	plans := mustListSubscriptions(t, daemon.client)
	if len(plans) != 2 {
		t.Fatalf("plans = %d, want 2", len(plans))
	}
	for _, plan := range plans {
		if plan.HasCredential || plan.CredentialState != client.CredentialStateNeedsReentry {
			t.Fatalf("plan %s = %+v, want needs_reentry without credential", plan.ID, plan)
		}
	}
	afterEnc, err := os.ReadFile(filepath.Join(dir, secretstore.FileName))
	if err != nil {
		t.Fatalf("ReadFile(credentials.enc) after start error = %v", err)
	}
	if !bytes.Equal(beforeEnc, afterEnc) {
		t.Fatal("daemon start overwrote the encrypted file when the master key was missing")
	}
	assertNoPlaintextUnder(t, dir, testAPIKey, legacyAccessToken, legacyDiscord)
	stop()

	// Re-entering a credential through the RPC recovers the store while the old
	// encrypted file is archived instead of destroyed.
	daemon, stop = startCredentialDaemon(t, dir, credentialStoreOptions(kr))
	enabled := true
	_, err = daemon.client.UpsertSubscription(context.Background(), client.SubscriptionUpsertParams{
		ID:           "plan-openai",
		Name:         "OpenAI plan",
		Kind:         "openai",
		BaseURL:      "https://gateway.example/v1",
		APIKey:       reenteredAPIKey,
		WireProtocol: "openai",
		Models:       []client.ModelInfo{{ID: "gpt-plan"}},
		Enabled:      &enabled,
	})
	if err != nil {
		t.Fatalf("UpsertSubscription() error = %v", err)
	}
	status = mustCredentialsStatus(t, daemon.client)
	if !status.Ready || status.State != "ready" {
		t.Fatalf("credentials.status after re-entry = %+v, want ready", status)
	}
	archived, err := os.ReadFile(filepath.Join(dir, secretstore.FileName+".lost"))
	if err != nil {
		t.Fatalf("ReadFile(credentials.enc.lost) error = %v", err)
	}
	if !bytes.Equal(beforeEnc, archived) {
		t.Fatal("recovery did not archive the original encrypted file")
	}
	plansAfter := daemon.daemon.settings.Subscriptions()
	if len(plansAfter) != 2 || plansAfter[0].credential() != reenteredAPIKey {
		t.Fatalf("plans after re-entry = %+v", plansAfter)
	}
	assertNoPlaintextUnder(t, dir, reenteredAPIKey)
	stop()
}

func TestCredentialsStatusRetriesKeyMissingAndRestoresMemory(t *testing.T) {
	dir := t.TempDir()
	kr := newCredentialFakeKeyring()
	store := openCredentialStore(t, dir, kr)
	state := legacyState()
	for _, plan := range state.Subscriptions {
		raw, _ := encodePlanSecret(plan)
		if err := store.Set(planSecretID(plan.ID), raw); err != nil {
			t.Fatalf("Set(plan) error = %v", err)
		}
	}
	if err := store.Set(botDiscordSecretID, state.Bot.Discord.Token); err != nil {
		t.Fatalf("Set(discord) error = %v", err)
	}
	writeLegacySettings(t, dir, sanitizeSettingsState(state))
	beforeEnc, err := os.ReadFile(filepath.Join(dir, secretstore.FileName))
	if err != nil {
		t.Fatalf("ReadFile(credentials.enc) error = %v", err)
	}
	kr.setUnavailable(true)

	opts := credentialStoreOptions(kr)
	opts.RetryInterval = time.Millisecond
	daemon, stop := startCredentialDaemon(t, dir, opts)
	defer stop()
	status := mustCredentialsStatus(t, daemon.client)
	if status.Ready || status.State != "key_missing" || !status.NeedsReentry {
		t.Fatalf("credentials.status = %+v, want key_missing needsReentry", status)
	}

	kr.setUnavailable(false)
	time.Sleep(5 * time.Millisecond)
	status = mustCredentialsStatus(t, daemon.client)
	if !status.Ready || status.State != "ready" {
		t.Fatalf("credentials.status after keyring returned = %+v, want ready", status)
	}
	settings := daemon.daemon.settings
	settings.mu.Lock()
	restored := cloneSettingsState(settings.state)
	settings.mu.Unlock()
	if len(restored.Subscriptions) != 2 {
		t.Fatalf("restored plans = %d, want 2", len(restored.Subscriptions))
	}
	if restored.Subscriptions[0].credential() != testAPIKey {
		t.Fatalf("restored plan API key = %q, want stored key", restored.Subscriptions[0].credential())
	}
	if restored.Subscriptions[1].credential() != legacyAccessToken {
		t.Fatalf("restored plan access token = %q, want stored token", restored.Subscriptions[1].credential())
	}
	if restored.Bot.Discord.Token != legacyDiscord {
		t.Fatalf("restored discord token = %q, want stored token", restored.Bot.Discord.Token)
	}
	plans := mustListSubscriptions(t, daemon.client)
	for _, plan := range plans {
		if !plan.HasCredential || plan.CredentialState != client.CredentialStateStored {
			t.Fatalf("plan %s = %+v, want stored credential", plan.ID, plan)
		}
	}
	afterEnc, err := os.ReadFile(filepath.Join(dir, secretstore.FileName))
	if err != nil {
		t.Fatalf("ReadFile(credentials.enc) after retry error = %v", err)
	}
	if !bytes.Equal(beforeEnc, afterEnc) {
		t.Fatal("credential status retry rewrote the encrypted file")
	}
	if _, err := os.Stat(filepath.Join(dir, secretstore.FileName+".lost")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat(credentials.enc.lost) error = %v, want ErrNotExist", err)
	}
	assertNoPlaintextUnder(t, dir, testAPIKey, legacyAccessToken, legacyDiscord)
}

func TestSettingsKeyDemandRetriesKeyMissingAndRestoresMemory(t *testing.T) {
	dir := t.TempDir()
	kr := newCredentialFakeKeyring()
	store := openCredentialStore(t, dir, kr)
	state := legacyState()
	for _, plan := range state.Subscriptions {
		raw, _ := encodePlanSecret(plan)
		if err := store.Set(planSecretID(plan.ID), raw); err != nil {
			t.Fatalf("Set(plan) error = %v", err)
		}
	}
	if err := store.Set(botDiscordSecretID, state.Bot.Discord.Token); err != nil {
		t.Fatalf("Set(discord) error = %v", err)
	}
	writeLegacySettings(t, dir, sanitizeSettingsState(state))
	kr.setUnavailable(true)

	opts := credentialStoreOptions(kr)
	opts.RetryInterval = time.Millisecond
	daemon, stop := startCredentialDaemon(t, dir, opts)
	defer stop()

	kr.setUnavailable(false)
	time.Sleep(5 * time.Millisecond)
	plan, model, ok := daemon.daemon.settings.WorkBeeTarget()
	if !ok || model != "gpt-plan" || plan.credential() != testAPIKey {
		t.Fatalf("WorkBeeTarget() = %q, %q, %v; want plan credential restored", plan.credential(), model, ok)
	}
	settings := daemon.daemon.settings
	settings.mu.Lock()
	restored := cloneSettingsState(settings.state)
	settings.mu.Unlock()
	if restored.Subscriptions[1].credential() != legacyAccessToken {
		t.Fatalf("restored access token = %q, want stored token", restored.Subscriptions[1].credential())
	}
	if restored.Bot.Discord.Token != legacyDiscord {
		t.Fatalf("restored discord token = %q, want stored token", restored.Bot.Discord.Token)
	}
	status := mustCredentialsStatus(t, daemon.client)
	if !status.Ready || status.State != "ready" {
		t.Fatalf("credentials.status = %+v, want ready", status)
	}
	assertNoPlaintextUnder(t, dir, testAPIKey, legacyAccessToken, legacyDiscord)
}

func TestCorruptDaemonRecoveryArchivesOldKeyringKey(t *testing.T) {
	dir := t.TempDir()
	kr := newCredentialFakeKeyring()
	store := openCredentialStore(t, dir, kr)
	state := legacyState()
	for _, plan := range state.Subscriptions {
		raw, _ := encodePlanSecret(plan)
		if err := store.Set(planSecretID(plan.ID), raw); err != nil {
			t.Fatalf("Set(plan) error = %v", err)
		}
	}
	if err := store.Set(botDiscordSecretID, state.Bot.Discord.Token); err != nil {
		t.Fatalf("Set(discord) error = %v", err)
	}
	writeLegacySettings(t, dir, sanitizeSettingsState(state))
	kr.mu.Lock()
	var oldMasterKey string
	for key, value := range kr.values {
		if strings.Contains(key, "\x00master-key-") {
			oldMasterKey = value
		}
	}
	kr.mu.Unlock()
	if oldMasterKey == "" {
		t.Fatal("keyring has no master key before corruption")
	}
	encPath := filepath.Join(dir, secretstore.FileName)
	corrupt := []byte("{not-json")
	if err := os.WriteFile(encPath, corrupt, 0o600); err != nil {
		t.Fatalf("WriteFile(credentials.enc) error = %v", err)
	}

	daemon, stop := startCredentialDaemon(t, dir, credentialStoreOptions(kr))
	defer stop()
	status := mustCredentialsStatus(t, daemon.client)
	if status.State != "corrupt" || status.Ready {
		t.Fatalf("credentials.status = %+v, want corrupt", status)
	}
	enabled := true
	_, err := daemon.client.UpsertSubscription(context.Background(), client.SubscriptionUpsertParams{
		ID:           "plan-openai",
		Name:         "OpenAI plan",
		Kind:         "openai",
		BaseURL:      "https://gateway.example/v1",
		APIKey:       reenteredAPIKey,
		WireProtocol: "openai",
		Models:       []client.ModelInfo{{ID: "gpt-plan"}},
		Enabled:      &enabled,
	})
	if err != nil {
		t.Fatalf("UpsertSubscription() error = %v", err)
	}
	archived, err := os.ReadFile(encPath + ".lost")
	if err != nil {
		t.Fatalf("ReadFile(credentials.enc.lost) error = %v", err)
	}
	if !bytes.Equal(corrupt, archived) {
		t.Fatal("recovery did not archive the unreadable encrypted file")
	}
	kr.mu.Lock()
	var archivedKey, newKey string
	for key, value := range kr.values {
		if !strings.Contains(key, "\x00master-key-") {
			continue
		}
		if strings.HasSuffix(key, ".lost") {
			archivedKey = value
		} else {
			newKey = value
		}
	}
	kr.mu.Unlock()
	if archivedKey != oldMasterKey {
		t.Fatalf("archived keyring key = %q, want old master key", archivedKey)
	}
	if newKey == "" || newKey == oldMasterKey {
		t.Fatal("recovery did not store a new primary master key")
	}
	plansAfter := daemon.daemon.settings.Subscriptions()
	if len(plansAfter) != 2 || plansAfter[0].credential() != reenteredAPIKey {
		t.Fatalf("plans after recovery = %+v", plansAfter)
	}
	status = mustCredentialsStatus(t, daemon.client)
	if !status.Ready || status.State != "ready" {
		t.Fatalf("credentials.status after recovery = %+v, want ready", status)
	}
}

func TestKeyringUnavailableDaemonUsesFallbackAndReportsIt(t *testing.T) {
	dir := t.TempDir()
	kr := newCredentialFakeKeyring()
	kr.setUnavailable(true)
	daemon, stop := startCredentialDaemon(t, dir, credentialStoreOptions(kr))
	defer stop()
	enabled := true
	_, err := daemon.client.UpsertSubscription(context.Background(), client.SubscriptionUpsertParams{
		ID:           "plan-fallback",
		Name:         "Fallback plan",
		Kind:         "openai",
		BaseURL:      "https://fallback.example/v1",
		APIKey:       fallbackAPIKey,
		WireProtocol: "openai",
		Models:       []client.ModelInfo{{ID: "fallback-model"}},
		Enabled:      &enabled,
	})
	if err != nil {
		t.Fatalf("UpsertSubscription() error = %v", err)
	}
	status := mustCredentialsStatus(t, daemon.client)
	if !status.Ready || status.Backend != "key_file" || !status.Fallback {
		t.Fatalf("credentials.status = %+v, want ready key_file fallback", status)
	}
	info, err := os.Stat(filepath.Join(dir, secretstore.KeyFileName))
	if err != nil {
		t.Fatalf("Stat(credentials.key) error = %v", err)
	}
	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o600 {
		t.Fatalf("credentials.key mode = %o, want 600", perm)
	}
	plans := mustListSubscriptions(t, daemon.client)
	if len(plans) != 1 || !plans[0].HasCredential || plans[0].CredentialState != client.CredentialStateStored {
		t.Fatalf("plans = %+v, want stored credential", plans)
	}
	assertNoPlaintextUnder(t, dir, fallbackAPIKey)
}

func TestDeletingPlanRemovesStoredSecret(t *testing.T) {
	dir := t.TempDir()
	kr := newCredentialFakeKeyring()
	daemon, stop := startCredentialDaemon(t, dir, credentialStoreOptions(kr))
	defer stop()
	enabled := true
	_, err := daemon.client.UpsertSubscription(context.Background(), client.SubscriptionUpsertParams{
		ID:           "plan-delete",
		Name:         "Delete plan",
		Kind:         "openai",
		BaseURL:      "https://delete.example/v1",
		APIKey:       deleteAPIKey,
		ExtraHeaders: map[string]string{"X-Secret-Header": deleteHeaderKey},
		WireProtocol: "openai",
		Models:       []client.ModelInfo{{ID: "delete-model"}},
		Enabled:      &enabled,
	})
	if err != nil {
		t.Fatalf("UpsertSubscription() error = %v", err)
	}
	raw, err := daemon.daemon.secrets.Get(planSecretID("plan-delete"))
	if err != nil || !strings.Contains(raw, deleteAPIKey) {
		t.Fatalf("stored plan secret = %q err=%v", raw, err)
	}
	if _, err := daemon.client.DeleteSubscription(context.Background(), "plan-delete"); err != nil {
		t.Fatalf("DeleteSubscription() error = %v", err)
	}
	if _, err := daemon.daemon.secrets.Get(planSecretID("plan-delete")); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatalf("Get(deleted plan secret) error = %v, want ErrNotFound", err)
	}
	ids, err := daemon.daemon.secrets.IDs()
	if err != nil {
		t.Fatalf("IDs() error = %v", err)
	}
	for _, id := range ids {
		if id == planSecretID("plan-delete") {
			t.Fatalf("deleted plan secret is still listed in %v", ids)
		}
	}
	assertNoPlaintextUnder(t, dir, deleteAPIKey, deleteHeaderKey)
	if plans := mustListSubscriptions(t, daemon.client); len(plans) != 0 {
		t.Fatalf("plans after delete = %+v, want none", plans)
	}
}

func TestWorkBeeProcessEnvOnlyForWorkBee(t *testing.T) {
	dir := t.TempDir()
	kr := newCredentialFakeKeyring()
	daemon, stop := startCredentialDaemon(t, dir, credentialStoreOptions(kr))
	defer stop()
	enabled := true
	_, err := daemon.client.UpsertSubscription(context.Background(), client.SubscriptionUpsertParams{
		ID:           "plan-wb",
		Name:         "WorkBee plan",
		Kind:         "openai",
		BaseURL:      "https://workbee.example/v1",
		APIKey:       workbeeAPIKey,
		ExtraHeaders: map[string]string{"X-Tenant": "smile", "X-ZDR": "1"},
		WireProtocol: "openai",
		Models:       []client.ModelInfo{{ID: "wb-model"}},
		Enabled:      &enabled,
	})
	if err != nil {
		t.Fatalf("UpsertSubscription() error = %v", err)
	}
	if _, err := daemon.client.SetWorkBeeModel(context.Background(), "plan-wb/wb-model"); err != nil {
		t.Fatalf("SetWorkBeeModel() error = %v", err)
	}
	d := daemon.daemon
	env := d.workbeeProcessEnv(acp.AgentProfile{ProviderID: "workbee"})
	want := map[string]string{
		swarm.WorkBeeModelEnv:        "wb-model",
		swarm.WorkBeeProviderEnv:     "openai",
		swarm.WorkBeeBaseURLEnv:      "https://workbee.example/v1",
		swarm.WorkBeeAPIKeyEnv:       workbeeAPIKey,
		swarm.WorkBeeExtraHeadersEnv: `{"X-Tenant":"smile","X-ZDR":"1"}`,
	}
	for key, value := range want {
		if env.Set[key] != value {
			t.Errorf("workbee env %s = %q, want %q", key, env.Set[key], value)
		}
	}
	if len(env.Unset) != 0 {
		t.Errorf("workbee env unset = %v, want none", env.Unset)
	}
	managed := []string{
		swarm.WorkBeeModelEnv,
		swarm.WorkBeeProviderEnv,
		swarm.WorkBeeBaseURLEnv,
		swarm.WorkBeeAPIKeyEnv,
		swarm.WorkBeeExtraHeadersEnv,
	}
	for _, providerID := range []string{"opencode", "claude-code", "codex"} {
		other := d.workbeeProcessEnv(acp.AgentProfile{ProviderID: providerID})
		if len(other.Set) != 0 {
			t.Errorf("%s env set = %v, want none", providerID, other.Set)
		}
		for _, key := range managed {
			if !containsString(other.Unset, key) {
				t.Errorf("%s env unset = %v, want %s", providerID, other.Unset, key)
			}
		}
	}

	// Without a selected WorkBee model the injection stays empty so WorkBee
	// keeps its existing environment driven behaviour.
	if err := d.settings.SetWorkBeeModel(""); err != nil {
		t.Fatalf("clear WorkBee model error = %v", err)
	}
	env = d.workbeeProcessEnv(acp.AgentProfile{ProviderID: "workbee"})
	if len(env.Set) != 0 || len(env.Unset) != 0 {
		t.Fatalf("workbee env without selection = %+v, want empty", env)
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func mustCredentialsStatus(t *testing.T, local *client.LocalClient) client.CredentialStoreStatus {
	t.Helper()
	result, err := local.CredentialsStatus(context.Background())
	if err != nil {
		t.Fatalf("CredentialsStatus() error = %v", err)
	}
	return result
}

func mustListSubscriptions(t *testing.T, local *client.LocalClient) []client.SubscriptionPlanInfo {
	t.Helper()
	result, err := local.Subscriptions(context.Background())
	if err != nil {
		t.Fatalf("Subscriptions() error = %v", err)
	}
	return result
}

func startCredentialDaemon(t *testing.T, dir string, opts *secretstore.Options) (*testDaemon, func()) {
	t.Helper()
	daemon, err := New(Config{
		DataDir:     dir,
		SocketPath:  filepath.Join(shortSocketDir(t), testSocketName),
		Version:     "test",
		SecretStore: opts,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := daemon.Start(startContext(t)); err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		_ = daemon.Close(ctx)
		cancel()
		t.Fatalf("Start() error = %v", err)
	}
	local, err := client.NewLocalClient(client.LocalConfig{SocketPath: daemon.SocketPath()})
	if err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		_ = daemon.Close(ctx)
		cancel()
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	td := &testDaemon{daemon: daemon, socket: daemon.SocketPath(), dir: dir, client: local}
	var once sync.Once
	stop := func() {
		once.Do(func() {
			_ = local.Close()
			ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
			defer cancel()
			if err := daemon.Close(ctx); err != nil {
				t.Errorf("Close() error = %v", err)
			}
		})
	}
	t.Cleanup(stop)
	return td, stop
}

type recordedProviderRequest struct {
	Path          string
	Authorization string
	Tenant        string
	Body          string
}

func TestNewWorkBeeBrokerUsesSelectedPlanForRuns(t *testing.T) {
	var mu sync.Mutex
	var requests []recordedProviderRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, recordedProviderRequest{
			Path:          r.URL.Path,
			Authorization: r.Header.Get("Authorization"),
			Tenant:        r.Header.Get("X-Tenant"),
			Body:          string(body),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"done\"},\"finish_reason\":null}]}\n\n")
		io.WriteString(w, "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	dir := t.TempDir()
	kr := newCredentialFakeKeyring()
	writeLegacySettings(t, dir, settingsState{
		Theme: DefaultThemeID,
		Subscriptions: []storedSubscriptionPlan{{
			ID:           "plan-run",
			Kind:         "openai",
			WireProtocol: "openai",
			BaseURL:      server.URL + "/custom/base",
			APIKey:       brokerAPIKey,
			ExtraHeaders: map[string]string{"X-Tenant": "broker-tenant"},
			Models:       []storedModelDescriptor{{ID: "selected-model-4002"}},
			Enabled:      true,
		}},
		WorkBeeModel: "plan-run/selected-model-4002",
	})
	store := openCredentialStore(t, dir, kr)
	settings, err := loadSettings(filepath.Join(dir, settingsFileName), withSecretStore(store))
	if err != nil {
		t.Fatalf("loadSettings() error = %v", err)
	}

	d := &Daemon{settings: settings, now: time.Now}
	broker, err := d.newWorkBeeBroker(swarm.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("newWorkBeeBroker() error = %v", err)
	}
	t.Cleanup(func() { _ = broker.Close(context.Background()) })
	worktree := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	run, err := broker.Spawn(ctx, swarm.RunSpec{
		RunID:        "run-1",
		Prompt:       "answer briefly",
		WorktreePath: worktree,
		Budget:       swarm.BudgetSpec{MaxSteps: 1},
	})
	if err != nil {
		t.Fatalf("Spawn() error = %v", err)
	}
	select {
	case <-run.Done():
	case <-ctx.Done():
		t.Fatalf("run did not finish: %v", ctx.Err())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) == 0 {
		t.Fatal("fake provider received no request")
	}
	first := requests[0]
	if first.Path != "/custom/base/chat/completions" {
		t.Errorf("request path = %q, want configured base URL path", first.Path)
	}
	if first.Authorization != "Bearer "+brokerAPIKey {
		t.Errorf("Authorization = %q, want configured key", first.Authorization)
	}
	if first.Tenant != "broker-tenant" {
		t.Errorf("X-Tenant = %q, want configured extra header", first.Tenant)
	}
	if !strings.Contains(first.Body, `"model":"selected-model-4002"`) {
		t.Errorf("request body = %s, want the selected WorkBee model", first.Body)
	}
}

// TestStoreThatReturnsDuringAnEditKeepsTheOtherCredentials enters one credential
// at the moment the keyring answers again: the others were never in memory, and
// must be there afterwards.
func TestStoreThatReturnsDuringAnEditKeepsTheOtherCredentials(t *testing.T) {
	dir := t.TempDir()
	kr := newCredentialFakeKeyring()
	store := openCredentialStore(t, dir, kr)
	state := legacyState()
	for _, plan := range state.Subscriptions {
		raw, _ := encodePlanSecret(plan)
		if err := store.Set(planSecretID(plan.ID), raw); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Set(botDiscordSecretID, legacyDiscord); err != nil {
		t.Fatal(err)
	}
	writeLegacySettings(t, dir, sanitizeSettingsState(state))

	kr.setUnavailable(true)
	opts := credentialStoreOptions(kr)
	opts.RetryInterval = time.Hour
	locked, err := secretstore.Open(dir, *opts)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := loadSettings(filepath.Join(dir, settingsFileName), withSecretStore(locked))
	if err != nil {
		t.Fatal(err)
	}
	kr.setUnavailable(false)
	if err := settings.Update(func(state *settingsState) error {
		state.Subscriptions[0].APIKey = reenteredAPIKey
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	plans := settings.Subscriptions()
	if plans[0].credential() != reenteredAPIKey || plans[1].credential() != legacyAccessToken {
		t.Errorf("credentials = %q and %q, want the new one and the kept one", plans[0].credential(), plans[1].credential())
	}
	if got := settings.Bot().Discord.Token; got != legacyDiscord {
		t.Errorf("bot token = %q, want the kept one", got)
	}
	assertNoPlaintextUnder(t, dir, reenteredAPIKey, legacyAccessToken, legacyDiscord)
}

// TestCredentialsNeverReachSettingsWhenTheStoreBreaks covers a credential file
// that breaks while the daemon runs. The credentials are still in memory then,
// and the next change of any other setting must not write them out.
func TestCredentialsNeverReachSettingsWhenTheStoreBreaks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, settingsFileName)
	store := openCredentialStore(t, dir, newCredentialFakeKeyring())
	settings, err := loadSettings(path, withSecretStore(store))
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.SetSubscriptions(legacyState().Subscriptions); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, secretstore.FileName), []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.IDs(); !errors.Is(err, secretstore.ErrCorrupt) {
		t.Fatalf("IDs() = %v, want a broken store", err)
	}
	// It broke before the daemon had read all of it, so the daemon does not
	// replace it.
	settings.absorbed = false
	if err := settings.SetCustomAgents([]acp.CustomAgentSpec{{ID: "mine", Command: "mine"}}); err != nil {
		t.Fatal(err)
	}
	if err := settings.SetTheme(DefaultThemeID); err != nil {
		t.Fatal(err)
	}
	assertNoPlaintextUnder(t, dir, testAPIKey, legacyAccessToken)

	// The next start asks for the credentials again.
	again, err := loadSettings(path, withSecretStore(openCredentialStore(t, dir, newCredentialFakeKeyring())))
	if err != nil {
		t.Fatal(err)
	}
	for _, plan := range again.Subscriptions() {
		if !plan.CredentialStored || plan.credential() != "" {
			t.Errorf("plan %s: stored = %v, want one that lost its credential", plan.ID, plan.CredentialStored)
		}
	}
}

// TestPlaintextStaysUntilTheStoreTakesItOver covers the settings of an older
// version next to a store that can not be read: they hold the only copy.
func TestPlaintextStaysUntilTheStoreTakesItOver(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, settingsFileName)
	if err := os.WriteFile(filepath.Join(dir, secretstore.FileName), []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeLegacySettings(t, dir, legacyState())
	settings, err := loadSettings(path, withSecretStore(openCredentialStore(t, dir, newCredentialFakeKeyring())))
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.SetCustomAgents([]acp.CustomAgentSpec{{ID: "mine", Command: "mine"}}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(testAPIKey)) {
		t.Error("the only copy of a credential is gone")
	}
}
