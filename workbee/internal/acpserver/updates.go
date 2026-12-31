package acpserver

import (
	"encoding/json"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/agent"
)

// Session update kinds streamed by the server. The three ACP kind names mirror
// the ACP vocabulary; progress carries every other WorkBee run event with its
// original kind and payload so a client loses nothing.
const (
	UpdateAgentMessageChunk = "agent_message_chunk"
	// UpdateUserMessageChunk is the kind the server replays the prompts of a
	// loaded session with.
	UpdateUserMessageChunk = "user_message_chunk"
	UpdateToolCall         = "tool_call"
	UpdateProgress         = "progress"
)

// Tool call statuses reported in a tool_call update.
const (
	ToolStatusCompleted = "completed"
	ToolStatusFailed    = "failed"
)

// toolCallUntitled is the title of a tool call the event did not name.
const toolCallUntitled = "tool"

// ContentBlock is the ACP content block that carries the text of a message
// chunk update.
type ContentBlock struct {
	// Type is the kind of the block. Every chunk of this server carries text.
	Type string `json:"type"`
	// Text is the text of the block.
	Text string `json:"text,omitempty"`
}

// Update is the normalized progress payload of one session/update notification.
type Update struct {
	// SessionUpdate is the kind of the update.
	SessionUpdate string `json:"sessionUpdate"`
	// RunID is the bee run the update belongs to.
	RunID string `json:"runId,omitempty"`
	// Kind is the original WorkBee event kind of a progress update.
	Kind string `json:"kind,omitempty"`
	// Text carries the text of a progress update, for example the steering
	// instruction a session/steer delivered.
	Text string `json:"text,omitempty"`
	// Content carries the text of an agent or user message chunk. ACP puts the
	// text of a chunk inside a content block instead of on the update itself.
	Content *ContentBlock `json:"content,omitempty"`
	// ToolCallID, ToolName and Title identify the tool of a tool call update.
	// Title is the human readable title ACP asks of every tool call.
	ToolCallID string `json:"toolCallId,omitempty"`
	ToolName   string `json:"toolName,omitempty"`
	Title      string `json:"title,omitempty"`
	// Status reports the state of a tool call or of a progress step.
	Status string `json:"status,omitempty"`
	// Detail is the original event payload of a progress update.
	Detail json.RawMessage `json:"detail,omitempty"`
}

// textContent builds the content block of one text chunk.
func textContent(text string) ContentBlock {
	return ContentBlock{Type: "text", Text: text}
}

// agentMessageChunk builds the update of one assistant message. The text of the
// message travels inside the content block, which is where ACP clients read it.
func agentMessageChunk(runID string, text string) Update {
	content := textContent(text)
	return Update{SessionUpdate: UpdateAgentMessageChunk, RunID: runID, Content: &content}
}

// userMessageChunk builds the update of one user message, the shape a
// session/load replays the prompts of the loaded conversation with.
func userMessageChunk(text string) Update {
	content := textContent(text)
	return Update{SessionUpdate: UpdateUserMessageChunk, Content: &content}
}

// normalizeEvent maps one WorkBee run event to a normalized progress update.
func normalizeEvent(runID string, ev protocol.Event) Update {
	switch ev.Kind {
	case agent.EventRunTool:
		var payload struct {
			Tool    string `json:"tool"`
			CallID  string `json:"callId"`
			IsError bool   `json:"isError"`
			Denied  bool   `json:"denied"`
		}
		_ = json.Unmarshal(ev.Payload, &payload)
		status := ToolStatusCompleted
		if payload.IsError || payload.Denied {
			status = ToolStatusFailed
		}
		return Update{
			SessionUpdate: UpdateToolCall,
			RunID:         runID,
			Kind:          ev.Kind,
			ToolCallID:    payload.CallID,
			ToolName:      payload.Tool,
			Title:         toolCallTitle(payload.Tool),
			Status:        status,
			Detail:        ev.Payload,
		}
	default:
		return Update{
			SessionUpdate: UpdateProgress,
			RunID:         runID,
			Kind:          ev.Kind,
			Status:        progressStatus(ev.Kind),
			Detail:        ev.Payload,
		}
	}
}

// toolCallTitle reports the title ACP asks of every tool call. The name of the
// tool is the human readable title this server knows, and an unnamed call still
// reports a title instead of an empty one.
func toolCallTitle(tool string) string {
	title := strings.TrimSpace(tool)
	if title == "" {
		return toolCallUntitled
	}
	return title
}

// progressStatus maps a run event kind to the step status of its update.
func progressStatus(kind string) string {
	switch kind {
	case agent.EventRunStarted:
		return "started"
	case agent.EventRunFinished:
		return "finished"
	default:
		return "running"
	}
}
