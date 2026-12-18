// Command mockplugin is a JSON-RPC 2.0 test double for the out-of-process
// plugin runtime. The host tests build it, copy it into a temporary plugin
// directory, and drive it through a behavior.json file next to the executable.
package main

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// behavior is the per-launch script the tests write next to the executable.
type behavior struct {
	// Mode selects the startup behavior: serve, crash-on-start, or crash-once.
	Mode string `json:"mode"`
	// CounterFile receives one line per launch so tests can count restarts.
	CounterFile string `json:"counterFile,omitempty"`
}

// envelope is one JSON-RPC 2.0 frame, mirroring the host framing.
type envelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// rpcError is a JSON-RPC 2.0 error object.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// commandParams matches the host command/invoke parameters.
type commandParams struct {
	Command string          `json:"command"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// entryParams matches the host event/handle and surface/render parameters.
type entryParams struct {
	Handler string          `json:"handler,omitempty"`
	Surface string          `json:"surface,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// stdioStream adapts the process standard streams into one duplex stream.
type stdioStream struct {
	io.Reader
	io.Writer
}

// Close is a no-op: the process exits when the host closes its pipes.
func (stdioStream) Close() error { return nil }

func main() {
	exe, err := os.Executable()
	if err != nil {
		fail("locating executable", err)
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "behavior.json"))
	if err != nil {
		fail("reading behavior.json", err)
	}
	var b behavior
	if err := json.Unmarshal(raw, &b); err != nil {
		fail("decoding behavior.json", err)
	}
	starts := recordStart(b.CounterFile)

	switch b.Mode {
	case "crash-on-start":
		os.Exit(11)
	case "crash-once":
		if starts == 1 {
			os.Exit(12)
		}
	}

	var stream io.ReadWriteCloser
	if socket := os.Getenv("HONEYCOMB_PLUGIN_RPC_SOCKET"); socket != "" {
		conn, err := net.Dial("unix", socket)
		if err != nil {
			fail("dialing the host socket", err)
		}
		stream = conn
	} else {
		stream = stdioStream{Reader: os.Stdin, Writer: os.Stdout}
	}
	defer func() { _ = stream.Close() }()

	serve(stream, starts)
	os.Exit(0)
}

// fail reports a startup problem on stderr so the host can show it.
func fail(action string, err error) {
	_, _ = os.Stderr.WriteString("mockplugin: " + action + ": " + err.Error() + "\n")
	os.Exit(2)
}

// recordStart appends one line to the counter file and returns how many lines
// the file now holds, which is the launch number.
func recordStart(path string) int {
	if strings.TrimSpace(path) == "" {
		return 1
	}
	handle, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return 1
	}
	_, _ = handle.WriteString(strconv.Itoa(os.Getpid()) + "\n")
	_ = handle.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		return 1
	}
	return len(strings.Split(strings.TrimSpace(string(data)), "\n"))
}

// serve answers host requests until the host closes the stream.
func serve(stream io.ReadWriteCloser, starts int) {
	reader := bufio.NewReaderSize(stream, 32<<10)
	decoder := json.NewDecoder(reader)
	writer := json.NewEncoder(stream)
	for {
		var frame envelope
		if err := decoder.Decode(&frame); err != nil {
			return
		}
		if frame.Method == "" {
			continue
		}
		handle(writer, frame, starts)
	}
}

// write encodes one frame, ignoring a closed stream.
func write(writer *json.Encoder, frame envelope) {
	frame.JSONRPC = "2.0"
	_ = writer.Encode(frame)
}

// handle answers one host request.
func handle(writer *json.Encoder, frame envelope, starts int) {
	switch frame.Method {
	case "handshake":
		write(writer, envelope{
			ID: frame.ID,
			Result: mustJSON(map[string]any{
				"name":         "Mock Process Plugin",
				"version":      "1.0.0",
				"capabilities": []string{"commands", "events", "surfaces"},
			}),
		})
		// A notification proves the host tolerates frames without an id.
		write(writer, envelope{Method: "plugin.log", Params: mustJSON(map[string]any{"message": "started"})})
	case "command/invoke":
		var params commandParams
		if err := json.Unmarshal(frame.Params, &params); err != nil {
			writeError(writer, frame, -32602, "invalid command params")
			return
		}
		switch params.Command {
		case "mock.crash":
			os.Exit(21)
		case "mock.hang":
			time.Sleep(time.Hour)
		case "mock.error":
			writeError(writer, frame, -32001, "mock command failed")
		default:
			write(writer, envelope{ID: frame.ID, Result: mustJSON(map[string]any{
				"command": params.Command,
				"payload": rawOrNull(params.Payload),
				"starts":  starts,
			})})
		}
	case "event/handle":
		var params entryParams
		if err := json.Unmarshal(frame.Params, &params); err != nil {
			writeError(writer, frame, -32602, "invalid event params")
			return
		}
		write(writer, envelope{ID: frame.ID, Result: mustJSON(map[string]any{
			"handled": params.Handler,
			"payload": rawOrNull(params.Payload),
			"starts":  starts,
		})})
	case "surface/render":
		var params entryParams
		if err := json.Unmarshal(frame.Params, &params); err != nil {
			writeError(writer, frame, -32602, "invalid surface params")
			return
		}
		write(writer, envelope{ID: frame.ID, Result: mustJSON(map[string]any{
			"id":   "root",
			"type": "stack",
			"children": []map[string]any{
				{"id": "title", "type": "badge", "text": "process " + params.Surface + " #" + strconv.Itoa(starts)},
			},
		})})
	default:
		writeError(writer, frame, -32601, "method not found")
	}
}

// writeError answers with a JSON-RPC error object.
func writeError(writer *json.Encoder, frame envelope, code int, message string) {
	write(writer, envelope{ID: frame.ID, Error: &rpcError{Code: code, Message: message}})
}

// mustJSON encodes a value or panics, which only happens for unsupported types
// the test double never builds.
func mustJSON(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		_, _ = os.Stderr.WriteString("mockplugin: encoding result: " + err.Error() + "\n")
		os.Exit(2)
	}
	return encoded
}

// rawOrNull turns an absent payload into a JSON null.
func rawOrNull(raw json.RawMessage) json.RawMessage {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return json.RawMessage("null")
	}
	return raw
}
