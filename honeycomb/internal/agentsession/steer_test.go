package agentsession

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// steerProviderID is the provider every agent of this file runs as.
const steerProviderID = "steer-tester"

// steerWire is one JSON-RPC message on the wire of the agent of a test.
type steerWire struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *steerWireError `json:"error,omitempty"`
}

// steerWireError is the JSON-RPC error object of the agent of a test.
type steerWireError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// steerPrompt is one session/prompt the agent of a test was given.
type steerPrompt struct {
	SessionID string
	Text      string
}

// steerAgent is an ACP agent that runs inside the test: it streams, waits to be
// stopped, steers and fails exactly as a test asks it to, and records every
// method the host wrote. One agent outlives the processes the manager starts
// for it, so a test sees the whole conversation across them.
//
// The switches are set before the agent is handed to a manager and never change
// after, so reading them without the mutex is safe.
type steerAgent struct {
	// declaredSteer is whether the provider declares session/steer support.
	declaredSteer bool
	// acceptSteer is whether the agent really takes a steering message. False
	// beside a declared support is the provider that answers the method with
	// method not found, the way an agent that does not implement it does.
	acceptSteer bool
	// loadSession is whether the provider can resume a conversation.
	loadSession bool
	// dieOnCancel makes the process end when its turn is stopped, the way an
	// external agent that drops its connection does.
	dieOnCancel bool
	// declareImages enables promptCapabilities.image during initialize.
	declareImages bool

	mu       sync.Mutex
	methods  []string
	prompts  []steerPrompt
	steers   []string
	loads    []string
	cancels  int
	sessions int
	// waits holds the channel a running prompt of a session waits on until the
	// host stops it or the test lets it finish.
	waits map[string]chan string
}

// steerProc is one agent process of a test: its own stream and its own
// conversation.
type steerProc struct {
	agent *steerAgent
	// close ends the stream of this process once, from either side.
	close func()

	writeMu sync.Mutex
	enc     *json.Encoder
}

// capabilities is what the manager resolves for the provider of this agent.
func (a *steerAgent) capabilities() acp.ProviderCapabilities {
	return acp.ProviderCapabilities{
		ID:                   steerProviderID,
		DisplayName:          "Steer Agent",
		Command:              "steer-agent-that-is-never-started",
		SupportsSessionLoad:  a.loadSession,
		SupportsSessionSteer: a.declaredSteer,
	}
}

// start opens one stream to a new process of this agent, the way a provider
// that runs inside the host does.
func (a *steerAgent) start(_ context.Context, _ acp.ProviderCapabilities, _ acp.AgentProfile) (io.ReadWriteCloser, error) {
	toAgent, toAgentW := io.Pipe()
	toHost, toHostW := io.Pipe()
	var once sync.Once
	proc := &steerProc{agent: a}
	proc.close = func() {
		once.Do(func() {
			_ = toHostW.Close()
			_ = toAgent.Close()
		})
	}
	go func() {
		defer proc.close()
		_ = a.serve(proc, toAgent, toHostW)
	}()
	return &steerStream{reader: toHost, writer: toAgentW}, nil
}

// steerStream is the host side of one agent process of a test.
type steerStream struct {
	reader *io.PipeReader
	writer *io.PipeWriter
}

func (s *steerStream) Read(p []byte) (int, error)  { return s.reader.Read(p) }
func (s *steerStream) Write(p []byte) (int, error) { return s.writer.Write(p) }

func (s *steerStream) Close() error {
	return errors.Join(s.reader.Close(), s.writer.Close())
}

// serve answers the requests of the host until the stream ends.
func (a *steerAgent) serve(proc *steerProc, in io.Reader, out io.Writer) error {
	proc.enc = json.NewEncoder(out)
	decoder := json.NewDecoder(in)
	for {
		var message steerWire
		if err := decoder.Decode(&message); err != nil {
			return nil
		}
		a.record(message.Method)
		switch message.Method {
		case "initialize":
			proc.reply(message.ID, map[string]any{
				"protocolVersion": 1,
				"agentInfo":       map[string]any{"name": "steer-agent"},
				"agentCapabilities": map[string]any{
					"loadSession":        a.loadSession,
					"promptCapabilities": map[string]any{"image": a.declareImages},
				},
			})
		case "session/new":
			a.mu.Lock()
			a.sessions++
			sessionID := "agent-session-" + strconv.Itoa(a.sessions)
			a.mu.Unlock()
			proc.reply(message.ID, map[string]any{"sessionId": sessionID})
		case "session/load":
			var params struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(message.Params, &params)
			a.mu.Lock()
			a.loads = append(a.loads, params.SessionID)
			a.mu.Unlock()
			proc.reply(message.ID, map[string]any{"sessionId": params.SessionID})
		case "session/prompt":
			// The turn runs on its own goroutine so the read loop keeps taking
			// requests, which is what lets a steer or a stop arrive mid turn.
			go a.answer(proc, message.ID, message.Params)
		case "session/cancel":
			var params struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(message.Params, &params)
			a.cancel(params.SessionID)
		case acp.MethodSessionSteer:
			var params struct {
				SessionID string `json:"sessionId"`
				Text      string `json:"text"`
			}
			_ = json.Unmarshal(message.Params, &params)
			a.mu.Lock()
			a.steers = append(a.steers, params.Text)
			takes := a.acceptSteer
			a.mu.Unlock()
			if !takes {
				proc.replyError(message.ID, -32601, "unknown method "+acp.MethodSessionSteer)
				continue
			}
			proc.reply(message.ID, map[string]any{
				"accepted": true, "sessionId": params.SessionID, "turnId": "agent-turn",
			})
		default:
			if len(message.ID) > 0 {
				proc.replyError(message.ID, -32601, "unknown method "+message.Method)
			}
		}
	}
}

// answer runs one turn the way the last line of its prompt asks.
func (a *steerAgent) answer(proc *steerProc, id json.RawMessage, raw json.RawMessage) {
	var params struct {
		SessionID string `json:"sessionId"`
		Prompt    []struct {
			Text string `json:"text"`
		} `json:"prompt"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		proc.replyError(id, -32700, err.Error())
		return
	}
	text := ""
	for _, block := range params.Prompt {
		text += block.Text
	}
	a.mu.Lock()
	wait := a.waits[params.SessionID]
	if wait == nil {
		wait = make(chan string, 1)
		a.waits[params.SessionID] = wait
	}
	a.prompts = append(a.prompts, steerPrompt{SessionID: params.SessionID, Text: text})
	a.mu.Unlock()

	line := lastLine(text)
	verb, _, _ := strings.Cut(line, " ")
	switch verb {
	case "work":
		// Streams a word and holds the turn open until the host stops it or
		// the test lets it finish.
		proc.say(params.SessionID, "working")
		reason := <-wait
		if reason == "cancelled" && a.dieOnCancel {
			// The process drops its connection instead of answering, the way
			// an external agent that lost its model does.
			proc.close()
			return
		}
		proc.reply(id, map[string]any{"stopReason": reason})
	case "fail":
		// Says what it got so far and then fails the way a provider that lost
		// its model does.
		proc.say(params.SessionID, "half")
		proc.replyError(id, -32011, "the run could not finish")
	default:
		// The last line of a prompt is what the host asks for: the message
		// itself, or the message behind the briefing of a handoff.
		proc.say(params.SessionID, line)
		proc.reply(id, map[string]any{"stopReason": "end_turn"})
	}
}

// lastLine is what the host asks of a turn: the last line of the prompt, which
// is the message itself for an agent that was briefed before it.
func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// record notes one method the host wrote.
func (a *steerAgent) record(method string) {
	if method == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.methods = append(a.methods, method)
}

// cancel stops the running turn of a session the way the protocol asks.
func (a *steerAgent) cancel(sessionID string) {
	a.mu.Lock()
	a.cancels++
	wait := a.waits[sessionID]
	a.mu.Unlock()
	if wait == nil {
		return
	}
	select {
	case wait <- "cancelled":
	default:
	}
}

// release lets every turn that is still waiting finish on its own, the way a
// test that is done with the turn of the agent lets it end.
func (a *steerAgent) release() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, wait := range a.waits {
		select {
		case wait <- "end_turn":
		default:
		}
	}
}

// seenMethods returns every method the host wrote, in order.
func (a *steerAgent) seenMethods() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.methods...)
}

// promptTexts returns the text of every prompt the agent was given, in order.
func (a *steerAgent) promptTexts() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, 0, len(a.prompts))
	for _, prompt := range a.prompts {
		out = append(out, prompt.Text)
	}
	return out
}

// promptSessions returns the conversation of every prompt, in order.
func (a *steerAgent) promptSessions() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, 0, len(a.prompts))
	for _, prompt := range a.prompts {
		out = append(out, prompt.SessionID)
	}
	return out
}

// steeredTexts returns the text of every steering message the host sent.
func (a *steerAgent) steeredTexts() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.steers...)
}

// loadedSessions returns the conversations the host asked to resume.
func (a *steerAgent) loadedSessions() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.loads...)
}

// cancelled reports how often the host asked the agent to stop a turn.
func (a *steerAgent) cancelled() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cancels
}

// prompts reports how many prompts the agent was given.
func (a *steerAgent) promptCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.prompts)
}

// say writes one chunk of the reply of a session.
func (p *steerProc) say(sessionID, text string) {
	p.update(sessionID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]string{"type": "text", "text": text},
	})
}

// update writes one session/update notification in the canonical ACP shape.
func (p *steerProc) update(sessionID string, update map[string]any) {
	raw, err := json.Marshal(map[string]any{"sessionId": sessionID, "update": update})
	if err != nil {
		return
	}
	p.write(steerWire{JSONRPC: "2.0", Method: "session/update", Params: raw})
}

// reply writes the result of one request.
func (p *steerProc) reply(id json.RawMessage, result any) {
	p.write(steerWire{JSONRPC: "2.0", ID: id, Result: result})
}

// replyError writes the JSON-RPC error of one request.
func (p *steerProc) replyError(id json.RawMessage, code int, message string) {
	p.write(steerWire{JSONRPC: "2.0", ID: id, Error: &steerWireError{Code: code, Message: message}})
}

// write serialises one message onto the stream of the process.
func (p *steerProc) write(message steerWire) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.enc == nil {
		return
	}
	_ = p.enc.Encode(message)
}

// newSteerBench is a manager over the in-process agent of this file.
func newSteerBench(t *testing.T, agent *steerAgent) *bench {
	t.Helper()
	agent.waits = map[string]chan string{}
	return newBench(t, func(cfg *Config) {
		cfg.AgentFor = func(string) (acp.ProviderCapabilities, error) { return agent.capabilities(), nil }
		cfg.ClientOptions = append(cfg.ClientOptions, acp.WithInProcessStarter(steerProviderID, agent.start))
	})
}

// steer hands one message of the user to a session.
func (b *bench) steer(id, text string) (protocol.SteerResult, error) {
	b.t.Helper()
	return b.m.Steer(b.t.Context(), id, orchestrator.SessionMessage{SessionID: id, Text: text})
}

// steerFromParent hands one message of the conversation that handed this
// session out to it.
func (b *bench) steerFromParent(id, text string) (protocol.SteerResult, error) {
	b.t.Helper()
	return b.m.SteerDispatched(b.t.Context(), id, orchestrator.SessionMessage{SessionID: id, Text: text})
}

// until polls the agent of the bench until what the test waits for happened.
func (b *bench) until(what string, ok func() bool) {
	b.t.Helper()
	deadline := time.Now().Add(testTimeout)
	for !ok() {
		if time.Now().After(deadline) {
			b.t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestSteerInjectsIntoTheRunningTurn pins the native path: an agent that takes
// a runtime steering message gets it while its turn keeps streaming, and the
// turn is neither stopped nor started again.
func TestSteerInjectsIntoTheRunningTurn(t *testing.T) {
	agent := &steerAgent{declaredSteer: true, acceptSteer: true, loadSession: true}
	b := newSteerBench(t, agent)
	b.send("s1", "work")
	b.wait("s1", "the agent streams", talking)

	result, err := b.steer("s1", "focus on the roses")
	if err != nil {
		t.Fatalf("Steer: %v", err)
	}
	if err := result.Validate(); err != nil {
		t.Errorf("result: %v", err)
	}
	if !result.Accepted || result.Interrupted || result.Mode != protocol.SteerDeliveryInFlight {
		t.Fatalf("result = %+v, want an accepted in_flight delivery", result)
	}
	if result.SessionID != "s1" || result.RunID == "" || result.AcceptedAt.IsZero() {
		t.Errorf("result = %+v, want the session and the run it reached", result)
	}
	if got := agent.steeredTexts(); !slices.Equal(got, []string{"focus on the roses"}) {
		t.Errorf("steering messages = %q", got)
	}
	if n := agent.cancelled(); n != 0 {
		t.Errorf("the turn was stopped %d times, want it left running", n)
	}
	if state := b.state("s1"); state.Status != StatusRunning || state.Draft != "working" {
		t.Errorf("state after the steer = %+v, want the same turn still streaming", state)
	}
	if got := agent.promptCount(); got != 1 {
		t.Errorf("the agent was given %d prompts, want the one turn", got)
	}

	agent.release()
	if state := b.rest("s1"); state.Outcome != MomentDone || state.Status != StatusIdle {
		t.Errorf("state = %+v, want the turn to end by itself", state)
	}
	if got := b.store.replies("s1"); !slices.Equal(got, []string{"working"}) {
		t.Errorf("replies = %q", got)
	}
}

// TestSteerCutsAnAgentThatCanNotSteerShort pins the degraded path: an external
// agent that does not take a steering message is stopped in a controlled way,
// goes on with the message at once in the conversation it already holds, and
// keeps everything that waited behind the turn.
func TestSteerCutsAnAgentThatCanNotSteerShort(t *testing.T) {
	agent := &steerAgent{declaredSteer: false, loadSession: true}
	b := newSteerBench(t, agent)
	b.send("s1", "work")
	b.wait("s1", "the agent streams", talking)
	b.send("s1", "water them")

	result, err := b.steer("s1", "focus on the roses")
	if err != nil {
		t.Fatalf("Steer: %v", err)
	}
	if err := result.Validate(); err != nil {
		t.Errorf("result: %v", err)
	}
	if !result.Accepted || !result.Interrupted || result.Mode != protocol.SteerDeliveryInterruptAndResume {
		t.Fatalf("result = %+v, want an accepted interrupt_and_resume delivery", result)
	}
	if result.RunID == "" {
		t.Error("result names no run, want the turn it interrupted")
	}
	if got := agent.steeredTexts(); len(got) != 0 {
		t.Errorf("the agent was sent %q although it takes no steering message", got)
	}
	b.until("the agent is asked to stop", func() bool { return agent.cancelled() > 0 })

	if state := b.rest("s1"); state.Outcome != MomentDone {
		t.Errorf("state = %+v, want the session to end resting", state)
	}
	if got, want := agent.promptTexts(), []string{"work", "focus on the roses", "water them"}; !slices.Equal(got, want) {
		t.Errorf("prompts = %q, want %q: the steer goes first and nothing queued is lost", got, want)
	}
	// The conversation the agent held goes on, so nothing of it is briefed or
	// resumed: the turn that was cut and the one that followed share it.
	if got := agent.promptSessions(); len(got) != 3 || got[0] != got[1] || got[1] != got[2] {
		t.Errorf("conversations = %q, want one conversation for every prompt", got)
	}
	if got := agent.loadedSessions(); len(got) != 0 {
		t.Errorf("resumed conversations = %q, want none: the process never went", got)
	}
	stored, ok := b.store.Session("s1")
	if !ok || stored.ResumeID != agent.promptSessions()[0] {
		t.Errorf("stored session = %+v, want the id of the conversation kept", stored)
	}
	replies := b.store.replies("s1")
	if !slices.Contains(replies, "working") {
		t.Errorf("replies = %q, want the partial reply of the turn that was cut", replies)
	}
	if !slices.Contains(replies, "You steered Steer Agent.") {
		t.Errorf("replies = %q, want the transcript to say what happened to the turn", replies)
	}
}

// TestSteerFallsBackWhenTheAgentRefusesTheMethod pins the provider that
// declares session/steer and answers it with method not found: the message is
// not lost, it is delivered by cutting the turn short instead.
func TestSteerFallsBackWhenTheAgentRefusesTheMethod(t *testing.T) {
	agent := &steerAgent{declaredSteer: true, acceptSteer: false, loadSession: true}
	b := newSteerBench(t, agent)
	b.send("s1", "work")
	b.wait("s1", "the agent streams", talking)

	result, err := b.steer("s1", "focus on the roses")
	if err != nil {
		t.Fatalf("Steer: %v", err)
	}
	if result.Mode != protocol.SteerDeliveryInterruptAndResume || !result.Interrupted || !result.Accepted {
		t.Fatalf("result = %+v, want the degraded delivery", result)
	}
	b.until("the agent is asked to stop", func() bool { return agent.cancelled() > 0 })
	if state := b.rest("s1"); state.Outcome != MomentDone {
		t.Errorf("state = %+v", state)
	}
	if got, want := agent.promptTexts(), []string{"work", "focus on the roses"}; !slices.Equal(got, want) {
		t.Errorf("prompts = %q, want %q", got, want)
	}
}

// TestSteerOfARestingSessionQueues pins that a session with nothing to do takes
// the message the way it takes any other: it opens the turn and reports the
// ordinary queued delivery.
func TestSteerOfARestingSessionQueues(t *testing.T) {
	agent := &steerAgent{declaredSteer: true, acceptSteer: true, loadSession: true}
	b := newSteerBench(t, agent)

	result, err := b.steer("s1", "plant them")
	if err != nil {
		t.Fatalf("Steer: %v", err)
	}
	if err := result.Validate(); err != nil {
		t.Errorf("result: %v", err)
	}
	if !result.Accepted || result.Interrupted || result.Mode != protocol.SteerDeliveryQueued {
		t.Fatalf("result = %+v, want an accepted queued delivery", result)
	}
	if got := agent.steeredTexts(); len(got) != 0 {
		t.Errorf("a resting session was sent %q", got)
	}
	if state := b.rest("s1"); state.Outcome != MomentDone {
		t.Errorf("state = %+v", state)
	}
	if got, want := agent.promptTexts(), []string{"plant them"}; !slices.Equal(got, want) {
		t.Errorf("prompts = %q, want %q", got, want)
	}
	if got := b.store.replies("s1"); !slices.Equal(got, []string{"plant them"}) {
		t.Errorf("replies = %q", got)
	}
}

// TestAParentSteersItsOwnTurnInFlight pins that the conversation that handed a
// session out may steer its own turn while it is the one being answered.
func TestAParentSteersItsOwnTurnInFlight(t *testing.T) {
	agent := &steerAgent{declaredSteer: true, acceptSteer: true, loadSession: true}
	b := newSteerBench(t, agent)
	b.dispatch("s1", "work")
	b.wait("s1", "the agent streams", talking)

	result, err := b.steerFromParent("s1", "narrow it down")
	if err != nil {
		t.Fatalf("SteerDispatched: %v", err)
	}
	if result.Mode != protocol.SteerDeliveryInFlight || !result.Accepted {
		t.Fatalf("result = %+v, want an accepted in_flight delivery", result)
	}
	agent.release()
	if state := b.rest("s1"); state.Outcome != MomentDone || state.UsersTurn {
		t.Errorf("state = %+v", state)
	}
}

// TestASteerOfAParentIsRefusedWhileTheUserWorks pins the boundary of a
// takeover: from the moment the user writes into the session until the agent
// has answered, nobody but the user steers it. The user keeps both doors.
func TestASteerOfAParentIsRefusedWhileTheUserWorks(t *testing.T) {
	agent := &steerAgent{declaredSteer: true, acceptSteer: true, loadSession: true}
	b := newSteerBench(t, agent)
	b.dispatch("s1", "work")
	b.wait("s1", "the agent streams", talking)

	// The message of the user waits behind the turn of the parent.
	b.send("s1", "work")
	if !b.state("s1").UsersTurn {
		t.Fatal("a waiting message of the user does not count")
	}
	if _, err := b.steerFromParent("s1", "narrow it down"); !errors.Is(err, ErrUsersTurn) {
		t.Errorf("SteerDispatched = %v, want ErrUsersTurn", err)
	}
	if got := agent.steeredTexts(); len(got) != 0 {
		t.Errorf("the parent steered the turn of the user with %q", got)
	}
	if result, err := b.steer("s1", "and fast"); err != nil || !result.Accepted {
		t.Fatalf("the user can not steer: %+v, %v", result, err)
	}
	agent.release()

	// The turn of the user runs now, and it is the user's alone.
	b.wait("s1", "the turn of the user", func(s State) bool { return s.UsersTurn && s.Status == StatusRunning })
	if _, err := b.steerFromParent("s1", "one more thing"); !errors.Is(err, ErrUsersTurn) {
		t.Errorf("SteerDispatched during the turn of the user = %v, want ErrUsersTurn", err)
	}
	agent.release()
	if state := b.rest("s1"); state.Outcome != MomentDone {
		t.Errorf("state = %+v", state)
	}
	// Once the agent answered, the parent may steer the session again.
	if result, err := b.steerFromParent("s1", "start over"); err != nil || !result.Accepted {
		t.Fatalf("SteerDispatched after the turn of the user = %+v, %v", result, err)
	}
	agent.release()
	b.rest("s1")
}

// TestAPartialReplyOutlivesAFailedTurn pins what a turn that fails leaves
// behind: the words it already streamed reach the transcript before its process
// goes, the conversation id stays bound, and the message that comes next is
// briefed with them by an agent that can not resume the conversation.
func TestAPartialReplyOutlivesAFailedTurn(t *testing.T) {
	agent := &steerAgent{declaredSteer: false, loadSession: false}
	b := newSteerBench(t, agent)
	b.send("s1", "fail")

	state := b.rest("s1")
	if state.Status != StatusFailed || state.Outcome != MomentFailed {
		t.Fatalf("state = %+v, want a failed turn", state)
	}
	if got := b.store.replies("s1"); !slices.Equal(got, []string{"half"}) {
		t.Errorf("replies = %q, want the partial reply written once", got)
	}
	stored, ok := b.store.Session("s1")
	if !ok || stored.ResumeID == "" {
		t.Fatalf("stored session = %+v, want the conversation of the failed turn kept", stored)
	}
	kept := stored.ResumeID

	b.ask("s1", "say again")
	if got, ok := b.store.Session("s1"); !ok || got.ResumeID == kept {
		t.Errorf("stored session = %+v, want a new conversation: the agent can not resume one", got)
	}
	texts := agent.promptTexts()
	if len(texts) != 2 {
		t.Fatalf("prompts = %q, want the failed one and the one after it", texts)
	}
	if !strings.Contains(texts[1], "half") || !strings.Contains(texts[1], "say again") {
		t.Errorf("briefing = %q, want the partial reply and the new message", texts[1])
	}
	if got := b.store.replies("s1"); !slices.Equal(got, []string{"half", "say again"}) {
		t.Errorf("replies = %q, want the partial reply left as it was", got)
	}
}

// TestASteeredConversationIsBriefedWithThePartialReply pins the lossless half
// of the degraded steer for an agent that can not resume its conversation: the
// message the steer wrote is in the transcript before the turn it cut ends, so
// the briefing of the next conversation carries that turn's partial reply
// beside the transcript it was cut from.
func TestASteeredConversationIsBriefedWithThePartialReply(t *testing.T) {
	agent := &steerAgent{declaredSteer: false, loadSession: false, dieOnCancel: true}
	b := newSteerBench(t, agent)
	b.send("s1", "work")
	b.wait("s1", "the agent streams", talking)

	// The daemon stores the message of the user before it steers, so the
	// transcript holds the partial reply of the turn that is cut after it.
	promptID := b.store.add("s1", "user", "focus on the roses")
	result, err := b.m.Steer(WithPromptID(b.t.Context(), promptID), "s1",
		orchestrator.SessionMessage{SessionID: "s1", Text: "focus on the roses"})
	if err != nil {
		t.Fatalf("Steer: %v", err)
	}
	if result.Mode != protocol.SteerDeliveryInterruptAndResume || !result.Interrupted {
		t.Fatalf("result = %+v, want the degraded delivery", result)
	}
	if state := b.rest("s1"); state.Outcome != MomentDone {
		t.Errorf("state = %+v", state)
	}
	if got := b.store.replies("s1"); !slices.Equal(got, []string{"working", "You steered Steer Agent.", "focus on the roses"}) {
		t.Errorf("replies = %q", got)
	}
	texts := agent.promptTexts()
	if len(texts) != 2 {
		t.Fatalf("prompts = %q, want the turn that was cut and the one that went on", texts)
	}
	if !strings.Contains(texts[1], "working") || !strings.Contains(texts[1], "focus on the roses") {
		t.Errorf("briefing = %q, want the partial reply of the cut turn and the new message", texts[1])
	}
	if !strings.Contains(texts[1], "## Handoff Summary") {
		t.Errorf("briefing = %q, want a handoff summary", texts[1])
	}
}

// TestSteerOfAStoppingTurnDoesNotInjectInFlight verifies that once a running
// turn has been asked to stop (Cancel), a subsequent Steer never calls
// session/steer into the dying turn and instead queues it via
// interrupt_and_resume so the steering message is not lost.
func TestSteerOfAStoppingTurnDoesNotInjectInFlight(t *testing.T) {
	agent := &steerAgent{declaredSteer: true, acceptSteer: true, loadSession: true}
	b := newSteerBench(t, agent)
	b.send("s1", "work")
	b.wait("s1", "the agent streams", talking)

	live, err := b.m.session("s1", false)
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	live.mu.Lock()
	current := live.turn
	current.stopped = true
	client, acpSession := current.client, current.acpSession
	live.mu.Unlock()

	result, err := b.m.Steer(b.t.Context(), "s1", orchestrator.SessionMessage{
		SessionID: "s1", Text: "do not lose me",
	})
	if err != nil {
		t.Fatalf("Steer: %v", err)
	}
	if result.Mode != protocol.SteerDeliveryInterruptAndResume || !result.Interrupted {
		t.Fatalf("result = %+v, want interrupt_and_resume when turn is already stopping", result)
	}
	if got := agent.steeredTexts(); len(got) != 0 {
		t.Fatalf("session/steer calls = %q, want none on a stopping turn", got)
	}
	// Complete the in-progress stop of the first turn so the queued steer executes next.
	live.askToStop(current, client, acpSession)
	if state := b.rest("s1"); state.Outcome != MomentDone {
		t.Errorf("state = %+v, want the steered follow-up turn to finish", state)
	}
	if got := b.store.replies("s1"); !slices.Contains(got, "do not lose me") {
		t.Errorf("replies = %q, want the steered message answered in the next turn", got)
	}
}

// TestSteerWithAttachmentsFallsBackToInterruptAndResume verifies that a
// steering message carrying attachments does not take the text-only in-flight
// path and instead falls back to interrupt_and_resume so attachments are never
// silently dropped.
func TestSteerWithAttachmentsFallsBackToInterruptAndResume(t *testing.T) {
	agent := &steerAgent{declaredSteer: true, acceptSteer: true, loadSession: true, declareImages: true}
	b := newSteerBench(t, agent)
	b.store.mu.Lock()
	if b.store.attachments == nil {
		b.store.attachments = map[string]map[string]Attachment{}
	}
	b.store.attachments["s1"] = map[string]Attachment{
		"img-1": {ID: "img-1", MIMEType: "image/png", Data: []byte("png")},
	}
	b.store.mu.Unlock()
	b.send("s1", "work")
	b.wait("s1", "the agent streams", talking)

	result, err := b.m.Steer(b.t.Context(), "s1", orchestrator.SessionMessage{
		SessionID: "s1",
		Text:      "inspect this screenshot",
		Attachments: []orchestrator.SessionAttachment{
			{ID: "img-1", MIMEType: "image/png"},
		},
	})
	if err != nil {
		t.Fatalf("Steer: %v", err)
	}
	if result.Mode != protocol.SteerDeliveryInterruptAndResume || !result.Interrupted {
		t.Fatalf("result = %+v, want interrupt_and_resume when attachments are present", result)
	}
	if got := agent.steeredTexts(); len(got) != 0 {
		t.Fatalf("session/steer calls = %q, want none when attachments are present", got)
	}
	if state := b.rest("s1"); state.Outcome != MomentDone {
		t.Errorf("state = %+v, want follow-up turn to complete", state)
	}
	if got := b.store.replies("s1"); !slices.Contains(got, "inspect this screenshot") {
		t.Errorf("replies = %q, want steered message with attachments delivered", got)
	}
}

// TestASteeredConversationWithoutPromptIDDoesNotDuplicatePartialReply verifies
// that when Steer is called without WithPromptID on an agent that cannot resume
// its session, handoffWith recognizes the partial reply already persisted before
// the trailing system steer notice and does not append it a second time.
func TestASteeredConversationWithoutPromptIDDoesNotDuplicatePartialReply(t *testing.T) {
	agent := &steerAgent{declaredSteer: false, loadSession: false, dieOnCancel: true}
	b := newSteerBench(t, agent)
	b.send("s1", "work")
	b.wait("s1", "the agent streams", talking)

	result, err := b.m.Steer(b.t.Context(), "s1",
		orchestrator.SessionMessage{SessionID: "s1", Text: "pivot without prompt id"})
	if err != nil {
		t.Fatalf("Steer: %v", err)
	}
	if result.Mode != protocol.SteerDeliveryInterruptAndResume || !result.Interrupted {
		t.Fatalf("result = %+v, want interrupt_and_resume", result)
	}
	if state := b.rest("s1"); state.Outcome != MomentDone {
		t.Fatalf("state = %+v, want follow-up turn to finish", state)
	}
	texts := agent.promptTexts()
	if len(texts) != 2 {
		t.Fatalf("prompts = %q, want cut turn and resumed turn", texts)
	}
	if got := strings.Count(texts[1], "working"); got != 1 {
		t.Errorf("handoff prompt contains %d copies of partial reply %q, want 1:\n%s", got, "working", texts[1])
	}
}
