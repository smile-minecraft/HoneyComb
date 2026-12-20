// Package llm implements a provider agnostic streaming client for the
// OpenAI-compatible, OpenAI Responses, Anthropic and Gemini chat completion
// APIs.
//
// Each adapter translates its wire format into one StreamEvent vocabulary so
// callers can drive an agent loop without provider specific branching.
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrInvalidRequest is returned when a StreamRequest cannot be sent.
var ErrInvalidRequest = errors.New("llm: invalid request")

// Provider identifies a wire protocol adapter.
type Provider string

const (
	// ProviderOpenAI speaks the OpenAI-compatible /chat/completions protocol.
	ProviderOpenAI Provider = "openai"
	// ProviderAnthropic speaks the Anthropic /messages protocol.
	ProviderAnthropic Provider = "anthropic"
	// ProviderGemini speaks the Gemini streamGenerateContent protocol.
	ProviderGemini Provider = "gemini"
	// ProviderOpenAIResponses speaks the OpenAI /responses protocol.
	ProviderOpenAIResponses Provider = "openai-responses"
)

// Role identifies the author of a Message.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// BlockKind discriminates ContentBlock variants.
type BlockKind string

const (
	BlockText       BlockKind = "text"
	BlockThinking   BlockKind = "thinking"
	BlockToolCall   BlockKind = "tool_call"
	BlockToolResult BlockKind = "tool_result"
)

// Unified stop reasons reported on the trailing EventDone.
const (
	// StopEndTurn reports that the model finished its answer.
	StopEndTurn = "end_turn"
	// StopMaxTokens reports that the output token limit was reached.
	StopMaxTokens = "max_tokens"
	// StopToolUse reports that the model requested at least one tool call.
	StopToolUse = "tool_use"
	// StopSequence reports that a caller supplied stop sequence matched.
	StopSequence = "stop_sequence"
	// StopOther reports any other provider specific stop reason.
	StopOther = "other"
)

// ToolCall is a model request to run a named tool with JSON encoded arguments.
type ToolCall struct {
	ID        string
	Name      string
	Arguments json.RawMessage
}

// ToolResult is the outcome of a single tool invocation.
type ToolResult struct {
	CallID  string
	Content string
	IsError bool
}

// ContentBlock is one piece of message content.
type ContentBlock struct {
	Kind       BlockKind
	Text       string
	ToolCall   *ToolCall
	ToolResult *ToolResult
}

// TextBlock wraps plain text content.
func TextBlock(text string) ContentBlock {
	return ContentBlock{Kind: BlockText, Text: text}
}

// ThinkingBlock wraps model reasoning that must not be shown as answer text.
func ThinkingBlock(text string) ContentBlock {
	return ContentBlock{Kind: BlockThinking, Text: text}
}

// ToolCallBlock wraps a model tool call request.
func ToolCallBlock(call ToolCall) ContentBlock {
	copied := call
	return ContentBlock{Kind: BlockToolCall, ToolCall: &copied}
}

// ToolResultBlock wraps the result of a previous tool call.
func ToolResultBlock(result ToolResult) ContentBlock {
	copied := result
	return ContentBlock{Kind: BlockToolResult, ToolResult: &copied}
}

// Message is one conversation entry made of ordered content blocks.
type Message struct {
	Role   Role
	Blocks []ContentBlock
}

// TextMessage builds a message that contains a single text block.
func TextMessage(role Role, text string) Message {
	return Message{Role: role, Blocks: []ContentBlock{TextBlock(text)}}
}

// ToolResultMessage builds a tool message that carries every supplied result.
func ToolResultMessage(results ...ToolResult) Message {
	blocks := make([]ContentBlock, 0, len(results))
	for _, result := range results {
		blocks = append(blocks, ToolResultBlock(result))
	}
	return Message{Role: RoleTool, Blocks: blocks}
}

// Text concatenates every text block of the message.
func (m Message) Text() string {
	var b strings.Builder
	for _, block := range m.Blocks {
		if block.Kind == BlockText {
			b.WriteString(block.Text)
		}
	}
	return b.String()
}

// ToolCalls returns every tool call block of the message in order.
func (m Message) ToolCalls() []ToolCall {
	calls := make([]ToolCall, 0, len(m.Blocks))
	for _, block := range m.Blocks {
		if block.Kind == BlockToolCall && block.ToolCall != nil {
			calls = append(calls, *block.ToolCall)
		}
	}
	return calls
}

// ToolResults returns every tool result block of the message in order.
func (m Message) ToolResults() []ToolResult {
	results := make([]ToolResult, 0, len(m.Blocks))
	for _, block := range m.Blocks {
		if block.Kind == BlockToolResult && block.ToolResult != nil {
			results = append(results, *block.ToolResult)
		}
	}
	return results
}

// ToolDef declares a tool the model may call.
type ToolDef struct {
	Name        string
	Description string
	// Parameters is a JSON Schema document describing the tool arguments.
	Parameters json.RawMessage
}

// StreamRequest is a provider independent chat completion request.
type StreamRequest struct {
	Model         string
	System        string
	Messages      []Message
	Tools         []ToolDef
	MaxTokens     int
	Temperature   *float64
	StopSequences []string
}

// EventKind discriminates StreamEvent variants.
type EventKind string

const (
	// EventTextDelta carries answer text.
	EventTextDelta EventKind = "text_delta"
	// EventThinkingDelta carries model reasoning.
	EventThinkingDelta EventKind = "thinking_delta"
	// EventToolCallDelta carries an incremental tool call fragment.
	EventToolCallDelta EventKind = "tool_call_delta"
	// EventUsage carries the final token accounting of the stream.
	EventUsage EventKind = "usage"
	// EventDone terminates a successful stream.
	EventDone EventKind = "done"
	// EventError terminates a failed stream.
	EventError EventKind = "error"
)

// ToolCallDelta is one incremental fragment of a streamed tool call.
//
// The first fragment for an index normally carries the call ID and the tool
// name, later fragments carry ArgumentsDelta. Concatenating every
// ArgumentsDelta for an index yields the JSON encoded arguments.
type ToolCallDelta struct {
	Index          int
	ID             string
	Name           string
	ArgumentsDelta string
}

// StreamEvent is one event emitted by a Client.
type StreamEvent struct {
	Kind       EventKind
	Text       string
	ToolCall   *ToolCallDelta
	Usage      *Usage
	StopReason string
	Err        error
}

// Usage reports token counts for one streamed request.
//
// InputTokens is the total prompt token count reported by the provider and
// includes the cached prefix reported separately in CacheReadTokens and
// CacheWriteTokens.
type Usage struct {
	InputTokens      int
	CacheReadTokens  int
	CacheWriteTokens int
	OutputTokens     int
}

// UncachedInputTokens returns the prompt tokens billed at the input rate.
func (u Usage) UncachedInputTokens() int {
	uncached := u.InputTokens - u.CacheReadTokens - u.CacheWriteTokens
	if uncached < 0 {
		return 0
	}
	return uncached
}

// TotalTokens returns prompt plus completion tokens.
func (u Usage) TotalTokens() int {
	return u.InputTokens + u.OutputTokens
}

// IsZero reports whether the provider reported no token counts at all.
func (u Usage) IsZero() bool {
	return u.InputTokens == 0 && u.CacheReadTokens == 0 && u.CacheWriteTokens == 0 && u.OutputTokens == 0
}

// Client streams chat completions from one provider.
type Client interface {
	// Provider reports which wire protocol the client speaks.
	Provider() Provider
	// Stream sends req and returns a channel of decoded events. The channel is
	// closed when the stream terminates, fails, or ctx is cancelled. When ctx
	// is cancelled the channel closes without a terminal event and callers can
	// inspect ctx.Err to distinguish cancellation from a truncated stream.
	// Failures detected before the stream starts are returned directly.
	Stream(ctx context.Context, req StreamRequest) (<-chan StreamEvent, error)
}

// APIError reports a provider side failure, either returned from Stream or
// delivered as an EventError.
type APIError struct {
	Provider   Provider
	StatusCode int
	Type       string
	Message    string
	RetryAfter time.Duration
}

// Error implements error.
func (e *APIError) Error() string {
	var b strings.Builder
	b.WriteString("llm: ")
	if e.Provider != "" {
		b.WriteString(string(e.Provider))
		b.WriteString(": ")
	}
	if e.StatusCode != 0 {
		fmt.Fprintf(&b, "status %d: ", e.StatusCode)
	}
	if e.Type != "" {
		b.WriteString(e.Type)
		b.WriteString(": ")
	}
	b.WriteString(e.Message)
	return b.String()
}

// Retryable reports whether the failure is transient by status code.
func (e *APIError) Retryable() bool {
	return retryableStatus(e.StatusCode)
}

// validateRequest rejects requests that no provider can encode.
func validateRequest(req StreamRequest) error {
	if strings.TrimSpace(req.Model) == "" {
		return fmt.Errorf("%w: model is required", ErrInvalidRequest)
	}
	if len(req.Messages) == 0 {
		return fmt.Errorf("%w: at least one message is required", ErrInvalidRequest)
	}
	return nil
}
