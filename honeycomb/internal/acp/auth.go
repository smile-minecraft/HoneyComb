package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// protocolCandidates lists the host versions the provider accepts, preview
// first, so v2 falls back to v1 when the agent does not take v2.
func (c *Client) protocolCandidates() []int {
	version, ok := protocol.NegotiateACPProtocol(HostACPProtocols, c.cfg.protocolSpec)
	if !ok {
		return append([]int(nil), HostACPProtocols...)
	}
	out := []int{version}
	for _, candidate := range HostACPProtocols {
		if candidate != version {
			out = append(out, candidate)
		}
	}
	return out
}

func hostSpeaksProtocol(version int) bool {
	for _, candidate := range HostACPProtocols {
		if candidate == version {
			return true
		}
	}
	return false
}

// NegotiatedProtocolVersion returns the ACP protocol version agreed in
// initialize, or zero before initialize.
func (c *Client) NegotiatedProtocolVersion() int {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.negotiatedProtocol
}

// applyHandshakeCapabilities overrides the declared capability flags with what
// the agent reported in initialize. Manual overrides stay on top when a caller
// applies them to the reported capability set.
func (c *Client) applyHandshakeCapabilities(result InitializeResult) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if result.AgentCapabilities.LoadSessionReported {
		c.caps.SupportsSessionLoad = result.AgentCapabilities.LoadSession
	}
	c.caps.SupportsDynamicMCP = result.AgentCapabilities.MCPCapabilities.HTTP || result.AgentCapabilities.MCPCapabilities.SSE || c.caps.SupportsDynamicMCP
}

// NegotiatedCapabilities returns the capability set after the initialize
// handshake overrode the declaration.
func (c *Client) NegotiatedCapabilities() ProviderCapabilities {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.caps.clone()
}

// AuthMethods returns the sign-in methods the agent announced in initialize.
func (c *Client) AuthMethods() []AuthMethod {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	out := make([]AuthMethod, 0, len(c.handshake.AuthMethods))
	for _, raw := range c.handshake.AuthMethods {
		var method AuthMethod
		if err := json.Unmarshal(raw, &method); err == nil && method.ID != "" {
			out = append(out, method)
		}
	}
	return out
}

// AuthMethod returns the named sign-in method of the agent.
func (c *Client) AuthMethod(id string) (AuthMethod, bool) {
	for _, method := range c.AuthMethods() {
		if method.ID == id {
			return method, true
		}
	}
	return AuthMethod{}, false
}

// Authenticate signs the agent in with the named method.
func (c *Client) Authenticate(ctx context.Context, methodID string) error {
	if strings.TrimSpace(methodID) == "" {
		return fmt.Errorf("%w: auth method id is required", ErrProtocol)
	}
	return c.call(ctx, "authenticate", map[string]any{"methodId": methodID}, nil)
}

// AuthenticateTerminal follows the ACP terminal auth specification: the method
// carries _meta.terminal-auth naming a command, the host runs it in a terminal
// process and, after a clean exit, confirms the method with authenticate.
func (c *Client) AuthenticateTerminal(ctx context.Context, methodID string) error {
	method, ok := c.AuthMethod(methodID)
	if !ok {
		return fmt.Errorf("%w: unknown auth method %q", ErrProtocol, methodID)
	}
	spec := method.TerminalAuth()
	if spec == nil {
		return c.Authenticate(ctx, methodID)
	}
	cmd := exec.Command(spec.Command, spec.Args...)
	cmd.Dir = spec.Cwd
	env := os.Environ()
	for name, value := range spec.Env {
		env = append(env, name+"="+value)
	}
	cmd.Env = env
	ownGroup(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%w: starting terminal auth: %v", ErrTransport, err)
	}
	if _, err := waitForTerminalExit(ctx, cmd, &out); err != nil {
		return err
	}
	return c.Authenticate(ctx, methodID)
}

// handleTerminalRequest answers the terminal/* requests an agent makes when it
// runs a terminal auth flow or a tool that needs a terminal.
func (c *Client) handleTerminalRequest(message *rpcMessage) {
	run := func() {
		var result any
		var err error
		switch message.Method {
		case "terminal/create":
			result, err = c.terminals.create(message.Params)
		case "terminal/output":
			result, err = c.terminals.output(message.Params)
		case "terminal/wait_for_exit":
			result, err = c.terminals.waitForExit(context.Background(), message.Params)
		case "terminal/kill":
			result, err = c.terminals.kill(message.Params)
		case "terminal/release":
			result, err = c.terminals.release(message.Params)
		}
		if err != nil {
			c.respondError(message.ID, &RPCError{Code: rpcCodeInternalError, Message: err.Error()})
			return
		}
		c.respondResult(message.ID, result)
	}
	if message.Method == "terminal/wait_for_exit" {
		go run()
		return
	}
	run()
}
