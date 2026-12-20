package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// openAIDoneSentinel terminates an OpenAI-compatible event stream.
const openAIDoneSentinel = "[DONE]"

// openAIClient streams OpenAI-compatible chat completions.
type openAIClient struct {
	transport *transport
	// reasoningField overrides the delta field that carries reasoning when a
	// gateway advertises a compatibility name. Empty keeps the defaults.
	reasoningField string
}

// Provider reports the OpenAI wire protocol.
func (c *openAIClient) Provider() Provider { return ProviderOpenAI }

// Stream implements Client.
func (c *openAIClient) Stream(ctx context.Context, req StreamRequest) (<-chan StreamEvent, error) {
	if err := validateRequest(req); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(buildOpenAIRequest(req))
	if err != nil {
		return nil, fmt.Errorf("llm: encode openai request: %w", err)
	}
	resp, err := c.transport.post(ctx, c.transport.baseURL+"/chat/completions", payload)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, responseError(ProviderOpenAI, resp)
	}
	out := make(chan StreamEvent, streamBufferSize)
	go pumpSSE(ctx, resp.Body, out, &openAIHandler{reasoningField: c.reasoningField})
	return out, nil
}

// openAIRequest is the /chat/completions request body.
type openAIRequest struct {
	Model         string               `json:"model"`
	Messages      []openAIMessage      `json:"messages"`
	Tools         []openAITool         `json:"tools,omitempty"`
	MaxTokens     int                  `json:"max_tokens,omitempty"`
	Temperature   *float64             `json:"temperature,omitempty"`
	Stop          []string             `json:"stop,omitempty"`
	Stream        bool                 `json:"stream"`
	StreamOptions *openAIStreamOptions `json:"stream_options,omitempty"`
}

// openAIStreamOptions asks the server to report usage on the final chunk.
type openAIStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// openAIMessage is one chat message in the OpenAI encoding.
type openAIMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

// openAITool wraps a function tool declaration.
type openAITool struct {
	Type     string         `json:"type"`
	Function openAIFunction `json:"function"`
}

// openAIFunction is the function payload of a tool declaration or call.
type openAIFunction struct {
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Arguments   string          `json:"arguments,omitempty"`
}

// openAIToolCall is one tool call attached to an assistant message.
type openAIToolCall struct {
	ID       string         `json:"id,omitempty"`
	Type     string         `json:"type,omitempty"`
	Function openAIFunction `json:"function"`
}

// buildOpenAIRequest converts the unified request into the OpenAI encoding.
func buildOpenAIRequest(req StreamRequest) openAIRequest {
	out := openAIRequest{
		Model:         req.Model,
		Stream:        true,
		MaxTokens:     req.MaxTokens,
		Temperature:   req.Temperature,
		Stop:          req.StopSequences,
		StreamOptions: &openAIStreamOptions{IncludeUsage: true},
	}
	if system := strings.TrimSpace(req.System); system != "" {
		out.Messages = append(out.Messages, openAIMessage{Role: string(RoleSystem), Content: system})
	}
	for _, msg := range req.Messages {
		out.Messages = append(out.Messages, openAIMessages(msg)...)
	}
	for _, tool := range req.Tools {
		out.Tools = append(out.Tools, openAITool{
			Type: "function",
			Function: openAIFunction{
				Name:        tool.Name,
				Description: tool.Description,
				Parameters:  tool.Parameters,
			},
		})
	}
	return out
}

// openAIMessages encodes one unified message. Tool results become dedicated
// role=tool messages because OpenAI cannot carry them inline.
func openAIMessages(msg Message) []openAIMessage {
	entry := openAIMessage{Role: openAIRole(msg.Role)}
	var (
		text    strings.Builder
		calls   []openAIToolCall
		results []openAIMessage
	)
	for _, block := range msg.Blocks {
		switch block.Kind {
		case BlockText:
			text.WriteString(block.Text)
		case BlockToolCall:
			if block.ToolCall == nil {
				continue
			}
			calls = append(calls, openAIToolCall{
				ID:   block.ToolCall.ID,
				Type: "function",
				Function: openAIFunction{
					Name:      block.ToolCall.Name,
					Arguments: string(block.ToolCall.Arguments),
				},
			})
		case BlockToolResult:
			if block.ToolResult == nil {
				continue
			}
			results = append(results, openAIMessage{
				Role:       string(RoleTool),
				ToolCallID: block.ToolResult.CallID,
				Content:    block.ToolResult.Content,
			})
		}
	}

	var out []openAIMessage
	if text.Len() > 0 || len(calls) > 0 {
		entry.Content = text.String()
		entry.ToolCalls = calls
		out = append(out, entry)
	}
	return append(out, results...)
}

// openAIRole maps a unified role onto an OpenAI role.
func openAIRole(role Role) string {
	switch role {
	case RoleSystem, RoleUser, RoleAssistant, RoleTool:
		return string(role)
	default:
		return string(RoleUser)
	}
}

// openAIChunk is one decoded SSE data payload.
type openAIChunk struct {
	Choices []openAIChoice    `json:"choices"`
	Usage   *openAIUsage      `json:"usage"`
	Error   *openAIChunkError `json:"error"`
}

// openAIChoice is one streamed completion choice.
type openAIChoice struct {
	Index        int         `json:"index"`
	Delta        openAIDelta `json:"delta"`
	FinishReason string      `json:"finish_reason"`
}

// openAIDelta is the incremental content of a choice.
type openAIDelta struct {
	Content          string                `json:"content"`
	ReasoningContent string                `json:"reasoning_content"`
	Reasoning        string                `json:"reasoning"`
	ToolCalls        []openAIToolCallDelta `json:"tool_calls"`

	// fields keeps the raw delta payload so a gateway specific reasoning field
	// can be read by name.
	fields map[string]json.RawMessage
}

// UnmarshalJSON decodes the delta and remembers every raw field.
func (d *openAIDelta) UnmarshalJSON(data []byte) error {
	type deltaAlias openAIDelta

	var decoded deltaAlias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*d = openAIDelta(decoded)
	d.fields = fields
	return nil
}

// thinking returns the reasoning text of the delta. field names the reasoning
// field when a gateway advertised one; a populated field wins over the built in
// lookup, and an empty field keeps the reasoning_content then reasoning order.
func (d openAIDelta) thinking(field string) string {
	if field != "" {
		if text := d.fieldText(field); text != "" {
			return text
		}
	}
	if d.ReasoningContent != "" {
		return d.ReasoningContent
	}
	return d.Reasoning
}

// fieldText decodes the named field of the raw delta payload as a string.
func (d openAIDelta) fieldText(field string) string {
	raw, ok := d.fields[field]
	if !ok {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return ""
	}
	return text
}

// openAIToolCallDelta is an incremental tool call fragment.
type openAIToolCallDelta struct {
	Index    int            `json:"index"`
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Function openAIFunction `json:"function"`
}

// openAIUsage is the token accounting of a response.
type openAIUsage struct {
	PromptTokens          int `json:"prompt_tokens"`
	CompletionTokens      int `json:"completion_tokens"`
	PromptCacheHitTokens  int `json:"prompt_cache_hit_tokens"`
	PromptCacheMissTokens int `json:"prompt_cache_miss_tokens"`
	PromptTokensDetails   *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

// usage converts the provider accounting into unified usage.
func (u *openAIUsage) usage() Usage {
	out := Usage{InputTokens: u.PromptTokens, OutputTokens: u.CompletionTokens}
	switch {
	case u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens > 0:
		out.CacheReadTokens = u.PromptTokensDetails.CachedTokens
	case u.PromptCacheHitTokens > 0:
		out.CacheReadTokens = u.PromptCacheHitTokens
	}
	return out
}

// openAIChunkError is an error reported inside the event stream.
type openAIChunkError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
}

// openAIHandler decodes OpenAI-compatible chunks.
type openAIHandler struct {
	usage       Usage
	stopReason  string
	sawToolCall bool
	terminated  bool
	// reasoningField names the reasoning delta field when a gateway advertised
	// a compatibility name. Empty keeps the built in lookup.
	reasoningField string
}

// event implements streamHandler.
func (h *openAIHandler) event(frame sseEvent) ([]StreamEvent, bool, error) {
	data := strings.TrimSpace(frame.Data)
	if data == "" {
		return nil, false, nil
	}
	if data == openAIDoneSentinel {
		return h.terminate(), true, nil
	}

	var chunk openAIChunk
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		return nil, false, fmt.Errorf("llm: decode openai chunk: %w", err)
	}
	if chunk.Error != nil {
		return nil, false, &APIError{Provider: ProviderOpenAI, Type: chunk.Error.Type, Message: chunk.Error.Message}
	}

	var events []StreamEvent
	for _, choice := range chunk.Choices {
		if thinking := choice.Delta.thinking(h.reasoningField); thinking != "" {
			events = append(events, StreamEvent{Kind: EventThinkingDelta, Text: thinking})
		}
		if choice.Delta.Content != "" {
			events = append(events, StreamEvent{Kind: EventTextDelta, Text: choice.Delta.Content})
		}
		for _, call := range choice.Delta.ToolCalls {
			h.sawToolCall = true
			events = append(events, StreamEvent{
				Kind: EventToolCallDelta,
				ToolCall: &ToolCallDelta{
					Index:          call.Index,
					ID:             call.ID,
					Name:           call.Function.Name,
					ArgumentsDelta: call.Function.Arguments,
				},
			})
		}
		if choice.FinishReason != "" {
			h.stopReason = choice.FinishReason
		}
	}
	if chunk.Usage != nil {
		h.usage = chunk.Usage.usage()
	}
	return events, false, nil
}

// eof implements streamHandler.
func (h *openAIHandler) eof() []StreamEvent { return h.terminate() }

// terminate emits the trailing usage and done events exactly once.
func (h *openAIHandler) terminate() []StreamEvent {
	if h.terminated {
		return nil
	}
	h.terminated = true
	events := make([]StreamEvent, 0, 2)
	if !h.usage.IsZero() {
		usage := h.usage
		events = append(events, StreamEvent{Kind: EventUsage, Usage: &usage})
	}
	events = append(events, StreamEvent{Kind: EventDone, StopReason: openAIStopReason(h.stopReason, h.sawToolCall)})
	return events
}

// openAIStopReason maps an OpenAI finish_reason onto the unified vocabulary.
func openAIStopReason(reason string, sawToolCall bool) string {
	switch reason {
	case "stop":
		return StopEndTurn
	case "length":
		return StopMaxTokens
	case "tool_calls", "function_call":
		return StopToolUse
	case "content_filter":
		return StopOther
	case "":
		if sawToolCall {
			return StopToolUse
		}
		return StopOther
	default:
		return StopOther
	}
}
