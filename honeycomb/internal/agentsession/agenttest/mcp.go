package agenttest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// mcpServer is one stdio MCP server as session/new and session/load carry it.
// The agent takes nothing else: a field that is missing, or one too many, fails
// the conversation the way a strict agent fails it.
type mcpServer struct {
	Name    string    `json:"name"`
	Command string    `json:"command"`
	Args    *[]string `json:"args"`
	Env     *[]struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"env"`
}

// mcpServers reads the servers of a conversation.
func mcpServers(params json.RawMessage) ([]mcpServer, error) {
	var p struct {
		Servers json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(p.Servers, []byte("[")) {
		return nil, errors.New("mcpServers is not an array")
	}
	var servers []mcpServer
	decoder := json.NewDecoder(bytes.NewReader(p.Servers))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&servers); err != nil {
		return nil, fmt.Errorf("mcpServers: %w", err)
	}
	for _, server := range servers {
		if server.Name == "" || server.Command == "" || server.Args == nil || server.Env == nil {
			return nil, errors.New("mcpServers: a stdio server needs a name, a command, args and env")
		}
	}
	return servers, nil
}

// mcpClient is a running MCP server with the agent at its other end.
type mcpClient struct {
	in      io.WriteCloser
	answers chan mcpAnswer
	nextID  int
}

type mcpAnswer struct {
	ID     json.Number     `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// errGivenUp is returned for a call the agent stopped waiting for.
var errGivenUp = errors.New("the call was given up")

// startMCP starts a server and shakes hands with it.
func startMCP(server mcpServer) (*mcpClient, error) {
	cmd := exec.Command(server.Command, *server.Args...)
	cmd.Env = os.Environ()
	for _, variable := range *server.Env {
		cmd.Env = append(cmd.Env, variable.Name+"="+variable.Value)
	}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &mcpClient{in: in, answers: make(chan mcpAnswer, 16)}
	go func() {
		defer close(c.answers)
		lines := bufio.NewScanner(out)
		lines.Buffer(nil, 16<<20)
		for lines.Scan() {
			var answer mcpAnswer
			if json.Unmarshal(lines.Bytes(), &answer) != nil {
				// The stream of a server holds nothing but messages.
				answer.Error = &struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				}{Message: "not a message: " + lines.Text()}
			}
			c.answers <- answer
		}
		_ = cmd.Wait()
	}()
	if _, err := c.call("initialize", map[string]any{
		"protocolVersion": "2025-11-25", "capabilities": map[string]any{},
		"clientInfo": map[string]string{"name": "test-agent", "version": "1"},
	}, nil); err != nil {
		return nil, err
	}
	return c, c.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
}

func (c *mcpClient) send(message any) error {
	raw, err := json.Marshal(message)
	if err != nil {
		return err
	}
	_, err = c.in.Write(append(raw, '\n'))
	return err
}

// call asks the server and waits for the answer, or until cancel closes.
func (c *mcpClient) call(method string, params any, cancel <-chan struct{}) (json.RawMessage, error) {
	c.nextID++
	id := c.nextID
	if err := c.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	for {
		select {
		case answer, ok := <-c.answers:
			switch {
			case !ok:
				return nil, errors.New("the server went away")
			case answer.ID == "" && answer.Error != nil:
				return nil, errors.New(answer.Error.Message)
			case answer.ID.String() != fmt.Sprint(id):
				continue
			case answer.Error != nil:
				return nil, fmt.Errorf("error %d: %s", answer.Error.Code, answer.Error.Message)
			}
			return answer.Result, nil
		case <-cancel:
			_ = c.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": id}})
			return nil, errGivenUp
		}
	}
}

// useMCP carries out an mcp line of a prompt and returns what to say about it.
func (a *agent) useMCP(session, rest string, cancel <-chan struct{}) (string, error) {
	verb, rest, _ := strings.Cut(rest, " ")
	a.mu.Lock()
	servers := a.mcp[session]
	running := a.mcpRunning[session]
	a.mu.Unlock()
	if verb == "servers" {
		names := make([]string, 0, len(servers))
		for _, server := range servers {
			names = append(names, server.Name)
		}
		return "servers: " + strings.Join(names, ", "), nil
	}
	if len(servers) == 0 {
		return "there is no server", nil
	}
	if verb == "save" {
		raw, err := json.Marshal(servers[0])
		if err != nil {
			return "", err
		}
		return "saved", os.WriteFile(rest, raw, 0o600)
	}
	if running == nil {
		started, err := startMCP(servers[0])
		if err != nil {
			return "", err
		}
		running = started
		a.mu.Lock()
		a.mcpRunning[session] = running
		a.mu.Unlock()
	}
	if verb == "tools" {
		raw, err := running.call("tools/list", map[string]any{}, cancel)
		if err != nil {
			return "", err
		}
		var list struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return "", err
		}
		names := make([]string, 0, len(list.Tools))
		for _, tool := range list.Tools {
			names = append(names, tool.Name)
		}
		return "tools: " + strings.Join(names, ", "), nil
	}
	tool, arguments, _ := strings.Cut(rest, " ")
	raw, err := running.call("tools/call", map[string]any{"name": tool, "arguments": json.RawMessage(arguments)}, cancel)
	if err != nil {
		return "", err
	}
	var result struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || len(result.Content) != 1 {
		return "", fmt.Errorf("the result of %s is not one text: %s", tool, raw)
	}
	if result.IsError {
		return "refused: " + result.Content[0].Text, nil
	}
	return result.Content[0].Text, nil
}
