// Package mcpserver implements the standalone WorkBee MCP server: a JSON-RPC
// 2.0 endpoint over stdio that exposes the swarm broker as four MCP tools.
//
// The tools are bee_spawn, bee_status, bee_cancel and bee_broker_info. Every
// tool carries a complete annotation set (readOnlyHint, destructiveHint,
// idempotentHint, openWorldHint) and a JSON input schema, so an MCP client can
// tell a read only query from a call that starts or stops a bee.
package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// Tool names exposed by the server.
const (
	ToolBeeSpawn      = "bee_spawn"
	ToolBeeStatus     = "bee_status"
	ToolBeeCancel     = "bee_cancel"
	ToolBeeBrokerInfo = "bee_broker_info"
)

// toolNames is the stable order of the tools/list result.
var toolNames = []string{ToolBeeSpawn, ToolBeeStatus, ToolBeeCancel, ToolBeeBrokerInfo}

// toolAnnotations is the MCP annotation set of one tool.
type toolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    bool   `json:"readOnlyHint"`
	DestructiveHint bool   `json:"destructiveHint"`
	IdempotentHint  bool   `json:"idempotentHint"`
	OpenWorldHint   bool   `json:"openWorldHint"`
}

// toolDefinition is one registered tool.
type toolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations toolAnnotations `json:"annotations"`

	handler func(ctx context.Context, arguments json.RawMessage) (any, *rpcError)
}

// callToolResult is the MCP result of one tools/call invocation.
type callToolResult struct {
	Content           []contentItem `json:"content"`
	StructuredContent any           `json:"structuredContent,omitempty"`
	IsError           bool          `json:"isError,omitempty"`
}

// contentItem is one content block of a callToolResult.
type contentItem struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

// mcpServerInput mirrors the public bee_spawn mcpServers schema and excludes
// env and headers so credentials cannot be injected over MCP tool arguments.
type mcpServerInput struct {
	Name     string   `json:"name"`
	Command  string   `json:"command,omitempty"`
	Args     []string `json:"args,omitempty"`
	URL      string   `json:"url,omitempty"`
	Scopes   []string `json:"scopes,omitempty"`
	ReadOnly bool     `json:"readOnly,omitempty"`
}

// spawnArguments is the argument document of bee_spawn.
type spawnArguments struct {
	Prompt           string           `json:"prompt"`
	Role             string           `json:"role,omitempty"`
	Model            string           `json:"model,omitempty"`
	WorktreePath     string           `json:"worktreePath,omitempty"`
	BranchName       string           `json:"branchName,omitempty"`
	ScopePaths       []string         `json:"scopePaths,omitempty"`
	AllowedPresets   []string         `json:"allowedPresets,omitempty"`
	WorkID           string           `json:"workId,omitempty"`
	ProjectID        string           `json:"projectId,omitempty"`
	MaxSteps         int64            `json:"maxSteps,omitempty"`
	TimeLimitSeconds int64            `json:"timeLimitSeconds,omitempty"`
	MaxTotalTokens   int64            `json:"maxTotalTokens,omitempty"`
	MaxCostUSD       float64          `json:"maxCostUsd,omitempty"`
	Careful          bool             `json:"careful,omitempty"`
	MCPServers       []mcpServerInput `json:"mcpServers,omitempty"`
}

// statusArguments is the argument document of bee_status.
type statusArguments struct {
	RunID string `json:"runId,omitempty"`
}

// cancelArguments is the argument document of bee_cancel.
type cancelArguments struct {
	RunID string `json:"runId"`
}

// Input schemas of the four tools.
var (
	spawnSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "prompt": {"type": "string", "description": "Task statement of the bee."},
    "role": {"type": "string", "enum": ["worker", "reviewer"], "description": "Bee role, worker by default."},
    "model": {"type": "string", "description": "Model identifier of the bee."},
    "worktreePath": {"type": "string", "description": "Directory the bee works in."},
    "branchName": {"type": "string", "description": "Branch the bee may publish."},
    "scopePaths": {"type": "array", "items": {"type": "string"}, "description": "Glob patterns the bee may write."},
    "allowedPresets": {"type": "array", "items": {"type": "string"}, "description": "Command presets the sandbox allows."},
    "workId": {"type": "string", "description": "Work item the run is attributed to."},
    "projectId": {"type": "string", "description": "Project the run is attributed to."},
    "maxSteps": {"type": "integer", "minimum": 0, "description": "Model request budget, 0 for unlimited."},
    "timeLimitSeconds": {"type": "integer", "minimum": 0, "description": "Wall clock budget in seconds, 0 for the default limit."},
    "maxTotalTokens": {"type": "integer", "minimum": 0, "description": "Token budget, 0 for unlimited."},
    "maxCostUsd": {"type": "number", "minimum": 0, "description": "Cost budget in US dollars, 0 for unlimited."},
    "careful": {"type": "boolean", "description": "Careful mode: the bee lists what can go wrong first, the harness checks its tests, and an independent reviewer must accept the change before it is published. Off by default."},
    "mcpServers": {
      "type": "array",
      "description": "MCP servers the bee may call. Environment and headers are not accepted over this tool.",
      "items": {
        "type": "object",
        "properties": {
          "name": {"type": "string"},
          "command": {"type": "string"},
          "args": {"type": "array", "items": {"type": "string"}},
          "url": {"type": "string"},
          "scopes": {"type": "array", "items": {"type": "string"}},
          "readOnly": {"type": "boolean"}
        },
        "required": ["name"],
        "additionalProperties": false
      }
    }
  },
  "required": ["prompt"],
  "additionalProperties": false
}`)
	statusSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "runId": {"type": "string", "description": "Run to report. Omit to list the active runs."}
  },
  "additionalProperties": false
}`)
	cancelSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "runId": {"type": "string", "description": "Run to cancel."}
  },
  "required": ["runId"],
  "additionalProperties": false
}`)
	brokerInfoSchema = json.RawMessage(`{
  "type": "object",
  "properties": {},
  "additionalProperties": false
}`)
)

// buildTools builds the tool table of a server.
func (s *Server) buildTools() map[string]*toolDefinition {
	definitions := []*toolDefinition{
		{
			Name:        ToolBeeSpawn,
			Description: "Spawn one WorkBee worker or reviewer bee and return its run id and initial status.",
			InputSchema: spawnSchema,
			Annotations: toolAnnotations{
				Title:           "Spawn bee",
				ReadOnlyHint:    false,
				DestructiveHint: false,
				IdempotentHint:  false,
				OpenWorldHint:   true,
			},
			handler: s.handleBeeSpawn,
		},
		{
			Name:        ToolBeeStatus,
			Description: "Report the status of one run, or the active runs and broker metrics when no run id is given.",
			InputSchema: statusSchema,
			Annotations: toolAnnotations{
				Title:           "Bee status",
				ReadOnlyHint:    true,
				DestructiveHint: false,
				IdempotentHint:  true,
				OpenWorldHint:   false,
			},
			handler: s.handleBeeStatus,
		},
		{
			Name:        ToolBeeCancel,
			Description: "Cancel one active bee run.",
			InputSchema: cancelSchema,
			Annotations: toolAnnotations{
				Title:           "Cancel bee",
				ReadOnlyHint:    false,
				DestructiveHint: true,
				IdempotentHint:  true,
				OpenWorldHint:   false,
			},
			handler: s.handleBeeCancel,
		},
		{
			Name:        ToolBeeBrokerInfo,
			Description: "Report the broker metrics: active and queued bees, the bee cap, the heavy exec semaphore usage and the queue and throttle milliseconds.",
			InputSchema: brokerInfoSchema,
			Annotations: toolAnnotations{
				Title:           "Broker info",
				ReadOnlyHint:    true,
				DestructiveHint: false,
				IdempotentHint:  true,
				OpenWorldHint:   false,
			},
			handler: s.handleBeeBrokerInfo,
		},
	}

	table := make(map[string]*toolDefinition, len(definitions))
	for _, definition := range definitions {
		table[definition.Name] = definition
	}
	return table
}

// handleBeeSpawn starts one bee and reports its run id.
func (s *Server) handleBeeSpawn(ctx context.Context, arguments json.RawMessage) (any, *rpcError) {
	var args spawnArguments
	if rpcErr := decodeStrictArguments(arguments, &args); rpcErr != nil {
		return nil, rpcErr
	}
	cleaned, tracking := swarm.ParsePrompt(args.Prompt)
	if strings.TrimSpace(cleaned) == "" {
		return nil, newError(codeInvalidParams, "bee_spawn: prompt must not be empty", map[string]any{"argument": "prompt"})
	}

	spec := swarm.RunSpec{
		ProjectID:      firstNonEmpty(args.ProjectID, s.cfg.Defaults.ProjectID),
		WorkID:         firstNonEmpty(args.WorkID, s.cfg.Defaults.WorkID),
		Role:           protocol.SubagentRole(firstNonEmpty(args.Role, string(s.cfg.Defaults.Role), string(protocol.RoleWorker))),
		Model:          firstNonEmpty(args.Model, s.cfg.Defaults.Model),
		Prompt:         cleaned,
		WorktreePath:   firstNonEmpty(args.WorktreePath, s.cfg.Defaults.WorktreePath),
		BranchName:     firstNonEmpty(args.BranchName, s.cfg.Defaults.BranchName),
		ScopePaths:     orDefaultStrings(args.ScopePaths, s.cfg.Defaults.ScopePaths),
		AllowedPresets: orDefaultStrings(args.AllowedPresets, s.cfg.Defaults.AllowedPresets),
		LocalIPC:       s.cfg.Defaults.LocalIPC,
		Careful:        args.Careful || s.cfg.Defaults.Careful,
		Budget:         s.budgetFrom(args),
		MCPServers:     orDefaultServers(toMCPServerSpecs(args.MCPServers), s.cfg.Defaults.MCPServers),
		EventSink:      s.cfg.Defaults.EventSink,
		TelemetrySink:  s.cfg.Defaults.TelemetrySink,
	}
	if tracking != nil {
		// The attribution of a dispatched prompt wins over the server defaults.
		tracking.Apply(&spec)
	}

	handle, err := s.broker.Spawn(ctx, spec)
	if err != nil {
		return toolFailure(ToolBeeSpawn, err), nil
	}
	return toolSuccess(spawnResult{
		RunID:        handle.RunID,
		State:        handle.State,
		StartedAt:    handle.StartedAt,
		Role:         spec.Role,
		Model:        spec.Model,
		ProjectID:    spec.ProjectID,
		WorkID:       spec.WorkID,
		WorktreePath: spec.WorktreePath,
		BranchName:   spec.BranchName,
		ScopePaths:   spec.ScopePaths,
	}), nil
}

// handleBeeStatus reports one run or the active runs of the broker.
func (s *Server) handleBeeStatus(ctx context.Context, arguments json.RawMessage) (any, *rpcError) {
	var args statusArguments
	if rpcErr := decodeStrictArguments(arguments, &args); rpcErr != nil {
		return nil, rpcErr
	}
	if runID := strings.TrimSpace(args.RunID); runID != "" {
		status, err := s.broker.Status(ctx, runID)
		if err != nil {
			// An unknown run is a tool level failure: the call itself succeeded
			// and the client reads isError with the reason.
			return toolFailure(ToolBeeStatus, err), nil
		}
		return toolSuccess(status), nil
	}

	active, err := s.broker.ListActive(ctx)
	if err != nil {
		return toolFailure(ToolBeeStatus, err), nil
	}
	if active == nil {
		active = []swarm.RunStatus{}
	}
	return toolSuccess(statusResult{Active: active, Metrics: s.broker.Metrics()}), nil
}

// handleBeeCancel cancels one run.
func (s *Server) handleBeeCancel(ctx context.Context, arguments json.RawMessage) (any, *rpcError) {
	var args cancelArguments
	if rpcErr := decodeStrictArguments(arguments, &args); rpcErr != nil {
		return nil, rpcErr
	}
	runID := strings.TrimSpace(args.RunID)
	if runID == "" {
		return nil, newError(codeInvalidParams, "bee_cancel: runId is required", map[string]any{"argument": "runId"})
	}
	if err := s.broker.Cancel(ctx, runID); err != nil {
		return toolFailure(ToolBeeCancel, err), nil
	}
	return toolSuccess(cancelOutcome{RunID: runID, Canceled: true}), nil
}

// handleBeeBrokerInfo reports the broker metrics.
func (s *Server) handleBeeBrokerInfo(ctx context.Context, arguments json.RawMessage) (any, *rpcError) {
	var args struct{}
	if rpcErr := decodeStrictArguments(arguments, &args); rpcErr != nil {
		return nil, rpcErr
	}
	return toolSuccess(s.broker.Metrics()), nil
}

// budgetFrom maps the budget arguments of a spawn call to a BudgetSpec.
func (s *Server) budgetFrom(args spawnArguments) swarm.BudgetSpec {
	budget := s.cfg.Defaults.Budget
	if args.MaxSteps > 0 {
		budget.MaxSteps = args.MaxSteps
	}
	if args.TimeLimitSeconds > 0 {
		budget.TimeLimit = time.Duration(args.TimeLimitSeconds) * time.Second
	}
	if args.MaxTotalTokens > 0 {
		budget.MaxTotalTokens = args.MaxTotalTokens
	}
	if args.MaxCostUSD > 0 {
		budget.MaxCostUSD = args.MaxCostUSD
	}
	return budget
}

// spawnResult is the structured content of a bee_spawn call.
type spawnResult struct {
	RunID        string                `json:"runId"`
	State        swarm.RunState        `json:"state"`
	StartedAt    time.Time             `json:"startedAt"`
	Role         protocol.SubagentRole `json:"role"`
	Model        string                `json:"model,omitempty"`
	ProjectID    string                `json:"projectId,omitempty"`
	WorkID       string                `json:"workId,omitempty"`
	WorktreePath string                `json:"worktreePath,omitempty"`
	BranchName   string                `json:"branchName,omitempty"`
	ScopePaths   []string              `json:"scopePaths,omitempty"`
}

// statusResult is the structured content of a bee_status call without a run id.
type statusResult struct {
	Active  []swarm.RunStatus   `json:"active"`
	Metrics swarm.BrokerMetrics `json:"metrics"`
}

// cancelOutcome is the structured content of a bee_cancel call.
type cancelOutcome struct {
	RunID    string `json:"runId"`
	Canceled bool   `json:"canceled"`
}

// toolSuccess wraps a payload in a successful tool result.
func toolSuccess(payload any) callToolResult {
	text, err := json.Marshal(payload)
	if err != nil {
		text = []byte(fmt.Sprintf("%v", payload))
	}
	return callToolResult{
		Content:           []contentItem{{Type: "text", Text: string(text)}},
		StructuredContent: payload,
	}
}

// toolFailure wraps a tool level failure. The call itself succeeded, so the
// client receives isError with a readable message.
func toolFailure(tool string, err error) callToolResult {
	return callToolResult{
		Content: []contentItem{{Type: "text", Text: fmt.Sprintf("%s failed: %v", tool, err)}},
		IsError: true,
	}
}

// toMCPServerSpecs converts sanitized MCP server tool arguments into protocol
// server specs without environment variables or HTTP headers.
func toMCPServerSpecs(inputs []mcpServerInput) []protocol.MCPServerSpec {
	if len(inputs) == 0 {
		return nil
	}
	specs := make([]protocol.MCPServerSpec, len(inputs))
	for i, in := range inputs {
		specs[i] = protocol.MCPServerSpec{
			Name:     in.Name,
			Command:  in.Command,
			Args:     append([]string(nil), in.Args...),
			URL:      in.URL,
			Scopes:   append([]string(nil), in.Scopes...),
			ReadOnly: in.ReadOnly,
		}
	}
	return specs
}

// decodeArguments decodes optional JSON-RPC protocol params into target while
// tolerating forward-compatible envelope fields.
func decodeArguments(arguments json.RawMessage, target any) *rpcError {
	trimmed := strings.TrimSpace(string(arguments))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if err := json.Unmarshal([]byte(trimmed), target); err != nil {
		return newError(codeInvalidParams, "invalid arguments: "+err.Error(), nil)
	}
	return nil
}

// decodeStrictArguments decodes optional tool arguments into target with unknown
// fields and trailing tokens rejected to match inputSchema additionalProperties: false.
func decodeStrictArguments(arguments json.RawMessage, target any) *rpcError {
	trimmed := strings.TrimSpace(string(arguments))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return newError(codeInvalidParams, "invalid arguments: "+err.Error(), nil)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return newError(codeInvalidParams, "invalid arguments: unexpected trailing data", nil)
	}
	return nil
}
