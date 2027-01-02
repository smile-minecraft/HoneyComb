package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// e2eSecretValue is the credential the end-to-end tests store and then hunt
// for in everything a command prints. It is a made up value, not a credential
// of anybody.
const e2eSecretValue = "credential-xyzzy-42"

// capabilityGateway serves the capability methods of honeycombd from memory
// over a real unix socket, so the CLI drives the real SDK client of the
// workspace without starting a daemon process.
type capabilityGateway struct {
	servers  []client.ManagedMCPServerView
	skills   []client.SkillDetail
	bindings client.CapabilityBindings
}

// startCapabilityGateway serves the capability surface on a temporary socket.
func startCapabilityGateway(t *testing.T) (string, *capabilityGateway) {
	t.Helper()
	state := &capabilityGateway{}
	server, err := gateway.NewServer(gateway.ServerConfig{
		Events:     gateway.NewMemoryEventSource(),
		Pairing:    gateway.NewPairingManager(),
		ReadModels: gateway.NewReadModelStore(),
	})
	if err != nil {
		t.Fatalf("gateway.NewServer() error = %v", err)
	}
	methods := map[string]gateway.RPCHandlerFunc{
		client.MethodMCPList:                 state.handleMCPList,
		client.MethodMCPUpsert:               state.handleMCPUpsert,
		client.MethodMCPRemove:               state.handleMCPRemove,
		client.MethodMCPTest:                 state.handleMCPTest,
		client.MethodSkillList:               state.handleSkillList,
		client.MethodSkillUpsert:             state.handleSkillUpsert,
		client.MethodSkillRemove:             state.handleSkillRemove,
		client.MethodSkillSync:               state.handleSkillSync,
		client.MethodCapabilityBindingsGet:   state.handleBindingsGet,
		client.MethodCapabilityBindingsSet:   state.handleBindingsSet,
		client.MethodCapabilityImportPreview: state.handleImportPreview,
		client.MethodCapabilityImportApply:   state.handleImportApply,
	}
	for name, handler := range methods {
		if err := server.RegisterMethod(name, handler); err != nil {
			t.Fatalf("RegisterMethod(%s) error = %v", name, err)
		}
	}
	socket := testSocketPath(t)
	listener, err := gateway.ListenLocal(gateway.ListenConfig{Addr: "unix://" + socket})
	if err != nil {
		t.Fatalf("gateway.ListenLocal() error = %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() { _ = server.Serve(listener) }()
	return socket, state
}

// handleMCPList answers mcp.list.
func (g *capabilityGateway) handleMCPList(context.Context, json.RawMessage) (any, error) {
	return g.servers, nil
}

// handleMCPUpsert answers mcp.upsert the way the daemon does: the secret values
// go into the store and the view names their keys alone.
func (g *capabilityGateway) handleMCPUpsert(_ context.Context, params json.RawMessage) (any, error) {
	var server client.MCPServerUpsert
	if err := json.Unmarshal(params, &server); err != nil {
		return nil, err
	}
	view := client.ManagedMCPServerView{
		ID:          server.ID,
		DisplayName: server.DisplayName,
		Enabled:     server.Enabled,
		Command:     server.Command,
		Args:        server.Args,
		URL:         server.URL,
		Env:         server.Env,
		Headers:     server.Headers,
		ReadOnly:    server.ReadOnly,
		Exposure:    server.Exposure,
		Scopes:      server.Scopes,
		Health:      client.MCPHealthUnknown,
	}
	for key := range server.SecretEnv {
		view.SecretEnvKeys = append(view.SecretEnvKeys, key)
	}
	for key := range server.SecretHeaders {
		view.SecretHeaderKeys = append(view.SecretHeaderKeys, key)
	}
	sort.Strings(view.SecretEnvKeys)
	sort.Strings(view.SecretHeaderKeys)
	replaced := false
	for i := range g.servers {
		if g.servers[i].ID == view.ID {
			g.servers[i] = view
			replaced = true
		}
	}
	if !replaced {
		g.servers = append(g.servers, view)
	}
	return view, nil
}

// handleMCPRemove answers mcp.remove.
func (g *capabilityGateway) handleMCPRemove(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	kept := make([]client.ManagedMCPServerView, 0, len(g.servers))
	for _, server := range g.servers {
		if server.ID != p.ID {
			kept = append(kept, server)
		}
	}
	g.servers = kept
	return map[string]any{"ok": true}, nil
}

// handleMCPTest answers mcp.test.
func (g *capabilityGateway) handleMCPTest(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	for _, server := range g.servers {
		if server.ID == p.ID {
			return client.MCPTestResult{
				ID:        p.ID,
				Healthy:   true,
				LatencyMs: 7,
				ToolCount: 1,
				Tools:     []string{"search"},
			}, nil
		}
	}
	return nil, &client.RPCError{Code: -32004, Message: "mcp server is not managed here"}
}

// handleSkillList answers skill.list.
func (g *capabilityGateway) handleSkillList(_ context.Context, params json.RawMessage) (any, error) {
	var filter client.SkillListParams
	if err := json.Unmarshal(params, &filter); err != nil {
		return nil, err
	}
	out := make([]client.SkillSummary, 0, len(g.skills))
	for _, skill := range g.skills {
		if skill.Disabled && !filter.IncludeDisabled {
			continue
		}
		if filter.Layer != "" && skill.Layer != filter.Layer {
			continue
		}
		out = append(out, skill.SkillSummary)
	}
	return out, nil
}

// handleSkillUpsert answers skill.upsert.
func (g *capabilityGateway) handleSkillUpsert(_ context.Context, params json.RawMessage) (any, error) {
	var skill client.SkillUpsert
	if err := json.Unmarshal(params, &skill); err != nil {
		return nil, err
	}
	detail := client.SkillDetail{
		SkillSummary: client.SkillSummary{
			Name:        skill.Name,
			Description: skill.Description,
			Layer:       "canonical",
			BodyTokens:  int64(len(skill.Content) / 4),
			Disabled:    skill.Disabled,
			Triggers:    skill.Triggers,
			StackTags:   skill.StackTags,
			Roles:       skill.Roles,
		},
		Content: skill.Content,
	}
	replaced := false
	for i := range g.skills {
		if g.skills[i].Name == detail.Name {
			g.skills[i] = detail
			replaced = true
		}
	}
	if !replaced {
		g.skills = append(g.skills, detail)
	}
	return detail, nil
}

// handleSkillRemove answers skill.remove.
func (g *capabilityGateway) handleSkillRemove(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	kept := make([]client.SkillDetail, 0, len(g.skills))
	for _, skill := range g.skills {
		if skill.Name != p.Name {
			kept = append(kept, skill)
		}
	}
	g.skills = kept
	return map[string]any{"ok": true}, nil
}

// handleSkillSync answers skill.sync.
func (g *capabilityGateway) handleSkillSync(_ context.Context, params json.RawMessage) (any, error) {
	var p client.SkillSyncParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	if len(p.AccountIDs) == 0 {
		return []client.SkillSyncAccountStatus{}, nil
	}
	items := make([]client.SkillSyncItemStatus, 0, len(g.skills))
	for _, skill := range g.skills {
		items = append(items, client.SkillSyncItemStatus{
			Skill:     skill.Name,
			Status:    client.SkillSyncStatusSynced,
			Mechanism: client.SkillSyncMechanismSymlink,
			Target:    filepath.Join("/tmp", "accounts", p.AccountIDs[0], "skills", skill.Name),
		})
	}
	return []client.SkillSyncAccountStatus{{
		AccountID:   p.AccountIDs[0],
		Agent:       "claude",
		AccountName: "Work",
		Status:      client.SkillSyncStatusSynced,
		Mechanism:   client.SkillSyncMechanismSymlink,
		Items:       items,
	}}, nil
}

// handleBindingsGet answers capability.bindings.get.
func (g *capabilityGateway) handleBindingsGet(context.Context, json.RawMessage) (any, error) {
	return g.bindings, nil
}

// handleBindingsSet answers capability.bindings.set.
func (g *capabilityGateway) handleBindingsSet(_ context.Context, params json.RawMessage) (any, error) {
	var bindings client.CapabilityBindings
	if err := json.Unmarshal(params, &bindings); err != nil {
		return nil, err
	}
	g.bindings = bindings
	return g.bindings, nil
}

// handleImportPreview answers capability.import.preview with the masked view
// the daemon builds: the key is named and its value is a placeholder.
func (g *capabilityGateway) handleImportPreview(_ context.Context, params json.RawMessage) (any, error) {
	var p client.CapabilityImportPreviewParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	source := client.CapabilityImportSourceRef{Format: "claude-json", Path: p.Sources[0].Path}
	return client.CapabilityImportPreviewResult{
		MCP: client.CapabilityImportMCPResult{
			SourcesScanned: len(p.Sources),
			Servers: []client.CapabilityImportMCPServerCandidate{{Preview: client.CapabilityImportMCPServer{
				Name:          "github",
				Command:       "npx",
				Args:          []string{"-y", "server-github"},
				Env:           map[string]string{"GITHUB_TOKEN": "***"},
				SecretEnvKeys: []string{"GITHUB_TOKEN"},
				Status:        client.CapabilityImportStatusReady,
				Source:        source,
			}}},
		},
		Skills: client.CapabilityImportSkillResult{RootsScanned: len(p.Sources)},
	}, nil
}

// handleImportApply answers capability.import.apply.
func (g *capabilityGateway) handleImportApply(_ context.Context, params json.RawMessage) (any, error) {
	var p client.CapabilityImportApplyParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	selection := client.CapabilityImportSelection{Kind: client.CapabilityImportKindMCP, Name: "github"}
	g.servers = append(g.servers, client.ManagedMCPServerView{
		ID:            selection.Name,
		Enabled:       true,
		Command:       "npx",
		SecretEnvKeys: []string{"GITHUB_TOKEN"},
		Health:        client.MCPHealthUnknown,
	})
	if len(p.Sources) == 0 {
		return nil, &client.RPCError{Code: -32602, Message: "sources is required"}
	}
	return client.CapabilityImportApplyResult{
		Imported: []client.CapabilityImportSelection{selection},
		Snapshot: &client.CapabilitySnapshot{
			Servers: g.servers,
		},
	}, nil
}

// newSocketCLI builds a CLI that dials the real SDK client on one socket. Its
// data directory is a temporary one, so no command can resolve a path inside
// the home directory of the person running the test.
func newSocketCLI(t *testing.T, socket string) (*cli, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	dataDir := t.TempDir()
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	c := &cli{
		stdout: stdout,
		stderr: stderr,
		dial:   dialDaemon,
		lookupEnv: func(key string) string {
			if key == dataDirEnv {
				return dataDir
			}
			return ""
		},
		now:        func() time.Time { return timeFixture },
		timeout:    defaultTimeout,
		findDaemon: func() (string, error) { return "/opt/honeycomb/bin/honeycombd", nil },
		probe:      daemonAnswers,
	}
	return c, stdout, stderr
}

// TestCapabilityCommandsOverARealGatewaySocket drives the real SDK client of
// the workspace against a real JSON-RPC gateway on a temporary unix socket.
func TestCapabilityCommandsOverARealGatewaySocket(t *testing.T) {
	socket, _ := startCapabilityGateway(t)
	c, stdout, stderr := newSocketCLI(t, socket)

	run := func(args ...string) string {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		if code := c.run(append(args, "--socket", socket)); code != exitOK {
			t.Fatalf("run(%v) = %d, want 0\nstdout: %s\nstderr: %s", args, code, stdout.String(), stderr.String())
		}
		if strings.Contains(stdout.String(), e2eSecretValue) || strings.Contains(stderr.String(), e2eSecretValue) {
			t.Fatalf("output of %v = %q / %q, want no credential value", args, stdout.String(), stderr.String())
		}
		return stdout.String()
	}

	added := run("mcp", "add", "github", "--display-name", "GitHub", "--command", "npx",
		"--arg", "-y", "--arg", "server-github", "--secret-env", "GITHUB_TOKEN="+e2eSecretValue,
		"--exposure", "deferred")
	for _, want := range []string{"saved mcp server github", "GitHub", "stdio", "deferred", "GITHUB_TOKEN"} {
		if !strings.Contains(added, want) {
			t.Fatalf("mcp add stdout = %q, want it to hold %q", added, want)
		}
	}

	listed := run("mcp", "list")
	for _, want := range []string{"ID", "github", "GitHub", "stdio", "deferred", "GITHUB_TOKEN"} {
		if !strings.Contains(listed, want) {
			t.Fatalf("mcp list stdout = %q, want it to hold %q", listed, want)
		}
	}

	probed := run("mcp", "test", "github")
	for _, want := range []string{"server   github", "healthy  true", "latency  7ms", "tools    1", "tool     search"} {
		if !strings.Contains(probed, want) {
			t.Fatalf("mcp test stdout = %q, want it to hold %q", probed, want)
		}
	}

	if removed := run("mcp", "remove", "github"); !strings.Contains(removed, "removed mcp server github") {
		t.Fatalf("mcp remove stdout = %q, want the removed server", removed)
	}
	if empty := run("mcp", "list"); !strings.Contains(empty, "no managed mcp servers") {
		t.Fatalf("mcp list stdout = %q, want the empty registry", empty)
	}

	saved := run("skill", "add", "demo", "--content", "# Demo\n", "--description", "A demo skill",
		"--trigger", "when a demo runs", "--role", protocol.RunRoleWorker)
	for _, want := range []string{"saved skill demo", "A demo skill", "when a demo runs", protocol.RunRoleWorker} {
		if !strings.Contains(saved, want) {
			t.Fatalf("skill add stdout = %q, want it to hold %q", saved, want)
		}
	}
	if catalog := run("skill", "list"); !strings.Contains(catalog, "demo") || !strings.Contains(catalog, "A demo skill") {
		t.Fatalf("skill list stdout = %q, want the stored skill", catalog)
	}
	if synced := run("skill", "sync", "--account", "acct-1"); !strings.Contains(synced, "Synced") || !strings.Contains(synced, "symlink") {
		t.Fatalf("skill sync stdout = %q, want the projection of the account", synced)
	}
	if quiet := run("skill", "sync"); !strings.Contains(quiet, "no isolated accounts to sync") {
		t.Fatalf("skill sync stdout = %q, want the empty account notice", quiet)
	}
	if removed := run("skill", "remove", "demo"); !strings.Contains(removed, "removed skill demo") {
		t.Fatalf("skill remove stdout = %q, want the removed skill", removed)
	}

	run("capability", "bind", "--scope", "global", "--enable-mcp", "github", "--exposure", "eager")
	if bindings := run("capability", "bindings"); !strings.Contains(bindings, "global") || !strings.Contains(bindings, "eager") {
		t.Fatalf("capability bindings stdout = %q, want the stored global layer", bindings)
	}

	config := filepath.Join(t.TempDir(), "claude.json")
	if err := os.WriteFile(config, []byte(`{"mcpServers":{}}`), 0o600); err != nil {
		t.Fatalf("write the import source: %v", err)
	}
	preview := run("capability", "import", "--source", config+":claude-json", "--dry-run")
	for _, want := range []string{"mcp servers 1", "github", "GITHUB_TOKEN", "dry run: nothing was stored"} {
		if !strings.Contains(preview, want) {
			t.Fatalf("capability import --dry-run stdout = %q, want it to hold %q", preview, want)
		}
	}
	applied := run("capability", "import", "--source", config+":claude-json", "--yes")
	for _, want := range []string{"imported    1", "mcp github", "capabilities 1 mcp server(s)"} {
		if !strings.Contains(applied, want) {
			t.Fatalf("capability import stdout = %q, want it to hold %q", applied, want)
		}
	}
	if listed := run("mcp", "list"); !strings.Contains(listed, "github") {
		t.Fatalf("mcp list stdout = %q, want the imported server", listed)
	}
}

// TestCapabilityCommandsAgainstRealHoneycombd drives the built hc binary
// against a real honeycombd process: it stores a server with a credential,
// reads it back masked, writes a skill, binds a scope and imports a foreign
// configuration, all inside a temporary data directory.
func TestCapabilityCommandsAgainstRealHoneycombd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds binaries and starts a real daemon")
	}
	hcBin, daemonBin := buildHCBinaries(t)
	dataDir := t.TempDir()
	socketDir, err := os.MkdirTemp("", "hccap-")
	if err != nil {
		t.Fatalf("create the socket directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	socketPath := filepath.Join(socketDir, "honeycombd.sock")
	startRealDaemon(t, daemonBin, dataDir, socketPath, nil)

	mustNotLeak := func(t *testing.T, label, stdout, stderr string) {
		t.Helper()
		if strings.Contains(stdout, e2eSecretValue) || strings.Contains(stderr, e2eSecretValue) {
			t.Fatalf("%s printed the credential: stdout %q, stderr %q", label, stdout, stderr)
		}
	}

	t.Run("mcp", func(t *testing.T) {
		stdout, stderr, code := runHC(t, hcBin, socketPath, "mcp", "add", "demo",
			"--command", "/nonexistent/hc-e2e-mcp", "--arg", "stdio",
			"--secret-env", "DEMO_TOKEN="+e2eSecretValue, "--exposure", "deferred", "--disabled")
		mustNotLeak(t, "hc mcp add", stdout, stderr)
		if code != exitOK {
			t.Fatalf("hc mcp add exit = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		for _, want := range []string{"saved mcp server demo", "DEMO_TOKEN", "deferred", "enabled    no"} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("hc mcp add stdout = %q, want it to hold %q", stdout, want)
			}
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "mcp", "list", "--json")
		mustNotLeak(t, "hc mcp list --json", stdout, stderr)
		if code != exitOK {
			t.Fatalf("hc mcp list exit = %d, want 0\nstderr: %s", code, stderr)
		}
		var servers []client.ManagedMCPServerView
		if err := json.Unmarshal([]byte(stdout), &servers); err != nil {
			t.Fatalf("decode mcp list: %v\nstdout: %s", err, stdout)
		}
		if len(servers) != 1 {
			t.Fatalf("mcp list returned %d servers, want 1: %+v", len(servers), servers)
		}
		if servers[0].ID != "demo" || servers[0].Enabled {
			t.Fatalf("mcp list server = %+v, want a stored server that is turned off", servers[0])
		}
		if len(servers[0].SecretEnvKeys) != 1 || servers[0].SecretEnvKeys[0] != "DEMO_TOKEN" {
			t.Fatalf("secretEnvKeys = %v, want the key of the stored credential", servers[0].SecretEnvKeys)
		}
		if servers[0].Exposure != "deferred" {
			t.Fatalf("exposure = %q, want deferred", servers[0].Exposure)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "mcp", "list")
		mustNotLeak(t, "hc mcp list", stdout, stderr)
		if code != exitOK {
			t.Fatalf("hc mcp list text exit = %d, want 0\nstderr: %s", code, stderr)
		}
		for _, want := range []string{"demo", "stdio", "deferred", "DEMO_TOKEN"} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("hc mcp list stdout = %q, want it to hold %q", stdout, want)
			}
		}

		// The document the daemon wrote names the key of the credential and
		// never its value.
		raw, err := os.ReadFile(filepath.Join(dataDir, "capabilities.json"))
		if err != nil {
			t.Fatalf("read the capability document: %v", err)
		}
		if strings.Contains(string(raw), e2eSecretValue) {
			t.Fatalf("capabilities.json = %s, want no credential value", raw)
		}
		if !strings.Contains(string(raw), "DEMO_TOKEN") {
			t.Fatalf("capabilities.json = %s, want the key of the stored credential", raw)
		}

		// A server this computer does not manage is a described failure.
		stdout, stderr, code = runHC(t, hcBin, socketPath, "mcp", "test", "ghost")
		if code != exitError {
			t.Fatalf("hc mcp test ghost exit = %d, want 1\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		if !strings.Contains(stderr, "probe mcp server ghost") {
			t.Fatalf("hc mcp test stderr = %q, want a described failure", stderr)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "mcp", "remove", "demo")
		if code != exitOK || !strings.Contains(stdout, "removed mcp server demo") {
			t.Fatalf("hc mcp remove exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
		}
		stdout, stderr, code = runHC(t, hcBin, socketPath, "mcp", "list")
		if code != exitOK || !strings.Contains(stdout, "no managed mcp servers") {
			t.Fatalf("hc mcp list after remove exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
		}
	})

	t.Run("skill", func(t *testing.T) {
		stdout, stderr, code := runHC(t, hcBin, socketPath, "skill", "add", "demo",
			"--content", "# Demo\n\nUse the demo when a demo is asked for.\n",
			"--description", "A demo skill", "--trigger", "when a demo runs", "--role", protocol.RunRoleWorker)
		if code != exitOK {
			t.Fatalf("hc skill add exit = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		if !strings.Contains(stdout, "saved skill demo") {
			t.Fatalf("hc skill add stdout = %q, want the saved skill", stdout)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "skill", "list", "--json")
		if code != exitOK {
			t.Fatalf("hc skill list exit = %d, want 0\nstderr: %s", code, stderr)
		}
		var skills []client.SkillSummary
		if err := json.Unmarshal([]byte(stdout), &skills); err != nil {
			t.Fatalf("decode skill list: %v\nstdout: %s", err, stdout)
		}
		var foundDemo *client.SkillSummary
		var builtinCount int
		for i := range skills {
			if skills[i].Name == "demo" {
				foundDemo = &skills[i]
			}
			if skills[i].Layer == "builtin" {
				builtinCount++
			}
		}
		if foundDemo == nil || builtinCount == 0 {
			t.Fatalf("skill list = %+v, want stored demo skill and builtin skills", skills)
		}
		if foundDemo.Description != "A demo skill" {
			t.Fatalf("skill description = %q, want the stored description", foundDemo.Description)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "skill", "list", "--role", protocol.RunRoleWorker)
		if code != exitOK || !strings.Contains(stdout, "demo") {
			t.Fatalf("hc skill list --role exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "skill", "sync")
		if code != exitOK {
			t.Fatalf("hc skill sync exit = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		if !strings.Contains(stdout, "no isolated accounts to sync") {
			t.Fatalf("hc skill sync stdout = %q, want the empty account notice", stdout)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "skill", "remove", "demo")
		if code != exitOK || !strings.Contains(stdout, "removed skill demo") {
			t.Fatalf("hc skill remove exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
		}
		stdout, stderr, code = runHC(t, hcBin, socketPath, "skill", "list")
		if code != exitOK || strings.Contains(stdout, "\ndemo ") || strings.HasPrefix(stdout, "demo ") || !strings.Contains(stdout, "honeycomb-lead-protocol") {
			t.Fatalf("hc skill list after remove exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
		}
	})

	t.Run("capability", func(t *testing.T) {
		stdout, stderr, code := runHC(t, hcBin, socketPath, "mcp", "add", "bound",
			"--command", "/nonexistent/hc-e2e-mcp", "--disabled")
		if code != exitOK {
			t.Fatalf("hc mcp add bound exit = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "capability", "bind",
			"--scope", "global", "--disable-mcp", "bound", "--readonly-mcp", "bound",
			"--enable-skill", "demo")
		if code != exitOK {
			t.Fatalf("hc capability bind exit = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		if !strings.Contains(stdout, "bound    global") || !strings.Contains(stdout, "disable mcp") {
			t.Fatalf("hc capability bind stdout = %q, want the stored override", stdout)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "capability", "bindings", "--json")
		if code != exitOK {
			t.Fatalf("hc capability bindings exit = %d, want 0\nstderr: %s", code, stderr)
		}
		var bindings client.CapabilityBindings
		if err := json.Unmarshal([]byte(stdout), &bindings); err != nil {
			t.Fatalf("decode capability bindings: %v\nstdout: %s", err, stdout)
		}
		if len(bindings.Global.DisableMCP) != 1 || bindings.Global.DisableMCP[0] != "bound" {
			t.Fatalf("global = %+v, want the server bound as disabled", bindings.Global)
		}
		if len(bindings.Global.ReadOnlyMCP) != 1 || bindings.Global.ReadOnlyMCP[0] != "bound" {
			t.Fatalf("global = %+v, want the server bound read-only", bindings.Global)
		}

		source := filepath.Join(t.TempDir(), "claude.json")
		document := `{"mcpServers":{"e2e-imported":{"command":"/nonexistent/hc-e2e-imported","args":["stdio"],"env":{"IMPORT_TOKEN":"` + e2eSecretValue + `"}}}}`
		if err := os.WriteFile(source, []byte(document), 0o600); err != nil {
			t.Fatalf("write the import source: %v", err)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "capability", "import",
			"--source", source+":claude-json", "--dry-run")
		mustNotLeak(t, "hc capability import --dry-run", stdout, stderr)
		if code != exitOK {
			t.Fatalf("hc capability import --dry-run exit = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		for _, want := range []string{"imported", "IMPORT_TOKEN", "dry run: nothing was stored"} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("hc capability import --dry-run stdout = %q, want it to hold %q", stdout, want)
			}
		}
		stdout, _, _ = runHC(t, hcBin, socketPath, "mcp", "list", "--json")
		if strings.Contains(stdout, "e2e-imported") {
			t.Fatalf("mcp list = %q, want a dry run to store nothing", stdout)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "capability", "import", "--source", source+":claude-json", "--yes")
		mustNotLeak(t, "hc capability import", stdout, stderr)
		if code != exitOK {
			t.Fatalf("hc capability import exit = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		if !strings.Contains(stdout, "imported    1") || !strings.Contains(stdout, "mcp e2e-imported") {
			t.Fatalf("hc capability import stdout = %q, want the imported candidate", stdout)
		}

		stdout, stderr, code = runHC(t, hcBin, socketPath, "mcp", "list")
		mustNotLeak(t, "hc mcp list after import", stdout, stderr)
		if code != exitOK {
			t.Fatalf("hc mcp list after import exit = %d, want 0\nstderr: %s", code, stderr)
		}
		if !strings.Contains(stdout, "e2e-imported") || !strings.Contains(stdout, "IMPORT_TOKEN") {
			t.Fatalf("hc mcp list stdout = %q, want the imported server with the key of its credential", stdout)
		}

		raw, err := os.ReadFile(filepath.Join(dataDir, "capabilities.json"))
		if err != nil {
			t.Fatalf("read the capability document: %v", err)
		}
		if strings.Contains(string(raw), e2eSecretValue) {
			t.Fatalf("capabilities.json = %s, want no credential value", raw)
		}
	})
}
