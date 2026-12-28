// Package mcpstdio serves a few tools over the stdio transport of the Model
// Context Protocol: one JSON-RPC message per line, and nothing else, on the two
// streams of the process.
//
// It speaks both eras of the protocol. A modern client says with every request
// which revision it follows; an earlier one opens with a handshake.
package mcpstdio

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
)

// Protocol revisions the server speaks. The first legacy one is offered to a
// client that asks for a revision the server does not know.
//
// 2025-03-26 is left out on purpose: it obliges a server to take batches, which
// the revisions around it do not have.
var (
	modernVersions = []string{"2026-07-28"}
	legacyVersions = []string{"2025-11-25", "2025-06-18", "2024-11-05"}
)

// Keys of the metadata a modern message carries.
const (
	metaVersion      = "io.modelcontextprotocol/protocolVersion"
	metaCapabilities = "io.modelcontextprotocol/clientCapabilities"
	metaServerInfo   = "io.modelcontextprotocol/serverInfo"
)

// JSON-RPC and MCP error codes.
const (
	codeParse              = -32700
	codeInvalidRequest     = -32600
	codeMethodNotFound     = -32601
	codeInvalidParams      = -32602
	codeInternalError      = -32603
	codeUnsupportedVersion = -32022
)

// toolsChangedMethod is the notification that tells a client its cached list of
// tools is out of date.
const toolsChangedMethod = "notifications/tools/list_changed"

const (
	// maxMessageBytes bounds one line of the client.
	maxMessageBytes = 4 << 20
	// maxCalls bounds the tool calls that run at the same time.
	maxCalls = 32
	// listTTL is how long, in milliseconds, a client may keep the tools and the
	// description of the server. They never change while the process runs.
	listTTL = 3_600_000
)

// Tool is one tool of a server.
type Tool struct {
	Name        string
	Description string
	// InputSchema is a JSON Schema object.
	InputSchema json.RawMessage
	// ReadOnly tells a client that the tool changes nothing.
	ReadOnly bool
	// Call runs the tool and returns the text the model reads. An error is shown
	// to the model as well, as the outcome of the call, so it can do better.
	Call func(ctx context.Context, arguments json.RawMessage) (string, error)
}

// Server is a set of tools with a name.
//
// A server whose tools never change fills in Tools and leaves ListTools unset.
// A server whose tools change while it runs fills in ListTools instead, either
// giving each tool it returns a Call or setting CallTool; it then announces the
// change with NotifyToolsChanged, and tells clients that it will by declaring
// capabilities.tools.listChanged.
type Server struct {
	Name         string
	Version      string
	Instructions string
	Tools        []Tool
	// ListTools supplies the tools when they are not fixed at construction. When
	// it is set it replaces Tools.
	ListTools func(ctx context.Context) ([]Tool, error)
	// CallTool runs a tool ListTools returned, in place of the Call of that tool.
	CallTool func(ctx context.Context, name string, arguments json.RawMessage) (string, error)

	mu sync.Mutex
	// conns are the clients being served, so a change to the tools reaches them.
	conns map[*connection]struct{}
}

// request is one message of the client. An absent id makes it a notification.
type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// notification is a message the server sends without being asked.
type notification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// connection is one client being served.
type connection struct {
	server *Server

	writeMu sync.Mutex
	out     io.Writer
	broken  error

	mu sync.Mutex
	// calls holds the running tool calls by the id of their request.
	calls   map[string]context.CancelFunc
	running sync.WaitGroup
}

// Serve answers the client on the two streams until it closes its end or ctx
// ends. Tool calls that still run then are cancelled and waited for.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	c := &connection{server: s, out: out, calls: map[string]context.CancelFunc{}}
	defer c.running.Wait()
	defer cancel()
	s.attach(c)
	defer s.detach(c)

	lines := bufio.NewReaderSize(in, 64<<10)
	for {
		line, tooLong, err := readLine(lines)
		if tooLong {
			c.fail(nil, codeInvalidRequest, fmt.Sprintf("a message may have at most %d bytes", maxMessageBytes), nil)
		} else if line = bytes.TrimSpace(line); len(line) > 0 {
			c.handle(ctx, line)
		}
		if broken := c.failure(); broken != nil {
			return broken
		}
		switch {
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return fmt.Errorf("read from the client: %w", err)
		}
	}
}

// attach registers a client so a change to the tool list reaches it.
func (s *Server) attach(c *connection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conns == nil {
		s.conns = make(map[*connection]struct{})
	}
	s.conns[c] = struct{}{}
}

func (s *Server) detach(c *connection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.conns, c)
}

// NotifyToolsChanged tells every connected client that the list of tools
// changed, so one that caches it asks again. Each notification is written under
// the write lock of its connection, so it never lands inside an answer. A server
// nobody is serving yet has nobody to tell.
func (s *Server) NotifyToolsChanged() {
	s.mu.Lock()
	conns := make([]*connection, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	for _, c := range conns {
		c.write(notification{JSONRPC: "2.0", Method: toolsChangedMethod})
	}
}

// dynamic reports whether the tools come from a provider that can change.
func (s *Server) dynamic() bool { return s.ListTools != nil }

// capabilities is what the server says it can do. A server whose tool list
// changes says so, so a client knows to listen for the notification.
func (s *Server) capabilities() map[string]any {
	tools := map[string]any{}
	if s.dynamic() {
		tools["listChanged"] = true
	}
	return map[string]any{"tools": tools}
}

// resolve returns the tools the server offers right now.
func (s *Server) resolve(ctx context.Context) ([]Tool, error) {
	if s.ListTools == nil {
		return s.Tools, nil
	}
	tools, err := s.ListTools(ctx)
	if err != nil {
		return nil, err
	}
	return tools, nil
}

// run invokes one tool the server listed. A server that dispatches itself
// through CallTool does so; otherwise the tool carries its own Call.
func (s *Server) run(ctx context.Context, tool Tool, name string, arguments json.RawMessage) (string, error) {
	if s.CallTool != nil {
		return s.CallTool(ctx, name, arguments)
	}
	if tool.Call != nil {
		return tool.Call(ctx, arguments)
	}
	return "", fmt.Errorf("the tool %s has no handler", name)
}

// readLine returns the next line. A line past the limit is read to its end and
// dropped, so the one after it is understood again.
func readLine(in *bufio.Reader) (line []byte, tooLong bool, err error) {
	for {
		part, err := in.ReadSlice('\n')
		if !tooLong {
			line = append(line, part...)
			if len(line) > maxMessageBytes {
				line, tooLong = nil, true
			}
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, tooLong, err
		}
	}
}

// validID reports an id JSON-RPC and MCP allow: a string or an integer.
func validID(id json.RawMessage) bool {
	var text string
	if json.Unmarshal(id, &text) == nil && id[0] == '"' {
		return true
	}
	var number int64
	return json.Unmarshal(id, &number) == nil && string(id) != "null"
}

// handle answers one message. Only tool calls run beside the reading: all else
// is answered on the spot.
func (c *connection) handle(ctx context.Context, line []byte) {
	if !json.Valid(line) {
		c.fail(nil, codeParse, "the message is not JSON", nil)
		return
	}
	var r request
	if err := json.Unmarshal(line, &r); err != nil || r.JSONRPC != "2.0" {
		c.fail(nil, codeInvalidRequest, "the message is not a JSON-RPC 2.0 request", nil)
		return
	}
	if len(r.ID) == 0 {
		if r.Method == "notifications/cancelled" {
			c.cancelled(r.Params)
		}
		return
	}
	switch {
	case !validID(r.ID):
		c.fail(nil, codeInvalidRequest, "the id of a request is a string or an integer", nil)
		return
	case r.Method == "":
		// An answer to a question this server never asks.
		return
	}
	var head struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	if len(r.Params) > 0 && json.Unmarshal(r.Params, &head) != nil {
		c.fail(r.ID, codeInvalidParams, "the params are not an object", nil)
		return
	}
	modern := false
	if raw, ok := head.Meta[metaVersion]; ok && r.Method != "initialize" {
		var version string
		if json.Unmarshal(raw, &version) != nil {
			c.fail(r.ID, codeInvalidParams, "the protocol version is not a string", nil)
			return
		}
		// An earlier revision has no such metadata, so naming one here is no
		// more valid than naming one that does not exist.
		if !slices.Contains(modernVersions, version) {
			c.fail(r.ID, codeUnsupportedVersion, "Unsupported protocol version", map[string]any{
				"supported": slices.Concat(modernVersions, legacyVersions), "requested": version,
			})
			return
		}
		// A request without a required field is malformed. The version comes
		// first, because what else is required depends on it.
		if !isObject(head.Meta[metaCapabilities]) {
			c.fail(r.ID, codeInvalidParams, "the request does not say what the client is capable of ("+metaCapabilities+")", nil)
			return
		}
		modern = true
	}

	switch r.Method {
	case "initialize":
		c.initialize(r)
	case "ping":
		c.answer(r.ID, map[string]any{}, modern)
	case "server/discover":
		if !modern {
			c.fail(r.ID, codeInvalidParams, "the request names no protocol version", nil)
			return
		}
		c.answer(r.ID, map[string]any{
			"supportedVersions": slices.Concat(modernVersions, legacyVersions),
			"capabilities":      c.server.capabilities(),
			"instructions":      c.server.Instructions, "ttlMs": listTTL, "cacheScope": "private",
		}, modern)
	case "tools/list":
		tools, err := c.server.resolve(ctx)
		if err != nil {
			c.fail(r.ID, codeInternalError, "the tools could not be listed: "+err.Error(), nil)
			return
		}
		result := map[string]any{"tools": describeTools(tools)}
		if modern {
			result["ttlMs"], result["cacheScope"] = listTTL, "private"
		}
		c.answer(r.ID, result, modern)
	case "tools/call":
		c.call(ctx, r, modern)
	default:
		c.fail(r.ID, codeMethodNotFound, "Method not found: "+r.Method, nil)
	}
}

func (c *connection) info() map[string]string {
	return map[string]string{"name": c.server.Name, "version": c.server.Version}
}

// initialize agrees on an earlier revision: the one the client names, or else
// the latest of those, which the client takes or leaves.
func (c *connection) initialize(r request) {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if json.Unmarshal(r.Params, &p) != nil || p.ProtocolVersion == "" {
		c.fail(r.ID, codeInvalidParams, "the request names no protocol version", nil)
		return
	}
	version := legacyVersions[0]
	if slices.Contains(legacyVersions, p.ProtocolVersion) {
		version = p.ProtocolVersion
	}
	c.answer(r.ID, map[string]any{
		"protocolVersion": version, "capabilities": c.server.capabilities(),
		"serverInfo": c.info(), "instructions": c.server.Instructions,
	}, false)
}

// describeTools describes the tools, in the order they were given.
func describeTools(tools []Tool) []map[string]any {
	list := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		list = append(list, map[string]any{
			"name": tool.Name, "description": tool.Description, "inputSchema": tool.InputSchema,
			"annotations": map[string]any{"readOnlyHint": tool.ReadOnly, "openWorldHint": false},
		})
	}
	return list
}

// call runs a tool and answers with what it says. A call the client cancelled is
// not answered at all.
func (c *connection) call(ctx context.Context, r request, modern bool) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(r.Params, &p) != nil {
		c.fail(r.ID, codeInvalidParams, "the params do not name a tool", nil)
		return
	}
	tools, err := c.server.resolve(ctx)
	if err != nil {
		c.fail(r.ID, codeInternalError, "the tools could not be listed: "+err.Error(), nil)
		return
	}
	at := slices.IndexFunc(tools, func(tool Tool) bool { return tool.Name == p.Name })
	if at < 0 {
		c.fail(r.ID, codeInvalidParams, "Unknown tool: "+p.Name, nil)
		return
	}
	// Arguments may be left out, but what is there has to be an object: that much
	// is the shape of the request. An object that does not fit the schema of the
	// tool is for the tool to refuse, in a result the model reads and learns from.
	switch {
	case len(p.Arguments) == 0:
		p.Arguments = json.RawMessage("{}")
	case !isObject(p.Arguments):
		c.fail(r.ID, codeInvalidParams, "the arguments of a tool are an object", nil)
		return
	}
	key := string(r.ID)
	callCtx, cancel := context.WithCancel(ctx)
	c.mu.Lock()
	_, taken := c.calls[key]
	full := len(c.calls) >= maxCalls
	if !taken && !full {
		c.calls[key] = cancel
	}
	c.mu.Unlock()
	if taken || full {
		cancel()
		message := "too many tool calls run already"
		if taken {
			message = "a request with this id runs already"
		}
		c.fail(r.ID, codeInvalidRequest, message, nil)
		return
	}
	c.running.Go(func() {
		defer cancel()
		text, err := c.server.run(callCtx, tools[at], p.Name, p.Arguments)
		c.mu.Lock()
		dropped := callCtx.Err() != nil
		delete(c.calls, key)
		c.mu.Unlock()
		if dropped {
			return
		}
		result := map[string]any{"isError": err != nil}
		if err != nil {
			text = err.Error()
		}
		result["content"] = []map[string]string{{"type": "text", "text": text}}
		c.answer(r.ID, result, modern)
	})
}

// cancelled stops the call the client no longer waits for. One that is over, or
// never was, is nothing to complain about.
func (c *connection) cancelled(params json.RawMessage) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if cancel, ok := c.calls[string(p.RequestID)]; ok {
		cancel()
	}
}

// isObject reports a JSON object. The text is valid JSON or empty.
func isObject(raw json.RawMessage) bool { return bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) }

// answer sends a result. A modern one says that it is whole and who sends it.
func (c *connection) answer(id json.RawMessage, result map[string]any, modern bool) {
	if modern {
		result["resultType"] = "complete"
		result["_meta"] = map[string]any{metaServerInfo: c.info()}
	}
	c.write(response{JSONRPC: "2.0", ID: id, Result: result})
}

func (c *connection) fail(id json.RawMessage, code int, message string, data any) {
	c.write(response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message, Data: data}})
}

// write sends one message as one line.
func (c *connection) write(message any) {
	var line bytes.Buffer
	encoder := json.NewEncoder(&line)
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(message)
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.broken != nil {
		return
	}
	if err == nil {
		_, err = c.out.Write(line.Bytes())
	}
	if err != nil {
		c.broken = fmt.Errorf("write to the client: %w", err)
	}
}

func (c *connection) failure() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.broken
}
