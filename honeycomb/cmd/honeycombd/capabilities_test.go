package main

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// capabilitiesStoreFor opens the unified store of a temporary data folder.
func capabilitiesStoreFor(t *testing.T, dir string, kr *credentialFakeKeyring) (*capabilitiesStore, string) {
	t.Helper()
	path := filepath.Join(dir, capabilitiesFileName)
	store, err := loadCapabilities(path, withCapabilitiesSecretStore(openCredentialStore(t, dir, kr)))
	if err != nil {
		t.Fatalf("loadCapabilities() error = %v", err)
	}
	return store, path
}

// TestCapabilitiesFileNeverHoldsACredential writes a server whose environment
// holds a token and whose headers hold a bearer key, and reads the file back: the
// names of the keys are there, their values are only in the encrypted store.
func TestCapabilitiesFileNeverHoldsACredential(t *testing.T) {
	dir := t.TempDir()
	kr := newCredentialFakeKeyring()
	store, path := capabilitiesStoreFor(t, dir, kr)

	const (
		token   = "ghp_capabilitiesTestTokenOnlyInTheStore"
		bearer  = "Bearer capabilitiesTestHeaderOnlyInTheStore"
		context = "context7-capabilitiesTestToken"
	)
	servers := []ManagedMCPServer{
		{
			ID:       "github",
			Enabled:  true,
			Command:  "npx",
			Args:     []string{"-y", "@modelcontextprotocol/server-github"},
			Env:      map[string]string{"GITHUB_PERSONAL_ACCESS_TOKEN": token, "LOG_LEVEL": "debug"},
			Headers:  map[string]string{"Authorization": bearer},
			ReadOnly: true,
		},
		{
			ID:      "context7",
			Enabled: true,
			URL:     "https://mcp.example.com/mcp",
			Env:     map[string]string{"CONTEXT7_API_KEY": context},
		},
	}
	if err := store.SetServers(servers); err != nil {
		t.Fatalf("SetServers() error = %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read capabilities.json: %v", err)
	}
	for _, secret := range []string{token, bearer, "capabilitiesTestHeaderOnlyInTheStore", context} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("capabilities.json holds the credential %q:\n%s", secret, raw)
		}
	}
	for _, want := range []string{
		"secretEnvKeys", "GITHUB_PERSONAL_ACCESS_TOKEN", "CONTEXT7_API_KEY",
		"secretHeaderKeys", "Authorization", "LOG_LEVEL",
	} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("capabilities.json does not name %q:\n%s", want, raw)
		}
	}
	if info, err := os.Stat(path); err != nil {
		t.Fatal(err)
	} else if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("capabilities.json mode = %v, want 0600", info.Mode().Perm())
	}

	// The values are in the encrypted store, under the key of their server.
	secrets := openCredentialStore(t, dir, kr)
	ids, err := secrets.IDs()
	if err != nil {
		t.Fatalf("secret store IDs() error = %v", err)
	}
	if !slices.Contains(ids, "mcp/github") || !slices.Contains(ids, "mcp/context7") {
		t.Fatalf("secret store IDs() = %v, want mcp/github and mcp/context7", ids)
	}

	// A later start reads them back, so the servers run with their keys.
	again, err := loadCapabilities(path, withCapabilitiesSecretStore(openCredentialStore(t, dir, kr)))
	if err != nil {
		t.Fatalf("loadCapabilities() error = %v", err)
	}
	back := again.Servers()
	if len(back) != 2 {
		t.Fatalf("loaded %d servers, want 2", len(back))
	}
	github := back[0]
	if github.Env["GITHUB_PERSONAL_ACCESS_TOKEN"] != token {
		t.Fatalf("github token = %q, want the value from the store", github.Env["GITHUB_PERSONAL_ACCESS_TOKEN"])
	}
	if github.Headers["Authorization"] != bearer {
		t.Fatalf("github header = %q, want the value from the store", github.Headers["Authorization"])
	}
	if github.Env["LOG_LEVEL"] != "debug" {
		t.Fatalf("github LOG_LEVEL = %q, want debug", github.Env["LOG_LEVEL"])
	}
	if !github.ReadOnly {
		t.Fatal("github lost its read-only mark")
	}
	specs, err := again.UpstreamSpecs()
	if err != nil {
		t.Fatalf("UpstreamSpecs() error = %v", err)
	}
	if len(specs) != 2 || specs[0].Name != "github" || specs[1].Name != "context7" {
		t.Fatalf("UpstreamSpecs() = %v, want github then context7", specs)
	}
	if specs[0].Env["GITHUB_PERSONAL_ACCESS_TOKEN"] != token || specs[0].Headers["Authorization"] != bearer {
		t.Fatal("the broker spec does not carry the credentials of the store")
	}
	if specs[1].Env["CONTEXT7_API_KEY"] != context {
		t.Fatal("the broker spec of an http server does not carry its key")
	}

	// Removing a server takes its entry of the store with it.
	if err := again.SetServers(back[:1]); err != nil {
		t.Fatalf("SetServers() error = %v", err)
	}
	ids, err = openCredentialStore(t, dir, kr).IDs()
	if err != nil {
		t.Fatalf("secret store IDs() error = %v", err)
	}
	if slices.Contains(ids, "mcp/context7") {
		t.Fatalf("secret store still holds mcp/context7 after the server was removed: %v", ids)
	}
}

// TestCapabilitiesResolveTheFourLayers walks Global, Project, Agent and Account
// in that order: a layer may add what it enables and take away what it
// disables, a name one layer both enables and disables is disabled, and a
// read-only server stays read-only however the later layers speak of it.
func TestCapabilitiesResolveTheFourLayers(t *testing.T) {
	config := CapabilitiesConfig{
		Version: capabilitiesVersion,
		Servers: []ManagedMCPServer{
			{ID: "alpha", Enabled: true},
			{ID: "beta", Enabled: true, ReadOnly: true},
			{ID: "gamma", Enabled: false},
		},
		Skills: ManagedSkillsConfig{
			Paths:    []string{"/srv/honeycomb/skills"},
			Enabled:  []string{"review", "deploy"},
			Disabled: []string{"deploy"},
		},
		Projects: map[string]ScopeOverride{
			"project-1": {
				DisableMCP:           []string{"alpha"},
				ReadOnlyMCP:          []string{"alpha"},
				ToolExposureOverride: "deferred",
			},
		},
		Agents: map[string]ScopeOverride{
			"claude": {
				// The same layer enables and disables alpha: it is disabled.
				EnableMCP:    []string{"alpha", "gamma"},
				DisableMCP:   []string{"alpha"},
				EnableSkills: []string{"review", "writing"},
			},
		},
		Accounts: map[string]ScopeOverride{
			"work": {
				EnableMCP:            []string{"alpha"},
				ReadOnlyMCP:          []string{"beta"},
				ToolExposureOverride: "eager",
			},
		},
	}

	bindings, err := config.Resolve(PolicyScope{ProjectID: "project-1", AgentID: "claude", AccountID: "work"})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if want := []string{"alpha", "beta", "gamma"}; !slices.Equal(bindings.Servers, want) {
		t.Fatalf("Servers = %v, want %v", bindings.Servers, want)
	}
	// alpha is read-only because the project said so, beta because the store
	// said so, and no layer can make either writable again.
	if want := []string{"alpha", "beta"}; !slices.Equal(bindings.ReadOnlyMCP, want) {
		t.Fatalf("ReadOnlyMCP = %v, want %v", bindings.ReadOnlyMCP, want)
	}
	if want := []string{"review", "writing"}; !slices.Equal(bindings.Skills, want) {
		t.Fatalf("Skills = %v, want %v", bindings.Skills, want)
	}
	if bindings.ToolExposure != "eager" {
		t.Fatalf("ToolExposure = %q, want eager", bindings.ToolExposure)
	}

	// The same document and the same scope always resolve the same way.
	again, err := config.Resolve(PolicyScope{ProjectID: "project-1", AgentID: "claude", AccountID: "work"})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if !reflect.DeepEqual(bindings, again) {
		t.Fatalf("Resolve() is not deterministic: %+v then %+v", bindings, again)
	}

	// Without a layer of its own, a session gets the global layer alone: deploy
	// is disabled for everybody and gamma is not enabled for anybody.
	global, err := config.Resolve(PolicyScope{})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if want := []string{"alpha", "beta"}; !slices.Equal(global.Servers, want) {
		t.Fatalf("global Servers = %v, want %v", global.Servers, want)
	}
	if want := []string{"review"}; !slices.Equal(global.Skills, want) {
		t.Fatalf("global Skills = %v, want %v", global.Skills, want)
	}
	if want := []string{"beta"}; !slices.Equal(global.ReadOnlyMCP, want) {
		t.Fatalf("global ReadOnlyMCP = %v, want %v", global.ReadOnlyMCP, want)
	}
	if global.ToolExposure != "" {
		t.Fatalf("global ToolExposure = %q, want the default", global.ToolExposure)
	}

	// The project layer alone: alpha is disabled there and read-only there.
	project, err := config.Resolve(PolicyScope{ProjectID: "project-1"})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if want := []string{"beta"}; !slices.Equal(project.Servers, want) {
		t.Fatalf("project Servers = %v, want %v", project.Servers, want)
	}
	if project.ToolExposure != "deferred" {
		t.Fatalf("project ToolExposure = %q, want deferred", project.ToolExposure)
	}
}

// TestCapabilitiesResolveRefusesAnUnknownExposure keeps a policy a session can
// not act on from being applied quietly.
func TestCapabilitiesResolveRefusesAnUnknownExposure(t *testing.T) {
	config := CapabilitiesConfig{
		Version: capabilitiesVersion,
		Servers: []ManagedMCPServer{{ID: "alpha", Enabled: true}},
		Agents: map[string]ScopeOverride{
			"claude": {ToolExposureOverride: "sometimes"},
		},
	}
	if _, err := config.Resolve(PolicyScope{AgentID: "claude"}); err == nil {
		t.Fatal("Resolve() accepted an unknown toolExposureOverride")
	}
}

// TestCapabilitiesImportTheOldTomlFile keeps what a capabilities.toml of an
// earlier version held, and moves its plain-text credentials into the encrypted
// store on the way in.
func TestCapabilitiesImportTheOldTomlFile(t *testing.T) {
	dir := t.TempDir()
	kr := newCredentialFakeKeyring()
	const legacy = `
[skills]
paths = ["/srv/honeycomb/skills"]
lazy_load = true

[mcp.context7]
command = "npx"
args = ["-y", "@upstash/context7-mcp"]
scopes = ["project:project-1"]
read_only = true

[mcp.context7.env]
CONTEXT7_API_KEY = "ctx7-capabilitiesTestToken"

[mcp.docs]
url = "https://mcp.example.com/mcp"

[mcp.docs.headers]
Authorization = "Bearer docs-capabilitiesTestHeader"
`
	legacyPath := filepath.Join(dir, legacyCapabilitiesFileName)
	if err := os.WriteFile(legacyPath, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	store, path := capabilitiesStoreFor(t, dir, kr)
	imported, err := store.importLegacyTOMLIfAbsent(legacyPath)
	if err != nil {
		t.Fatalf("importLegacyTOMLIfAbsent() error = %v", err)
	}
	if !imported {
		t.Fatal("importLegacyTOMLIfAbsent() imported nothing")
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read capabilities.json: %v", err)
	}
	for _, secret := range []string{"ctx7-capabilitiesTestToken", "docs-capabilitiesTestHeader"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("the imported capabilities.json holds the credential %q:\n%s", secret, raw)
		}
	}

	specs, err := store.UpstreamSpecs()
	if err != nil {
		t.Fatalf("UpstreamSpecs() error = %v", err)
	}
	if len(specs) != 2 {
		t.Fatalf("imported %d servers, want 2", len(specs))
	}
	byName := map[string]int{}
	for i, spec := range specs {
		byName[spec.Name] = i
	}
	context7, ok := byName["context7"]
	if !ok {
		t.Fatalf("the imported servers are %v, want context7 among them", specs)
	}
	if specs[context7].Command != "npx" || !slices.Equal(specs[context7].Args, []string{"-y", "@upstash/context7-mcp"}) {
		t.Fatalf("context7 = %+v, want the command and arguments of the file", specs[context7])
	}
	if !specs[context7].ReadOnly || !slices.Equal(specs[context7].Scopes, []string{"project:project-1"}) {
		t.Fatalf("context7 = %+v, want it read-only and scoped", specs[context7])
	}
	if specs[context7].Env["CONTEXT7_API_KEY"] != "ctx7-capabilitiesTestToken" {
		t.Fatalf("context7 key = %q, want the value from the store", specs[context7].Env["CONTEXT7_API_KEY"])
	}
	docs, ok := byName["docs"]
	if !ok {
		t.Fatalf("the imported servers are %v, want docs among them", specs)
	}
	if specs[docs].URL != "https://mcp.example.com/mcp" {
		t.Fatalf("docs url = %q, want the url of the file", specs[docs].URL)
	}
	if specs[docs].Headers["Authorization"] != "Bearer docs-capabilitiesTestHeader" {
		t.Fatalf("docs header = %q, want the value from the store", specs[docs].Headers["Authorization"])
	}

	config, err := store.Config()
	if err != nil {
		t.Fatalf("Config() error = %v", err)
	}
	if !config.Skills.LazyLoad {
		t.Fatal("the import lost lazy_load")
	}
	sources := store.skillSources()
	if len(sources) != 2 || sources[0].Root != filepath.Join(dir, skillDirName) || sources[1].Root != "/srv/honeycomb/skills" {
		t.Fatalf("skillSources() = %+v, want the canonical store and then the folder of the file", sources)
	}

	// The unified store has a file of its own now, so the old one is not read
	// again over it.
	imported, err = store.importLegacyTOMLIfAbsent(legacyPath)
	if err != nil {
		t.Fatalf("importLegacyTOMLIfAbsent() error = %v", err)
	}
	if imported {
		t.Fatal("importLegacyTOMLIfAbsent() imported over a capabilities.json that exists")
	}
}

// TestCapabilitiesMigrateAHandEditedCredential covers a file that still holds a
// credential: the next start moves it into the store and the file is rewritten
// without it.
func TestCapabilitiesMigrateAHandEditedCredential(t *testing.T) {
	dir := t.TempDir()
	kr := newCredentialFakeKeyring()
	path := filepath.Join(dir, capabilitiesFileName)
	const secret = "hand-written-capabilitiesTestToken"
	if err := os.WriteFile(path, []byte(`{
  "version": 1,
  "servers": [
    {"id": "github", "enabled": true, "command": "npx", "env": {"GITHUB_TOKEN": "`+secret+`"}}
  ]
}`), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := loadCapabilities(path, withCapabilitiesSecretStore(openCredentialStore(t, dir, kr)))
	if err != nil {
		t.Fatalf("loadCapabilities() error = %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatalf("the file still holds the credential after the start:\n%s", raw)
	}
	if servers := store.Servers(); len(servers) != 1 || servers[0].Env["GITHUB_TOKEN"] != secret {
		t.Fatalf("Servers() = %+v, want the credential read from the store", servers)
	}
}

// TestCapabilitiesRefuseAServerWithoutAKeyring keeps a credential from being
// dropped on the floor: with no store to hold it, the write fails and the old
// document stays.
func TestCapabilitiesRefuseAServerWithoutAKeyring(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, capabilitiesFileName)
	store, err := loadCapabilities(path)
	if err != nil {
		t.Fatalf("loadCapabilities() error = %v", err)
	}
	err = store.SetServers([]ManagedMCPServer{{
		ID:      "github",
		Enabled: true,
		Command: "npx",
		Env:     map[string]string{"GITHUB_TOKEN": "ghp_capabilitiesTestToken"},
	}})
	if err == nil {
		t.Fatal("SetServers() wrote a credential with no store to hold it")
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("capabilities.json exists after a failed write: %v", statErr)
	}
	if servers := store.Servers(); len(servers) != 0 {
		t.Fatalf("the store kept %+v after a failed write", servers)
	}
}
