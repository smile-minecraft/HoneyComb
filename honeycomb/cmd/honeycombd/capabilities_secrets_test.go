package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capimport"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// TestCapabilitiesFileNeverHoldsAnArgumentOrURLCredential writes a stdio server
// whose credential travels as a flag and an HTTP server whose endpoint carries a
// password and a key: the file names the masked positions and the store holds
// the values, so a reader of the file learns neither.
func TestCapabilitiesFileNeverHoldsAnArgumentOrURLCredential(t *testing.T) {
	dir := t.TempDir()
	kr := newCredentialFakeKeyring()
	store, path := capabilitiesStoreFor(t, dir, kr)

	const (
		argToken    = "sk-argumentOnlyInTheSecretStore"
		urlPassword = "urlPasswordOnlyInTheSecretStore"
		urlToken    = "urlQueryTokenOnlyInTheSecretStore"
		rawURL      = "https://ada:" + urlPassword + "@mcp.example.test/sse?api_key=" + urlToken + "&sse=true"
	)
	servers := []ManagedMCPServer{
		{
			ID:      "github",
			Enabled: true,
			Command: "npx",
			Args:    []string{"-y", "@modelcontextprotocol/server-github", "--api-key", argToken, "--port", "3000"},
		},
		{
			ID:      "context7",
			Enabled: true,
			URL:     rawURL,
		},
	}
	if err := store.SetServers(servers); err != nil {
		t.Fatalf("SetServers() error = %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read capabilities.json: %v", err)
	}
	for _, secret := range []string{argToken, urlPassword, urlToken} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("capabilities.json holds the credential %q: %s", secret, raw)
		}
	}
	for _, want := range []string{"secretArgIndexes", "secretURL", capimport.MaskedValue, "--api-key"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("capabilities.json does not name %q: %s", want, raw)
		}
	}

	// A later start reads the values back, so the servers run with their keys.
	again, err := loadCapabilities(path, withCapabilitiesSecretStore(openCredentialStore(t, dir, kr)))
	if err != nil {
		t.Fatalf("loadCapabilities() error = %v", err)
	}
	back := again.Servers()
	if len(back) != 2 {
		t.Fatalf("loaded %d servers, want 2", len(back))
	}
	if got := back[0].Args[3]; got != argToken {
		t.Fatalf("github argument = %q, want the value from the store", got)
	}
	if !slices.Equal(back[0].SecretArgIndexes, []int{3}) {
		t.Fatalf("github secret argument positions = %v, want [3]", back[0].SecretArgIndexes)
	}
	if got := back[1].URL; got != rawURL {
		t.Fatalf("context7 url = %q, want the endpoint from the store", got)
	}
	if !back[1].SecretURL {
		t.Fatal("context7 lost its secret url mark")
	}
	specs, err := again.UpstreamSpecs()
	if err != nil {
		t.Fatalf("UpstreamSpecs() error = %v", err)
	}
	if got := specs[0].Args[3]; got != argToken {
		t.Fatalf("spec argument = %q, want the value from the store", got)
	}
	if got := specs[1].URL; got != rawURL {
		t.Fatalf("spec url = %q, want the endpoint from the store", got)
	}
}

// TestCapabilitiesMigrateAHandEditedArgumentAndURL covers a file an earlier
// version wrote: the credential of an argument and of a URL still sit in the
// clear, so the next start moves them into the store and rewrites the file.
func TestCapabilitiesMigrateAHandEditedArgumentAndURL(t *testing.T) {
	dir := t.TempDir()
	kr := newCredentialFakeKeyring()
	path := filepath.Join(dir, capabilitiesFileName)
	const (
		argToken = "sk-legacyArgumentTokenInTheFile"
		urlToken = "legacyUrlQueryTokenInTheFile"
		rawURL   = "https://mcp.example.test/sse?api_key=" + urlToken + "&sse=true"
	)
	if err := os.WriteFile(path, []byte(`{
  "version": 1,
  "servers": [
    {"id": "github", "enabled": true, "command": "npx", "args": ["-y", "server", "--api-key", "`+argToken+`"]},
    {"id": "context7", "enabled": true, "url": "`+rawURL+`"}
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
	if strings.Contains(string(raw), argToken) || strings.Contains(string(raw), urlToken) {
		t.Fatalf("the file still holds a credential after the start:\n%s", raw)
	}
	if !strings.Contains(string(raw), "secretArgIndexes") || !strings.Contains(string(raw), "secretURL") {
		t.Fatalf("the file does not name the masked positions:\n%s", raw)
	}
	servers := store.Servers()
	if len(servers) != 2 {
		t.Fatalf("Servers() = %+v, want two servers", servers)
	}
	if got := servers[0].Args[3]; got != argToken {
		t.Fatalf("argument = %q, want the credential the store captured", got)
	}
	if got := servers[1].URL; got != rawURL {
		t.Fatalf("url = %q, want the endpoint the store captured", got)
	}
}

// TestCapabilitiesMaskedServerViewHidesArgumentAndURLCredentials pins the view
// a client reads: a credential argument keeps its place as the mask and a
// credential URL keeps its endpoint without its credential.
func TestCapabilitiesMaskedServerViewHidesArgumentAndURLCredentials(t *testing.T) {
	const (
		argToken = "sk-viewArgumentOnlyInTheSecretStore"
		urlToken = "viewUrlQueryTokenOnlyInTheSecretStore"
		rawURL   = "https://mcp.example.test/sse?api_key=" + urlToken + "&sse=true"
	)
	server := ManagedMCPServer{
		ID:               "github",
		Enabled:          true,
		Command:          "npx",
		Args:             []string{"-y", "server", "--api-key", argToken},
		SecretArgIndexes: []int{3},
		URL:              rawURL,
		SecretURL:        true,
	}
	view := maskedServerView(server, capabilityServerMeta{DisplayName: "GitHub"})
	if got := view.Args[3]; got != capimport.MaskedValue {
		t.Fatalf("view argument = %q, want %q", got, capimport.MaskedValue)
	}
	if view.Args[0] != "-y" || view.Args[2] != "--api-key" {
		t.Fatalf("view arguments = %v, want the plain arguments kept", view.Args)
	}
	if strings.Contains(view.URL, urlToken) {
		t.Fatalf("view url = %q, leaked the credential", view.URL)
	}
	if !strings.Contains(view.URL, "mcp.example.test/sse") {
		t.Fatalf("view url = %q, want the endpoint kept", view.URL)
	}
}

// TestMergeMCPServerKeepsStoredCredentialsForTheMask covers the round trip of an
// edit: the client only ever saw the mask of a credential argument and of a URL,
// so sending those back has to keep the values the store holds, while a value the
// client typed replaces them.
func TestMergeMCPServerKeepsStoredCredentialsForTheMask(t *testing.T) {
	const (
		argToken    = "sk-storedArgumentOnlyInTheSecretStore"
		urlPassword = "storedUrlPasswordOnlyInTheSecretStore"
		urlToken    = "storedUrlQueryTokenInTheSecret"
		rawURL      = "https://ada:" + urlPassword + "@mcp.example.test/sse?api_key=" + urlToken + "&sse=true"
	)
	existing := ManagedMCPServer{
		ID:               "github",
		Enabled:          true,
		Command:          "npx",
		Args:             []string{"-y", "server", "--api-key", argToken},
		SecretArgIndexes: []int{3},
		URL:              rawURL,
		SecretURL:        true,
	}
	view := maskedServerView(existing, capabilityServerMeta{})
	merged := mergeMCPServer(existing, true, client.MCPServerUpsert{
		ID:      view.ID,
		Enabled: true,
		Command: view.Command,
		Args:    view.Args,
		URL:     view.URL,
	}, "github", "")
	if got := merged.Args[3]; got != argToken {
		t.Fatalf("merged argument = %q, want the stored credential", got)
	}
	if !slices.Equal(merged.SecretArgIndexes, []int{3}) {
		t.Fatalf("merged secret argument positions = %v, want [3]", merged.SecretArgIndexes)
	}
	if got := merged.URL; got != rawURL {
		t.Fatalf("merged url = %q, want the stored endpoint", got)
	}
	if !merged.SecretURL {
		t.Fatal("merged server lost its secret url mark")
	}

	const (
		newArgument = "sk-brandNewArgumentInTheRequest"
		newURL      = "https://mcp.example.test/sse?api_key=brandNewUrlTokenInTheRequest&sse=true"
	)
	replaced := mergeMCPServer(existing, true, client.MCPServerUpsert{
		ID:      "github",
		Enabled: true,
		Command: "npx",
		Args:    []string{"-y", "server", "--api-key", newArgument},
		URL:     newURL,
	}, "github", "")
	if got := replaced.Args[3]; got != newArgument {
		t.Fatalf("replaced argument = %q, want the new value", got)
	}
	if got := replaced.URL; got != newURL {
		t.Fatalf("replaced url = %q, want the new endpoint", got)
	}
}
