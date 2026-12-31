package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// testSecretValue is the credential the capability tests feed through the CLI.
// No test may ever find it in what a command prints.
const testSecretValue = "do-not-print-this-value"

// seedCapabilityDaemon scripts the answers every capability command reads.
func seedCapabilityDaemon(t *testing.T, fake *fakeDaemon) {
	t.Helper()
	fake.seed(t, client.MethodMCPList, []client.ManagedMCPServerView{{
		ID:               "github",
		DisplayName:      "GitHub",
		Enabled:          true,
		Command:          "npx",
		Args:             []string{"-y", "@modelcontextprotocol/server-github"},
		Env:              map[string]string{"LOG_LEVEL": "info"},
		SecretEnvKeys:    []string{"GITHUB_TOKEN"},
		SecretHeaderKeys: []string{"Authorization"},
		ReadOnly:         true,
		Exposure:         "deferred",
		Health:           client.MCPHealthHealthy,
		ToolCount:        3,
	}})
	fake.seed(t, client.MethodMCPUpsert, client.ManagedMCPServerView{
		ID:            "github",
		Enabled:       true,
		Command:       "npx",
		SecretEnvKeys: []string{"GITHUB_TOKEN"},
		Health:        client.MCPHealthUnknown,
	})
	fake.seed(t, client.MethodMCPRemove, map[string]any{"ok": true})
	fake.seed(t, client.MethodMCPTest, client.MCPTestResult{
		ID:        "github",
		Healthy:   true,
		LatencyMs: 12,
		ToolCount: 2,
		Tools:     []string{"search", "fetch"},
	})
	fake.seed(t, client.MethodSkillList, []client.SkillSummary{{
		Name:        "demo",
		Description: "Show how a skill is written",
		Layer:       "canonical",
		BodyTokens:  42,
		Triggers:    []string{"when the demo runs"},
		Roles:       []string{"builder"},
	}})
	fake.seed(t, client.MethodSkillUpsert, client.SkillDetail{
		SkillSummary: client.SkillSummary{Name: "demo", Layer: "canonical", BodyTokens: 42},
		Content:      "# Demo",
	})
	fake.seed(t, client.MethodSkillRemove, map[string]any{"ok": true})
	fake.seed(t, client.MethodSkillSync, []client.SkillSyncAccountStatus{{
		AccountID:   "acct-1",
		Agent:       "claude",
		AccountName: "Work",
		Status:      client.SkillSyncStatusSynced,
		Mechanism:   client.SkillSyncMechanismSymlink,
		Items: []client.SkillSyncItemStatus{{
			Skill:     "demo",
			Status:    client.SkillSyncStatusSynced,
			Mechanism: client.SkillSyncMechanismSymlink,
			Target:    "/tmp/accounts/acct-1/skills/demo",
		}},
	}})
	fake.seed(t, client.MethodCapabilityBindingsGet, client.CapabilityBindings{
		Global:   client.ScopeOverride{EnableMCP: []string{"github"}},
		Projects: map[string]client.ScopeOverride{"proj-1": {DisableMCP: []string{"files"}}},
	})
	fake.seed(t, client.MethodCapabilityBindingsSet, client.CapabilityBindings{
		Global: client.ScopeOverride{EnableMCP: []string{"github", "notes"}, ToolExposureOverride: "eager"},
	})
	fake.seed(t, client.MethodCapabilityImportPreview, client.CapabilityImportPreviewResult{
		MCP: client.CapabilityImportMCPResult{
			SourcesScanned: 1,
			Servers: []client.CapabilityImportMCPServerCandidate{{Preview: client.CapabilityImportMCPServer{
				Name:              "github",
				Command:           "npx",
				Args:              []string{"-y", "server-github"},
				Env:               map[string]string{"GITHUB_TOKEN": "***"},
				SecretEnvKeys:     []string{"GITHUB_TOKEN"},
				Status:            client.CapabilityImportStatusReady,
				Source:            client.CapabilityImportSourceRef{Format: "claude-json", Path: "/tmp/claude.json"},
				BearerTokenEnvVar: "GITHUB_TOKEN",
			}}},
			Conflicts: []client.CapabilityImportConflict{{
				Kind:    "duplicate",
				Subject: "files",
				Detail:  "two declarations disagree",
			}},
		},
		Skills: client.CapabilityImportSkillResult{
			RootsScanned: 1,
			Skills: []client.CapabilityImportSkillCandidate{{
				Name:   "demo",
				Status: client.CapabilityImportStatusReady,
				Path:   "/tmp/skills/demo/SKILL.md",
				Source: client.CapabilityImportSourceRef{Format: "skill-dir", Path: "/tmp/skills"},
			}},
		},
	})
	fake.seed(t, client.MethodCapabilityImportApply, client.CapabilityImportApplyResult{
		Imported: []client.CapabilityImportSelection{{Kind: client.CapabilityImportKindMCP, Name: "github"}},
		Renamed:  map[string]string{"files": "files-2"},
		Snapshot: &client.CapabilitySnapshot{
			Servers: []client.ManagedMCPServerView{{ID: "github"}},
			Skills:  []client.SkillSummary{{Name: "demo"}},
		},
	})
}

// TestMCPCommands pins the output and the exit code of every hc mcp command.
func TestMCPCommands(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout []string
		wantStderr []string
		wantCalls  []string
		noCalls    []string
		seed       func(t *testing.T, fake *fakeDaemon)
	}{
		{
			name:       "mcp list prints the servers with the keys of their secrets",
			args:       []string{"mcp", "list"},
			wantCode:   exitOK,
			wantStdout: []string{"ID", "github", "GitHub", "yes", "stdio", "deferred", "healthy", "GITHUB_TOKEN", "Authorization"},
			wantCalls:  []string{client.MethodMCPList},
		},
		{
			name:       "mcp list reports an empty registry",
			args:       []string{"mcp", "list"},
			wantCode:   exitOK,
			wantStdout: []string{"no managed mcp servers"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodMCPList, []client.ManagedMCPServerView{})
			},
		},
		{
			name:     "mcp list --json prints one document",
			args:     []string{"mcp", "list", "--json"},
			wantCode: exitOK,
		},
		{
			name:       "mcp list reports a daemon that refuses",
			args:       []string{"mcp", "list"},
			wantCode:   exitError,
			wantStderr: []string{"list the managed mcp servers"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodMCPList, errors.New("the capability store is not open"))
			},
		},
		{
			name:       "mcp add stores a stdio server",
			args:       []string{"mcp", "add", "github", "--command", "npx", "--arg", "-y", "--arg", "server-github"},
			wantCode:   exitOK,
			wantStdout: []string{"saved mcp server github", "stdio", "GITHUB_TOKEN"},
			wantCalls:  []string{client.MethodMCPUpsert},
		},
		{
			name:       "mcp add needs a command or a url",
			args:       []string{"mcp", "add", "github"},
			wantCode:   exitUsage,
			wantStderr: []string{"--command or --url"},
			noCalls:    []string{client.MethodMCPUpsert},
		},
		{
			name:       "mcp add needs an id",
			args:       []string{"mcp", "add"},
			wantCode:   exitUsage,
			wantStderr: []string{"exactly one server id"},
		},
		{
			name:       "mcp add refuses an unknown exposure",
			args:       []string{"mcp", "add", "github", "--command", "npx", "--exposure", "sometimes"},
			wantCode:   exitUsage,
			wantStderr: []string{"exposure"},
			noCalls:    []string{client.MethodMCPUpsert},
		},
		{
			name:       "mcp add refuses a malformed key value pair",
			args:       []string{"mcp", "add", "github", "--command", "npx", "--secret-env", "GITHUB_TOKEN"},
			wantCode:   exitUsage,
			wantStderr: []string{"KEY=VALUE"},
			noCalls:    []string{client.MethodMCPUpsert},
		},
		{
			name:       "mcp add reports a refused write",
			args:       []string{"mcp", "add", "github", "--command", "npx"},
			wantCode:   exitError,
			wantStderr: []string{"store mcp server github"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodMCPUpsert, &client.RPCError{Code: -32602, Message: "mcp server \"github\" needs a command or a url"})
			},
		},
		{
			name:       "mcp remove reports the removed server",
			args:       []string{"mcp", "remove", "github"},
			wantCode:   exitOK,
			wantStdout: []string{"removed mcp server github"},
			wantCalls:  []string{client.MethodMCPRemove},
		},
		{
			name:       "mcp remove takes --json after the id",
			args:       []string{"mcp", "remove", "github", "--json"},
			wantCode:   exitOK,
			wantStdout: []string{"\"removed\": true"},
			wantCalls:  []string{client.MethodMCPRemove},
		},
		{
			name:       "mcp test takes --json after the id",
			args:       []string{"mcp", "test", "github", "--json"},
			wantCode:   exitOK,
			wantStdout: []string{"\"healthy\": true"},
			wantCalls:  []string{client.MethodMCPTest},
		},
		{
			name:       "mcp remove needs an id",
			args:       []string{"mcp", "remove"},
			wantCode:   exitUsage,
			wantStderr: []string{"exactly one server id"},
		},
		{
			name:       "mcp test reports the health of a server",
			args:       []string{"mcp", "test", "github"},
			wantCode:   exitOK,
			wantStdout: []string{"server   github", "healthy  true", "latency  12ms", "tools    2", "tool     search"},
			wantCalls:  []string{client.MethodMCPTest},
		},
		{
			name:       "mcp test reports an unreachable server",
			args:       []string{"mcp", "test", "github"},
			wantCode:   exitError,
			wantStdout: []string{"healthy  false", "error    connection refused"},
			wantStderr: []string{"not healthy"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodMCPTest, client.MCPTestResult{ID: "github", Error: "connection refused"})
			},
		},
		{
			name:       "mcp test needs an id",
			args:       []string{"mcp", "test"},
			wantCode:   exitUsage,
			wantStderr: []string{"exactly one server id"},
		},
		{
			name:       "mcp refuses an unknown subcommand",
			args:       []string{"mcp", "toggle"},
			wantCode:   exitUsage,
			wantStderr: []string{"unknown mcp subcommand"},
		},
		{
			name:       "mcp needs a subcommand",
			args:       []string{"mcp"},
			wantCode:   exitUsage,
			wantStderr: []string{"mcp needs a subcommand"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeDaemon(t)
			seedCapabilityDaemon(t, fake)
			if tc.seed != nil {
				tc.seed(t, fake)
			}
			c, stdout, stderr := newTestCLI(fake)
			if code := c.run(tc.args); code != tc.wantCode {
				t.Fatalf("run(%v) = %d, want %d\nstdout: %s\nstderr: %s", tc.args, code, tc.wantCode, stdout.String(), stderr.String())
			}
			for _, want := range tc.wantStdout {
				if !strings.Contains(stdout.String(), want) {
					t.Fatalf("stdout = %q, want it to hold %q", stdout.String(), want)
				}
			}
			for _, want := range tc.wantStderr {
				if !strings.Contains(stderr.String(), want) {
					t.Fatalf("stderr = %q, want it to hold %q", stderr.String(), want)
				}
			}
			for _, want := range tc.wantCalls {
				if !containsCall(fake.calls, want) {
					t.Fatalf("calls = %v, want %s", fake.calls, want)
				}
			}
			for _, unwanted := range tc.noCalls {
				if containsCall(fake.calls, unwanted) {
					t.Fatalf("calls = %v, want no %s", fake.calls, unwanted)
				}
			}
		})
	}
}

// TestMCPAddSendsTheDocumentedPayload pins the request a stored server is built
// from, which is what the daemon validates and splits into the secret store.
func TestMCPAddSendsTheDocumentedPayload(t *testing.T) {
	fake := newFakeDaemon(t)
	seedCapabilityDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	code := c.run([]string{
		"mcp", "add", " github ",
		"--display-name", "GitHub",
		"--command", " npx ",
		"--arg", "-y",
		"--arg", "@modelcontextprotocol/server-github",
		"--env", "LOG_LEVEL=info",
		"--env", "EXTRA=a=b",
		"--secret-env", "GITHUB_TOKEN=" + testSecretValue,
		"--header", "X-Trace=1",
		"--secret-header", "Authorization=Bearer " + testSecretValue,
		"--scope", "global,project:proj-1",
		"--exposure", "deferred",
		"--read-only",
	})
	if code != exitOK {
		t.Fatalf("run(mcp add) = %d, want 0: %s", code, stderr.String())
	}
	var sent client.MCPServerUpsert
	raw, ok := fake.params[client.MethodMCPUpsert]
	if !ok {
		t.Fatal("no params were sent for mcp.upsert")
	}
	if err := json.Unmarshal(raw, &sent); err != nil {
		t.Fatalf("decode the mcp.upsert params: %v", err)
	}
	if sent.ID != "github" || sent.Command != "npx" || sent.DisplayName != "GitHub" {
		t.Fatalf("upsert = %+v, want the trimmed server definition", sent)
	}
	if !sent.Enabled {
		t.Fatal("enabled = false, want a server that is on unless --disabled is given")
	}
	if len(sent.Args) != 2 || sent.Args[0] != "-y" || sent.Args[1] != "@modelcontextprotocol/server-github" {
		t.Fatalf("args = %v, want both values in order", sent.Args)
	}
	if sent.Env["LOG_LEVEL"] != "info" || sent.Env["EXTRA"] != "a=b" {
		t.Fatalf("env = %v, want a value to keep every = it holds", sent.Env)
	}
	if sent.SecretEnv["GITHUB_TOKEN"] != testSecretValue {
		t.Fatalf("secretEnv = %v, want the credential to reach the daemon", sent.SecretEnv)
	}
	if sent.Headers["X-Trace"] != "1" || sent.SecretHeaders["Authorization"] != "Bearer "+testSecretValue {
		t.Fatalf("headers = %v / %v, want the plain and the secret header apart", sent.Headers, sent.SecretHeaders)
	}
	if len(sent.Scopes) != 2 || sent.Scopes[0] != "global" || sent.Scopes[1] != "project:proj-1" {
		t.Fatalf("scopes = %v, want both layers", sent.Scopes)
	}
	if sent.Exposure != "deferred" || !sent.ReadOnly {
		t.Fatalf("exposure/readOnly = %q/%t, want deferred/true", sent.Exposure, sent.ReadOnly)
	}
}

// TestMCPAddDisabledStoresATurnedOffServer proves --disabled reaches the daemon.
func TestMCPAddDisabledStoresATurnedOffServer(t *testing.T) {
	fake := newFakeDaemon(t)
	seedCapabilityDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	if code := c.run([]string{"mcp", "add", "github", "--url", "https://example.test/mcp", "--disabled"}); code != exitOK {
		t.Fatalf("run(mcp add --disabled) = %d, want 0: %s", code, stderr.String())
	}
	var sent client.MCPServerUpsert
	if err := json.Unmarshal(fake.params[client.MethodMCPUpsert], &sent); err != nil {
		t.Fatalf("decode the mcp.upsert params: %v", err)
	}
	if sent.Enabled {
		t.Fatal("enabled = true, want a server stored turned off")
	}
	if sent.URL != "https://example.test/mcp" || sent.Command != "" {
		t.Fatalf("server = %+v, want an http server without a command", sent)
	}
}

// TestMCPCommandsNeverPrintASecret feeds a credential through every command
// that touches one and proves no output carries its value.
func TestMCPCommandsNeverPrintASecret(t *testing.T) {
	commands := [][]string{
		{"mcp", "list"},
		{"mcp", "list", "--json"},
		{"mcp", "add", "github", "--command", "npx", "--secret-env", "GITHUB_TOKEN=" + testSecretValue},
		{"mcp", "add", "github", "--command", "npx", "--secret-header", "Authorization=Bearer " + testSecretValue, "--json"},
		{"mcp", "test", "github"},
		{"mcp", "remove", "github"},
	}
	for _, args := range commands {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			fake := newFakeDaemon(t)
			seedCapabilityDaemon(t, fake)
			c, stdout, stderr := newTestCLI(fake)
			if code := c.run(args); code != exitOK {
				t.Fatalf("run(%v) = %d, want 0\nstdout: %s\nstderr: %s", args, code, stdout.String(), stderr.String())
			}
			if strings.Contains(stdout.String(), testSecretValue) {
				t.Fatalf("stdout = %q, want no credential value", stdout.String())
			}
			if strings.Contains(stderr.String(), testSecretValue) {
				t.Fatalf("stderr = %q, want no credential value", stderr.String())
			}
		})
	}
}

// TestMCPAddMalformedSecretDoesNotEchoItsValue proves a credential written
// without its key never comes back through a flag error.
func TestMCPAddMalformedSecretDoesNotEchoItsValue(t *testing.T) {
	fake := newFakeDaemon(t)
	seedCapabilityDaemon(t, fake)
	c, stdout, stderr := newTestCLI(fake)
	if code := c.run([]string{"mcp", "add", "github", "--command", "npx", "--secret-env", testSecretValue}); code != exitUsage {
		t.Fatalf("run(mcp add) = %d, want 2", code)
	}
	if strings.Contains(stdout.String(), testSecretValue) || strings.Contains(stderr.String(), testSecretValue) {
		t.Fatalf("output = %q / %q, want no credential value", stdout.String(), stderr.String())
	}
}

// TestSkillCommands pins the output and the exit code of every hc skill command.
func TestSkillCommands(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout []string
		wantStderr []string
		wantCalls  []string
		seed       func(t *testing.T, fake *fakeDaemon)
	}{
		{
			name:       "skill list prints the catalog",
			args:       []string{"skill", "list"},
			wantCode:   exitOK,
			wantStdout: []string{"NAME", "demo", "canonical", "42", "when the demo runs", "builder", "Show how a skill is written"},
			wantCalls:  []string{client.MethodSkillList},
		},
		{
			name:       "skill list reports an empty catalog",
			args:       []string{"skill", "list"},
			wantCode:   exitOK,
			wantStdout: []string{"no skills in the catalog"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodSkillList, []client.SkillSummary{})
			},
		},
		{
			name:     "skill list --json prints one document",
			args:     []string{"skill", "list", "--json"},
			wantCode: exitOK,
		},
		{
			name:       "skill list reports a daemon that refuses",
			args:       []string{"skill", "list"},
			wantCode:   exitError,
			wantStderr: []string{"list the skill catalog"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodSkillList, errors.New("the catalog is not readable"))
			},
		},
		{
			name:       "skill add writes a skill from content",
			args:       []string{"skill", "add", "demo", "--content", "# Demo", "--description", "A demo", "--trigger", "when the demo runs", "--role", "builder"},
			wantCode:   exitOK,
			wantStdout: []string{"saved skill demo", "tokens"},
			wantCalls:  []string{client.MethodSkillUpsert},
		},
		{
			name:       "skill add needs a body",
			args:       []string{"skill", "add", "demo"},
			wantCode:   exitUsage,
			wantStderr: []string{"--file or --content"},
		},
		{
			name:       "skill add refuses both sources",
			args:       []string{"skill", "add", "demo", "--content", "# Demo", "--file", "SKILL.md"},
			wantCode:   exitUsage,
			wantStderr: []string{"not both"},
		},
		{
			name:       "skill add needs a name",
			args:       []string{"skill", "add"},
			wantCode:   exitUsage,
			wantStderr: []string{"exactly one skill name"},
		},
		{
			name:       "skill add reports a missing file",
			args:       []string{"skill", "add", "demo", "--file", filepath.Join("does", "not", "exist", "SKILL.md")},
			wantCode:   exitError,
			wantStderr: []string{"read "},
		},
		{
			name:       "skill add reports a refused write",
			args:       []string{"skill", "add", "demo", "--content", "# Demo"},
			wantCode:   exitError,
			wantStderr: []string{"store skill demo"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodSkillUpsert, &client.RPCError{Code: -32602, Message: "skill name \"../demo\" is not a valid name"})
			},
		},
		{
			name:       "skill remove reports the removed skill",
			args:       []string{"skill", "remove", "demo"},
			wantCode:   exitOK,
			wantStdout: []string{"removed skill demo"},
			wantCalls:  []string{client.MethodSkillRemove},
		},
		{
			name:       "skill remove needs a name",
			args:       []string{"skill", "remove"},
			wantCode:   exitUsage,
			wantStderr: []string{"exactly one skill name"},
		},
		{
			name:       "skill sync reports every account",
			args:       []string{"skill", "sync"},
			wantCode:   exitOK,
			wantStdout: []string{"acct-1 (Work)", "claude", "Synced", "symlink", "demo"},
			wantCalls:  []string{client.MethodSkillSync},
		},
		{
			name:       "skill sync reports a conflict and a copy fallback",
			args:       []string{"skill", "sync", "--account", "acct-1", "--force"},
			wantCode:   exitOK,
			wantStdout: []string{"Conflict", "copy (fallback)", "a divergent file is in the way"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodSkillSync, []client.SkillSyncAccountStatus{{
					AccountID: "acct-1",
					Agent:     "codex",
					Status:    client.SkillSyncStatusConflict,
					Mechanism: client.SkillSyncMechanismCopy,
					Items: []client.SkillSyncItemStatus{{
						Skill:     "demo",
						Status:    client.SkillSyncStatusConflict,
						Mechanism: client.SkillSyncMechanismCopy,
						Error:     "a divergent file is in the way",
					}},
				}})
			},
		},
		{
			name:       "skill sync reports a failed projection",
			args:       []string{"skill", "sync"},
			wantCode:   exitOK,
			wantStdout: []string{"Failed", "junction"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodSkillSync, []client.SkillSyncAccountStatus{{
					AccountID: "acct-2",
					Status:    client.SkillSyncStatusFailed,
					Mechanism: client.SkillSyncMechanismJunction,
					Error:     "the account folder is not writable",
				}})
			},
		},
		{
			name:       "skill sync reports a computer with no isolated account",
			args:       []string{"skill", "sync"},
			wantCode:   exitOK,
			wantStdout: []string{"no isolated accounts to sync"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodSkillSync, []client.SkillSyncAccountStatus{})
			},
		},
		{
			name:       "skill sync reports a refused sync",
			args:       []string{"skill", "sync", "--account", "acct-missing"},
			wantCode:   exitError,
			wantStderr: []string{"sync the skill catalog"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodSkillSync, &client.RPCError{Code: -32004, Message: "account \"acct-missing\" is not one of this computer"})
			},
		},
		{
			name:       "skill refuses an unknown subcommand",
			args:       []string{"skill", "reload"},
			wantCode:   exitUsage,
			wantStderr: []string{"unknown skill subcommand"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeDaemon(t)
			seedCapabilityDaemon(t, fake)
			if tc.seed != nil {
				tc.seed(t, fake)
			}
			c, stdout, stderr := newTestCLI(fake)
			if code := c.run(tc.args); code != tc.wantCode {
				t.Fatalf("run(%v) = %d, want %d\nstdout: %s\nstderr: %s", tc.args, code, tc.wantCode, stdout.String(), stderr.String())
			}
			for _, want := range tc.wantStdout {
				if !strings.Contains(stdout.String(), want) {
					t.Fatalf("stdout = %q, want it to hold %q", stdout.String(), want)
				}
			}
			for _, want := range tc.wantStderr {
				if !strings.Contains(stderr.String(), want) {
					t.Fatalf("stderr = %q, want it to hold %q", stderr.String(), want)
				}
			}
			for _, want := range tc.wantCalls {
				if !containsCall(fake.calls, want) {
					t.Fatalf("calls = %v, want %s", fake.calls, want)
				}
			}
		})
	}
}

// TestSkillAddReadsTheBodyFromAFile proves the body of a skill written as a
// SKILL.md file reaches the daemon unchanged.
func TestSkillAddReadsTheBodyFromAFile(t *testing.T) {
	fake := newFakeDaemon(t)
	seedCapabilityDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	body := "# Demo\n\nUse the demo when a demo is asked for.\n"
	path := filepath.Join(t.TempDir(), "SKILL.md")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write the skill file: %v", err)
	}
	if code := c.run([]string{"skill", "add", " demo ", "--file", path, "--tag", "go", "--disabled"}); code != exitOK {
		t.Fatalf("run(skill add --file) = %d, want 0: %s", code, stderr.String())
	}
	var sent client.SkillUpsert
	if err := json.Unmarshal(fake.params[client.MethodSkillUpsert], &sent); err != nil {
		t.Fatalf("decode the skill.upsert params: %v", err)
	}
	if sent.Name != "demo" || sent.Content != body {
		t.Fatalf("upsert = %+v, want the trimmed name and the whole body", sent)
	}
	if len(sent.StackTags) != 1 || sent.StackTags[0] != "go" || !sent.Disabled {
		t.Fatalf("upsert = %+v, want the tag and the off switch", sent)
	}
}

// TestSkillSyncSendsTheSelectedAccounts proves --account and --force reach the
// daemon, which projects only onto the accounts it was handed.
func TestSkillSyncSendsTheSelectedAccounts(t *testing.T) {
	fake := newFakeDaemon(t)
	seedCapabilityDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	if code := c.run([]string{"skill", "sync", "--account", "acct-1,acct-2", "--account", "acct-3", "--force"}); code != exitOK {
		t.Fatalf("run(skill sync) = %d, want 0: %s", code, stderr.String())
	}
	var sent client.SkillSyncParams
	if err := json.Unmarshal(fake.params[client.MethodSkillSync], &sent); err != nil {
		t.Fatalf("decode the skill.sync params: %v", err)
	}
	if len(sent.AccountIDs) != 3 || sent.AccountIDs[0] != "acct-1" || sent.AccountIDs[2] != "acct-3" {
		t.Fatalf("accountIds = %v, want every named account", sent.AccountIDs)
	}
	if !sent.Force {
		t.Fatal("force = false, want the projection to run again")
	}
}

// TestCapabilityCommands pins the output and the exit code of every hc
// capability command.
func TestCapabilityCommands(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout []string
		wantStderr []string
		wantCalls  []string
		noCalls    []string
		seed       func(t *testing.T, fake *fakeDaemon)
	}{
		{
			name:       "capability bindings prints the four layers",
			args:       []string{"capability", "bindings"},
			wantCode:   exitOK,
			wantStdout: []string{"global", "enable mcp", "github", "projects", "proj-1", "disable mcp", "files", "agents", "(none)"},
			wantCalls:  []string{client.MethodCapabilityBindingsGet},
		},
		{
			name:     "capability bindings --json prints one document",
			args:     []string{"capability", "bindings", "--json"},
			wantCode: exitOK,
		},
		{
			name:       "capability bindings reports a refused read",
			args:       []string{"capability", "bindings"},
			wantCode:   exitError,
			wantStderr: []string{"read the capability bindings"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodCapabilityBindingsGet, errors.New("the capability store is not open"))
			},
		},
		{
			name:       "capability bind merges into the global layer",
			args:       []string{"capability", "bind", "--scope", "global", "--enable-mcp", "notes", "--exposure", "eager"},
			wantCode:   exitOK,
			wantStdout: []string{"bound    global", "enable mcp", "notes", "eager"},
			wantCalls:  []string{client.MethodCapabilityBindingsGet, client.MethodCapabilityBindingsSet},
		},
		{
			name:       "capability bind needs a scope that exists",
			args:       []string{"capability", "bind", "--scope", "team:abc", "--enable-mcp", "github"},
			wantCode:   exitUsage,
			wantStderr: []string{"unknown scope"},
			noCalls:    []string{client.MethodCapabilityBindingsSet},
		},
		{
			name:       "capability bind needs an id for a narrow scope",
			args:       []string{"capability", "bind", "--scope", "project:", "--enable-mcp", "github"},
			wantCode:   exitUsage,
			wantStderr: []string{"needs an id"},
		},
		{
			name:       "capability bind refuses a global scope with an id",
			args:       []string{"capability", "bind", "--scope", "global:x", "--enable-mcp", "github"},
			wantCode:   exitUsage,
			wantStderr: []string{"takes no id"},
		},
		{
			name:       "capability bind needs at least one change",
			args:       []string{"capability", "bind", "--scope", "global"},
			wantCode:   exitUsage,
			wantStderr: []string{"needs at least one of"},
		},
		{
			name:       "capability bind refuses an unknown exposure",
			args:       []string{"capability", "bind", "--scope", "global", "--exposure", "sometimes"},
			wantCode:   exitUsage,
			wantStderr: []string{"exposure"},
		},
		{
			name:       "capability bind reports a refused write",
			args:       []string{"capability", "bind", "--scope", "global", "--enable-mcp", "notes"},
			wantCode:   exitError,
			wantStderr: []string{"write the capability bindings"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodCapabilityBindingsSet, &client.RPCError{Code: -32602, Message: "unknown mcp server \"notes\""})
			},
		},
		{
			name:       "capability import --dry-run reports the masked candidates",
			args:       []string{"capability", "import", "--source", "/tmp/claude.json", "--dry-run"},
			wantCode:   exitOK,
			wantStdout: []string{"mcp servers 1", "github", "stdio", "GITHUB_TOKEN", "duplicate files", "skills 1", "demo", "dry run: nothing was stored"},
			wantCalls:  []string{client.MethodCapabilityImportPreview},
			noCalls:    []string{client.MethodCapabilityImportApply},
		},
		{
			name:     "capability import --dry-run --json prints one document",
			args:     []string{"capability", "import", "--source", "/tmp/claude.json", "--dry-run", "--json"},
			wantCode: exitOK,
			noCalls:  []string{client.MethodCapabilityImportApply},
		},
		{
			name:       "capability import previews and then applies",
			args:       []string{"capability", "import", "--source", "/tmp/claude.json", "--on-conflict", "rename", "--yes"},
			wantCode:   exitOK,
			wantStdout: []string{"mcp servers 1", "imported    1", "mcp github", "renamed     files -> files-2", "capabilities 1 mcp server(s), 1 skill(s)"},
			wantCalls:  []string{client.MethodCapabilityImportPreview, client.MethodCapabilityImportApply},
		},
		{
			name:       "capability import reports a refused candidate",
			args:       []string{"capability", "import", "--source", "/tmp/claude.json", "--yes"},
			wantCode:   exitError,
			wantStdout: []string{"failed      1", "the body is empty"},
			wantStderr: []string{"could not be imported"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodCapabilityImportApply, client.CapabilityImportApplyResult{
					Failed: []client.CapabilityImportFailure{{
						Selection: client.CapabilityImportSelection{Kind: client.CapabilityImportKindSkill, Name: "demo"},
						Error:     "the body is empty",
					}},
				})
			},
		},
		{
			name:       "capability import reports a skipped candidate",
			args:       []string{"capability", "import", "--source", "/tmp/claude.json", "--yes"},
			wantCode:   exitOK,
			wantStdout: []string{"skipped     1 (on-conflict skip)", "mcp files"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodCapabilityImportApply, client.CapabilityImportApplyResult{
					Skipped: []client.CapabilityImportSelection{{Kind: client.CapabilityImportKindMCP, Name: "files"}},
				})
			},
		},
		{
			name:       "capability import needs a source",
			args:       []string{"capability", "import", "--dry-run"},
			wantCode:   exitUsage,
			wantStderr: []string{"--source"},
			noCalls:    []string{client.MethodCapabilityImportPreview},
		},
		{
			name:       "capability import refuses an unknown conflict strategy",
			args:       []string{"capability", "import", "--source", "/tmp/claude.json", "--on-conflict", "merge"},
			wantCode:   exitUsage,
			wantStderr: []string{"use skip, rename or overwrite"},
			noCalls:    []string{client.MethodCapabilityImportPreview},
		},
		{
			name:       "capability import reports a refused preview",
			args:       []string{"capability", "import", "--source", "/tmp/claude.json", "--dry-run"},
			wantCode:   exitError,
			wantStderr: []string{"preview the import"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodCapabilityImportPreview, &client.RPCError{Code: -32602, Message: "source 0 needs a path"})
			},
		},
		{
			name:       "capability refuses an unknown subcommand",
			args:       []string{"capability", "reset"},
			wantCode:   exitUsage,
			wantStderr: []string{"unknown capability subcommand"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeDaemon(t)
			seedCapabilityDaemon(t, fake)
			if tc.seed != nil {
				tc.seed(t, fake)
			}
			c, stdout, stderr := newTestCLI(fake)
			if code := c.run(tc.args); code != tc.wantCode {
				t.Fatalf("run(%v) = %d, want %d\nstdout: %s\nstderr: %s", tc.args, code, tc.wantCode, stdout.String(), stderr.String())
			}
			for _, want := range tc.wantStdout {
				if !strings.Contains(stdout.String(), want) {
					t.Fatalf("stdout = %q, want it to hold %q", stdout.String(), want)
				}
			}
			for _, want := range tc.wantStderr {
				if !strings.Contains(stderr.String(), want) {
					t.Fatalf("stderr = %q, want it to hold %q", stderr.String(), want)
				}
			}
			for _, want := range tc.wantCalls {
				if !containsCall(fake.calls, want) {
					t.Fatalf("calls = %v, want %s", fake.calls, want)
				}
			}
			for _, unwanted := range tc.noCalls {
				if containsCall(fake.calls, unwanted) {
					t.Fatalf("calls = %v, want no %s", fake.calls, unwanted)
				}
			}
		})
	}
}

// TestCapabilityBindMergesIntoTheStoredBindings proves a bind call reads the
// stored layers, merges its flags into one of them and writes every layer back.
func TestCapabilityBindMergesIntoTheStoredBindings(t *testing.T) {
	fake := newFakeDaemon(t)
	seedCapabilityDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	code := c.run([]string{
		"capability", "bind",
		"--scope", "global",
		"--enable-mcp", "notes,extra",
		"--disable-mcp", "github",
		"--enable-skill", "demo",
		"--exposure", "eager",
	})
	if code != exitOK {
		t.Fatalf("run(capability bind) = %d, want 0: %s", code, stderr.String())
	}
	var sent client.CapabilityBindings
	if err := json.Unmarshal(fake.params[client.MethodCapabilityBindingsSet], &sent); err != nil {
		t.Fatalf("decode the capability.bindings.set params: %v", err)
	}
	if got := sent.Global.DisableMCP; len(got) != 1 || got[0] != "github" {
		t.Fatalf("disableMcp = %v, want github", got)
	}
	if got := sent.Global.EnableMCP; len(got) != 2 || got[0] != "notes" || got[1] != "extra" {
		t.Fatalf("enableMcp = %v, want notes and extra, without the server that was turned off", got)
	}
	if got := sent.Global.EnableSkills; len(got) != 1 || got[0] != "demo" {
		t.Fatalf("enableSkills = %v, want demo", got)
	}
	if sent.Global.ToolExposureOverride != "eager" {
		t.Fatalf("toolExposureOverride = %q, want eager", sent.Global.ToolExposureOverride)
	}
	if got := sent.Projects["proj-1"].DisableMCP; len(got) != 1 || got[0] != "files" {
		t.Fatalf("projects = %+v, want the other layers to stay as they were", sent.Projects)
	}
}

// TestCapabilityBindWritesANarrowLayer proves a project scope lands in its own
// layer and leaves the global one alone.
func TestCapabilityBindWritesANarrowLayer(t *testing.T) {
	fake := newFakeDaemon(t)
	seedCapabilityDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	if code := c.run([]string{"capability", "bind", "--scope", "project:proj-1", "--readonly-mcp", "github"}); code != exitOK {
		t.Fatalf("run(capability bind) = %d, want 0: %s", code, stderr.String())
	}
	var sent client.CapabilityBindings
	if err := json.Unmarshal(fake.params[client.MethodCapabilityBindingsSet], &sent); err != nil {
		t.Fatalf("decode the capability.bindings.set params: %v", err)
	}
	if got := sent.Projects["proj-1"].ReadOnlyMCP; len(got) != 1 || got[0] != "github" {
		t.Fatalf("projects[proj-1] = %+v, want the server marked read-only", sent.Projects["proj-1"])
	}
	if got := sent.Projects["proj-1"].DisableMCP; len(got) != 1 || got[0] != "files" {
		t.Fatalf("projects[proj-1] = %+v, want the stored override kept", sent.Projects["proj-1"])
	}
	if got := sent.Global.EnableMCP; len(got) != 1 || got[0] != "github" {
		t.Fatalf("global = %+v, want the global layer untouched", sent.Global)
	}
}

// TestCapabilityBindClearsAnExposureOverride proves an explicit empty
// --exposure clears the override of a scope, which no other flag can do.
func TestCapabilityBindClearsAnExposureOverride(t *testing.T) {
	fake := newFakeDaemon(t)
	seedCapabilityDaemon(t, fake)
	fake.seed(t, client.MethodCapabilityBindingsGet, client.CapabilityBindings{
		Global: client.ScopeOverride{ToolExposureOverride: "deferred"},
	})
	c, _, stderr := newTestCLI(fake)
	if code := c.run([]string{"capability", "bind", "--scope", "global", "--exposure", ""}); code != exitOK {
		t.Fatalf("run(capability bind --exposure '') = %d, want 0: %s", code, stderr.String())
	}
	var sent client.CapabilityBindings
	if err := json.Unmarshal(fake.params[client.MethodCapabilityBindingsSet], &sent); err != nil {
		t.Fatalf("decode the capability.bindings.set params: %v", err)
	}
	if sent.Global.ToolExposureOverride != "" {
		t.Fatalf("toolExposureOverride = %q, want it cleared", sent.Global.ToolExposureOverride)
	}
}

// TestCapabilityImportSendsTheParsedSources proves --source path:format is
// split into the path the daemon reads and the parser it uses, and that a
// path holding a colon stays whole.
func TestCapabilityImportSendsTheParsedSources(t *testing.T) {
	fake := newFakeDaemon(t)
	seedCapabilityDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	dir := t.TempDir()
	config := filepath.Join(dir, "claude.json")
	skills := filepath.Join(dir, "skills")
	if code := c.run([]string{
		"capability", "import", "--dry-run",
		"--source", config + ":claude-json",
		"--source", skills,
	}); code != exitOK {
		t.Fatalf("run(capability import) = %d, want 0: %s", code, stderr.String())
	}
	var sent client.CapabilityImportPreviewParams
	if err := json.Unmarshal(fake.params[client.MethodCapabilityImportPreview], &sent); err != nil {
		t.Fatalf("decode the capability.import.preview params: %v", err)
	}
	if len(sent.Sources) != 2 {
		t.Fatalf("sources = %+v, want both locations", sent.Sources)
	}
	if sent.Sources[0].Path != config || sent.Sources[0].Format != "claude-json" {
		t.Fatalf("sources[0] = %+v, want the path with its format", sent.Sources[0])
	}
	if sent.Sources[1].Path != skills || sent.Sources[1].Format != "" {
		t.Fatalf("sources[1] = %+v, want the daemon to derive the format", sent.Sources[1])
	}
}

// TestCapabilityImportSendsTheConflictStrategy proves --on-conflict reaches the
// apply that stores the candidates.
func TestCapabilityImportSendsTheConflictStrategy(t *testing.T) {
	fake := newFakeDaemon(t)
	seedCapabilityDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	if code := c.run([]string{"capability", "import", "--source", "/tmp/claude.json", "--on-conflict", "overwrite", "--yes"}); code != exitOK {
		t.Fatalf("run(capability import) = %d, want 0: %s", code, stderr.String())
	}
	var sent client.CapabilityImportApplyParams
	if err := json.Unmarshal(fake.params[client.MethodCapabilityImportApply], &sent); err != nil {
		t.Fatalf("decode the capability.import.apply params: %v", err)
	}
	if sent.OnConflict != client.CapabilityImportOverwrite {
		t.Fatalf("onConflict = %q, want overwrite", sent.OnConflict)
	}
	if len(sent.Sources) != 1 || sent.Sources[0].Path != "/tmp/claude.json" {
		t.Fatalf("sources = %+v, want the scanned location", sent.Sources)
	}
	// The apply is given the candidates the preview offered, so it stores the list
	// the user saw and not whatever a scan finds at the moment of the apply.
	if len(sent.Selections) != 2 {
		t.Fatalf("selections = %+v, want the two ready candidates of the preview", sent.Selections)
	}
	if sent.Selections[0].Kind != client.CapabilityImportKindMCP || sent.Selections[0].Name != "github" {
		t.Errorf("selections[0] = %+v, want the ready server", sent.Selections[0])
	}
	if sent.Selections[1].Kind != client.CapabilityImportKindSkill || sent.Selections[1].Name != "demo" {
		t.Errorf("selections[1] = %+v, want the ready skill", sent.Selections[1])
	}
}

// TestCapabilityImportRefusesToStoreWithoutConfirmation proves an import stores
// nothing until --yes confirms the list: the candidates hold credentials, so the
// command shows the masked preview and stops.
func TestCapabilityImportRefusesToStoreWithoutConfirmation(t *testing.T) {
	fake := newFakeDaemon(t)
	seedCapabilityDaemon(t, fake)
	c, stdout, stderr := newTestCLI(fake)
	if code := c.run([]string{"capability", "import", "--source", "/tmp/claude.json"}); code != exitError {
		t.Fatalf("run(capability import) = %d, want %d: %s", code, exitError, stderr.String())
	}
	if _, sent := fake.params[client.MethodCapabilityImportApply]; sent {
		t.Fatal("the apply was called without --yes")
	}
	if !strings.Contains(stdout.String(), "github") {
		t.Errorf("stdout = %q, want the masked preview of what would be stored", stdout.String())
	}
	if !strings.Contains(stderr.String(), "--yes") {
		t.Errorf("stderr = %q, want the command to ask for --yes", stderr.String())
	}
}

// TestCapabilityImportStoresOnlyTheSelectedCandidates proves --select narrows the
// stored list to the candidates the user named.
func TestCapabilityImportStoresOnlyTheSelectedCandidates(t *testing.T) {
	fake := newFakeDaemon(t)
	seedCapabilityDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	if code := c.run([]string{"capability", "import", "--source", "/tmp/claude.json", "--select", "skill:demo", "--yes"}); code != exitOK {
		t.Fatalf("run(capability import --select skill:demo) = %d, want 0: %s", code, stderr.String())
	}
	var sent client.CapabilityImportApplyParams
	if err := json.Unmarshal(fake.params[client.MethodCapabilityImportApply], &sent); err != nil {
		t.Fatalf("decode the capability.import.apply params: %v", err)
	}
	if len(sent.Selections) != 1 || sent.Selections[0].Kind != client.CapabilityImportKindSkill {
		t.Fatalf("selections = %+v, want the one named skill", sent.Selections)
	}
}

// TestCapabilityImportRefusesAnUnknownSelection proves a --select that names no
// candidate of the preview stops the import instead of storing something else.
func TestCapabilityImportRefusesAnUnknownSelection(t *testing.T) {
	fake := newFakeDaemon(t)
	seedCapabilityDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	if code := c.run([]string{"capability", "import", "--source", "/tmp/claude.json", "--select", "no-such-thing", "--yes"}); code != exitUsage {
		t.Fatalf("run(capability import --select no-such-thing) = %d, want %d: %s", code, exitUsage, stderr.String())
	}
	if _, sent := fake.params[client.MethodCapabilityImportApply]; sent {
		t.Fatal("the apply was called for a selection that names no candidate")
	}
}

// TestCapabilityCommandsReleaseTheirClient proves every capability command
// closes its client, so a script never leaks a connection.
func TestCapabilityCommandsReleaseTheirClient(t *testing.T) {
	for _, args := range [][]string{
		{"mcp", "list"},
		{"mcp", "add", "github", "--command", "npx"},
		{"mcp", "remove", "github"},
		{"mcp", "test", "github"},
		{"skill", "list"},
		{"skill", "add", "demo", "--content", "# Demo"},
		{"skill", "remove", "demo"},
		{"skill", "sync"},
		{"capability", "bindings"},
		{"capability", "bind", "--scope", "global", "--enable-mcp", "notes"},
		{"capability", "import", "--source", "/tmp/claude.json", "--dry-run"},
	} {
		fake := newFakeDaemon(t)
		seedCapabilityDaemon(t, fake)
		c, _, _ := newTestCLI(fake)
		if code := c.run(args); code != exitOK {
			t.Fatalf("run(%v) = %d, want 0", args, code)
		}
		if !fake.closed {
			t.Fatalf("run(%v) left the client open", args)
		}
	}
}

// TestParseScope pins every shape of the --scope flag.
func TestParseScope(t *testing.T) {
	cases := []struct {
		raw       string
		wantLayer string
		wantID    string
		wantErr   bool
	}{
		{raw: "global", wantLayer: "global"},
		{raw: " global ", wantLayer: "global"},
		{raw: "project:proj-1", wantLayer: "project", wantID: "proj-1"},
		{raw: "agent:builder", wantLayer: "agent", wantID: "builder"},
		{raw: "account:acct-1", wantLayer: "account", wantID: "acct-1"},
		{raw: "project: proj-1 ", wantLayer: "project", wantID: "proj-1"},
		{raw: "", wantErr: true},
		{raw: "team:abc", wantErr: true},
		{raw: "project:", wantErr: true},
		{raw: "global:x", wantErr: true},
	}
	for _, tc := range cases {
		layer, id, err := parseScope(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("parseScope(%q) = %q/%q, want an error", tc.raw, layer, id)
			}
			continue
		}
		if err != nil {
			t.Fatalf("parseScope(%q) error = %v", tc.raw, err)
		}
		if layer != tc.wantLayer || id != tc.wantID {
			t.Fatalf("parseScope(%q) = %q/%q, want %q/%q", tc.raw, layer, id, tc.wantLayer, tc.wantID)
		}
	}
}

// TestParseImportSource pins the --source path[:format] split.
func TestParseImportSource(t *testing.T) {
	cases := []struct {
		raw        string
		wantPath   string
		wantFormat string
	}{
		{raw: "/tmp/claude.json", wantPath: "/tmp/claude.json"},
		{raw: "/tmp/claude.json:claude-json", wantPath: "/tmp/claude.json", wantFormat: "claude-json"},
		{raw: "/tmp/skills:skill-dir", wantPath: "/tmp/skills", wantFormat: "skill-dir"},
		{raw: "/tmp/a:b/cursor.json", wantPath: "/tmp/a:b/cursor.json"},
		{raw: "/tmp/config.toml:unknown-format", wantPath: "/tmp/config.toml:unknown-format"},
		{raw: " /tmp/claude.json:claude-json ", wantPath: "/tmp/claude.json", wantFormat: "claude-json"},
	}
	for _, tc := range cases {
		source := parseImportSource(tc.raw)
		if source.Path != tc.wantPath || source.Format != tc.wantFormat {
			t.Fatalf("parseImportSource(%q) = %+v, want path %q and format %q", tc.raw, source, tc.wantPath, tc.wantFormat)
		}
	}
}

// TestParseKeyValuesKeepsTheFirstEqualsSign proves a value may hold an = sign
// and that a malformed pair is reported without its value, which is what keeps
// a credential out of a terminal.
func TestParseKeyValuesKeepsTheFirstEqualsSign(t *testing.T) {
	values, err := parseKeyValues("secret-env", []string{"TOKEN=a=b=c", "OTHER=plain"})
	if err != nil {
		t.Fatalf("parseKeyValues() error = %v", err)
	}
	if values["TOKEN"] != "a=b=c" || values["OTHER"] != "plain" {
		t.Fatalf("parseKeyValues() = %v, want both pairs with the whole value", values)
	}
	if empty, err := parseKeyValues("secret-env", nil); err != nil || empty != nil {
		t.Fatalf("parseKeyValues(nil) = %v, %v, want no key at all", empty, err)
	}
	_, err = parseKeyValues("secret-env", []string{testSecretValue})
	if err == nil {
		t.Fatal("parseKeyValues() of a value without a key = nil, want an error")
	}
	if strings.Contains(err.Error(), testSecretValue) {
		t.Fatalf("parseKeyValues() error = %q, want it to name no part of the input", err.Error())
	}
	if !strings.Contains(err.Error(), "--secret-env") {
		t.Fatalf("parseKeyValues() error = %q, want it to name the flag", err.Error())
	}
}

// TestMCPCommandsNeedADaemonWithTheCapabilitySurface proves a client that does
// not offer the capability surface is reported instead of panicking.
func TestMCPCommandsNeedADaemonWithTheCapabilitySurface(t *testing.T) {
	c, _, stderr := newTestCLI(newFakeDaemon(t))
	c.dial = func(string, time.Duration) (client.HoneyCombClient, error) {
		return &plainDaemon{}, nil
	}
	if code := c.run([]string{"mcp", "list"}); code != exitError {
		t.Fatalf("run(mcp list) = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "does not serve the capability surface") {
		t.Fatalf("stderr = %q, want a described failure", stderr.String())
	}
}

// plainDaemon is a client that offers the base contract alone, which is what a
// client of an older SDK would look like.
type plainDaemon struct{ client.HoneyCombClient }

// Close releases the client, which holds nothing.
func (d *plainDaemon) Close() error { return nil }
