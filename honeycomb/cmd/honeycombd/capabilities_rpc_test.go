package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/skillplacement"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// capabilityCall sends one capability RPC over a client and fails the test when
// the daemon refuses it.
func capabilityCall(t *testing.T, c *client.LocalClient, method string, params any) json.RawMessage {
	t.Helper()
	raw, err := c.Call(testContext(t), method, params)
	if err != nil {
		t.Fatalf("%s error = %v", method, err)
	}
	return raw
}

// capabilityInto sends one capability RPC and decodes its answer.
func capabilityInto(t *testing.T, c *client.LocalClient, method string, params, out any) json.RawMessage {
	t.Helper()
	raw := capabilityCall(t, c, method, params)
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("decode the answer of %s: %v (%s)", method, err, raw)
		}
	}
	return raw
}

// capabilityEvents lists the types of the events the daemon appended so far.
func capabilityEvents(t *testing.T, c *client.LocalClient) []string {
	t.Helper()
	events, err := c.ListEvents(testContext(t), 0)
	if err != nil {
		t.Fatalf("ListEvents(0) error = %v", err)
	}
	types := make([]string, 0, len(events))
	for _, event := range events {
		types = append(types, event.Type)
	}
	return types
}

// capabilitiesDocument reads capabilities.json of a data directory as text, so a
// test can prove a credential never reaches the file.
func capabilitiesDocument(t *testing.T, dataDir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dataDir, capabilitiesFileName))
	if err != nil {
		t.Fatalf("read %s: %v", capabilitiesFileName, err)
	}
	return string(raw)
}

// releaseCanonicalSkills gives the canonical store its write bits back, so the
// temporary directory of the test can be removed afterwards.
func cleanupCanonicalSkills(t *testing.T, dataDir string) {
	t.Helper()
	t.Cleanup(func() {
		store, err := skillplacement.NewStore(filepath.Join(dataDir, skillDirName))
		if err != nil {
			return
		}
		packages, err := store.List()
		if err != nil {
			return
		}
		for _, pkg := range packages {
			_ = store.ReleasePackage(pkg.Name)
		}
	})
}

// pairedDeviceClient pairs one device with a running daemon and returns a client
// that talks to its authenticated listener with the token of that device.
func pairedDeviceClient(t *testing.T, started *testDaemon, address string) *client.LocalClient {
	t.Helper()
	ctx := testContext(t)
	raw, err := started.client.Call(ctx, client.MethodPairingCreate, map[string]string{"name": "phone"})
	if err != nil {
		t.Fatalf("pairing.create error = %v", err)
	}
	var code pairingCodeResult
	if err := json.Unmarshal(raw, &code); err != nil {
		t.Fatalf("decode the pairing code: %v", err)
	}
	exchangeRaw, err := started.client.Call(ctx, client.MethodPairingExchange, map[string]string{
		"code": code.Code, "deviceName": "phone",
	})
	if err != nil {
		t.Fatalf("pairing.exchange error = %v", err)
	}
	var exchanged struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(exchangeRaw, &exchanged); err != nil {
		t.Fatalf("decode the device token: %v", err)
	}
	paired, err := client.NewLocalClient(client.LocalConfig{Address: address, Token: exchanged.Token})
	if err != nil {
		t.Fatalf("NewLocalClient() with a token error = %v", err)
	}
	t.Cleanup(func() { _ = paired.Close() })
	return paired
}

// TestCapabilityMCPUpsertKeepsSecretsOutOfEveryAnswer drives the MCP half of the
// surface end to end: a secret enters through mcp.upsert, the store holds it and
// no answer, file or list ever carries its plaintext.
func TestCapabilityMCPUpsertKeepsSecretsOutOfEveryAnswer(t *testing.T) {
	const (
		envSecret    = "test-only-github-token"
		headerSecret = "test-only-header-value"
	)
	started := startTestDaemon(t, nil)
	raw := capabilityInto(t, started.client, client.MethodMCPUpsert, client.MCPServerUpsert{
		ID:            "issues",
		DisplayName:   "Issues",
		Enabled:       true,
		Command:       "mcp-issues",
		Args:          []string{"--stdio"},
		Env:           map[string]string{"LOG_LEVEL": "debug"},
		SecretEnv:     map[string]string{"GITHUB_TOKEN": envSecret},
		SecretHeaders: map[string]string{"Authorization": headerSecret},
		Exposure:      "eager",
		Scopes:        []string{"domain:general"},
		Delivery:      "link",
	}, nil)
	if strings.Contains(string(raw), envSecret) || strings.Contains(string(raw), headerSecret) {
		t.Fatalf("the mcp.upsert answer carries a plaintext secret: %s", raw)
	}
	var view client.ManagedMCPServerView
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatalf("decode the mcp.upsert answer: %v", err)
	}
	if view.ID != "issues" || view.DisplayName != "Issues" || view.Delivery != "link" {
		t.Fatalf("the mcp.upsert answer = %+v, want the stored server", view)
	}
	if !slices.Contains(view.SecretEnvKeys, "GITHUB_TOKEN") || !slices.Contains(view.SecretHeaderKeys, "Authorization") {
		t.Fatalf("secret keys = %v / %v, want both named", view.SecretEnvKeys, view.SecretHeaderKeys)
	}
	if _, ok := view.Env["GITHUB_TOKEN"]; ok {
		t.Fatalf("the view names the value of a secret: %+v", view.Env)
	}
	if view.Env["LOG_LEVEL"] != "debug" {
		t.Fatalf("plain env = %+v, want LOG_LEVEL kept", view.Env)
	}
	if len(view.Headers) != 0 {
		t.Fatalf("headers = %+v, want every header held by the secret store", view.Headers)
	}

	document := capabilitiesDocument(t, started.dir)
	if strings.Contains(document, envSecret) || strings.Contains(document, headerSecret) {
		t.Fatalf("capabilities.json holds a plaintext secret: %s", document)
	}
	// The value did reach the encrypted store, so it is held rather than dropped.
	stored := started.daemon.capabilities.Servers()
	if len(stored) != 1 || stored[0].Env["GITHUB_TOKEN"] != envSecret {
		t.Fatalf("the stored servers = %+v, want the token in the secret store", stored)
	}

	listRaw := capabilityCall(t, started.client, client.MethodMCPList, nil)
	if strings.Contains(string(listRaw), envSecret) || strings.Contains(string(listRaw), headerSecret) {
		t.Fatalf("mcp.list carries a plaintext secret: %s", listRaw)
	}
	var views []client.ManagedMCPServerView
	if err := json.Unmarshal(listRaw, &views); err != nil {
		t.Fatalf("decode mcp.list: %v", err)
	}
	if len(views) != 1 || views[0].ID != "issues" {
		t.Fatalf("mcp.list = %+v, want the one stored server", views)
	}
	if views[0].Health != client.MCPHealthUnknown {
		t.Fatalf("health = %q, want %q before the server ever ran", views[0].Health, client.MCPHealthUnknown)
	}

	// An upsert without the credentials keeps the stored ones: a client never
	// reads a secret back, so it can never send one again.
	capabilityInto(t, started.client, client.MethodMCPUpsert, client.MCPServerUpsert{
		ID:      "issues",
		Enabled: true,
		Command: "mcp-issues",
		Env:     map[string]string{"LOG_LEVEL": "info"},
	}, nil)
	stored = started.daemon.capabilities.Servers()
	if len(stored) != 1 || stored[0].Env["GITHUB_TOKEN"] != envSecret {
		t.Fatalf("the second upsert dropped a stored secret: %+v", stored)
	}
	if stored[0].Env["LOG_LEVEL"] != "info" {
		t.Fatalf("the second upsert did not replace the plain env: %+v", stored[0].Env)
	}

	// Clearing names the key to forget.
	clearedRaw := capabilityInto(t, started.client, client.MethodMCPUpsert, client.MCPServerUpsert{
		ID:                 "issues",
		Enabled:            true,
		Command:            "mcp-issues",
		ClearSecretEnvKeys: []string{"GITHUB_TOKEN"},
	}, nil)
	var cleared client.ManagedMCPServerView
	if err := json.Unmarshal(clearedRaw, &cleared); err != nil {
		t.Fatalf("decode the clearing upsert: %v", err)
	}
	if slices.Contains(cleared.SecretEnvKeys, "GITHUB_TOKEN") {
		t.Fatalf("secret keys after clearing = %v, want GITHUB_TOKEN gone", cleared.SecretEnvKeys)
	}
	stored = started.daemon.capabilities.Servers()
	if _, ok := stored[0].Env["GITHUB_TOKEN"]; ok {
		t.Fatalf("the cleared secret is still held: %+v", stored[0].Env)
	}

	capabilityInto(t, started.client, client.MethodMCPRemove, map[string]string{"id": "issues"}, nil)
	var remaining []client.ManagedMCPServerView
	capabilityInto(t, started.client, client.MethodMCPList, nil, &remaining)
	if len(remaining) != 0 {
		t.Fatalf("mcp.list after mcp.remove = %+v, want none", remaining)
	}
	if _, err := started.daemon.capabilities.secrets.Get(mcpSecretPrefix + "issues"); err == nil {
		t.Fatal("the secret store still holds the entry of the removed server")
	}
	if _, err := started.client.Call(testContext(t), client.MethodMCPRemove, map[string]string{"id": "issues"}); !errors.Is(err, client.ErrRPC) {
		t.Fatalf("removing an unknown server error = %v, want a refusal", err)
	}
	if types := capabilityEvents(t, started.client); !slices.Contains(types, client.EventMCPChanged) {
		t.Fatalf("events = %v, want %s", types, client.EventMCPChanged)
	}
}

// TestCapabilityMCPUpsertRefusesABadServer pins the validation of the write side:
// an id the store cannot carry and a server with neither command nor url never
// reach the document.
func TestCapabilityMCPUpsertRefusesABadServer(t *testing.T) {
	started := startTestDaemon(t, nil)
	ctx := testContext(t)
	for name, payload := range map[string]client.MCPServerUpsert{
		"an id with a space": {ID: "my server", Enabled: true, Command: "mcp-issues"},
		"no command or url":  {ID: "issues", Enabled: true},
		"a bad exposure":     {ID: "issues", Enabled: true, Command: "mcp-issues", Exposure: "sometimes"},
	} {
		if _, err := started.client.Call(ctx, client.MethodMCPUpsert, payload); !errors.Is(err, client.ErrRPC) {
			t.Fatalf("%s: mcp.upsert error = %v, want a refusal", name, err)
		}
	}
	if _, err := started.client.Call(ctx, client.MethodMCPTest, map[string]string{"id": "issues"}); !errors.Is(err, client.ErrRPC) {
		t.Fatalf("mcp.test of an unknown server error = %v, want a refusal", err)
	}
	var views []client.ManagedMCPServerView
	capabilityInto(t, started.client, client.MethodMCPList, nil, &views)
	if len(views) != 0 {
		t.Fatalf("mcp.list = %+v, want nothing stored", views)
	}
}

// TestCapabilityMCPUpsertRefusesAnUnknownScope pins the scope check of the write
// side: a scope the broker would refuse never reaches the document, so a server
// the firewall can not load is never listed as one the daemon holds.
func TestCapabilityMCPUpsertRefusesAnUnknownScope(t *testing.T) {
	started := startTestDaemon(t, nil)
	ctx := testContext(t)
	for name, payload := range map[string]client.MCPServerUpsert{
		"a scope without a key": {ID: "issues", Enabled: true, Command: "mcp-issues", Scopes: []string{"bogus"}},
		"a disabled server with an unknown scope": {
			ID: "issues", Enabled: false, Command: "mcp-issues", Scopes: []string{"domain:general", "bogus"},
		},
	} {
		if _, err := started.client.Call(ctx, client.MethodMCPUpsert, payload); !errors.Is(err, client.ErrRPC) {
			t.Fatalf("%s: mcp.upsert error = %v, want a refusal", name, err)
		}
	}
	if servers := started.daemon.capabilities.Servers(); len(servers) != 0 {
		t.Fatalf("the store holds %+v, want no server", servers)
	}
	if _, err := os.Stat(filepath.Join(started.dir, "capabilities.json")); err == nil {
		t.Fatal("capabilities.json was written for a refused server")
	}
	var views []client.ManagedMCPServerView
	capabilityInto(t, started.client, client.MethodMCPList, nil, &views)
	if len(views) != 0 {
		t.Fatalf("mcp.list = %+v, want nothing stored", views)
	}
	// The scope check never refuses a server the broker accepts.
	capabilityInto(t, started.client, client.MethodMCPUpsert, client.MCPServerUpsert{
		ID: "issues", Enabled: true, Command: "mcp-issues", Scopes: []string{"domain:general"},
	}, nil)
}

// TestCapabilityMCPUpsertHidesASecretWithAPlainName pins the promise of a key the
// caller sent as a secret: its value stays out of the answer, the document and
// every later read, even when the name of the key reads like a plain variable.
func TestCapabilityMCPUpsertHidesASecretWithAPlainName(t *testing.T) {
	const secret = "swordfish-of-the-mcp-server"
	started := startTestDaemon(t, nil)
	raw := capabilityInto(t, started.client, client.MethodMCPUpsert, client.MCPServerUpsert{
		ID:        "issues",
		Enabled:   true,
		Command:   "mcp-issues",
		SecretEnv: map[string]string{"S": secret},
	}, nil)
	if strings.Contains(string(raw), secret) {
		t.Fatalf("the mcp.upsert answer carries the plaintext of the secret: %s", raw)
	}
	var view client.ManagedMCPServerView
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatalf("decode the mcp.upsert answer: %v", err)
	}
	if !slices.Contains(view.SecretEnvKeys, "S") {
		t.Fatalf("secret env keys = %v, want S named as a secret", view.SecretEnvKeys)
	}
	if _, ok := view.Env["S"]; ok {
		t.Fatalf("the view names the value of the secret: %+v", view.Env)
	}
	document := capabilitiesDocument(t, started.dir)
	if strings.Contains(document, secret) {
		t.Fatalf("capabilities.json holds the secret: %s", document)
	}
	stored := started.daemon.capabilities.Servers()
	if len(stored) != 1 || stored[0].Env["S"] != secret {
		t.Fatalf("the stored servers = %+v, want the secret in the secret store", stored)
	}
	// A later write of the same server keeps the declared secret a secret.
	capabilityInto(t, started.client, client.MethodMCPUpsert, client.MCPServerUpsert{
		ID: "issues", Enabled: true, Command: "mcp-issues",
	}, nil)
	if document = capabilitiesDocument(t, started.dir); strings.Contains(document, secret) {
		t.Fatalf("the second write put the secret in capabilities.json: %s", document)
	}
	stored = started.daemon.capabilities.Servers()
	if len(stored) != 1 || stored[0].Env["S"] != secret {
		t.Fatalf("the second write dropped the declared secret: %+v", stored)
	}
}

// TestCapabilitySkillSurfaceRoundTrip drives the skill half of the surface: a
// canonical skill is written, listed, read, turned off, sourced and removed.
func TestCapabilitySkillSurfaceRoundTrip(t *testing.T) {
	started := startTestDaemon(t, nil)
	cleanupCanonicalSkills(t, started.dir)
	upsert := client.SkillUpsert{
		Name:        "release-notes",
		Description: "Write the release notes of a version",
		Content:     "# Release notes" + "\n\n" + "Collect the merged changes first.",
		Triggers:    []string{"release notes", "changelog"},
		StackTags:   []string{"go"},
		Roles:       []string{"reviewer"},
	}
	var detail client.SkillDetail
	capabilityInto(t, started.client, client.MethodSkillUpsert, upsert, &detail)
	if detail.Name != upsert.Name || detail.Description != upsert.Description {
		t.Fatalf("skill.upsert answer = %+v, want the written skill", detail)
	}
	if !strings.Contains(detail.Content, "Collect the merged changes first.") {
		t.Fatalf("skill.upsert content = %q, want the body", detail.Content)
	}
	if detail.Layer != skillLayerCanonical {
		t.Fatalf("layer = %q, want %q", detail.Layer, skillLayerCanonical)
	}
	if _, err := os.Stat(filepath.Join(started.dir, skillDirName, upsert.Name, skillFileName)); err != nil {
		t.Fatalf("the canonical skill was not written: %v", err)
	}

	var skills []client.SkillSummary
	capabilityInto(t, started.client, client.MethodSkillList, client.SkillListParams{}, &skills)
	if len(skills) != len(capbroker.DefaultBuiltinSkills())+1 {
		t.Fatalf("skill.list = %+v, want the canonical skill beside the builtin skills", skills)
	}
	written, ok := findSkillSummary(skills, upsert.Name)
	if !ok {
		t.Fatalf("skill.list = %+v, want the one canonical skill", skills)
	}
	if written.Layer != skillLayerCanonical {
		t.Fatalf("skill.list entry = %+v, want the canonical layer", written)
	}
	if !slices.Equal(written.Triggers, upsert.Triggers) || !slices.Equal(written.Roles, upsert.Roles) {
		t.Fatalf("skill.list entry = %+v, want the triggers and roles back", written)
	}
	capabilityInto(t, started.client, client.MethodSkillList, client.SkillListParams{Query: "changelog"}, &skills)
	if len(skills) != 1 {
		t.Fatalf("skill.list by trigger = %+v, want the one skill", skills)
	}
	capabilityInto(t, started.client, client.MethodSkillList, client.SkillListParams{Query: "nothing-matches"}, &skills)
	if len(skills) != 0 {
		t.Fatalf("skill.list by an unknown query = %+v, want none", skills)
	}
	capabilityInto(t, started.client, client.MethodSkillList, client.SkillListParams{Role: "builder"}, &skills)
	if len(skills) != 0 {
		t.Fatalf("skill.list for a role the skill does not name = %+v, want none", skills)
	}
	capabilityInto(t, started.client, client.MethodSkillList, client.SkillListParams{Layer: skillLayerCanonical}, &skills)
	if len(skills) != 1 {
		t.Fatalf("skill.list by layer = %+v, want the one skill", skills)
	}

	var got client.SkillDetail
	capabilityInto(t, started.client, client.MethodSkillGet, map[string]string{"name": upsert.Name}, &got)
	if !strings.Contains(got.Content, "Collect the merged changes first.") {
		t.Fatalf("skill.get content = %q, want the body", got.Content)
	}
	if strings.HasPrefix(got.Content, "---") {
		t.Fatalf("skill.get content = %q, want the body without its frontmatter", got.Content)
	}

	// A switched off skill leaves the list a person sees, and comes back when it
	// is asked for by name.
	off := upsert
	off.Disabled = true
	capabilityInto(t, started.client, client.MethodSkillUpsert, off, &detail)
	if !detail.Disabled {
		t.Fatal("the skill is not reported as disabled")
	}
	capabilityInto(t, started.client, client.MethodSkillList, client.SkillListParams{}, &skills)
	if _, ok := findSkillSummary(skills, upsert.Name); ok {
		t.Fatalf("skill.list = %+v, want the disabled skill left out", skills)
	}
	if len(skills) != len(capbroker.DefaultBuiltinSkills()) {
		t.Fatalf("skill.list = %+v, want the builtin skills alone while the written one is off", skills)
	}
	capabilityInto(t, started.client, client.MethodSkillList, client.SkillListParams{IncludeDisabled: true}, &skills)
	if off, ok := findSkillSummary(skills, upsert.Name); !ok || !off.Disabled {
		t.Fatalf("skill.list with disabled = %+v, want the one disabled skill", skills)
	}

	// An external folder joins the catalog with the layer of its label.
	external := filepath.Join(t.TempDir(), "skills")
	if err := os.MkdirAll(filepath.Join(external, "handbook"), 0o750); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	handbook := "---" + "\n" + "name: handbook" + "\n" + "description: The house rules" + "\n" + "---" + "\n" + "# Handbook" + "\n"
	if err := os.WriteFile(filepath.Join(external, "handbook", skillFileName), []byte(handbook), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	var sources []client.SkillSourceConfig
	capabilityInto(t, started.client, client.MethodSkillSourcesSet, client.SkillSourcesSet{Sources: []client.SkillSourceConfig{
		{Path: external, Enabled: true, Label: "team"},
	}}, &sources)
	if len(sources) != 1 || sources[0].Path != external || sources[0].Label != "team" {
		t.Fatalf("skill.sources.set = %+v, want the stored source back", sources)
	}
	capabilityInto(t, started.client, client.MethodSkillList, client.SkillListParams{Layer: "team"}, &skills)
	if len(skills) != 1 || skills[0].Name != "handbook" {
		t.Fatalf("skill.list by the external layer = %+v, want the handbook", skills)
	}

	capabilityInto(t, started.client, client.MethodSkillRemove, map[string]string{"name": upsert.Name}, nil)
	if _, err := started.client.Call(testContext(t), client.MethodSkillGet, map[string]string{"name": upsert.Name}); !errors.Is(err, client.ErrRPC) {
		t.Fatalf("skill.get of a removed skill error = %v, want a refusal", err)
	}
	if _, err := started.client.Call(testContext(t), client.MethodSkillRemove, map[string]string{"name": upsert.Name}); !errors.Is(err, client.ErrRPC) {
		t.Fatalf("skill.remove of a removed skill error = %v, want a refusal", err)
	}
	if types := capabilityEvents(t, started.client); !slices.Contains(types, client.EventSkillChanged) {
		t.Fatalf("events = %v, want %s", types, client.EventSkillChanged)
	}
}

// TestCapabilitySkillSyncProjectsOntoAnIsolatedAccount proves the canonical store
// reaches an isolated account and that the projection is reported.
func TestCapabilitySkillSyncProjectsOntoAnIsolatedAccount(t *testing.T) {
	started := startTestDaemon(t, useTestAgent(t))
	cleanupCanonicalSkills(t, started.dir)
	declareTestAgent(t, started.daemon)
	useTestAgentAccounts(t, started.daemon)
	account, err := started.daemon.accounts.add("tester", "Work")
	if err != nil {
		t.Fatalf("accounts.add() error = %v", err)
	}

	capabilityInto(t, started.client, client.MethodSkillUpsert, client.SkillUpsert{
		Name:        "release-notes",
		Description: "Write the release notes of a version",
		Content:     "# Release notes" + "\n",
	}, nil)

	var statuses []client.SkillSyncAccountStatus
	capabilityInto(t, started.client, client.MethodSkillSync, client.SkillSyncParams{AccountIDs: []string{account.ID}}, &statuses)
	if len(statuses) != 1 || statuses[0].AccountID != account.ID {
		t.Fatalf("skill.sync = %+v, want the one account", statuses)
	}
	status := statuses[0]
	if status.Status != client.SkillSyncStatusSynced {
		t.Fatalf("skill.sync status = %q (%s), want %q", status.Status, status.Error, client.SkillSyncStatusSynced)
	}
	if len(status.Items) != 1 || status.Items[0].Skill != "release-notes" {
		t.Fatalf("skill.sync items = %+v, want the one skill", status.Items)
	}
	if status.Mechanism != placementModeName() {
		t.Fatalf("mechanism = %q, want %q", status.Mechanism, placementModeName())
	}
	projected := filepath.Join(started.daemon.accounts.folder(account.ID), skillDirName, "release-notes")
	if _, err := os.Lstat(projected); err != nil {
		t.Fatalf("the account does not hold the skill: %v", err)
	}

	var snapshot client.CapabilitySnapshot
	capabilityInto(t, started.client, client.MethodCapabilitySnapshot, nil, &snapshot)
	if len(snapshot.AccountSync) != 1 || snapshot.AccountSync[0].AccountID != account.ID {
		t.Fatalf("snapshot account sync = %+v, want the one account", snapshot.AccountSync)
	}
	if len(snapshot.AccountSync[0].Items) != 1 {
		t.Fatalf("snapshot account sync items = %+v, want the projected skill", snapshot.AccountSync[0].Items)
	}
	if !snapshot.ProtectCanonicalReadOnly || snapshot.PlacementMode != placementModeName() {
		t.Fatalf("snapshot placement = %+v, want the read-only canonical store", snapshot)
	}
	if types := capabilityEvents(t, started.client); !slices.Contains(types, client.EventCapabilitySyncUpdated) {
		t.Fatalf("events = %v, want %s", types, client.EventCapabilitySyncUpdated)
	}

	if _, err := started.client.Call(testContext(t), client.MethodSkillSync, client.SkillSyncParams{AccountIDs: []string{"nobody"}}); !errors.Is(err, client.ErrRPC) {
		t.Fatalf("skill.sync of an unknown account error = %v, want a refusal", err)
	}
}

// TestCapabilityBindingsRoundTrip drives the four layers of scope overrides
// through the wire and back.
func TestCapabilityBindingsRoundTrip(t *testing.T) {
	started := startTestDaemon(t, nil)
	capabilityInto(t, started.client, client.MethodMCPUpsert, client.MCPServerUpsert{
		ID: "issues", Enabled: true, Command: "mcp-issues",
	}, nil)
	capabilityInto(t, started.client, client.MethodMCPUpsert, client.MCPServerUpsert{
		ID: "notes", Enabled: true, Command: "mcp-notes",
	}, nil)

	want := client.CapabilityBindings{
		Global: client.ScopeOverride{
			EnableMCP:     []string{"issues"},
			DisableMCP:    []string{"notes"},
			ReadOnlyMCP:   []string{"issues"},
			EnableSkills:  []string{"release-notes"},
			DisableSkills: []string{"noisy"},
		},
		Projects: map[string]client.ScopeOverride{
			"garden": {DisableMCP: []string{"issues"}, ToolExposureOverride: "deferred"},
		},
		Agents: map[string]client.ScopeOverride{
			"tester": {EnableSkills: []string{"release-notes"}},
		},
		Accounts: map[string]client.ScopeOverride{
			"acc-1": {ReadOnlyMCP: []string{"notes"}},
		},
	}
	var got client.CapabilityBindings
	capabilityInto(t, started.client, client.MethodCapabilityBindingsSet, want, &got)
	if !slices.Equal(got.Global.EnableMCP, want.Global.EnableMCP) || !slices.Equal(got.Global.DisableMCP, want.Global.DisableMCP) {
		t.Fatalf("the global layer = %+v, want %+v", got.Global, want.Global)
	}
	if !slices.Equal(got.Global.ReadOnlyMCP, want.Global.ReadOnlyMCP) {
		t.Fatalf("the read-only layer = %+v, want %+v", got.Global, want.Global)
	}
	if got.Projects["garden"].ToolExposureOverride != "deferred" {
		t.Fatalf("the project layer = %+v, want the exposure override", got.Projects)
	}
	if !slices.Equal(got.Accounts["acc-1"].ReadOnlyMCP, []string{"notes"}) {
		t.Fatalf("the account layer = %+v, want the read-only note", got.Accounts)
	}

	var views []client.ManagedMCPServerView
	capabilityInto(t, started.client, client.MethodMCPList, nil, &views)
	for _, view := range views {
		switch view.ID {
		case "issues":
			if !view.Enabled || !view.ReadOnly {
				t.Fatalf("issues = %+v, want it enabled and read-only", view)
			}
		case "notes":
			if view.Enabled {
				t.Fatalf("notes = %+v, want it disabled", view)
			}
		}
	}

	var readBack client.CapabilityBindings
	capabilityInto(t, started.client, client.MethodCapabilityBindingsGet, nil, &readBack)
	if !slices.Equal(readBack.Global.DisableSkills, want.Global.DisableSkills) {
		t.Fatalf("capability.bindings.get = %+v, want what was set", readBack.Global)
	}
	if _, err := started.client.Call(testContext(t), client.MethodCapabilityBindingsSet, client.CapabilityBindings{
		Global: client.ScopeOverride{ToolExposureOverride: "sometimes"},
	}); !errors.Is(err, client.ErrRPC) {
		t.Fatalf("a bad exposure override error = %v, want a refusal", err)
	}
	types := capabilityEvents(t, started.client)
	if !slices.Contains(types, client.EventMCPChanged) || !slices.Contains(types, client.EventSkillChanged) {
		t.Fatalf("events = %v, want %s and %s", types, client.EventMCPChanged, client.EventSkillChanged)
	}
}

// TestCapabilityImportPreviewAndApply drives the import surface over a foreign
// configuration file and a skill folder: the preview masks every credential, the
// apply stores what was selected and no source file is ever changed.
func TestCapabilityImportPreviewAndApply(t *testing.T) {
	const apiSecret = "test-only-import-token"
	started := startTestDaemon(t, nil)
	cleanupCanonicalSkills(t, started.dir)

	root := t.TempDir()
	configPath := filepath.Join(root, ".claude.json")
	config := `{
  "mcpServers": {
    "issues": {
      "command": "mcp-issues",
      "args": ["--stdio"],
      "env": {"GITHUB_TOKEN": "` + apiSecret + `", "LOG_LEVEL": "debug"}
    }
  }
}`
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	skillsRoot := filepath.Join(root, "skills")
	if err := os.MkdirAll(filepath.Join(skillsRoot, "handbook"), 0o750); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	skillPath := filepath.Join(skillsRoot, "handbook", skillFileName)
	skillDocument := "---" + "\n" + "name: handbook" + "\n" + "description: The house rules" + "\n" + "---" + "\n" + "# Handbook" + "\n"
	if err := os.WriteFile(skillPath, []byte(skillDocument), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	sources := []client.CapabilityImportSource{
		{Path: configPath, Format: "claude-json", Label: "claude"},
		{Path: skillsRoot, Format: "skill-dir", Label: "claude"},
	}

	previewRaw := capabilityInto(t, started.client, client.MethodCapabilityImportPreview,
		client.CapabilityImportPreviewParams{Sources: sources}, nil)
	if strings.Contains(string(previewRaw), apiSecret) {
		t.Fatalf("the preview carries a plaintext secret: %s", previewRaw)
	}
	var preview client.CapabilityImportPreviewResult
	if err := json.Unmarshal(previewRaw, &preview); err != nil {
		t.Fatalf("decode the preview: %v", err)
	}
	if len(preview.MCP.Servers) != 1 || preview.MCP.Servers[0].Preview.Name != "issues" {
		t.Fatalf("the MCP preview = %+v, want the one server", preview.MCP.Servers)
	}
	serverPreview := preview.MCP.Servers[0].Preview
	if serverPreview.Status != client.CapabilityImportStatusReady {
		t.Fatalf("the MCP candidate = %+v, want it ready", serverPreview)
	}
	if serverPreview.Env["GITHUB_TOKEN"] != "***" {
		t.Fatalf("the masked env = %+v, want a placeholder", serverPreview.Env)
	}
	if !slices.Contains(serverPreview.SecretEnvKeys, "GITHUB_TOKEN") {
		t.Fatalf("secret keys = %v, want GITHUB_TOKEN named", serverPreview.SecretEnvKeys)
	}
	if len(preview.Skills.Skills) != 1 || preview.Skills.Skills[0].Name != "handbook" {
		t.Fatalf("the skill preview = %+v, want the one skill", preview.Skills.Skills)
	}

	var applied client.CapabilityImportApplyResult
	capabilityInto(t, started.client, client.MethodCapabilityImportApply, client.CapabilityImportApplyParams{Sources: sources}, &applied)
	if len(applied.Imported) != 2 {
		t.Fatalf("the apply imported %+v (failed %+v), want both candidates", applied.Imported, applied.Failed)
	}
	if applied.Snapshot == nil || len(applied.Snapshot.Servers) != 1 {
		t.Fatalf("the apply snapshot = %+v, want the imported server", applied.Snapshot)
	}
	if applied.Snapshot.Servers[0].ID != "issues" || !slices.Contains(applied.Snapshot.Servers[0].SecretEnvKeys, "GITHUB_TOKEN") {
		t.Fatalf("the imported server = %+v, want its secret key named", applied.Snapshot.Servers[0])
	}
	document := capabilitiesDocument(t, started.dir)
	if strings.Contains(document, apiSecret) {
		t.Fatalf("capabilities.json holds the imported secret: %s", document)
	}
	stored := started.daemon.capabilities.Servers()
	if len(stored) != 1 || stored[0].Env["GITHUB_TOKEN"] != apiSecret {
		t.Fatalf("the imported server = %+v, want the secret in the secret store", stored)
	}
	if _, err := os.Stat(filepath.Join(started.dir, skillDirName, "handbook", skillFileName)); err != nil {
		t.Fatalf("the imported skill was not written: %v", err)
	}
	// No source file was touched: both still hold exactly what the test wrote.
	if raw, err := os.ReadFile(configPath); err != nil || string(raw) != config {
		t.Fatalf("the imported configuration file changed: %v", err)
	}
	if raw, err := os.ReadFile(skillPath); err != nil || string(raw) != skillDocument {
		t.Fatalf("the imported skill file changed: %v", err)
	}

	// A second apply collides with both stored capabilities.
	var skipped client.CapabilityImportApplyResult
	capabilityInto(t, started.client, client.MethodCapabilityImportApply, client.CapabilityImportApplyParams{
		Sources: sources, OnConflict: client.CapabilityImportSkip,
	}, &skipped)
	if len(skipped.Skipped) != 2 || len(skipped.Imported) != 0 {
		t.Fatalf("the skipping apply = %+v, want both candidates skipped", skipped)
	}

	var renamed client.CapabilityImportApplyResult
	capabilityInto(t, started.client, client.MethodCapabilityImportApply, client.CapabilityImportApplyParams{
		Sources: sources, OnConflict: client.CapabilityImportRename,
	}, &renamed)
	if renamed.Renamed["issues"] == "" || renamed.Renamed["handbook"] == "" {
		t.Fatalf("the renaming apply = %+v, want both candidates under a free name", renamed)
	}
	if len(renamed.Imported) != 2 || len(renamed.Failed) != 0 {
		t.Fatalf("the renaming apply = %+v (failed %+v), want both stored", renamed.Imported, renamed.Failed)
	}
	if _, err := os.Stat(filepath.Join(started.dir, skillDirName, renamed.Renamed["handbook"], skillFileName)); err != nil {
		t.Fatalf("the renamed skill was not written: %v", err)
	}

	var overwritten client.CapabilityImportApplyResult
	capabilityInto(t, started.client, client.MethodCapabilityImportApply, client.CapabilityImportApplyParams{
		Sources: sources, OnConflict: client.CapabilityImportOverwrite,
	}, &overwritten)
	if len(overwritten.Overwritten) != 2 || len(overwritten.Failed) != 0 {
		t.Fatalf("the overwriting apply = %+v (failed %+v), want both replaced", overwritten.Overwritten, overwritten.Failed)
	}
	types := capabilityEvents(t, started.client)
	if !slices.Contains(types, client.EventMCPChanged) || !slices.Contains(types, client.EventSkillChanged) {
		t.Fatalf("events = %v, want %s and %s", types, client.EventMCPChanged, client.EventSkillChanged)
	}

	if _, err := started.client.Call(testContext(t), client.MethodCapabilityImportApply, client.CapabilityImportApplyParams{
		Sources: sources, OnConflict: "maybe",
	}); !errors.Is(err, client.ErrRPC) {
		t.Fatalf("an unknown conflict strategy error = %v, want a refusal", err)
	}
	if _, err := started.client.Call(testContext(t), client.MethodCapabilityImportPreview, client.CapabilityImportPreviewParams{}); !errors.Is(err, client.ErrRPC) {
		t.Fatalf("a preview without sources error = %v, want a refusal", err)
	}
}

// TestCapabilityImportKeepsADisabledServerAndRestoresMaskedArguments proves a
// server a source declares disabled is imported as a disabled server, and that
// the argument and the URL the preview masked are stored as the source wrote
// them: the preview is what a person sees, the store holds what runs.
func TestCapabilityImportKeepsADisabledServerAndRestoresMaskedArguments(t *testing.T) {
	apiKey := "sk-" + strings.Repeat("a", 16)
	started := startTestDaemon(t, nil)
	cleanupCanonicalSkills(t, started.dir)

	root := t.TempDir()
	configPath := filepath.Join(root, ".claude.json")
	config := `{
  "mcpServers": {
    "paused": {
      "command": "mcp-paused",
      "args": ["--stdio", "--api-key", "` + apiKey + `"],
      "disabled": true
    },
    "remote": {
      "url": "https://mcp.example.test/sse?api_key=` + apiKey + `",
      "disabled": true
    }
  }
}`
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	sources := []client.CapabilityImportSource{{Path: configPath, Format: "claude-json", Label: "claude"}}

	previewRaw := capabilityInto(t, started.client, client.MethodCapabilityImportPreview,
		client.CapabilityImportPreviewParams{Sources: sources}, nil)
	if strings.Contains(string(previewRaw), apiKey) {
		t.Fatalf("the preview carries a plaintext credential: %s", previewRaw)
	}
	var preview client.CapabilityImportPreviewResult
	if err := json.Unmarshal(previewRaw, &preview); err != nil {
		t.Fatalf("decode the preview: %v", err)
	}
	if len(preview.MCP.Servers) != 2 {
		t.Fatalf("the MCP preview = %+v, want both servers", preview.MCP.Servers)
	}
	for _, server := range preview.MCP.Servers {
		if server.Preview.Status != client.CapabilityImportStatusDisabled {
			t.Fatalf("candidate %s = %q, want disabled", server.Preview.Name, server.Preview.Status)
		}
		if server.Preview.Name == "paused" {
			if got := server.Preview.Args[2]; got != "***" {
				t.Errorf("the masked argument = %q, want a placeholder", got)
			}
			if len(server.Preview.SecretArgIndexes) != 1 || server.Preview.SecretArgIndexes[0] != 2 {
				t.Errorf("secret argument positions = %v, want the one masked argument", server.Preview.SecretArgIndexes)
			}
		}
		if server.Preview.Name == "remote" && !server.Preview.SecretURL {
			t.Errorf("the masked url = %q, want it marked", server.Preview.URL)
		}
	}

	var applied client.CapabilityImportApplyResult
	capabilityInto(t, started.client, client.MethodCapabilityImportApply, client.CapabilityImportApplyParams{Sources: sources}, &applied)
	if len(applied.Imported) != 2 || len(applied.Failed) != 0 {
		t.Fatalf("the apply imported %+v (failed %+v), want both candidates", applied.Imported, applied.Failed)
	}
	stored := map[string]struct {
		enabled bool
		args    []string
		url     string
	}{}
	for _, server := range started.daemon.capabilities.Servers() {
		stored[server.ID] = struct {
			enabled bool
			args    []string
			url     string
		}{enabled: server.Enabled, args: server.Args, url: server.URL}
	}
	paused, ok := stored["paused"]
	if !ok {
		t.Fatalf("the disabled server was not stored: %+v", stored)
	}
	if paused.enabled {
		t.Error("the server the source declared disabled was stored enabled")
	}
	if len(paused.args) != 3 || paused.args[2] != apiKey {
		t.Errorf("stored args = %v, want the raw argument the preview masked", paused.args)
	}
	remote, ok := stored["remote"]
	if !ok {
		t.Fatalf("the disabled remote server was not stored: %+v", stored)
	}
	if remote.enabled {
		t.Error("the remote server the source declared disabled was stored enabled")
	}
	if !strings.Contains(remote.url, apiKey) {
		t.Errorf("stored url = %q, want the raw url the preview masked", remote.url)
	}
}

// TestCapabilityMCPTestProbesThroughThePool drives mcp.test against a server that
// answers in process, so no external program is started.
func TestCapabilityMCPTestProbesThroughThePool(t *testing.T) {
	started := startTestDaemon(t, nil)
	capabilityInto(t, started.client, client.MethodMCPUpsert, client.MCPServerUpsert{
		ID:       "issues",
		Enabled:  true,
		Command:  "cap-test-upstream-that-is-never-executed",
		Exposure: "deferred",
	}, nil)

	// The pool of the daemon is swapped for one whose upstream speaks in this
	// process, the way the bridge tests do.
	real := started.daemon.firewall
	fake := &capFakeUpstream{tools: []capFakeTool{
		{Name: "search", Description: "Search the issues"},
		{Name: "close", Description: "Close an issue"},
	}}
	started.daemon.firewall = firewallWithFakeUpstream(t, fake)
	t.Cleanup(func() { started.daemon.firewall = real })

	var result client.MCPTestResult
	capabilityInto(t, started.client, client.MethodMCPTest, map[string]string{"id": "issues"}, &result)
	if !result.Healthy || result.Error != "" {
		t.Fatalf("mcp.test = %+v, want a healthy server", result)
	}
	slices.Sort(result.Tools)
	if result.ToolCount != 2 || !slices.Equal(result.Tools, []string{"close", "search"}) {
		t.Fatalf("mcp.test tools = %+v, want the two announced tools", result)
	}
	if result.LatencyMs < 0 {
		t.Fatalf("mcp.test latency = %d, want a measured latency", result.LatencyMs)
	}

	var views []client.ManagedMCPServerView
	capabilityInto(t, started.client, client.MethodMCPList, nil, &views)
	if len(views) != 1 || views[0].Health != client.MCPHealthHealthy {
		t.Fatalf("mcp.list after the probe = %+v, want the server healthy", views)
	}
	if views[0].ToolCount != 2 {
		t.Fatalf("mcp.list tool count = %d, want the two announced tools", views[0].ToolCount)
	}
}

// TestCapabilitySurfaceSplitsReadsFromWrites pins the boundary a paired device
// meets: it reads what this computer governs and may not change one thing.
func TestCapabilitySurfaceSplitsReadsFromWrites(t *testing.T) {
	started := startTestDaemon(t, func(cfg *Config) {
		cfg.Address = "127.0.0.1:0"
	})
	ctx := testContext(t)
	cleanupCanonicalSkills(t, started.dir)
	address := started.daemon.Address()
	if address == "" {
		t.Fatal("Address() is empty, want the loopback listener")
	}
	paired := pairedDeviceClient(t, started, address)

	capabilityInto(t, started.client, client.MethodMCPUpsert, client.MCPServerUpsert{
		ID: "issues", Enabled: true, Command: "mcp-issues",
		SecretEnv: map[string]string{"GITHUB_TOKEN": "test-only-paired-token"},
	}, nil)
	capabilityInto(t, started.client, client.MethodSkillUpsert, client.SkillUpsert{
		Name: "release-notes", Description: "Write the release notes", Content: "# Notes" + "\n",
	}, nil)
	reads := map[string]any{
		client.MethodCapabilitySnapshot:    nil,
		client.MethodMCPList:               nil,
		client.MethodSkillList:             client.SkillListParams{},
		client.MethodSkillGet:              map[string]string{"name": "release-notes"},
		client.MethodCapabilityBindingsGet: nil,
	}
	for _, method := range client.CapabilityReadOnlyMethods() {
		params, ok := reads[method]
		if !ok {
			t.Fatalf("the test does not cover the read %s", method)
		}
		raw, err := paired.Call(ctx, method, params)
		if err != nil {
			t.Fatalf("%s over the authenticated listener error = %v, want it served", method, err)
		}
		if strings.Contains(string(raw), "test-only-paired-token") {
			t.Fatalf("%s over the authenticated listener carries a plaintext secret: %s", method, raw)
		}
	}
	privileged := client.CapabilityPrivilegedMethods()
	if len(privileged) != 10 {
		t.Fatalf("CapabilityPrivilegedMethods() = %v, want the ten writes", privileged)
	}
	for _, method := range privileged {
		// The payload is deliberately valid, so the refusal comes from the
		// listener and not from the parameters.
		params := map[string]any{"id": "issues", "name": "release-notes", "enabled": true, "command": "mcp-issues"}
		if _, err := paired.Call(ctx, method, params); !errors.Is(err, client.ErrRPC) {
			t.Fatalf("%s over the authenticated listener error = %v, want a refusal", method, err)
		}
	}
	// Nothing the paired device sent reached the store: the server and the skill
	// are the two the test wrote itself, with their own command and content.
	var views []client.ManagedMCPServerView
	capabilityInto(t, started.client, client.MethodMCPList, nil, &views)
	if len(views) != 1 || views[0].ID != "issues" || views[0].Command != "mcp-issues" {
		t.Fatalf("mcp.list = %+v, want only the server the test stored", views)
	}
	var skills []client.SkillSummary
	capabilityInto(t, started.client, client.MethodSkillList, client.SkillListParams{}, &skills)
	if len(skills) != len(capbroker.DefaultBuiltinSkills())+1 {
		t.Fatalf("skill.list = %+v, want the skill the test stored beside the builtin skills", skills)
	}
	if stored, ok := findSkillSummary(skills, "release-notes"); !ok || stored.Layer != skillLayerCanonical {
		t.Fatalf("skill.list = %+v, want the canonical skill the test stored", skills)
	}
	if _, err := os.Stat(filepath.Join(started.dir, skillDirName, "handbook")); !os.IsNotExist(err) {
		t.Fatalf("stat the skill folder = %v, want it absent", err)
	}
}

// TestCapabilitySnapshotReportsEveryPiece proves capability.snapshot answers the
// whole picture in one read.
func TestCapabilitySnapshotReportsEveryPiece(t *testing.T) {
	started := startTestDaemon(t, nil)
	cleanupCanonicalSkills(t, started.dir)
	capabilityInto(t, started.client, client.MethodMCPUpsert, client.MCPServerUpsert{
		ID: "issues", Enabled: true, Command: "mcp-issues",
		SecretEnv: map[string]string{"GITHUB_TOKEN": "test-only-snapshot-token"},
	}, nil)
	capabilityInto(t, started.client, client.MethodSkillUpsert, client.SkillUpsert{
		Name: "release-notes", Description: "Write the release notes", Content: "# Notes" + "\n",
	}, nil)

	raw := capabilityCall(t, started.client, client.MethodCapabilitySnapshot, nil)
	if strings.Contains(string(raw), "test-only-snapshot-token") {
		t.Fatalf("capability.snapshot carries a plaintext secret: %s", raw)
	}
	var snapshot client.CapabilitySnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatalf("decode capability.snapshot: %v", err)
	}
	if len(snapshot.Servers) != 1 || snapshot.Servers[0].ID != "issues" {
		t.Fatalf("snapshot servers = %+v, want the one server", snapshot.Servers)
	}
	if len(snapshot.Skills) != len(capbroker.DefaultBuiltinSkills())+1 {
		t.Fatalf("snapshot skills = %+v, want the written skill beside the builtin skills", snapshot.Skills)
	}
	if stored, ok := findSkillSummary(snapshot.Skills, "release-notes"); !ok || stored.Layer != skillLayerCanonical {
		t.Fatalf("snapshot skills = %+v, want the canonical skill", snapshot.Skills)
	}
	if snapshot.PlacementMode != placementModeName() || !snapshot.ProtectCanonicalReadOnly {
		t.Fatalf("snapshot placement = %+v, want %q and a read-only canonical store", snapshot, placementModeName())
	}
	if !slices.Contains(snapshot.Bindings.Global.EnableMCP, "issues") {
		t.Fatalf("snapshot bindings = %+v, want the server in the global layer", snapshot.Bindings)
	}
}
