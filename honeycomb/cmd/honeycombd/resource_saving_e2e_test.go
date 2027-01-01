package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The rehearsal of the resource budget of one machine, end to end: the real
// daemon, the real capability broker and the real WorkBee bridge are started
// the way a boot of honeycombd starts them, and every saving of the budget is
// read off the counters and the folders of that daemon.

const (
	// embeddedWorkBeeTasks is how many tasks the wave of this rehearsal hands
	// out: sixteen is a full swarm of this project.
	embeddedWorkBeeTasks = 16
	// fakeACPAgentEnv names the folder the fake agents of this rehearsal write
	// the record of their launch into.
	fakeACPAgentEnv = "HONEYCOMB_FAKE_ACP_DIR"
	// fakeUpstreamLaunchEnv names the file a fake upstream MCP server appends
	// one line to every time the pool starts it.
	fakeUpstreamLaunchEnv = "HONEYCOMB_FAKE_UPSTREAM_LAUNCHES"
	// fakeUpstreamServerID is the name of the one upstream MCP server both
	// agents of the dual track rehearsal reach.
	fakeUpstreamServerID = "garden-tools"
	// fakeUpstreamTool is the tool of that server.
	fakeUpstreamTool = "garden_echo"
	// heavyExecutions is how many verifications of this rehearsal run at once.
	heavyExecutions = 8
)

// TestResourceSavingE2EEmbeddedWorkBeeSwarm proves that a wave of sixteen
// WorkBee tasks costs this computer no WorkBee process at all, and that the
// sixteen working copies the wave hands out share the one Go cache below the
// data directory of the daemon.
func TestResourceSavingE2EEmbeddedWorkBeeSwarm(t *testing.T) {
	files := make(map[string]string, embeddedWorkBeeTasks)
	for i := range embeddedWorkBeeTasks {
		files[fmt.Sprintf("roses-%02d.txt", i)] = fmt.Sprintf("red %d\n", i)
	}
	d := startGardenDaemon(t, files)
	if !d.daemon.workBeeRunsInProcess() {
		t.Fatal("WorkBee runs outside this process on this boot, want it inside")
	}
	// No WorkBee executable of this machine is installed, so a task of the wave
	// could not start one even if it tried: the bridge inside this process is
	// the only WorkBee of this boot.
	caps, err := d.daemon.acp.matrix.Lookup(workBeeAgentID)
	if err != nil {
		t.Fatalf("the agent %q is unknown to this daemon: %v", workBeeAgentID, err)
	}
	if _, err := d.daemon.installedAgent(workBeeAgentID, caps); err == nil {
		t.Fatal("a WorkBee executable is installed, so the wave would start one process per task")
	}
	if d.daemon.embeddedWorkBeeBridge() == nil {
		t.Fatal("this boot opened no WorkBee bridge inside this process")
	}
	if got := d.daemon.embeddedWorkBeeSessions(); got != 0 {
		t.Fatalf("embedded WorkBee holds %d conversations before the wave, want 0", got)
	}

	lead := d.open("Plan the garden")
	caller := d.callerOf(lead)
	batch := dispatchToolsOf(d, caller)["start_swarm_batch"]
	tasks := make([]map[string]any, 0, embeddedWorkBeeTasks)
	for i := range embeddedWorkBeeTasks {
		scope := fmt.Sprintf("roses-%02d.txt", i)
		tasks = append(tasks, map[string]any{
			"task":        fmt.Sprintf("read %s and say what colour the rose is", scope),
			"scope_paths": []string{scope},
		})
	}
	if _, err := swarmTool(t, batch, map[string]any{
		"agent": workBeeAgentID, "own_copy": true, "tasks": tasks,
	}); err != nil {
		t.Fatalf("start_swarm_batch error = %v", err)
	}
	var children []client.Session
	d.until("the wave to open sixteen conversations", func() bool {
		children = d.daemon.sessions.Children(lead.ID)
		return len(children) == embeddedWorkBeeTasks
	})

	// Every task of the wave has a working copy of its own, and no two of them
	// share one folder.
	copies := make(map[string]bool, embeddedWorkBeeTasks)
	for _, child := range children {
		record, ok := d.daemon.sessions.Find(child.ID)
		if !ok {
			t.Fatalf("the conversation %s is not stored", child.ID)
		}
		_, worktree := record.workingCopy()
		if worktree == nil {
			t.Fatalf("the task %s has no working copy of its own", child.ID)
		}
		copies[worktree.Path] = true
	}
	if len(copies) != embeddedWorkBeeTasks {
		t.Fatalf("the wave works in %d folders, want %d", len(copies), embeddedWorkBeeTasks)
	}

	// The sixteen folders of one repository share the one Go cache below the
	// data directory of the daemon: a dependency is built once for the wave.
	shared := sharedGoCaches(t, filepath.Join(d.dir, toolCacheDirName))
	if len(shared) != 1 {
		t.Fatalf("the wave shares %d Go caches %v, want one", len(shared), shared)
	}
	if !strings.HasPrefix(shared[0], filepath.Join(d.dir, toolCacheDirName)) {
		t.Fatalf("the shared Go cache %q lives outside the data directory of the daemon", shared[0])
	}
}

// sharedGoCaches lists the Go caches of the shared tool cache of a data
// directory: one folder per repository the daemon has built for.
func sharedGoCaches(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		if entry.Name() == "gocache" {
			found = append(found, path)
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("walk the tool cache %s: %v", root, err)
	}
	return found
}

// TestResourceSavingE2EDualTrackMCP proves that an external agent that takes
// its MCP server over HTTP is pointed at the loopback endpoint of this daemon
// and starts no bridge process, that an agent which takes no HTTP server falls
// back to the stdio bridge, and that both of them reach the one upstream MCP
// server this machine launched once.
func TestResourceSavingE2EDualTrackMCP(t *testing.T) {
	r := startRehearsal(t, map[string]string{"roses.txt": "red\n"})

	// The two external agents of this rehearsal are the two modes of one fake
	// agent, each of them the agent of an added account, so this daemon offers
	// each of them the capability bridge the way it offers one to an account.
	declareFakeCodexAgent(t, r.agentDaemon, true)
	httpAccount := r.addAccount(codexAgentID, "Fake HTTP codex")
	httpSession := r.accountSession("Ask over HTTP", codexAgentID, httpAccount.ID)
	if reply := r.says(httpSession.ID, "say hello over HTTP"); reply == "" {
		t.Fatal("the agent that takes HTTP answered nothing")
	}
	declareFakeCodexAgent(t, r.agentDaemon, false)
	stdioAccount := r.addAccount(codexAgentID, "Fake stdio codex")
	stdioSession := r.accountSession("Ask over stdio", codexAgentID, stdioAccount.ID)
	if reply := r.says(stdioSession.ID, "say hello over stdio"); reply == "" {
		t.Fatal("the agent that takes stdio only answered nothing")
	}

	// The agent that takes HTTP servers was handed the loopback endpoint of this
	// daemon: no command, so nothing for it to start.
	httpSpec := bridgeSpecOf(t, fakeACPRecordOf(t, r.records, "http"), capServerName)
	if strings.TrimSpace(httpSpec.Command) != "" {
		t.Fatalf("the HTTP agent was handed the command %q, want no bridge to start", httpSpec.Command)
	}
	if !strings.HasPrefix(httpSpec.URL, "http://127.0.0.1:") {
		t.Fatalf("the HTTP agent was handed %q, want the loopback endpoint of this daemon", httpSpec.URL)
	}
	// The agent that takes no HTTP server was handed the stdio bridge instead.
	stdioSpec := bridgeSpecOf(t, fakeACPRecordOf(t, r.records, "stdio"), capServerName)
	if strings.TrimSpace(stdioSpec.URL) != "" {
		t.Fatalf("the stdio agent was handed the URL %q, want the stdio bridge", stdioSpec.URL)
	}
	if strings.TrimSpace(stdioSpec.Command) == "" {
		t.Fatal("the stdio agent was handed no command, want the bridge of the capability broker")
	}

	// Both tracks reach the one upstream MCP server, and the pool launched it
	// once for the whole machine.
	listed := mcpHTTPCall(t, httpSpec.URL, "tools/list", map[string]any{})
	if !toolListed(listed, fakeUpstreamTool) {
		t.Fatalf("the HTTP track listed %v, want the tool %q of the upstream", listed, fakeUpstreamTool)
	}
	stdioRecord := fakeACPRecordOf(t, r.records, "stdio")
	token := strings.TrimSpace(stdioRecord.Env[capTokenEnv])
	if token == "" {
		t.Fatal("the stdio agent carries no capability token in its environment")
	}
	bridge := startCapBridge(t, token, strings.TrimSpace(stdioRecord.Env[capSocketEnv]))
	if names := bridge.toolNames(bridge.call("tools/list", nil)); !toolNameListed(names, fakeUpstreamTool) {
		t.Fatalf("the stdio track listed %v, want the tool %q of the upstream", names, fakeUpstreamTool)
	}
	if got := launchCount(t, r.launches); got != 1 {
		t.Fatalf("the upstream MCP server was launched %d times for both tracks, want once", got)
	}
}

// bridgeSpecOf returns the capability bridge of the servers an agent was handed
// over the protocol, read from the record a fake agent wrote.
func bridgeSpecOf(t *testing.T, record fakeACPRecord, name string) fakeMCPServerSpec {
	t.Helper()
	for _, spec := range record.Servers {
		if spec.Name == name {
			return spec
		}
	}
	t.Fatalf("the agent was handed %+v, want the capability bridge %q among them", record.Servers, name)
	return fakeMCPServerSpec{}
}

// toolListed reports whether the answer of a tools/list names a tool.
func toolListed(answer map[string]any, name string) bool {
	result, ok := answer["result"].(map[string]any)
	if !ok {
		return false
	}
	tools, ok := result["tools"].([]any)
	if !ok {
		return false
	}
	for _, entry := range tools {
		tool, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if toolName, _ := tool["name"].(string); strings.HasSuffix(toolName, name) {
			return true
		}
	}
	return false
}

// toolNameListed reports whether one of the listed tool names ends with name.
func toolNameListed(names []string, name string) bool {
	for _, listed := range names {
		if strings.HasSuffix(listed, name) {
			return true
		}
	}
	return false
}

// bridgeTokenOf is the capability token one conversation of this rehearsal
// speaks with, taken from the launch that conversation would start with.
func bridgeTokenOf(t *testing.T, d *agentDaemon, sessionID string) string {
	t.Helper()
	launch := swarmLaunchOf(t, d, sessionID)
	t.Cleanup(func() { swarmEndLaunch(launch) })
	spec, ok := capServerOf(launch)
	if !ok {
		t.Fatalf("the launch of %q carries no capability bridge: %v", sessionID, launch.MCPServers)
	}
	return spec.Env[capTokenEnv]
}

// answerText reads the text out of a tools/call answer of the loopback
// endpoint.
func answerText(t *testing.T, answer map[string]any) string {
	t.Helper()
	result, ok := answer["result"].(map[string]any)
	if !ok {
		t.Fatalf("tools/call answered %v", answer)
	}
	content, ok := result["content"].([]any)
	if !ok {
		t.Fatalf("tools/call answered %v", answer)
	}
	parts := make([]string, 0, len(content))
	for _, entry := range content {
		block, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("tools/call answered %v", answer)
		}
		if text, _ := block["text"].(string); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

// mcpHTTPRequest posts one JSON-RPC request to the loopback HTTP virtual MCP of
// the daemon, so a test can keep several of them in flight at once.
func mcpHTTPRequest(ctx context.Context, url, method string, params any) (map[string]any, error) {
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": method, "params": params,
	})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	var answer map[string]any
	if err := json.Unmarshal(raw, &answer); err != nil {
		return nil, fmt.Errorf("the answer of %s = %q, want JSON-RPC", method, raw)
	}
	return answer, nil
}

// mcpHTTPCall posts one JSON-RPC request to the loopback HTTP virtual MCP of the
// daemon and returns its answer.
func mcpHTTPCall(t *testing.T, url, method string, params any) map[string]any {
	t.Helper()
	answer, err := mcpHTTPRequest(testContext(t), url, method, params)
	if err != nil {
		t.Fatalf("%s over the loopback HTTP virtual MCP: %v", method, err)
	}
	return answer
}

// launchCount is how many times the pool started the upstream MCP server.
func launchCount(t *testing.T, log string) int {
	t.Helper()
	raw, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatalf("read the launch log %s: %v", log, err)
	}
	count := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count
}

// serveFakeUpstream makes the one upstream MCP server of this machine a server
// this test process serves, so the pool launches and reads it for real.
func serveFakeUpstream(t *testing.T, d *Daemon, launches string) {
	t.Helper()
	if err := d.capabilities.SetServers([]ManagedMCPServer{{
		ID:      fakeUpstreamServerID,
		Enabled: true,
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestResourceSavingE2EFakeUpstreamMCP$"},
		Env:     map[string]string{fakeUpstreamLaunchEnv: launches},
	}}); err != nil {
		t.Fatalf("SetServers() error = %v", err)
	}
	if err := d.reconcileCapabilities(); err != nil {
		t.Fatalf("reconcileCapabilities() error = %v", err)
	}
}

// declareFakeCodexAgent makes the agent of the codex accounts of this rehearsal
// the test binary itself, started as the fake agent of that mode: one that takes
// its MCP server over HTTP, or one that takes it over stdio alone. A codex
// account is an account the daemon hands the capability bridge of an isolated
// agent, which is the launch the budget offers its loopback endpoint to.
func declareFakeCodexAgent(t *testing.T, d *agentDaemon, acceptsHTTP bool) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	spec := client.ACPCustomAgent{
		ID: codexAgentID, DisplayName: "Fake codex agent over stdio",
		Command: self, Args: []string{"-test.run=^TestResourceSavingE2EFakeACPAgentStdio$"},
		SupportsDynamicMCP: true,
	}
	if acceptsHTTP {
		spec.DisplayName = "Fake codex agent over HTTP"
		spec.Args = []string{"-test.run=^TestResourceSavingE2EFakeACPAgentHTTP$"}
	}
	d.call(client.MethodACPRegister, spec, nil)
}

// fakeMCPServerSpec is one MCP server as the protocol of agents carries it: a
// server is either a command to start or a URL to reach, and its environment is
// a list of names and values.
type fakeMCPServerSpec struct {
	Type    string             `json:"type,omitempty"`
	Name    string             `json:"name"`
	Command string             `json:"command,omitempty"`
	Args    []string           `json:"args,omitempty"`
	URL     string             `json:"url,omitempty"`
	Env     []fakeMCPNameValue `json:"env,omitempty"`
	Headers []fakeMCPNameValue `json:"headers,omitempty"`
}

// fakeMCPNameValue is one name and value of a server of the protocol of agents.
type fakeMCPNameValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// fakeACPRecord is what one fake agent of this rehearsal wrote down about the
// launch it was given.
type fakeACPRecord struct {
	Mode    string              `json:"mode"`
	PID     int                 `json:"pid"`
	Servers []fakeMCPServerSpec `json:"servers"`
	Env     map[string]string   `json:"env"`
	Prompts []string            `json:"prompts"`
}

// fakeACPRecordOf reads the record the fake agent of one mode wrote.
func fakeACPRecordOf(t *testing.T, dir, mode string) fakeACPRecord {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		matches, err := filepath.Glob(filepath.Join(dir, mode+"-*.json"))
		if err != nil {
			t.Fatalf("look for the record of the %s agent: %v", mode, err)
		}
		if len(matches) > 0 {
			raw, err := os.ReadFile(matches[0])
			if err != nil {
				t.Fatalf("read the record of the %s agent: %v", mode, err)
			}
			var record fakeACPRecord
			if err := json.Unmarshal(raw, &record); err != nil {
				t.Fatalf("decode the record of the %s agent: %v", mode, err)
			}
			if len(record.Servers) > 0 {
				return record
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the %s agent wrote no record of its launch into %s", mode, dir)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestResourceSavingE2EFakeACPAgentHTTP is the external agent of this rehearsal
// that takes its MCP servers over HTTP.
func TestResourceSavingE2EFakeACPAgentHTTP(t *testing.T) {
	serveFakeACPAgent(t, true)
}

// TestResourceSavingE2EFakeACPAgentStdio is the external agent of this rehearsal
// that takes its MCP servers over stdio alone.
func TestResourceSavingE2EFakeACPAgentStdio(t *testing.T) {
	serveFakeACPAgent(t, false)
}

// fakeACPMessage is one JSON-RPC message of the ACP wire.
type fakeACPMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// serveFakeACPAgent speaks ACP on the standard input and output of the process
// the daemon started, records what the launch handed it, and answers every
// prompt with one line of text.
func serveFakeACPAgent(t *testing.T, acceptsHTTP bool) {
	dir := strings.TrimSpace(os.Getenv(fakeACPAgentEnv))
	if dir == "" {
		t.Skip("not started as the fake agent of an end to end test")
	}
	mode := "stdio"
	if acceptsHTTP {
		mode = "http"
	}
	record := fakeACPRecord{
		Mode: mode,
		PID:  os.Getpid(),
		Env: map[string]string{
			capTokenEnv:  os.Getenv(capTokenEnv),
			capSocketEnv: os.Getenv(capSocketEnv),
		},
	}
	reader := bufio.NewScanner(os.Stdin)
	reader.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	encoder := json.NewEncoder(os.Stdout)
	sessionID := fmt.Sprintf("fake-%s-%d", mode, os.Getpid())
	for reader.Scan() {
		line := bytes.TrimSpace(reader.Bytes())
		if len(line) == 0 {
			continue
		}
		var message fakeACPMessage
		if err := json.Unmarshal(line, &message); err != nil {
			continue
		}
		if len(message.ID) == 0 {
			continue
		}
		var result any
		switch message.Method {
		case "initialize":
			result = map[string]any{
				"protocolVersion": 1,
				"agentCapabilities": map[string]any{
					"loadSession":        false,
					"mcpCapabilities":    map[string]any{"http": acceptsHTTP, "sse": false},
					"promptCapabilities": map[string]any{"image": false},
				},
				"agentInfo": map[string]any{"name": "fake-" + mode + "-agent", "version": "1"},
			}
		case "session/new":
			var params struct {
				MCPServers []fakeMCPServerSpec `json:"mcpServers"`
			}
			if err := json.Unmarshal(message.Params, &params); err != nil {
				writeFakeACPError(encoder, message.ID, -32602, err.Error())
				continue
			}
			record.Servers = params.MCPServers
			writeFakeACPRecord(t, dir, record)
			result = map[string]any{"sessionId": sessionID}
		case "session/prompt":
			var params struct {
				Prompt []struct {
					Text string `json:"text"`
				} `json:"prompt"`
			}
			if err := json.Unmarshal(message.Params, &params); err != nil {
				writeFakeACPError(encoder, message.ID, -32602, err.Error())
				continue
			}
			for _, block := range params.Prompt {
				if text := strings.TrimSpace(block.Text); text != "" {
					record.Prompts = append(record.Prompts, text)
				}
			}
			writeFakeACPRecord(t, dir, record)
			_ = encoder.Encode(map[string]any{
				"jsonrpc": "2.0", "method": "session/update",
				"params": map[string]any{
					"sessionId": sessionID,
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": "the fake agent answered"},
					},
				},
			})
			result = map[string]any{"stopReason": "end_turn"}
		default:
			writeFakeACPError(encoder, message.ID, -32601, "the fake agent does not answer "+message.Method)
			continue
		}
		_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": result})
	}
	os.Exit(0)
}

// writeFakeACPError answers one request of the ACP wire with an error.
func writeFakeACPError(encoder *json.Encoder, id json.RawMessage, code int, message string) {
	_ = encoder.Encode(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": message},
	})
}

// writeFakeACPRecord writes the record of a fake agent into place, so the test
// never reads half of it.
func writeFakeACPRecord(t *testing.T, dir string, record fakeACPRecord) {
	t.Helper()
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatalf("encode the record of the %s agent: %v", record.Mode, err)
	}
	path := filepath.Join(dir, fmt.Sprintf("%s-%d.json", record.Mode, record.PID))
	temp := path + ".tmp"
	if err := os.WriteFile(temp, raw, 0o600); err != nil {
		t.Fatalf("write the record of the %s agent: %v", record.Mode, err)
	}
	if err := os.Rename(temp, path); err != nil {
		t.Fatalf("move the record of the %s agent into place: %v", record.Mode, err)
	}
}

// TestResourceSavingE2EFakeUpstreamMCP is the upstream MCP server of this
// rehearsal: it records every launch of the pool and answers the tool the dual
// track rehearsal calls.
func TestResourceSavingE2EFakeUpstreamMCP(t *testing.T) {
	log := strings.TrimSpace(os.Getenv(fakeUpstreamLaunchEnv))
	if log == "" {
		t.Skip("not started as the upstream MCP server of an end to end test")
	}
	if err := appendLine(log, fmt.Sprintf("launch %d", os.Getpid())); err != nil {
		t.Fatalf("record the launch of the upstream MCP server: %v", err)
	}
	reader := bufio.NewScanner(os.Stdin)
	reader.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	encoder := json.NewEncoder(os.Stdout)
	for reader.Scan() {
		line := bytes.TrimSpace(reader.Bytes())
		if len(line) == 0 {
			continue
		}
		var message fakeACPMessage
		if err := json.Unmarshal(line, &message); err != nil {
			continue
		}
		if len(message.ID) == 0 {
			continue
		}
		var result any
		switch message.Method {
		case "initialize":
			result = map[string]any{
				"protocolVersion": "2025-06-18",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": fakeUpstreamServerID, "version": "1"},
			}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{
				"name":        fakeUpstreamTool,
				"description": "says what it was told",
				"inputSchema": map[string]any{
					"type":       "object",
					"properties": map[string]any{"text": map[string]any{"type": "string"}},
				},
			}}}
		case "tools/call":
			var params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			if err := json.Unmarshal(message.Params, &params); err != nil {
				writeFakeACPError(encoder, message.ID, -32602, err.Error())
				continue
			}
			text, _ := params.Arguments["text"].(string)
			if text == "" {
				text = "the upstream answered " + params.Name
			}
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
		case "ping":
			result = map[string]any{}
		default:
			writeFakeACPError(encoder, message.ID, -32601, "the fake upstream does not answer "+message.Method)
			continue
		}
		_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": result})
	}
	os.Exit(0)
}

// rehearsal is one end to end rehearsal of the resource budget of a machine: the
// real daemon with a garden project, one upstream MCP server the pool starts
// itself, and one external agent that is this test binary in the mode of a fake
// agent.
type rehearsal struct {
	*agentDaemon
	// records is the folder the fake agents of this rehearsal write the record
	// of their launch into.
	records string
	// launches is the file the fake upstream MCP server appends one line to
	// every time the pool starts it.
	launches string
}

// startRehearsal starts the daemon of one rehearsal with the files of its garden
// project.
func startRehearsal(t *testing.T, files map[string]string) *rehearsal {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(fakeACPAgentEnv, dir)
	launches := filepath.Join(dir, "upstream-launches.log")
	d := &agentDaemon{t: t, testDaemon: startTestDaemon(t, func(cfg *Config) {
		cfg.DefaultAgent = codexAgentID
	})}
	d.root = gardenRepo(t, files)
	d.call(client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": d.root}, &d.project)
	declareFakeCodexAgent(t, d, true)
	serveFakeUpstream(t, d.daemon, launches)
	return &rehearsal{agentDaemon: d, records: dir, launches: launches}
}

// conversation opens one conversation of the fake external agent and hands back
// the capability bridge that conversation speaks through.
func (r *rehearsal) conversation(t *testing.T, title string) (client.Session, *capBridge) {
	t.Helper()
	var session client.Session
	r.call(client.MethodSessionCreate, map[string]string{
		"projectId": r.project.ID, "title": title, "agent": codexAgentID,
	}, &session)
	if reply := r.says(session.ID, "say hello"); reply == "" {
		t.Fatalf("the agent of the conversation %q answered nothing", title)
	}
	return session, swarmBridge(t, r.agentDaemon, session.ID)
}

// setBudget stores a budget of this machine and lets the daemon enforce it.
func setBudget(t *testing.T, d *agentDaemon, policy protocol.ResourceBudgetPolicy) {
	t.Helper()
	var stored protocol.ResourceBudgetPolicy
	d.call(client.MethodResourceBudgetSet, policy, &stored)
}

// poolHealthOf is what the pool reports about one upstream MCP server.
func poolHealthOf(t *testing.T, d *Daemon, name string) capbroker.HealthStatus {
	t.Helper()
	pool := d.firewall.Pool()
	if pool == nil {
		t.Fatal("this daemon has no capability pool")
	}
	for _, status := range pool.Snapshot() {
		if status.Name == name {
			return status
		}
	}
	t.Fatalf("the pool knows no upstream server %q", name)
	return capbroker.HealthStatus{}
}

// upstreamToolName is the name one conversation calls the tool of the upstream
// server by.
func upstreamToolName(t *testing.T, bridge *capBridge) string {
	t.Helper()
	for _, name := range bridge.toolNames(bridge.call("tools/list", nil)) {
		if strings.HasSuffix(name, fakeUpstreamTool) {
			return name
		}
	}
	t.Fatalf("the conversation lists no tool of the upstream %q", fakeUpstreamTool)
	return ""
}

// TestResourceSavingE2EUpstreamSleepsWhenIdle proves that an upstream MCP server
// nobody used goes to sleep when the walk of the governor finds it idle, that a
// sleeping server still answers the tools it was asked for without being started
// again, and that a call wakes it.
func TestResourceSavingE2EUpstreamSleepsWhenIdle(t *testing.T) {
	r := startRehearsal(t, map[string]string{"roses.txt": "red\n"})
	// One second of idleness is the shortest budget this daemon enforces.
	setBudget(t, r.agentDaemon, protocol.ResourceBudgetPolicy{UpstreamMCPIdleSeconds: 1})
	_, bridge := r.conversation(t, "Read the garden")
	if names := bridge.toolNames(bridge.call("tools/list", nil)); !toolNameListed(names, fakeUpstreamTool) {
		t.Fatalf("the conversation lists %v, want the tool of the upstream", names)
	}
	if got := launchCount(t, r.launches); got != 1 {
		t.Fatalf("the pool launched the upstream %d times before it slept, want once", got)
	}

	// The clock passes the idle time of an upstream server and the walk of the
	// governor runs over what this daemon holds.
	time.Sleep(time.Second + 300*time.Millisecond)
	r.daemon.governor.walk(testContext(t))
	if active := r.daemon.firewall.Pool().ActiveCount(); active != 0 {
		t.Fatalf("%d upstream MCP servers still hold a live connection after their idle time, want none", active)
	}
	if status := poolHealthOf(t, r.daemon, fakeUpstreamServerID); status.Launches != 1 {
		t.Fatalf("the upstream MCP server was launched %d times, want the one launch it took to wake", status.Launches)
	}

	// A sleeping server remembers the tools it was asked for, and listing them
	// starts nothing.
	if names := bridge.toolNames(bridge.call("tools/list", nil)); !toolNameListed(names, fakeUpstreamTool) {
		t.Fatalf("a sleeping upstream lists %v, want the tool it remembers", names)
	}
	if got := launchCount(t, r.launches); got != 1 {
		t.Fatalf("listing the tools of a sleeping upstream launched it %d times, want once", got)
	}

	// A call wakes it.
	tool := upstreamToolName(t, bridge)
	answer := bridge.call("tools/call", map[string]any{
		"name": tool, "arguments": map[string]any{"text": "good morning"},
	})
	if got := bridge.toolText(answer); !strings.Contains(got, "good morning") {
		t.Fatalf("the answer of the woken upstream = %q, want what it was told", got)
	}
	if got := launchCount(t, r.launches); got != 2 {
		t.Fatalf("the pool launched the upstream %d times after one call, want twice", got)
	}
}

// TestResourceSavingE2EToolResultIsTruncatedAndSpilled proves that a result
// larger than the budget of one tool result reaches the agent truncated, and
// that the whole of it is kept in a private file below the data directory.
func TestResourceSavingE2EToolResultIsTruncatedAndSpilled(t *testing.T) {
	r := startRehearsal(t, map[string]string{"roses.txt": "red\n"})
	const limit = 512
	setBudget(t, r.agentDaemon, protocol.ResourceBudgetPolicy{MaxToolResultBytes: limit})
	_, bridge := r.conversation(t, "Read the garden")
	tool := upstreamToolName(t, bridge)

	whole := strings.Repeat("a rose is a rose, ", 400)
	answer := bridge.call("tools/call", map[string]any{
		"name": tool, "arguments": map[string]any{"text": whole},
	})
	text := bridge.toolText(answer)
	if !strings.Contains(text, "tool output truncated") {
		t.Fatalf("the answer carries no truncation notice: %q", text)
	}
	if len(text) >= len(whole) {
		t.Fatalf("the answer of %d bytes reached the agent whole, want it truncated below the %d bytes of the result", len(text), len(whole))
	}
	spill := r.daemon.governor.spillDir()
	if !strings.HasPrefix(spill, r.dir) {
		t.Fatalf("the spill folder %q lives outside the data directory of the daemon %q", spill, r.dir)
	}
	entries, err := os.ReadDir(spill)
	if err != nil {
		t.Fatalf("read the spill folder %s: %v", spill, err)
	}
	if len(entries) == 0 {
		t.Fatalf("the spill folder %s holds no file of the truncated result", spill)
	}
	path := filepath.Join(spill, entries[0].Name())
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat the spill file %s: %v", path, err)
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("the spill file %s is %o, want 0600", path, perm)
		}
	}
	kept, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the spill file %s: %v", path, err)
	}
	if !strings.Contains(string(kept), whole) {
		t.Fatalf("the spill file %s holds %d bytes, want the whole result of %d bytes", path, len(kept), len(whole))
	}
	if !strings.Contains(text, path) {
		t.Fatalf("the answer %q names no file at %s", text, path)
	}
}

// TestResourceSavingE2EHeavyExecutionsQueueOnOneGate proves that eight
// verifications running at once never hold more slots of this machine than the
// budget gives them: every one of them waits for the one gate the whole machine
// shares.
func TestResourceSavingE2EHeavyExecutionsQueueOnOneGate(t *testing.T) {
	// A contract that names no path governs every change of its working copy.
	contracts := `{"version":1,"contracts":[{"id":"greeting","name":"the go tool answers","paths":[],"command":["go","version"],"timeout_seconds":120}]}`
	r := startRehearsal(t, map[string]string{
		"roses.txt":                       "red\n",
		".hivework/verify-contracts.json": contracts,
	})
	// The work of the wave is a change the contracts of this garden govern.
	writeIn(t, r.root, "white-roses.txt", "white\n")
	setBudget(t, r.agentDaemon, protocol.ResourceBudgetPolicy{GlobalHeavyExecSlots: 1})
	session, bridge := r.conversation(t, "Verify the garden")

	type verification struct {
		workID  string
		version int
	}
	eng, err := r.daemon.engine()
	if err != nil {
		t.Fatalf("the engine of the open runtime: %v", err)
	}
	works := make([]verification, 0, heavyExecutions)
	for i := range heavyExecutions {
		answer := bridge.toolText(bridge.call("tools/call", map[string]any{
			"name": capbroker.HiveWorkToolWorkCreate,
			"arguments": map[string]any{
				"title": fmt.Sprintf("Rose %02d", i), "scopePaths": []string{"roses.txt"},
			},
		}))
		var work struct {
			WorkID string `json:"workId"`
		}
		if err := json.Unmarshal([]byte(answer), &work); err != nil {
			t.Fatalf("hivework_work_create = %q, %v", answer, err)
		}
		// The work item is verified in the folder of the garden project, which
		// is a working copy of its own.
		_ = bridge.toolText(bridge.call("tools/call", map[string]any{
			"name": capbroker.HiveWorkToolWorkUpdate,
			"arguments": map[string]any{
				"workId": work.WorkID, "worktreePath": r.root,
			},
		}))
		detail, err := eng.GetWork(testContext(t), work.WorkID)
		if err != nil {
			t.Fatalf("read the work item %s: %v", work.WorkID, err)
		}
		if detail.Work.WorktreePath != r.root {
			t.Fatalf("the work item %s was given working copy %q, want %q", work.WorkID, detail.Work.WorktreePath, r.root)
		}
		works = append(works, verification{workID: work.WorkID, version: detail.Work.Version})
	}

	// The eight verifications run over the loopback endpoint of this daemon, one
	// request each, so eight of them are in flight at the same time.
	endpoint := r.daemon.virtualMCPEndpoint(bridgeTokenOf(t, r.agentDaemon, session.ID))
	if endpoint == "" {
		t.Fatal("this daemon serves no loopback endpoint for the conversation")
	}

	// The one slot of this machine is held, so every verification of the wave
	// has to wait for it.
	gate := r.daemon.execGate
	release, err := gate.Acquire(testContext(t), "the rehearsal of the heavy gate")
	if err != nil {
		t.Fatalf("acquire the one slot of the gate: %v", err)
	}
	verifyCtx, cancelVerify := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancelVerify()
	answers := make([]map[string]any, len(works))
	failures := make([]error, len(works))
	done := make(chan int, len(works))
	for i, work := range works {
		go func() {
			answers[i], failures[i] = mcpHTTPRequest(verifyCtx, endpoint, "tools/call", map[string]any{
				"name": capbroker.HiveWorkToolVerifyRun,
				"arguments": map[string]any{
					"workId": work.workID, "expectedVersion": work.version, "summary": "the roses are red",
				},
			})
			done <- i
		}()
	}
	r.until("the eight verifications to wait for the one slot of this machine", func() bool {
		return gate.Snapshot().Queued == len(works)
	})
	if peak := gate.Snapshot().Peak; peak > 1 {
		t.Fatalf("the gate admitted %d heavy jobs at once, want at most the one slot it has", peak)
	}
	release()
	for range works {
		<-done
	}
	for i := range works {
		if failures[i] != nil {
			t.Fatalf("the verification of %s failed: %v", works[i].workID, failures[i])
		}
		if text := answerText(t, answers[i]); !strings.Contains(text, "greeting") && !strings.Contains(text, "passed") {
			t.Fatalf("the verification of %s answered %q, want the contract it ran", works[i].workID, text)
		}
	}
	snapshot := gate.Snapshot()
	if snapshot.Peak > 1 {
		t.Fatalf("the gate peaked at %d heavy jobs at once, want at most the %d slots it has", snapshot.Peak, snapshot.Capacity)
	}
	if snapshot.Acquires != int64(len(works)+1) {
		t.Fatalf("the gate handed out %d slots, want the %d verifications and the slot this test held", snapshot.Acquires, len(works))
	}
	if snapshot.InUse != 0 || snapshot.Queued != 0 {
		t.Fatalf("the gate holds %+v after the wave, want nothing in use and nothing waiting", snapshot)
	}
}

// TestResourceSavingE2EMemoryEvictionAndWorktreeThrottle proves what the walk of
// the governor gives back to a machine that runs low: a batch of tasks that only
// read takes no working copy at all, the working copy of a finished subagent is
// unloaded from the disk while its transcript stays, and the agent process of a
// resting conversation is frozen so that the next message picks the conversation
// up where it stopped.
func TestResourceSavingE2EMemoryEvictionAndWorktreeThrottle(t *testing.T) {
	ctx := testContext(t)
	d := startGardenDaemon(t, map[string]string{"roses.txt": "red\n"})
	declareWorkBeeAgent(t, d.daemon)
	governor := d.daemon.governor

	lead := d.open("Plan the garden")
	caller := d.callerOf(lead)
	batch := dispatchToolsOf(d, caller)["start_swarm_batch"]
	if _, err := swarmTool(t, batch, map[string]any{
		"agent":    "tester",
		"own_copy": true,
		"tasks": []map[string]any{
			{"task": "say the roses are red", "scope_paths": []string{"roses.txt"}, "read_only": true},
			{"task": "say the roses are red in a copy of their own", "scope_paths": []string{"roses.txt"}},
		},
	}); err != nil {
		t.Fatalf("start_swarm_batch error = %v", err)
	}
	var children []client.Session
	d.until("the batch to open two conversations", func() bool {
		children = d.daemon.sessions.Children(lead.ID)
		return len(children) == 2
	})
	var reading, writing client.Session
	for _, child := range children {
		if d.daemon.sessionIsReadOnly(child.ID) {
			reading = child
			continue
		}
		writing = child
	}
	if reading.ID == "" || writing.ID == "" {
		t.Fatalf("the batch handed out %+v, want one task that reads and one that writes", children)
	}

	// A task that only reads needs no working copy of its own, so the machine
	// keeps no folder for it.
	readingRecord, ok := d.daemon.sessions.Find(reading.ID)
	if !ok {
		t.Fatalf("the reading conversation %s is not stored", reading.ID)
	}
	if _, copy := readingRecord.workingCopy(); copy != nil {
		t.Fatalf("the reading task holds the working copy %+v, want none", copy)
	}
	writingRecord, ok := d.daemon.sessions.Find(writing.ID)
	if !ok {
		t.Fatalf("the writing conversation %s is not stored", writing.ID)
	}
	_, folder := writingRecord.workingCopy()
	if folder == nil {
		t.Fatal("the writing task holds no working copy of its own")
	}

	// Both tasks are done, so their agents rest.
	d.rest(reading.ID)
	d.rest(writing.ID)

	// The agent of the writing task rests, its copy is clean, and the time to
	// live of a clean copy has passed: the walk of the governor unloads the
	// folder from the disk.
	if evicted := d.daemon.agents.EvictIdleLRU(heavyExecutions); evicted == 0 {
		t.Fatal("EvictIdleLRU released no agent process of the batch")
	}
	// Re-age on retry because a trailing session update after EvictIdleLRU can
	// bump UpdatedAt back to now, and Windows can briefly hold the exited
	// child's working directory handle before the copy can be removed.
	age := time.Duration(governor.policy().CleanWorktreeTTLSeconds+600) * time.Second
	before := governor.status().ReapedWorktrees
	for attempt := 0; attempt < 10; attempt++ {
		ageSession(t, d, writing.ID, age)
		governor.walk(ctx)
		if governor.status().ReapedWorktrees > before {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if got := governor.status().ReapedWorktrees; got <= before {
		t.Fatalf("resource.status reports %d working copies taken back, want the clean copy of the writing task among them", got)
	}
	if _, err := os.Lstat(folder.Path); !os.IsNotExist(err) {
		t.Fatalf("the working copy %s of the finished task is still on the disk: %v", folder.Path, err)
	}
	// Nothing of the conversation goes with the folder: the transcript stays and
	// still names the copy it worked in.
	var transcript []client.SessionMessage
	d.call(client.MethodSessionMessages, map[string]string{"sessionId": writing.ID}, &transcript)
	if len(transcript) == 0 {
		t.Fatal("the transcript of the writing task is gone with its working copy")
	}
	stored, ok := d.daemon.sessions.Find(writing.ID)
	if !ok || stored.Session.Worktree == nil {
		t.Fatalf("the conversation forgot the copy it worked in: %+v", stored.Session.Worktree)
	}

	// A machine at the edge of its memory freezes the agent process of a
	// conversation that rests, and the conversation goes on when it is asked
	// again.
	resting := d.open("Read the garden")
	if reply := d.says(resting.ID, "say hello"); reply == "" {
		t.Fatal("the agent of the resting conversation answered nothing")
	}
	if live := d.daemon.agents.LiveProcessCount(); live == 0 {
		t.Fatal("no agent process holds the resting conversation, want one")
	}
	readFreeMemory(governor, 1<<20, 8<<30)
	if !governor.memoryLow() {
		t.Fatal("the governor reads a machine with one mebibyte of eight gigabytes free as anything but low")
	}
	governor.walk(ctx)
	if live := d.daemon.agents.LiveProcessCount(); live != 0 {
		t.Fatalf("%d agent processes still run on a machine that runs low, want the resting one frozen", live)
	}
	if reply := d.says(resting.ID, "say hello again"); reply == "" {
		t.Fatal("the conversation answered nothing after its agent process was frozen")
	}
	var resumed []client.SessionMessage
	d.call(client.MethodSessionMessages, map[string]string{"sessionId": resting.ID}, &resumed)
	seen := make([]string, 0, len(resumed))
	for _, message := range resumed {
		seen = append(seen, message.Text)
	}
	for _, wanted := range []string{"say hello", "say hello again"} {
		if !slices.Contains(seen, wanted) {
			t.Fatalf("the transcript of the resumed conversation is %v, want it to hold %q", seen, wanted)
		}
	}
}

// appendLine adds one line to a log file of this rehearsal.
func appendLine(path, line string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	_, err = file.WriteString(line + "\n")
	return err
}
