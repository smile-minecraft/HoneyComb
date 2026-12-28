package mcpstdio

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"sync"
	"testing"
	"time"
)

// dynamicPeer is a client at the other end of a server whose tools come from a
// provider, so the test can change them while the server runs.
type dynamicPeer struct {
	t     *testing.T
	in    *io.PipeWriter
	lines chan string
	done  chan error

	mu      sync.Mutex
	tools   []Tool
	listErr error
	calls   []string
}

func (p *dynamicPeer) setTools(tools []Tool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tools = tools
}

func (p *dynamicPeer) setListErr(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.listErr = err
}

func (p *dynamicPeer) list() ([]Tool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.listErr != nil {
		return nil, p.listErr
	}
	return append([]Tool(nil), p.tools...), nil
}

func (p *dynamicPeer) record(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, name)
}

func (p *dynamicPeer) called() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.calls...)
}

// startDynamicServer runs a server that takes its tools from a provider and
// dispatches every call through its own CallTool.
func startDynamicServer(t *testing.T) (*dynamicPeer, *Server) {
	t.Helper()
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	p := &dynamicPeer{t: t, in: inWrite, lines: make(chan string, 16), done: make(chan error, 1)}
	p.setTools([]Tool{{
		Name: "search", Description: "Search the web.",
		InputSchema: json.RawMessage(`{"type":"object"}`), ReadOnly: true,
	}})
	server := &Server{
		Name: "dynamic", Version: "0.1.0", Instructions: "Ask again.",
		ListTools: func(context.Context) ([]Tool, error) { return p.list() },
		CallTool: func(_ context.Context, name string, arguments json.RawMessage) (string, error) {
			p.record(name)
			return "ran " + name + " " + string(arguments), nil
		},
	}
	go func() {
		err := server.Serve(context.Background(), inRead, outWrite)
		_ = outWrite.Close()
		p.done <- err
	}()
	go func() {
		defer close(p.lines)
		scanner := bufio.NewScanner(outRead)
		scanner.Buffer(nil, 16<<20)
		for scanner.Scan() {
			p.lines <- scanner.Text()
		}
	}()
	t.Cleanup(func() { _ = inWrite.Close() })
	return p, server
}

func (p *dynamicPeer) send(line string) {
	p.t.Helper()
	if _, err := io.WriteString(p.in, line+"\n"); err != nil {
		p.t.Fatalf("send: %v", err)
	}
}

func (p *dynamicPeer) line() string {
	p.t.Helper()
	select {
	case line, ok := <-p.lines:
		if !ok {
			p.t.Fatal("the server closed its output")
		}
		return line
	case <-time.After(testTimeout):
		p.t.Fatal("the server never answered")
	}
	return ""
}

// expect sends a line and compares the answer as JSON.
func (p *dynamicPeer) expect(send, want string) {
	p.t.Helper()
	p.send(send)
	got := p.line()
	var gotValue, wantValue any
	if err := json.Unmarshal([]byte(got), &gotValue); err != nil {
		p.t.Fatalf("the answer to %s is not JSON: %q", send, got)
	}
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil {
		p.t.Fatal(err)
	}
	if !reflect.DeepEqual(gotValue, wantValue) {
		p.t.Errorf("answer to %s\n got %s\nwant %s", send, got, want)
	}
}

const dynamicInitialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`

// TestADynamicServerSaysItsToolsChange pins the capability a client reads to
// decide whether it should listen for notifications/tools/list_changed. A
// server with a fixed tool list keeps saying nothing, which the static tests
// above already cover.
func TestADynamicServerSaysItsToolsChange(t *testing.T) {
	p, _ := startDynamicServer(t)
	p.expect(dynamicInitialize,
		`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{"listChanged":true}},"serverInfo":{"name":"dynamic","version":"0.1.0"},"instructions":"Ask again."}}`)
}

// TestADynamicServerListsWhatItsProviderReturns pins that tools/list asks the
// provider every time instead of answering from a list frozen at construction.
func TestADynamicServerListsWhatItsProviderReturns(t *testing.T) {
	p, _ := startDynamicServer(t)
	p.expect(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"search","description":"Search the web.","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true,"openWorldHint":false}}]}}`)

	p.setTools([]Tool{
		{
			Name: "search", Description: "Search the web.",
			InputSchema: json.RawMessage(`{"type":"object"}`), ReadOnly: true,
		},
		{
			Name: "fetch", Description: "Fetch a page.",
			InputSchema: json.RawMessage(`{"type":"object"}`),
		},
	})
	p.expect(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"result":{"tools":[
			{"name":"search","description":"Search the web.","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true,"openWorldHint":false}},
			{"name":"fetch","description":"Fetch a page.","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":false,"openWorldHint":false}}]}}`)
}

// TestADynamicServerCallsThroughItsDispatcher pins that a tool the provider
// returned is run by the server's CallTool, and that a name the provider never
// offered is refused as an unknown tool.
func TestADynamicServerCallsThroughItsDispatcher(t *testing.T) {
	p, _ := startDynamicServer(t)
	p.expect(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"search","arguments":{"q":"honey"}}}`,
		`{"jsonrpc":"2.0","id":4,"result":{"isError":false,"content":[{"type":"text","text":"ran search {\"q\":\"honey\"}"}]}}`)
	if got := p.called(); len(got) != 1 || got[0] != "search" {
		t.Fatalf("calls = %v, want one call to search", got)
	}
	p.expect(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"nope","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":5,"error":{"code":-32602,"message":"Unknown tool: nope"}}`)
	if got := p.called(); len(got) != 1 {
		t.Fatalf("calls = %v, want the unknown tool not to be dispatched", got)
	}
}

// TestADynamicServerAnnouncesAChangeToList pins the notification a client waits
// for, and that it is written as its own line without being asked for.
func TestADynamicServerAnnouncesAChangeToList(t *testing.T) {
	p, server := startDynamicServer(t)
	p.expect(dynamicInitialize,
		`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{"listChanged":true}},"serverInfo":{"name":"dynamic","version":"0.1.0"},"instructions":"Ask again."}}`)

	p.setTools([]Tool{{
		Name: "fetch", Description: "Fetch a page.",
		InputSchema: json.RawMessage(`{"type":"object"}`), ReadOnly: true,
	}})
	server.NotifyToolsChanged()

	var got, want any
	line := p.line()
	if err := json.Unmarshal([]byte(line), &got); err != nil {
		t.Fatalf("the notification is not JSON: %q", line)
	}
	if err := json.Unmarshal([]byte(`{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("notification = %s, want %v", line, want)
	}

	// The server keeps answering afterwards, so the notification did not break
	// the stream.
	p.expect(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"fetch","description":"Fetch a page.","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true,"openWorldHint":false}}]}}`)
}

// TestNotifyingWithNobodyConnectedIsHarmless pins that a server nobody is
// serving yet has nobody to tell.
func TestNotifyingWithNobodyConnectedIsHarmless(t *testing.T) {
	server := &Server{Name: "lonely", Version: "0.1.0", Tools: []Tool{{Name: "echo"}}}
	server.NotifyToolsChanged()
	if server.dynamic() {
		t.Fatal("a server with a fixed tool list is not dynamic")
	}
	if got := server.capabilities(); !reflect.DeepEqual(got, map[string]any{"tools": map[string]any{}}) {
		t.Fatalf("capabilities = %v, want an empty tools object", got)
	}
}

// TestADynamicServerReportsAFailingProvider pins that a provider that cannot
// list its tools is reported as a server error rather than an empty list, so a
// client does not take a failure for an empty tool set.
func TestADynamicServerReportsAFailingProvider(t *testing.T) {
	p, _ := startDynamicServer(t)
	p.setListErr(errors.New("the catalog is down"))
	p.expect(`{"jsonrpc":"2.0","id":6,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":6,"error":{"code":-32603,"message":"the tools could not be listed: the catalog is down"}}`)
	p.expect(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"search","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":7,"error":{"code":-32603,"message":"the tools could not be listed: the catalog is down"}}`)
}
