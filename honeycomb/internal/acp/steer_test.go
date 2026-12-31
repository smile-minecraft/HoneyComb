package acp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// steerParams is the payload the host sends with session/steer.
type steerParams struct {
	SessionID string `json:"sessionId"`
	Text      string `json:"text"`
}

// steerAgent is a duplex in-memory ACP agent whose session/prompt keeps
// streaming until the test releases it, so a test can steer a turn that is
// still running.
type steerAgent struct {
	// steerUnknownMethod makes session/steer answer JSON-RPC method not found,
	// which is how an agent refuses a method it does not implement.
	steerUnknownMethod bool
	// steerSteeredFlag makes session/steer answer the WorkBee shape
	// {"steered": true} instead of {"accepted": true}.
	steerSteeredFlag bool

	writeMu sync.Mutex
	enc     *json.Encoder

	mu      sync.Mutex
	methods []string
	steers  []steerParams

	promptStarted chan struct{}
	releasePrompt chan struct{}
	promptOnce    sync.Once
	releaseOnce   sync.Once
}

// newSteerAgent builds an agent that accepts session/steer and holds a prompt
// open until release is called.
func newSteerAgent() *steerAgent {
	return &steerAgent{
		promptStarted: make(chan struct{}),
		releasePrompt: make(chan struct{}),
	}
}

// serve answers ACP requests from in until the stream closes.
func (a *steerAgent) serve(in io.Reader, out io.Writer) error {
	a.enc = json.NewEncoder(out)
	decoder := json.NewDecoder(in)
	for {
		var message rpcMessage
		if err := decoder.Decode(&message); err != nil {
			return nil
		}
		a.recordMethod(message.Method)
		switch message.Method {
		case "initialize":
			result := map[string]any{
				"protocolVersion": acpProtocolVersion,
				"agentInfo":       map[string]any{"name": "steer-agent"},
				"agentCapabilities": map[string]any{
					"promptCapabilities": map[string]any{"image": false},
				},
			}
			if err := a.respond(message.ID, result); err != nil {
				return err
			}
		case "session/new":
			if err := a.respond(message.ID, map[string]any{"sessionId": steerTestSessionID}); err != nil {
				return err
			}
		case "session/prompt":
			// The turn runs on its own goroutine so the read loop keeps taking
			// requests, which is what lets a steer arrive mid turn.
			go a.answerPrompt(message.ID)
		case MethodSessionSteer:
			var params steerParams
			if err := json.Unmarshal(message.Params, &params); err != nil {
				if err := a.respondError(message.ID, rpcCodeParseError, err.Error()); err != nil {
					return err
				}
				continue
			}
			a.recordSteer(params)
			if a.steerUnknownMethod {
				if err := a.respondError(message.ID, rpcCodeMethodNotFound, "unknown method "+MethodSessionSteer); err != nil {
					return err
				}
				continue
			}
			result := map[string]any{
				"accepted":  true,
				"sessionId": params.SessionID,
				"turnId":    steerTestTurnID,
			}
			if a.steerSteeredFlag {
				result = map[string]any{
					"steered":   true,
					"sessionId": params.SessionID,
					"runId":     steerTestTurnID,
				}
			}
			if err := a.respond(message.ID, result); err != nil {
				return err
			}
		default:
			if len(message.ID) > 0 {
				if err := a.respondError(message.ID, rpcCodeMethodNotFound, "unknown method "+message.Method); err != nil {
					return err
				}
			}
		}
	}
}

// steerTestSessionID is the session the agent hands out on session/new.
const steerTestSessionID = "steer-session"

// steerTestTurnID is the turn the agent names when it accepts a steer.
const steerTestTurnID = "steer-turn"

// answerPrompt marks the prompt as running, waits for release, then ends it.
func (a *steerAgent) answerPrompt(id json.RawMessage) {
	a.promptOnce.Do(func() { close(a.promptStarted) })
	<-a.releasePrompt
	_ = a.respond(id, map[string]any{"stopReason": "end_turn"})
}

// release ends the running prompt. It is safe to call more than once.
func (a *steerAgent) release() {
	a.releaseOnce.Do(func() { close(a.releasePrompt) })
}

// recordMethod notes every method the host wrote.
func (a *steerAgent) recordMethod(method string) {
	if method == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.methods = append(a.methods, method)
}

// recordSteer notes one session/steer request.
func (a *steerAgent) recordSteer(params steerParams) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.steers = append(a.steers, params)
}

// seenMethods returns every method the host wrote, in order.
func (a *steerAgent) seenMethods() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.methods...)
}

// steeredParams returns the params of every session/steer request.
func (a *steerAgent) steeredParams() []steerParams {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]steerParams(nil), a.steers...)
}

// respond writes the result of request id.
func (a *steerAgent) respond(id json.RawMessage, result any) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return a.write(rpcMessage{JSONRPC: jsonRPCVersion, ID: id, Result: raw})
}

// respondError writes the JSON-RPC error of request id.
func (a *steerAgent) respondError(id json.RawMessage, code int, message string) error {
	return a.write(rpcMessage{
		JSONRPC: jsonRPCVersion,
		ID:      id,
		Error:   &RPCError{Code: code, Message: message},
	})
}

// write serialises one message onto the stream.
func (a *steerAgent) write(message rpcMessage) error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	return a.enc.Encode(message)
}

// steerCapabilities is the declaration of a provider that accepts session/steer.
func steerCapabilities(id string, supportsSteer bool) ProviderCapabilities {
	return ProviderCapabilities{
		ID:                   id,
		DisplayName:          "Steer Agent",
		Command:              "steer-agent",
		SupportsSessionSteer: supportsSteer,
	}
}

// steerTestClient builds a client over the in-memory duplex stream and runs the
// handshake, so a test starts from an initialized connection.
func steerTestClient(t *testing.T, caps ProviderCapabilities, agent *steerAgent) (*Client, context.Context, string) {
	t.Helper()
	client := newClientWithAgent(t, caps, agent.serve)
	t.Cleanup(agent.release)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	return client, ctx, sessionID
}

// TestSteerDuringPromptStream sends session/steer while the prompt of the same
// session is still streaming, and checks that the steer reaches the agent, is
// answered, and leaves both the turn and the single turn slot of Prompt intact.
func TestSteerDuringPromptStream(t *testing.T) {
	agent := newSteerAgent()
	client, ctx, sessionID := steerTestClient(t, steerCapabilities("steer-provider", true), agent)

	if !client.SupportsSteer() {
		t.Fatal("SupportsSteer() = false, want true for a provider declaring session/steer")
	}

	type promptAnswer struct {
		result PromptResult
		err    error
	}
	promptDone := make(chan promptAnswer, 1)
	go func() {
		result, err := client.Prompt(ctx, sessionID, "long running task")
		promptDone <- promptAnswer{result: result, err: err}
	}()
	select {
	case <-agent.promptStarted:
	case <-ctx.Done():
		t.Fatal("timed out waiting for session/prompt to reach the agent")
	}

	// The turn slot of the session still belongs to the running prompt.
	if _, err := client.Prompt(ctx, sessionID, "second prompt"); !errors.Is(err, ErrPromptInFlight) {
		t.Fatalf("Prompt() error = %v, want ErrPromptInFlight", err)
	}

	type steerAnswer struct {
		result SteerResult
		err    error
	}
	steered := make(chan steerAnswer, 1)
	go func() {
		result, err := client.Steer(ctx, sessionID, "focus on the failing test")
		steered <- steerAnswer{result: result, err: err}
	}()
	var answer steerAnswer
	select {
	case answer = <-steered:
	case <-ctx.Done():
		t.Fatal("Steer() did not return while session/prompt was streaming")
	}
	if answer.err != nil {
		t.Fatalf("Steer() error: %v", answer.err)
	}
	if !answer.result.Accepted {
		t.Error("SteerResult.Accepted = false, want true")
	}
	if answer.result.SessionID != sessionID {
		t.Errorf("SteerResult.SessionID = %q, want %q", answer.result.SessionID, sessionID)
	}
	if answer.result.TurnID != steerTestTurnID {
		t.Errorf("SteerResult.TurnID = %q, want %q", answer.result.TurnID, steerTestTurnID)
	}
	// The steer is not a turn of its own, so the prompt is still running.
	select {
	case got := <-promptDone:
		t.Fatalf("Prompt() finished while steering: result %+v, error %v", got.result, got.err)
	default:
	}
	if methods := agent.seenMethods(); !slices.Contains(methods, MethodSessionSteer) {
		t.Errorf("agent saw methods %v, want %s among them", methods, MethodSessionSteer)
	}
	steers := agent.steeredParams()
	if len(steers) != 1 {
		t.Fatalf("agent received %d session/steer requests, want 1", len(steers))
	}
	if steers[0].SessionID != sessionID || steers[0].Text != "focus on the failing test" {
		t.Errorf("session/steer params = %+v, want session %q with the steer text", steers[0], sessionID)
	}

	agent.release()
	select {
	case got := <-promptDone:
		if got.err != nil {
			t.Fatalf("Prompt() error: %v", got.err)
		}
		if got.result.StopReason != "end_turn" {
			t.Errorf("PromptResult.StopReason = %q, want end_turn", got.result.StopReason)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for the released prompt to finish")
	}
}

// TestSteerUnsupportedProvider checks that a provider which does not declare
// session/steer gets no request on the wire at all.
func TestSteerUnsupportedProvider(t *testing.T) {
	agent := newSteerAgent()
	client, ctx, sessionID := steerTestClient(t, steerCapabilities("plain-provider", false), agent)

	if client.SupportsSteer() {
		t.Fatal("SupportsSteer() = true, want false for a provider without session/steer")
	}
	result, err := client.Steer(ctx, sessionID, "hurry up")
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Steer() error = %v, want ErrUnsupported", err)
	}
	if result != (SteerResult{}) {
		t.Errorf("Steer() result = %+v, want the zero result", result)
	}
	if !strings.Contains(err.Error(), "plain-provider") {
		t.Errorf("Steer() error = %q, want it to name the provider", err)
	}
	if methods := agent.seenMethods(); slices.Contains(methods, MethodSessionSteer) {
		t.Errorf("agent saw %s although the provider does not declare it", MethodSessionSteer)
	}
}

// TestSteerUnknownMethodIsUnsupported checks the runtime probe: a provider that
// declares session/steer and then answers method not found is reported as
// unsupported rather than as a protocol failure.
func TestSteerUnknownMethodIsUnsupported(t *testing.T) {
	agent := newSteerAgent()
	agent.steerUnknownMethod = true
	client, ctx, sessionID := steerTestClient(t, steerCapabilities("steer-provider", true), agent)

	if _, err := client.Steer(ctx, sessionID, "focus"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Steer() error = %v, want ErrUnsupported", err)
	}
	if steers := agent.steeredParams(); len(steers) != 1 {
		t.Fatalf("agent received %d session/steer requests, want 1", len(steers))
	}
}

// TestSteerReadsTheWorkBeeSteeredFlag checks the answer of a WorkBee ACP
// server: it reports the accepted steer with a steered flag instead of
// accepted, and the host must read that as the running turn taking the
// message, not as a refused steer that falls back to interrupting the turn.
func TestSteerReadsTheWorkBeeSteeredFlag(t *testing.T) {
	agent := newSteerAgent()
	agent.steerSteeredFlag = true
	client, ctx, sessionID := steerTestClient(t, steerCapabilities("workbee", true), agent)

	result, err := client.Steer(ctx, sessionID, "focus on the lilies")
	if err != nil {
		t.Fatalf("Steer() error: %v", err)
	}
	if !result.Accepted {
		t.Error("SteerResult.Accepted = false, want true for a steered answer")
	}
	if result.SessionID != sessionID {
		t.Errorf("SteerResult.SessionID = %q, want %q", result.SessionID, sessionID)
	}
}

// TestSteerRejectsEmptyArguments checks that an unusable steer never reaches
// the wire.
func TestSteerRejectsEmptyArguments(t *testing.T) {
	agent := newSteerAgent()
	client, ctx, sessionID := steerTestClient(t, steerCapabilities("steer-provider", true), agent)

	cases := []struct {
		name      string
		sessionID string
		text      string
	}{
		{"missing session id", "", "hurry up"},
		{"blank session id", "   ", "hurry up"},
		{"missing text", sessionID, ""},
		{"blank text", sessionID, "   "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := client.Steer(ctx, tc.sessionID, tc.text); !errors.Is(err, ErrProtocol) {
				t.Fatalf("Steer() error = %v, want ErrProtocol", err)
			}
		})
	}
	if methods := agent.seenMethods(); slices.Contains(methods, MethodSessionSteer) {
		t.Errorf("agent saw %s although every steer was rejected before sending", MethodSessionSteer)
	}
}

// TestSteerRequiresInitialize checks that a steer on a connection without a
// handshake is refused before anything is written.
func TestSteerRequiresInitialize(t *testing.T) {
	agent := newSteerAgent()
	client := newClientWithAgent(t, steerCapabilities("steer-provider", true), agent.serve)
	t.Cleanup(agent.release)

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	if _, err := client.Steer(ctx, steerTestSessionID, "focus"); !errors.Is(err, ErrProtocol) {
		t.Fatalf("Steer() error = %v, want ErrProtocol before initialize", err)
	}
	if methods := agent.seenMethods(); len(methods) != 0 {
		t.Errorf("agent saw methods %v, want none", methods)
	}
}
