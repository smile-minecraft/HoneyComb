package acp

import (
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// WithMCPStdioFallback registers the stdio server an agent gets instead of the
// HTTP server named serverName, once its handshake says it reaches no MCP server
// over HTTP. An agent that takes HTTP servers keeps the URL, so its session
// starts no bridge process at all.
func WithMCPStdioFallback(serverName string, fallback protocol.MCPServerSpec) Option {
	return func(cfg *clientConfig) {
		name := strings.TrimSpace(serverName)
		// A fallback must be a stdio server: one that is reached by a URL is no
		// fallback for an agent that takes no URL.
		if name == "" || strings.TrimSpace(fallback.Name) == "" || isHTTPServer(fallback) {
			return
		}
		if cfg.mcpFallbacks == nil {
			cfg.mcpFallbacks = map[string]protocol.MCPServerSpec{}
		}
		cfg.mcpFallbacks[name] = cloneMCPServerSpec(fallback)
	}
}

// effectiveMCPServers returns the servers a session offers the agent, and
// whether a fallback replaced one of them. An HTTP server is replaced by its
// fallback only after the handshake said the agent takes no HTTP server, so a
// provider that has not handshaken yet keeps its configuration as declared.
func (c *Client) effectiveMCPServers() ([]protocol.MCPServerSpec, bool) {
	servers := c.profile.MCPServers
	if len(servers) == 0 || len(c.cfg.mcpFallbacks) == 0 {
		return servers, false
	}
	handshake, ok := c.Handshake()
	if !ok || handshake.AgentCapabilities.MCPCapabilities.HTTP {
		return servers, false
	}
	out := make([]protocol.MCPServerSpec, 0, len(servers))
	changed := false
	for _, spec := range servers {
		fallback, has := c.cfg.mcpFallbacks[strings.TrimSpace(spec.Name)]
		if !has || !isHTTPServer(spec) {
			out = append(out, spec)
			continue
		}
		out = append(out, cloneMCPServerSpec(fallback))
		changed = true
	}
	if !changed {
		return servers, false
	}
	return out, true
}

// refreshIsolation brings the isolated MCP configuration in line with the
// handshake. The file keeps the path the provider was pointed at, so a provider
// that reads it when it opens a session sees the servers the host negotiated.
func (c *Client) refreshIsolation() error {
	servers, changed := c.effectiveMCPServers()
	if !changed {
		return nil
	}
	c.mcpMu.Lock()
	path := c.mcpConfigPath
	c.mcpMu.Unlock()
	if path == "" {
		return nil
	}
	return c.writeIsolationFile(path, servers)
}

// checkEffectiveMCPTransports refuses an HTTP server the agent can not reach and
// that no stdio fallback stands in for. It is the negotiated counterpart of
// checkMCPTransports, which reads the servers as the profile declares them.
func (c *Client) checkEffectiveMCPTransports() error {
	servers, changed := c.effectiveMCPServers()
	if !changed {
		return c.checkMCPTransports()
	}
	// Only a server the agent still reaches over HTTP can be refused now. A
	// client built on the negotiated servers answers that the way a session
	// does, with the same error a profile that was never negotiated gets.
	negotiated := &Client{
		caps:    c.caps,
		profile: AgentProfile{ProviderID: c.profile.ProviderID, MCPServers: servers},
	}
	return negotiated.checkMCPTransports()
}
