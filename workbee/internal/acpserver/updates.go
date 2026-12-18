package acpserver

import (
	"encoding/json"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/agent"
)

// Session update kinds streamed by the server. The three ACP kind names mirror
// the ACP vocabulary; progress carries every other WorkBee run event with its
// original kind and payload so a client loses nothing.
const (
	UpdateAgentMessageChunk = "agent_message_chunk"
	UpdateToolCall          = "tool_call"
	UpdateProgress          = "progress"
)

// Tool call statuses reported in a tool_call update.
const (
	ToolStatusCompleted = "completed"
	ToolStatusFailed    = "failed"
)

// Update is the normalized progress payload of one session/update notification.
type Update struct {
	// SessionUpdate is the kind of the update.
	SessionUpdate string `json:"sessionUpdate"`
	// RunID is the bee run the update belongs to.
	RunID string `json:"runId,omitempty"`
	// Kind is the original WorkBee event kind of a progress update.
	Kind string `json:"kind,omitempty"`
	// Text carries the assistant text of an agent message chunk.
	Text string `json:"text,omitempty"`
	// ToolCallID and ToolName identify the tool of a tool call update.
	ToolCallID string `json:"toolCallId,omitempty"`
	ToolName   string `json:"toolName,omitempty"`
	// Status reports the state of a tool call or of a progress step.
	Status string `json:"status,omitempty"`
	// Detail is the original event payload of a progress update.
	Detail json.RawMessage `json:"detail,omitempty"`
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
