package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/mcpclient"
)

// maxMCPToolResultBytes caps one bridged MCP tool result that is shown to the
// model. A server that streams more than this is summarised instead.
const maxMCPToolResultBytes = 64 << 10

// MCPServerName returns the registry prefix of one bridged MCP server.
func MCPServerName(client *mcpclient.Client) string {
	return sanitizeToolName(client.Name())
}

// MCPToolName returns the registry name of a tool of a bridged MCP server.
func MCPToolName(server, tool string) string {
	return "mcp__" + sanitizeToolName(server) + "__" + sanitizeToolName(tool)
}

// sanitizeToolName keeps the characters providers accept in a tool name.
func sanitizeToolName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "unnamed"
	}
	var out strings.Builder
	for _, r := range trimmed {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			out.WriteRune(r)
		default:
			out.WriteByte('_')
		}
	}
	return out.String()
}

// mcpToolReadOnly decides whether a bridged MCP tool counts as read-only.
//
// A tool is read-only only when its server spec is marked ReadOnly and the tool
// itself does not declare readOnlyHint=false. Everything else fails closed and
// is treated as a write tool, so a reviewer never receives it.
func mcpToolReadOnly(client *mcpclient.Client, tool mcpclient.Tool) bool {
	if client == nil || !client.ReadOnly() {
		return false
	}
	if hint, ok := tool.ReadOnlyHint(); ok {
		return hint
	}
	return true
}

// registerMCPTools bridges the configured MCP servers into the tool registry.
//
// The bridging is fail-closed: a tool that cannot be proven read-only is only
// exposed to the worker role. For the reviewer the tool is left out of the
// registry entirely, so a hallucinated call is rejected by the role matrix and
// counted as a policy deny.
func (s *Session) registerMCPTools(ctx context.Context) error {
	for _, client := range s.cfg.MCP {
		if client == nil {
			return fmt.Errorf("%w: mcp server must not be nil", ErrInvalidConfig)
		}
		if ctx == nil {
			ctx = context.Background()
		}
		if !client.Initialized() {
			if _, err := client.Initialize(ctx); err != nil {
				return fmt.Errorf("agent: initialize mcp server %q: %w", client.Name(), err)
			}
		}
		tools, err := client.ListTools(ctx)
		if err != nil {
			return fmt.Errorf("agent: list tools of mcp server %q: %w", client.Name(), err)
		}
		for _, tool := range tools {
			readOnly := mcpToolReadOnly(client, tool)
			if s.cfg.Role == protocol.RoleReviewer && !readOnly {
				continue
			}
			bridged := &Tool{
				Name:        MCPToolName(client.Name(), tool.Name),
				Description: mcpToolDescription(client, tool),
				Parameters:  mcpToolParameters(tool),
				ReadOnly:    readOnly,
				Source:      "mcp:" + MCPServerName(client),
				handler:     s.mcpHandler(client, tool.Name),
			}
			if err := s.registry.register(bridged); err != nil {
				return err
			}
		}
	}
	return nil
}

// mcpToolDescription renders the model facing description of a bridged tool.
func mcpToolDescription(client *mcpclient.Client, tool mcpclient.Tool) string {
	description := strings.TrimSpace(tool.Description)
	if description == "" {
		description = "Tool " + tool.Name + " provided by the MCP server " + client.Name() + "."
	}
	return fmt.Sprintf("[mcp:%s] %s", client.Name(), description)
}

// mcpToolParameters returns the JSON Schema of a bridged tool. A server may omit
// the schema, in which case an empty object schema is used.
func mcpToolParameters(tool mcpclient.Tool) json.RawMessage {
	if trimmed := strings.TrimSpace(string(tool.InputSchema)); trimmed != "" && json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	return json.RawMessage(`{"type":"object"}`)
}

// mcpHandler builds the handler of one bridged MCP tool.
func (s *Session) mcpHandler(client *mcpclient.Client, remoteName string) Handler {
	return func(ctx context.Context, call Call) (Result, error) {
		result, err := client.CallTool(ctx, remoteName, call.Args)
		if err != nil {
			return Result{}, err
		}
		text := result.Text()
		if strings.TrimSpace(text) == "" && len(result.StructuredContent) > 0 {
			text = string(result.StructuredContent)
		}
		if len(text) > maxMCPToolResultBytes {
			text = truncateOutput(text, maxMCPToolResultBytes)
		}
		return Result{Text: text, IsError: result.IsError}, nil
	}
}
