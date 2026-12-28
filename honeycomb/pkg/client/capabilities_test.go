package client

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// capabilityStubResults is the answer every capability method of the tests
// serves, so one stub covers the whole control plane.
func capabilityStubResults() map[string]string {
	return map[string]string{
		MethodCapabilitySnapshot:      `{"servers":[{"id":"github","displayName":"GitHub","enabled":true,"command":"npx","args":["-y","@modelcontextprotocol/server-github"],"env":{"GITHUB_ORG":"honeycomb"},"secretEnvKeys":["GITHUB_TOKEN"],"secretHeaderKeys":["X-Api-Key"],"readOnly":false,"exposure":"deferred","scopes":["global"],"delivery":"stdio","health":"healthy","toolCount":12}],"skills":[{"name":"release-notes","description":"Write the release notes","layer":"canonical","path":"/skills/release-notes","bodyTokens":840,"triggers":["release"],"stackTags":["go"],"roles":["worker"]}],"skillSources":[{"path":"/skills","enabled":true,"label":"canonical"}],"placementMode":"symlink","protectCanonicalReadOnly":true,"bindings":{"global":{"enableMcp":["github"],"disableSkills":["legacy"]},"projects":{"proj-a":{"readOnlyMcp":["github"]}},"agents":{"claude":{"toolExposureOverride":"deferred"}},"accounts":{"acct-1":{"disableMcp":["fs"]}}},"accountSync":[{"accountId":"acct-1","agent":"claude","accountName":"Claude Isolated","status":"synced","mechanism":"symlink","items":[{"skill":"release-notes","target":"/accts/acct-1/skills/release-notes","status":"synced","mechanism":"symlink","digest":"sha256:abc"}],"updatedAt":"2026-03-01T12:00:00Z"}]}`,
		MethodMCPList:                 `[{"id":"github","displayName":"GitHub","enabled":true,"command":"npx","args":["-y","@modelcontextprotocol/server-github"],"env":{"GITHUB_ORG":"honeycomb"},"secretEnvKeys":["GITHUB_TOKEN"],"secretHeaderKeys":["X-Api-Key"],"readOnly":false,"exposure":"deferred","scopes":["global"],"delivery":"stdio","health":"healthy","toolCount":12}]`,
		MethodMCPUpsert:               `{"id":"github","displayName":"GitHub","enabled":true,"command":"npx","secretEnvKeys":["GITHUB_TOKEN"],"readOnly":false,"health":"unknown","toolCount":0}`,
		MethodMCPRemove:               `{"ok":true}`,
		MethodMCPTest:                 `{"id":"github","healthy":true,"latencyMs":38,"toolCount":2,"tools":["create_issue","list_issues"]}`,
		MethodSkillList:               `[{"name":"release-notes","description":"Write the release notes","layer":"canonical","path":"/skills/release-notes","bodyTokens":840,"triggers":["release"],"stackTags":["go"],"roles":["worker"]}]`,
		MethodSkillGet:                `{"name":"release-notes","description":"Write the release notes","layer":"canonical","path":"/skills/release-notes","bodyTokens":840,"content":"# Release notes\nWrite what shipped."}`,
		MethodSkillUpsert:             `{"name":"release-notes","description":"Write the release notes","layer":"canonical","bodyTokens":840,"content":"# Release notes\nWrite what shipped."}`,
		MethodSkillRemove:             `{"ok":true}`,
		MethodSkillSourcesSet:         `[{"path":"/skills","enabled":true,"label":"canonical"},{"path":"/extra/skills","enabled":false,"label":"extra"}]`,
		MethodSkillSync:               `[{"accountId":"acct-1","agent":"claude","accountName":"Claude Isolated","status":"synced","mechanism":"symlink","items":[{"skill":"release-notes","target":"/accts/acct-1/skills/release-notes","status":"synced","mechanism":"symlink","digest":"sha256:abc"}],"updatedAt":"2026-03-01T12:00:00Z"},{"accountId":"acct-2","agent":"codex","accountName":"Codex Isolated","status":"conflict","mechanism":"copy","error":"the projected copy was edited"}]`,
		MethodCapabilityBindingsGet:   `{"global":{"enableMcp":["github"],"disableSkills":["legacy"]},"projects":{"proj-a":{"readOnlyMcp":["github"]}},"agents":{"claude":{"toolExposureOverride":"deferred"}},"accounts":{"acct-1":{"disableMcp":["fs"]}}}`,
		MethodCapabilityBindingsSet:   `{"global":{"enableMcp":["github"]},"projects":{"proj-a":{"readOnlyMcp":["github"]}}}`,
		MethodCapabilityImportPreview: `{"mcp":{"servers":[{"preview":{"name":"github","command":"npx","args":["-y","@modelcontextprotocol/server-github"],"env":{"GITHUB_TOKEN":"***masked***","LOG_LEVEL":"info"},"secretEnvKeys":["GITHUB_TOKEN"],"readOnly":false,"source":{"format":"claude-json","path":"/Users/someone/.claude.json","label":"claude","pointer":"mcpServers.github"},"status":"ready"}},{"preview":{"name":"docs","url":"https://docs.test/mcp","readOnly":false,"source":{"format":"claude-json","path":"/Users/someone/.claude.json"},"status":"disabled"}}],"conflicts":[{"kind":"divergent","subject":"github","detail":"declared with different definitions","sources":[{"format":"claude-json","path":"/Users/someone/.claude.json","pointer":"mcpServers.github"},{"format":"cursor-json","path":"/Users/someone/.cursor/mcp.json","pointer":"mcpServers.github"}]}],"sourcesScanned":2},"skills":{"skills":[{"name":"release-notes","description":"Write the release notes","path":"/Users/someone/.claude/skills/release-notes/SKILL.md","root":"/Users/someone/.claude/skills","source":{"format":"skill-dir","path":"/Users/someone/.claude/skills","label":"claude"},"status":"ready"}],"conflicts":[{"kind":"name-collision","subject":"release-notes","detail":"two files declare the name","sources":[{"format":"skill-dir","path":"/Users/someone/.claude/skills"}]}],"skipped":["/Users/someone/.claude/skills/loop"],"rootsScanned":1,"entriesVisited":12}}`,
		MethodCapabilityImportApply:   `{"imported":[{"kind":"skill","name":"release-notes","source":"/Users/someone/.claude/skills/release-notes/SKILL.md"}],"skipped":[{"kind":"mcp","name":"docs"}],"overwritten":[{"kind":"mcp","name":"filesystem"}],"renamed":{"github":"github-2"},"failed":[{"selection":{"kind":"mcp","name":"pi"},"error":"no command"}]}`,
	}
}

// newCapabilityClient serves the capability stub methods on a unix socket and
// returns the local client a test drives them through.
func newCapabilityClient(t *testing.T) (*LocalClient, map[string]json.RawMessage) {
	t.Helper()
	server, seen := stubMethods(t, capabilityStubResults())
	path := shortSocketPath(t)
	serveOnSocket(t, server.Handler(), path)
	api, err := NewLocalClient(LocalConfig{SocketPath: path, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = api.Close() })
	return api, seen
}

// TestClientCapabilityReadMethods pins the read-only capability methods the
// client sends and the masked views it decodes.
func TestClientCapabilityReadMethods(t *testing.T) {
	api, seen := newCapabilityClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	snapshot, err := api.CapabilitySnapshot(ctx)
	if err != nil {
		t.Fatalf("CapabilitySnapshot() error = %v", err)
	}
	if len(snapshot.Servers) != 1 || snapshot.Servers[0].ID != "github" || snapshot.Servers[0].ToolCount != 12 {
		t.Fatalf("snapshot servers = %+v, want the masked github server", snapshot.Servers)
	}
	server := snapshot.Servers[0]
	if len(server.SecretEnvKeys) != 1 || server.SecretEnvKeys[0] != "GITHUB_TOKEN" {
		t.Errorf("secret env keys = %v, want GITHUB_TOKEN", server.SecretEnvKeys)
	}
	if _, leaked := server.Env["GITHUB_TOKEN"]; leaked {
		t.Errorf("server env = %v, want no secret value", server.Env)
	}
	if server.Env["GITHUB_ORG"] != "honeycomb" || server.Health != MCPHealthHealthy {
		t.Errorf("server = %+v, want the plain env and the pooled health", server)
	}
	if len(snapshot.Skills) != 1 || snapshot.Skills[0].BodyTokens != 840 || snapshot.Skills[0].Layer != "canonical" {
		t.Errorf("snapshot skills = %+v, want the release-notes summary", snapshot.Skills)
	}
	if len(snapshot.SkillSources) != 1 || !snapshot.SkillSources[0].Enabled || snapshot.SkillSources[0].Path != "/skills" {
		t.Errorf("skill sources = %+v, want the canonical folder", snapshot.SkillSources)
	}
	if snapshot.PlacementMode != SkillSyncMechanismSymlink || !snapshot.ProtectCanonicalReadOnly {
		t.Errorf("snapshot placement = %q protect=%v, want symlink and a protected canonical folder", snapshot.PlacementMode, snapshot.ProtectCanonicalReadOnly)
	}
	if len(snapshot.Bindings.Global.EnableMCP) != 1 || snapshot.Bindings.Projects["proj-a"].ReadOnlyMCP[0] != "github" {
		t.Errorf("global bindings = %+v, want the global and project layers", snapshot.Bindings)
	}
	if snapshot.Bindings.Agents["claude"].ToolExposureOverride != "deferred" {
		t.Errorf("agent bindings = %+v, want the deferred exposure override", snapshot.Bindings.Agents)
	}
	if snapshot.Bindings.Accounts["acct-1"].DisableMCP[0] != "fs" {
		t.Errorf("account bindings = %+v, want the fs override", snapshot.Bindings.Accounts)
	}
	if len(snapshot.AccountSync) != 1 || snapshot.AccountSync[0].Status != SkillSyncStatusSynced {
		t.Fatalf("account sync = %+v, want one synced account", snapshot.AccountSync)
	}
	sync := snapshot.AccountSync[0]
	if sync.Mechanism != SkillSyncMechanismSymlink || len(sync.Items) != 1 || sync.Items[0].Skill != "release-notes" {
		t.Errorf("account sync = %+v, want the symlink projection of release-notes", sync)
	}
	if !sync.UpdatedAt.Equal(time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("account sync updatedAt = %v, want the stub timestamp", sync.UpdatedAt)
	}

	servers, err := api.MCPList(ctx)
	if err != nil {
		t.Fatalf("MCPList() error = %v", err)
	}
	if len(servers) != 1 || servers[0].ID != "github" || servers[0].Exposure != "deferred" || servers[0].Delivery != "stdio" {
		t.Errorf("mcp list = %+v, want the deferred github server", servers)
	}

	skills, err := api.SkillList(ctx, SkillListParams{Query: "release", Layer: "canonical", IncludeDisabled: true})
	if err != nil {
		t.Fatalf("SkillList() error = %v", err)
	}
	if len(skills) != 1 || skills[0].Name != "release-notes" || skills[0].Triggers[0] != "release" {
		t.Errorf("skill list = %+v, want the release-notes summary", skills)
	}
	if !strings.Contains(string(seen[MethodSkillList]), `"query":"release"`) ||
		!strings.Contains(string(seen[MethodSkillList]), `"includeDisabled":true`) {
		t.Errorf("skill list params = %s, want the filter the caller passed", seen[MethodSkillList])
	}

	detail, err := api.SkillGet(ctx, "release-notes")
	if err != nil {
		t.Fatalf("SkillGet() error = %v", err)
	}
	if detail.Name != "release-notes" || detail.BodyTokens != 840 || !strings.Contains(detail.Content, "Write what shipped.") {
		t.Errorf("skill detail = %+v, want the body of release-notes", detail)
	}
	if !strings.Contains(string(seen[MethodSkillGet]), `"name":"release-notes"`) {
		t.Errorf("skill get params = %s, want the skill name", seen[MethodSkillGet])
	}

	bindings, err := api.CapabilityBindingsGet(ctx)
	if err != nil {
		t.Fatalf("CapabilityBindingsGet() error = %v", err)
	}
	if len(bindings.Global.DisableSkills) != 1 || bindings.Global.DisableSkills[0] != "legacy" {
		t.Errorf("bindings = %+v, want the global skill override", bindings)
	}
	if bindings.Projects["proj-a"].ReadOnlyMCP[0] != "github" {
		t.Errorf("project bindings = %+v, want the read-only github override", bindings.Projects)
	}
}

// TestClientCapabilityWriteMethods pins the privileged capability methods the
// client sends, the payloads it marshals and the answers it decodes.
func TestClientCapabilityWriteMethods(t *testing.T) {
	api, seen := newCapabilityClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	upserted, err := api.MCPUpsert(ctx, MCPServerUpsert{
		ID:          "github",
		DisplayName: "GitHub",
		Enabled:     true,
		Command:     "npx",
		Args:        []string{"-y", "@modelcontextprotocol/server-github"},
		Env:         map[string]string{"GITHUB_ORG": "honeycomb"},
		SecretEnv:   map[string]string{"GITHUB_TOKEN": "ghp_example"},
		SecretHeaders: map[string]string{
			"X-Api-Key": "key-example",
		},
		ClearSecretEnvKeys:    []string{"OLD_TOKEN"},
		ClearSecretHeaderKeys: []string{"X-Old-Key"},
		Exposure:              "deferred",
		Scopes:                []string{"global"},
		Delivery:              "stdio",
	})
	if err != nil {
		t.Fatalf("MCPUpsert() error = %v", err)
	}
	if upserted.ID != "github" || upserted.ToolCount != 0 || len(upserted.SecretEnvKeys) != 1 {
		t.Errorf("upserted = %+v, want the masked view the daemon stored", upserted)
	}
	var mcpParams map[string]any
	if err := json.Unmarshal(seen[MethodMCPUpsert], &mcpParams); err != nil {
		t.Fatalf("decode mcp upsert params error = %v", err)
	}
	if secret, ok := mcpParams["secretEnv"].(map[string]any); !ok || secret["GITHUB_TOKEN"] != "ghp_example" {
		t.Errorf("mcp upsert params = %s, want the secret the caller wrote", seen[MethodMCPUpsert])
	}
	if clear, ok := mcpParams["clearSecretEnvKeys"].([]any); !ok || len(clear) != 1 || clear[0] != "OLD_TOKEN" {
		t.Errorf("mcp upsert params = %s, want the cleared secret key", seen[MethodMCPUpsert])
	}
	if mcpParams["exposure"] != "deferred" || mcpParams["command"] != "npx" {
		t.Errorf("mcp upsert params = %s, want the exposure and command", seen[MethodMCPUpsert])
	}

	if err := api.MCPRemove(ctx, "github"); err != nil {
		t.Fatalf("MCPRemove() error = %v", err)
	}
	if !strings.Contains(string(seen[MethodMCPRemove]), `"id":"github"`) {
		t.Errorf("mcp remove params = %s, want the server id", seen[MethodMCPRemove])
	}

	tested, err := api.MCPTest(ctx, "github")
	if err != nil {
		t.Fatalf("MCPTest() error = %v", err)
	}
	if !tested.Healthy || tested.LatencyMs != 38 || tested.ToolCount != 2 || len(tested.Tools) != 2 {
		t.Errorf("mcp test = %+v, want a healthy server with two tools", tested)
	}
	if !strings.Contains(string(seen[MethodMCPTest]), `"id":"github"`) {
		t.Errorf("mcp test params = %s, want the server id", seen[MethodMCPTest])
	}

	skill, err := api.SkillUpsert(ctx, SkillUpsert{
		Name:        "release-notes",
		Description: "Write the release notes",
		Layer:       "canonical",
		Content:     "# Release notes",
		Triggers:    []string{"release"},
		Roles:       []string{"worker"},
	})
	if err != nil {
		t.Fatalf("SkillUpsert() error = %v", err)
	}
	if skill.Name != "release-notes" || !strings.Contains(skill.Content, "Write what shipped.") {
		t.Errorf("skill upsert = %+v, want the stored skill", skill)
	}
	if !strings.Contains(string(seen[MethodSkillUpsert]), `"name":"release-notes"`) ||
		!strings.Contains(string(seen[MethodSkillUpsert]), `"content":"# Release notes"`) {
		t.Errorf("skill upsert params = %s, want the name and body", seen[MethodSkillUpsert])
	}

	if err := api.SkillRemove(ctx, "release-notes"); err != nil {
		t.Fatalf("SkillRemove() error = %v", err)
	}
	if !strings.Contains(string(seen[MethodSkillRemove]), `"name":"release-notes"`) {
		t.Errorf("skill remove params = %s, want the skill name", seen[MethodSkillRemove])
	}

	sources, err := api.SkillSourcesSet(ctx, []SkillSourceConfig{
		{Path: "/skills", Enabled: true, Label: "canonical"},
		{Path: "/extra/skills", Enabled: false, Label: "extra"},
	})
	if err != nil {
		t.Fatalf("SkillSourcesSet() error = %v", err)
	}
	if len(sources) != 2 || sources[1].Path != "/extra/skills" || sources[1].Enabled {
		t.Errorf("skill sources = %+v, want the two stored folders", sources)
	}
	if !strings.Contains(string(seen[MethodSkillSourcesSet]), `"sources":[`) ||
		!strings.Contains(string(seen[MethodSkillSourcesSet]), `"label":"canonical"`) {
		t.Errorf("skill sources params = %s, want the source list", seen[MethodSkillSourcesSet])
	}

	sync, err := api.SkillSync(ctx, SkillSyncParams{AccountIDs: []string{"acct-1"}, Force: true})
	if err != nil {
		t.Fatalf("SkillSync() error = %v", err)
	}
	if len(sync) != 2 || sync[0].Status != SkillSyncStatusSynced || sync[1].Status != SkillSyncStatusConflict {
		t.Fatalf("skill sync = %+v, want one synced and one conflicting account", sync)
	}
	if sync[1].Mechanism != SkillSyncMechanismCopy || sync[1].Error == "" {
		t.Errorf("skill sync = %+v, want the copy fallback and its error", sync[1])
	}
	if !strings.Contains(string(seen[MethodSkillSync]), `"accountIds":["acct-1"]`) ||
		!strings.Contains(string(seen[MethodSkillSync]), `"force":true`) {
		t.Errorf("skill sync params = %s, want the selected account and force", seen[MethodSkillSync])
	}

	stored, err := api.CapabilityBindingsSet(ctx, CapabilityBindings{
		Global:   ScopeOverride{EnableMCP: []string{"github"}},
		Projects: map[string]ScopeOverride{"proj-a": {ReadOnlyMCP: []string{"github"}}},
	})
	if err != nil {
		t.Fatalf("CapabilityBindingsSet() error = %v", err)
	}
	if stored.Projects["proj-a"].ReadOnlyMCP[0] != "github" {
		t.Errorf("stored bindings = %+v, want the project override", stored)
	}
	if !strings.Contains(string(seen[MethodCapabilityBindingsSet]), `"global":{"enableMcp":["github"]}`) {
		t.Errorf("bindings params = %s, want the global layer", seen[MethodCapabilityBindingsSet])
	}

	preview, err := api.CapabilityImportPreview(ctx, CapabilityImportPreviewParams{
		Sources: []CapabilityImportSource{
			{Path: "/Users/someone/.claude.json", Format: "claude-json", Label: "claude"},
			{Path: "/Users/someone/.claude/skills", Format: "skill-dir", Label: "claude"},
		},
	})
	if err != nil {
		t.Fatalf("CapabilityImportPreview() error = %v", err)
	}
	if len(preview.MCP.Servers) != 2 || preview.MCP.Servers[0].Preview.Name != "github" {
		t.Fatalf("preview servers = %+v, want the masked github server and the docs server", preview.MCP.Servers)
	}
	candidate := preview.MCP.Servers[0].Preview
	if len(candidate.SecretEnvKeys) != 1 || candidate.SecretEnvKeys[0] != "GITHUB_TOKEN" {
		t.Errorf("preview secret keys = %v, want GITHUB_TOKEN", candidate.SecretEnvKeys)
	}
	if candidate.Env["GITHUB_TOKEN"] == "ghp_example" || candidate.Env["LOG_LEVEL"] != "info" {
		t.Errorf("preview env = %v, want the masked credential and the plain value", candidate.Env)
	}
	if candidate.Status != CapabilityImportStatusReady || candidate.Source.Pointer != "mcpServers.github" {
		t.Errorf("preview candidate = %+v, want a ready entry read from the claude file", candidate)
	}
	if preview.MCP.SourcesScanned != 2 || len(preview.MCP.Conflicts) != 1 || preview.MCP.Conflicts[0].Kind != "divergent" {
		t.Errorf("preview mcp = %+v, want two scanned sources and the divergent conflict", preview.MCP)
	}
	if len(preview.Skills.Skills) != 1 || preview.Skills.Skills[0].Name != "release-notes" {
		t.Errorf("preview skills = %+v, want the release-notes candidate", preview.Skills.Skills)
	}
	if preview.Skills.EntriesVisited != 12 || len(preview.Skills.Skipped) != 1 || len(preview.Skills.Conflicts) != 1 {
		t.Errorf("preview skill scan = %+v, want the visited count, the skipped path and the collision", preview.Skills)
	}
	if !strings.Contains(string(seen[MethodCapabilityImportPreview]), `"path":"/Users/someone/.claude.json"`) ||
		!strings.Contains(string(seen[MethodCapabilityImportPreview]), `"format":"claude-json"`) {
		t.Errorf("preview params = %s, want the source path and format", seen[MethodCapabilityImportPreview])
	}

	applied, err := api.CapabilityImportApply(ctx, CapabilityImportApplyParams{
		Sources: []CapabilityImportSource{
			{Path: "/Users/someone/.claude.json", Format: "claude-json", Label: "claude"},
			{Path: "/Users/someone/.claude/skills", Format: "skill-dir", Label: "claude"},
		},
		Selections: []CapabilityImportSelection{
			{Kind: CapabilityImportKindMCP, Name: "github", Source: "/Users/someone/.claude.json"},
			{Kind: CapabilityImportKindSkill, Name: "release-notes"},
		},
		OnConflict: CapabilityImportRename,
	})
	if err != nil {
		t.Fatalf("CapabilityImportApply() error = %v", err)
	}
	if len(applied.Imported) != 1 || applied.Imported[0].Name != "release-notes" || applied.Imported[0].Kind != CapabilityImportKindSkill {
		t.Errorf("applied = %+v, want the imported skill", applied)
	}
	if applied.Renamed["github"] != "github-2" || len(applied.Skipped) != 1 || len(applied.Overwritten) != 1 {
		t.Errorf("applied = %+v, want the renamed, skipped and overwritten candidates", applied)
	}
	if len(applied.Failed) != 1 || applied.Failed[0].Selection.Name != "pi" || applied.Failed[0].Error == "" {
		t.Errorf("applied failures = %+v, want the refused candidate", applied.Failed)
	}
	if !strings.Contains(string(seen[MethodCapabilityImportApply]), `"onConflict":"rename"`) ||
		!strings.Contains(string(seen[MethodCapabilityImportApply]), `"selections":[`) ||
		!strings.Contains(string(seen[MethodCapabilityImportApply]), `"kind":"skill"`) {
		t.Errorf("apply params = %s, want the selection and the conflict strategy", seen[MethodCapabilityImportApply])
	}
}

// TestClientCapabilityMethodsValidateParams fails unless every capability
// method refuses an input the daemon cannot act on.
func TestClientCapabilityMethodsValidateParams(t *testing.T) {
	api, seen := newCapabilityClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cases := []struct {
		name string
		call func() error
	}{
		{"mcp.upsert without an id", func() error {
			_, err := api.MCPUpsert(ctx, MCPServerUpsert{Command: "npx"})
			return err
		}},
		{"mcp.upsert without a command or a url", func() error {
			_, err := api.MCPUpsert(ctx, MCPServerUpsert{ID: "github"})
			return err
		}},
		{"mcp.remove without an id", func() error { return api.MCPRemove(ctx, "  ") }},
		{"mcp.test without an id", func() error {
			_, err := api.MCPTest(ctx, "")
			return err
		}},
		{"skill.get without a name", func() error {
			_, err := api.SkillGet(ctx, "")
			return err
		}},
		{"skill.upsert without a name", func() error {
			_, err := api.SkillUpsert(ctx, SkillUpsert{Content: "# body"})
			return err
		}},
		{"skill.remove without a name", func() error { return api.SkillRemove(ctx, "") }},
		{"skill.sources.set without a path", func() error {
			_, err := api.SkillSourcesSet(ctx, []SkillSourceConfig{{Path: "/skills"}, {Label: "extra"}})
			return err
		}},
		{"capability.import.preview without a source", func() error {
			_, err := api.CapabilityImportPreview(ctx, CapabilityImportPreviewParams{})
			return err
		}},
		{"capability.import.preview with a source without a path", func() error {
			_, err := api.CapabilityImportPreview(ctx, CapabilityImportPreviewParams{
				Sources: []CapabilityImportSource{{Format: "claude-json"}},
			})
			return err
		}},
		{"capability.import.apply without a source", func() error {
			_, err := api.CapabilityImportApply(ctx, CapabilityImportApplyParams{OnConflict: CapabilityImportSkip})
			return err
		}},
		{"capability.import.apply with an unknown strategy", func() error {
			_, err := api.CapabilityImportApply(ctx, CapabilityImportApplyParams{
				Sources:    []CapabilityImportSource{{Path: "/tmp/import"}},
				OnConflict: "merge",
			})
			return err
		}},
	}
	for _, tc := range cases {
		if err := tc.call(); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s error = %v, want ErrInvalidConfig", tc.name, err)
		}
	}
	if len(seen) != 0 {
		t.Errorf("the daemon saw %d calls, want none: an invalid call must not reach it", len(seen))
	}

	if _, err := api.SkillSourcesSet(ctx, nil); err != nil {
		t.Fatalf("SkillSourcesSet() with no folder error = %v, want an empty list", err)
	}
	if !strings.Contains(string(seen[MethodSkillSourcesSet]), `"sources":[]`) {
		t.Errorf("skill sources params = %s, want an empty list rather than null", seen[MethodSkillSourcesSet])
	}
}

// TestPairedDeviceMethodsCapabilityBoundary fails unless a paired device may
// read the capability picture and may never write it.
func TestPairedDeviceMethodsCapabilityBoundary(t *testing.T) {
	allowed := map[string]bool{}
	for _, method := range PairedDeviceMethods() {
		if allowed[method] {
			t.Errorf("PairedDeviceMethods() names %q twice", method)
		}
		allowed[method] = true
	}

	for _, method := range CapabilityReadOnlyMethods() {
		if !allowed[method] {
			t.Errorf("PairedDeviceMethods() = missing read-only method %q", method)
		}
	}
	for _, method := range CapabilityPrivilegedMethods() {
		if allowed[method] {
			t.Errorf("PairedDeviceMethods() = %q, want no privileged capability method", method)
		}
	}
}

// TestCapabilityContractConstants pins the wire strings of the capability
// control plane, so a rename fails here instead of on a device.
func TestCapabilityContractConstants(t *testing.T) {
	methods := map[string]string{
		"capability snapshot": MethodCapabilitySnapshot,
		"mcp list":            MethodMCPList,
		"skill list":          MethodSkillList,
		"skill get":           MethodSkillGet,
		"bindings get":        MethodCapabilityBindingsGet,
		"mcp upsert":          MethodMCPUpsert,
		"mcp remove":          MethodMCPRemove,
		"mcp test":            MethodMCPTest,
		"skill upsert":        MethodSkillUpsert,
		"skill remove":        MethodSkillRemove,
		"skill sources set":   MethodSkillSourcesSet,
		"skill sync":          MethodSkillSync,
		"bindings set":        MethodCapabilityBindingsSet,
		"capability preview":  MethodCapabilityImportPreview,
		"capability apply":    MethodCapabilityImportApply,
	}
	want := map[string]string{
		"capability snapshot": "capability.snapshot",
		"mcp list":            "mcp.list",
		"skill list":          "skill.list",
		"skill get":           "skill.get",
		"bindings get":        "capability.bindings.get",
		"mcp upsert":          "mcp.upsert",
		"mcp remove":          "mcp.remove",
		"mcp test":            "mcp.test",
		"skill upsert":        "skill.upsert",
		"skill remove":        "skill.remove",
		"skill sources set":   "skill.sources.set",
		"skill sync":          "skill.sync",
		"bindings set":        "capability.bindings.set",
		"capability preview":  "capability.import.preview",
		"capability apply":    "capability.import.apply",
	}
	for name, got := range methods {
		if got != want[name] {
			t.Errorf("method %s = %q, want %q", name, got, want[name])
		}
	}
	events := map[string]string{
		"mcp changed":     EventMCPChanged,
		"skill changed":   EventSkillChanged,
		"capability sync": EventCapabilitySyncUpdated,
	}
	wantEvents := map[string]string{
		"mcp changed":     "mcp.changed",
		"skill changed":   "skill.changed",
		"capability sync": "capability.sync.updated",
	}
	for name, got := range events {
		if got != wantEvents[name] {
			t.Errorf("event %s = %q, want %q", name, got, wantEvents[name])
		}
	}

	// Every capability method is either readable by a paired device or
	// privileged, and never both.
	read := map[string]bool{}
	for _, method := range CapabilityReadOnlyMethods() {
		read[method] = true
	}
	for _, method := range CapabilityPrivilegedMethods() {
		if read[method] {
			t.Errorf("method %q is both read-only and privileged", method)
		}
	}
	if len(read) != 5 || len(CapabilityPrivilegedMethods()) != 10 {
		t.Errorf("capability methods = %d read-only and %d privileged, want 5 and 10", len(read), len(CapabilityPrivilegedMethods()))
	}
}
