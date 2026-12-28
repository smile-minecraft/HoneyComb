package capimport

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectMCPClaudeJSON(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := writeFixture(t, dir, ".claude.json", `{
  "numStartups": 12,
  "mcpServers": {
    "github": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-github"],
      "env": {
        "GITHUB_PERSONAL_ACCESS_TOKEN": "ghp_abcdefghijklmnopqrst",
        "LOG_LEVEL": "info"
      }
    },
    "local-http": {
      "type": "http",
      "url": "http://127.0.0.1:8123/mcp",
      "headers": {
        "Authorization": "Bearer abcdef",
        "X-Trace": "on"
      }
    },
    "broken": {"type": "stdio"}
  },
  "projects": {
    "/repo/alpha": {
      "mcpServers": {
        "project-server": {"command": "uvx", "args": ["demo"]}
      }
    },
    "/repo/beta": {"lastCost": 0.25}
  }
}`)

	result := InspectMCP([]SourceRoot{{Path: path, Format: FormatClaudeJSON, Label: "claude"}})
	if result.SourcesScanned != 1 {
		t.Fatalf("SourcesScanned = %d, want 1", result.SourcesScanned)
	}
	if len(result.Servers) != 4 {
		t.Fatalf("servers = %d, want 4: %v", len(result.Servers), serverNames(result))
	}

	github := findServer(t, result, "github")
	if github.Preview.Status != StatusReady {
		t.Errorf("github status = %q, want ready (%s)", github.Preview.Status, github.Preview.Problem)
	}
	if github.Preview.Command != "npx" {
		t.Errorf("github command = %q, want npx", github.Preview.Command)
	}
	if got := strings.Join(github.Preview.Args, " "); got != "-y @modelcontextprotocol/server-github" {
		t.Errorf("github args = %q", got)
	}
	if github.Preview.Env["GITHUB_PERSONAL_ACCESS_TOKEN"] != MaskedValue {
		t.Errorf("github env token = %q, want %q", github.Preview.Env["GITHUB_PERSONAL_ACCESS_TOKEN"], MaskedValue)
	}
	if github.Preview.Env["LOG_LEVEL"] != "info" {
		t.Errorf("github env LOG_LEVEL = %q, want info", github.Preview.Env["LOG_LEVEL"])
	}
	if got := strings.Join(github.Preview.SecretEnvKeys, ","); got != "GITHUB_PERSONAL_ACCESS_TOKEN" {
		t.Errorf("github SecretEnvKeys = %q", got)
	}
	if github.Secrets.Env["GITHUB_PERSONAL_ACCESS_TOKEN"] != "ghp_abcdefghijklmnopqrst" {
		t.Error("github raw token was not captured in Secrets")
	}
	if github.Preview.Source.Pointer != "mcpServers.github" {
		t.Errorf("github pointer = %q, want mcpServers.github", github.Preview.Source.Pointer)
	}
	if github.Preview.Source.Label != "claude" || github.Preview.Source.Path != path {
		t.Errorf("github source = %+v", github.Preview.Source)
	}

	localHTTP := findServer(t, result, "local-http")
	if localHTTP.Preview.URL != "http://127.0.0.1:8123/mcp" {
		t.Errorf("local-http url = %q", localHTTP.Preview.URL)
	}
	if localHTTP.Preview.Command != "" {
		t.Errorf("local-http command = %q, want empty", localHTTP.Preview.Command)
	}
	if localHTTP.Preview.Headers["Authorization"] != MaskedValue {
		t.Errorf("local-http Authorization = %q, want masked", localHTTP.Preview.Headers["Authorization"])
	}
	if localHTTP.Preview.Headers["X-Trace"] != "on" {
		t.Errorf("local-http X-Trace = %q, want on", localHTTP.Preview.Headers["X-Trace"])
	}
	if got := strings.Join(localHTTP.Preview.SecretHeaderKeys, ","); got != "Authorization" {
		t.Errorf("local-http SecretHeaderKeys = %q", got)
	}
	if localHTTP.Secrets.Headers["Authorization"] != "Bearer abcdef" {
		t.Error("local-http raw header was not captured in Secrets")
	}

	broken := findServer(t, result, "broken")
	if broken.Preview.Status != StatusInvalid {
		t.Errorf("broken status = %q, want invalid", broken.Preview.Status)
	}
	if broken.Preview.Problem == "" {
		t.Error("broken problem is empty, want a validation message")
	}
	if !broken.Secrets.Empty() {
		t.Error("broken candidate captured a secret")
	}

	project := findServer(t, result, "project-server")
	if project.Preview.Status != StatusReady {
		t.Errorf("project-server status = %q, want ready (%s)", project.Preview.Status, project.Preview.Problem)
	}
	if want := "projects[/repo/alpha].mcpServers.project-server"; project.Preview.Source.Pointer != want {
		t.Errorf("project-server pointer = %q, want %q", project.Preview.Source.Pointer, want)
	}

	assertNoSecretInJSON(t, result, "ghp_abcdefghijklmnopqrst", "Bearer abcdef")
}

func TestInspectMCPClaudeProjectJSON(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := writeFixture(t, dir, ".mcp.json", `{
  "mcpServers": {
    "files": {"command": "npx", "args": ["-y", "@mcp/files"]},
    "docs": {"url": "https://docs.test/mcp", "headers": {"X-Api-Key": "k-12345"}}
  }
}`)

	result := InspectMCP([]SourceRoot{{Path: path, Format: FormatClaudeProjectJSON}})
	if len(result.Servers) != 2 {
		t.Fatalf("servers = %d, want 2: %v", len(result.Servers), serverNames(result))
	}
	files := findServer(t, result, "files")
	if files.Preview.Status != StatusReady || files.Preview.Command != "npx" {
		t.Errorf("files = %+v", files.Preview)
	}
	if files.Preview.Source.Format != FormatClaudeProjectJSON {
		t.Errorf("format = %q", files.Preview.Source.Format)
	}
	docs := findServer(t, result, "docs")
	if docs.Preview.Headers["X-Api-Key"] != MaskedValue {
		t.Errorf("docs X-Api-Key = %q, want masked", docs.Preview.Headers["X-Api-Key"])
	}
	assertNoSecretInJSON(t, result, "k-12345")
}

func TestInspectMCPCursorJSON(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := writeFixture(t, dir, ".cursor/mcp.json", `{
  "mcpServers": {
    "search": {
      "command": "bunx",
      "args": ["@mcp/search"],
      "env": {"SEARCH_API_KEY": "cursor-key"}
    }
  }
}`)

	// The format is guessed from the conventional file name.
	result := InspectMCP([]SourceRoot{{Path: path}})
	if len(result.Servers) != 1 {
		t.Fatalf("servers = %d, want 1: %v", len(result.Servers), serverNames(result))
	}
	search := findServer(t, result, "search")
	if search.Preview.Source.Format != FormatCursorJSON {
		t.Errorf("format = %q, want %q", search.Preview.Source.Format, FormatCursorJSON)
	}
	if search.Preview.Env["SEARCH_API_KEY"] != MaskedValue {
		t.Errorf("SEARCH_API_KEY = %q, want masked", search.Preview.Env["SEARCH_API_KEY"])
	}
	assertNoSecretInJSON(t, result, "cursor-key")
}

func TestInspectMCPGeminiHTTPURL(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := writeFixture(t, dir, ".gemini/settings.json", `{
  "theme": "dark",
  "mcpServers": {
    "search": {
      "httpUrl": "https://gemini.test/mcp",
      "headers": {"X-Api-Key": "gemini-key"},
      "timeout": 5000
    },
    "shell": {"command": "/usr/bin/shell-mcp", "args": ["--stdio"]}
  }
}`)

	result := InspectMCP([]SourceRoot{{Path: path, Format: FormatGeminiJSON}})
	search := findServer(t, result, "search")
	if search.Preview.URL != "https://gemini.test/mcp" {
		t.Errorf("search url = %q, want the httpUrl value", search.Preview.URL)
	}
	if search.Preview.Command != "" {
		t.Errorf("search command = %q, want empty", search.Preview.Command)
	}
	if search.Preview.Status != StatusReady {
		t.Errorf("search status = %q, want ready (%s)", search.Preview.Status, search.Preview.Problem)
	}
	if search.Preview.Headers["X-Api-Key"] != MaskedValue {
		t.Errorf("search X-Api-Key = %q, want masked", search.Preview.Headers["X-Api-Key"])
	}
	shell := findServer(t, result, "shell")
	if shell.Preview.Command != "/usr/bin/shell-mcp" {
		t.Errorf("shell command = %q", shell.Preview.Command)
	}
	assertNoSecretInJSON(t, result, "gemini-key")
}

func TestInspectMCPOpenCodeJSON(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := writeFixture(t, dir, "opencode.json", `{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "local-tool": {
      "type": "local",
      "command": ["bun", "x", "@tool/server"],
      "environment": {"TOOL_TOKEN": "opencode-token"},
      "enabled": true
    },
    "remote-tool": {
      "type": "remote",
      "url": "https://remote.test/mcp",
      "headers": {"Authorization": "Bearer remote-token"},
      "enabled": false
    }
  }
}`)

	result := InspectMCP([]SourceRoot{{Path: path, Format: FormatOpenCodeJSON}})
	if len(result.Servers) != 2 {
		t.Fatalf("servers = %d, want 2: %v", len(result.Servers), serverNames(result))
	}
	local := findServer(t, result, "local-tool")
	if local.Preview.Command != "bun" {
		t.Errorf("local command = %q, want bun", local.Preview.Command)
	}
	if got := strings.Join(local.Preview.Args, " "); got != "x @tool/server" {
		t.Errorf("local args = %q, want x @tool/server", got)
	}
	if local.Preview.Env["TOOL_TOKEN"] != MaskedValue {
		t.Errorf("local TOOL_TOKEN = %q, want masked", local.Preview.Env["TOOL_TOKEN"])
	}
	if local.Preview.Status != StatusReady {
		t.Errorf("local status = %q, want ready (%s)", local.Preview.Status, local.Preview.Problem)
	}
	if local.Preview.Source.Pointer != "mcp.local-tool" {
		t.Errorf("local pointer = %q", local.Preview.Source.Pointer)
	}

	remote := findServer(t, result, "remote-tool")
	if remote.Preview.URL != "https://remote.test/mcp" {
		t.Errorf("remote url = %q", remote.Preview.URL)
	}
	if remote.Preview.Status != StatusDisabled {
		t.Errorf("remote status = %q, want disabled", remote.Preview.Status)
	}
	if remote.Preview.Headers["Authorization"] != MaskedValue {
		t.Errorf("remote Authorization = %q, want masked", remote.Preview.Headers["Authorization"])
	}
	assertNoSecretInJSON(t, result, "opencode-token", "Bearer remote-token")
}

func TestInspectMCPOpenCodeCommandArrayKeepsExplicitArgs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := writeFixture(t, dir, "opencode.json", `{
  "mcp": {
    "mixed": {
      "type": "local",
      "command": ["bun", "x"],
      "args": ["--verbose"]
    }
  }
}`)
	result := InspectMCP([]SourceRoot{{Path: path, Format: FormatOpenCodeJSON}})
	mixed := findServer(t, result, "mixed")
	if mixed.Preview.Command != "bun" {
		t.Errorf("command = %q, want bun", mixed.Preview.Command)
	}
	if got := strings.Join(mixed.Preview.Args, " "); got != "x --verbose" {
		t.Errorf("args = %q, want x --verbose", got)
	}
}

func TestInspectMCPInvalidJSONReportsInvalidCandidate(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := writeFixture(t, dir, "broken.json", "{ this is not json")

	result := InspectMCP([]SourceRoot{{Path: path, Format: FormatClaudeJSON}})
	if len(result.Servers) != 1 {
		t.Fatalf("servers = %d, want 1: %v", len(result.Servers), serverNames(result))
	}
	candidate := result.Servers[0]
	if candidate.Preview.Status != StatusInvalid {
		t.Errorf("status = %q, want invalid", candidate.Preview.Status)
	}
	if candidate.Preview.Name != "broken.json" {
		t.Errorf("name = %q, want the file name", candidate.Preview.Name)
	}
	if candidate.Preview.Problem == "" {
		t.Error("problem is empty, want the parse error")
	}
	if result.SourcesScanned != 1 {
		t.Errorf("SourcesScanned = %d, want 1", result.SourcesScanned)
	}
}

func TestInspectMCPRejectsWrongFieldTypes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := writeFixture(t, dir, "typed.json", `{
  "mcpServers": {
    "bad-args": {"command": "npx", "args": "not-a-list"},
    "bad-env": {"command": "npx", "env": ["not", "a", "map"]},
    "bad-command": {"command": 42},
    "ok": {"command": "npx"}
  }
}`)

	result := InspectMCP([]SourceRoot{{Path: path, Format: FormatClaudeJSON}})
	for _, name := range []string{"bad-args", "bad-env", "bad-command"} {
		candidate := findServer(t, result, name)
		if candidate.Preview.Status != StatusInvalid {
			t.Errorf("%s status = %q, want invalid", name, candidate.Preview.Status)
		}
		if candidate.Preview.Problem == "" {
			t.Errorf("%s problem is empty", name)
		}
	}
	if ok := findServer(t, result, "ok"); ok.Preview.Status != StatusReady {
		t.Errorf("ok status = %q, want ready (%s)", ok.Preview.Status, ok.Preview.Problem)
	}
}

func TestInspectMCPSkipsMissingRoots(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	result := InspectMCP([]SourceRoot{
		{Path: filepath.Join(dir, "absent.json"), Format: FormatClaudeJSON},
		{Path: filepath.Join(dir, "also-absent", "mcp.json")},
	})
	if len(result.Servers) != 0 {
		t.Errorf("servers = %v, want none", serverNames(result))
	}
	if result.SourcesScanned != 0 {
		t.Errorf("SourcesScanned = %d, want 0", result.SourcesScanned)
	}
	if len(result.Conflicts) != 0 {
		t.Errorf("conflicts = %v, want none", result.Conflicts)
	}
}

func TestInspectMCPEmptyConfigIsNotAnError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := writeFixture(t, dir, ".claude.json", `{"numStartups": 3, "projects": {}}`)

	result := InspectMCP([]SourceRoot{{Path: path, Format: FormatClaudeJSON}})
	if len(result.Servers) != 0 {
		t.Errorf("servers = %v, want none", serverNames(result))
	}
	if result.SourcesScanned != 1 {
		t.Errorf("SourcesScanned = %d, want 1", result.SourcesScanned)
	}
}

func TestInspectMCPClassifiesDuplicatesAndDivergence(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	claude := writeFixture(t, dir, ".claude.json", `{
  "mcpServers": {
    "shared": {"command": "npx", "args": ["-y", "shared"]},
    "divergent": {"url": "https://a.test/mcp"},
    "unique": {"command": "uvx", "args": ["unique"]}
  }
}`)
	cursor := writeFixture(t, dir, ".cursor/mcp.json", `{
  "mcpServers": {
    "shared": {"command": "npx", "args": ["-y", "shared"]},
    "divergent": {"url": "https://b.test/mcp"}
  }
}`)

	result := InspectMCP([]SourceRoot{
		{Path: claude, Format: FormatClaudeJSON},
		{Path: cursor, Format: FormatCursorJSON},
	})
	if got := conflictKinds(result.Conflicts, "shared"); len(got) != 1 || got[0] != ConflictDuplicate {
		t.Errorf("shared conflicts = %v, want [duplicate]", got)
	}
	if got := conflictKinds(result.Conflicts, "divergent"); len(got) != 1 || got[0] != ConflictDivergent {
		t.Errorf("divergent conflicts = %v, want [divergent]", got)
	}
	if got := conflictKinds(result.Conflicts, "unique"); len(got) != 0 {
		t.Errorf("unique conflicts = %v, want none", got)
	}
	if len(result.Conflicts) != 2 {
		t.Fatalf("conflicts = %d, want 2", len(result.Conflicts))
	}
	for _, conflict := range result.Conflicts {
		if len(conflict.Sources) != 2 {
			t.Errorf("%s conflict has %d sources, want 2", conflict.Subject, len(conflict.Sources))
		}
		if conflict.Detail == "" {
			t.Errorf("%s conflict has no detail", conflict.Subject)
		}
	}
}

func TestInspectMCPDivergentCredentialIsReported(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	claude := writeFixture(t, dir, ".claude.json", `{
  "mcpServers": {"github": {"command": "npx", "env": {"GITHUB_TOKEN": "first-token"}}}
}`)
	cursor := writeFixture(t, dir, ".cursor/mcp.json", `{
  "mcpServers": {"github": {"command": "npx", "env": {"GITHUB_TOKEN": "second-token"}}}
}`)

	result := InspectMCP([]SourceRoot{
		{Path: claude, Format: FormatClaudeJSON},
		{Path: cursor, Format: FormatCursorJSON},
	})
	got := conflictKinds(result.Conflicts, "github")
	if len(got) != 1 || got[0] != ConflictDivergent {
		t.Fatalf("github conflicts = %v, want [divergent]", got)
	}
	if strings.Contains(result.Conflicts[0].Detail, "first-token") || strings.Contains(result.Conflicts[0].Detail, "second-token") {
		t.Error("conflict detail leaked a credential value")
	}
}

func TestInspectMCPGuessesCodexFormatFromFileName(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := writeFixture(t, dir, ".codex/config.toml", `
[mcp_servers.codex]
command = "codex-mcp"
`)

	result := InspectMCP([]SourceRoot{{Path: path}})
	if len(result.Servers) != 1 {
		t.Fatalf("servers = %d, want 1: %v", len(result.Servers), serverNames(result))
	}
	codex := findServer(t, result, "codex")
	if codex.Preview.Source.Format != FormatCodexTOML {
		t.Errorf("format = %q, want %q", codex.Preview.Source.Format, FormatCodexTOML)
	}
}

// assertNoSecretInJSON marshals value and fails when any raw secret appears in
// the serialized form.
func assertNoSecretInJSON(t *testing.T, value any, secrets ...string) {
	t.Helper()
	blob, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	text := string(blob)
	for _, secret := range secrets {
		if strings.Contains(text, secret) {
			t.Errorf("serialized output leaked %q: %s", secret, text)
		}
	}
}
