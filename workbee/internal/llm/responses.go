package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// responsesClient streams OpenAI Responses API completions.
type responsesClient struct {
	transport *transport
}

// Provider reports the OpenAI Responses wire protocol.
func (c *responsesClient) Provider() Provider { return ProviderOpenAIResponses }

// Stream implements Client.
func (c *responsesClient) Stream(ctx context.Context, req StreamRequest) (<-chan StreamEvent, error) {
	if err := validateRequest(req); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(buildResponsesRequest(req))
	if err != nil {
		return nil, fmt.Errorf("llm: encode responses request: %w", err)
	}
	resp, err := c.transport.post(ctx, c.transport.baseURL+"/responses", payload)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, responseError(ProviderOpenAIResponses, resp)
	}
	out := make(chan StreamEvent, streamBufferSize)
	go pumpSSE(ctx, resp.Body, out, newResponsesHandler())
	return out, nil
}

// responsesRequest is the /responses request body.
type responsesRequest struct {
	Model           string          `json:"model"`
	Instructions    string          `json:"instructions,omitempty"`
	Input           []responsesItem `json:"input"`
	Tools           []responsesTool `json:"tools,omitempty"`
	MaxOutputTokens int             `json:"max_output_tokens,omitempty"`
	Temperature     *float64        `json:"temperature,omitempty"`
	Stream          bool            `json:"stream"`
}

// responsesItem is one entry of the responses input array. Message items carry
// Role and Content, tool items carry Type with CallID and friends.
type responsesItem struct {
	Type      string             `json:"type,omitempty"`
	Role      string             `json:"role,omitempty"`
	Content   []responsesContent `json:"content,omitempty"`
	CallID    string             `json:"call_id,omitempty"`
	Name      string             `json:"name,omitempty"`
	Arguments string             `json:"arguments,omitempty"`
	Output    string             `json:"output,omitempty"`
}

// responsesContent is one text part of a message item.
type responsesContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// responsesTool declares a function tool. The Responses API keeps the function
// fields on the tool itself instead of nesting them under "function".
type responsesTool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// buildResponsesRequest converts the unified request into the Responses API
// encoding. System text travels in instructions because the Responses API does
// not accept a system role inside input.
func buildResponsesRequest(req StreamRequest) responsesRequest {
	out := responsesRequest{
		Model:           req.Model,
		MaxOutputTokens: req.MaxTokens,
		Temperature:     req.Temperature,
		Stream:          true,
	}

	var instructions []string
	if system := strings.TrimSpace(req.System); system != "" {
		instructions = append(instructions, system)
	}
	for _, msg := range req.Messages {
		items, system := responsesItems(msg)
		instructions = append(instructions, system...)
		out.Input = append(out.Input, items...)
	}
	out.Instructions = strings.Join(instructions, "\n\n")

	for _, tool := range req.Tools {
		out.Tools = append(out.Tools, responsesTool{
			Type:        "function",
			Name:        tool.Name,
			Description: tool.Description,
			Parameters:  tool.Parameters,
		})
	}
	return out
}

// responsesItems encodes one unified message into input items. System text is
// returned separately because the Responses API carries it in instructions.
func responsesItems(msg Message) (items []responsesItem, instructions []string) {
	var pending strings.Builder
	flush := func() {
		text := pending.String()
		pending.Reset()
		if text == "" {
			return
		}
		role, contentType := responsesRole(msg.Role)
		items = append(items, responsesItem{
			Role:    role,
			Content: []responsesContent{{Type: contentType, Text: text}},
		})
	}

	for _, block := range msg.Blocks {
		switch block.Kind {
		case BlockText:
			if msg.Role == RoleSystem {
				if trimmed := strings.TrimSpace(block.Text); trimmed != "" {
					instructions = append(instructions, trimmed)
				}
				continue
			}
			pending.WriteString(block.Text)
		case BlockToolCall:
			if block.ToolCall == nil {
				continue
			}
			flush()
			items = append(items, responsesItem{
				Type:      "function_call",
				CallID:    block.ToolCall.ID,
				Name:      block.ToolCall.Name,
				Arguments: string(block.ToolCall.Arguments),
			})
		case BlockToolResult:
			if block.ToolResult == nil {
				continue
			}
			flush()
			items = append(items, responsesItem{
				Type:   "function_call_output",
				CallID: block.ToolResult.CallID,
				Output: block.ToolResult.Content,
			})
		}
	}
	flush()
	return items, instructions
}

// responsesRole maps a unified role onto a responses message role and text part
// type. Assistant turns use output_text, every other turn uses input_text.
func responsesRole(role Role) (roleName, contentType string) {
	if role == RoleAssistant {
		return string(RoleAssistant), "output_text"
	}
	return string(RoleUser), "input_text"
}

// responsesStreamEvent is one decoded SSE data payload.
type responsesStreamEvent struct {
	Type        string               `json:"type"`
	Delta       string               `json:"delta"`
	ItemID      string               `json:"item_id"`
	OutputIndex int                  `json:"output_index"`
	Item        *responsesOutputItem `json:"item"`
	Response    *responsesEnvelope   `json:"response"`
	Code        string               `json:"code"`
	Message     string               `json:"message"`
}

// responsesOutputItem is one item of a response output array.
type responsesOutputItem struct {
	Type   string `json:"type"`
	ID     string `json:"id"`
	CallID string `json:"call_id"`
	Name   string `json:"name"`
}

// responsesEnvelope is the response object carried by terminal events.
type responsesEnvelope struct {
	ID                string                `json:"id"`
	Status            string                `json:"status"`
	Output            []responsesOutputItem `json:"output"`
	Usage             *responsesUsage       `json:"usage"`
	IncompleteDetails *responsesIncomplete  `json:"incomplete_details"`
	Error             *responsesError       `json:"error"`
}

// responsesIncomplete explains why a response ended before it finished.
type responsesIncomplete struct {
	Reason string `json:"reason"`
}

// responsesError is the error object attached to a failed response.
type responsesError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// responsesUsage is the token accounting of a response.
type responsesUsage struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	InputTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}

// usage converts the provider accounting into unified usage.
func (u *responsesUsage) usage() Usage {
	out := Usage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens}
	if u.InputTokensDetails != nil && u.InputTokensDetails.CachedTokens > 0 {
		out.CacheReadTokens = u.InputTokensDetails.CachedTokens
	}
	return out
}

// responsesHandler decodes Responses API stream events.
type responsesHandler struct {
	usage         Usage
	stopReason    string
	sawToolCall   bool
	terminated    bool
	toolByItem    map[string]int
	toolByOutput  map[int]int
	nextToolIndex int
}

// newResponsesHandler builds a handler with empty tool bookkeeping.
func newResponsesHandler() *responsesHandler {
	return &responsesHandler{
		toolByItem:   map[string]int{},
		toolByOutput: map[int]int{},
	}
}

// event implements streamHandler.
func (h *responsesHandler) event(frame sseEvent) ([]StreamEvent, bool, error) {
	data := strings.TrimSpace(frame.Data)
	if data == "" {
		return nil, false, nil
	}

	var payload responsesStreamEvent
	if err := json.Unmarshal([]byte(data), &payload); err != nil {
		return nil, false, fmt.Errorf("llm: decode responses event: %w", err)
	}

	// The SSE event name is authoritative when the server sends one; some
	// gateways only populate the JSON type field.
	name := strings.TrimSpace(payload.Type)
	if event := strings.TrimSpace(frame.Event); event != "" && event != "message" {
		name = event
	}

	switch name {
	case "response.output_text.delta":
		if payload.Delta == "" {
			return nil, false, nil
		}
		return []StreamEvent{{Kind: EventTextDelta, Text: payload.Delta}}, false, nil
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		if payload.Delta == "" {
			return nil, false, nil
		}
		return []StreamEvent{{Kind: EventThinkingDelta, Text: payload.Delta}}, false, nil
	case "response.output_item.added":
		return h.outputItemAdded(payload), false, nil
	case "response.function_call_arguments.delta":
		return h.functionCallArguments(payload), false, nil
	case "response.completed":
		h.finish(payload, false)
		return h.terminate(), true, nil
	case "response.incomplete":
		h.finish(payload, true)
		return h.terminate(), true, nil
	case "response.failed":
		return nil, false, payload.failedError()
	case "error":
		return nil, false, payload.streamError()
	default:
		return nil, false, nil
	}
}

// eof implements streamHandler.
func (h *responsesHandler) eof() []StreamEvent { return h.terminate() }

// outputItemAdded records a streamed function call so later argument fragments
// can be routed to the same tool index.
func (h *responsesHandler) outputItemAdded(payload responsesStreamEvent) []StreamEvent {
	item := payload.Item
	if item == nil || item.Type != "function_call" {
		return nil
	}
	index := h.nextToolIndex
	h.nextToolIndex++
	h.sawToolCall = true
	if item.ID != "" {
		h.toolByItem[item.ID] = index
	}
	h.toolByOutput[payload.OutputIndex] = index
	return []StreamEvent{{
		Kind: EventToolCallDelta,
		ToolCall: &ToolCallDelta{
			Index: index,
			ID:    item.CallID,
			Name:  item.Name,
		},
	}}
}

// functionCallArguments forwards one argument fragment to its tool index.
func (h *responsesHandler) functionCallArguments(payload responsesStreamEvent) []StreamEvent {
	if payload.Delta == "" {
		return nil
	}
	index := h.toolIndex(payload.ItemID, payload.OutputIndex)
	return []StreamEvent{{
		Kind: EventToolCallDelta,
		ToolCall: &ToolCallDelta{
			Index:          index,
			ArgumentsDelta: payload.Delta,
		},
	}}
}

// toolIndex resolves the tool index of an argument fragment by item id first
// and output index second. An unknown call gets a fresh index so no fragment is
// dropped from the stream.
func (h *responsesHandler) toolIndex(itemID string, outputIndex int) int {
	if itemID != "" {
		if index, ok := h.toolByItem[itemID]; ok {
			return index
		}
	}
	if index, ok := h.toolByOutput[outputIndex]; ok {
		return index
	}
	index := h.nextToolIndex
	h.nextToolIndex++
	h.sawToolCall = true
	if itemID != "" {
		h.toolByItem[itemID] = index
	}
	h.toolByOutput[outputIndex] = index
	return index
}

// finish records the usage and stop reason of a terminal response object.
// incomplete reports that the response ended through response.incomplete.
func (h *responsesHandler) finish(payload responsesStreamEvent, incomplete bool) {
	envelope := payload.Response
	if envelope != nil {
		if envelope.Usage != nil {
			h.usage = envelope.Usage.usage()
		}
		for _, item := range envelope.Output {
			if item.Type == "function_call" {
				h.sawToolCall = true
			}
		}
	}

	if incomplete || (envelope != nil && envelope.Status == "incomplete") {
		var details *responsesIncomplete
		if envelope != nil {
			details = envelope.IncompleteDetails
		}
		h.stopReason = responsesIncompleteStopReason(details, h.sawToolCall)
		return
	}
	if h.sawToolCall {
		h.stopReason = StopToolUse
		return
	}
	h.stopReason = StopEndTurn
}

// terminate emits the trailing usage and done events exactly once.
func (h *responsesHandler) terminate() []StreamEvent {
	if h.terminated {
		return nil
	}
	h.terminated = true

	events := make([]StreamEvent, 0, 2)
	if !h.usage.IsZero() {
		usage := h.usage
		events = append(events, StreamEvent{Kind: EventUsage, Usage: &usage})
	}
	stopReason := h.stopReason
	switch {
	case stopReason != "":
	case h.sawToolCall:
		stopReason = StopToolUse
	default:
		stopReason = StopOther
	}
	return append(events, StreamEvent{Kind: EventDone, StopReason: stopReason})
}

// failedError converts a response.failed event into an *APIError.
func (e responsesStreamEvent) failedError() error {
	apiErr := &APIError{Provider: ProviderOpenAIResponses, Message: "responses stream failed"}
	if envelope := e.Response; envelope != nil && envelope.Error != nil {
		apiErr.Type = envelope.Error.Code
		if envelope.Error.Message != "" {
			apiErr.Message = envelope.Error.Message
		}
	}
	return apiErr
}

// streamError converts an error event into an *APIError.
func (e responsesStreamEvent) streamError() error {
	apiErr := &APIError{Provider: ProviderOpenAIResponses, Type: e.Code, Message: e.Message}
	if apiErr.Message == "" {
		apiErr.Message = "responses stream error"
	}
	return apiErr
}

// responsesIncompleteStopReason maps an incomplete_details.reason onto the
// unified stop reason vocabulary.
func responsesIncompleteStopReason(details *responsesIncomplete, sawToolCall bool) string {
	reason := ""
	if details != nil {
		reason = strings.TrimSpace(details.Reason)
	}
	switch reason {
	case "max_output_tokens":
		return StopMaxTokens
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
