package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession/agenttest"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/promptprelude"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// capFakeTool is one tool of the MCP server the tests serve in this process.
type capFakeTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
	Annotations json.RawMessage `json:"annotations,omitempty"`
}

// capFakeUpstream answers the MCP JSON-RPC methods in process, so no external
// program is ever started by the tests of the bridge.
type capFakeUpstream struct {
	tools []capFakeTool
}

// answer returns the result of one request.
func (s *capFakeUpstream) answer(method string, params json.RawMessage) (any, error) {
	switch method {
	case "initialize":
		return map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "cap-fake-upstream", "version": "1.0.0"},
		}, nil
	case "notifications/initialized", "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": s.tools}, nil
	case "tools/call":
		var request struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, fmt.Errorf("decode tools/call params: %w", err)
		}
		return map[string]any{
			"content": []map[string]any{{"type": "text", "text": fmt.Sprintf("ok:%s:%v", request.Name, request.Arguments["repo"])}},
		}, nil
	default:
		return nil, fmt.Errorf("unsupported method %q", method)
	}
}

// serve answers newline delimited JSON-RPC until the stream ends.
func (s *capFakeUpstream) serve(stream io.ReadWriteCloser) {
	defer func() { _ = stream.Close() }()
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(line, &message); err != nil || len(message.ID) == 0 {
			continue
		}
		result, err := s.answer(message.Method, message.Params)
		var reply map[string]any
		if err != nil {
			reply = map[string]any{"jsonrpc": "2.0", "id": message.ID, "error": map[string]any{"code": -32601, "message": err.Error()}}
		} else {
			reply = map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": result}
		}
		raw, err := json.Marshal(reply)
		if err != nil {
			return
		}
		if _, err := stream.Write(append(raw, '\n')); err != nil {
			return
		}
	}
}

// pipeStream joins the reader of one pipe with the writer of another, so the
// stdio of an upstream server runs in memory.
type capPipeStream struct {
	reader *io.PipeReader
	writer *io.PipeWriter
}

func (p *capPipeStream) Read(buffer []byte) (int, error)  { return p.reader.Read(buffer) }
func (p *capPipeStream) Write(buffer []byte) (int, error) { return p.writer.Write(buffer) }

func (p *capPipeStream) Close() error {
	err := p.writer.Close()
	if readErr := p.reader.Close(); err == nil {
		err = readErr
	}
	return err
}

// streamFactory hands the pool one end of an in-memory stdio pair and serves the
// other end in the background.
func (s *capFakeUpstream) streamFactory() capbroker.StreamFactory {
	return func(context.Context, protocol.MCPServerSpec) (io.ReadWriteCloser, error) {
		clientToServerReader, clientToServerWriter := io.Pipe()
		serverToClientReader, serverToClientWriter := io.Pipe()
		client := &capPipeStream{reader: serverToClientReader, writer: clientToServerWriter}
		server := &capPipeStream{reader: clientToServerReader, writer: serverToClientWriter}
		go s.serve(server)
		return client, nil
	}
}

// capBridge is one running capability bridge, driven over its stdio the way an
// agent drives it.
type capBridge struct {
	t       *testing.T
	in      *io.PipeWriter
	out     *bufio.Reader
	notes   []map[string]any
	next    int
	stopped chan int
}

// startCapBridge starts the bridge of one session token.
func startCapBridge(t *testing.T, token, socket string) *capBridge {
	t.Helper()
	t.Setenv(capTokenEnv, token)
	t.Setenv(capSocketEnv, socket)
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	stopped := make(chan int, 1)
	go func() {
		stopped <- runCapServer(nil, inReader, outWriter, io.Discard)
		_ = outWriter.Close()
	}()
	bridge := &capBridge{t: t, in: inWriter, out: bufio.NewReader(outReader), stopped: stopped}
	t.Cleanup(func() {
		_ = inWriter.Close()
		_ = outReader.Close()
		if code := <-stopped; code != 0 {
			t.Errorf("runCapServer() = %d, want 0", code)
		}
	})
	return bridge
}

// notify sends one JSON-RPC message the bridge answers nothing to.
func (b *capBridge) notify(method string) {
	b.t.Helper()
	raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	if err != nil {
		b.t.Fatal(err)
	}
	if _, err := b.in.Write(append(raw, '\n')); err != nil {
		b.t.Fatalf("write %s: %v", method, err)
	}
}

// call sends one JSON-RPC request and returns its answer. Notifications the
// bridge sent while the request was in flight are kept in notes.
func (b *capBridge) call(method string, params any) map[string]any {
	b.t.Helper()
	b.next++
	id := b.next
	request := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		request["params"] = params
	}
	raw, err := json.Marshal(request)
	if err != nil {
		b.t.Fatal(err)
	}
	if _, err := b.in.Write(append(raw, '\n')); err != nil {
		b.t.Fatalf("write %s: %v", method, err)
	}
	for {
		line, err := b.out.ReadString('\n')
		if err != nil {
			b.t.Fatalf("read the answer of %s: %v", method, err)
		}
		var message map[string]any
		if err := json.Unmarshal([]byte(line), &message); err != nil {
			b.t.Fatalf("decode the answer of %s: %v", method, err)
		}
		if got, ok := message["id"]; ok && got == float64(id) {
			return message
		}
		b.notes = append(b.notes, message)
	}
}

// toolNames reads the names out of a tools/list answer.
func (b *capBridge) toolNames(answer map[string]any) []string {
	b.t.Helper()
	result, ok := answer["result"].(map[string]any)
	if !ok {
		b.t.Fatalf("tools/list answered %v", answer)
	}
	raw, ok := result["tools"].([]any)
	if !ok {
		b.t.Fatalf("tools/list answered %v", answer)
	}
	names := make([]string, 0, len(raw))
	for _, entry := range raw {
		tool, ok := entry.(map[string]any)
		if !ok {
			b.t.Fatalf("tools/list answered %v", answer)
		}
		name, _ := tool["name"].(string)
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// toolText reads the text out of a tools/call answer.
func (b *capBridge) toolText(answer map[string]any) string {
	b.t.Helper()
	result, ok := answer["result"].(map[string]any)
	if !ok {
		b.t.Fatalf("tools/call answered %v", answer)
	}
	content, ok := result["content"].([]any)
	if !ok {
		b.t.Fatalf("tools/call answered %v", answer)
	}
	parts := make([]string, 0, len(content))
	for _, entry := range content {
		block, ok := entry.(map[string]any)
		if !ok {
			b.t.Fatalf("tools/call answered %v", answer)
		}
		if text, _ := block["text"].(string); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

// changed reports whether the bridge announced that the list of tools changed.
func (b *capBridge) changed() bool {
	for _, note := range b.notes {
		if note["method"] == "notifications/tools/list_changed" {
			return true
		}
	}
	return false
}

// firewallWithFakeUpstream builds a firewall over a pool whose one upstream
// speaks in this process.
func firewallWithFakeUpstream(t *testing.T, fake *capFakeUpstream) *capbroker.Firewall {
	t.Helper()
	spec := protocol.MCPServerSpec{
		Name:     "issues",
		Command:  "cap-test-upstream-that-is-never-executed",
		Exposure: capbroker.ExposureDeferred,
	}
	if err := spec.Validate(); err != nil {
		t.Fatalf("upstream spec is invalid: %v", err)
	}
	pool, err := capbroker.NewPool(capbroker.NewUpstreamLauncher(capbroker.WithUpstreamStreamFactory(fake.streamFactory())), []protocol.MCPServerSpec{spec})
	if err != nil {
		t.Fatalf("NewPool() error = %v", err)
	}
	firewall, err := capbroker.NewFirewall(pool)
	if err != nil {
		t.Fatalf("NewFirewall() error = %v", err)
	}
	if err := firewall.RegisterDeferredTools(); err != nil {
		t.Fatalf("RegisterDeferredTools() error = %v", err)
	}
	return firewall
}

// TestCapBridgeServesTheToolsOfASession drives the bridge the way an agent does:
// the tools of an upstream server are withheld until a search unlocks them, the
// bridge announces that the list changed, and the unlocked tool is then called
// through the firewall.
func TestCapBridgeServesTheToolsOfASession(t *testing.T) {
	d := startTestDaemon(t, nil)
	fake := &capFakeUpstream{tools: []capFakeTool{{
		Name:        "list_issues",
		Description: "List the issues of a repository",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"repo":{"type":"string"}}}`),
		Annotations: json.RawMessage(`{"readOnlyHint":true}`),
	}}}
	// The bridge of a session reaches its tools through the firewall of the
	// daemon, so the test gives the daemon one whose upstream lives in this
	// process.
	d.daemon.firewall = firewallWithFakeUpstream(t, fake)
	issued, err := d.daemon.firewall.IssueSession(capbroker.SessionContext{
		Actor: "cap-bridge-test", Role: protocol.RunRoleWorker,
	})
	if err != nil {
		t.Fatalf("IssueSession() error = %v", err)
	}
	bridge := startCapBridge(t, issued.Token, d.socket)

	initialize := bridge.call("initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "cap-test", "version": "1.0.0"},
	})
	if _, ok := initialize["result"].(map[string]any); !ok {
		t.Fatalf("initialize answered %v", initialize)
	}
	capabilities, _ := initialize["result"].(map[string]any)["capabilities"].(map[string]any)
	if tools, _ := capabilities["tools"].(map[string]any); tools["listChanged"] != true {
		t.Fatalf("initialize advertised %v, want a tool list that can change", capabilities)
	}
	bridge.notify("notifications/initialized")

	// The upstream tool is withheld, so the agent sees the tools of the broker
	// alone, including the two that unlock and call the rest.
	listed := bridge.toolNames(bridge.call("tools/list", nil))
	for _, want := range []string{capbroker.ToolSearchToolName, capbroker.ToolCallToolName} {
		if !slices.Contains(listed, want) {
			t.Fatalf("tools/list = %v, want %s among them", listed, want)
		}
	}
	if slices.Contains(listed, "issues__list_issues") {
		t.Fatalf("tools/list = %v, want the deferred upstream tool withheld", listed)
	}

	// A search unlocks the tool and the bridge announces the change.
	searched := bridge.call("tools/call", map[string]any{
		"name":      capbroker.ToolSearchToolName,
		"arguments": map[string]any{"query": "issues"},
	})
	if text := bridge.toolText(searched); !strings.Contains(text, "issues__list_issues") {
		t.Fatalf("honeycomb_tool_search answered %q, want the unlocked tool named", text)
	}
	if !bridge.changed() {
		t.Fatalf("the bridge did not announce that the list of tools changed: %v", bridge.notes)
	}

	listed = bridge.toolNames(bridge.call("tools/list", nil))
	if !slices.Contains(listed, "issues__list_issues") {
		t.Fatalf("tools/list = %v, want the unlocked tool listed", listed)
	}

	// The unlocked tool is called through the firewall, and its answer reaches
	// the agent as the text of the result.
	called := bridge.call("tools/call", map[string]any{
		"name": capbroker.ToolCallToolName,
		"arguments": map[string]any{
			"name":      "issues__list_issues",
			"arguments": map[string]any{"repo": "honeycomb"},
		},
	})
	if text := bridge.toolText(called); !strings.Contains(text, "ok:list_issues:honeycomb") {
		t.Fatalf("honeycomb_tool_call answered %q, want the answer of the upstream tool", text)
	}
	if isError, _ := called["result"].(map[string]any)["isError"].(bool); isError {
		t.Fatalf("honeycomb_tool_call answered an error: %v", called)
	}
}

// TestCapBridgeRefusesATokenTheDaemonNeverIssued keeps a bridge from serving
// tools to a session that is over.
func TestCapBridgeRefusesATokenTheDaemonNeverIssued(t *testing.T) {
	d := startTestDaemon(t, nil)
	d.daemon.firewall = firewallWithFakeUpstream(t, &capFakeUpstream{})
	bridge := startCapBridge(t, "a-token-this-daemon-never-issued", d.socket)
	initialize := bridge.call("initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "cap-test", "version": "1.0.0"},
	})
	if _, ok := initialize["result"].(map[string]any); !ok {
		t.Fatalf("initialize answered %v", initialize)
	}
	bridge.notify("notifications/initialized")
	answer := bridge.call("tools/list", nil)
	if _, failed := answer["error"].(map[string]any); !failed {
		t.Fatalf("tools/list answered %v, want the refusal of the firewall", answer)
	}
}

// TestLaunchForEndsTheCapabilityTokenWithTheSession pins the chain of the two
// ends of a launch: the capability bridge gets a token of its own, the token is
// a secret of the launch, and both the bridge and the dispatch server are
// revoked when the session ends.
func TestLaunchForEndsTheCapabilityTokenWithTheSession(t *testing.T) {
	d := startAgentDaemon(t)
	// The store names one server, so the daemon has something to offer its
	// agents and gives them the bridge.
	if err := d.daemon.capabilities.SetServers([]ManagedMCPServer{{
		ID: "issues", Enabled: true, Command: "cap-test-upstream", Args: []string{"--stdio"},
	}}); err != nil {
		t.Fatalf("SetServers() error = %v", err)
	}
	var session client.Session
	d.call(client.MethodSessionCreate, map[string]string{"projectId": d.project.ID, "title": "Roses"}, &session)
	record, ok := d.daemon.sessions.Find(session.ID)
	if !ok {
		t.Fatalf("session %q is unknown to the store", session.ID)
	}
	// The session runs the test agent, which takes MCP servers over the
	// protocol, in the Default sign-in of the computer.
	launch, err := d.daemon.launchFor(testContext(t), agentsession.Session{
		ID:          record.Session.ID,
		Agent:       "tester",
		Account:     record.Session.Account,
		ProjectRoot: d.daemon.projectRoot(record.Session.ProjectID),
	})
	if err != nil {
		t.Fatalf("launchFor() error = %v", err)
	}

	names := make([]string, 0, len(launch.MCPServers))
	for _, spec := range launch.MCPServers {
		names = append(names, spec.Name)
	}
	if want := []string{dispatchServerName, capServerName}; !slices.Equal(names, want) {
		t.Fatalf("launch MCPServers = %v, want %v", names, want)
	}
	bridge := launch.MCPServers[1]
	if !slices.Equal(bridge.Args, []string{capCommand}) {
		t.Fatalf("bridge args = %v, want %v", bridge.Args, []string{capCommand})
	}
	token := bridge.Env[capTokenEnv]
	if token == "" {
		t.Fatalf("the bridge of the launch carries no token: %v", bridge.Env)
	}
	if bridge.Env[capSocketEnv] != d.socket {
		t.Fatalf("bridge socket = %q, want %q", bridge.Env[capSocketEnv], d.socket)
	}
	if !slices.Contains(launch.Secrets, token) {
		t.Fatalf("the launch does not keep the bridge token among its secrets: %v", launch.Secrets)
	}

	// The token serves the session it was issued for while the session lives.
	served, err := d.daemon.firewall.ValidateToken(token)
	if err != nil {
		t.Fatalf("ValidateToken() error = %v", err)
	}
	if served.ProjectID != d.project.ID || served.Actor != "session:"+session.ID {
		t.Fatalf("the bridge token serves %+v, want the session of the project", served)
	}

	dispatchToken := launch.MCPServers[0].Env[dispatchTokenEnv]
	if _, err := d.client.Call(testContext(t), methodDispatchAgents, map[string]string{"token": dispatchToken}); err != nil {
		t.Fatalf("the dispatch token of the launch was refused before the session ended: %v", err)
	}

	launch.Ended()

	if _, err := d.daemon.firewall.ValidateToken(token); err == nil {
		t.Fatal("the bridge token still serves a session that ended")
	}
	if _, err := d.client.Call(testContext(t), methodDispatchAgents, map[string]string{"token": dispatchToken}); err == nil {
		t.Fatal("the dispatch token of the launch survived the end of the session")
	}
}

// TestBuiltDaemonOffersTheCapabilityBridge is the whole way an agent reaches the
// MCP servers of HoneyComb: the built daemon starts the bridge as the agent's one
// MCP server, the bridge reaches the daemon over its unix socket with the token
// of the session, and the agent sees the tools the firewall lists for it.
func TestBuiltDaemonOffersTheCapabilityBridge(t *testing.T) {
	for name, value := range agenttest.Env("") {
		t.Setenv(name, value)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, dataDir, output := buildHoneycombd(t), t.TempDir(), &lockedBuffer{}
	// The store names one server, and the user turned agent dispatch off, so the
	// bridge is the one MCP server an agent is given.
	if err := os.WriteFile(filepath.Join(dataDir, capabilitiesFileName), []byte(`{
  "version": 1,
  "servers": [{"id": "issues", "enabled": true, "command": "cap-test-upstream"}]
}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, settingsFileName), []byte(`{"agentDispatchOff":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	d, _ := startBuiltDaemon(t, binary, dataDir, output)
	d.call(client.MethodACPRegister, client.ACPCustomAgent{
		ID: "gardener", DisplayName: "Gardener", Command: self,
		SupportsSessionLoad: true, SupportsDynamicMCP: true,
	}, nil)
	d.root = projectFolder(t, "garden")
	d.call(client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": d.root}, &d.project)
	var session client.Session
	d.call(client.MethodSessionCreate, map[string]string{"projectId": d.project.ID, "title": "Roses", "agent": "gardener"}, &session)

	if got := d.says(session.ID, "mcp servers"); got != "servers: "+capServerName {
		t.Fatalf("mcp servers = %q, want the capability bridge alone", got)
	}
	tools := d.says(session.ID, "mcp tools")
	for _, want := range []string{capbroker.ToolSearchToolName, capbroker.ToolCallToolName} {
		if !strings.Contains(tools, want) {
			t.Fatalf("mcp tools = %q, want %s among them", tools, want)
		}
	}
	if strings.Contains(tools, "issues__list_issues") {
		t.Fatalf("mcp tools = %q, want the tools of an unreachable server left out", tools)
	}
}

// TestLaunchForWritesNothingIntoTheHomeOfTheDefaultSignIn keeps the Default
// sign-in of an agent untouched: the bridge is a server the agent is told about,
// so no folder of a home directory is written for it.
func TestLaunchForWritesNothingIntoTheHomeOfTheDefaultSignIn(t *testing.T) {
	d := startAgentDaemon(t)
	if err := d.daemon.capabilities.SetServers([]ManagedMCPServer{{
		ID: "issues", Enabled: true, Command: "cap-test-upstream",
	}}); err != nil {
		t.Fatalf("SetServers() error = %v", err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	var session client.Session
	d.call(client.MethodSessionCreate, map[string]string{"projectId": d.project.ID, "title": "Roses"}, &session)
	record, ok := d.daemon.sessions.Find(session.ID)
	if !ok {
		t.Fatalf("session %q is unknown to the store", session.ID)
	}
	if record.Session.Account != "" {
		t.Fatalf("the session of the test has the account %q, want the Default sign-in", record.Session.Account)
	}
	launch, err := d.daemon.launchFor(testContext(t), agentsession.Session{
		ID:          record.Session.ID,
		Agent:       "tester",
		ProjectRoot: d.daemon.projectRoot(record.Session.ProjectID),
	})
	if err != nil {
		t.Fatalf("launchFor() error = %v", err)
	}
	launch.Ended()

	// Nothing of the launch points the agent at a folder of the home directory.
	if len(launch.Env) != 0 {
		t.Fatalf("the Default sign-in of the launch got the environment %v", launch.Env)
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatalf("read the home of the test: %v", err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("the launch wrote %v into the home folder of the Default sign-in", names)
	}
}

// TestTheBridgeIsOfferedWithNothingConfigured pins that a daemon whose
// capabilities.json names no server still hands the bridge to a conversation:
// the builtin skills, the HiveWork tools and the GenUI tools are what a
// conversation has out of the box, and the top-level conversation of a project
// leads the work.
func TestTheBridgeIsOfferedWithNothingConfigured(t *testing.T) {
	d := startAgentDaemon(t)
	session := d.open("Plan the garden")
	record, ok := d.daemon.sessions.Find(session.ID)
	if !ok {
		t.Fatalf("session %q is unknown to the store", session.ID)
	}
	if record.Session.ParentID != "" {
		t.Fatalf("the session of the test is a task of %q, want a top-level conversation", record.Session.ParentID)
	}
	launch, err := d.daemon.launchFor(testContext(t), agentsession.Session{
		ID:          record.Session.ID,
		Agent:       "tester",
		ProjectRoot: d.daemon.projectRoot(record.Session.ProjectID),
	})
	if err != nil {
		t.Fatalf("launchFor() error = %v", err)
	}
	defer launch.Ended()
	names := make([]string, 0, len(launch.MCPServers))
	for _, spec := range launch.MCPServers {
		names = append(names, spec.Name)
	}
	if want := []string{dispatchServerName, capServerName}; !slices.Equal(names, want) {
		t.Fatalf("launch MCPServers = %v, want %v", names, want)
	}
	token := launch.MCPServers[1].Env[capTokenEnv]
	served, err := d.daemon.firewall.ValidateToken(token)
	if err != nil {
		t.Fatalf("ValidateToken() error = %v", err)
	}
	if served.Role != protocol.RunRoleLead {
		t.Fatalf("the bridge of a top-level conversation serves the role %q, want %q", served.Role, protocol.RunRoleLead)
	}
	bridge := startCapBridge(t, token, d.socket)
	bridge.call("initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "cap-test", "version": "1.0.0"},
	})
	bridge.notify("notifications/initialized")
	tools := bridge.toolNames(bridge.call("tools/list", nil))
	for _, want := range []string{
		capbroker.SkillToolName,
		capbroker.HiveWorkToolWorkCreate,
		capbroker.HiveWorkToolWorkReady,
		capbroker.ToolSearchToolName,
		capbroker.ToolCallToolName,
	} {
		if !slices.Contains(tools, want) {
			t.Errorf("the tools of the bridge = %v, want %q", tools, want)
		}
	}
	// The five builtin skills are served by the bridge itself, with no skill
	// store on disk behind them.
	loaded := bridge.toolText(bridge.call("tools/call", map[string]any{
		"name":      capbroker.SkillToolName,
		"arguments": map[string]any{"name": "honeycomb-lead-protocol"},
	}))
	if !strings.Contains(loaded, "# Lead protocol") {
		t.Errorf("honeycomb_skill_load = %q, want the body of the builtin skill", loaded)
	}
	// The HiveWork tools answer from the engine of the daemon that serves this
	// conversation, so a lead plans real work items instead of reading a stub.
	created := bridge.toolText(bridge.call("tools/call", map[string]any{
		"name":      capbroker.HiveWorkToolWorkCreate,
		"arguments": map[string]any{"title": "Water the roses", "scopePaths": []string{"garden/roses.md"}},
	}))
	if !strings.Contains(created, "Water the roses") {
		t.Errorf("hivework_work_create = %q, want the work item it created", created)
	}
	ready := bridge.toolText(bridge.call("tools/call", map[string]any{
		"name":      capbroker.HiveWorkToolWorkReady,
		"arguments": map[string]any{"disjointBatch": true},
	}))
	if !strings.Contains(ready, "Water the roses") {
		t.Errorf("hivework_work_ready = %q, want the ready work item of the project", ready)
	}
}

// TestASubagentIsServedTheWorkerRole pins the other half of the split: the
// conversation a lead hands out is a worker, and the bridge it reaches is issued
// for the worker role instead of the role of a lead.
func TestASubagentIsServedTheWorkerRole(t *testing.T) {
	d := startAgentDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	task := parent.start("say the bed is watered")
	if got := parent.get(task.TaskID, 20); got.Status != taskDone {
		t.Fatalf("the task ended %+v, want it done", got)
	}
	child, ok := d.listed(task.TaskID)
	if !ok {
		t.Fatalf("the task %q is not a conversation of the project", task.TaskID)
	}
	record, ok := d.daemon.sessions.Find(child.ID)
	if !ok || record.Session.ParentID != parent.session.ID {
		t.Fatalf("the task %q has the parent %q, want %q", child.ID, record.Session.ParentID, parent.session.ID)
	}
	launch, err := d.daemon.launchFor(testContext(t), agentsession.Session{
		ID:          record.Session.ID,
		Agent:       "tester",
		ProjectRoot: d.daemon.projectRoot(record.Session.ProjectID),
	})
	if err != nil {
		t.Fatalf("launchFor() error = %v", err)
	}
	defer launch.Ended()
	bridge, ok := capServerOf(launch)
	if !ok {
		t.Fatalf("the launch of a task has no bridge: %v", launch.MCPServers)
	}
	served, err := d.daemon.firewall.ValidateToken(bridge.Env[capTokenEnv])
	if err != nil {
		t.Fatalf("ValidateToken() error = %v", err)
	}
	if served.Role != protocol.RunRoleWorker {
		t.Fatalf("the bridge of a task serves the role %q, want %q", served.Role, protocol.RunRoleWorker)
	}
}

// capServerOf finds the bridge of a launch, so a test can speak to it.
func capServerOf(launch agentsession.Launch) (protocol.MCPServerSpec, bool) {
	for _, spec := range launch.MCPServers {
		if spec.Name == capServerName {
			return spec, true
		}
	}
	return protocol.MCPServerSpec{}, false
}

// preludeOf renders the launch of one conversation and reports the context block
// it carries, the way the session manager reads it when the agent starts.
func (d *agentDaemon) preludeOf(sessionID string) string {
	d.t.Helper()
	record, ok := d.daemon.sessions.Find(sessionID)
	if !ok {
		d.t.Fatalf("session %q is unknown to the store", sessionID)
	}
	launch, err := d.daemon.launchFor(testContext(d.t), agentsession.Session{
		ID:          record.Session.ID,
		Agent:       "tester",
		ProjectRoot: d.daemon.projectRoot(record.Session.ProjectID),
	})
	if err != nil {
		d.t.Fatalf("launchFor() error = %v", err)
	}
	launch.Ended()
	return launch.Prelude
}

// TestLaunchForInjectsThePreludeOfAConversation pins the context block a
// conversation reads in front of its first message: a lead reads the swarm
// capacity of the daemon, the index of the skills it may load and the language
// rule, a task reads the boundary of a worker with the same language rule, and a
// conversation whose injection is turned off gets no block at all.
func TestLaunchForInjectsThePreludeOfAConversation(t *testing.T) {
	d := startAgentDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	task := parent.start("say the bed is watered")
	if got := parent.get(task.TaskID, 20); got.Status != taskDone {
		t.Fatalf("the task ended %+v, want it done", got)
	}
	child, ok := d.listed(task.TaskID)
	if !ok {
		t.Fatalf("the task %q is not a conversation of the project", task.TaskID)
	}
	lead := d.preludeOf(parent.session.ID)
	for _, want := range []string{
		promptprelude.ContextOpenTag,
		"## Swarm capacity",
		"WorkBee slots: up to 16/session, 24 overall",
		"peer agents: 4/session, 8 overall",
		"## Skill index",
		"## Response language",
	} {
		if !strings.Contains(lead, want) {
			t.Errorf("the prelude of a lead is missing %q:\n%s", want, lead)
		}
	}
	if !strings.Contains(lead, "honeycomb-lead-protocol") {
		t.Errorf("the skill index of a lead names no builtin skill:\n%s", lead)
	}
	worker := d.preludeOf(child.ID)
	for _, want := range []string{promptprelude.ContextOpenTag, "## Role: worker", "## Response language"} {
		if !strings.Contains(worker, want) {
			t.Errorf("the prelude of a task is missing %q:\n%s", want, worker)
		}
	}
	if strings.Contains(worker, "## Swarm capacity") {
		t.Errorf("the prelude of a task names the swarm capacity:\n%s", worker)
	}
	// The block is said to the agent and never stored in the conversation.
	var messages []client.SessionMessage
	d.call(client.MethodSessionMessages, map[string]string{"sessionId": parent.session.ID}, &messages)
	for _, message := range messages {
		if strings.Contains(message.Text, promptprelude.ContextOpenTag) {
			t.Errorf("the transcript of the conversation holds the prelude: %+v", message)
		}
	}
	// A conversation whose injection is turned off reads no block at all.
	off := false
	policy := protocol.DefaultPromptInjectionPolicy()
	policy.Enabled = &off
	if _, err := d.client.SetPromptSettings(testContext(t), policy); err != nil {
		t.Fatalf("SetPromptSettings() error = %v", err)
	}
	if got := d.preludeOf(parent.session.ID); got != "" {
		t.Errorf("the prelude of a conversation with the injection off = %q, want it empty", got)
	}
}

// TestAnIsolatedAccountGetsTheBuiltinSkills pins that the builtin skills of the
// broker reach the skills folder of an isolated account: they are materialised
// below the data directory of the daemon and nowhere in the home folder of a
// person, and the status of the account keeps naming the skills the policy of
// the person admits.
func TestAnIsolatedAccountGetsTheBuiltinSkills(t *testing.T) {
	d, dir := accountSyncDaemon(t, accountSkillsConfig("release-notes"))
	writeCanonicalSkill(t, dir, "release-notes")
	account, err := d.accounts.add("claude", "Work")
	if err != nil {
		t.Fatalf("add() error = %v", err)
	}
	status, err := d.syncAccountCapabilities(account.ID, false)
	if err != nil {
		t.Fatalf("syncAccountCapabilities() error = %v", err)
	}
	if status.Status != client.SkillSyncStatusSynced {
		t.Fatalf("status = %q, want %q", status.Status, client.SkillSyncStatusSynced)
	}
	if len(status.Items) != 1 || status.Items[0].Skill != "release-notes" {
		t.Fatalf("items = %+v, want only release-notes", status.Items)
	}
	skills := filepath.Join(d.accounts.folder(account.ID), accountSkillsDirName)
	builtins := capbroker.DefaultBuiltinSkills()
	if len(builtins) != 5 {
		t.Fatalf("the broker ships %d builtin skills, want 5", len(builtins))
	}
	for _, builtin := range builtins {
		if _, err := os.Lstat(filepath.Join(skills, builtin.Name, "SKILL.md")); err != nil {
			t.Errorf("the account holds no builtin skill %q: %v", builtin.Name, err)
		}
	}
	// The copy the projection is placed from lives in the state folder of the
	// daemon, and a second projection of the same folder changes nothing.
	if _, err := os.Lstat(builtinSkillsDir(dir)); err != nil {
		t.Errorf("the daemon materialised no builtin skill: %v", err)
	}
	again, err := d.syncAccountCapabilities(account.ID, false)
	if err != nil {
		t.Fatalf("syncAccountCapabilities() error = %v", err)
	}
	if again.Status != client.SkillSyncStatusSynced || len(again.Items) != 1 {
		t.Fatalf("the second projection = %+v, want the same answer", again)
	}
}

// TestCatalogAgentReceivesCapAndDispatchServersAndConditionalPrelude pins P0-1
// and P0-3 together: a provider whose static SupportsDynamicMCP is false (such
// as a catalog agent) still receives honeycomb-cap and honeycomb-dispatch on
// launch.MCPServers, and launchFor renders the prelude after mounting so turning
// AgentDispatch off removes dispatch tool rules from the prelude.
func TestCatalogAgentReceivesCapAndDispatchServersAndConditionalPrelude(t *testing.T) {
	d := startAgentDaemon(t)
	if err := d.daemon.acp.matrix.Register(acp.ProviderCapabilities{
		ID:          "catalog-probe",
		DisplayName: "Catalog Probe",
		Command:     os.Args[0],
	}); err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	var session client.Session
	d.call(client.MethodSessionCreate, map[string]string{
		"projectId": d.project.ID,
		"title":     "Catalog check",
		"agent":     "catalog-probe",
	}, &session)
	stored := agentsession.Session{
		ID:          session.ID,
		Agent:       "catalog-probe",
		ProjectRoot: d.daemon.projectRoot(d.project.ID),
	}

	launch, err := d.daemon.launchFor(testContext(t), stored)
	if err != nil {
		t.Fatalf("launchFor() error = %v", err)
	}
	t.Cleanup(func() {
		if launch.Ended != nil {
			launch.Ended()
		}
	})
	var names []string
	for _, spec := range launch.MCPServers {
		names = append(names, spec.Name)
	}
	if !slices.Contains(names, capServerName) || !slices.Contains(names, dispatchServerName) {
		t.Fatalf("launch.MCPServers = %v, want both %q and %q", names, capServerName, dispatchServerName)
	}
	if !strings.Contains(launch.Prelude, "start_swarm_batch") || !strings.Contains(launch.Prelude, "hivework_*") {
		t.Fatalf("launch.Prelude with dispatch on is missing expected tool guidance:\n%s", launch.Prelude)
	}

	if _, err := d.client.SetAgentDispatch(testContext(t), false); err != nil {
		t.Fatalf("SetAgentDispatch(false) error = %v", err)
	}
	launchOff, err := d.daemon.launchFor(testContext(t), stored)
	if err != nil {
		t.Fatalf("launchFor(dispatch off) error = %v", err)
	}
	t.Cleanup(func() {
		if launchOff.Ended != nil {
			launchOff.Ended()
		}
	})
	if strings.Contains(launchOff.Prelude, "start_swarm_batch") || strings.Contains(launchOff.Prelude, "wait_tasks") || strings.Contains(launchOff.Prelude, "start_task") {
		t.Fatalf("launch.Prelude with dispatch off must omit dispatch tool rules:\n%s", launchOff.Prelude)
	}
	if !strings.Contains(launchOff.Prelude, "hivework_*") {
		t.Fatalf("launch.Prelude with cap broker on must keep hivework_* guidance:\n%s", launchOff.Prelude)
	}

	// Standard provider without dynamic MCP or native account bridge (e.g.
	// openclaw) must not be told to call hivework_* or dispatch tools.
	openClawSess, _, err := d.daemon.sessions.Add(client.Session{
		ID:        "openclaw-no-mcp",
		ProjectID: d.project.ID,
		Agent:     "openclaw",
	}, nil)
	if err != nil {
		t.Fatalf("sessions.Add(openclaw) error = %v", err)
	}
	openClawLaunch, err := d.daemon.launchFor(testContext(t), agentsession.Session{
		ID:          openClawSess.ID,
		Agent:       "openclaw",
		ProjectRoot: d.daemon.projectRoot(d.project.ID),
	})
	if err != nil {
		t.Fatalf("launchFor(openclaw) error = %v", err)
	}
	t.Cleanup(func() {
		if openClawLaunch.Ended != nil {
			openClawLaunch.Ended()
		}
	})
	if strings.Contains(openClawLaunch.Prelude, "hivework_") || strings.Contains(openClawLaunch.Prelude, "start_swarm_batch") || strings.Contains(openClawLaunch.Prelude, "## Skill index") {
		t.Fatalf("launch.Prelude for standard non-dynamic-MCP provider must omit unmounted tool rules:\n%s", openClawLaunch.Prelude)
	}
}
