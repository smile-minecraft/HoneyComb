package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/secretstore"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

const (
	storeAPIKey      = "sk-from-the-encrypted-store"
	storeAccessToken = "token-from-the-encrypted-store"
	storeDiscord     = "discord-from-the-encrypted-store"
)

// credentials names every credential of the two test plans and the bot.
type credentials struct {
	apiKey, header, accessToken, discord string
}

// orElse fills the credentials c does not have from other.
func (c credentials) orElse(other credentials) credentials {
	pick := func(a, b string) string {
		if a != "" {
			return a
		}
		return b
	}
	return credentials{
		apiKey:      pick(c.apiKey, other.apiKey),
		header:      pick(c.header, other.header),
		accessToken: pick(c.accessToken, other.accessToken),
		discord:     pick(c.discord, other.discord),
	}
}

// state returns the settings of the two test plans with these credentials.
func (c credentials) state() settingsState {
	state := legacyState()
	state.Subscriptions[0].APIKey = c.apiKey
	state.Subscriptions[0].ExtraHeaders = nil
	if c.header != "" {
		state.Subscriptions[0].ExtraHeaders = map[string]string{"X-Tenant": c.header}
	}
	state.Subscriptions[1].AccessToken = c.accessToken
	state.Bot.Discord.Token = c.discord
	state.Bot.Telegram.Token = ""
	return state
}

// credentialsOf reads the credentials back from a settings store.
func credentialsOf(settings *settingsStore) credentials {
	var out credentials
	for _, plan := range settings.Subscriptions() {
		switch plan.ID {
		case "plan-openai":
			out.apiKey, out.header = plan.APIKey, plan.ExtraHeaders["X-Tenant"]
		case "plan-gateway":
			out.accessToken = plan.AccessToken
		}
	}
	out.discord = settings.Bot().Discord.Token
	return out
}

// TestNoStateOfTheTwoFilesLosesACredential goes through every combination of
// what settings.json holds, what happened to the encrypted file and what the
// user changes then. After the change and another start, every credential that
// could be read at any moment is still there, and the change is in effect.
func TestNoStateOfTheTwoFilesLosesACredential(t *testing.T) {
	inPlaintext := credentials{testAPIKey, "smile", legacyAccessToken, legacyDiscord}
	inStore := credentials{storeAPIKey, "stored", storeAccessToken, storeDiscord}

	// setup prepares the encrypted file, and later is what happens to it while
	// the daemon runs. readable is what the file gives, at the start or later.
	// unwriteable is a store the daemon must not replace on its own: what it
	// holds may still become readable.
	type fileState struct {
		name        string
		setup       func(t *testing.T, dir string, kr *credentialFakeKeyring)
		later       func(t *testing.T, dir string, kr *credentialFakeKeyring)
		readable    credentials
		unwriteable bool
		breaksAgain bool
		// back makes the file readable again before the last start. What it
		// holds is still wanted then, unless a new credential replaced it.
		back func(kr *credentialFakeKeyring)
	}
	write := func(t *testing.T, dir string, kr *credentialFakeKeyring, c credentials) {
		t.Helper()
		if err := openCredentialStore(t, dir, kr).PutMany(collectStateSecrets(c.state())); err != nil {
			t.Fatal(err)
		}
	}
	encrypted := func(dir string) string { return filepath.Join(dir, secretstore.FileName) }
	breakFile := func(t *testing.T, dir string, _ *credentialFakeKeyring) {
		t.Helper()
		if err := os.WriteFile(encrypted(dir), []byte("broken"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	removeFile := func(t *testing.T, dir string, _ *credentialFakeKeyring) {
		t.Helper()
		if err := os.Remove(encrypted(dir)); err != nil {
			t.Fatal(err)
		}
	}
	full := func(t *testing.T, dir string, kr *credentialFakeKeyring) { write(t, dir, kr, inStore) }
	broken := func(t *testing.T, dir string, kr *credentialFakeKeyring) {
		full(t, dir, kr)
		breakFile(t, dir, kr)
	}
	keyringAway := func(t *testing.T, dir string, kr *credentialFakeKeyring) {
		full(t, dir, kr)
		kr.setUnavailable(true)
	}
	// restore puts a copy of the file back that holds only these credentials.
	restore := func(c credentials) func(*testing.T, string, *credentialFakeKeyring) {
		return func(t *testing.T, dir string, kr *credentialFakeKeyring) {
			t.Helper()
			if err := os.Remove(encrypted(dir)); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			write(t, dir, kr, c)
		}
	}
	onlyOpenAI := credentials{apiKey: storeAPIKey, header: "stored"}
	onlyGateway := credentials{accessToken: storeAccessToken}

	files := []fileState{
		{name: "no file"},
		{name: "good", setup: full, readable: inStore},
		{name: "only one plan", setup: restore(onlyOpenAI), readable: onlyOpenAI},
		{name: "broken", setup: broken, unwriteable: true},
		{name: "broken then removed", setup: broken, later: removeFile, unwriteable: true},
		{name: "broken then restored", setup: broken, later: restore(inStore), readable: inStore, unwriteable: true},
		{name: "broken then partly restored", setup: broken, later: restore(onlyOpenAI), readable: onlyOpenAI, unwriteable: true},
		{name: "broken then the other plan restored", setup: broken, later: restore(onlyGateway), readable: onlyGateway, unwriteable: true},
		{name: "missing then restored", later: restore(inStore), readable: inStore},
		{name: "key lost", setup: func(t *testing.T, dir string, kr *credentialFakeKeyring) {
			full(t, dir, kr)
			kr.removeAll()
		}, unwriteable: true},
		{name: "keyring away", setup: keyringAway, unwriteable: true},
		{name: "keyring away until the next start", setup: keyringAway, unwriteable: true, back: func(kr *credentialFakeKeyring) {
			kr.setUnavailable(false)
		}},
		{name: "keyring back", setup: keyringAway, later: func(_ *testing.T, _ string, kr *credentialFakeKeyring) {
			kr.setUnavailable(false)
		}, readable: inStore, unwriteable: true},
		{name: "breaks while running", setup: full, later: breakFile, readable: inStore},
		{name: "breaks twice while running", setup: full, later: breakFile, readable: inStore, breaksAgain: true},
		{name: "removed while running", setup: full, later: removeFile, readable: inStore},
	}
	type edit struct {
		name   string
		mutate func(*settingsState) error
		// want is what is left of the credentials after the edit.
		want func(credentials) credentials
		// enters is whether the edit gives the daemon a new credential.
		enters bool
	}
	edits := []edit{
		{name: "new key", enters: true,
			mutate: func(s *settingsState) error { s.Subscriptions[0].APIKey = reenteredAPIKey; return nil },
			want:   func(c credentials) credentials { c.apiKey = reenteredAPIKey; return c }},
		{name: "new header", enters: true,
			mutate: func(s *settingsState) error {
				s.Subscriptions[0].ExtraHeaders = map[string]string{"X-Tenant": "entered"}
				return nil
			},
			want: func(c credentials) credentials { c.header = "entered"; return c }},
		{name: "new bot token", enters: true,
			mutate: func(s *settingsState) error { s.Bot.Discord.Token = reenteredAPIKey; return nil },
			want:   func(c credentials) credentials { c.discord = reenteredAPIKey; return c }},
		{name: "another setting",
			mutate: func(s *settingsState) error {
				s.CustomAgents = []acp.CustomAgentSpec{{ID: "mine", Command: "mine"}}
				return nil
			},
			want: func(c credentials) credentials { return c }},
		{name: "remove a plan",
			mutate: func(s *settingsState) error { s.Subscriptions = s.Subscriptions[1:]; return nil },
			want:   func(c credentials) credentials { c.apiKey, c.header = "", ""; return c }},
	}

	for _, plaintext := range []bool{false, true} {
		for _, file := range files {
			for _, edit := range edits {
				name := "settings without credentials"
				held := credentials{}
				if plaintext {
					name, held = "settings with credentials", inPlaintext
				}
				t.Run(name+"/"+file.name+"/"+edit.name, func(t *testing.T) {
					t.Parallel()
					dir := t.TempDir()
					path := filepath.Join(dir, settingsFileName)
					kr := newCredentialFakeKeyring()
					if file.setup != nil {
						file.setup(t, dir, kr)
					}
					toWrite := held.state()
					if !plaintext {
						toWrite = sanitizeSettingsState(inStore.state())
					}
					writeLegacySettings(t, dir, toWrite)

					opts := credentialStoreOptions(kr)
					opts.RetryInterval = time.Hour
					store, err := secretstore.Open(dir, *opts)
					if err != nil {
						t.Fatal(err)
					}
					settings, err := loadSettings(path, withSecretStore(store))
					if err != nil {
						t.Fatal(err)
					}
					if file.later != nil {
						file.later(t, dir, kr)
					}
					if err := settings.Update(edit.mutate); err != nil {
						t.Fatalf("Update() = %v", err)
					}
					// It must also survive changes that have nothing to do with
					// it, and a file that breaks between them.
					if file.breaksAgain {
						breakFile(t, dir, kr)
					}
					if err := settings.SetTheme(DefaultThemeID); err != nil {
						t.Fatal(err)
					}

					noPlaintext := func() {
						t.Helper()
						if !file.unwriteable || edit.enters {
							assertNoPlaintextUnder(t, dir, testAPIKey, legacyAccessToken, legacyDiscord,
								storeAPIKey, storeAccessToken, storeDiscord, reenteredAPIKey)
						}
					}
					// The running daemon has to clean up, not the next start.
					noPlaintext()
					want := edit.want(held.orElse(file.readable))
					if running := credentialsOf(settings); running != want && (edit.enters || !file.unwriteable) {
						t.Errorf("running daemon has %+v, want %+v", running, want)
					}
					if file.back != nil {
						file.back(kr)
						if !edit.enters {
							want = edit.want(held.orElse(inStore))
						}
					}
					again, err := loadSettings(path, withSecretStore(openCredentialStore(t, dir, kr)))
					if err != nil {
						t.Fatal(err)
					}
					if got := credentialsOf(again); got != want {
						t.Errorf("after a restart: %+v, want %+v", got, want)
					}
					noPlaintext()
				})
			}
		}
	}
}

// TestRemovedCredentialsStayRemoved clears credentials of a plan and a bot that
// stay. The encrypted file has them still when the change is written.
func TestRemovedCredentialsStayRemoved(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, settingsFileName)
	kr := newCredentialFakeKeyring()
	writeLegacySettings(t, dir, credentials{testAPIKey, "smile", legacyAccessToken, legacyDiscord}.state())
	settings, err := loadSettings(path, withSecretStore(openCredentialStore(t, dir, kr)))
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Update(func(state *settingsState) error {
		state.Subscriptions[0].ExtraHeaders = nil
		state.Subscriptions[1].AccessToken = ""
		state.Bot.Discord.Token = ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := settings.SetTheme(DefaultThemeID); err != nil {
		t.Fatal(err)
	}
	store := openCredentialStore(t, dir, kr)
	again, err := loadSettings(path, withSecretStore(store))
	if err != nil {
		t.Fatal(err)
	}
	want := credentials{apiKey: testAPIKey}
	if got := credentialsOf(settings); got != want {
		t.Errorf("running daemon has %+v, want %+v", got, want)
	}
	if got := credentialsOf(again); got != want {
		t.Errorf("after a restart: %+v, want %+v", got, want)
	}
	if ids, err := store.IDs(); err != nil || len(ids) != 1 {
		t.Errorf("the store holds %v (%v), want only the key that is left", ids, err)
	}
}

// gatewayCredentials reads every credential of plan-gateway.
func gatewayCredentials(t *testing.T, settings *settingsStore) credentials {
	t.Helper()
	plans := settings.Subscriptions()
	index, ok := findStoredPlan(plans, "plan-gateway")
	if !ok {
		return credentials{}
	}
	plan := plans[index]
	return credentials{apiKey: plan.APIKey, header: plan.ExtraHeaders["X-Tenant"], accessToken: plan.AccessToken}
}

// TestCredentialsOfOnePlanInBothFiles starts with a plan whose credentials are
// split between settings.json and the encrypted file.
func TestCredentialsOfOnePlanInBothFiles(t *testing.T) {
	all := credentials{apiKey: "sk-split", header: "tenant-split", accessToken: "token-split"}
	withGateway := func(c credentials) settingsState {
		state := credentials{}.state()
		plan := &state.Subscriptions[1]
		plan.APIKey, plan.AccessToken = c.apiKey, c.accessToken
		if c.header != "" {
			plan.ExtraHeaders = map[string]string{"X-Tenant": c.header}
		}
		return state
	}
	for name, plaintext := range map[string]credentials{
		"key in settings":     {apiKey: all.apiKey},
		"token in settings":   {accessToken: all.accessToken},
		"headers in settings": {header: all.header},
	} {
		for _, later := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/readable later %v", name, later), func(t *testing.T) {
				encrypted := all
				if plaintext.apiKey != "" {
					encrypted.apiKey = ""
				}
				if plaintext.accessToken != "" {
					encrypted.accessToken = ""
				}
				if plaintext.header != "" {
					encrypted.header = ""
				}
				dir := t.TempDir()
				path := filepath.Join(dir, settingsFileName)
				kr := newCredentialFakeKeyring()
				if err := openCredentialStore(t, dir, kr).PutMany(collectStateSecrets(withGateway(encrypted))); err != nil {
					t.Fatal(err)
				}
				writeLegacySettings(t, dir, withGateway(plaintext))
				kr.setUnavailable(later)
				settings, err := loadSettings(path, withSecretStore(openCredentialStore(t, dir, kr)))
				if err != nil {
					t.Fatal(err)
				}
				// A change of something else while the store is away.
				if err := settings.SetCustomAgents([]acp.CustomAgentSpec{{ID: "mine", Command: "mine"}}); err != nil {
					t.Fatal(err)
				}
				kr.setUnavailable(false)
				again, err := loadSettings(path, withSecretStore(openCredentialStore(t, dir, kr)))
				if err != nil {
					t.Fatal(err)
				}
				if got := gatewayCredentials(t, again); got != all {
					t.Errorf("after a restart: %+v, want %+v", got, all)
				}
				assertNoPlaintextUnder(t, dir, all.apiKey, all.header, all.accessToken)
			})
		}
	}
}

// TestRemovedWhileTheKeyringIsAway removes credentials that only the encrypted
// file has while nobody can read it. They must not come back with the keyring,
// neither in the same daemon nor after a restart.
func TestRemovedWhileTheKeyringIsAway(t *testing.T) {
	importPlan := func(t *testing.T, local *client.LocalClient, id string) {
		t.Helper()
		document := `{"subscriptions":[{"id":"` + id + `","name":"Imported","kind":"google","authType":"subscription",` +
			`"authPolicy":"acp_only","models":[{"id":"gemini-plan"}],"enabled":true}]}`
		if _, err := local.ImportSubscriptions(testContext(t), document); err != nil {
			t.Fatalf("ImportSubscriptions() = %v", err)
		}
	}
	remove := func(t *testing.T, local *client.LocalClient, id string) {
		t.Helper()
		if _, err := local.DeleteSubscription(testContext(t), id); err != nil {
			t.Fatalf("DeleteSubscription() = %v", err)
		}
	}
	for _, test := range []struct {
		name string
		// headersOnly leaves the gateway plan without a key or token.
		headersOnly bool
		change      func(*testing.T, *client.LocalClient)
		gone        []string
	}{
		{name: "import without a credential", change: func(t *testing.T, local *client.LocalClient) {
			importPlan(t, local, "plan-gateway")
		}, gone: []string{planSecretID("plan-gateway")}},
		{name: "import over a plan with headers only", headersOnly: true, change: func(t *testing.T, local *client.LocalClient) {
			importPlan(t, local, "plan-gateway")
		}, gone: []string{planSecretID("plan-gateway")}},
		{name: "delete", change: func(t *testing.T, local *client.LocalClient) {
			remove(t, local, "plan-gateway")
		}, gone: []string{planSecretID("plan-gateway")}},
		{name: "delete and add one of the same name", change: func(t *testing.T, local *client.LocalClient) {
			remove(t, local, "plan-gateway")
			importPlan(t, local, "plan-gateway")
		}, gone: []string{planSecretID("plan-gateway")}},
	} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/restart %v", test.name, restart), func(t *testing.T) {
				dir := t.TempDir()
				path := filepath.Join(dir, settingsFileName)
				kr := newCredentialFakeKeyring()
				stored := credentials{storeAPIKey, "stored", storeAccessToken, storeDiscord}.state()
				stored.Subscriptions[1].ExtraHeaders = map[string]string{"X-Tenant": "gateway-tenant"}
				if test.headersOnly {
					stored.Subscriptions[1].AccessToken = ""
				}
				stored.Bot.Discord.Enabled = false
				if err := openCredentialStore(t, dir, kr).PutMany(collectStateSecrets(stored)); err != nil {
					t.Fatal(err)
				}
				for i := range stored.Subscriptions {
					stored.Subscriptions[i].CredentialStored = stored.Subscriptions[i].credential() != ""
				}
				writeLegacySettings(t, dir, sanitizeSettingsState(stored))

				kr.setUnavailable(true)
				opts := credentialStoreOptions(kr)
				opts.RetryInterval = time.Nanosecond
				td, stop := startCredentialDaemon(t, dir, opts)
				test.change(t, td.client)
				kr.setUnavailable(false)
				settings := td.daemon.settings
				if restart {
					stop()
					var err error
					if settings, err = loadSettings(path, withSecretStore(openCredentialStore(t, dir, kr))); err != nil {
						t.Fatal(err)
					}
				} else if err := settings.RefreshSecrets(); err != nil {
					t.Fatal(err)
				}

				if got := gatewayCredentials(t, settings); got != (credentials{}) {
					t.Errorf("the removed credentials came back: %+v", got)
				}
				want := credentials{apiKey: storeAPIKey, header: "stored", discord: storeDiscord}
				if got := credentialsOf(settings); got != want {
					t.Errorf("credentials = %+v, want %+v", got, want)
				}
				stop()
				ids, err := openCredentialStore(t, dir, kr).IDs()
				if err != nil {
					t.Fatal(err)
				}
				for _, id := range test.gone {
					if slices.Contains(ids, id) {
						t.Errorf("the encrypted file still has %s", id)
					}
				}
				if raw, err := os.ReadFile(path); err != nil || bytes.Contains(raw, []byte("removedCredentials")) {
					t.Errorf("settings.json still lists what was removed (%v): %s", err, raw)
				}
			})
		}
	}
}

// TestPlaintextRemovedWhileTheKeyringIsAway clears and replaces credentials the
// daemon has in memory while the encrypted file, which has older ones in the
// same places, can not be read.
func TestPlaintextRemovedWhileTheKeyringIsAway(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, settingsFileName)
	kr := newCredentialFakeKeyring()
	inStore := credentials{storeAPIKey, "stored", storeAccessToken, storeDiscord}
	if err := openCredentialStore(t, dir, kr).PutMany(collectStateSecrets(inStore.state())); err != nil {
		t.Fatal(err)
	}
	// Only the encrypted file has the key of the first plan.
	writeLegacySettings(t, dir, credentials{"", "smile", legacyAccessToken, legacyDiscord}.state())
	kr.setUnavailable(true)
	settings, err := loadSettings(path, withSecretStore(openCredentialStore(t, dir, kr)))
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Update(func(state *settingsState) error {
		state.Subscriptions[0].ExtraHeaders = nil
		state.Subscriptions[1].AccessToken = ""
		state.Bot.Discord.Token = ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	kr.setUnavailable(false)
	store := openCredentialStore(t, dir, kr)
	again, err := loadSettings(path, withSecretStore(store))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := credentialsOf(again), (credentials{apiKey: storeAPIKey}); got != want {
		t.Errorf("after the keyring came back: %+v, want %+v", got, want)
	}
	if ids, err := store.IDs(); err != nil || !slices.Equal(ids, []string{planSecretID("plan-openai")}) {
		t.Errorf("the store holds %v (%v), want only the key that is left", ids, err)
	}
}

// TestNewTokenReplacesAKeyNobodyCouldRead enters a token for a plan whose key
// is in a store that becomes readable during that change.
func TestNewTokenReplacesAKeyNobodyCouldRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, settingsFileName)
	kr := newCredentialFakeKeyring()
	stored := credentials{storeAPIKey, "stored", storeAccessToken, storeDiscord}.state()
	if err := openCredentialStore(t, dir, kr).PutMany(collectStateSecrets(stored)); err != nil {
		t.Fatal(err)
	}
	writeLegacySettings(t, dir, sanitizeSettingsState(stored))
	kr.setUnavailable(true)
	settings, err := loadSettings(path, withSecretStore(openCredentialStore(t, dir, kr)))
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Update(func(state *settingsState) error {
		kr.setUnavailable(false)
		plan, err := subscriptionPlanFromUpsert(state.Subscriptions, "plan-openai",
			client.SubscriptionUpsertParams{ID: "plan-openai", AccessToken: "token-entered"})
		if err != nil {
			return err
		}
		state.Subscriptions = replaceStoredPlan(state.Subscriptions, plan)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	again, err := loadSettings(path, withSecretStore(openCredentialStore(t, dir, kr)))
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]*settingsStore{"running": settings, "restarted": again} {
		plan := s.Subscriptions()[0]
		if plan.APIKey != "" || plan.AccessToken != "token-entered" || plan.ExtraHeaders["X-Tenant"] != "stored" {
			t.Errorf("%s: key %q, token %q, headers %v, want only the new token with the stored headers",
				name, plan.APIKey, plan.AccessToken, plan.ExtraHeaders)
		}
		if got := credentialsOf(s); got.accessToken != storeAccessToken || got.discord != storeDiscord {
			t.Errorf("%s: the other credentials are gone: %+v", name, got)
		}
	}
}

// TestNewPlanDoesNotInheritALeftoverCredential adds a plan whose name the
// encrypted file still knows from a plan that is long gone.
func TestNewPlanDoesNotInheritALeftoverCredential(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, settingsFileName)
	kr := newCredentialFakeKeyring()
	plans := credentials{accessToken: storeAccessToken}.state().Subscriptions
	leftover := settingsState{Subscriptions: plans[1:]}
	if err := openCredentialStore(t, dir, kr).PutMany(collectStateSecrets(leftover)); err != nil {
		t.Fatal(err)
	}
	kr.setUnavailable(true)
	settings, err := loadSettings(path, withSecretStore(openCredentialStore(t, dir, kr)))
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.SetSubscriptions(sanitizeSettingsState(leftover).Subscriptions); err != nil {
		t.Fatal(err)
	}
	kr.setUnavailable(false)
	again, err := loadSettings(path, withSecretStore(openCredentialStore(t, dir, kr)))
	if err != nil {
		t.Fatal(err)
	}
	if got := gatewayCredentials(t, again); got != (credentials{}) {
		t.Errorf("the new plan got an old credential: %+v", got)
	}
}

// TestRemovedCredentialsOfAnyPlanName removes credentials of plans whose names
// have the separators of the names in the settings and the encrypted file.
func TestRemovedCredentialsOfAnyPlanName(t *testing.T) {
	for _, id := range []string{"plan#edge", "#apiKey", "a/b#accessToken", "plan/x"} {
		t.Run(strings.ReplaceAll(id, "/", "_"), func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, settingsFileName)
			kr := newCredentialFakeKeyring()
			plan := legacyState().Subscriptions[1]
			plan.ID, plan.APIKey, plan.CredentialStored = id, storeAPIKey, true
			stored := settingsState{Theme: DefaultThemeID, Subscriptions: []storedSubscriptionPlan{plan}}
			if err := openCredentialStore(t, dir, kr).PutMany(collectStateSecrets(stored)); err != nil {
				t.Fatal(err)
			}
			writeLegacySettings(t, dir, sanitizeSettingsState(stored))
			kr.setUnavailable(true)
			settings, err := loadSettings(path, withSecretStore(openCredentialStore(t, dir, kr)))
			if err != nil {
				t.Fatal(err)
			}
			if err := settings.Update(func(state *settingsState) error {
				plan.APIKey, plan.AccessToken, plan.CredentialStored = "", "", false
				state.importPlan(plan)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			kr.setUnavailable(false)
			// The first start drops the entry and forgets the removal, the next
			// one shows whether it is really gone.
			for start := range 2 {
				store := openCredentialStore(t, dir, kr)
				again, err := loadSettings(path, withSecretStore(store))
				if err != nil {
					t.Fatal(err)
				}
				if got := again.Subscriptions()[0]; got.credential() != "" {
					t.Errorf("start %d: the removed credential came back", start)
				}
				if ids, err := store.IDs(); err != nil || len(ids) != 0 {
					t.Errorf("start %d: the store holds %v (%v)", start, ids, err)
				}
			}
		})
	}
}
