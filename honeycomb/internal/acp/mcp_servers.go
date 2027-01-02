package acp

import (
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

// MCPDeliveryMode reports whether and how profile MCP servers were delivered to
// the agent.
type MCPDeliveryMode string

const (
	// MCPDeliveryNone reports that the profile declared no MCP servers.
	MCPDeliveryNone MCPDeliveryMode = "none"
	// MCPDeliveryPending reports that the profile declared MCP servers, no
	// isolated config was written, and no session has opened yet.
	MCPDeliveryPending MCPDeliveryMode = "pending"
	// MCPDeliveryDynamic reports that MCP servers were sent in session/new or
	// session/load over the ACP protocol.
	MCPDeliveryDynamic MCPDeliveryMode = "dynamic"
	// MCPDeliveryIsolatedConfig reports that MCP servers were written to a
	// temporary file for a provider that explicitly supports
	// HONEYCOMB_ACP_MCP_CONFIG.
	MCPDeliveryIsolatedConfig MCPDeliveryMode = "isolated_config"
	// MCPDeliveryUnsupported reports that the profile declared MCP servers,
	// but the provider neither supports dynamic MCP nor declared support for
	// an isolated MCP configuration file, so no MCP servers were mounted.
	MCPDeliveryUnsupported MCPDeliveryMode = "unsupported"
)

// MCPDeliveryStatus describes how profile MCP servers were mounted on a client.
type MCPDeliveryStatus struct {
	Mode    MCPDeliveryMode
	Mounted []string
}

// mcpServerNames returns the names of specs in order.
func mcpServerNames(specs []protocol.MCPServerSpec) []string {
	if len(specs) == 0 {
		return nil
	}
	names := make([]string, 0, len(specs))
	for _, spec := range specs {
		names = append(names, spec.Name)
	}
	return names
}

// checkMCPTransports refuses a server the agent can not reach. Every agent
// starts stdio servers; one that takes HTTP servers says so in its handshake.
func (c *Client) checkMCPTransports() error {
	handshake, _ := c.Handshake()
	caps := c.NegotiatedCapabilities()
	if !caps.SupportsDynamicMCP || handshake.AgentCapabilities.MCPCapabilities.HTTP {
		return nil
	}
	for _, spec := range c.profile.MCPServers {
		if isHTTPServer(spec) {
			return fmt.Errorf("%w: provider %q does not take MCP servers over HTTP, which %q needs", ErrUnsupported, caps.ID, spec.Name)
		}
	}
	return nil
}
