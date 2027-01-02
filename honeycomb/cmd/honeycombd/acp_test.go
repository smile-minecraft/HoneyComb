package main

import (
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// standardACPProviders are the provider ids honeycombd declares out of the box.
var standardACPProviders = []string{
	"amp", "antigravity", "claude", "codex", "omp", "openclaw", "opencode", "pi", "workbee",
}

// TestACPEveryCatalogAgentIsOneTheDaemonCanStart pins the agreement of the agent
// catalog and the capability matrix: an agent the list offers is an agent a
// session and a bot may name, it runs the command the catalog states, and the
// daemon promises no capability for it that the catalog does not state.
func TestACPEveryCatalogAgentIsOneTheDaemonCanStart(t *testing.T) {
	started := startTestDaemon(t, nil)
	state := started.daemon.acp
	for _, entry := range state.registry.Entries() {
		caps, err := state.matrix.Lookup(entry.ID)
		if err != nil {
			t.Fatalf("catalog agent %q is not a provider of this daemon: %v", entry.ID, err)
		}
		if caps.Command != entry.Command || !slices.Equal(caps.Args, entry.Args) {
			t.Errorf("provider %q runs %q %v, want the command of its catalog entry %q %v",
				entry.ID, caps.Command, caps.Args, entry.Command, entry.Args)
		}
		if _, standard := state.standard[entry.ID]; standard {
			continue
		}
		if caps.SupportsSessionLoad || caps.SupportsDynamicMCP || caps.SupportsModelSelection || caps.SupportsThoughtLevel {
			t.Errorf("the community provider %q promises a capability no declaration states", entry.ID)
		}
	}
	if err := started.daemon.checkBotAgent("gemini"); err != nil {
		t.Fatalf("checkBotAgent(gemini) error = %v, want the catalog agent accepted", err)
	}
	if err := started.daemon.checkBotAgent("gardener"); err == nil {
		t.Fatal("checkBotAgent(gardener) = nil, want an agent no catalog lists refused")
	}
}

// acpLookPath builds a PATH probe that finds exactly the named executables, so
// no ACP test depends on the toolchain of the machine it runs on.
func acpLookPath(found ...string) func(string) (string, error) {
	known := make(map[string]struct{}, len(found))
	for _, name := range found {
		known[name] = struct{}{}
	}
	return func(command string) (string, error) {
		if _, ok := known[command]; ok {
			return "/usr/local/bin/" + command, nil
		}
		return "", fmt.Errorf("%s: not found", command)
	}
}

// acpAgentByID finds one agent of an acp.list answer.
func acpAgentByID(agents []client.ACPAgentInfo, id string) (client.ACPAgentInfo, bool) {
	for _, agent := range agents {
		if agent.ID == id {
			return agent, true
		}
	}
	return client.ACPAgentInfo{}, false
}

// TestACPListCoversEveryStandardProvider pins acp.list against the bundled
// catalog and the host probe: the nine standard providers are reported as
// standard, and only the executables the probe finds are installed.
func TestACPListCoversEveryStandardProvider(t *testing.T) {
	started := startTestDaemon(t, nil)
	started.daemon.lookPath = acpLookPath("claude-agent-acp", "workbee")

	var agents []client.ACPAgentInfo
	call(t, started, client.MethodACPList, nil, &agents)
	for _, id := range standardACPProviders {
		agent, ok := acpAgentByID(agents, id)
		if !ok {
			t.Fatalf("acp.list holds no %q agent, want every standard provider", id)
		}
		if !agent.Standard {
			t.Errorf("acp.list %q standard = false, want true", id)
		}
		if agent.Custom {
			t.Errorf("acp.list %q custom = true, want false", id)
		}
		if agent.Source != client.ACPSourceBuiltin {
			t.Errorf("acp.list %q source = %q, want %q", id, agent.Source, client.ACPSourceBuiltin)
		}
	}
	installed := map[string]bool{}
	for _, agent := range agents {
		if agent.Installed {
			installed[agent.ID] = true
		}
	}
	if len(installed) != 2 || !installed["claude"] || !installed["workbee"] {
		t.Fatalf("installed agents = %v, want only claude and workbee", installed)
	}
	claude, _ := acpAgentByID(agents, "claude")
	if claude.Command != "claude-agent-acp" || !claude.SupportsSessionLoad {
		t.Fatalf("acp.list claude = %+v, want its command and capabilities", claude)
	}
}

// TestACPListReportsOfficialRegistryIcons pins that the provider logo URL of
// the official ACP Registry travels from the catalog through acp.list and
// acp.registry.search, and stays empty for providers the registry does not
// publish.
func TestACPListReportsOfficialRegistryIcons(t *testing.T) {
	started := startTestDaemon(t, nil)
	started.daemon.lookPath = acpLookPath("claude-agent-acp")

	wantIcon := acp.DefaultACPRegistryIconBaseURL + "claude-acp.svg"

	var agents []client.ACPAgentInfo
	call(t, started, client.MethodACPList, nil, &agents)
	claude, ok := acpAgentByID(agents, "claude")
	if !ok {
		t.Fatalf("acp.list holds no claude agent: %+v", agents)
	}
	if claude.Icon != wantIcon {
		t.Errorf("acp.list claude icon = %q, want %q", claude.Icon, wantIcon)
	}
	for _, id := range []string{"omp", "openclaw", "workbee"} {
		agent, ok := acpAgentByID(agents, id)
		if !ok {
			t.Fatalf("acp.list holds no %q agent", id)
		}
		if agent.Icon != "" {
			t.Errorf("acp.list %q icon = %q, want empty", id, agent.Icon)
		}
	}

	var hits []client.ACPAgentInfo
	call(t, started, client.MethodACPRegistrySearch, client.ACPRegistrySearchParams{Query: "claude"}, &hits)
	found, ok := acpAgentByID(hits, "claude")
	if !ok {
		t.Fatalf("acp.registry.search(claude) = %+v, want the claude entry", hits)
	}
	if found.Icon != wantIcon {
		t.Errorf("acp.registry.search claude icon = %q, want %q", found.Icon, wantIcon)
	}
}

// TestACPListAcceptsLegacyCommands pins that an agent installed under an
// earlier command name is still listed as installed, and that resolving the
// agent for a session falls back to the command and arguments that exist.
func TestACPListAcceptsLegacyCommands(t *testing.T) {
	started := startTestDaemon(t, nil)
	started.daemon.lookPath = acpLookPath("claude-code-acp", "antigravity")

	var agents []client.ACPAgentInfo
	call(t, started, client.MethodACPList, nil, &agents)
	for _, id := range []string{"claude", "antigravity"} {
		agent, ok := acpAgentByID(agents, id)
		if !ok || !agent.Installed {
			t.Fatalf("acp.list %q = %+v, want installed through its legacy command", id, agent)
		}
	}

	caps, err := started.daemon.agentFor("claude")
	if err != nil {
		t.Fatalf("agentFor(claude) error = %v", err)
	}
	if caps.Command != "claude-code-acp" || len(caps.Args) != 0 {
		t.Fatalf("agentFor(claude) = %q %v, want the installed legacy command with no args", caps.Command, caps.Args)
	}
	caps, err = started.daemon.agentFor("antigravity")
	if err != nil {
		t.Fatalf("agentFor(antigravity) error = %v", err)
	}
	if caps.Command != "antigravity" || !slices.Equal(caps.Args, []string{"acp"}) {
		t.Fatalf("agentFor(antigravity) = %q %v, want the legacy command with its own args", caps.Command, caps.Args)
	}
}

// TestACPRegistrySearchFiltersTheCatalog pins the query, tag, category and
// installed filters of acp.registry.search.
func TestACPRegistrySearchFiltersTheCatalog(t *testing.T) {
	started := startTestDaemon(t, nil)
	started.daemon.lookPath = acpLookPath("claude-code-acp")

	var hits []client.ACPAgentInfo
	call(t, started, client.MethodACPRegistrySearch, client.ACPRegistrySearchParams{Query: "claude"}, &hits)
	if _, ok := acpAgentByID(hits, "claude"); !ok {
		t.Fatalf("acp.registry.search(claude) = %+v, want the claude entry", hits)
	}

	hits = nil
	call(t, started, client.MethodACPRegistrySearch, client.ACPRegistrySearchParams{Limit: 2}, &hits)
	if len(hits) != 2 {
		t.Fatalf("acp.registry.search(limit 2) = %d hits, want 2", len(hits))
	}

	var installed []client.ACPAgentInfo
	call(t, started, client.MethodACPRegistrySearch, client.ACPRegistrySearchParams{InstalledOnly: true}, &installed)
	if len(installed) != 1 || installed[0].ID != "claude" || !installed[0].Installed {
		t.Fatalf("acp.registry.search(installedOnly) = %+v, want only claude", installed)
	}

	var core []client.ACPAgentInfo
	call(t, started, client.MethodACPRegistrySearch, client.ACPRegistrySearchParams{Category: "core", Tags: []string{"cli"}}, &core)
	if len(core) == 0 {
		t.Fatal("acp.registry.search(category core, tag cli) = no hits, want the core entries")
	}
	for _, hit := range core {
		if !strings.EqualFold(hit.Category, "core") {
			t.Fatalf("acp.registry.search(category core) = %+v, want only core entries", core)
		}
		hasCLI := false
		for _, tag := range hit.Tags {
			if strings.EqualFold(tag, "cli") {
				hasCLI = true
			}
		}
		if !hasCLI {
			t.Fatalf("acp.registry.search(tag cli) = %+v, want only cli entries", hit)
		}
	}
}

// TestACPCustomAgentLifecycle pins acp.register and acp.remove across a
// restart: a custom agent joins the catalog and the provider matrix, is
// persisted, is replayed on the next start and leaves both when removed.
func TestACPCustomAgentLifecycle(t *testing.T) {
	dir := t.TempDir()
	socketDir := shortSocketDir(t)
	start := func() *testDaemon {
		started := startTestDaemon(t, func(cfg *Config) {
			cfg.DataDir = dir
			cfg.SocketPath = filepath.Join(socketDir, testSocketName)
		})
		started.daemon.lookPath = acpLookPath()
		return started
	}

	first := start()
	spec := client.ACPCustomAgent{
		ID:                     "my-agent",
		DisplayName:            "My Agent",
		Description:            "A locally mounted ACP agent.",
		Command:                "my-agent",
		Args:                   []string{"--acp"},
		Env:                    map[string]string{"MY_AGENT_TOKEN": "secret"},
		SupportsModelSelection: true,
	}
	var registered client.ACPAgentInfo
	call(t, first, client.MethodACPRegister, spec, &registered)
	if registered.ID != spec.ID || registered.DisplayName != spec.DisplayName {
		t.Fatalf("acp.register = %+v, want the registered agent", registered)
	}
	if !registered.Custom || registered.Standard {
		t.Fatalf("acp.register custom = %v standard = %v, want a custom agent", registered.Custom, registered.Standard)
	}
	if registered.Source != client.ACPSourceCustom || registered.Category != "custom" {
		t.Fatalf("acp.register source = %q category = %q, want the custom catalog entry", registered.Source, registered.Category)
	}
	if !registered.SupportsModelSelection {
		t.Fatal("acp.register lost the model selection capability")
	}
	if registered.Installed {
		t.Fatal("acp.register reported an executable no probe finds as installed")
	}

	var agents []client.ACPAgentInfo
	call(t, first, client.MethodACPList, nil, &agents)
	if agent, ok := acpAgentByID(agents, spec.ID); !ok || !agent.Custom {
		t.Fatalf("acp.list after register = %+v, want the custom agent", agents)
	}
	if !containsType(eventTypes(t, first, 0), eventACPChanged) {
		t.Fatal("acp.register published no acp.changed event")
	}
	stored := first.daemon.settings.CustomAgents()
	if len(stored) != 1 || stored[0].ID != spec.ID || stored[0].Env["MY_AGENT_TOKEN"] != "secret" {
		t.Fatalf("persisted custom agents = %+v, want the registered agent with its environment", stored)
	}
	if _, err := first.client.Call(testContext(t), client.MethodACPRegister, client.ACPCustomAgent{ID: "broken"}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("acp.register without a command error = %v, want invalid params", err)
	}
	if err := first.daemon.Close(testContext(t)); err != nil {
		t.Fatalf("Close error = %v", err)
	}

	second := start()
	agents = nil
	call(t, second, client.MethodACPList, nil, &agents)
	replayed, ok := acpAgentByID(agents, spec.ID)
	if !ok || !replayed.Custom {
		t.Fatalf("acp.list after restart = %+v, want the persisted custom agent", agents)
	}
	if !replayed.SupportsModelSelection {
		t.Fatal("the replayed custom agent lost the capabilities the matrix declared")
	}
	if caps, err := second.daemon.acp.matrix.Lookup(spec.ID); err != nil || caps.Command != spec.Command {
		t.Fatalf("matrix.Lookup(%q) = %+v, %v, want the replayed declaration", spec.ID, caps, err)
	}

	var removed client.ACPRemoveResult
	call(t, second, client.MethodACPRemove, map[string]string{"id": spec.ID}, &removed)
	if !removed.OK || removed.ID != spec.ID {
		t.Fatalf("acp.remove = %+v, want an acknowledgement", removed)
	}
	agents = nil
	call(t, second, client.MethodACPList, nil, &agents)
	if _, ok := acpAgentByID(agents, spec.ID); ok {
		t.Fatalf("acp.list after remove = %+v, want the custom agent gone", agents)
	}
	if _, err := second.client.Call(testContext(t), client.MethodACPRemove, map[string]string{"id": spec.ID}); rpcCode(err) != codeNotFound {
		t.Fatalf("acp.remove of a missing agent error = %v, want not found", err)
	}
	if len(second.daemon.settings.CustomAgents()) != 0 {
		t.Fatalf("persisted custom agents = %+v, want none after remove", second.daemon.settings.CustomAgents())
	}
}

// TestACPCustomAgentOverridingAStandardProvider pins the replacement rule: a
// custom declaration may take over a standard id and removing it restores the
// standard declaration.
func TestACPCustomAgentOverridingAStandardProvider(t *testing.T) {
	started := startTestDaemon(t, nil)
	started.daemon.lookPath = acpLookPath()

	spec := client.ACPCustomAgent{ID: "claude", DisplayName: "Claude Custom", Command: "claude-custom"}
	var registered client.ACPAgentInfo
	call(t, started, client.MethodACPRegister, spec, &registered)
	if !registered.Custom || !registered.Standard {
		t.Fatalf("acp.register over a standard id custom = %v standard = %v, want both", registered.Custom, registered.Standard)
	}
	if registered.Command != spec.Command {
		t.Fatalf("acp.register command = %q, want the custom command", registered.Command)
	}
	call(t, started, client.MethodACPRemove, map[string]string{"id": "claude"}, nil)
	agents := []client.ACPAgentInfo{}
	call(t, started, client.MethodACPList, nil, &agents)
	restored, ok := acpAgentByID(agents, "claude")
	if !ok || restored.Custom || restored.Command != "claude-agent-acp" {
		t.Fatalf("acp.list after removing the override = %+v, want the standard declaration", restored)
	}
}

// TestACPMethodsStayOffTheAuthenticatedListener proves a paired device may read
// the agent catalog but may never register or remove an executable.
func TestACPMethodsStayOffTheAuthenticatedListener(t *testing.T) {
	started := startTestDaemon(t, nil)
	handler := started.daemon.RemoteHandler()
	for _, method := range []string{client.MethodACPRegister, client.MethodACPRemove} {
		if !remoteMethodMissing(t, handler, started, method) {
			t.Errorf("%s is served on the authenticated listener", method)
		}
	}
	if remoteMethodMissing(t, handler, started, client.MethodACPList) {
		t.Error("acp.list is missing on the authenticated listener")
	}
}

// silentACPStream is a provider stream that never answers. The host client
// writes the isolated MCP configuration and then waits for an agent that is not
// there, which is all a test needs to observe where that configuration lives.
type silentACPStream struct {
	closed chan struct{}
	once   sync.Once
}

// newSilentACPStream builds one stream that blocks until it is closed.
func newSilentACPStream() *silentACPStream {
	return &silentACPStream{closed: make(chan struct{})}
}

// Read blocks until the stream is closed, then reports the end of the stream.
func (s *silentACPStream) Read([]byte) (int, error) {
	<-s.closed
	return 0, io.EOF
}

// Write accepts every frame and drops it.
func (s *silentACPStream) Write(p []byte) (int, error) { return len(p), nil }

// Close ends the read loop and is idempotent.
func (s *silentACPStream) Close() error {
	s.once.Do(func() { close(s.closed) })
	return nil
}

// TestACPClientOptionsIsolateConfigBelowTheDataDir pins that every ACP client the
// daemon starts keeps its isolated MCP configuration inside the data directory,
// so a provider CLI that cannot take mcpServers over the protocol never leaves a
// configuration file in os.TempDir().
func TestACPClientOptionsIsolateConfigBelowTheDataDir(t *testing.T) {
	td := startTestDaemon(t, nil)
	if want := filepath.Join(td.dir, tmpDirName); td.daemon.ACPIsolationTempDir() != want {
		t.Fatalf("ACPIsolationTempDir() = %q, want %q", td.daemon.ACPIsolationTempDir(), want)
	}

	caps := acp.ProviderCapabilities{
		ID:                        "mock-isolated",
		DisplayName:               "Mock Isolated",
		Command:                   "mock-agent",
		SupportsIsolatedMCPConfig: true,
	}
	profile := acp.AgentProfile{
		ProviderID: caps.ID,
		WorkingDir: t.TempDir(),
		MCPServers: []protocol.MCPServerSpec{{Name: "broker", Command: "honeycomb-mcp"}},
	}
	client, err := acp.NewClient(newSilentACPStream(), caps, profile, td.daemon.acpClientOptions()...)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	configPath := client.IsolatedMCPConfigPath()
	if configPath == "" {
		t.Fatal("IsolatedMCPConfigPath() is empty, want the isolated configuration")
	}
	rel, err := filepath.Rel(td.daemon.ACPIsolationTempDir(), configPath)
	if err != nil {
		t.Fatalf("Rel() error = %v", err)
	}
	if strings.HasPrefix(rel, "..") {
		t.Fatalf("isolated config %q is outside the daemon temp root %q", configPath, td.daemon.ACPIsolationTempDir())
	}
	segments := strings.Split(rel, string(filepath.Separator))
	if len(segments) != 2 || !strings.HasPrefix(segments[0], acp.IsolationTempPrefix) {
		t.Errorf("isolated config %q is not one isolation directory below the temp root", configPath)
	}
}

// TestACPReadModelPublishesProtocolRangeAndMaskedEnvOverrides pins that the ACP
// read model carries the protocol range an agent declares and the environment it
// may set, with a sensitive value masked and a secret reference kept so the
// caller knows where the credential lives without reading it.
func TestACPReadModelPublishesProtocolRangeAndMaskedEnvOverrides(t *testing.T) {
	started := startTestDaemon(t, nil)
	state := started.daemon.acp
	entry := acp.RegistryEntry{
		ID:          "claude",
		DisplayName: "Claude Code",
		Command:     "claude-agent-acp",
		Protocol:    protocol.ACPProtocolSpec{Min: 1, Max: 2, Preferred: 2},
		EnvOverrides: protocol.EnvOverrides{
			"CLAUDE_CONFIG_DIR": {Value: "/tmp/claude"},
			"ANTHROPIC_API_KEY": {SecretRef: "anthropic.apiKey"},
		},
	}
	info := started.daemon.acpAgentInfo(state, entry)
	if info.Protocol != entry.Protocol {
		t.Errorf("Protocol = %+v, want %+v", info.Protocol, entry.Protocol)
	}
	if got := info.EnvOverrides["CLAUDE_CONFIG_DIR"].Value; got != protocol.MaskedEnvValue {
		t.Errorf("CLAUDE_CONFIG_DIR value = %q, want %q", got, protocol.MaskedEnvValue)
	}
	credential, ok := info.EnvOverrides["ANTHROPIC_API_KEY"]
	if !ok {
		t.Fatal("ANTHROPIC_API_KEY is missing from the read model")
	}
	if credential.Value != "" {
		t.Errorf("ANTHROPIC_API_KEY value = %q, want an empty value", credential.Value)
	}
	if credential.SecretRef != "anthropic.apiKey" {
		t.Errorf("ANTHROPIC_API_KEY secretRef = %q, want %q", credential.SecretRef, "anthropic.apiKey")
	}
}
