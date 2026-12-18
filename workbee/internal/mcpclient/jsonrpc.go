// Package mcpclient speaks the Model Context Protocol JSON-RPC 2.0 dialect over
// either a child process stdio pair or a streamable HTTP endpoint.
//
// The package carries no third-party dependencies: envelopes, transports and
// clients are built from the standard library so the WorkBee binary stays pure
// Go with cgo disabled.
package mcpclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// jsonrpcVersion is the only JSON-RPC envelope version MCP servers speak.
const jsonrpcVersion = "2.0"

// JSON-RPC 2.0 error codes used or surfaced by this package.
const (
	// CodeParseError reports invalid JSON received by the server.
	CodeParseError = -32700
	// CodeInvalidRequest reports a malformed JSON-RPC request envelope.
	CodeInvalidRequest = -32600
	// CodeMethodNotFound reports a method the server does not implement.
	CodeMethodNotFound = -32601
	// CodeInvalidParams reports invalid method parameters.
	CodeInvalidParams = -32602
	// CodeInternalError reports an internal server failure.
	CodeInternalError = -32603
)

// ErrProtocol reports a malformed JSON-RPC envelope from an MCP server.
var ErrProtocol = errors.New("mcpclient: protocol error")

// ErrInvalidConfig reports an Options or MCPServerSpec that cannot be used.
var ErrInvalidConfig = errors.New("mcpclient: invalid configuration")

// ErrTransportClosed reports an operation attempted on a closed transport.
var ErrTransportClosed = errors.New("mcpclient: transport closed")

// ErrClientClosed reports an operation attempted on a closed client.
var ErrClientClosed = errors.New("mcpclient: client closed")

// ErrResponseTooLarge reports a response body that exceeded the configured cap.
var ErrResponseTooLarge = errors.New("mcpclient: response exceeds the size limit")

// rpcMessage is one JSON-RPC 2.0 envelope. A message carries Method for
// requests and notifications and Result or Error for responses.
type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// rpcError is the error object of a JSON-RPC response.
type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// RequestError reports a JSON-RPC error response returned by the MCP server.
type RequestError struct {
	// Method is the JSON-RPC method that failed.
	Method string
	// Code is the JSON-RPC error code.
	Code int
	// Message is the server supplied error message.
	Message string
	// Data is the optional server supplied error payload.
	Data json.RawMessage
}

// Error implements the error interface.
func (e *RequestError) Error() string {
	var b strings.Builder
	b.WriteString("mcpclient: ")
	b.WriteString(e.Method)
	b.WriteString(": ")
	if e.Code != 0 {
		fmt.Fprintf(&b, "code %d: ", e.Code)
	}
	b.WriteString(e.Message)
	return b.String()
}

// marshalRequest encodes one JSON-RPC request or notification. A zero id
// encodes a notification, which carries no id member.
func marshalRequest(id int64, method string, params json.RawMessage) ([]byte, error) {
	msg := rpcMessage{JSONRPC: jsonrpcVersion, Method: method}
	if id > 0 {
		msg.ID = json.RawMessage(strconv.FormatInt(id, 10))
	}
	trimmed := strings.TrimSpace(string(params))
	if trimmed != "" {
		if !json.Valid([]byte(trimmed)) {
			return nil, fmt.Errorf("%w: params for %q are not valid JSON", ErrInvalidConfig, method)
		}
		msg.Params = json.RawMessage(trimmed)
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("%w: encode %q: %v", ErrInvalidConfig, method, err)
	}
	return payload, nil
}

// decodeID reads a JSON-RPC id member as a positive int64. Servers echo the
// numeric id we send, and a string encoded id is accepted for tolerance.
func decodeID(raw json.RawMessage) (int64, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return 0, false
	}
	var id int64
	if err := json.Unmarshal([]byte(trimmed), &id); err == nil {
		return id, true
	}
	var text string
	if err := json.Unmarshal([]byte(trimmed), &text); err == nil {
		if parsed, err := strconv.ParseInt(text, 10, 64); err == nil {
			return parsed, true
		}
	}
	return 0, false
}

// responseResult unwraps the result of a response envelope, converting a
// JSON-RPC error object into a *RequestError.
func responseResult(method string, msg rpcMessage) (json.RawMessage, error) {
	if msg.Error != nil {
		return nil, &RequestError{
			Method:  method,
			Code:    msg.Error.Code,
			Message: msg.Error.Message,
			Data:    msg.Error.Data,
		}
	}
	if len(msg.Result) == 0 {
		return nil, fmt.Errorf("%w: %s response carries neither result nor error", ErrProtocol, method)
	}
	return msg.Result, nil
}

// decodeMessages decodes the JSON-RPC messages carried by one response body.
// A body is either a single JSON envelope or an SSE stream of data lines.
func decodeMessages(body []byte, contentType string) ([]rpcMessage, error) {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return nil, nil
	}
	if strings.Contains(strings.ToLower(contentType), "text/event-stream") {
		return decodeSSE(trimmed)
	}
	var msg rpcMessage
	if err := json.Unmarshal([]byte(trimmed), &msg); err != nil {
		// A batch response is a JSON array of envelopes.
		var batch []rpcMessage
		if batchErr := json.Unmarshal([]byte(trimmed), &batch); batchErr != nil {
			return nil, fmt.Errorf("%w: decode response: %v", ErrProtocol, err)
		}
		return batch, nil
	}
	return []rpcMessage{msg}, nil
}

// decodeSSE decodes the data lines of a text/event-stream body.
func decodeSSE(body string) ([]rpcMessage, error) {
	var messages []rpcMessage
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var msg rpcMessage
		if err := json.Unmarshal([]byte(payload), &msg); err != nil {
			return nil, fmt.Errorf("%w: decode event stream message: %v", ErrProtocol, err)
		}
		messages = append(messages, msg)
	}
	return messages, nil
}

// findResponse selects the message that answers id.
func findResponse(messages []rpcMessage, id int64) (rpcMessage, bool) {
	for _, msg := range messages {
		if msg.Method != "" {
			continue
		}
		if got, ok := decodeID(msg.ID); ok && got == id {
			return msg, true
		}
	}
	return rpcMessage{}, false
}
