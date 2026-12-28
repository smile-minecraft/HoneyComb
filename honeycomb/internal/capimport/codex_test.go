package capimport

import (
	"strings"
	"testing"
)

func TestInspectMCPCodexTOML(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := writeFixture(t, dir, "config.toml", `
model = "gpt-5"

[mcp_servers.github]
command = "npx"
args = ["-y", "@mcp/github"]
env = { GITHUB_TOKEN = "ghp_abcdefghijklmnop", LOG_LEVEL = "info" }
http_headers = { "X-Trace" = "on" }
bearer_token_env_var = "GITHUB_TOKEN"

[mcp_servers.github.env_http_headers]
Authorization = "AUTH_HEADER_VALUE"

[mcp_servers.docs]
url = "https://docs.test/mcp"
enabled = false

[mcp_servers.bad]
args = ["only-args"]
`)

	result := InspectMCP([]SourceRoot{{Path: path, Format: FormatCodexTOML}})
	if len(result.Servers) != 3 {
		t.Fatalf("servers = %d, want 3: %v", len(result.Servers), serverNames(result))
	}

	github := findServer(t, result, "github")
	if github.Preview.Status != StatusReady {
		t.Errorf("github status = %q, want ready (%s)", github.Preview.Status, github.Preview.Problem)
	}
	if github.Preview.Command != "npx" {
		t.Errorf("github command = %q", github.Preview.Command)
	}
	if got := strings.Join(github.Preview.Args, " "); got != "-y @mcp/github" {
		t.Errorf("github args = %q", got)
	}
	if github.Preview.Env["GITHUB_TOKEN"] != MaskedValue {
		t.Errorf("github GITHUB_TOKEN = %q, want masked", github.Preview.Env["GITHUB_TOKEN"])
	}
	if github.Preview.Env["LOG_LEVEL"] != "info" {
		t.Errorf("github LOG_LEVEL = %q, want info", github.Preview.Env["LOG_LEVEL"])
	}
	if github.Preview.BearerTokenEnvVar != "GITHUB_TOKEN" {
		t.Errorf("github bearer_token_env_var = %q", github.Preview.BearerTokenEnvVar)
	}
	if github.Preview.Headers["X-Trace"] != "on" {
		t.Errorf("github X-Trace = %q, want on", github.Preview.Headers["X-Trace"])
	}
	if github.Preview.Headers["Authorization"] != MaskedValue {
		t.Errorf("github env_http_headers Authorization = %q, want masked", github.Preview.Headers["Authorization"])
	}
	if got := strings.Join(github.Preview.SecretHeaderKeys, ","); got != "Authorization" {
		t.Errorf("github SecretHeaderKeys = %q, want Authorization", got)
	}
	if _, captured := github.Secrets.Headers["Authorization"]; captured {
		t.Error("an env_http_headers value must not be captured as a secret: the value lives in the environment")
	}
	if github.Preview.Source.Pointer != "[mcp_servers.github]" {
		t.Errorf("github pointer = %q", github.Preview.Source.Pointer)
	}

	docs := findServer(t, result, "docs")
	if docs.Preview.Status != StatusDisabled {
		t.Errorf("docs status = %q, want disabled", docs.Preview.Status)
	}
	if docs.Preview.URL != "https://docs.test/mcp" {
		t.Errorf("docs url = %q", docs.Preview.URL)
	}

	bad := findServer(t, result, "bad")
	if bad.Preview.Status != StatusInvalid {
		t.Errorf("bad status = %q, want invalid", bad.Preview.Status)
	}
	if bad.Preview.Problem == "" {
		t.Error("bad problem is empty")
	}
	assertNoSecretInJSON(t, result, "ghp_abcdefghijklmnop")
}

func TestInspectMCPCodexTOMLBrokenFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := writeFixture(t, dir, "config.toml", "this is = = not toml\n")

	result := InspectMCP([]SourceRoot{{Path: path, Format: FormatCodexTOML}})
	if len(result.Servers) != 1 {
		t.Fatalf("servers = %d, want 1: %v", len(result.Servers), serverNames(result))
	}
	candidate := result.Servers[0]
	if candidate.Preview.Status != StatusInvalid {
		t.Errorf("status = %q, want invalid", candidate.Preview.Status)
	}
	if candidate.Preview.Name != "config.toml" {
		t.Errorf("name = %q, want config.toml", candidate.Preview.Name)
	}
	if candidate.Preview.Problem == "" {
		t.Error("problem is empty, want the parse error")
	}
}

func TestInspectMCPCodexTOMLWithoutServersIsEmpty(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := writeFixture(t, dir, "config.toml", `model = "gpt-5"`)

	result := InspectMCP([]SourceRoot{{Path: path, Format: FormatCodexTOML}})
	if len(result.Servers) != 0 {
		t.Errorf("servers = %v, want none", serverNames(result))
	}
	if result.SourcesScanned != 1 {
		t.Errorf("SourcesScanned = %d, want 1", result.SourcesScanned)
	}
}

func TestInspectMCPCapabilitiesTOML(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := writeFixture(t, dir, "capabilities.toml", `
[mcp.context7]
url = "http://127.0.0.1:8123/mcp"
scopes = ["domain:study", "role:worker"]
read_only = true

[mcp.context7.headers]
Authorization = "Bearer local-token"

[mcp.filesystem]
command = "npx"
args = ["-y", "@modelcontextprotocol/server-filesystem", "/tmp/honeycomb"]

[mcp.filesystem.env]
NODE_ENV = "production"
`)

	result := InspectMCP([]SourceRoot{{Path: path, Format: FormatCapabilitiesTOML}})
	if len(result.Servers) != 2 {
		t.Fatalf("servers = %d, want 2: %v", len(result.Servers), serverNames(result))
	}

	context7 := findServer(t, result, "context7")
	if context7.Preview.Status != StatusReady {
		t.Errorf("context7 status = %q, want ready (%s)", context7.Preview.Status, context7.Preview.Problem)
	}
	if context7.Preview.URL != "http://127.0.0.1:8123/mcp" {
		t.Errorf("context7 url = %q", context7.Preview.URL)
	}
	if !context7.Preview.ReadOnly {
		t.Error("context7 readOnly = false, want true")
	}
	if got := strings.Join(context7.Preview.Scopes, ","); got != "domain:study,role:worker" {
		t.Errorf("context7 scopes = %q", got)
	}
	if context7.Preview.Headers["Authorization"] != MaskedValue {
		t.Errorf("context7 Authorization = %q, want masked", context7.Preview.Headers["Authorization"])
	}
	if context7.Secrets.Headers["Authorization"] != "Bearer local-token" {
		t.Error("context7 raw header was not captured in Secrets")
	}
	if context7.Preview.Source.Pointer != "[mcp.context7]" {
		t.Errorf("context7 pointer = %q", context7.Preview.Source.Pointer)
	}

	filesystem := findServer(t, result, "filesystem")
	if filesystem.Preview.Env["NODE_ENV"] != "production" {
		t.Errorf("filesystem NODE_ENV = %q, want production", filesystem.Preview.Env["NODE_ENV"])
	}
	if len(filesystem.Preview.SecretEnvKeys) != 0 {
		t.Errorf("filesystem SecretEnvKeys = %v, want none", filesystem.Preview.SecretEnvKeys)
	}
	assertNoSecretInJSON(t, result, "Bearer local-token")
}

func TestInspectMCPCapabilitiesTOMLBrokenFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := writeFixture(t, dir, "capabilities.toml", `
[mcp.context7]
command = "npx"
[unknown.table]
key = "value"
`)

	result := InspectMCP([]SourceRoot{{Path: path, Format: FormatCapabilitiesTOML}})
	if len(result.Servers) != 1 {
		t.Fatalf("servers = %d, want 1: %v", len(result.Servers), serverNames(result))
	}
	candidate := result.Servers[0]
	if candidate.Preview.Status != StatusInvalid {
		t.Errorf("status = %q, want invalid", candidate.Preview.Status)
	}
	if candidate.Preview.Name != "capabilities.toml" {
		t.Errorf("name = %q, want capabilities.toml", candidate.Preview.Name)
	}
}
