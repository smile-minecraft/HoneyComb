package acpserver

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

func TestInitializeReportsCapabilities(t *testing.T) {
	broker := newTestBroker(t, &stubClient{answer: "ok"})
	_, client := startServer(t, broker, nil)

	result := resultOf(t, client.call(MethodInitialize, map[string]any{"protocolVersion": 1}))
	if got, _ := result["protocolVersion"].(float64); int(got) != DefaultProtocolVersion {
		t.Fatalf("protocolVersion = %v, want %d", result["protocolVersion"], DefaultProtocolVersion)
	}
	capabilities, ok := result["agentCapabilities"].(map[string]any)
	if !ok {
		t.Fatalf("agentCapabilities = %v, want an object", result["agentCapabilities"])
	}
	if loadSession, _ := capabilities["loadSession"].(bool); !loadSession {
		t.Fatal("agentCapabilities.loadSession = false, want true")
	}
	info, ok := result["agentInfo"].(map[string]any)
	if !ok {
		t.Fatalf("agentInfo = %v, want an object", result["agentInfo"])
	}
	if info["name"] != swarm.Name {
		t.Fatalf("agentInfo.name = %v, want %q", info["name"], swarm.Name)
	}
	if info["version"] != swarm.Version {
		t.Fatalf("agentInfo.version = %v, want %q", info["version"], swarm.Version)
	}
	if methods, ok := result["authMethods"].([]any); !ok || len(methods) != 0 {
		t.Fatalf("authMethods = %v, want an empty list", result["authMethods"])
	}
}

func TestSessionNewRequiresNoAttribution(t *testing.T) {
	broker := newTestBroker(t, &stubClient{answer: "ok"})
	server, client := startServer(t, broker, nil)

	sessionID := client.mustStartSession(map[string]any{"cwd": t.TempDir()})
	snapshot, ok := server.SessionSnapshot(sessionID)
	if !ok {
		t.Fatal("session/new did not register the session")
	}
	if snapshot.WorktreePath == "" {
		t.Fatal("the session worktree path defaults to the request cwd")
	}
	if snapshot.Role != string(protocol.RoleWorker) {
		t.Fatalf("session role = %q, want the worker role", snapshot.Role)
	}
}

func TestSessionNewAcceptsACPMCPServers(t *testing.T) {
	broker := newTestBroker(t, &stubClient{answer: "ok"})
	server, client := startServer(t, broker, nil)
	sessionID := client.mustStartSession(map[string]any{
		"cwd": t.TempDir(),
		"mcpServers": []map[string]any{
			{"name": "broker", "command": "broker", "args": []string{}, "env": []map[string]string{{"name": "ACTOR", "value": "workbee"}}},
			{"name": "remote", "type": "http", "url": "https://example.com/mcp", "headers": []map[string]string{{"name": "X-Test", "value": "fixture"}}},
			{"name": "legacy", "command": "legacy", "env": map[string]string{"LEGACY": "yes"}},
		},
	})
	snapshot, ok := server.SessionSnapshot(sessionID)
	servers := snapshot.MCPServers
	if !ok || len(servers) != 3 || servers[0].Command != "broker" || servers[0].Env["ACTOR"] != "workbee" ||
		servers[1].URL != "https://example.com/mcp" || servers[1].Headers["X-Test"] != "fixture" ||
		servers[2].Env["LEGACY"] != "yes" {
		t.Fatalf("session MCP servers = %+v (found %v), want stdio, HTTP and legacy declarations", servers, ok)
	}
}

func TestSessionLoadMCPServersSemantics(t *testing.T) {
	dataDir := t.TempDir()
	worktree := t.TempDir()
	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	defaultServers := []protocol.MCPServerSpec{
		{Name: "default-mcp", Command: "default-bin", Args: []string{"--serve"}, Env: map[string]string{"ROLE": "default"}},
	}

	broker := newTestBroker(t, &stubClient{answer: "ok"})
	server, client := startServer(t, broker, func(cfg *Config) {
		cfg.DataDir = dataDir
		cfg.Defaults.MCPServers = defaultServers
		cfg.Now = func() time.Time { return now }
	})

	sessionID := client.mustStartSession(map[string]any{"cwd": worktree})
	initial, ok := server.SessionSnapshot(sessionID)
	if !ok || len(initial.MCPServers) != 1 || initial.MCPServers[0].Name != "default-mcp" {
		t.Fatalf("initial MCPServers = %+v (found %v), want default-mcp", initial.MCPServers, ok)
	}

	// 1. Omitting mcpServers preserves the existing session MCP servers and UpdatedAt.
	now = now.Add(time.Minute)
	_ = resultOf(t, client.call(MethodSessionLoad, map[string]any{"sessionId": sessionID}))
	afterOmit, ok := server.SessionSnapshot(sessionID)
	if !ok || len(afterOmit.MCPServers) != 1 || afterOmit.MCPServers[0].Name != "default-mcp" {
		t.Fatalf("after omit MCPServers = %+v (found %v), want default-mcp preserved", afterOmit.MCPServers, ok)
	}
	if !afterOmit.UpdatedAt.Equal(initial.UpdatedAt) {
		t.Fatalf("after omit UpdatedAt = %v, want unchanged %v", afterOmit.UpdatedAt, initial.UpdatedAt)
	}

	// 2. Providing non-empty mcpServers refreshes the session and updates UpdatedAt.
	now = now.Add(time.Minute)
	_ = resultOf(t, client.call(MethodSessionLoad, map[string]any{
		"sessionId": sessionID,
		"mcpServers": []map[string]any{
			{
				"name":    "refreshed-mcp",
				"command": "refreshed-bin",
				"args":    []string{"--mode=fast"},
				"env":     []map[string]string{{"name": "TOKEN", "value": "abc"}},
			},
		},
	}))
	afterRefresh, ok := server.SessionSnapshot(sessionID)
	if !ok || len(afterRefresh.MCPServers) != 1 || afterRefresh.MCPServers[0].Name != "refreshed-mcp" || afterRefresh.MCPServers[0].Env["TOKEN"] != "abc" {
		t.Fatalf("after refresh MCPServers = %+v (found %v), want refreshed-mcp", afterRefresh.MCPServers, ok)
	}
	if !afterRefresh.UpdatedAt.Equal(now) {
		t.Fatalf("after refresh UpdatedAt = %v, want %v", afterRefresh.UpdatedAt, now)
	}
	diskRefresh, err := readSnapshot(dataDir, sessionID)
	if err != nil {
		t.Fatalf("readSnapshot after refresh: %v", err)
	}
	if len(diskRefresh.MCPServers) != 1 || diskRefresh.MCPServers[0].Name != "refreshed-mcp" {
		t.Fatalf("disk MCPServers after refresh = %+v, want refreshed-mcp", diskRefresh.MCPServers)
	}

	// 3. Providing an explicit empty array clears MCP servers instead of falling back to Defaults.MCPServers.
	now = now.Add(time.Minute)
	_ = resultOf(t, client.call(MethodSessionLoad, map[string]any{
		"sessionId":  sessionID,
		"mcpServers": []map[string]any{},
	}))
	afterClear, ok := server.SessionSnapshot(sessionID)
	if !ok || len(afterClear.MCPServers) != 0 {
		t.Fatalf("after clear MCPServers = %+v (found %v), want empty slice", afterClear.MCPServers, ok)
	}
	if !afterClear.UpdatedAt.Equal(now) {
		t.Fatalf("after clear UpdatedAt = %v, want %v", afterClear.UpdatedAt, now)
	}
	diskClear, err := readSnapshot(dataDir, sessionID)
	if err != nil {
		t.Fatalf("readSnapshot after clear: %v", err)
	}
	if len(diskClear.MCPServers) != 0 {
		t.Fatalf("disk MCPServers after clear = %+v, want empty", diskClear.MCPServers)
	}
}

func TestSessionMCPServersValidation(t *testing.T) {
	dataDir := t.TempDir()
	worktree := t.TempDir()
	broker := newTestBroker(t, &stubClient{answer: "ok"})
	server, client := startServer(t, broker, func(cfg *Config) {
		cfg.DataDir = dataDir
	})

	invalidNewPayloads := []struct {
		name string
		raw  string
	}{
		{
			name: "missing server name",
			raw:  `{"jsonrpc":"2.0","id":101,"method":"session/new","params":{"cwd":` + jsonQuote(worktree) + `,"mcpServers":[{"command":"broker"}]}}`,
		},
		{
			name: "missing command and url",
			raw:  `{"jsonrpc":"2.0","id":102,"method":"session/new","params":{"cwd":` + jsonQuote(worktree) + `,"mcpServers":[{"name":"broker"}]}}`,
		},
		{
			name: "empty env name in array",
			raw:  `{"jsonrpc":"2.0","id":103,"method":"session/new","params":{"cwd":` + jsonQuote(worktree) + `,"mcpServers":[{"name":"broker","command":"broker","env":[{"name":"","value":"1"}]}]}}`,
		},
		{
			name: "duplicate env name in array",
			raw:  `{"jsonrpc":"2.0","id":104,"method":"session/new","params":{"cwd":` + jsonQuote(worktree) + `,"mcpServers":[{"name":"broker","command":"broker","env":[{"name":"A","value":"1"},{"name":"A","value":"2"}]}]}}`,
		},
		{
			name: "empty header name in object",
			raw:  `{"jsonrpc":"2.0","id":105,"method":"session/new","params":{"cwd":` + jsonQuote(worktree) + `,"mcpServers":[{"name":"remote","url":"https://example.com/mcp","headers":{"   ":"v"}}]}}`,
		},
		{
			name: "duplicate header name in object",
			raw:  `{"jsonrpc":"2.0","id":106,"method":"session/new","params":{"cwd":` + jsonQuote(worktree) + `,"mcpServers":[{"name":"remote","url":"https://example.com/mcp","headers":{"X-A":"1","X-A":"2"}}]}}`,
		},
		{
			name: "empty env value rejected by Validate",
			raw:  `{"jsonrpc":"2.0","id":107,"method":"session/new","params":{"cwd":` + jsonQuote(worktree) + `,"mcpServers":[{"name":"broker","command":"broker","env":[{"name":"A","value":""}]}]}}`,
		},
	}

	for i, tc := range invalidNewPayloads {
		id := float64(101 + i)
		client.writeLine(tc.raw)
		resp := client.response(id)
		rpcErr := errorOf(t, resp)
		if code := errorCode(t, rpcErr); code != codeInvalidParams {
			t.Fatalf("session/new %s: error code = %d, want %d (err: %v)", tc.name, code, codeInvalidParams, rpcErr)
		}
	}

	entries, err := os.ReadDir(filepath.Join(dataDir, SessionDirName))
	if err != nil {
		t.Fatalf("ReadDir sessions: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("invalid session/new wrote %d snapshot(s), want 0", len(entries))
	}

	// Create a valid session and verify invalid session/load returns invalidParams without mutating it.
	sessionID := client.mustStartSession(map[string]any{
		"cwd": worktree,
		"mcpServers": []map[string]any{
			{"name": "valid-mcp", "command": "valid-bin"},
		},
	})

	invalidLoadPayloads := []struct {
		name string
		raw  string
	}{
		{
			name: "missing transport",
			raw:  `{"jsonrpc":"2.0","id":201,"method":"session/load","params":{"sessionId":` + jsonQuote(sessionID) + `,"mcpServers":[{"name":"bad"}]}}`,
		},
		{
			name: "duplicate env name",
			raw:  `{"jsonrpc":"2.0","id":202,"method":"session/load","params":{"sessionId":` + jsonQuote(sessionID) + `,"mcpServers":[{"name":"bad","command":"bin","env":[{"name":"K","value":"1"},{"name":"K","value":"2"}]}]}}`,
		},
		{
			name: "empty header name",
			raw:  `{"jsonrpc":"2.0","id":203,"method":"session/load","params":{"sessionId":` + jsonQuote(sessionID) + `,"mcpServers":[{"name":"bad","url":"https://example.com/mcp","headers":[{"name":"","value":"1"}]}]}}`,
		},
	}

	for i, tc := range invalidLoadPayloads {
		id := float64(201 + i)
		client.writeLine(tc.raw)
		resp := client.response(id)
		rpcErr := errorOf(t, resp)
		if code := errorCode(t, rpcErr); code != codeInvalidParams {
			t.Fatalf("session/load %s: error code = %d, want %d (err: %v)", tc.name, code, codeInvalidParams, rpcErr)
		}
	}

	snapshot, ok := server.SessionSnapshot(sessionID)
	if !ok || len(snapshot.MCPServers) != 1 || snapshot.MCPServers[0].Name != "valid-mcp" {
		t.Fatalf("session MCPServers after invalid loads = %+v (found %v), want valid-mcp preserved", snapshot.MCPServers, ok)
	}
}

func jsonQuote(value string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(value, `\`, `\\`), `"`, `\"`) + `"`
}

func TestSessionPromptStreamsUpdatesAndStripsTrackingComment(t *testing.T) {
	worktree := t.TempDir()
	dataDir := t.TempDir()
	telemetry := &telemetryRecorder{}
	clientStub := &stubClient{answer: "the branch is ready", usage: llmUsage(21, 7)}

	broker := newTestBroker(t, clientStub)
	server, client := startServer(t, broker, func(cfg *Config) {
		cfg.DataDir = dataDir
		cfg.Defaults.Model = testModel
		cfg.Defaults.TelemetrySink = telemetry
	})

	sessionID := client.mustStartSession(map[string]any{
		"cwd":            worktree,
		"projectId":      "project-base",
		"scopePaths":     []string{"workbee/internal/**"},
		"branchName":     "feat/base",
		"allowedPresets": []string{"go test"},
	})

	comment := trackingComment(t, "item-42", "project-42", "feat/tracked", []string{"workbee/pkg/**"})
	prompt := comment + "\nFix the flaky test."
	response := client.response(client.promptCall(sessionID, prompt))
	result := resultOf(t, response)

	if result["stopReason"] != StopEndTurn {
		t.Fatalf("stopReason = %v, want %q (result %v)", result["stopReason"], StopEndTurn, result)
	}
	if result["workbeeStopReason"] != "completed" {
		t.Fatalf("workbeeStopReason = %v, want completed", result["workbeeStopReason"])
	}
	if result["finalMessage"] != "the branch is ready" {
		t.Fatalf("finalMessage = %v, want the model answer", result["finalMessage"])
	}
	if result["workId"] != "item-42" || result["projectId"] != "project-42" || result["branchName"] != "feat/tracked" {
		t.Fatalf("result attribution = %v, want the tracking attribution", result)
	}
	runID, _ := result["runId"].(string)
	if runID == "" {
		t.Fatal("the prompt result carries no run id")
	}

	// The tracking comment is metadata and must never reach the model.
	sent := clientStub.promptOf()
	if strings.Contains(sent, "workbee:") || strings.Contains(sent, "<!--") {
		t.Fatalf("instructions sent to the model = %q, want the comment stripped", sent)
	}
	if sent != "Fix the flaky test." {
		t.Fatalf("instructions sent to the model = %q, want the task text", sent)
	}

	// No project file receives the metadata either.
	entries, err := os.ReadDir(worktree)
	if err != nil {
		t.Fatalf("read worktree: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("worktree entries = %v, want no file written by the server", entries)
	}

	// Progress updates are streamed before the response.
	kinds := client.updateKinds()
	if !containsString(kinds, UpdateAgentMessageChunk) {
		t.Fatalf("session updates = %v, want an agent message chunk", kinds)
	}
	if !containsString(kinds, UpdateProgress) {
		t.Fatalf("session updates = %v, want normalized progress updates", kinds)
	}
	observedKinds := map[string]bool{}
	for _, message := range client.updates() {
		params, _ := message["params"].(map[string]any)
		if params["sessionId"] != sessionID {
			t.Fatalf("session/update sessionId = %v, want %q", params["sessionId"], sessionID)
		}
		update, _ := params["update"].(map[string]any)
		if update["runId"] != runID {
			t.Fatalf("session/update runId = %v, want %q", update["runId"], runID)
		}
		if kind, ok := update["kind"].(string); ok {
			observedKinds[kind] = true
		}
	}
	for _, want := range runEventKinds() {
		if !observedKinds[want] {
			t.Fatalf("streamed update kinds = %v, want %q", observedKinds, want)
		}
	}

	// The attribution reaches the run telemetry.
	records := telemetry.recordsCopy()
	if len(records) != 1 {
		t.Fatalf("telemetry records = %d, want 1", len(records))
	}
	record := records[0]
	if record.WorkID != "item-42" || record.ProjectID != "project-42" || record.BranchName != "feat/tracked" {
		t.Fatalf("telemetry attribution = %+v, want the tracking attribution", record)
	}
	if record.SessionID != runID {
		t.Fatalf("telemetry session = %q, want the run id %q", record.SessionID, runID)
	}
	if record.InputTokens != 21 || record.OutputTokens != 7 {
		t.Fatalf("telemetry tokens = %d/%d, want 21/7", record.InputTokens, record.OutputTokens)
	}

	// The snapshot persists the attribution and the cleaned prompt.
	snapshot, err := readSnapshot(dataDir, sessionID)
	if err != nil {
		t.Fatalf("read session snapshot: %v", err)
	}
	if snapshot.WorkID != "item-42" || snapshot.BranchName != "feat/tracked" {
		t.Fatalf("snapshot attribution = %+v, want the tracking attribution", snapshot)
	}
	if len(snapshot.ScopePaths) != 1 || snapshot.ScopePaths[0] != "workbee/pkg/**" {
		t.Fatalf("snapshot scope = %v, want the tracking scope", snapshot.ScopePaths)
	}
	if len(snapshot.Turns) != 1 {
		t.Fatalf("snapshot turns = %d, want 1", len(snapshot.Turns))
	}
	if snapshot.Turns[0].Prompt != "Fix the flaky test." {
		t.Fatalf("snapshot turn prompt = %q, want the cleaned prompt", snapshot.Turns[0].Prompt)
	}
	if snapshot.Turns[0].RunID != runID {
		t.Fatalf("snapshot turn run id = %q, want %q", snapshot.Turns[0].RunID, runID)
	}
	if snapshot.Tracking == nil || snapshot.Tracking.WorkID != "item-42" {
		t.Fatalf("snapshot tracking = %+v, want the parsed attribution", snapshot.Tracking)
	}

	if _, ok := server.SessionSnapshot(sessionID); !ok {
		t.Fatal("the server lost the session after the prompt")
	}
}

func TestSessionLoadResumesExistingSnapshot(t *testing.T) {
	worktree := t.TempDir()
	dataDir := t.TempDir()

	firstBroker := newTestBroker(t, &stubClient{answer: "first answer"})
	_, firstClient := startServer(t, firstBroker, func(cfg *Config) {
		cfg.DataDir = dataDir
		cfg.Defaults.Model = testModel
	})
	sessionID := firstClient.mustStartSession(map[string]any{
		"cwd":        worktree,
		"workId":     "item-7",
		"branchName": "feat/resume",
	})
	resultOf(t, firstClient.response(firstClient.promptCall(sessionID, "first turn")))
	if err := firstClient.in.Close(); err != nil {
		t.Fatalf("close first client input: %v", err)
	}

	// A fresh server, broker and process state resume the session from disk.
	secondBroker := newTestBroker(t, &stubClient{answer: "second answer"})
	server, secondClient := startServer(t, secondBroker, func(cfg *Config) {
		cfg.DataDir = dataDir
		cfg.Defaults.Model = testModel
	})
	loaded := resultOf(t, secondClient.call(MethodSessionLoad, map[string]any{"sessionId": sessionID}))
	if loaded["sessionId"] != sessionID {
		t.Fatalf("session/load sessionId = %v, want %q", loaded["sessionId"], sessionID)
	}
	if resumed, _ := loaded["loaded"].(bool); !resumed {
		t.Fatalf("session/load loaded = %v, want true", loaded["loaded"])
	}
	if turns, _ := loaded["turns"].(float64); int(turns) != 1 {
		t.Fatalf("session/load turns = %v, want 1", loaded["turns"])
	}
	if loaded["workId"] != "item-7" || loaded["branchName"] != "feat/resume" {
		t.Fatalf("session/load attribution = %v, want the snapshot attribution", loaded)
	}

	// The resumed session continues in place instead of starting over.
	result := resultOf(t, secondClient.response(secondClient.promptCall(sessionID, "second turn")))
	if result["finalMessage"] != "second answer" {
		t.Fatalf("resumed prompt finalMessage = %v, want the new answer", result["finalMessage"])
	}
	snapshot, ok := server.SessionSnapshot(sessionID)
	if !ok {
		t.Fatal("the resumed session is missing from the server")
	}
	if len(snapshot.Turns) != 2 {
		t.Fatalf("resumed snapshot turns = %d, want 2", len(snapshot.Turns))
	}
	if snapshot.Turns[0].Prompt != "first turn" || snapshot.Turns[1].Prompt != "second turn" {
		t.Fatalf("resumed snapshot turns = %+v, want both turns in order", snapshot.Turns)
	}
	if snapshot.WorkID != "item-7" || snapshot.BranchName != "feat/resume" {
		t.Fatalf("resumed attribution = %+v, want the attribution of the snapshot", snapshot)
	}
}

func TestSessionLoadUnknownSessionReportsError(t *testing.T) {
	broker := newTestBroker(t, &stubClient{answer: "ok"})
	_, client := startServer(t, broker, func(cfg *Config) { cfg.DataDir = t.TempDir() })

	rpcErr := errorOf(t, client.call(MethodSessionLoad, map[string]any{"sessionId": "session-missing"}))
	if code := errorCode(t, rpcErr); code != codeSessionMissing {
		t.Fatalf("session/load error code = %d, want %d", code, codeSessionMissing)
	}
	if message, _ := rpcErr["message"].(string); !strings.Contains(message, "session-missing") {
		t.Fatalf("session/load error message = %q, want the session id", message)
	}
	data, ok := rpcErr["data"].(map[string]any)
	if !ok {
		t.Fatalf("session/load error data = %v, want diagnostics", rpcErr["data"])
	}
	if data["sessionId"] != "session-missing" {
		t.Fatalf("session/load error data = %v, want the session id", data)
	}
}

func TestSessionLoadRejectsUnsafeSessionID(t *testing.T) {
	broker := newTestBroker(t, &stubClient{answer: "ok"})
	dataDir := t.TempDir()
	_, client := startServer(t, broker, func(cfg *Config) { cfg.DataDir = dataDir })

	rpcErr := errorOf(t, client.call(MethodSessionLoad, map[string]any{"sessionId": "../../etc/passwd"}))
	if code := errorCode(t, rpcErr); code != codeSessionMissing {
		t.Fatalf("session/load error code = %d, want %d", code, codeSessionMissing)
	}
	if validSessionID("../../etc/passwd") {
		t.Fatal("validSessionID accepted a path traversal session id")
	}

	// Write a valid snapshot file one directory above the sessions folder and
	// verify session/load refuses to traverse to it.
	escapePath := filepath.Join(dataDir, "escape.json")
	escapeBody := `{"sessionId":"session-escape","cwd":"` + filepath.ToSlash(dataDir) + `"}`
	if err := os.WriteFile(escapePath, []byte(escapeBody), 0o600); err != nil {
		t.Fatalf("write escape snapshot: %v", err)
	}
	rpcErr = errorOf(t, client.call(MethodSessionLoad, map[string]any{"sessionId": "../escape"}))
	if code := errorCode(t, rpcErr); code != codeSessionMissing {
		t.Fatalf("session/load traversal error code = %d, want %d", code, codeSessionMissing)
	}
}

func TestSessionPromptUnknownSessionReportsError(t *testing.T) {
	broker := newTestBroker(t, &stubClient{answer: "ok"})
	_, client := startServer(t, broker, nil)

	rpcErr := errorOf(t, client.call(MethodSessionPrompt, map[string]any{
		"sessionId": "session-missing",
		"prompt":    []map[string]any{{"type": "text", "text": "do the work"}},
	}))
	if code := errorCode(t, rpcErr); code != codeSessionMissing {
		t.Fatalf("session/prompt error code = %d, want %d", code, codeSessionMissing)
	}
}

func TestSessionPromptRejectsAnEmptyTask(t *testing.T) {
	broker := newTestBroker(t, &stubClient{answer: "ok"})
	_, client := startServer(t, broker, nil)
	sessionID := client.mustStartSession(map[string]any{"cwd": t.TempDir()})

	comment := trackingComment(t, "item-1", "project-1", "feat/x", nil)
	rpcErr := errorOf(t, client.call(MethodSessionPrompt, map[string]any{
		"sessionId": sessionID,
		"prompt":    []map[string]any{{"type": "text", "text": comment}},
	}))
	if code := errorCode(t, rpcErr); code != codeInvalidParams {
		t.Fatalf("session/prompt error code = %d, want %d", code, codeInvalidParams)
	}
	if _, err := broker.ListActive(context.Background()); err != nil {
		t.Fatalf("ListActive: %v", err)
	}
	if active, _ := broker.ListActive(context.Background()); len(active) != 0 {
		t.Fatalf("active runs = %d, want no run for an empty task", len(active))
	}
}

func TestSessionCancelStopsTheActiveRun(t *testing.T) {
	gate := make(chan struct{})
	defer close(gate)
	broker := newTestBroker(t, &stubClient{answer: "late answer", gate: gate})
	_, client := startServer(t, broker, nil)
	sessionID := client.mustStartSession(map[string]any{"cwd": t.TempDir()})

	promptID := client.promptCall(sessionID, "do the work")
	waitForRun(t, broker)

	deadline := time.Now().Add(10 * time.Second)
	canceled := false
	for !canceled {
		result := resultOf(t, client.call(MethodSessionCancel, map[string]any{"sessionId": sessionID}))
		canceled, _ = result["canceled"].(bool)
		if canceled {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("session/cancel never observed the active run")
		}
		time.Sleep(2 * time.Millisecond)
	}

	result := resultOf(t, client.response(promptID))
	if result["stopReason"] != StopCancelled {
		t.Fatalf("stopReason = %v, want %q", result["stopReason"], StopCancelled)
	}
	if result["state"] != string(swarm.StateCanceled) {
		t.Fatalf("state = %v, want %q", result["state"], swarm.StateCanceled)
	}
	if metrics := broker.Metrics(); metrics.CanceledTotal != 1 {
		t.Fatalf("canceled total = %d, want 1", metrics.CanceledTotal)
	}

	// A late cancel of an idle session is answered, not refused.
	result = resultOf(t, client.call(MethodSessionCancel, map[string]any{"sessionId": sessionID}))
	if canceledFlag, _ := result["canceled"].(bool); canceledFlag {
		t.Fatalf("cancel of an idle session = %v, want canceled false", result)
	}
}

func TestSessionPromptRejectsConcurrentPromptOnSameSession(t *testing.T) {
	gate := make(chan struct{})
	defer close(gate)
	broker := newTestBroker(t, &stubClient{answer: "ok", gate: gate})
	_, client := startServer(t, broker, nil)
	sessionID := client.mustStartSession(map[string]any{"cwd": t.TempDir()})

	promptID := client.promptCall(sessionID, "first prompt")
	waitForRun(t, broker)

	deadline := time.Now().Add(10 * time.Second)
	for {
		response := client.call(MethodSessionPrompt, map[string]any{
			"sessionId": sessionID,
			"prompt":    []map[string]any{{"type": "text", "text": "second prompt"}},
		})
		if _, isErr := response["error"]; isErr {
			if code := errorCode(t, errorOf(t, response)); code != codeInvalidRequest {
				t.Fatalf("concurrent prompt error code = %d, want %d", code, codeInvalidRequest)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the session accepted a second concurrent prompt")
		}
		time.Sleep(2 * time.Millisecond)
	}

	_ = client.call(MethodSessionCancel, map[string]any{"sessionId": sessionID})
	client.response(promptID)
	waitForIdle(t, broker)
}

// TestSessionPromptReservesActiveRunBeforeSpawn pins the window between the run
// the broker registered and the handle the server receives: a second
// session/prompt of the same session must be refused at once, not answered
// after a second run was started next to the first one.
func TestSessionPromptReservesActiveRunBeforeSpawn(t *testing.T) {
	gate := make(chan struct{})
	defer close(gate)
	inner := newTestBroker(t, &stubClient{answer: "ok", gate: gate})
	broker := newSpawnBarrierBroker(inner)
	defer broker.releaseSpawn()
	_, client := startServer(t, broker, nil)
	sessionID := client.mustStartSession(map[string]any{"cwd": t.TempDir()})

	promptID := client.promptCall(sessionID, "first prompt")
	select {
	case <-broker.registered:
	case <-time.After(10 * time.Second):
		t.Fatal("the broker never registered the first run")
	}

	// The first run is already active in the broker while its handle has not
	// reached the prompt handler yet.
	secondID := client.sendRequest(MethodSessionPrompt, map[string]any{
		"sessionId": sessionID,
		"prompt":    []map[string]any{{"type": "text", "text": "second prompt"}},
	})
	response, answered := client.waitForWithin(5*time.Second, func(messages []map[string]any) (map[string]any, bool) {
		return responseMessage(messages, secondID)
	})
	if !answered {
		t.Fatal("a second session/prompt was accepted while the first run was already active")
	}
	rpcErr := errorOf(t, response)
	if code := errorCode(t, rpcErr); code != codeInvalidRequest {
		t.Fatalf("concurrent prompt error code = %d, want %d", code, codeInvalidRequest)
	}
	data, _ := rpcErr["data"].(map[string]any)
	if data["sessionId"] != sessionID {
		t.Fatalf("concurrent prompt error data sessionId = %v, want %q", data["sessionId"], sessionID)
	}
	reservedRunID, _ := data["runId"].(string)
	if reservedRunID == "" {
		t.Fatalf("concurrent prompt error data = %v, want the reserved run id", data)
	}
	if active, err := inner.ListActive(context.Background()); err != nil {
		t.Fatalf("ListActive: %v", err)
	} else if len(active) != 1 {
		t.Fatalf("active runs = %d, want the single run of the first prompt", len(active))
	}

	broker.releaseSpawn()
	_ = client.call(MethodSessionCancel, map[string]any{"sessionId": sessionID})
	result := resultOf(t, client.response(promptID))
	if result["runId"] != reservedRunID {
		t.Fatalf("first prompt runId = %v, want the refused prompt to report %q", result["runId"], reservedRunID)
	}
	waitForIdle(t, inner)
}

func TestCloseStopsInFlightPromptAndLeavesNoGoroutines(t *testing.T) {
	gate := make(chan struct{})
	defer close(gate)
	broker := newTestBroker(t, &stubClient{answer: "ok", gate: gate})
	before := runtime.NumGoroutine()

	server, client := startServer(t, broker, nil)
	sessionID := client.mustStartSession(map[string]any{"cwd": t.TempDir()})
	promptID := client.promptCall(sessionID, "long running task")
	waitForRun(t, broker)

	closeDone := make(chan struct{})
	go func() {
		_ = server.Close()
		close(closeDone)
	}()
	client.response(promptID)
	<-closeDone
	if err := server.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	waitForIdle(t, broker)
	if err := broker.Close(context.Background()); err != nil {
		t.Fatalf("broker Close: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for runtime.NumGoroutine() > before+3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > before+3 {
		t.Fatalf("goroutines after Close = %d, want at most %d", got, before+3)
	}
}

func TestUnknownMethodAndMalformedMessageAreReported(t *testing.T) {
	broker := newTestBroker(t, &stubClient{answer: "ok"})
	_, client := startServer(t, broker, nil)

	rpcErr := errorOf(t, client.call("session/unknown", nil))
	if code := errorCode(t, rpcErr); code != codeMethodNotFound {
		t.Fatalf("unknown method error code = %d, want %d", code, codeMethodNotFound)
	}

	client.writeLine("{not json")
	message := client.waitFor(10*time.Second, func(messages []map[string]any) (map[string]any, bool) {
		for _, candidate := range messages {
			if rpcErr, ok := candidate["error"].(map[string]any); ok {
				if code, _ := rpcErr["code"].(float64); int(code) == codeParseError {
					return candidate, true
				}
			}
		}
		return nil, false
	})
	if _, ok := message["error"]; !ok {
		t.Fatalf("parse error message = %v, want an error object", message)
	}
}

func TestNewValidatesRequiredFields(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("New without a broker succeeded, want an error")
	}
	broker := newTestBroker(t, &stubClient{answer: "ok"})
	if _, err := New(Config{Broker: broker}); err == nil {
		t.Fatal("New without streams succeeded, want an error")
	}
}

func TestSessionCancelNotificationIsAccepted(t *testing.T) {
	broker := newTestBroker(t, &stubClient{answer: "ok"})
	_, client := startServer(t, broker, nil)
	sessionID := client.mustStartSession(map[string]any{"cwd": t.TempDir()})

	client.sendNotification(MethodSessionCancel, map[string]any{"sessionId": sessionID})
	// The server stays healthy after a notification.
	if result := resultOf(t, client.call(MethodInitialize, nil)); result["protocolVersion"] == nil {
		t.Fatalf("initialize after a cancel notification = %v, want a protocol version", result)
	}
}

func TestSessionNewDefaultsProjectAndScope(t *testing.T) {
	worktree := t.TempDir()
	broker := newTestBroker(t, &stubClient{answer: "answer"})
	server, client := startServer(t, broker, nil)
	sessionID := client.mustStartSession(map[string]any{"cwd": worktree})

	snapshot, ok := server.SessionSnapshot(sessionID)
	if !ok {
		t.Fatal("session/new did not register the session")
	}
	if snapshot.ProjectID != filepath.Base(worktree) {
		t.Fatalf("session project id = %q, want the worktree base name %q", snapshot.ProjectID, filepath.Base(worktree))
	}
	if len(snapshot.ScopePaths) != 0 {
		t.Fatalf("session scope = %v, want no explicit scope", snapshot.ScopePaths)
	}

	// A session without an explicit scope still runs, under the worktree scope.
	result := resultOf(t, client.response(client.promptCall(sessionID, "do the task")))
	if result["state"] != string(swarm.StateCompleted) {
		t.Fatalf("state = %v, want completed (error %v)", result["state"], result["error"])
	}
	if result["projectId"] != filepath.Base(worktree) {
		t.Fatalf("prompt project id = %v, want %q", result["projectId"], filepath.Base(worktree))
	}
	if result["finalMessage"] != "answer" {
		t.Fatalf("finalMessage = %v, want the model answer", result["finalMessage"])
	}
}

// readSnapshot reads one persisted session snapshot from dataDir.
func readSnapshot(dataDir string, sessionID string) (SessionSnapshot, error) {
	raw, err := os.ReadFile(filepath.Join(dataDir, SessionDirName, sessionID+sessionFileExt))
	if err != nil {
		return SessionSnapshot{}, err
	}
	var snapshot SessionSnapshot
	if err := jsonUnmarshal(raw, &snapshot); err != nil {
		return SessionSnapshot{}, err
	}
	return snapshot, nil
}

// containsString reports whether values holds want.
func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
