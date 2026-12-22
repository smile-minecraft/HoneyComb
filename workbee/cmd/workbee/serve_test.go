package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// lines splits a captured stream into decoded JSON-RPC messages.
func lines(t *testing.T, payload string) []map[string]any {
	t.Helper()
	messages := make([]map[string]any, 0, 4)
	for _, line := range strings.Split(payload, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		var decoded map[string]any
		if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
			t.Fatalf("decode %q: %v", trimmed, err)
		}
		messages = append(messages, decoded)
	}
	return messages
}

// byID finds the message with the given id.
func byID(t *testing.T, messages []map[string]any, id float64) map[string]any {
	t.Helper()
	for _, message := range messages {
		if value, ok := message["id"].(float64); ok && value == id {
			return message
		}
	}
	t.Fatalf("no message with id %v in %v", id, messages)
	return nil
}

func TestMCPCommandServesTheProtocolOnStdio(t *testing.T) {
	clearProviderEnv(t)
	worktree := t.TempDir()
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"bee_broker_info","arguments":{}}}`,
	}, "\n") + "\n"
	io0, out, errOut := bufferStreams(input)

	code := dispatch([]string{"mcp", "--data-dir", tempDir(t), "--worktree", worktree, "--model", "claude-sonnet-4-5"}, io0)

	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, errOut.String())
	}
	messages := lines(t, out.String())
	if len(messages) != 3 {
		t.Fatalf("server sent %d messages, want 3: %q", len(messages), out.String())
	}

	initialized := byID(t, messages, 1)
	result, ok := initialized["result"].(map[string]any)
	if !ok {
		t.Fatalf("initialize response = %v, want a result", initialized)
	}
	if _, present := result["capabilities"]; !present {
		t.Fatalf("initialize result = %v, want capabilities", result)
	}

	listed := byID(t, messages, 2)
	result, ok = listed["result"].(map[string]any)
	if !ok {
		t.Fatalf("tools/list response = %v, want a result", listed)
	}
	tools, ok := result["tools"].([]any)
	if !ok || len(tools) != 4 {
		t.Fatalf("tools/list result = %v, want four tools", result)
	}

	called := byID(t, messages, 3)
	result, ok = called["result"].(map[string]any)
	if !ok {
		t.Fatalf("tools/call response = %v, want a result", called)
	}
	structured, ok := result["structuredContent"].(map[string]any)
	if !ok {
		t.Fatalf("tool result = %v, want structured content", result)
	}
	if structured["maxConcurrentBees"] != float64(32) || structured["execSemaphoreCapacity"] != float64(8) {
		t.Fatalf("broker metrics = %v, want the documented limits", structured)
	}
}

func TestACPCommandServesTheProtocolOnStdio(t *testing.T) {
	clearProviderEnv(t)
	cwdJSON, err := json.Marshal(t.TempDir())
	if err != nil {
		t.Fatalf("encode the session cwd: %v", err)
	}
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1}}`,
		`{"jsonrpc":"2.0","id":2,"method":"session/new","params":{"cwd":` + string(cwdJSON) + `,"mcpServers":[]}}`,
		`{"jsonrpc":"2.0","id":3,"method":"session/load","params":{"sessionId":"sess-missing"}}`,
	}, "\n") + "\n"
	io0, out, errOut := bufferStreams(input)

	code := dispatch([]string{"acp", "--data-dir", tempDir(t), "--model", "claude-sonnet-4-5"}, io0)

	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, errOut.String())
	}
	messages := lines(t, out.String())
	if len(messages) != 3 {
		t.Fatalf("server sent %d messages, want 3: %q", len(messages), out.String())
	}

	initialized := byID(t, messages, 1)
	result, ok := initialized["result"].(map[string]any)
	if !ok {
		t.Fatalf("initialize response = %v, want a result", initialized)
	}
	if _, present := result["agentCapabilities"]; !present {
		t.Fatalf("initialize result = %v, want agent capabilities", result)
	}

	created := byID(t, messages, 2)
	result, ok = created["result"].(map[string]any)
	if !ok {
		t.Fatalf("session/new response = %v, want a result", created)
	}
	if sessionID, _ := result["sessionId"].(string); sessionID == "" {
		t.Fatalf("session/new result = %v, want a session id", result)
	}

	missing := byID(t, messages, 3)
	if _, present := missing["error"]; !present {
		t.Fatalf("session/load response = %v, want an error for the missing session", missing)
	}
}

func TestServeCommandsRejectAnUnknownFlag(t *testing.T) {
	for _, command := range []string{"acp", "mcp"} {
		io0, _, errOut := bufferStreams("")
		if code := dispatch([]string{command, "--turbo"}, io0); code != exitUsage {
			t.Fatalf("%s exit code = %d, want %d", command, code, exitUsage)
		}
		if !strings.Contains(errOut.String(), "turbo") {
			t.Fatalf("%s stderr = %q, want the unknown flag error", command, errOut.String())
		}
	}
}

// tempDir reports a temporary directory for one stdio server command.
func tempDir(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}
