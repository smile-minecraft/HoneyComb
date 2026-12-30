package accountcap

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// writeAccountFile writes a file of an isolated account and returns its path.
func writeAccountFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

// ageAccountFile puts the mtime of a file in the past, so a write that happens
// after it can be told from a file that was left alone.
func ageAccountFile(t *testing.T, path string) time.Time {
	t.Helper()
	old := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatalf("age %s: %v", path, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info.ModTime()
}

// accountFileMode returns the permission bits of a file, or false where the
// platform has no permission bits of its own.
func accountFileMode(t *testing.T, path string) (os.FileMode, bool) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return 0, false
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info.Mode().Perm(), true
}

// assertNoTemporaryFiles fails when the folder of an account holds a file that
// is not one of the names the test put there.
func assertNoTemporaryFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	for _, entry := range entries {
		if !slices.Contains(names, entry.Name()) {
			t.Fatalf("%s holds %q, which the test did not write", dir, entry.Name())
		}
	}
}

func codexConfigWithDuplicates() string {
	return strings.Join([]string{
		"model = \"gpt-5-codex\"",
		"approval_policy = \"on-request\"",
		"",
		codexManagedMCPBegin,
		codexManagedMCPSection,
		"command = \"/usr/local/bin/honeycombd\"",
		"args = [\"mcp-cap\"]",
		codexManagedMCPEnd,
		"",
		"[mcp_servers.context7]",
		"command = \"npx\"",
		"args = [\"-y\", \"@upstash/context7-mcp\"]",
		"",
		"[mcp_servers.mc_asset]",
		"command = \"mcasset\"",
		"",
		"[mcp_servers.mc_asset.env]",
		"MCASSET_HOME = \"/tmp/packs\"",
		"",
		"[mcp_servers.private-notes]",
		"command = \"notes-mcp\"",
	}, "\r\n") + "\r\n"
}

func codexConfigWithoutDuplicates() string {
	return strings.Join([]string{
		"model = \"gpt-5-codex\"",
		"approval_policy = \"on-request\"",
		"",
		codexManagedMCPBegin,
		codexManagedMCPSection,
		"command = \"/usr/local/bin/honeycombd\"",
		"args = [\"mcp-cap\"]",
		codexManagedMCPEnd,
		"",
		"[mcp_servers.private-notes]",
		"command = \"notes-mcp\"",
	}, "\r\n") + "\r\n"
}

func TestPruneDuplicateAccountMCPsCodexDropsOnlyPooledServers(t *testing.T) {
	dir := t.TempDir()
	auth := writeAccountFile(t, dir, "auth.json", "{\"token\":\"the-sign-in-of-the-account\"}")
	config := writeAccountFile(t, dir, codexConfigFileName, codexConfigWithDuplicates())
	report, err := PruneDuplicateAccountMCPs("codex", dir, []string{"context7", "mc_asset", "honeycomb"})
	if err != nil {
		t.Fatalf("PruneDuplicateAccountMCPs() error = %v, want nil", err)
	}
	wantRemoved := []string{"context7", "mc_asset"}
	if !slices.Equal(report.Removed, wantRemoved) {
		t.Fatalf("Removed = %v, want %v", report.Removed, wantRemoved)
	}
	got := readTestFile(t, config)
	if want := codexConfigWithoutDuplicates(); got != want {
		t.Fatalf("config.toml =\n%q\nwant\n%q", got, want)
	}
	if strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
		t.Fatalf("config.toml lost its CRLF line endings: %q", got)
	}
	if mode, ok := accountFileMode(t, config); ok && mode != 0o600 {
		t.Fatalf("config.toml mode = %o, want 600", mode)
	}
	if got := readTestFile(t, auth); got != "{\"token\":\"the-sign-in-of-the-account\"}" {
		t.Fatalf("auth.json = %q, want the sign-in of the account untouched", got)
	}
	assertNoTemporaryFiles(t, dir, "auth.json", codexConfigFileName)
}

func TestPruneDuplicateAccountMCPsCodexIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	config := writeAccountFile(t, dir, codexConfigFileName, codexConfigWithDuplicates())
	if _, err := PruneDuplicateAccountMCPs("codex", dir, []string{"context7", "mc_asset"}); err != nil {
		t.Fatalf("first PruneDuplicateAccountMCPs() error = %v", err)
	}
	before := readTestFile(t, config)
	aged := ageAccountFile(t, config)
	report, err := PruneDuplicateAccountMCPs("codex", dir, []string{"context7", "mc_asset"})
	if err != nil {
		t.Fatalf("second PruneDuplicateAccountMCPs() error = %v", err)
	}
	if len(report.Removed) != 0 {
		t.Fatalf("Removed = %v, want nothing on a folder that holds no duplicate", report.Removed)
	}
	if got := readTestFile(t, config); got != before {
		t.Fatalf("config.toml changed on the second call:\n%q\nwant\n%q", got, before)
	}
	info, err := os.Stat(config)
	if err != nil {
		t.Fatalf("stat %s: %v", config, err)
	}
	if !info.ModTime().Equal(aged) {
		t.Fatalf("config.toml was rewritten on a call that had nothing to remove: mtime %s, want %s", info.ModTime(), aged)
	}
}

func TestPruneDuplicateAccountMCPsCodexKeepsProtectedAndPrivateServers(t *testing.T) {
	dir := t.TempDir()
	config := writeAccountFile(t, dir, codexConfigFileName, strings.Join([]string{
		codexManagedMCPBegin,
		codexManagedMCPSection,
		"command = \"/usr/local/bin/honeycombd\"",
		"args = [\"mcp-cap\"]",
		codexManagedMCPEnd,
		"",
		"[mcp_servers.honeycomb-cap]",
		"command = \"honeycombd\"",
		"",
		"[mcp_servers.honeycomb-dispatch]",
		"command = \"honeycombd\"",
		"",
		"[mcp_servers.private-notes]",
		"command = \"notes-mcp\"",
	}, "\n")+"\n")
	aged := ageAccountFile(t, config)
	report, err := PruneDuplicateAccountMCPs("codex", dir, []string{
		"honeycomb", "honeycomb-cap", "honeycomb-dispatch", "never-imported",
	})
	if err != nil {
		t.Fatalf("PruneDuplicateAccountMCPs() error = %v, want nil", err)
	}
	if len(report.Removed) != 0 {
		t.Fatalf("Removed = %v, want nothing: the bridge and the private server are not the pool's", report.Removed)
	}
	info, err := os.Stat(config)
	if err != nil {
		t.Fatalf("stat %s: %v", config, err)
	}
	if !info.ModTime().Equal(aged) {
		t.Fatalf("config.toml was written although nothing matched: mtime %s, want %s", info.ModTime(), aged)
	}
}

func TestPruneDuplicateAccountMCPsCodexMatchesTheNameIgnoringCase(t *testing.T) {
	dir := t.TempDir()
	config := writeAccountFile(t, dir, codexConfigFileName, strings.Join([]string{
		"[mcp_servers.context7]",
		"command = \"npx\"",
		"",
		"[mcp_servers.context7-extra]",
		"command = \"npx\"",
	}, "\n")+"\n")
	report, err := PruneDuplicateAccountMCPs("codex", dir, []string{" CONTEXT7 "})
	if err != nil {
		t.Fatalf("PruneDuplicateAccountMCPs() error = %v, want nil", err)
	}
	if want := []string{"context7"}; !slices.Equal(report.Removed, want) {
		t.Fatalf("Removed = %v, want %v", report.Removed, want)
	}
	want := strings.Join([]string{
		"[mcp_servers.context7-extra]",
		"command = \"npx\"",
	}, "\n") + "\n"
	if got := readTestFile(t, config); got != want {
		t.Fatalf("config.toml =\n%q\nwant\n%q", got, want)
	}
}

func TestPruneDuplicateAccountMCPsCodexDropsKeysOfTheMCPServersTable(t *testing.T) {
	dir := t.TempDir()
	config := writeAccountFile(t, dir, codexConfigFileName, strings.Join([]string{
		"model = \"gpt-5-codex\"",
		"",
		"[mcp_servers]",
		"context7 = { command = \"npx\", args = [\"-y\", \"@upstash/context7-mcp\"] }",
		"kept = { command = \"kept-mcp\" }",
		"",
		"[profiles.work]",
		"model = \"gpt-5-codex\"",
	}, "\n")+"\n")
	report, err := PruneDuplicateAccountMCPs("codex", dir, []string{"context7"})
	if err != nil {
		t.Fatalf("PruneDuplicateAccountMCPs() error = %v, want nil", err)
	}
	if want := []string{"context7"}; !slices.Equal(report.Removed, want) {
		t.Fatalf("Removed = %v, want %v", report.Removed, want)
	}
	want := strings.Join([]string{
		"model = \"gpt-5-codex\"",
		"",
		"[mcp_servers]",
		"kept = { command = \"kept-mcp\" }",
		"",
		"[profiles.work]",
		"model = \"gpt-5-codex\"",
	}, "\n") + "\n"
	if got := readTestFile(t, config); got != want {
		t.Fatalf("config.toml =\n%q\nwant\n%q", got, want)
	}
}

func TestPruneDuplicateAccountMCPsCodexDropsDottedKeysAtTheRoot(t *testing.T) {
	dir := t.TempDir()
	config := writeAccountFile(t, dir, codexConfigFileName, strings.Join([]string{
		"model = \"gpt-5-codex\"",
		"mcp_servers.context7.command = \"npx\"",
		"mcp_servers.context7.args = [\"-y\", \"@upstash/context7-mcp\"]",
		"mcp_servers.private-notes.command = \"notes-mcp\"",
	}, "\n")+"\n")
	report, err := PruneDuplicateAccountMCPs("codex", dir, []string{"context7"})
	if err != nil {
		t.Fatalf("PruneDuplicateAccountMCPs() error = %v, want nil", err)
	}
	if want := []string{"context7"}; !slices.Equal(report.Removed, want) {
		t.Fatalf("Removed = %v, want %v", report.Removed, want)
	}
	want := strings.Join([]string{
		"model = \"gpt-5-codex\"",
		"mcp_servers.private-notes.command = \"notes-mcp\"",
	}, "\n") + "\n"
	if got := readTestFile(t, config); got != want {
		t.Fatalf("config.toml =\n%q\nwant\n%q", got, want)
	}
}

func claudeSettingsWithDuplicates() string {
	return strings.Join([]string{
		"{",
		"  \"model\": \"claude-sonnet-4-5\",",
		"  \"permissions\": {",
		"    \"allow\": [\"Bash(ls)\"]",
		"  },",
		"  \"mcpServers\": {",
		"    \"honeycomb\": {",
		"      \"command\": \"honeycombd\",",
		"      \"args\": [\"mcp-cap\"]",
		"    },",
		"    \"context7\": {",
		"      \"command\": \"npx\",",
		"      \"args\": [\"-y\", \"@upstash/context7-mcp\"]",
		"    },",
		"    \"private\": {",
		"      \"command\": \"private-mcp\"",
		"    }",
		"  },",
		"  \"theme\": \"dark\"",
		"}",
	}, "\r\n") + "\r\n"
}

func claudeSettingsWithoutDuplicates() string {
	return strings.Join([]string{
		"{",
		"  \"model\": \"claude-sonnet-4-5\",",
		"  \"permissions\": {",
		"    \"allow\": [\"Bash(ls)\"]",
		"  },",
		"  \"mcpServers\": {",
		"    \"honeycomb\": {",
		"      \"command\": \"honeycombd\",",
		"      \"args\": [\"mcp-cap\"]",
		"    },",
		"    \"private\": {",
		"      \"command\": \"private-mcp\"",
		"    }",
		"  },",
		"  \"theme\": \"dark\"",
		"}",
	}, "\r\n") + "\r\n"
}

func TestPruneDuplicateAccountMCPsClaudeDropsPooledServersOfBothFiles(t *testing.T) {
	dir := t.TempDir()
	credentials := writeAccountFile(t, dir, ".credentials.json", "{\"oauthAccount\":{\"emailAddress\":\"a@b.c\"}}")
	settings := writeAccountFile(t, dir, claudeSettingsFileName, claudeSettingsWithDuplicates())
	mcp := writeAccountFile(t, dir, claudeMCPFileName, strings.Join([]string{
		"{",
		"  \"mcpServers\": {",
		"    \"mc_asset\": {",
		"      \"command\": \"mcasset\"",
		"    },",
		"    \"private-notes\": {",
		"      \"command\": \"notes-mcp\"",
		"    }",
		"  }",
		"}",
	}, "\r\n")+"\r\n")
	report, err := PruneDuplicateAccountMCPs("claude", dir, []string{"context7", "mc_asset", "honeycomb"})
	if err != nil {
		t.Fatalf("PruneDuplicateAccountMCPs() error = %v, want nil", err)
	}
	if want := []string{"context7", "mc_asset"}; !slices.Equal(report.Removed, want) {
		t.Fatalf("Removed = %v, want %v", report.Removed, want)
	}
	if got, want := readTestFile(t, settings), claudeSettingsWithoutDuplicates(); got != want {
		t.Fatalf("settings.json =\n%q\nwant\n%q", got, want)
	}
	wantMCP := strings.Join([]string{
		"{",
		"  \"mcpServers\": {",
		"    \"private-notes\": {",
		"      \"command\": \"notes-mcp\"",
		"    }",
		"  }",
		"}",
	}, "\r\n") + "\r\n"
	if got := readTestFile(t, mcp); got != wantMCP {
		t.Fatalf(".mcp.json =\n%q\nwant\n%q", got, wantMCP)
	}
	for _, path := range []string{settings, mcp} {
		got := readTestFile(t, path)
		if strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
			t.Fatalf("%s lost its CRLF line endings: %q", path, got)
		}
		if mode, ok := accountFileMode(t, path); ok && mode != 0o600 {
			t.Fatalf("%s mode = %o, want 600", path, mode)
		}
		var probe map[string]json.RawMessage
		if err := json.Unmarshal([]byte(got), &probe); err != nil {
			t.Fatalf("%s is no longer JSON: %v", path, err)
		}
	}
	if got := readTestFile(t, credentials); got != "{\"oauthAccount\":{\"emailAddress\":\"a@b.c\"}}" {
		t.Fatalf(".credentials.json = %q, want the sign-in of the account untouched", got)
	}
	assertNoTemporaryFiles(t, dir, ".credentials.json", claudeSettingsFileName, claudeMCPFileName)
}

func TestPruneDuplicateAccountMCPsClaudeDropsAServerThatEndsTheObject(t *testing.T) {
	dir := t.TempDir()
	settings := writeAccountFile(t, dir, claudeSettingsFileName, strings.Join([]string{
		"{",
		"  \"model\": \"claude-sonnet-4-5\",",
		"  \"mcpServers\": {",
		"    \"private\": {\"command\": \"private-mcp\"},",
		"    \"context7\": {\"command\": \"npx\"}",
		"  }",
		"}",
	}, "\r\n")+"\r\n")
	report, err := PruneDuplicateAccountMCPs("claude", dir, []string{"context7"})
	if err != nil {
		t.Fatalf("PruneDuplicateAccountMCPs() error = %v, want nil", err)
	}
	if want := []string{"context7"}; !slices.Equal(report.Removed, want) {
		t.Fatalf("Removed = %v, want %v", report.Removed, want)
	}
	want := strings.Join([]string{
		"{",
		"  \"model\": \"claude-sonnet-4-5\",",
		"  \"mcpServers\": {",
		"    \"private\": {\"command\": \"private-mcp\"}",
		"  }",
		"}",
	}, "\r\n") + "\r\n"
	if got := readTestFile(t, settings); got != want {
		t.Fatalf("settings.json =\n%q\nwant\n%q", got, want)
	}
}

// A kept server that is followed by more than one duplicate all the way to the
// end of the object: the comma of the kept server has to go, even though the
// duplicate right after it is dropped as well.
func TestPruneDuplicateAccountMCPsClaudeDropsTrailingDuplicatesAfterAKeptServer(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		pooled  []string
		removed []string
		want    string
	}{
		{
			name: "a protected server keeps its place",
			text: strings.Join([]string{
				"{",
				"  \"model\": \"claude-sonnet-4-5\",",
				"  \"mcpServers\": {",
				"    \"honeycomb\": {\"command\": \"honeycombd\"},",
				"    \"context7\": {\"command\": \"npx\"},",
				"    \"mc_asset\": {\"command\": \"mcasset\"}",
				"  },",
				"  \"theme\": \"dark\"",
				"}",
			}, "\r\n") + "\r\n",
			pooled:  []string{"context7", "mc_asset"},
			removed: []string{"context7", "mc_asset"},
			want: strings.Join([]string{
				"{",
				"  \"model\": \"claude-sonnet-4-5\",",
				"  \"mcpServers\": {",
				"    \"honeycomb\": {\"command\": \"honeycombd\"}",
				"  },",
				"  \"theme\": \"dark\"",
				"}",
			}, "\r\n") + "\r\n",
		},
		{
			name: "a private server keeps its place",
			text: strings.Join([]string{
				"{",
				"  \"mcpServers\": {",
				"    \"private\": {\"command\": \"private-mcp\"},",
				"    \"context7\": {\"command\": \"npx\"},",
				"    \"mc_asset\": {\"command\": \"mcasset\"},",
				"    \"linear\": {\"command\": \"linear-mcp\"}",
				"  }",
				"}",
			}, "\r\n") + "\r\n",
			pooled:  []string{"context7", "mc_asset", "linear"},
			removed: []string{"context7", "mc_asset", "linear"},
			want: strings.Join([]string{
				"{",
				"  \"mcpServers\": {",
				"    \"private\": {\"command\": \"private-mcp\"}",
				"  }",
				"}",
			}, "\r\n") + "\r\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			settings := writeAccountFile(t, dir, claudeSettingsFileName, tc.text)
			report, err := PruneDuplicateAccountMCPs("claude", dir, tc.pooled)
			if err != nil {
				t.Fatalf("PruneDuplicateAccountMCPs() error = %v, want nil", err)
			}
			if !slices.Equal(report.Removed, tc.removed) {
				t.Fatalf("Removed = %v, want %v", report.Removed, tc.removed)
			}
			got := readTestFile(t, settings)
			if got != tc.want {
				t.Fatalf("settings.json =\n%q\nwant\n%q", got, tc.want)
			}
			if strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
				t.Fatalf("settings.json lost its CRLF line endings: %q", got)
			}
			var probe map[string]json.RawMessage
			if err := json.Unmarshal([]byte(got), &probe); err != nil {
				t.Fatalf("settings.json is no longer JSON: %v", err)
			}
			assertNoTemporaryFiles(t, dir, claudeSettingsFileName)
		})
	}
}

// Every server of the object is a duplicate and more than one is named: what
// is left is an empty mcpServers object that still reads as JSON.
func TestPruneDuplicateAccountMCPsClaudeDropsEveryServerOfAnObject(t *testing.T) {
	t.Run("one line", func(t *testing.T) {
		dir := t.TempDir()
		mcp := writeAccountFile(t, dir, claudeMCPFileName,
			"{\"mcpServers\":{\"context7\":{\"command\":\"npx\"},\"mc_asset\":{\"command\":\"mcasset\"}}}\n")
		report, err := PruneDuplicateAccountMCPs("claude", dir, []string{"context7", "mc_asset"})
		if err != nil {
			t.Fatalf("PruneDuplicateAccountMCPs() error = %v, want nil", err)
		}
		if want := []string{"context7", "mc_asset"}; !slices.Equal(report.Removed, want) {
			t.Fatalf("Removed = %v, want %v", report.Removed, want)
		}
		if got, want := readTestFile(t, mcp), "{\"mcpServers\":{}}\n"; got != want {
			t.Fatalf(".mcp.json = %q, want %q", got, want)
		}
	})

	t.Run("spread over lines", func(t *testing.T) {
		dir := t.TempDir()
		settings := writeAccountFile(t, dir, claudeSettingsFileName, strings.Join([]string{
			"{",
			"  \"mcpServers\": {",
			"    \"context7\": {\"command\": \"npx\"},",
			"    \"mc_asset\": {\"command\": \"mcasset\"},",
			"    \"linear\": {\"command\": \"linear-mcp\"}",
			"  }",
			"}",
		}, "\r\n")+"\r\n")
		report, err := PruneDuplicateAccountMCPs("claude", dir, []string{"context7", "mc_asset", "linear"})
		if err != nil {
			t.Fatalf("PruneDuplicateAccountMCPs() error = %v, want nil", err)
		}
		if want := []string{"context7", "mc_asset", "linear"}; !slices.Equal(report.Removed, want) {
			t.Fatalf("Removed = %v, want %v", report.Removed, want)
		}
		got := readTestFile(t, settings)
		if strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
			t.Fatalf("settings.json lost its CRLF line endings: %q", got)
		}
		var probe map[string]map[string]json.RawMessage
		if err := json.Unmarshal([]byte(got), &probe); err != nil {
			t.Fatalf("settings.json is no longer JSON: %v", err)
		}
		if len(probe["mcpServers"]) != 0 {
			t.Fatalf("settings.json still names %v, want no server at all", probe["mcpServers"])
		}
		assertNoTemporaryFiles(t, dir, claudeSettingsFileName)
	})
}

func TestPruneDuplicateAccountMCPsClaudeDropsEveryServerOfAnEmptyPool(t *testing.T) {
	dir := t.TempDir()
	mcp := writeAccountFile(t, dir, claudeMCPFileName, "{\"mcpServers\":{\"context7\":{\"command\":\"npx\"}}}\n")
	report, err := PruneDuplicateAccountMCPs("claude", dir, []string{"context7"})
	if err != nil {
		t.Fatalf("PruneDuplicateAccountMCPs() error = %v, want nil", err)
	}
	if want := []string{"context7"}; !slices.Equal(report.Removed, want) {
		t.Fatalf("Removed = %v, want %v", report.Removed, want)
	}
	var probe map[string]map[string]json.RawMessage
	if err := json.Unmarshal([]byte(readTestFile(t, mcp)), &probe); err != nil {
		t.Fatalf(".mcp.json is no longer JSON: %v", err)
	}
	if len(probe["mcpServers"]) != 0 {
		t.Fatalf(".mcp.json still names %v, want no server at all", probe["mcpServers"])
	}
}

func TestPruneDuplicateAccountMCPsClaudeIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	settings := writeAccountFile(t, dir, claudeSettingsFileName, claudeSettingsWithDuplicates())
	if _, err := PruneDuplicateAccountMCPs("claude", dir, []string{"context7"}); err != nil {
		t.Fatalf("first PruneDuplicateAccountMCPs() error = %v", err)
	}
	before := readTestFile(t, settings)
	aged := ageAccountFile(t, settings)
	report, err := PruneDuplicateAccountMCPs("claude", dir, []string{"context7"})
	if err != nil {
		t.Fatalf("second PruneDuplicateAccountMCPs() error = %v", err)
	}
	if len(report.Removed) != 0 {
		t.Fatalf("Removed = %v, want nothing on a folder that holds no duplicate", report.Removed)
	}
	if got := readTestFile(t, settings); got != before {
		t.Fatalf("settings.json changed on the second call:\n%q\nwant\n%q", got, before)
	}
	info, err := os.Stat(settings)
	if err != nil {
		t.Fatalf("stat %s: %v", settings, err)
	}
	if !info.ModTime().Equal(aged) {
		t.Fatalf("settings.json was rewritten on a call that had nothing to remove: mtime %s, want %s", info.ModTime(), aged)
	}
}

func TestPruneDuplicateAccountMCPsRefusesASymlink(t *testing.T) {
	cases := []struct {
		name   string
		agent  string
		file   string
		others []string
	}{
		{name: "codex config.toml", agent: "codex", file: codexConfigFileName},
		{name: "claude settings.json", agent: "claude", file: claudeSettingsFileName},
		{name: "claude .mcp.json", agent: "claude", file: claudeMCPFileName},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			outside := filepath.Join(t.TempDir(), "host-config")
			const hostContent = "[mcp_servers.context7]\ncommand = \"npx\"\n"
			if err := os.WriteFile(outside, []byte(hostContent), 0o600); err != nil {
				t.Fatalf("write the file outside the account: %v", err)
			}
			symlinkForTest(t, outside, filepath.Join(dir, tc.file))
			report, err := PruneDuplicateAccountMCPs(tc.agent, dir, []string{"context7"})
			if !errors.Is(err, ErrAccountMCPSymlink) {
				t.Fatalf("PruneDuplicateAccountMCPs() error = %v, want %v", err, ErrAccountMCPSymlink)
			}
			if len(report.Removed) != 0 {
				t.Fatalf("Removed = %v, want nothing: the file was refused before it was read", report.Removed)
			}
			if got := readTestFile(t, outside); got != hostContent {
				t.Fatalf("the file of the host = %q, want it untouched", got)
			}
			info, err := os.Lstat(filepath.Join(dir, tc.file))
			if err != nil {
				t.Fatalf("lstat the link: %v", err)
			}
			if info.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("%s is no longer a symbolic link, want the link untouched", tc.file)
			}
		})
	}
}

func TestPruneDuplicateAccountMCPsRefusesAMalformedJSONFile(t *testing.T) {
	dir := t.TempDir()
	const broken = "{\"mcpServers\": {\"context7\": {\"command\": \"npx\"}\n"
	settings := writeAccountFile(t, dir, claudeSettingsFileName, broken)
	aged := ageAccountFile(t, settings)
	report, err := PruneDuplicateAccountMCPs("claude", dir, []string{"context7"})
	if !errors.Is(err, ErrAccountMCPMalformed) {
		t.Fatalf("PruneDuplicateAccountMCPs() error = %v, want %v", err, ErrAccountMCPMalformed)
	}
	if len(report.Removed) != 0 {
		t.Fatalf("Removed = %v, want nothing from a file that was refused", report.Removed)
	}
	if got := readTestFile(t, settings); got != broken {
		t.Fatalf("settings.json = %q, want the file untouched", got)
	}
	info, err := os.Stat(settings)
	if err != nil {
		t.Fatalf("stat %s: %v", settings, err)
	}
	if !info.ModTime().Equal(aged) {
		t.Fatalf("settings.json was written although it was refused: mtime %s, want %s", info.ModTime(), aged)
	}
}

func TestPruneDuplicateAccountMCPsWritesNothingWhenThereIsNothingToDo(t *testing.T) {
	t.Run("an empty folder", func(t *testing.T) {
		dir := t.TempDir()
		for _, agent := range []string{"codex", "claude"} {
			report, err := PruneDuplicateAccountMCPs(agent, dir, []string{"context7"})
			if err != nil {
				t.Fatalf("PruneDuplicateAccountMCPs(%q) error = %v, want nil", agent, err)
			}
			if len(report.Removed) != 0 {
				t.Fatalf("Removed = %v, want nothing from a folder without a configuration", report.Removed)
			}
		}
		assertNoTemporaryFiles(t, dir)
	})

	t.Run("an agent that names its servers nowhere", func(t *testing.T) {
		dir := t.TempDir()
		config := writeAccountFile(t, dir, codexConfigFileName, codexConfigWithDuplicates())
		aged := ageAccountFile(t, config)
		report, err := PruneDuplicateAccountMCPs("pi", dir, []string{"context7"})
		if err != nil {
			t.Fatalf("PruneDuplicateAccountMCPs() error = %v, want nil", err)
		}
		if len(report.Removed) != 0 {
			t.Fatalf("Removed = %v, want nothing for an agent without a managed mcp config", report.Removed)
		}
		info, err := os.Stat(config)
		if err != nil {
			t.Fatalf("stat %s: %v", config, err)
		}
		if !info.ModTime().Equal(aged) {
			t.Fatalf("config.toml was written for an agent that names its servers nowhere")
		}
	})

	t.Run("a pool without a server", func(t *testing.T) {
		dir := t.TempDir()
		config := writeAccountFile(t, dir, codexConfigFileName, codexConfigWithDuplicates())
		aged := ageAccountFile(t, config)
		report, err := PruneDuplicateAccountMCPs("codex", dir, nil)
		if err != nil {
			t.Fatalf("PruneDuplicateAccountMCPs() error = %v, want nil", err)
		}
		if len(report.Removed) != 0 {
			t.Fatalf("Removed = %v, want nothing from a pool without a server", report.Removed)
		}
		info, err := os.Stat(config)
		if err != nil {
			t.Fatalf("stat %s: %v", config, err)
		}
		if !info.ModTime().Equal(aged) {
			t.Fatalf("config.toml was written although the pool holds no server")
		}
	})
}

func TestPruneDuplicateAccountMCPsRefusesAnEmptyAccountFolder(t *testing.T) {
	if _, err := PruneDuplicateAccountMCPs("codex", "  ", []string{"context7"}); err == nil {
		t.Fatal("PruneDuplicateAccountMCPs() error = nil, want a refusal for an empty account folder")
	}
}
