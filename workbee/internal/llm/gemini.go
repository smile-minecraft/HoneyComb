package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// geminiClient streams Gemini generateContent responses.
type geminiClient struct {
	transport *transport
}

// Provider reports the Gemini wire protocol.
func (c *geminiClient) Provider() Provider { return ProviderGemini }

// Stream implements Client.
func (c *geminiClient) Stream(ctx context.Context, req StreamRequest) (<-chan StreamEvent, error) {
	if err := validateRequest(req); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(buildGeminiRequest(req))
	if err != nil {
		return nil, fmt.Errorf("llm: encode gemini request: %w", err)
	}
	endpoint := c.transport.baseURL + "/models/" + url.PathEscape(req.Model) + ":streamGenerateContent?alt=sse"
	resp, err := c.transport.post(ctx, endpoint, payload)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, responseError(ProviderGemini, resp)
	}
	out := make(chan StreamEvent, streamBufferSize)
	go pumpSSE(ctx, resp.Body, out, &geminiHandler{})
	return out, nil
}

// geminiRequest is the streamGenerateContent request body.
type geminiRequest struct {
	Contents          []geminiContent         `json:"contents"`
	SystemInstruction *geminiContent          `json:"systemInstruction,omitempty"`
	Tools             []geminiTool            `json:"tools,omitempty"`
	GenerationConfig  *geminiGenerationConfig `json:"generationConfig,omitempty"`
}

// geminiContent is one turn of the conversation.
type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

// geminiPart is one content fragment.
type geminiPart struct {
	Text             string                  `json:"text,omitempty"`
	FunctionCall     *geminiFunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *geminiFunctionResponse `json:"functionResponse,omitempty"`
}

// geminiFunctionCall is a model tool call request.
type geminiFunctionCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

// geminiFunctionResponse is the answer to a model tool call.
type geminiFunctionResponse struct {
	Name     string         `json:"name"`
	Response map[string]any `json:"response"`
}

// geminiTool groups the declared functions.
type geminiTool struct {
	FunctionDeclarations []geminiFunctionDeclaration `json:"functionDeclarations"`
}

// geminiFunctionDeclaration declares one callable function.
type geminiFunctionDeclaration struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// geminiGenerationConfig carries the sampling parameters.
type geminiGenerationConfig struct {
	MaxOutputTokens int      `json:"maxOutputTokens,omitempty"`
	Temperature     *float64 `json:"temperature,omitempty"`
	StopSequences   []string `json:"stopSequences,omitempty"`
}

// buildGeminiRequest converts the unified request into the Gemini encoding.
func buildGeminiRequest(req StreamRequest) geminiRequest {
	out := geminiRequest{}
	if system := strings.TrimSpace(req.System); system != "" {
		out.SystemInstruction = &geminiContent{Parts: []geminiPart{{Text: system}}}
	}

	names := toolCallNames(req.Messages)
	for _, msg := range req.Messages {
		content := geminiContentOf(msg, names)
		if len(content.Parts) == 0 {
			continue
		}
		out.Contents = append(out.Contents, content)
	}

	if len(req.Tools) > 0 {
		declarations := make([]geminiFunctionDeclaration, 0, len(req.Tools))
		for _, tool := range req.Tools {
			declarations = append(declarations, geminiFunctionDeclaration{
				Name:        tool.Name,
				Description: tool.Description,
				Parameters:  tool.Parameters,
			})
		}
		out.Tools = []geminiTool{{FunctionDeclarations: declarations}}
	}

	if req.MaxTokens > 0 || req.Temperature != nil || len(req.StopSequences) > 0 {
		out.GenerationConfig = &geminiGenerationConfig{
			MaxOutputTokens: req.MaxTokens,
			Temperature:     req.Temperature,
			StopSequences:   req.StopSequences,
		}
	}
	return out
}

// toolCallNames maps every tool call ID of the conversation to its tool name.
// Gemini addresses tool results by function name rather than by call ID.
func toolCallNames(messages []Message) map[string]string {
	names := make(map[string]string)
	for _, msg := range messages {
		for _, block := range msg.Blocks {
			if block.Kind == BlockToolCall && block.ToolCall != nil && block.ToolCall.ID != "" {
				names[block.ToolCall.ID] = block.ToolCall.Name
			}
		}
	}
	return names
}

// geminiContentOf encodes one unified message.
func geminiContentOf(msg Message, names map[string]string) geminiContent {
	role := string(RoleUser)
	if msg.Role == RoleAssistant {
		role = "model"
	}
	parts := make([]geminiPart, 0, len(msg.Blocks))
	for _, block := range msg.Blocks {
		switch block.Kind {
		case BlockText:
			if block.Text == "" {
				continue
			}
			parts = append(parts, geminiPart{Text: block.Text})
		case BlockToolCall:
			if block.ToolCall == nil {
				continue
			}
			args := block.ToolCall.Arguments
			if len(args) == 0 {
				args = json.RawMessage("{}")
			}
			parts = append(parts, geminiPart{
				FunctionCall: &geminiFunctionCall{Name: block.ToolCall.Name, Args: args},
			})
		case BlockToolResult:
			if block.ToolResult == nil {
				continue
			}
			name := names[block.ToolResult.CallID]
			if name == "" {
				name = block.ToolResult.CallID
			}
			payload := map[string]any{"output": block.ToolResult.Content}
			if block.ToolResult.IsError {
				payload["is_error"] = true
			}
			parts = append(parts, geminiPart{
				FunctionResponse: &geminiFunctionResponse{Name: name, Response: payload},
			})
		}
	}
	return geminiContent{Role: role, Parts: parts}
}

// geminiResponse is one decoded SSE data payload.
type geminiResponse struct {
	Candidates    []geminiCandidate    `json:"candidates"`
	UsageMetadata *geminiUsageMetadata `json:"usageMetadata"`
	Error         *geminiChunkError    `json:"error"`
}

// geminiCandidate is one streamed completion candidate.
type geminiCandidate struct {
	Content      geminiResponseContent `json:"content"`
	FinishReason string                `json:"finishReason"`
	Index        int                   `json:"index"`
}

// geminiResponseContent is the generated content of a candidate.
type geminiResponseContent struct {
	Parts []geminiResponsePart `json:"parts"`
	Role  string               `json:"role"`
}

// geminiResponsePart is one generated content fragment.
type geminiResponsePart struct {
	Text         string              `json:"text"`
	Thought      bool                `json:"thought"`
	FunctionCall *geminiResponseCall `json:"functionCall"`
}

// geminiResponseCall is a fully formed function call. Gemini emits the whole
// argument object in one part rather than as incremental fragments.
type geminiResponseCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

// geminiUsageMetadata is the token accounting of a response.
type geminiUsageMetadata struct {
	PromptTokenCount        int `json:"promptTokenCount"`
	CandidatesTokenCount    int `json:"candidatesTokenCount"`
	CachedContentTokenCount int `json:"cachedContentTokenCount"`
}

// geminiChunkError is an error reported inside the event stream.
type geminiChunkError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Status  string `json:"status"`
}

// geminiHandler decodes streamGenerateContent chunks.
type geminiHandler struct {
	usage       Usage
	stopReason  string
	toolIndex   int
	sawToolCall bool
	sawUsage    bool
	terminated  bool
}

// event implements streamHandler.
func (h *geminiHandler) event(frame sseEvent) ([]StreamEvent, bool, error) {
	data := strings.TrimSpace(frame.Data)
	if data == "" {
		return nil, false, nil
	}
	var decoded geminiResponse
	if err := json.Unmarshal([]byte(data), &decoded); err != nil {
		return nil, false, fmt.Errorf("llm: decode gemini chunk: %w", err)
	}
	if decoded.Error != nil {
		return nil, false, &APIError{
			Provider: ProviderGemini,
			Type:     decoded.Error.Status,
			Message:  decoded.Error.Message,
		}
	}

	var events []StreamEvent
	for _, candidate := range decoded.Candidates {
		for _, part := range candidate.Content.Parts {
			switch {
			case part.FunctionCall != nil:
				h.sawToolCall = true
				args := part.FunctionCall.Args
				if len(args) == 0 {
					args = json.RawMessage("{}")
				}
				events = append(events, StreamEvent{
					Kind: EventToolCallDelta,
					ToolCall: &ToolCallDelta{
						Index:          h.toolIndex,
						ID:             fmt.Sprintf("call_%d", h.toolIndex),
						Name:           part.FunctionCall.Name,
						ArgumentsDelta: string(args),
					},
				})
				h.toolIndex++
			case part.Thought && part.Text != "":
				events = append(events, StreamEvent{Kind: EventThinkingDelta, Text: part.Text})
			case part.Text != "":
				events = append(events, StreamEvent{Kind: EventTextDelta, Text: part.Text})
			}
		}
		if candidate.FinishReason != "" {
			h.stopReason = candidate.FinishReason
		}
	}

	if decoded.UsageMetadata != nil {
		h.sawUsage = true
		h.usage = Usage{
			InputTokens:     decoded.UsageMetadata.PromptTokenCount,
			CacheReadTokens: decoded.UsageMetadata.CachedContentTokenCount,
			OutputTokens:    decoded.UsageMetadata.CandidatesTokenCount,
		}
	}

	// Gemini reports finishReason on the final chunk, which normally also
	// carries usageMetadata; stop there instead of waiting for EOF.
	if h.stopReason != "" && h.sawUsage {
		events = append(events, h.terminate()...)
		return events, true, nil
	}
	return events, false, nil
}

// eof implements streamHandler.
func (h *geminiHandler) eof() []StreamEvent { return h.terminate() }

// terminate emits the trailing usage and done events exactly once.
func (h *geminiHandler) terminate() []StreamEvent {
	if h.terminated {
		return nil
	}
	h.terminated = true
	events := make([]StreamEvent, 0, 2)
	if !h.usage.IsZero() {
		usage := h.usage
		events = append(events, StreamEvent{Kind: EventUsage, Usage: &usage})
	}
	events = append(events, StreamEvent{
		Kind:       EventDone,
		StopReason: geminiStopReason(h.stopReason, h.sawToolCall),
	})
	return events
}

// geminiStopReason maps a Gemini finishReason onto the unified vocabulary.
func geminiStopReason(reason string, sawToolCall bool) string {
	switch reason {
	case "STOP":
		if sawToolCall {
			return StopToolUse
		}
		return StopEndTurn
	case "MAX_TOKENS":
		return StopMaxTokens
	default:
		return StopOther
	}
}
