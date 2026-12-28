package daemonlink_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// capabilitySnapshotJSON is the answer of capability.snapshot as the daemon
// writes it: every secret is masked to a key name, so nothing in it can leak a
// credential to a window.
const capabilitySnapshotJSON = `{
  "servers": [{
    "id": "github",
    "displayName": "GitHub",
    "enabled": true,
    "command": "npx",
    "args": ["-y", "@modelcontextprotocol/server-github"],
    "env": {"LOG_LEVEL": "info"},
    "secretEnvKeys": ["GITHUB_TOKEN"],
    "readOnly": true,
    "exposure": "deferred",
    "scopes": ["global"],
    "delivery": "link",
    "health": "healthy",
    "toolCount": 12
  }],
  "skills": [{
    "name": "release-notes",
    "description": "Writes the release notes of a version.",
    "layer": "canonical",
    "path": "/skills/release-notes/SKILL.md",
    "bodyTokens": 420,
    "lazyLoad": true,
    "triggers": ["release"],
    "stackTags": ["go"],
    "roles": ["writer"]
  }],
  "skillSources": [{"path": "/skills", "enabled": true, "label": "canonical"}],
  "placementMode": "symlink",
  "protectCanonicalReadOnly": true,
  "bindings": {
    "global": {"disableMcp": ["filesystem"], "disableSkills": ["legacy"]},
    "agents": {"claude": {"enableMcp": ["github"]}},
    "accounts": {"acc-1": {"enableMcp": ["github"], "readOnlyMcp": ["github"], "disableSkills": ["release-notes"]}}
  },
  "accountSync": [{
    "accountId": "acc-1",
    "agent": "claude",
    "accountName": "Work",
    "status": "conflict",
    "mechanism": "symlink",
    "items": [{"skill": "release-notes", "target": "/acc/skills/release-notes", "status": "conflict", "mechanism": "symlink", "error": "the folder holds a file the daemon did not write"}],
    "error": ""
  }]
}`

// TestCapabilitySnapshotDecodesTheDaemonPicture checks that the snapshot of the
// capability control plane arrives whole: the masked MCP servers, the skill
// catalog, the four layers of scope overrides and the state of every account.
func TestCapabilitySnapshotDecodesTheDaemonPicture(t *testing.T) {
	var seen fakeRPC
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		seen = rpc
		if rpc.Method != daemonlink.MethodCapabilitySnapshot {
			t.Errorf("method = %q, want %q", rpc.Method, daemonlink.MethodCapabilitySnapshot)
		}
		return json.RawMessage(capabilitySnapshotJSON)
	})
	snapshot, err := link.CapabilitySnapshot(daemontestContext(t))
	if err != nil {
		t.Fatalf("CapabilitySnapshot: %v", err)
	}
	if len(snapshot.Servers) != 1 {
		t.Fatalf("servers = %d, want 1", len(snapshot.Servers))
	}
	server := snapshot.Servers[0]
	if server.ID != "github" || server.Transport() != daemonlink.MCPTransportStdio {
		t.Errorf("server = %+v, want the github stdio server", server)
	}
	if server.Health != daemonlink.MCPHealthHealthy || server.ToolCount != 12 {
		t.Errorf("health = %q tools = %d, want healthy and 12", server.Health, server.ToolCount)
	}
	if len(server.SecretEnvKeys) != 1 || server.SecretEnvKeys[0] != "GITHUB_TOKEN" {
		t.Errorf("secret env keys = %v, want the masked key name alone", server.SecretEnvKeys)
	}
	if _, leaked := server.Env["GITHUB_TOKEN"]; leaked {
		t.Errorf("a secret value reached the window: %v", server.Env)
	}
	if server.Exposure != daemonlink.MCPExposureDeferred || !server.ReadOnly {
		t.Errorf("exposure = %q readOnly = %v, want deferred and read-only", server.Exposure, server.ReadOnly)
	}
	if len(snapshot.Skills) != 1 || snapshot.Skills[0].Name != "release-notes" || !snapshot.Skills[0].LazyLoad {
		t.Errorf("skills = %+v, want the lazy loaded release-notes skill", snapshot.Skills)
	}
	if snapshot.PlacementMode != daemonlink.SkillSyncMechanismSymlink || !snapshot.ProtectCanonicalReadOnly {
		t.Errorf("placement = %q protect = %v, want symlink and read-only canonical", snapshot.PlacementMode, snapshot.ProtectCanonicalReadOnly)
	}
	account := snapshot.Bindings.Account("acc-1")
	if len(account.EnableMCP) != 1 || account.EnableMCP[0] != "github" || len(account.ReadOnlyMCP) != 1 {
		t.Errorf("account override = %+v, want github enabled and read-only", account)
	}
	if len(snapshot.Bindings.Global.DisableMCP) != 1 || snapshot.Bindings.Global.DisableMCP[0] != "filesystem" {
		t.Errorf("global override = %+v, want filesystem disabled", snapshot.Bindings.Global)
	}
	if len(snapshot.Bindings.Agents["claude"].EnableMCP) != 1 {
		t.Errorf("agent override = %+v, want github enabled for claude", snapshot.Bindings.Agents["claude"])
	}
	if len(snapshot.AccountSync) != 1 || snapshot.AccountSync[0].Status != daemonlink.SkillSyncStatusConflict {
		t.Errorf("account sync = %+v, want one conflicting account", snapshot.AccountSync)
	}
	if items := snapshot.AccountSync[0].Items; len(items) != 1 || items[0].Error == "" {
		t.Errorf("sync items = %+v, want the conflicting skill with its reason", items)
	}
	if seen.Method != daemonlink.MethodCapabilitySnapshot {
		t.Errorf("method = %q, want the snapshot read", seen.Method)
	}
}

// TestMCPUpsertSendsSecretsOnce checks that a secret the person types reaches
// the daemon in the upsert and that only the masked key name comes back.
func TestMCPUpsertSendsSecretsOnce(t *testing.T) {
	var sent daemonlink.MCPServerUpsert
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		if rpc.Method != daemonlink.MethodMCPUpsert {
			t.Errorf("method = %q, want %q", rpc.Method, daemonlink.MethodMCPUpsert)
		}
		if err := json.Unmarshal(rpc.Params, &sent); err != nil {
			t.Errorf("decode params: %v", err)
		}
		return json.RawMessage(`{
		  "id": "notion",
		  "enabled": true,
		  "url": "https://mcp.notion.example/mcp",
		  "secretHeaderKeys": ["Authorization"],
		  "exposure": "eager",
		  "toolCount": 4,
		  "health": "unknown"
		}`)
	})
	view, err := link.MCPUpsert(daemontestContext(t), daemonlink.MCPServerUpsert{
		ID:            "notion",
		Enabled:       true,
		URL:           "https://mcp.notion.example/mcp",
		Headers:       map[string]string{"Accept": "application/json"},
		SecretHeaders: map[string]string{"Authorization": "Bearer secret-value"},
		Exposure:      daemonlink.MCPExposureEager,
	})
	if err != nil {
		t.Fatalf("MCPUpsert: %v", err)
	}
	if sent.SecretHeaders["Authorization"] != "Bearer secret-value" {
		t.Errorf("secret headers sent = %v, want the typed secret", sent.SecretHeaders)
	}
	if view.Transport() != daemonlink.MCPTransportHTTP {
		t.Errorf("transport = %q, want http", view.Transport())
	}
	if len(view.SecretHeaderKeys) != 1 || view.SecretHeaderKeys[0] != "Authorization" {
		t.Errorf("secret header keys = %v, want the masked key name alone", view.SecretHeaderKeys)
	}
	if _, leaked := view.Headers["Authorization"]; leaked {
		t.Errorf("the secret value came back to the window: %v", view.Headers)
	}
}

// TestMCPRemoveAndTestNameTheirServer checks that removing and probing one MCP
// server send its id and that the probe reports its latency and tool count.
func TestMCPRemoveAndTestNameTheirServer(t *testing.T) {
	var methods []string
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		methods = append(methods, rpc.Method)
		var params map[string]string
		if err := json.Unmarshal(rpc.Params, &params); err != nil {
			t.Errorf("decode params of %s: %v", rpc.Method, err)
		}
		if params["id"] != "github" {
			t.Errorf("%s params = %v, want the github id", rpc.Method, params)
		}
		switch rpc.Method {
		case daemonlink.MethodMCPRemove:
			return json.RawMessage(`{"ok":true}`)
		case daemonlink.MethodMCPTest:
			return json.RawMessage(`{"id":"github","healthy":true,"latencyMs":38,"toolCount":2,"tools":["create_issue","list_issues"]}`)
		default:
			t.Errorf("unexpected method %q", rpc.Method)
			return nil
		}
	})
	ctx := daemontestContext(t)
	if err := link.MCPRemove(ctx, "github"); err != nil {
		t.Fatalf("MCPRemove: %v", err)
	}
	result, err := link.MCPTest(ctx, "github")
	if err != nil {
		t.Fatalf("MCPTest: %v", err)
	}
	if !result.Healthy || result.LatencyMs != 38 || result.ToolCount != 2 {
		t.Errorf("test result = %+v, want healthy after 38 ms with 2 tools", result)
	}
	if len(result.Tools) != 2 || result.Tools[0] != "create_issue" {
		t.Errorf("tools = %v, want the announced tool names", result.Tools)
	}
	if len(methods) != 2 {
		t.Errorf("methods = %v, want one remove and one test", methods)
	}
}

// TestSkillRPCsCarryTheirPayload checks the skill side of the control plane:
// the list filter, the upsert, the ordered source folders and the projection of
// the catalog onto the accounts.
func TestSkillRPCsCarryTheirPayload(t *testing.T) {
	sentSources := []daemonlink.SkillSourceConfig{}
	sentSync := daemonlink.SkillSyncParams{}
	sentUpsert := daemonlink.SkillUpsert{}
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		switch rpc.Method {
		case daemonlink.MethodSkillList:
			var params daemonlink.SkillListParams
			if err := json.Unmarshal(rpc.Params, &params); err != nil {
				t.Errorf("decode skill.list params: %v", err)
			}
			if params.Query != "release" || !params.IncludeDisabled {
				t.Errorf("skill.list params = %+v, want the query and the disabled skills", params)
			}
			return json.RawMessage(`[{"name":"release-notes","bodyTokens":420}]`)
		case daemonlink.MethodSkillUpsert:
			if err := json.Unmarshal(rpc.Params, &sentUpsert); err != nil {
				t.Errorf("decode skill.upsert params: %v", err)
			}
			return json.RawMessage(`{"name":"release-notes","content":"# Release notes","bodyTokens":12}`)
		case daemonlink.MethodSkillSourcesSet:
			var params daemonlink.SkillSourcesSet
			if err := json.Unmarshal(rpc.Params, &params); err != nil {
				t.Errorf("decode skill.sources.set params: %v", err)
			}
			sentSources = params.Sources
			return json.RawMessage(`[{"path":"/skills","enabled":true}]`)
		case daemonlink.MethodSkillSync:
			if err := json.Unmarshal(rpc.Params, &sentSync); err != nil {
				t.Errorf("decode skill.sync params: %v", err)
			}
			return json.RawMessage(`[{"accountId":"acc-1","status":"synced","mechanism":"copy","items":[{"skill":"release-notes","status":"synced","mechanism":"copy"}]}]`)
		case daemonlink.MethodSkillGet:
			return json.RawMessage(`{"name":"release-notes","content":"# Release notes","bodyTokens":12}`)
		case daemonlink.MethodSkillRemove:
			return json.RawMessage(`{"ok":true}`)
		default:
			t.Errorf("unexpected method %q", rpc.Method)
			return nil
		}
	})
	ctx := daemontestContext(t)
	skills, err := link.SkillList(ctx, daemonlink.SkillListParams{Query: "release", IncludeDisabled: true})
	if err != nil {
		t.Fatalf("SkillList: %v", err)
	}
	if len(skills) != 1 || skills[0].Name != "release-notes" {
		t.Errorf("skills = %+v, want the release-notes skill", skills)
	}
	detail, err := link.SkillUpsert(ctx, daemonlink.SkillUpsert{Name: "release-notes", Content: "# Release notes"})
	if err != nil {
		t.Fatalf("SkillUpsert: %v", err)
	}
	if detail.Content == "" || sentUpsert.Name != "release-notes" {
		t.Errorf("upsert sent %+v and got %+v, want the body both ways", sentUpsert, detail)
	}
	sources, err := link.SkillSourcesSet(ctx, []daemonlink.SkillSourceConfig{{Path: "/skills", Enabled: true}})
	if err != nil {
		t.Fatalf("SkillSourcesSet: %v", err)
	}
	if len(sources) != 1 || len(sentSources) != 1 || sentSources[0].Path != "/skills" {
		t.Errorf("sources sent = %+v, stored = %+v, want the one folder", sentSources, sources)
	}
	statuses, err := link.SkillSync(ctx, daemonlink.SkillSyncParams{AccountIDs: []string{"acc-1"}, Force: true})
	if err != nil {
		t.Fatalf("SkillSync: %v", err)
	}
	if !sentSync.Force || len(sentSync.AccountIDs) != 1 {
		t.Errorf("skill.sync params = %+v, want a forced sync of acc-1", sentSync)
	}
	if len(statuses) != 1 || statuses[0].Mechanism != daemonlink.SkillSyncMechanismCopy {
		t.Errorf("sync statuses = %+v, want one copied account", statuses)
	}
	if _, err := link.SkillGet(ctx, "release-notes"); err != nil {
		t.Fatalf("SkillGet: %v", err)
	}
	if err := link.SkillRemove(ctx, "release-notes"); err != nil {
		t.Fatalf("SkillRemove: %v", err)
	}
}

// TestCapabilityBindingsRoundTrip checks that the four layers of scope
// overrides travel to the daemon whole and come back as the stored set.
func TestCapabilityBindingsRoundTrip(t *testing.T) {
	var sent daemonlink.CapabilityBindings
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		switch rpc.Method {
		case daemonlink.MethodCapabilityBindingsSet:
			if err := json.Unmarshal(rpc.Params, &sent); err != nil {
				t.Errorf("decode bindings: %v", err)
			}
			return json.RawMessage(`{"global":{},"accounts":{"acc-1":{"disableMcp":["github"],"readOnlyMcp":["github"]}}}`)
		case daemonlink.MethodCapabilityBindingsGet:
			return json.RawMessage(`{"global":{"enableMcp":["notion"]}}`)
		default:
			t.Errorf("unexpected method %q", rpc.Method)
			return nil
		}
	})
	ctx := daemontestContext(t)
	bindings, err := link.CapabilityBindingsGet(ctx)
	if err != nil {
		t.Fatalf("CapabilityBindingsGet: %v", err)
	}
	if len(bindings.Global.EnableMCP) != 1 || bindings.Global.EnableMCP[0] != "notion" {
		t.Errorf("bindings = %+v, want notion enabled globally", bindings)
	}
	stored, err := link.CapabilityBindingsSet(ctx, daemonlink.CapabilityBindings{
		Accounts: map[string]daemonlink.ScopeOverride{"acc-1": {DisableMCP: []string{"github"}}},
	})
	if err != nil {
		t.Fatalf("CapabilityBindingsSet: %v", err)
	}
	if len(sent.Accounts["acc-1"].DisableMCP) != 1 {
		t.Errorf("sent bindings = %+v, want github disabled for acc-1", sent)
	}
	if got := stored.Account("acc-1"); len(got.ReadOnlyMCP) != 1 || got.ReadOnlyMCP[0] != "github" {
		t.Errorf("stored account override = %+v, want github read-only", got)
	}
	if got := stored.Account("acc-missing"); len(got.DisableMCP) != 0 || len(got.EnableMCP) != 0 {
		t.Errorf("missing account override = %+v, want the empty override", got)
	}
}

// TestCapabilityImportRoundTrip checks that a preview reports masked candidates
// and that an apply carries the ticked selections with the conflict strategy.
func TestCapabilityImportRoundTrip(t *testing.T) {
	var sent daemonlink.CapabilityImportApplyParams
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		switch rpc.Method {
		case daemonlink.MethodCapabilityImportPreview:
			return json.RawMessage(`{
			  "mcp": {
			    "servers": [{"preview": {"name": "github", "command": "npx", "args": ["-y", "server-github"], "secretEnvKeys": ["GITHUB_TOKEN"], "source": {"format": "claude-json", "path": "/home/person/.claude.json", "pointer": "mcpServers.github"}, "status": "ready"}}],
			    "conflicts": [{"kind": "duplicate-source", "subject": "github", "detail": "two sources declare github", "sources": []}],
			    "sourcesScanned": 1
			  },
			  "skills": {
			    "skills": [{"name": "release-notes", "path": "/other/skills/release-notes/SKILL.md", "root": "/other/skills", "source": {"format": "skill-dir", "path": "/other/skills"}, "status": "ready"}],
			    "rootsScanned": 1,
			    "entriesVisited": 3
			  }
			}`)
		case daemonlink.MethodCapabilityImportApply:
			if err := json.Unmarshal(rpc.Params, &sent); err != nil {
				t.Errorf("decode apply params: %v", err)
			}
			return json.RawMessage(`{"imported":[{"kind":"mcp","name":"github"}],"skipped":[{"kind":"skill","name":"release-notes"}],"failed":[{"selection":{"kind":"mcp","name":"broken"},"error":"the command is missing"}],"snapshot":{"servers":[]}}`)
		default:
			t.Errorf("unexpected method %q", rpc.Method)
			return nil
		}
	})
	ctx := daemontestContext(t)
	sources := []daemonlink.CapabilityImportSource{{Path: "/home/person/.claude.json"}, {Path: "/other/skills"}}
	preview, err := link.CapabilityImportPreview(ctx, sources)
	if err != nil {
		t.Fatalf("CapabilityImportPreview: %v", err)
	}
	if len(preview.MCP.Servers) != 1 || preview.MCP.Servers[0].Preview.Name != "github" {
		t.Errorf("mcp candidates = %+v, want the github server", preview.MCP.Servers)
	}
	if preview.MCP.Servers[0].Preview.Env != nil {
		t.Errorf("preview carries an env value: %v", preview.MCP.Servers[0].Preview.Env)
	}
	if len(preview.MCP.Servers[0].Preview.SecretEnvKeys) != 1 {
		t.Errorf("masked secret keys = %v, want the GITHUB_TOKEN key", preview.MCP.Servers[0].Preview.SecretEnvKeys)
	}
	if len(preview.MCP.Conflicts) != 1 || preview.MCP.Conflicts[0].Kind != "duplicate-source" {
		t.Errorf("conflicts = %+v, want the duplicate source warning", preview.MCP.Conflicts)
	}
	if len(preview.Skills.Skills) != 1 || preview.Skills.RootsScanned != 1 {
		t.Errorf("skill candidates = %+v, want one scanned root", preview.Skills)
	}
	result, err := link.CapabilityImportApply(ctx, daemonlink.CapabilityImportApplyParams{
		Sources:    sources,
		Selections: []daemonlink.CapabilityImportSelection{{Kind: daemonlink.CapabilityImportKindMCP, Name: "github", Source: "/home/person/.claude.json"}},
		OnConflict: daemonlink.CapabilityImportOverwrite,
	})
	if err != nil {
		t.Fatalf("CapabilityImportApply: %v", err)
	}
	if sent.OnConflict != daemonlink.CapabilityImportOverwrite || len(sent.Selections) != 1 {
		t.Errorf("apply params = %+v, want the one selection with the overwrite strategy", sent)
	}
	if len(result.Imported) != 1 || len(result.Skipped) != 1 || len(result.Failed) != 1 {
		t.Errorf("apply result = %+v, want one imported, one skipped and one failed", result)
	}
	if result.Snapshot == nil {
		t.Errorf("apply result carries no snapshot, want the picture after the apply")
	}
}

// TestCapabilityMethodsRejectIncompleteInput checks that the capability methods
// refuse a payload the daemon would have to guess at, before any request leaves
// the window.
func TestCapabilityMethodsRejectIncompleteInput(t *testing.T) {
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		t.Errorf("no request should leave the window for %q", rpc.Method)
		return nil
	})
	ctx := daemontestContext(t)
	cases := map[string]func() error{
		"mcp.upsert without id": func() error {
			_, err := link.MCPUpsert(ctx, daemonlink.MCPServerUpsert{Command: "npx"})
			return err
		},
		"mcp.upsert without transport": func() error {
			_, err := link.MCPUpsert(ctx, daemonlink.MCPServerUpsert{ID: "github"})
			return err
		},
		"mcp.remove without id": func() error { return link.MCPRemove(ctx, "  ") },
		"mcp.test without id": func() error {
			_, err := link.MCPTest(ctx, "")
			return err
		},
		"skill.get without name": func() error {
			_, err := link.SkillGet(ctx, "")
			return err
		},
		"skill.upsert without name": func() error {
			_, err := link.SkillUpsert(ctx, daemonlink.SkillUpsert{Content: "body"})
			return err
		},
		"skill.remove without name": func() error { return link.SkillRemove(ctx, "") },
		"skill.sources.set without path": func() error {
			_, err := link.SkillSourcesSet(ctx, []daemonlink.SkillSourceConfig{{Enabled: true}})
			return err
		},
		"import.preview without source": func() error {
			_, err := link.CapabilityImportPreview(ctx, nil)
			return err
		},
		"import.preview with an empty path": func() error {
			_, err := link.CapabilityImportPreview(ctx, []daemonlink.CapabilityImportSource{{Path: " "}})
			return err
		},
		"import.apply without source": func() error {
			_, err := link.CapabilityImportApply(ctx, daemonlink.CapabilityImportApplyParams{OnConflict: daemonlink.CapabilityImportSkip})
			return err
		},
		"import.apply with an unknown strategy": func() error {
			_, err := link.CapabilityImportApply(ctx, daemonlink.CapabilityImportApplyParams{
				Sources:    []daemonlink.CapabilityImportSource{{Path: "/skills"}},
				OnConflict: "merge",
			})
			return err
		},
	}
	for name, run := range cases {
		name, run := name, run
		t.Run(name, func(t *testing.T) {
			if err := run(); err == nil {
				t.Errorf("%s should be refused before the request leaves", name)
			}
		})
	}
}

// TestCapabilityEventsAreRecognized checks that the three events the daemon
// publishes for MCP servers, skills and the projection onto an account are the
// ones a window reads the capability picture again for, and that no other event
// asks for it.
func TestCapabilityEventsAreRecognized(t *testing.T) {
	for _, event := range []string{
		daemonlink.EventMCPChanged,
		daemonlink.EventSkillChanged,
		daemonlink.EventCapabilitySyncUpdated,
	} {
		if !daemonlink.IsCapabilityEvent(event) {
			t.Errorf("IsCapabilityEvent(%q) = false, want true", event)
		}
	}
	for _, event := range []string{"", "session.message", "theme.changed", "mcp", "mcp.changed.extra"} {
		if daemonlink.IsCapabilityEvent(event) {
			t.Errorf("IsCapabilityEvent(%q) = true, want false", event)
		}
	}
	if daemonlink.EventMCPChanged == daemonlink.EventSkillChanged ||
		daemonlink.EventSkillChanged == daemonlink.EventCapabilitySyncUpdated {
		t.Errorf("the capability events must stay distinct: %q %q %q",
			daemonlink.EventMCPChanged, daemonlink.EventSkillChanged, daemonlink.EventCapabilitySyncUpdated)
	}
}

// TestCapabilityExposureAndTransportLists checks that the panels and the daemon
// agree on the values they offer and accept.
func TestCapabilityExposureAndTransportLists(t *testing.T) {
	exposures := daemonlink.MCPExposureValues()
	if strings.Join(exposures, ",") != "auto,eager,deferred" {
		t.Errorf("exposure values = %v, want auto, eager and deferred", exposures)
	}
	transports := daemonlink.MCPTransports()
	if strings.Join(transports, ",") != "stdio,http" {
		t.Errorf("transports = %v, want stdio and http", transports)
	}
	strategies := daemonlink.CapabilityImportStrategies()
	if strings.Join(strategies, ",") != "skip,rename,overwrite" {
		t.Errorf("strategies = %v, want skip, rename and overwrite", strategies)
	}
}
