package capimport

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultMCPRoots(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	project := t.TempDir()
	roots := DefaultMCPRoots(home, project)
	if len(roots) != 8 {
		t.Fatalf("roots = %d, want 8", len(roots))
	}
	want := map[string]SourceFormat{
		filepath.Join(home, ".claude.json"):                         FormatClaudeJSON,
		filepath.Join(home, ".cursor", "mcp.json"):                  FormatCursorJSON,
		filepath.Join(home, ".codex", "config.toml"):                FormatCodexTOML,
		filepath.Join(home, ".config", "opencode", "opencode.json"): FormatOpenCodeJSON,
		filepath.Join(home, ".gemini", "settings.json"):             FormatGeminiJSON,
		filepath.Join(home, ".honeycomb", "capabilities.toml"):      FormatCapabilitiesTOML,
		filepath.Join(project, ".mcp.json"):                         FormatClaudeProjectJSON,
		filepath.Join(project, "opencode.json"):                     FormatOpenCodeJSON,
	}
	for _, root := range roots {
		format, ok := want[root.Path]
		if !ok {
			t.Errorf("unexpected root %q", root.Path)
			continue
		}
		if root.Format != format {
			t.Errorf("%s format = %q, want %q", root.Path, root.Format, format)
		}
	}
	if roots := DefaultMCPRoots("", ""); len(roots) != 0 {
		t.Errorf("roots = %v, want none for empty directories", roots)
	}
}

func TestInspectSplitsRootsByFormat(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	claudePath := writeFixture(t, dir, ".claude.json", `{
  "mcpServers": {"github": {"command": "npx", "env": {"GITHUB_TOKEN": "ghp_abcdefghijklmnop"}}}
}`)
	skillsRoot := filepath.Join(dir, "skills")
	writeFixture(t, skillsRoot, "alpha/SKILL.md", "---\nname: alpha\ndescription: alpha skill\n---\n")

	// The skill root is given without a format: a directory is detected.
	report := Inspect([]SourceRoot{
		{Path: claudePath, Format: FormatClaudeJSON},
		{Path: skillsRoot},
	})
	if len(report.MCP.Servers) != 1 {
		t.Fatalf("mcp servers = %d, want 1: %v", len(report.MCP.Servers), serverNames(report.MCP))
	}
	if len(report.Skills.Skills) != 1 {
		t.Fatalf("skills = %d, want 1", len(report.Skills.Skills))
	}
	if report.Skills.Skills[0].Name != "alpha" {
		t.Errorf("skill name = %q, want alpha", report.Skills.Skills[0].Name)
	}
	assertNoSecretInJSON(t, report, "ghp_abcdefghijklmnop")
}

func TestReportJSONNeverCarriesSecrets(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	claudePath := writeFixture(t, dir, ".claude.json", `{
  "mcpServers": {
    "github": {
      "command": "npx",
      "env": {"GITHUB_TOKEN": "ghp_abcdefghijklmnopqrst"},
      "headers": {"Authorization": "Bearer claude-header-secret"}
    }
  }
}`)
	codexPath := writeFixture(t, dir, "config.toml", `
[mcp_servers.docs]
url = "https://docs.test/mcp"
http_headers = { Authorization = "Bearer codex-header-secret" }
`)
	capsPath := writeFixture(t, dir, "capabilities.toml", `
[mcp.context7]
url = "http://127.0.0.1:8123/mcp"

[mcp.context7.headers]
Authorization = "Bearer capabilities-header-secret"
`)

	report := Inspect([]SourceRoot{
		{Path: claudePath, Format: FormatClaudeJSON},
		{Path: codexPath, Format: FormatCodexTOML},
		{Path: capsPath, Format: FormatCapabilitiesTOML},
	})
	if len(report.MCP.Servers) != 3 {
		t.Fatalf("mcp servers = %d, want 3: %v", len(report.MCP.Servers), serverNames(report.MCP))
	}

	blob, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	text := string(blob)
	for _, secret := range []string{
		"ghp_abcdefghijklmnopqrst",
		"claude-header-secret",
		"codex-header-secret",
		"capabilities-header-secret",
		"secrets",
	} {
		if strings.Contains(text, secret) {
			t.Errorf("report JSON leaked %q: %s", secret, text)
		}
	}
	if !strings.Contains(text, MaskedValue) {
		t.Errorf("report JSON has no masked value: %s", text)
	}

	// The raw values are still available to the apply stage in memory.
	captured := map[string]string{}
	for _, candidate := range report.MCP.Servers {
		for key, value := range candidate.Secrets.Env {
			captured[candidate.Preview.Name+"/env/"+key] = value
		}
		for key, value := range candidate.Secrets.Headers {
			captured[candidate.Preview.Name+"/headers/"+key] = value
		}
	}
	if captured["github/env/GITHUB_TOKEN"] != "ghp_abcdefghijklmnopqrst" {
		t.Errorf("captured env secrets = %v", captured)
	}
	if captured["github/headers/Authorization"] != "Bearer claude-header-secret" {
		t.Errorf("captured github header = %q", captured["github/headers/Authorization"])
	}
	if captured["docs/headers/Authorization"] != "Bearer codex-header-secret" {
		t.Errorf("captured codex header = %q", captured["docs/headers/Authorization"])
	}
	if captured["context7/headers/Authorization"] != "Bearer capabilities-header-secret" {
		t.Errorf("captured capabilities header = %q", captured["context7/headers/Authorization"])
	}
}
