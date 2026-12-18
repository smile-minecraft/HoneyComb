package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// defaultAnthropicMaxTokens is sent when the request leaves MaxTokens unset,
// because the Anthropic API requires the field.
const defaultAnthropicMaxTokens = 8192

// anthropicClient streams Anthropic messages.
type anthropicClient struct {
	transport *transport
}

// Provider reports the Anthropic wire protocol.
func (c *anthropicClient) Provider() Provider { return ProviderAnthropic }

// Stream implements Client.
func (c *anthropicClient) Stream(ctx context.Context, req StreamRequest) (<-chan StreamEvent, error) {
	if err := validateRequest(req); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(buildAnthropicRequest(req))
	if err != nil {
		return nil, fmt.Errorf("llm: encode anthropic request: %w", err)
	}
	resp, err := c.transport.post(ctx, c.transport.baseURL+"/messages", payload)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, responseError(ProviderAnthropic, resp)
	}
	out := make(chan StreamEvent, streamBufferSize)
	go pumpSSE(ctx, resp.Body, out, &anthropicHandler{})
	return out, nil
}

// anthropicRequest is the /messages request body.
type anthropicRequest struct {
	Model         string             `json:"model"`
	MaxTokens     int                `json:"max_tokens"`
	System        string             `json:"system,omitempty"`
	Messages      []anthropicMessage `json:"messages"`
	Tools         []anthropicTool    `json:"tools,omitempty"`
	Temperature   *float64           `json:"temperature,omitempty"`
	StopSequences []string           `json:"stop_sequences,omitempty"`
	Stream        bool               `json:"stream"`
}

// anthropicMessage is one conversation turn.
type anthropicMessage struct {
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

// anthropicTool declares one tool with a JSON Schema input.
type anthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
}

// anthropicTextBlock is a text content block in the request encoding.
type anthropicTextBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// anthropicToolUseBlock is a tool_use content block in the request encoding.
type anthropicToolUseBlock struct {
	Type  string          `json:"type"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// anthropicToolResultBlock is a tool_result content block in the request
// encoding.
type anthropicToolResultBlock struct {
	Type      string `json:"type"`
	ToolUseID string `json:"tool_use_id"`
	Content   string `json:"content"`
	IsError   bool   `json:"is_error,omitempty"`
}

// buildAnthropicRequest converts the unified request into the Anthropic
// encoding.
func buildAnthropicRequest(req StreamRequest) anthropicRequest {
	out := anthropicRequest{
		Model:         req.Model,
		MaxTokens:     req.MaxTokens,
		System:        strings.TrimSpace(req.System),
		Stream:        true,
		Temperature:   req.Temperature,
		StopSequences: req.StopSequences,
	}
	if out.MaxTokens <= 0 {
		out.MaxTokens = defaultAnthropicMaxTokens
	}
	for _, msg := range req.Messages {
		blocks := anthropicBlocks(msg)
		if len(blocks) == 0 {
			continue
		}
		out.Messages = append(out.Messages, anthropicMessage{Role: anthropicRole(msg.Role), Content: blocks})
	}
	for _, tool := range req.Tools {
		out.Tools = append(out.Tools, anthropicTool{
			Name:        tool.Name,
			Description: tool.Description,
			InputSchema: tool.Parameters,
		})
	}
	return out
}

// anthropicRole maps a unified role onto an Anthropic role. Tool results are
// carried by user messages.
func anthropicRole(role Role) string {
	if role == RoleAssistant {
		return string(RoleAssistant)
	}
	return string(RoleUser)
}

// anthropicBlocks encodes the content blocks of one message.
func anthropicBlocks(msg Message) []any {
	blocks := make([]any, 0, len(msg.Blocks))
	for _, block := range msg.Blocks {
		switch block.Kind {
		case BlockText:
			if block.Text == "" {
				continue
			}
			blocks = append(blocks, anthropicTextBlock{Type: "text", Text: block.Text})
		case BlockToolCall:
			if block.ToolCall == nil {
				continue
			}
			input := block.ToolCall.Arguments
			if len(input) == 0 {
				input = json.RawMessage("{}")
			}
			blocks = append(blocks, anthropicToolUseBlock{
				Type:  "tool_use",
				ID:    block.ToolCall.ID,
				Name:  block.ToolCall.Name,
				Input: input,
			})
		case BlockToolResult:
			if block.ToolResult == nil {
				continue
			}
			blocks = append(blocks, anthropicToolResultBlock{
				Type:      "tool_result",
				ToolUseID: block.ToolResult.CallID,
				Content:   block.ToolResult.Content,
				IsError:   block.ToolResult.IsError,
			})
		}
	}
	return blocks
}

// anthropicUsage is the token accounting reported by Anthropic. InputTokens
// excludes the cache counters.
type anthropicUsage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
}

// anthropicFrame is one decoded SSE data payload.
type anthropicFrame struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message *struct {
		Usage *anthropicUsage `json:"usage"`
	} `json:"message"`
	ContentBlock *struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"content_block"`
	Delta *struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage *anthropicUsage    `json:"usage"`
	Error *anthropicChunkErr `json:"error"`
}

// anthropicChunkErr is an error reported inside the event stream.
type anthropicChunkErr struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// anthropicHandler decodes Anthropic message events.
type anthropicHandler struct {
	usage      Usage
	stopReason string
	terminated bool
}

// event implements streamHandler.
func (h *anthropicHandler) event(frame sseEvent) ([]StreamEvent, bool, error) {
	data := strings.TrimSpace(frame.Data)
	if data == "" {
		return nil, false, nil
	}
	var decoded anthropicFrame
	if err := json.Unmarshal([]byte(data), &decoded); err != nil {
		return nil, false, fmt.Errorf("llm: decode anthropic event: %w", err)
	}
	kind := decoded.Type
	if kind == "" {
		kind = frame.Event
	}

	switch kind {
	case "message_start":
		if decoded.Message != nil {
			h.applyUsage(decoded.Message.Usage)
		}
	case "content_block_start":
		if decoded.ContentBlock != nil && decoded.ContentBlock.Type == "tool_use" {
			return []StreamEvent{{
				Kind: EventToolCallDelta,
				ToolCall: &ToolCallDelta{
					Index: decoded.Index,
					ID:    decoded.ContentBlock.ID,
					Name:  decoded.ContentBlock.Name,
				},
			}}, false, nil
		}
	case "content_block_delta":
		if decoded.Delta == nil {
			return nil, false, nil
		}
		switch decoded.Delta.Type {
		case "text_delta":
			if decoded.Delta.Text != "" {
				return []StreamEvent{{Kind: EventTextDelta, Text: decoded.Delta.Text}}, false, nil
			}
		case "thinking_delta":
			if decoded.Delta.Thinking != "" {
				return []StreamEvent{{Kind: EventThinkingDelta, Text: decoded.Delta.Thinking}}, false, nil
			}
		case "input_json_delta":
			if decoded.Delta.PartialJSON != "" {
				return []StreamEvent{{
					Kind: EventToolCallDelta,
					ToolCall: &ToolCallDelta{
						Index:          decoded.Index,
						ArgumentsDelta: decoded.Delta.PartialJSON,
					},
				}}, false, nil
			}
		}
	case "message_delta":
		if decoded.Delta != nil && decoded.Delta.StopReason != "" {
			h.stopReason = decoded.Delta.StopReason
		}
		h.applyUsage(decoded.Usage)
	case "message_stop":
		return h.terminate(), true, nil
	case "error":
		apiErr := &APIError{Provider: ProviderAnthropic}
		if decoded.Error != nil {
			apiErr.Type = decoded.Error.Type
			apiErr.Message = decoded.Error.Message
		}
		return nil, false, apiErr
	}
	return nil, false, nil
}

// applyUsage merges a usage report. Anthropic reports uncached input tokens
// separately from the cache counters, so the unified InputTokens is the sum of
// all three prompt counters.
func (h *anthropicHandler) applyUsage(u *anthropicUsage) {
	if u == nil {
		return
	}
	if u.InputTokens > 0 || u.CacheReadInputTokens > 0 || u.CacheCreationInputTokens > 0 {
		h.usage.InputTokens = u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
		h.usage.CacheReadTokens = u.CacheReadInputTokens
		h.usage.CacheWriteTokens = u.CacheCreationInputTokens
	}
	if u.OutputTokens > h.usage.OutputTokens {
		h.usage.OutputTokens = u.OutputTokens
	}
}

// eof implements streamHandler.
func (h *anthropicHandler) eof() []StreamEvent { return h.terminate() }

// terminate emits the trailing usage and done events exactly once.
func (h *anthropicHandler) terminate() []StreamEvent {
	if h.terminated {
		return nil
	}
	h.terminated = true
	events := make([]StreamEvent, 0, 2)
	if !h.usage.IsZero() {
		usage := h.usage
		events = append(events, StreamEvent{Kind: EventUsage, Usage: &usage})
	}
	events = append(events, StreamEvent{Kind: EventDone, StopReason: anthropicStopReason(h.stopReason)})
	return events
}

// anthropicStopReason maps an Anthropic stop_reason onto the unified
// vocabulary.
func anthropicStopReason(reason string) string {
	switch reason {
	case "end_turn":
		return StopEndTurn
	case "max_tokens":
		return StopMaxTokens
	case "tool_use":
		return StopToolUse
	case "stop_sequence":
		return StopSequence
	default:
		return StopOther
	}
}
