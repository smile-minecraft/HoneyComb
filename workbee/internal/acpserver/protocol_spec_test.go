package acpserver

import (
	"encoding/json"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/agent"
)

// updatesOfKind reports the update objects of one sessionUpdate kind in the
// order the server sent them.
func updatesOfKind(client *testClient, kind string) []map[string]any {
	updates := make([]map[string]any, 0, 4)
	for _, message := range client.updates() {
		params, _ := message["params"].(map[string]any)
		update, _ := params["update"].(map[string]any)
		if update["sessionUpdate"] == kind {
			updates = append(updates, update)
		}
	}
	return updates
}

// chunkText reports the text a message chunk carries in its ACP content block.
func chunkText(t *testing.T, update map[string]any) string {
	t.Helper()
	content, ok := update["content"].(map[string]any)
	if !ok {
		t.Fatalf("update = %v, want an ACP content block in content", update)
	}
	if content["type"] != "text" {
		t.Fatalf("content = %v, want a text content block", content)
	}
	text, _ := content["text"].(string)
	return text
}

// TestSessionPromptStreamsTheAnswerInACPContentBlocks pins the ACP shape of an
// agent message chunk: the text of a chunk travels inside a content block, not
// on the update itself, so an ACP client that reads content sees the answer.
func TestSessionPromptStreamsTheAnswerInACPContentBlocks(t *testing.T) {
	broker := newTestBroker(t, &stubClient{answer: "the branch is ready"})
	_, client := startServer(t, broker, nil)
	sessionID := client.mustStartSession(map[string]any{"cwd": t.TempDir()})

	result := resultOf(t, client.response(client.promptCall(sessionID, "ship the branch")))
	if result["finalMessage"] != "the branch is ready" {
		t.Fatalf("finalMessage = %v, want the model answer", result["finalMessage"])
	}

	chunks := updatesOfKind(client, UpdateAgentMessageChunk)
	if len(chunks) == 0 {
		t.Fatalf("session updates = %v, want an agent message chunk", client.updateKinds())
	}
	answer := chunks[len(chunks)-1]
	if got := chunkText(t, answer); got != "the branch is ready" {
		t.Fatalf("agent message chunk text = %q, want the model answer", got)
	}
	if _, flat := answer["text"]; flat {
		t.Fatalf("agent message chunk = %v, want the text inside the content block only", answer)
	}
}

// replayedMessages reports the message chunks a client received as
// "kind:text" pairs in the order they arrived.
func replayedMessages(t *testing.T, client *testClient) []string {
	t.Helper()
	out := make([]string, 0, 8)
	for _, message := range client.updates() {
		params, _ := message["params"].(map[string]any)
		update, _ := params["update"].(map[string]any)
		kind, _ := update["sessionUpdate"].(string)
		if kind != UpdateUserMessageChunk && kind != UpdateAgentMessageChunk {
			continue
		}
		out = append(out, kind+":"+chunkText(t, update))
	}
	return out
}

// chunksPrecedeResponse reports whether every message chunk reached the client
// before the response of one request.
func chunksPrecedeResponse(client *testClient, id float64) bool {
	client.mu.Lock()
	defer client.mu.Unlock()
	response := -1
	for i, message := range client.messages {
		if value, ok := message["id"].(float64); ok && value == id {
			response = i
			break
		}
	}
	if response < 0 {
		return false
	}
	for i, message := range client.messages {
		if i < response {
			continue
		}
		if method, _ := message["method"].(string); method != MethodSessionUpdate {
			continue
		}
		params, _ := message["params"].(map[string]any)
		update, _ := params["update"].(map[string]any)
		kind, _ := update["sessionUpdate"].(string)
		if kind == UpdateUserMessageChunk || kind == UpdateAgentMessageChunk {
			return false
		}
	}
	return true
}

// TestSessionLoadReplaysTheConversation pins the ACP contract of session/load:
// the agent hands the whole conversation of the loaded session back to the
// client with message chunks, so the client shows and continues the same
// transcript the server resumes.
func TestSessionLoadReplaysTheConversation(t *testing.T) {
	dataDir := t.TempDir()
	worktree := t.TempDir()

	firstBroker := newTestBroker(t, &stubClient{answer: "first answer"})
	_, firstClient := startServer(t, firstBroker, func(cfg *Config) {
		cfg.DataDir = dataDir
		cfg.Defaults.Model = testModel
	})
	sessionID := firstClient.mustStartSession(map[string]any{"cwd": worktree})
	resultOf(t, firstClient.response(firstClient.promptCall(sessionID, "first turn")))
	if err := firstClient.in.Close(); err != nil {
		t.Fatalf("close first client input: %v", err)
	}

	// A fresh server resumes the session from disk.
	secondBroker := newTestBroker(t, &stubClient{answer: "second answer"})
	_, secondClient := startServer(t, secondBroker, func(cfg *Config) {
		cfg.DataDir = dataDir
		cfg.Defaults.Model = testModel
	})
	loadID := secondClient.sendRequest(MethodSessionLoad, map[string]any{"sessionId": sessionID})
	resultOf(t, secondClient.response(loadID))

	replayed := replayedMessages(t, secondClient)
	want := []string{
		UpdateUserMessageChunk + ":first turn",
		UpdateAgentMessageChunk + ":first answer",
	}
	if len(replayed) != len(want) {
		t.Fatalf("replayed chunks = %v, want %v", replayed, want)
	}
	for i, expected := range want {
		if replayed[i] != expected {
			t.Fatalf("replayed chunks = %v, want %v", replayed, want)
		}
	}
	if !chunksPrecedeResponse(secondClient, loadID) {
		t.Fatal("the replayed history arrived after the session/load response")
	}
}

// TestNormalizeEventTitlesToolCalls pins the title an ACP tool call update
// carries: ACP requires a title on every tool call, so a client that renders the
// call has something to show.
func TestNormalizeEventTitlesToolCalls(t *testing.T) {
	ev := protocol.Event{
		Kind:    agent.EventRunTool,
		Payload: json.RawMessage(`{"tool":"runPreset","callId":"call-1","preset":"go test"}`),
	}
	update := normalizeEvent("run-1", ev)
	if update.Title != "runPreset" {
		t.Fatalf("title = %q, want the tool name of the call", update.Title)
	}
	encoded, err := json.Marshal(update)
	if err != nil {
		t.Fatalf("marshal update: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("decode update: %v", err)
	}
	if decoded["title"] != "runPreset" {
		t.Fatalf("marshalled update = %s, want a title field", encoded)
	}
	if decoded["toolCallId"] != "call-1" || decoded["status"] != ToolStatusCompleted {
		t.Fatalf("marshalled update = %s, want the tool call id and status", encoded)
	}

	// A call the event did not name still reports a title instead of an empty one.
	unnamed := normalizeEvent("run-1", protocol.Event{Kind: agent.EventRunTool, Payload: json.RawMessage(`{"callId":"call-2"}`)})
	if got := unnamed.Title; got != toolCallUntitled {
		t.Fatalf("title of an unnamed tool call = %q, want %q", got, toolCallUntitled)
	}
}
