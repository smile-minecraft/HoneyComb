// Package acpserver implements the standalone WorkBee ACP server: a JSON-RPC
// 2.0 endpoint over stdio that exposes the swarm broker to an ACP client.
//
// The server answers initialize, session/new, session/load,
// session/set_config_option, session/prompt and session/cancel. A prompt is
// dispatched as one bee run, and the run events are streamed back as
// session/update notifications while the prompt call is still open, so a client
// sees progress before the turn ends.
//
// A dispatched prompt may lead with a single HTML tracking comment:
//
//	<!-- workbee: {"workId":"...","projectId":"...","scopePaths":[...],"branchName":"..."} -->
//
// The comment is stripped before the task reaches the model and its attribution
// is written to the run spec, the run telemetry and the session snapshot.
package acpserver

import (
	"encoding/json"
	"errors"
	"fmt"
)

// JSON-RPC 2.0 error codes returned by the server.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
	// codeSessionMissing reports a session/load or session/prompt of a session
	// the server has no snapshot for.
	codeSessionMissing = -32004
	// codeRunFailed reports a prompt whose bee run failed. The message says why
	// in one masked line and the data names the reason, so a host can tell a
	// missing model from any other failure.
	codeRunFailed = -32011
)

// Method names handled by the server.
const (
	MethodInitialize    = "initialize"
	MethodSessionNew    = "session/new"
	MethodSessionLoad   = "session/load"
	MethodSessionPrompt = "session/prompt"
	MethodSessionCancel = "session/cancel"
	// MethodSetConfigOption picks a value for one option of a session.
	MethodSetConfigOption = "session/set_config_option"
	// MethodSessionUpdate is the notification the server streams to the client.
	MethodSessionUpdate = "session/update"
)

// ErrSessionNotFound reports an unknown session id.
var ErrSessionNotFound = errors.New("acpserver: session not found")

// rpcMessage is one JSON-RPC 2.0 request, notification or response.
type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// rpcError is the JSON-RPC 2.0 error object.
type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Error implements the error interface.
func (e *rpcError) Error() string {
	if e == nil {
		return "acpserver: unknown error"
	}
	return fmt.Sprintf("acpserver: %d %s", e.Code, e.Message)
}

// newError builds one JSON-RPC error object.
func newError(code int, message string, data any) *rpcError {
	out := &rpcError{Code: code, Message: message}
	if data != nil {
		if encoded, err := json.Marshal(data); err == nil {
			out.Data = encoded
		}
	}
	return out
}

// errorResponse builds a JSON-RPC error response for id.
func errorResponse(id json.RawMessage, rpcErr *rpcError) rpcMessage {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return rpcMessage{JSONRPC: "2.0", ID: id, Error: rpcErr}
}

// sessionMissingError builds the error of an unknown session.
func sessionMissingError(sessionID string) *rpcError {
	return newError(codeSessionMissing, fmt.Sprintf("session/load: session %q is not known to this server", sessionID), map[string]any{
		"sessionId": sessionID,
		"reason":    ErrSessionNotFound.Error(),
	})
}
