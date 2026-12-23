package mcpstdio

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

const testTimeout = 10 * time.Second

// peer is a client at the other end of a running server.
type peer struct {
	t     *testing.T
	in    *io.PipeWriter
	lines chan string
	done  chan error
	// began and ended report what the tool "hang" went through.
	began, ended chan struct{}
}

func startServer(t *testing.T) *peer {
	t.Helper()
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	p := &peer{t: t, in: inWrite, lines: make(chan string, 16), done: make(chan error, 1), began: make(chan struct{}, 1), ended: make(chan struct{}, 1)}
	server := &Server{
		Name: "tools", Version: "1.2.3", Instructions: "Use them.",
		Tools: []Tool{
			{
				Name: "echo", Description: "Say it back.", InputSchema: json.RawMessage(`{"type":"object"}`), ReadOnly: true,
				Call: func(_ context.Context, arguments json.RawMessage) (string, error) { return string(arguments), nil },
			},
			{
				Name: "fail", InputSchema: json.RawMessage(`{"type":"object"}`),
				Call: func(context.Context, json.RawMessage) (string, error) { return "", errors.New("no <such> thing") },
			},
			{
				Name: "hang", InputSchema: json.RawMessage(`{"type":"object"}`),
				Call: func(ctx context.Context, _ json.RawMessage) (string, error) {
					p.began <- struct{}{}
					<-ctx.Done()
					p.ended <- struct{}{}
					return "", ctx.Err()
				},
			},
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
	return p
}

func (p *peer) send(line string) {
	p.t.Helper()
	if _, err := io.WriteString(p.in, line+"\n"); err != nil {
		p.t.Fatalf("send: %v", err)
	}
}

func (p *peer) line() string {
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

func (p *peer) wait(what string, signal <-chan struct{}) {
	p.t.Helper()
	select {
	case <-signal:
	case <-time.After(testTimeout):
		p.t.Fatalf("the call never %s", what)
	}
}

// expect sends a line and compares the answer as JSON.
func (p *peer) expect(send, want string) {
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

const listedTools = `[
	{"name":"echo","description":"Say it back.","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true,"openWorldHint":false}},
	{"name":"fail","description":"","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":false,"openWorldHint":false}},
	{"name":"hang","description":"","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":false,"openWorldHint":false}}]`

// TestAnEarlierClientShakesHands walks through a session of a client that opens
// with initialize, and what it is told when it asks for another revision.
func TestAnEarlierClientShakesHands(t *testing.T) {
	p := startServer(t)
	for asked, agreed := range map[string]string{
		"2024-11-05": "2024-11-05", "2025-06-18": "2025-06-18", "2025-11-25": "2025-11-25",
		"2025-03-26": "2025-11-25", "1999-01-01": "2025-11-25",
	} {
		p.expect(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"`+asked+`","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`,
			`{"jsonrpc":"2.0","id":0,"result":{"protocolVersion":"`+agreed+`","capabilities":{"tools":{}},"serverInfo":{"name":"tools","version":"1.2.3"},"instructions":"Use them."}}`)
	}
	p.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	p.expect(`{"jsonrpc":"2.0","id":"p","method":"ping"}`, `{"jsonrpc":"2.0","id":"p","result":{}}`)
	p.expect(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, `{"jsonrpc":"2.0","id":1,"result":{"tools":`+listedTools+`}}`)
	p.expect(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{"a":1}}}`,
		`{"jsonrpc":"2.0","id":2,"result":{"isError":false,"content":[{"type":"text","text":"{\"a\":1}"}]}}`)
	p.expect(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo"}}`,
		`{"jsonrpc":"2.0","id":3,"result":{"isError":false,"content":[{"type":"text","text":"{}"}]}}`)
	p.expect(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"fail","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"result":{"isError":true,"content":[{"type":"text","text":"no <such> thing"}]}}`)
}

// TestAModernClientNamesItsVersionEveryTime covers the revision without a
// handshake.
func TestAModernClientNamesItsVersionEveryTime(t *testing.T) {
	p := startServer(t)
	const meta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`
	const from = `"_meta":{"io.modelcontextprotocol/serverInfo":{"name":"tools","version":"1.2.3"}}`
	p.expect(`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{`+meta+`}}`,
		`{"jsonrpc":"2.0","id":1,"result":{"resultType":"complete","supportedVersions":["2026-07-28","2025-11-25","2025-06-18","2024-11-05"],
			"capabilities":{"tools":{}},"instructions":"Use them.","ttlMs":3600000,"cacheScope":"private",
			"_meta":{"io.modelcontextprotocol/serverInfo":{"name":"tools","version":"1.2.3"}}}}`)
	p.expect(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{`+meta+`}}`,
		`{"jsonrpc":"2.0","id":2,"result":{"resultType":"complete",`+from+`,"ttlMs":3600000,"cacheScope":"private","tools":`+listedTools+`}}`)
	p.expect(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{},`+meta+`}}`,
		`{"jsonrpc":"2.0","id":3,"result":{"resultType":"complete",`+from+`,"isError":false,"content":[{"type":"text","text":"{}"}]}}`)
	p.expect(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"fail","arguments":{"unfit":1},`+meta+`}}`,
		`{"jsonrpc":"2.0","id":5,"result":{"resultType":"complete",`+from+`,"isError":true,"content":[{"type":"text","text":"no <such> thing"}]}}`)
	for _, arguments := range []string{`[]`, `"text"`, `7`, `null`} {
		p.expect(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"echo","arguments":`+arguments+`,`+meta+`}}`,
			`{"jsonrpc":"2.0","id":6,"error":{"code":-32602,"message":"the arguments of a tool are an object"}}`)
	}
	for _, method := range []string{"server/discover", "tools/list", "tools/call"} {
		for _, capabilities := range []string{``, `,"io.modelcontextprotocol/clientCapabilities":null`, `,"io.modelcontextprotocol/clientCapabilities":[]`} {
			p.expect(`{"jsonrpc":"2.0","id":7,"method":"`+method+`","params":{"name":"echo","_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"`+capabilities+`}}}`,
				`{"jsonrpc":"2.0","id":7,"error":{"code":-32602,"message":"the request does not say what the client is capable of (io.modelcontextprotocol/clientCapabilities)"}}`)
		}
	}
	p.expect(`{"jsonrpc":"2.0","id":4,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2099-01-01"}}}`,
		`{"jsonrpc":"2.0","id":4,"error":{"code":-32022,"message":"Unsupported protocol version",
			"data":{"supported":["2026-07-28","2025-11-25","2025-06-18","2024-11-05"],"requested":"2099-01-01"}}}`)
}

// TestWhatIsNoRequestIsRefused covers the messages a server has to turn down,
// and that it goes on after each of them.
func TestWhatIsNoRequestIsRefused(t *testing.T) {
	p := startServer(t)
	for line, want := range map[string]string{
		`{"jsonrpc":`: `{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"the message is not JSON"}}`,
		`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`:                                 `{"jsonrpc":"2.0","id":null,"error":{"code":-32600,"message":"the message is not a JSON-RPC 2.0 request"}}`,
		`{"id":1,"method":"ping"}`:                                                   `{"jsonrpc":"2.0","id":null,"error":{"code":-32600,"message":"the message is not a JSON-RPC 2.0 request"}}`,
		`{"jsonrpc":"2.0","id":null,"method":"ping"}`:                                `{"jsonrpc":"2.0","id":null,"error":{"code":-32600,"message":"the id of a request is a string or an integer"}}`,
		`{"jsonrpc":"2.0","id":{"a":1},"method":"ping"}`:                             `{"jsonrpc":"2.0","id":null,"error":{"code":-32600,"message":"the id of a request is a string or an integer"}}`,
		`{"jsonrpc":"2.0","id":1,"method":"resources/list"}`:                         `{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"Method not found: resources/list"}}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":[1]}`:                `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"the params are not an object"}}`,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`:                 `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"the request names no protocol version"}}`,
		`{"jsonrpc":"2.0","id":1,"method":"server/discover"}`:                        `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"the request names no protocol version"}}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"unheard"}}`: `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"Unknown tool: unheard"}}`,
	} {
		p.expect(line, want)
	}
	// Neither a notification nor an answer is answered: the next line out is
	// that of the ping.
	p.send(`{"jsonrpc":"2.0","method":"notifications/unheard"}`)
	p.send(`{"jsonrpc":"2.0","id":7,"result":{}}`)
	p.send("")
	p.expect(`{"jsonrpc":"2.0","id":8,"method":"ping"}`, `{"jsonrpc":"2.0","id":8,"result":{}}`)
}

// TestACancelledCallStopsAndStaysSilent also shows that a call that takes its
// time holds nothing else up.
func TestACancelledCallStopsAndStaysSilent(t *testing.T) {
	p := startServer(t)
	p.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"hang"}}`)
	p.wait("began", p.began)
	p.expect(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo"}}`,
		`{"jsonrpc":"2.0","id":1,"error":{"code":-32600,"message":"a request with this id runs already"}}`)
	p.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":99}}`)
	p.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1,"reason":"no longer needed"}}`)
	p.wait("ended", p.ended)
	p.expect(`{"jsonrpc":"2.0","id":2,"method":"ping"}`, `{"jsonrpc":"2.0","id":2,"result":{}}`)
}

// TestALineWithoutEndIsDropped keeps one oversized message from taking the ones
// after it along.
func TestALineWithoutEndIsDropped(t *testing.T) {
	p := startServer(t)
	p.expect(`{"jsonrpc":"2.0","id":1,"method":"`+strings.Repeat("x", maxMessageBytes)+`"}`,
		`{"jsonrpc":"2.0","id":null,"error":{"code":-32600,"message":"a message may have at most 4194304 bytes"}}`)
	p.expect(`{"jsonrpc":"2.0","id":2,"method":"ping"}`, `{"jsonrpc":"2.0","id":2,"result":{}}`)
}

// TestTheServerEndsWithItsClient covers the way a stdio server is shut down: its
// input closes, and it leaves with nothing running.
func TestTheServerEndsWithItsClient(t *testing.T) {
	p := startServer(t)
	p.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"hang"}}`)
	p.wait("began", p.began)
	_ = p.in.Close()
	select {
	case err := <-p.done:
		if err != nil {
			t.Errorf("Serve() = %v", err)
		}
	case <-time.After(testTimeout):
		t.Fatal("the server outlived its client")
	}
	p.wait("ended", p.ended)
	if line, open := <-p.lines; open {
		t.Errorf("the server still said %q", line)
	}
}
