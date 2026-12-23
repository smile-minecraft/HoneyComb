package acp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The MCP servers of session/new and session/load as the Agent Client Protocol
// writes them. protocol.MCPServerSpec is the shape of the configuration files of
// HoneyComb, which keeps variables and headers in maps and leaves out what is
// empty; the protocol wants arrays of name and value, and every field present.

// mcpNameValue is one environment variable or one HTTP header.
type mcpNameValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// mcpStdioServer is a server the agent starts itself. It carries no type: that
// is how the protocol tells it from the other transports.
type mcpStdioServer struct {
	Name    string         `json:"name"`
	Command string         `json:"command"`
	Args    []string       `json:"args"`
	Env     []mcpNameValue `json:"env"`
}

// mcpHTTPServer is a server the agent reaches over streamable HTTP.
type mcpHTTPServer struct {
	Type    string         `json:"type"`
	Name    string         `json:"name"`
	URL     string         `json:"url"`
	Headers []mcpNameValue `json:"headers"`
}

// mcpServersOnTheWire translates the servers of a profile. The answer is never
// nil, because the protocol requires the array itself too.
func mcpServersOnTheWire(specs []protocol.MCPServerSpec) []any {
	out := make([]any, 0, len(specs))
	for _, spec := range specs {
		if isHTTPServer(spec) {
			out = append(out, mcpHTTPServer{Type: "http", Name: spec.Name, URL: spec.URL, Headers: nameValues(spec.Headers)})
			continue
		}
		out = append(out, mcpStdioServer{
			Name: spec.Name, Command: spec.Command,
			Args: append([]string{}, spec.Args...), Env: nameValues(spec.Env),
		})
	}
	return out
}

// isHTTPServer reports a server without a command: it is reached by its URL.
func isHTTPServer(spec protocol.MCPServerSpec) bool { return strings.TrimSpace(spec.Command) == "" }

// nameValues lists a map in the order of its names, so one configuration is
// always sent the same way.
func nameValues(values map[string]string) []mcpNameValue {
	out := make([]mcpNameValue, 0, len(values))
	for _, name := range slices.Sorted(maps.Keys(values)) {
		out = append(out, mcpNameValue{Name: name, Value: values[name]})
	}
	return out
}

// checkMCPTransports refuses a server the agent can not reach. Every agent
// starts stdio servers; one that takes HTTP servers says so in its handshake.
func (c *Client) checkMCPTransports() error {
	handshake, _ := c.Handshake()
	if !c.caps.SupportsDynamicMCP || handshake.AgentCapabilities.MCPCapabilities.HTTP {
		return nil
	}
	for _, spec := range c.profile.MCPServers {
		if isHTTPServer(spec) {
			return fmt.Errorf("%w: provider %q does not take MCP servers over HTTP, which %q needs", ErrUnsupported, c.caps.ID, spec.Name)
		}
	}
	return nil
}

// removedSecret stands where an agent repeated a secret of its host.
const removedSecret = "[removed]"

// WithSecrets names values the agent is given and must never be heard repeating:
// they are taken out of everything it writes, its error output included, before
// a transcript, an event or a log can hold them.
func WithSecrets(values ...string) Option {
	return func(cfg *clientConfig) {
		for _, value := range values {
			if value != "" {
				cfg.secrets = append(cfg.secrets, value)
			}
		}
	}
}

// hideSecrets takes the secrets of the host out of one message of the agent.
func (c *Client) hideSecrets(message *rpcMessage) {
	for _, secret := range c.cfg.secrets {
		hide := func(raw json.RawMessage) json.RawMessage {
			if !bytes.Contains(raw, []byte(secret)) {
				return raw
			}
			return bytes.ReplaceAll(raw, []byte(secret), []byte(removedSecret))
		}
		message.Params, message.Result = hide(message.Params), hide(message.Result)
		if message.Error != nil {
			message.Error.Message = strings.ReplaceAll(message.Error.Message, secret, removedSecret)
			message.Error.Data = hide(message.Error.Data)
		}
	}
}

// withoutSecrets takes the secrets of the host out of a text of the agent.
func (c *Client) withoutSecrets(text string) string {
	for _, secret := range c.cfg.secrets {
		text = strings.ReplaceAll(text, secret, removedSecret)
	}
	return text
}
