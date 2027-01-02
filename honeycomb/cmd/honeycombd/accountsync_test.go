package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/accountcap"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/skillplacement"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// accountSkillsConfig is the capability settings of a test: the policy admits the
// skills it names, and the folder it names makes the store a configured one.
func accountSkillsConfig(enabled ...string) CapabilitiesConfig {
	return CapabilitiesConfig{
		Version: capabilitiesVersion,
		Skills:  ManagedSkillsConfig{Paths: []string{"/canonical-skills"}, Enabled: enabled},
	}
}

// writeCanonicalSkill writes one skill package into the canonical store of a data
// directory. It is the one copy a projection may come from.
func writeCanonicalSkill(t *testing.T, dataDir, name string) {
	t.Helper()
	dir := filepath.Join(dataDir, canonicalSkillsDirName, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create the canonical skill %q: %v", name, err)
	}
	body := "# " + name + "\n\nA skill a test projects into an account.\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatalf("write the canonical skill %q: %v", name, err)
	}
}

// releaseCanonicalSkills makes the canonical packages of a data directory
// writable again. The engine protects a managed package, which is what it is for,
// and the cleanup of a test can not sweep a folder it may not write to.
func releaseCanonicalSkills(t *testing.T, dataDir string) {
	t.Helper()
	root := filepath.Join(dataDir, canonicalSkillsDirName)
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			_ = os.Chmod(path, 0o755)
			return nil
		}
		_ = os.Chmod(path, 0o644)
		return nil
	})
}

// accountSyncDaemon is a daemon that keeps accounts and a capability store and
// nothing else: the capability projection needs no socket and no firewall, so a
// test of it stays small.
func accountSyncDaemon(t *testing.T, cfg CapabilitiesConfig) (*Daemon, string) {
	t.Helper()
	dir := t.TempDir()
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("encode the capability settings: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, capabilitiesFileName), raw, 0o600); err != nil {
		t.Fatalf("write the capability settings: %v", err)
	}
	accounts, err := openAgentAccounts(dir, nil)
	if err != nil {
		t.Fatalf("openAgentAccounts() error = %v", err)
	}
	capabilities, err := loadCapabilities(filepath.Join(dir, capabilitiesFileName))
	if err != nil {
		t.Fatalf("loadCapabilities() error = %v", err)
	}
	d := &Daemon{
		cfg:          Config{DataDir: dir},
		accounts:     accounts,
		capabilities: capabilities,
		logger:       slog.New(slog.DiscardHandler),
	}
	t.Cleanup(func() { releaseCanonicalSkills(t, dir) })
	return d, dir
}

// startAccountSkillsDaemon starts a whole daemon whose capability store already
// admits the skills of a test, so the accounts of it have something to project
// and a capability bridge to reach.
func startAccountSkillsDaemon(t *testing.T, cfg CapabilitiesConfig) *testDaemon {
	t.Helper()
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("encode the capability settings: %v", err)
	}
	started := startTestDaemon(t, func(config *Config) {
		if err := os.WriteFile(filepath.Join(config.DataDir, capabilitiesFileName), raw, 0o600); err != nil {
			t.Fatalf("write the capability settings: %v", err)
		}
	})
	t.Cleanup(func() { releaseCanonicalSkills(t, started.dir) })
	return started
}

// TestTheSkillsOfAPolicyReachAnIsolatedAccount is the point of the projection: a
// skill the policy admits is put into the skills folder of the account, from the
// canonical store, and nothing the policy does not admit follows it.
func TestTheSkillsOfAPolicyReachAnIsolatedAccount(t *testing.T) {
	d, dir := accountSyncDaemon(t, accountSkillsConfig("release-notes", "not-written"))
	writeCanonicalSkill(t, dir, "release-notes")
	writeCanonicalSkill(t, dir, "unused")

	account, err := d.accounts.add("claude", "Work")
	if err != nil {
		t.Fatalf("add() error = %v", err)
	}
	status, err := d.syncAccountCapabilities(account.ID, false)
	if err != nil {
		t.Fatalf("syncAccountCapabilities() error = %v", err)
	}
	if status.Status != client.SkillSyncStatusSynced {
		t.Fatalf("status = %q, want %q", status.Status, client.SkillSyncStatusSynced)
	}
	if len(status.Items) != 1 || status.Items[0].Skill != "release-notes" {
		t.Fatalf("items = %+v, want only release-notes", status.Items)
	}
	skills := filepath.Join(d.accounts.folder(account.ID), accountSkillsDirName)
	if _, err := os.Lstat(filepath.Join(skills, "release-notes", "SKILL.md")); err != nil {
		t.Fatalf("the account holds no release-notes skill: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(skills, "unused")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a skill the policy does not admit reached the account: %v", err)
	}
	// The mechanism says how the skill arrived: a link where the filesystem has
	// one, and a copy where it does not.
	if status.Items[0].Mechanism == "" {
		t.Error("the item names no mechanism")
	}
	if status.Mechanism == "" {
		t.Error("the account names no mechanism")
	}
	// The bookkeeping stays out of the settings folder of the agent.
	if _, err := os.Lstat(filepath.Join(skills, "receipts")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a bookkeeping folder reached the settings folder of the agent: %v", err)
	}
}

// TestAProjectionThatChangesNothingWritesNothing pins the fingerprint cache: a
// second projection of the same policy, the same canonical store and the same
// settings folder costs one fingerprint and no write, and force projects again.
func TestAProjectionThatChangesNothingWritesNothing(t *testing.T) {
	d, dir := accountSyncDaemon(t, accountSkillsConfig("release-notes", "later"))
	writeCanonicalSkill(t, dir, "release-notes")
	clock := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	d.now = func() time.Time { return clock }

	account, err := d.accounts.add("claude", "Work")
	if err != nil {
		t.Fatalf("add() error = %v", err)
	}
	first, err := d.syncAccountCapabilities(account.ID, false)
	if err != nil {
		t.Fatalf("syncAccountCapabilities() error = %v", err)
	}
	if !first.UpdatedAt.Equal(clock) {
		t.Fatalf("UpdatedAt = %v, want %v", first.UpdatedAt, clock)
	}
	receipt, err := os.ReadFile(skillplacement.ReceiptPath(d.skillStateDir(), account.ID))
	if err != nil {
		t.Fatalf("read the receipt: %v", err)
	}

	clock = clock.Add(time.Minute)
	second, err := d.syncAccountCapabilities(account.ID, false)
	if err != nil {
		t.Fatalf("syncAccountCapabilities() error = %v", err)
	}
	if !second.UpdatedAt.Equal(first.UpdatedAt) {
		t.Errorf("a projection that changed nothing ran again: UpdatedAt = %v, want %v", second.UpdatedAt, first.UpdatedAt)
	}
	unchanged, err := os.ReadFile(skillplacement.ReceiptPath(d.skillStateDir(), account.ID))
	if err != nil {
		t.Fatalf("read the receipt: %v", err)
	}
	if string(unchanged) != string(receipt) {
		t.Error("a projection that changed nothing rewrote its receipt")
	}

	third, err := d.syncAccountCapabilities(account.ID, true)
	if err != nil {
		t.Fatalf("syncAccountCapabilities(force) error = %v", err)
	}
	if !third.UpdatedAt.Equal(clock) {
		t.Errorf("a forced projection did not run: UpdatedAt = %v, want %v", third.UpdatedAt, clock)
	}

	// A skill the policy already named but the store did not hold is projected as
	// soon as the store holds it, without anyone forcing anything.
	writeCanonicalSkill(t, dir, "later")
	fourth, err := d.syncAccountCapabilities(account.ID, false)
	if err != nil {
		t.Fatalf("syncAccountCapabilities() error = %v", err)
	}
	names := make([]string, 0, len(fourth.Items))
	for _, item := range fourth.Items {
		names = append(names, item.Skill)
	}
	if !slices.Contains(names, "later") {
		t.Errorf("items = %v, want the skill the store just gained", names)
	}
}

// TestASkillDeletedByHandComesBack pins the other half of the fingerprint: a
// skills folder that was changed by hand differs from the one the last projection
// left, so the next launch puts it right again.
func TestASkillDeletedByHandComesBack(t *testing.T) {
	d, dir := accountSyncDaemon(t, accountSkillsConfig("release-notes"))
	writeCanonicalSkill(t, dir, "release-notes")
	account, err := d.accounts.add("claude", "Work")
	if err != nil {
		t.Fatalf("add() error = %v", err)
	}
	if _, err := d.syncAccountCapabilities(account.ID, false); err != nil {
		t.Fatalf("syncAccountCapabilities() error = %v", err)
	}
	placed := filepath.Join(d.accounts.folder(account.ID), accountSkillsDirName, "release-notes")
	if err := os.RemoveAll(placed); err != nil {
		t.Fatalf("remove the projected skill: %v", err)
	}
	if _, err := d.syncAccountCapabilities(account.ID, false); err != nil {
		t.Fatalf("syncAccountCapabilities() error = %v", err)
	}
	if _, err := os.Lstat(filepath.Join(placed, "SKILL.md")); err != nil {
		t.Fatalf("the skill did not come back: %v", err)
	}
}

// TestAnInterruptedProjectionIsSweptBeforeTheNextOne pins the crash recovery: a
// journal left behind by a run that was killed is read and its staging folder
// swept before any new work starts.
func TestAnInterruptedProjectionIsSweptBeforeTheNextOne(t *testing.T) {
	d, dir := accountSyncDaemon(t, accountSkillsConfig("release-notes"))
	writeCanonicalSkill(t, dir, "release-notes")
	synced, err := d.accounts.add("claude", "Work")
	if err != nil {
		t.Fatalf("add() error = %v", err)
	}
	interrupted, err := d.accounts.add("claude", "Other")
	if err != nil {
		t.Fatalf("add() error = %v", err)
	}
	skills := filepath.Join(d.accounts.folder(interrupted.ID), accountSkillsDirName)
	staging := filepath.Join(skills, "release-notes.hc-stage-0123456789ab")
	if err := os.MkdirAll(staging, 0o755); err != nil {
		t.Fatalf("create a staging folder: %v", err)
	}
	journal := map[string]any{
		"version":    1,
		"accountKey": interrupted.ID,
		"targetDir":  skills,
		"startedAt":  time.Now().UTC(),
		"desired":    []string{"release-notes"},
	}
	raw, err := json.Marshal(journal)
	if err != nil {
		t.Fatalf("encode the journal: %v", err)
	}
	journalPath := skillplacement.JournalPath(d.skillStateDir(), interrupted.ID)
	if err := os.MkdirAll(filepath.Dir(journalPath), 0o755); err != nil {
		t.Fatalf("create the journal folder: %v", err)
	}
	if err := os.WriteFile(journalPath, raw, 0o600); err != nil {
		t.Fatalf("write the journal: %v", err)
	}

	if _, err := d.syncAccountCapabilities(synced.ID, false); err != nil {
		t.Fatalf("syncAccountCapabilities() error = %v", err)
	}
	if _, err := os.Lstat(staging); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the staging folder of an interrupted run is still there: %v", err)
	}
	if _, err := os.Lstat(journalPath); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the journal of an interrupted run is still there: %v", err)
	}
}

// TestACodexAccountReachesTheBridgeThroughItsEnvironment is the Codex side: the
// account keeps the config.toml the person wrote and gains the one block
// HoneyComb owns, the block holds a program and no credential, and the token of
// the session reaches the bridge through the environment and ends with the
// process.
func TestACodexAccountReachesTheBridgeThroughItsEnvironment(t *testing.T) {
	started := startAccountSkillsDaemon(t, accountSkillsConfig("release-notes"))
	started.daemon.lookPath = acpLookPath("codex-acp")
	writeCanonicalSkill(t, started.dir, "release-notes")

	var account client.Account
	call(t, started, client.MethodAccountAdd, map[string]string{"agent": "codex", "name": "Codex Work"}, &account)

	folder := started.daemon.accounts.folder(account.ID)
	// The account was projected as part of adding it, so a conversation opened
	// a moment later already reads the skill.
	if _, err := os.Lstat(filepath.Join(folder, accountSkillsDirName, "release-notes", "SKILL.md")); err != nil {
		t.Fatalf("the new account holds no skill: %v", err)
	}
	original := "# my own settings\n[model]\nname = \"o3\"\n"
	configPath := filepath.Join(folder, "config.toml")
	if err := os.WriteFile(configPath, []byte(original), 0o600); err != nil {
		t.Fatalf("write the config of the account: %v", err)
	}

	stored := agentsession.Session{Agent: "codex", Account: account.ID, ProjectRoot: started.dir}
	launch, err := started.daemon.launchFor(context.Background(), stored)
	if err != nil {
		t.Fatalf("launchFor() error = %v", err)
	}

	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read the config of the account: %v", err)
	}
	config := string(raw)
	if !strings.Contains(config, original) {
		t.Errorf("the config.toml of the person was rewritten:\n%s", config)
	}
	if !strings.Contains(config, "[mcp_servers.honeycomb]") {
		t.Errorf("the config.toml holds no block of HoneyComb:\n%s", config)
	}
	if !strings.Contains(config, "mcp-cap") {
		t.Errorf("the block of HoneyComb names no command:\n%s", config)
	}

	token := launch.Env[capTokenEnv]
	if token == "" {
		t.Fatal("the launch of an isolated codex carries no capability token")
	}
	if got := launch.Env[capSocketEnv]; got != started.daemon.SocketPath() {
		t.Errorf("the socket of the launch = %q, want %q", got, started.daemon.SocketPath())
	}
	if got := launch.Env[capCommandEnv]; got == "" {
		t.Error("the launch names no program for the bridge")
	}
	if !slices.Contains(launch.Secrets, token) {
		t.Error("the token is not a secret of the launch, so the agent could repeat it")
	}
	// No file of the account, of its config or of the cache of the daemon holds
	// the token: the config carries a program, and the token lives in memory.
	if strings.Contains(config, token) {
		t.Error("the config.toml of the account holds the token in clear text")
	}
	assertNoFileHolds(t, folder, token)

	// The token ends with the process of the launch.
	if _, err := started.daemon.firewall.ValidateToken(token); err != nil {
		t.Fatalf("the token of the launch is not valid: %v", err)
	}
	if launch.Ended == nil {
		t.Fatal("the launch of an isolated codex ends without a callback")
	}
	launch.Ended()
	if _, err := started.daemon.firewall.ValidateToken(token); err == nil {
		t.Error("the token of the launch outlived the process it was given to")
	}
}

// TestTheBridgeOfAnAccountKeepsTheEndOfTheLaunchItFound pins the chaining: the
// revocation of the token is added after whatever the launch already ended with,
// so one bridge never takes the end of another away.
func TestTheBridgeOfAnAccountKeepsTheEndOfTheLaunchItFound(t *testing.T) {
	started := startAccountSkillsDaemon(t, accountSkillsConfig("release-notes"))
	started.daemon.lookPath = acpLookPath("codex-acp")
	var account client.Account
	call(t, started, client.MethodAccountAdd, map[string]string{"agent": "codex", "name": "Codex Work"}, &account)

	alreadyEnded := false
	launch := agentsession.Launch{Ended: func() { alreadyEnded = true }}
	stored := agentsession.Session{Agent: "codex", Account: account.ID, ProjectRoot: started.dir}
	started.daemon.injectAccountBridgeEnv(&launch, stored, account, "/usr/local/bin/honeycombd")

	token := launch.Env[capTokenEnv]
	if token == "" {
		t.Fatal("no capability token reached the launch")
	}
	launch.Ended()
	if !alreadyEnded {
		t.Error("the end the launch already had was taken away")
	}
	if _, err := started.daemon.firewall.ValidateToken(token); err == nil {
		t.Error("the token of the launch outlived the process it was given to")
	}
}

// TestACodexAccountWithALinkedSignInIsNotStarted is the check before anything
// else: a link in the place of auth.json, auth.lock or models_cache.json would
// let a file of the host answer for the account, so the agent is not started at
// all, and the message names the account and no folder.
func TestACodexAccountWithALinkedSignInIsNotStarted(t *testing.T) {
	started := startAccountSkillsDaemon(t, accountSkillsConfig("release-notes"))
	started.daemon.lookPath = acpLookPath("codex-acp")
	var account client.Account
	call(t, started, client.MethodAccountAdd, map[string]string{"agent": "codex", "name": "Codex Work"}, &account)

	folder := started.daemon.accounts.folder(account.ID)
	host := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(host, []byte("{\"of\":\"the host\"}"), 0o600); err != nil {
		t.Fatalf("write a file of the host: %v", err)
	}
	for _, name := range accountcap.CodexPrivateEntries() {
		if name != "auth.json" {
			continue
		}
		if err := os.Symlink(host, filepath.Join(folder, name)); err != nil {
			t.Fatalf("link %s: %v", name, err)
		}
	}
	stored := agentsession.Session{Agent: "codex", Account: account.ID, ProjectRoot: started.dir}
	_, err := started.daemon.launchFor(context.Background(), stored)
	if err == nil {
		t.Fatal("a codex account with a linked sign-in was started")
	}
	if !strings.Contains(err.Error(), "Codex Work") {
		t.Errorf("the error names no account: %v", err)
	}
	if strings.Contains(err.Error(), folder) {
		t.Errorf("the error carries the folder of the account: %v", err)
	}
}

// TestAPiAccountGetsItsExtensionFromTheCacheOfTheDaemon is the Pi side: the thin
// extension is written into the cache folder of the daemon, the launch is pointed
// at it, and the auth.json of the account is never read or written.
func TestAPiAccountGetsItsExtensionFromTheCacheOfTheDaemon(t *testing.T) {
	started := startAccountSkillsDaemon(t, accountSkillsConfig("release-notes"))
	started.daemon.lookPath = acpLookPath("pi-acp")
	writeCanonicalSkill(t, started.dir, "release-notes")

	var account client.Account
	call(t, started, client.MethodAccountAdd, map[string]string{"agent": "pi", "name": "Pi Work"}, &account)

	folder := started.daemon.accounts.folder(account.ID)
	authPath := filepath.Join(folder, "auth.json")
	auth := "{\"of\":\"the person\"}"
	if err := os.WriteFile(authPath, []byte(auth), 0o600); err != nil {
		t.Fatalf("write the auth.json of the account: %v", err)
	}

	stored := agentsession.Session{Agent: "pi", Account: account.ID, ProjectRoot: started.dir}
	launch, err := started.daemon.launchFor(context.Background(), stored)
	if err != nil {
		t.Fatalf("launchFor() error = %v", err)
	}

	want := filepath.Join(started.dir, piExtensionCacheDirName, "pi-honeycomb-mcp-extension.ts")
	if got := launch.Env[acp.PiExtensionEnv]; got != want {
		t.Errorf("the extension of the launch = %q, want %q", got, want)
	}
	source, err := os.ReadFile(want)
	if err != nil {
		t.Fatalf("read the extension: %v", err)
	}
	if !strings.Contains(string(source), "HONEYCOMB_CAP_TOKEN") {
		t.Error("the extension does not read the token of the session")
	}
	token := launch.Env[capTokenEnv]
	if token == "" {
		t.Fatal("the launch of an isolated pi carries no capability token")
	}
	if strings.Contains(string(source), token) {
		t.Error("the extension holds the token of the session in clear text")
	}
	if !slices.Contains(launch.Secrets, token) {
		t.Error("the token is not a secret of the launch, so the agent could repeat it")
	}
	if got := launch.Env[capSocketEnv]; got != started.daemon.SocketPath() {
		t.Errorf("the socket of the launch = %q, want %q", got, started.daemon.SocketPath())
	}
	if got := launch.Env[capCommandEnv]; got == "" {
		t.Error("the launch names no program for the bridge")
	}
	// The sign-in of the account is untouched, byte for byte.
	after, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("read the auth.json of the account: %v", err)
	}
	if string(after) != auth {
		t.Errorf("the auth.json of the account was rewritten: %q", string(after))
	}
	if _, err := os.Lstat(filepath.Join(folder, accountSkillsDirName, "release-notes", "SKILL.md")); err != nil {
		t.Errorf("the account holds no skill: %v", err)
	}
	assertNoFileHolds(t, folder, token)
}

// TestTheSessionOfTheHostDoesNotReachAnIsolatedClaude pins the environment of an
// isolated Claude Code: the variables of a session of the host are removed from
// it, and the variables of its credentials are removed with them.
func TestTheSessionOfTheHostDoesNotReachAnIsolatedClaude(t *testing.T) {
	accounts, err := openAgentAccounts(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("openAgentAccounts() error = %v", err)
	}
	d := &Daemon{accounts: accounts}
	account, err := accounts.add("claude", "Work")
	if err != nil {
		t.Fatalf("add() error = %v", err)
	}
	env, err := d.accountEnv("claude", account.ID)
	if err != nil {
		t.Fatalf("accountEnv() error = %v", err)
	}

	adjusted := d.agentProcessEnv(acp.AgentProfile{ProviderID: "claude", Env: env})
	for _, name := range accountcap.ClaudeHostSessionEnvKeys() {
		if !slices.Contains(adjusted.Unset, name) {
			t.Errorf("the variable %s of the host reaches an isolated claude", name)
		}
	}
	// The credentials of the host stay out of it, as they always did.
	isolation, supported := accounts.isolation("claude")
	if !supported {
		t.Fatal("claude has no isolation")
	}
	for _, name := range isolation.CredentialEnvs {
		if !slices.Contains(adjusted.Unset, name) {
			t.Errorf("the credential %s of the host reaches an isolated claude", name)
		}
	}

	// The Default sign-in keeps the environment it always had: nothing of it is
	// removed, because nothing of it is an account.
	plain := d.agentProcessEnv(acp.AgentProfile{ProviderID: "claude", Env: map[string]string{"HOME": "/home/someone"}})
	for _, name := range accountcap.ClaudeHostSessionEnvKeys() {
		if slices.Contains(plain.Unset, name) {
			t.Errorf("the Default sign-in lost the variable %s", name)
		}
	}
}

// TestTheDefaultSignInNeverWritesIntoTheHomeFolderOfThePerson is the red line: a
// conversation without an account runs in the home folder of the person at this
// computer, and nothing of the capability projection reaches it.
func TestTheDefaultSignInNeverWritesIntoTheHomeFolderOfThePerson(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{".claude", ".codex", ".pi"} {
		dir := filepath.Join(home, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte("{\"mine\":true}"), 0o600); err != nil {
			t.Fatalf("write a file of the home folder: %v", err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	before := snapshotTree(t, home)

	started := startAccountSkillsDaemon(t, accountSkillsConfig("release-notes"))
	writeCanonicalSkill(t, started.dir, "release-notes")
	isolated, err := started.daemon.accounts.add("claude", "Work")
	if err != nil {
		t.Fatalf("add() error = %v", err)
	}
	if _, err := started.daemon.syncAccountCapabilities(isolated.ID, false); err != nil {
		t.Fatalf("syncAccountCapabilities() error = %v", err)
	}

	for _, agent := range []string{"claude", "codex", "pi"} {
		launch, err := started.daemon.launchFor(context.Background(), agentsession.Session{Agent: agent, ProjectRoot: started.dir})
		if err != nil {
			t.Fatalf("launchFor(%s) error = %v", agent, err)
		}
		for _, name := range []string{capTokenEnv, capSocketEnv, capCommandEnv, acp.PiExtensionEnv} {
			if _, ok := launch.Env[name]; ok {
				t.Errorf("the Default sign-in of %s was handed %s", agent, name)
			}
		}
		for _, name := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "PI_CODING_AGENT_DIR"} {
			if _, ok := launch.Env[name]; ok {
				t.Errorf("the Default sign-in of %s was pointed at %s", agent, name)
			}
		}
		if len(launch.Secrets) != 0 {
			t.Errorf("the Default sign-in of %s was handed a secret", agent)
		}
	}

	if after := snapshotTree(t, home); !slices.Equal(before, after) {
		t.Errorf("the home folder of the person changed:\nbefore %v\nafter  %v", before, after)
	}
	// The status names the accounts that were added and no Default sign-in.
	statuses := started.daemon.accountCapabilityStatus()
	if len(statuses) != 1 || statuses[0].AccountID != isolated.ID {
		t.Errorf("the status of the accounts = %+v, want only the added account", statuses)
	}
}

// TestTheStatusOfEveryAccountIsReported pins the answer a shell reads: an account
// nothing was projected onto yet reads as pending, and a projected one names the
// skills it holds.
func TestTheStatusOfEveryAccountIsReported(t *testing.T) {
	d, dir := accountSyncDaemon(t, accountSkillsConfig("release-notes"))
	writeCanonicalSkill(t, dir, "release-notes")
	account, err := d.accounts.add("claude", "Work")
	if err != nil {
		t.Fatalf("add() error = %v", err)
	}
	pending := d.accountCapabilityStatus()
	if len(pending) != 1 || pending[0].Status != client.SkillSyncStatusPending {
		t.Fatalf("status = %+v, want one pending account", pending)
	}
	synced, err := d.syncAllIsolatedAccounts(false)
	if err != nil {
		t.Fatalf("syncAllIsolatedAccounts() error = %v", err)
	}
	if len(synced) != 1 || synced[0].AccountID != account.ID || synced[0].Status != client.SkillSyncStatusSynced {
		t.Fatalf("status = %+v, want one synced account", synced)
	}
	if len(synced[0].Items) != 1 || synced[0].Items[0].Skill != "release-notes" {
		t.Errorf("items = %+v, want release-notes", synced[0].Items)
	}
	if synced[0].AccountName != "Work" || synced[0].Agent != "claude" {
		t.Errorf("status = %+v, want it to name the account and its agent", synced[0])
	}
}

// TestIsolatedAccountBridgeReadyWithoutExternalMCPAndRolesAndEndedChaining pins
// P0-8: capabilityBridgeReady returns true whenever d.firewall != nil (without
// external MCP servers), injectAccountBridgeEnv assigns Lead/Worker/Bot roles
// from the session record, and offerDispatch chains launch.Ended instead of
// overwriting it.
func TestIsolatedAccountBridgeReadyWithoutExternalMCPAndRolesAndEndedChaining(t *testing.T) {
	d := startAgentDaemon(t)
	if d.daemon.capabilities.configured() {
		t.Fatal("fresh daemon unexpectedly has external MCP servers configured")
	}
	if !d.daemon.capabilityBridgeReady() {
		t.Fatal("capabilityBridgeReady() = false, want true whenever d.firewall != nil")
	}

	codexAccount, err := d.daemon.accounts.add("codex", "Isolated Codex")
	if err != nil {
		t.Fatalf("add(codex) error = %v", err)
	}

	// Lead session (ParentID == "") gets RunRoleLead and chains launch.Ended
	// across applyAccountCapabilities -> offerDispatch -> offerCapabilities.
	leadSession, _, err := d.daemon.sessions.Add(client.Session{
		ID:        "lead-codex-session",
		ProjectID: d.project.ID,
		Agent:     "codex",
		Account:   codexAccount.ID,
	}, nil)
	if err != nil {
		t.Fatalf("sessions.Add(lead) error = %v", err)
	}

	leadLaunch, err := d.daemon.launchFor(testContext(t), agentsession.Session{
		ID:          leadSession.ID,
		Agent:       "codex",
		Account:     codexAccount.ID,
		ProjectRoot: d.daemon.projectRoot(d.project.ID),
	})
	if err != nil {
		t.Fatalf("launchFor(lead) error = %v", err)
	}
	accountToken := leadLaunch.Env[capTokenEnv]
	if accountToken == "" {
		t.Fatal("isolated codex launch is missing HONEYCOMB_CAP_TOKEN without external MCP")
	}
	if sessionCtx, err := d.daemon.firewall.ValidateToken(accountToken); err != nil {
		t.Fatalf("ValidateToken(accountToken) error = %v", err)
	} else if sessionCtx.Role != protocol.RunRoleLead {
		t.Fatalf("account bridge role for lead = %q, want %q", sessionCtx.Role, protocol.RunRoleLead)
	}

	// Find the dispatch token and verify launch.Ended revokes BOTH the account
	// bridge token and the dispatch token (offerDispatch did not overwrite Ended).
	var dispatchToken string
	for _, spec := range leadLaunch.MCPServers {
		if spec.Name == dispatchServerName {
			dispatchToken = spec.Env[dispatchTokenEnv]
		}
	}
	if dispatchToken == "" {
		t.Fatal("isolated codex lead launch is missing honeycomb-dispatch token")
	}
	leadLaunch.Ended()
	if _, err := d.daemon.firewall.ValidateToken(accountToken); err == nil {
		t.Fatal("account bridge token stayed valid after launch.Ended() (overwritten by offerDispatch)")
	}
	if _, ok := d.daemon.dispatch.owner(dispatchToken); ok {
		t.Fatal("dispatch token stayed valid after launch.Ended()")
	}

	// Worker session (ParentID != "") gets RunRoleWorker.
	workerSession, _, err := d.daemon.sessions.Add(client.Session{
		ID:        "worker-codex-session",
		ParentID:  leadSession.ID,
		ProjectID: d.project.ID,
		Agent:     "codex",
		Account:   codexAccount.ID,
	}, nil)
	if err != nil {
		t.Fatalf("sessions.Add(worker) error = %v", err)
	}
	workerLaunch := agentsession.Launch{}
	d.daemon.injectAccountBridgeEnv(&workerLaunch, agentsession.Session{ID: workerSession.ID, Agent: "codex", Account: codexAccount.ID}, codexAccount, "honeycombd")
	t.Cleanup(func() {
		if workerLaunch.Ended != nil {
			workerLaunch.Ended()
		}
	})
	if sessionCtx, err := d.daemon.firewall.ValidateToken(workerLaunch.Env[capTokenEnv]); err != nil {
		t.Fatalf("ValidateToken(worker) error = %v", err)
	} else if sessionCtx.Role != protocol.RunRoleWorker {
		t.Fatalf("account bridge role for worker = %q, want %q", sessionCtx.Role, protocol.RunRoleWorker)
	}

	// Bot session (IsBot() == true) gets RunRoleBot.
	botSess, err := d.daemon.sessions.AddBot(botSession{
		BotID:   "bot-1",
		Title:   "Bot Codex",
		Agent:   "codex",
		Account: codexAccount.ID,
	})
	if err != nil {
		t.Fatalf("sessions.AddBot(bot) error = %v", err)
	}
	savedBotStore := d.daemon.botStore
	d.daemon.botStore = nil
	t.Cleanup(func() { d.daemon.botStore = savedBotStore })
	botLaunch := agentsession.Launch{}
	d.daemon.injectAccountBridgeEnv(&botLaunch, agentsession.Session{ID: botSess.ID, Agent: "codex", Account: codexAccount.ID}, codexAccount, "honeycombd")
	t.Cleanup(func() {
		if botLaunch.Ended != nil {
			botLaunch.Ended()
		}
	})
	if sessionCtx, err := d.daemon.firewall.ValidateToken(botLaunch.Env[capTokenEnv]); err != nil {
		t.Fatalf("ValidateToken(bot) error = %v", err)
	} else if sessionCtx.Role != protocol.RunRoleBot {
		t.Fatalf("account bridge role for bot = %q, want %q", sessionCtx.Role, protocol.RunRoleBot)
	}
}

// assertNoFileHolds fails when any file below a folder holds a text in clear.
func assertNoFileHolds(t *testing.T, root, text string) {
	t.Helper()
	if text == "" {
		t.Fatal("no text to look for")
	}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if strings.Contains(string(raw), text) {
			t.Errorf("%s holds the token in clear text", path)
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("walk %s: %v", root, err)
	}
}

// snapshotTree lists every entry of a folder with its kind and its content, so a
// test can tell whether anything at all was written into it.
func snapshotTree(t *testing.T, root string) []string {
	t.Helper()
	out := make([]string, 0, 8)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return infoErr
		}
		line := filepath.ToSlash(rel) + " " + info.Mode().String()
		if entry.Type().IsRegular() {
			raw, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			line += " " + string(raw)
		}
		out = append(out, line)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	slices.Sort(out)
	return out
}
