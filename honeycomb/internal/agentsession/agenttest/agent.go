// Package agenttest is a coding agent for tests: a process that speaks the
// Agent Client Protocol on stdio and does exactly what the prompt says. A test
// binary runs itself as the agent, so the whole path from the daemon to a real
// child process is exercised without any installed agent or model.
package agenttest

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Environment variables of the agent process.
const (
	envAgent = "HONEYCOMB_TEST_AGENT"
	envLog   = "HONEYCOMB_TEST_AGENT_LOG"
	// EnvSignedOut makes the agent refuse conversations until its user signs in.
	EnvSignedOut = "HONEYCOMB_TEST_AGENT_SIGNED_OUT"
	// EnvSilent makes the agent start and never say a word.
	EnvSilent = "HONEYCOMB_TEST_AGENT_SILENT"
	// EnvNoImages makes the agent declare in its handshake that it takes no
	// images in a prompt.
	EnvNoImages = "HONEYCOMB_TEST_AGENT_NO_IMAGES"
)

// Deleted stands in the log for the prompt when a conversation is deleted.
const Deleted = "(deleted)"

// ReplayedText is what the agent replays when a conversation is resumed.
const ReplayedText = "replayed history"

// RunIfAgent turns the process into the agent when it was started as one.
// TestMain calls it first.
func RunIfAgent() {
	if os.Getenv(envAgent) == "" {
		return
	}
	(&agent{
		out: json.NewEncoder(os.Stdout), answers: map[string]chan json.RawMessage{},
		mcp: map[string][]mcpServer{}, mcpRunning: map[string]*mcpClient{},
	}).serve(os.Stdin)
	os.Exit(0)
}

// Capabilities describes the test binary as an agent. Every prompt it gets is
// appended to log. The variables reach the process through its environment, so
// the caller sets them with Env.
func Capabilities(id string) (acp.ProviderCapabilities, error) {
	self, err := os.Executable()
	if err != nil {
		return acp.ProviderCapabilities{}, err
	}
	return acp.ProviderCapabilities{
		ID: id, DisplayName: "Test Agent", Command: self, SupportsSessionLoad: true, SupportsDynamicMCP: true,
		StreamingEventMap: map[string]protocol.AgentStreamEventKind{
			"agent_message_chunk": protocol.StreamEventText,
			"tool_call":           protocol.StreamEventToolCall,
			"tool_call_update":    protocol.StreamEventToolResult,
		},
	}, nil
}

// Env returns the variables that turn a child of this process into the agent.
func Env(log string) map[string]string { return map[string]string{envAgent: "1", envLog: log} }

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   any             `json:"error,omitempty"`
}

type agent struct {
	mu       sync.Mutex
	out      *json.Encoder
	cwd      string
	cancel   chan struct{}
	asked    int
	answers  map[string]chan json.RawMessage
	sessions int
	model    string
	effort   string
	// mcp holds the MCP servers of each conversation, and mcpRunning the first
	// of them once the conversation used it.
	mcp        map[string][]mcpServer
	mcpRunning map[string]*mcpClient
	// failure is what the next prompt answers with instead of a result.
	failure *promptFailure
}

// promptFailure is a JSON-RPC error a prompt answers with, the way a hosted
// agent reports a run that could not finish.
type promptFailure struct {
	code    int
	message string
	data    map[string]any
}

// options offers two models. Only the big one can think harder.
func (a *agent) options() []map[string]any {
	choice := func(value, name string) map[string]string { return map[string]string{"value": value, "name": name} }
	out := []map[string]any{{
		"id": "model", "name": "Model", "category": "model", "type": "select", "currentValue": a.model,
		"options": []map[string]any{
			{"group": "all", "name": "All", "options": []map[string]string{choice("small", "Small"), choice("big", "Big")}},
		},
	}}
	if a.model == "big" {
		out = append(out, map[string]any{
			"id": "effort", "name": "Effort", "category": "thought_level", "type": "select", "currentValue": a.effort,
			"options": []map[string]string{choice("low", "Low"), choice("high", "High")},
		})
	}
	return out
}

func (a *agent) send(m message) {
	m.JSONRPC = "2.0"
	a.mu.Lock()
	defer a.mu.Unlock()
	_ = a.out.Encode(m)
}

func (a *agent) reply(id json.RawMessage, result any) { a.send(message{ID: id, Result: result}) }

func (a *agent) fail(id json.RawMessage, text string) {
	a.send(message{ID: id, Error: map[string]any{"code": -32000, "message": text}})
}

func (a *agent) update(session string, update map[string]any) {
	raw, _ := json.Marshal(map[string]any{"sessionId": session, "update": update})
	a.send(message{Method: "session/update", Params: raw})
}

func (a *agent) say(session, text string) {
	a.update(session, map[string]any{
		"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": text},
	})
}

func (a *agent) serve(in io.Reader) {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(nil, 16<<20)
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
			Params json.RawMessage `json:"params"`
		}
		var p struct {
			Cwd       string  `json:"cwd"`
			ConfigID  string  `json:"configId"`
			Value     string  `json:"value"`
			SessionID string  `json:"sessionId"`
			Prompt    []block `json:"prompt"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil || len(request.Params) > 0 && json.Unmarshal(request.Params, &p) != nil {
			continue
		}
		switch request.Method {
		case "":
			a.mu.Lock()
			waiting := a.answers[strings.Trim(string(request.ID), `"`)]
			a.mu.Unlock()
			if waiting != nil {
				waiting <- request.Result
			}
		case "initialize":
			if os.Getenv(EnvSilent) != "" {
				continue
			}
			a.reply(request.ID, map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{
				"loadSession": true, "sessionCapabilities": map[string]any{"delete": map[string]any{}},
				"promptCapabilities": map[string]any{"image": os.Getenv(EnvNoImages) == ""},
			}})
		case "session/delete":
			record(p.SessionID, Deleted)
			a.reply(request.ID, map[string]any{})
		case "session/new":
			if os.Getenv(EnvSignedOut) != "" {
				a.fail(request.ID, "Authentication required")
				continue
			}
			servers, err := mcpServers(request.Params)
			if err != nil {
				a.fail(request.ID, err.Error())
				continue
			}
			a.cwd = p.Cwd
			a.sessions++
			a.model, a.effort = "small", "low"
			id := fmt.Sprintf("conversation-%d-%d", os.Getpid(), a.sessions)
			a.serveMCP(id, servers)
			a.reply(request.ID, map[string]any{"sessionId": id, "configOptions": a.options()})
		case "session/set_config_option":
			switch p.ConfigID {
			case "model":
				a.model = p.Value
			case "effort":
				a.effort = p.Value
			}
			a.reply(request.ID, map[string]any{"configOptions": a.options()})
		case "session/load":
			if strings.HasPrefix(p.SessionID, "lost") {
				a.fail(request.ID, "no such conversation")
				continue
			}
			servers, err := mcpServers(request.Params)
			if err != nil {
				a.fail(request.ID, err.Error())
				continue
			}
			a.serveMCP(p.SessionID, servers)
			a.cwd = p.Cwd
			a.say(p.SessionID, ReplayedText)
			a.model, a.effort = "small", "low"
			a.reply(request.ID, map[string]any{"configOptions": a.options()})
		case "session/cancel":
			a.mu.Lock()
			if a.cancel != nil {
				close(a.cancel)
				a.cancel = nil
			}
			a.mu.Unlock()
		case "session/prompt":
			cancel := make(chan struct{})
			a.mu.Lock()
			a.cancel = cancel
			a.mu.Unlock()
			go func() {
				reason := a.act(p.SessionID, promptText(p.Prompt), promptImages(p.Prompt), cancel)
				a.mu.Lock()
				a.cancel = nil
				failure := a.failure
				a.failure = nil
				a.mu.Unlock()
				if failure != nil {
					a.send(message{ID: request.ID, Error: map[string]any{
						"code": failure.code, "message": failure.message, "data": failure.data,
					}})
					return
				}
				a.reply(request.ID, map[string]any{"stopReason": reason})
			}()
		default:
			if len(request.ID) > 0 {
				a.fail(request.ID, "unknown method "+request.Method)
			}
		}
	}
}

// serveMCP keeps the MCP servers of a conversation until a prompt uses them.
func (a *agent) serveMCP(session string, servers []mcpServer) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.mcp[session] = servers
}

// spell says a value a few letters at a time, the way a model does.
func (a *agent) spell(session, value string) {
	text := "it is " + value + ", all of it"
	for ; len(text) > 3; text = text[3:] {
		a.say(session, text[:3])
	}
	a.say(session, text)
}

// record appends one line to the log.
func record(session, prompt string) {
	path := os.Getenv(envLog)
	if path == "" {
		return
	}
	if file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		_, _ = fmt.Fprintf(file, "%d %s %q\n", os.Getpid(), session, prompt)
		_ = file.Close()
	}
}

// block is one block of the prompt the agent was sent.
type block struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	MIMEType string `json:"mimeType"`
	Data     string `json:"data"`
}

// promptText joins the text blocks of a prompt. A prompt of images alone has
// no text at all.
func promptText(prompt []block) string {
	parts := make([]string, 0, len(prompt))
	for _, b := range prompt {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// promptImages decodes the images of a prompt, so a test can see what really
// arrived.
func promptImages(prompt []block) []image {
	images := make([]image, 0, len(prompt))
	for _, b := range prompt {
		if b.Type != "image" {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(b.Data)
		if err != nil {
			images = append(images, image{MIMEType: b.MIMEType, Bytes: -1})
			continue
		}
		images = append(images, image{MIMEType: b.MIMEType, Bytes: len(raw), Content: raw})
	}
	return images
}

// image is one image of a prompt as the agent received it.
type image struct {
	MIMEType string
	Bytes    int
	Content  []byte
}

// imageReport says what images came with the prompt, by type and size. The
// content of an image never lands in the transcript of a test.
func imageReport(images []image) string {
	if len(images) == 0 {
		return "no images"
	}
	parts := make([]string, 0, len(images))
	for _, received := range images {
		parts = append(parts, fmt.Sprintf("%s %d bytes", received.MIMEType, received.Bytes))
	}
	return strings.Join(parts, ", ")
}

// act carries out the last line of the prompt:
//
//	say TEXT          write a reply
//	echo              write the whole prompt back
//	model             say which model and effort answer
//	env NAME          say the value of an environment variable
//	spell NAME        say the value of a variable, a few letters at a time
//	trail NAME LINE   say the first letters of a variable and carry out LINE
//	still             wait to be stopped without a word
//	ignore            wait forever without a word and ignore being stopped
//	write FILE TEXT   write a file of the copy, with a tool call around it
//	remove FILE       delete a file of the copy
//	ask               ask for permission and say what the answer was
//	ask about TEXT    the same, with the text as the question
//	ask strict        the same, but give the turn up when the answer is no
//	quit              give the turn up right away
//	hang              stream a word and wait to be stopped
//	late              stream a word, and finish normally when it is stopped
//	deaf              wait forever and ignore being stopped
//	crash             write to stderr and die
//	quiet             finish without a word
//	image             say which images came with the prompt
//	mcp servers       name the MCP servers of the conversation
//	mcp tools         start the first of them and name its tools
//	mcp call TOOL JSON     call a tool of it and say what it answers
//	mcp spell         say the variables of the first of them, in pieces
//	mcp save FILE     write down how the first of them is started
//	refuse REASON MESSAGE  fail the prompt as a run that could not finish
func (a *agent) act(session, prompt string, images []image, cancel <-chan struct{}) string {
	record(session, prompt)
	if strings.TrimSpace(prompt) == "" && len(images) > 0 {
		// A prompt of images alone says nothing else: report what arrived.
		a.say(session, imageReport(images))
		return "end_turn"
	}
	lines := strings.Split(strings.TrimSpace(prompt), "\n")
	verb, rest, _ := strings.Cut(lines[len(lines)-1], " ")
	switch verb {
	case "say":
		for _, word := range strings.SplitAfter(rest, " ") {
			a.say(session, word)
		}
	case "image":
		a.say(session, imageReport(images))
	case "echo":
		a.say(session, prompt)
	case "refuse":
		reason, message, _ := strings.Cut(rest, " ")
		a.mu.Lock()
		a.failure = &promptFailure{
			code:    -32011,
			message: message,
			data:    map[string]any{"reason": reason, "runId": "run-test"},
		}
		a.mu.Unlock()
		return "cancelled"
	case "model":
		a.say(session, a.model+" "+a.effort)
	case "env":
		a.say(session, rest+"="+os.Getenv(rest))
	case "trail":
		name, line, _ := strings.Cut(rest, " ")
		a.say(session, "so far "+os.Getenv(name)[:7])
		return a.act(session, line, nil, cancel)
	case "still":
		<-cancel
		return "cancelled"
	case "ignore":
		select {}
	case "spell":
		a.spell(session, os.Getenv(rest))
	case "write", "remove":
		name, content, _ := strings.Cut(rest, " ")
		a.say(session, "Editing "+name+".")
		a.update(session, map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call-1", "title": verb + " " + name, "kind": "edit", "status": "pending",
			"rawInput": map[string]string{"path": name},
		})
		path := filepath.Join(a.cwd, filepath.FromSlash(name))
		var err error
		if verb == "write" {
			if err = os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
				err = os.WriteFile(path, []byte(content+"\n"), 0o644)
			}
		} else {
			err = os.Remove(path)
		}
		status := "completed"
		if err != nil {
			status = "failed"
		}
		a.update(session, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call-1", "status": status})
		a.say(session, "Done.")
	case "ask":
		question := "Run a command"
		if about, ok := strings.CutPrefix(rest, "about "); ok {
			question = about
		}
		a.mu.Lock()
		a.asked++
		id := fmt.Sprintf("ask-%d", a.asked)
		answer := make(chan json.RawMessage, 1)
		a.answers[id] = answer
		a.mu.Unlock()
		params, _ := json.Marshal(map[string]any{
			"sessionId": session,
			"toolCall": map[string]any{
				"toolCallId": "call-ask", "title": question, "kind": "execute", "rawInput": map[string]string{"command": "make deploy"},
			},
			"options": []map[string]string{
				{"optionId": "once", "name": "Allow once", "kind": "allow_once"},
				{"optionId": "never", "name": "Reject", "kind": "reject_once"},
			},
		})
		a.send(message{ID: json.RawMessage(`"` + id + `"`), Method: "session/request_permission", Params: params})
		var result struct {
			Outcome struct {
				Outcome  string `json:"outcome"`
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		}
		_ = json.Unmarshal(<-answer, &result)
		if result.Outcome.Outcome == "cancelled" || rest == "strict" && result.Outcome.OptionID == "never" {
			return "cancelled"
		}
		a.say(session, "answer: "+result.Outcome.OptionID)
	case "mcp":
		if rest == "spell" {
			a.mu.Lock()
			servers := a.mcp[session]
			a.mu.Unlock()
			for _, variable := range *servers[0].Env {
				a.spell(session, variable.Value)
			}
			return "end_turn"
		}
		text, err := a.useMCP(session, rest, cancel)
		if errors.Is(err, errGivenUp) {
			return "cancelled"
		} else if err != nil {
			text = "failed: " + err.Error()
		}
		a.say(session, text)
	case "quit":
		return "cancelled"
	case "hang":
		a.say(session, "Thinking")
		<-cancel
		return "cancelled"
	case "late":
		a.say(session, "Almost")
		<-cancel
	case "deaf":
		a.say(session, "Not listening")
		select {}
	case "crash":
		_, _ = fmt.Fprintln(os.Stderr, "the model provider refused the key")
		os.Exit(3)
	case "leak":
		// A failure that quotes a variable of the process, the way an agent
		// quotes the path of the settings it can not read.
		_, _ = fmt.Fprintln(os.Stderr, "cannot read "+rest+": "+os.Getenv(rest))
		os.Exit(4)
	}
	return "end_turn"
}
