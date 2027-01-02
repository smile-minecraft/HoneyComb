// Package acp implements HoneyComb's unified Agent Client Protocol (ACP) host
// engine: a declarative provider capability matrix, session resume with handoff
// reconstruction, a stream normalizer plus collapsible turn work group
// aggregator, and a JSON-RPC 2.0 host client that speaks ACP over stdio or any
// full-duplex stream.
package acp

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Sentinel errors returned by the capability matrix. Callers compare with errors.Is.
var (
	// ErrInvalidCapabilities reports a malformed provider capability declaration.
	ErrInvalidCapabilities = errors.New("acp: invalid provider capabilities")
	// ErrInvalidProfile reports a malformed agent profile.
	ErrInvalidProfile = errors.New("acp: invalid agent profile")
	// ErrUnknownProvider reports a provider id that is not registered in a matrix.
	ErrUnknownProvider = errors.New("acp: unknown provider")
)

// ProviderCapabilities declares what an ACP agent provider can do and how its
// raw streaming event names map onto the HoneyComb protocol stream kinds. The
// matrix is purely declarative so that adding a provider never requires code in
// the host client.
type ProviderCapabilities struct {
	// ID is the stable provider identifier, for example "claude" or "workbee".
	ID string `json:"id"`
	// DisplayName is the human readable provider name.
	DisplayName string `json:"displayName"`
	// Command is the executable that speaks ACP on stdio.
	Command string `json:"command"`
	// Args are the arguments passed to Command to start ACP mode.
	Args []string `json:"args,omitempty"`
	// SupportsSessionLoad reports whether the provider accepts session/load to
	// resume an existing session in place.
	SupportsSessionLoad bool `json:"supportsSessionLoad"`
	// SupportsSessionSteer reports whether the provider accepts session/steer to
	// take a runtime steering message while a prompt turn is still streaming.
	SupportsSessionSteer bool `json:"supportsSessionSteer"`
	// SupportsDynamicMCP reports whether mcpServers can be sent in session/new.
	SupportsDynamicMCP bool `json:"supportsDynamicMCP"`
	// SupportsIsolatedMCPConfig reports whether the provider executable reads
	// the temporary MCP configuration pointed to by HONEYCOMB_ACP_MCP_CONFIG
	// when dynamic MCP is not supported. Real CLIs that have no adapter for
	// HONEYCOMB_ACP_MCP_CONFIG leave this false so no orphan config file is
	// written.
	SupportsIsolatedMCPConfig bool `json:"supportsIsolatedMCPConfig,omitempty"`
	// SupportsModelSelection reports whether a model can be selected per session.
	SupportsModelSelection bool `json:"supportsModelSelection"`
	// SupportsThoughtLevel reports whether a reasoning effort can be selected.
	SupportsThoughtLevel bool `json:"supportsThoughtLevel"`
	// StreamingEventMap maps provider specific raw event names onto the standard
	// protocol stream event kinds.
	StreamingEventMap map[string]protocol.AgentStreamEventKind `json:"streamingEventMap,omitempty"`
}

// Validate returns an error wrapping ErrInvalidCapabilities when the declaration
// is unusable.
func (c ProviderCapabilities) Validate() error {
	if strings.TrimSpace(c.ID) == "" {
		return fmt.Errorf("%w: id is required", ErrInvalidCapabilities)
	}
	if strings.TrimSpace(c.Command) == "" {
		return fmt.Errorf("%w: provider %q requires a command", ErrInvalidCapabilities, c.ID)
	}
	for name, kind := range c.StreamingEventMap {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("%w: provider %q maps an empty event name", ErrInvalidCapabilities, c.ID)
		}
		if err := kind.Validate(); err != nil {
			return fmt.Errorf("%w: provider %q event %q: %w", ErrInvalidCapabilities, c.ID, name, err)
		}
	}
	return nil
}

// clone returns a deep copy so callers can never mutate matrix state.
func (c ProviderCapabilities) clone() ProviderCapabilities {
	out := c
	out.Args = append([]string(nil), c.Args...)
	if c.StreamingEventMap != nil {
		out.StreamingEventMap = make(map[string]protocol.AgentStreamEventKind, len(c.StreamingEventMap))
		for name, kind := range c.StreamingEventMap {
			out.StreamingEventMap[name] = kind
		}
	}
	return out
}

// EventKind resolves a provider raw event name onto a standard stream event
// kind. The provider map wins over the built-in generic vocabulary, so a
// provider can override a shared name such as "status".
func (c ProviderCapabilities) EventKind(rawType string) (protocol.AgentStreamEventKind, bool) {
	key := strings.TrimSpace(rawType)
	if key == "" {
		return "", false
	}
	if kind, ok := lookupEventKind(c.StreamingEventMap, key); ok {
		return kind, true
	}
	return lookupEventKind(defaultEventKinds, key)
}

// lookupEventKind resolves key in table, trying an exact match first and a
// case-insensitive match second.
func lookupEventKind(table map[string]protocol.AgentStreamEventKind, key string) (protocol.AgentStreamEventKind, bool) {
	if kind, ok := table[key]; ok {
		return kind, true
	}
	lowered := strings.ToLower(key)
	for name, kind := range table {
		if strings.ToLower(name) == lowered {
			return kind, true
		}
	}
	return "", false
}

// Matrix is a concurrency safe registry of provider capability declarations.
type Matrix struct {
	mu        sync.RWMutex
	providers map[string]ProviderCapabilities
	custom    map[string]customProvider
}

// customProvider is the record kept for a user supplied ACP agent so that
// ListCustom can describe it and RemoveCustom can undo it.
type customProvider struct {
	spec        CustomAgentSpec
	previous    ProviderCapabilities
	hasPrevious bool
}

// NewMatrix returns an empty capability matrix.
func NewMatrix() *Matrix {
	return &Matrix{
		providers: make(map[string]ProviderCapabilities),
		custom:    make(map[string]customProvider),
	}
}

// DefaultMatrix returns a matrix preloaded with the standard HoneyComb provider
// declarations: amp, antigravity, claude, codex, omp, openclaw, opencode, pi,
// and workbee.
func DefaultMatrix() *Matrix {
	m := NewMatrix()
	for _, caps := range standardProviders() {
		// Every standard declaration is validated by TestDefaultMatrixProviders,
		// so Register cannot fail here.
		_ = m.Register(caps)
	}
	return m
}

// Register validates and stores caps under its ID. Registering an existing ID
// replaces the previous declaration, which is how a custom ACP executable
// overrides a standard provider.
func (m *Matrix) Register(caps ProviderCapabilities) error {
	if err := caps.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.providers[caps.ID] = caps.clone()
	return nil
}

// Lookup returns the declaration registered under id, wrapped in
// ErrUnknownProvider when id is not registered.
func (m *Matrix) Lookup(id string) (ProviderCapabilities, error) {
	m.mu.RLock()
	caps, ok := m.providers[id]
	m.mu.RUnlock()
	if !ok {
		return ProviderCapabilities{}, fmt.Errorf("%w: %q", ErrUnknownProvider, id)
	}
	return caps.clone(), nil
}

// IDs returns every registered provider id in sorted order.
func (m *Matrix) IDs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]string, 0, len(m.providers))
	for id := range m.providers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Len returns the number of registered providers.
func (m *Matrix) Len() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.providers)
}

// RegisterCustom validates spec and registers it as a provider, so any ACP
// executable can be driven by the host client. Registering an id that is
// already present overrides that declaration; RemoveCustom then restores the
// declaration that was in place before the first custom registration.
func (m *Matrix) RegisterCustom(spec CustomAgentSpec) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	norm := spec.normalized()
	caps := norm.ProviderCapabilities()
	if err := caps.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	record := customProvider{spec: norm}
	if prior, ok := m.custom[caps.ID]; ok {
		record.previous, record.hasPrevious = prior.previous, prior.hasPrevious
	} else if existing, ok := m.providers[caps.ID]; ok {
		record.previous, record.hasPrevious = existing.clone(), true
	}
	m.providers[caps.ID] = caps.clone()
	m.custom[caps.ID] = record
	return nil
}

// RemoveCustom drops the custom declaration registered under id and restores
// whatever declaration it replaced, if any. It wraps ErrUnknownCustomAgent when
// id is not a registered custom agent.
func (m *Matrix) RemoveCustom(id string) error {
	key := strings.TrimSpace(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.custom[key]
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownCustomAgent, id)
	}
	delete(m.custom, key)
	if record.hasPrevious {
		m.providers[key] = record.previous.clone()
		return nil
	}
	delete(m.providers, key)
	return nil
}

// ListCustom returns the registered custom agent specs in sorted id order.
func (m *Matrix) ListCustom() []CustomAgentSpec {
	m.mu.RLock()
	defer m.mu.RUnlock()
	specs := make([]CustomAgentSpec, 0, len(m.custom))
	for _, record := range m.custom {
		specs = append(specs, record.spec.clone())
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].ID < specs[j].ID })
	return specs
}

// AgentProfile is the per-agent configuration the host applies to a session.
type AgentProfile struct {
	// ProviderID must match the ID of the capabilities used to run the agent.
	ProviderID string `json:"providerId"`
	// Model selects the model when ProviderCapabilities.SupportsModelSelection is set.
	Model string `json:"model,omitempty"`
	// ThoughtLevel selects the reasoning effort when SupportsThoughtLevel is set.
	ThoughtLevel string `json:"thoughtLevel,omitempty"`
	// WorkingDir is the session working directory passed as the ACP cwd.
	WorkingDir string `json:"workingDir"`
	// Env is added to the provider process environment when the host starts it.
	Env map[string]string `json:"env,omitempty"`
	// MCPServers are the MCP servers exposed to the agent session.
	MCPServers []protocol.MCPServerSpec `json:"mcpServers,omitempty"`
}

// Validate returns an error wrapping ErrInvalidProfile when the profile cannot
// be used to start a session.
func (p AgentProfile) Validate() error {
	if strings.TrimSpace(p.ProviderID) == "" {
		return fmt.Errorf("%w: providerId is required", ErrInvalidProfile)
	}
	if strings.TrimSpace(p.WorkingDir) == "" {
		return fmt.Errorf("%w: workingDir is required for provider %q", ErrInvalidProfile, p.ProviderID)
	}
	for i, spec := range p.MCPServers {
		if err := spec.Validate(); err != nil {
			return fmt.Errorf("%w: mcpServers[%d]: %w", ErrInvalidProfile, i, err)
		}
	}
	return nil
}

// clone returns a deep copy of the profile.
func (p AgentProfile) clone() AgentProfile {
	out := p
	if p.Env != nil {
		out.Env = make(map[string]string, len(p.Env))
		for key, value := range p.Env {
			out.Env[key] = value
		}
	}
	if p.MCPServers != nil {
		out.MCPServers = make([]protocol.MCPServerSpec, len(p.MCPServers))
		for i, spec := range p.MCPServers {
			out.MCPServers[i] = cloneMCPServerSpec(spec)
		}
	}
	return out
}

// cloneMCPServerSpec copies the slices and maps of an MCP server declaration.
func cloneMCPServerSpec(spec protocol.MCPServerSpec) protocol.MCPServerSpec {
	out := spec
	out.Args = append([]string(nil), spec.Args...)
	out.Scopes = append([]string(nil), spec.Scopes...)
	if spec.Env != nil {
		out.Env = make(map[string]string, len(spec.Env))
		for key, value := range spec.Env {
			out.Env[key] = value
		}
	}
	if spec.Headers != nil {
		out.Headers = make(map[string]string, len(spec.Headers))
		for key, value := range spec.Headers {
			out.Headers[key] = value
		}
	}
	return out
}

// standardProviders returns the built-in provider declarations. The slice is
// rebuilt on every call so callers can never share mutable state.
func standardProviders() []ProviderCapabilities {
	return []ProviderCapabilities{
		{
			ID:                     "claude",
			DisplayName:            "Claude Code",
			Command:                "claude-agent-acp",
			SupportsSessionLoad:    true,
			SupportsDynamicMCP:     true,
			SupportsModelSelection: true,
			SupportsThoughtLevel:   true,
			StreamingEventMap: map[string]protocol.AgentStreamEventKind{
				"assistant":          protocol.StreamEventText,
				"thinking":           protocol.StreamEventThinking,
				"tool_use":           protocol.StreamEventToolCall,
				"tool_result":        protocol.StreamEventToolResult,
				"file_edit":          protocol.StreamEventFileChange,
				"permission_request": protocol.StreamEventPermissionRequest,
				"subagent":           protocol.StreamEventSubagentReport,
				"status":             protocol.StreamEventStatus,
				"error":              protocol.StreamEventError,
			},
		},
		{
			ID:                     "amp",
			DisplayName:            "Amp",
			Command:                "amp-acp",
			SupportsSessionLoad:    true,
			SupportsDynamicMCP:     true,
			SupportsModelSelection: true,
			SupportsThoughtLevel:   true,
			StreamingEventMap: map[string]protocol.AgentStreamEventKind{
				"assistant_message": protocol.StreamEventText,
				"assistant_thought": protocol.StreamEventThinking,
				"tool_execution":    protocol.StreamEventToolCall,
				"tool_output":       protocol.StreamEventToolResult,
				"file_edit":         protocol.StreamEventFileChange,
				"permission_prompt": protocol.StreamEventPermissionRequest,
				"subagent_report":   protocol.StreamEventSubagentReport,
				"run_status":        protocol.StreamEventStatus,
				"run_error":         protocol.StreamEventError,
			},
		},
		{
			ID:                     "antigravity",
			DisplayName:            "Antigravity",
			Command:                "agy",
			Args:                   []string{"acp"},
			SupportsSessionLoad:    true,
			SupportsDynamicMCP:     true,
			SupportsModelSelection: true,
			SupportsThoughtLevel:   true,
			StreamingEventMap: map[string]protocol.AgentStreamEventKind{
				"message":         protocol.StreamEventText,
				"reasoning":       protocol.StreamEventThinking,
				"function_call":   protocol.StreamEventToolCall,
				"function_result": protocol.StreamEventToolResult,
				"workspace_edit":  protocol.StreamEventFileChange,
				"approval":        protocol.StreamEventPermissionRequest,
				"delegate":        protocol.StreamEventSubagentReport,
				"lifecycle":       protocol.StreamEventStatus,
				"failure":         protocol.StreamEventError,
			},
		},
		{
			ID:                     "opencode",
			DisplayName:            "OpenCode",
			Command:                "opencode",
			Args:                   []string{"acp"},
			SupportsSessionLoad:    true,
			SupportsDynamicMCP:     true,
			SupportsModelSelection: true,
			SupportsThoughtLevel:   false,
			StreamingEventMap: map[string]protocol.AgentStreamEventKind{
				"message.part.text":      protocol.StreamEventText,
				"message.part.reasoning": protocol.StreamEventThinking,
				"tool.execute":           protocol.StreamEventToolCall,
				"tool.result":            protocol.StreamEventToolResult,
				"file.patch":             protocol.StreamEventFileChange,
				"permission.ask":         protocol.StreamEventPermissionRequest,
				"session.subagent":       protocol.StreamEventSubagentReport,
				"session.status":         protocol.StreamEventStatus,
				"session.error":          protocol.StreamEventError,
			},
		},
		{
			ID:                     "omp",
			DisplayName:            "omp",
			Command:                "omp",
			Args:                   []string{"acp"},
			SupportsSessionLoad:    true,
			SupportsDynamicMCP:     true,
			SupportsModelSelection: true,
			SupportsThoughtLevel:   true,
			StreamingEventMap: map[string]protocol.AgentStreamEventKind{
				"assistant.delta":  protocol.StreamEventText,
				"reasoning.delta":  protocol.StreamEventThinking,
				"tool.invoke":      protocol.StreamEventToolCall,
				"tool.complete":    protocol.StreamEventToolResult,
				"workspace.patch":  protocol.StreamEventFileChange,
				"approval.request": protocol.StreamEventPermissionRequest,
				"delegate.report":  protocol.StreamEventSubagentReport,
				"turn.status":      protocol.StreamEventStatus,
				"turn.error":       protocol.StreamEventError,
			},
		},
		{
			ID:                     "openclaw",
			DisplayName:            "OpenClaw",
			Command:                "openclaw",
			Args:                   []string{"acp"},
			SupportsSessionLoad:    true,
			SupportsDynamicMCP:     false,
			SupportsModelSelection: true,
			SupportsThoughtLevel:   false,
			StreamingEventMap: map[string]protocol.AgentStreamEventKind{
				"assistant_text":     protocol.StreamEventText,
				"reasoning_text":     protocol.StreamEventThinking,
				"tool_started":       protocol.StreamEventToolCall,
				"tool_finished":      protocol.StreamEventToolResult,
				"file_change":        protocol.StreamEventFileChange,
				"permission_ask":     protocol.StreamEventPermissionRequest,
				"child_agent_report": protocol.StreamEventSubagentReport,
				"session_status":     protocol.StreamEventStatus,
				"session_error":      protocol.StreamEventError,
			},
		},
		{
			ID:                     "pi",
			DisplayName:            "Pi",
			Command:                "pi-acp",
			SupportsSessionLoad:    false,
			SupportsDynamicMCP:     false,
			SupportsModelSelection: false,
			SupportsThoughtLevel:   true,
			StreamingEventMap: map[string]protocol.AgentStreamEventKind{
				"text_delta":        protocol.StreamEventText,
				"thinking_delta":    protocol.StreamEventThinking,
				"tool_start":        protocol.StreamEventToolCall,
				"tool_end":          protocol.StreamEventToolResult,
				"file_write":        protocol.StreamEventFileChange,
				"permission_prompt": protocol.StreamEventPermissionRequest,
				"subagent_finish":   protocol.StreamEventSubagentReport,
				"state":             protocol.StreamEventStatus,
				"error":             protocol.StreamEventError,
			},
		},
		{
			ID:                     "codex",
			DisplayName:            "Codex",
			Command:                "codex-acp",
			SupportsSessionLoad:    false,
			SupportsDynamicMCP:     true,
			SupportsModelSelection: true,
			SupportsThoughtLevel:   true,
			StreamingEventMap: map[string]protocol.AgentStreamEventKind{
				"agent_message":      protocol.StreamEventText,
				"agent_reasoning":    protocol.StreamEventThinking,
				"exec_command_begin": protocol.StreamEventToolCall,
				"exec_command_end":   protocol.StreamEventToolResult,
				"apply_patch":        protocol.StreamEventFileChange,
				"approval_request":   protocol.StreamEventPermissionRequest,
				"spawn_agent":        protocol.StreamEventSubagentReport,
				"turn_status":        protocol.StreamEventStatus,
				"error":              protocol.StreamEventError,
			},
		},
		{
			ID:                     "workbee",
			DisplayName:            "WorkBee",
			Command:                "workbee",
			Args:                   []string{"acp"},
			SupportsSessionLoad:    true,
			SupportsSessionSteer:   true,
			SupportsDynamicMCP:     true,
			SupportsModelSelection: true,
			SupportsThoughtLevel:   true,
			StreamingEventMap: map[string]protocol.AgentStreamEventKind{
				"agent.message":      protocol.StreamEventText,
				"agent.thinking":     protocol.StreamEventThinking,
				"tool.call":          protocol.StreamEventToolCall,
				"tool.result":        protocol.StreamEventToolResult,
				"file.change":        protocol.StreamEventFileChange,
				"permission.request": protocol.StreamEventPermissionRequest,
				"subagent.report":    protocol.StreamEventSubagentReport,
				"turn.status":        protocol.StreamEventStatus,
				"turn.error":         protocol.StreamEventError,
			},
		},
	}
}
