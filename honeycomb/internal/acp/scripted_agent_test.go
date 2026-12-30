package acp

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
)

// promptOutcome tells the scripted agent how to answer a session/prompt after
// the turn updates were written.
type promptOutcome struct {
	// stopReason answers the prompt immediately when waitFor is empty.
	stopReason string
	// waitFor names the id of an agent initiated request whose answer ends the
	// turn; the prompt is then answered with stopReason.
	waitFor string
}

// waitingPrompt is a prompt whose answer waits for the host reply to an agent
// initiated request.
type waitingPrompt struct {
	id         json.RawMessage
	sessionID  string
	stopReason string
}

// scriptedAgent is a test ACP agent whose turns are written by the test. It
// answers initialize, session/new, session/load, and session/prompt, and it
// hands every response to an agent initiated request back to the test.
type scriptedAgent struct {
	turns   func(agent *scriptedAgent, sessionID string, turn int) (promptOutcome, error)
	answers chan rpcMessage
	// images makes initialize declare that the agent takes images in a prompt.
	images bool
	// embedded makes initialize declare that the agent takes embedded context.
	embedded bool
	// prompts keeps the params of every session/prompt, so a test sees exactly
	// what the host sent.
	prompts []json.RawMessage

	writeMu sync.Mutex
	enc     *json.Encoder

	mu       sync.Mutex
	sessions int
	turnsRun int
	waiting  map[string]waitingPrompt
	cancels  []string
	seen     []rpcMessage

	cancelCh chan string
}

// newScriptedAgent builds an agent driven by turns.
func newScriptedAgent(turns func(agent *scriptedAgent, sessionID string, turn int) (promptOutcome, error)) *scriptedAgent {
	return &scriptedAgent{
		turns:    turns,
		answers:  make(chan rpcMessage, 64),
		waiting:  make(map[string]waitingPrompt),
		cancelCh: make(chan string, 8),
	}
}

// serve answers ACP requests from in until the stream closes.
func (a *scriptedAgent) serve(in io.Reader, out io.Writer) error {
	a.enc = json.NewEncoder(out)
	decoder := json.NewDecoder(in)
	for {
		var message rpcMessage
		if err := decoder.Decode(&message); err != nil {
			return nil
		}
		if message.Method == "" {
			a.handleAnswer(message)
			continue
		}
		if err := a.handle(&message); err != nil {
			return err
		}
	}
}

// handle dispatches one host message.
func (a *scriptedAgent) handle(message *rpcMessage) error {
	switch message.Method {
	case "initialize":
		result := map[string]any{
			"protocolVersion": acpProtocolVersion,
			"agentInfo":       map[string]any{"name": "scripted-agent"},
		}
		caps := map[string]any{}
		if a.images {
			caps["image"] = true
		}
		if a.embedded {
			caps["embeddedContext"] = true
		}
		if len(caps) > 0 {
			result["agentCapabilities"] = map[string]any{"promptCapabilities": caps}
		}
		return a.respond(message.ID, result)
	case "session/new":
		a.mu.Lock()
		a.sessions++
		sessionID := fmt.Sprintf("scripted-session-%d", a.sessions)
		a.mu.Unlock()
		return a.respond(message.ID, map[string]any{"sessionId": sessionID})
	case "session/load":
		var params struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(message.Params, &params); err != nil {
			return a.respondError(message.ID, rpcCodeParseError, err.Error())
		}
		return a.respond(message.ID, map[string]any{"sessionId": params.SessionID})
	case "session/prompt":
		var params struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(message.Params, &params); err != nil {
			return a.respondError(message.ID, rpcCodeParseError, err.Error())
		}
		a.mu.Lock()
		a.turnsRun++
		turn := a.turnsRun
		a.prompts = append(a.prompts, message.Params)
		a.mu.Unlock()
		outcome, err := a.turns(a, params.SessionID, turn)
		if err != nil {
			return err
		}
		if outcome.waitFor != "" {
			a.mu.Lock()
			a.waiting[outcome.waitFor] = waitingPrompt{id: message.ID, sessionID: params.SessionID, stopReason: outcome.stopReason}
			a.mu.Unlock()
			return nil
		}
		return a.respond(message.ID, map[string]any{"stopReason": outcome.stopReason})
	case "session/cancel":
		var params struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(message.Params, &params); err != nil {
			return nil
		}
		waiting := a.recordCancel(params.SessionID)
		if len(waiting) == 0 {
			return nil
		}
		for _, prompt := range waiting {
			if err := a.respond(prompt.id, map[string]any{"stopReason": "cancelled"}); err != nil {
				return err
			}
		}
		return nil
	default:
		if len(message.ID) > 0 {
			return a.respondError(message.ID, rpcCodeMethodNotFound, "unknown method "+message.Method)
		}
		return nil
	}
}

// handleAnswer records the host answer to an agent initiated request and, when
// that answer completes a turn, answers the waiting prompt.
func (a *scriptedAgent) handleAnswer(message rpcMessage) {
	key := strings.Trim(string(message.ID), `"`)
	a.mu.Lock()
	prompt, waiting := a.waiting[key]
	if waiting {
		delete(a.waiting, key)
	}
	a.seen = append(a.seen, message)
	a.mu.Unlock()
	select {
	case a.answers <- message:
	default:
	}
	if waiting {
		_ = a.respond(prompt.id, map[string]any{"stopReason": prompt.stopReason})
	}
}

// promptParams returns the params of every session/prompt it received.
func (a *scriptedAgent) promptParams() []json.RawMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]json.RawMessage(nil), a.prompts...)
}

// answersFor returns every host answer the agent received for request id.
func (a *scriptedAgent) answersFor(id string) []rpcMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	answers := make([]rpcMessage, 0, len(a.seen))
	for _, message := range a.seen {
		if strings.Trim(string(message.ID), `"`) == id {
			answers = append(answers, message)
		}
	}
	return answers
}

// recordCancel stores the cancelled session and returns the prompts it releases.
func (a *scriptedAgent) recordCancel(sessionID string) []waitingPrompt {
	a.mu.Lock()
	a.cancels = append(a.cancels, sessionID)
	released := make([]waitingPrompt, 0, len(a.waiting))
	for key, prompt := range a.waiting {
		if prompt.sessionID != sessionID {
			continue
		}
		released = append(released, prompt)
		delete(a.waiting, key)
	}
	a.mu.Unlock()
	select {
	case a.cancelCh <- sessionID:
	default:
	}
	return released
}

// cancelsFor returns how many session/cancel notifications named sessionID.
func (a *scriptedAgent) cancelsFor(sessionID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	count := 0
	for _, cancelled := range a.cancels {
		if cancelled == sessionID {
			count++
		}
	}
	return count
}

// notify sends one session/update notification in the canonical ACP shape.
func (a *scriptedAgent) notify(sessionID string, update map[string]any) error {
	params, err := json.Marshal(map[string]any{"sessionId": sessionID, "update": update})
	if err != nil {
		return err
	}
	return a.write(rpcMessage{JSONRPC: jsonRPCVersion, Method: "session/update", Params: params})
}

// notifyRaw sends one session/update notification with a prebuilt update.
func (a *scriptedAgent) notifyRaw(sessionID string, update json.RawMessage) error {
	params, err := json.Marshal(map[string]any{"sessionId": sessionID, "update": update})
	if err != nil {
		return err
	}
	return a.write(rpcMessage{JSONRPC: jsonRPCVersion, Method: "session/update", Params: params})
}

// request sends an agent initiated request to the host.
func (a *scriptedAgent) request(id string, method string, params any) error {
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return a.write(rpcMessage{
		JSONRPC: jsonRPCVersion,
		ID:      json.RawMessage(strconvQuote(id)),
		Method:  method,
		Params:  data,
	})
}

// respond writes a successful JSON-RPC response.
func (a *scriptedAgent) respond(id json.RawMessage, result any) error {
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return a.write(rpcMessage{JSONRPC: jsonRPCVersion, ID: id, Result: data})
}

// respondError writes a JSON-RPC error response.
func (a *scriptedAgent) respondError(id json.RawMessage, code int, message string) error {
	return a.write(rpcMessage{JSONRPC: jsonRPCVersion, ID: id, Error: &RPCError{Code: code, Message: message}})
}

// write serialises one message onto the stream.
func (a *scriptedAgent) write(message rpcMessage) error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	return a.enc.Encode(message)
}

// strconvQuote renders id as a JSON string.
func strconvQuote(id string) string {
	quoted, err := json.Marshal(id)
	if err != nil {
		return `""`
	}
	return string(quoted)
}
