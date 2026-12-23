package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

// Core tool names exposed to the model.
const (
	// ToolRead reads a workspace file.
	ToolRead = "read"
	// ToolGrep searches file contents inside the workspace.
	ToolGrep = "grep"
	// ToolGlob lists workspace paths that match a pattern.
	ToolGlob = "glob"
	// ToolWrite creates or replaces a workspace file.
	ToolWrite = "write"
	// ToolEdit replaces exact text inside a workspace file.
	ToolEdit = "edit"
	// ToolDelete removes a workspace file or empty directory.
	ToolDelete = "delete"
	// ToolRunPreset runs an allowlisted command through the sandbox.
	ToolRunPreset = "runPreset"
	// ToolCodemode runs a CodeMode script over the tool registry.
	ToolCodemode = "codemode"
	// ToolPublishPR commits, pushes and opens a pull request. It never merges.
	ToolPublishPR = "publishPr"
	// ToolSyncBase fetches and merges the base branch into the current branch.
	ToolSyncBase = "syncBase"
	// ToolSubmitReview records the structured verdict of a reviewer run.
	ToolSubmitReview = "submitReview"
)

// SourceCore marks the built-in tools of the loop.
const SourceCore = "core"

// writeTools are the tools that change repository state. They are unavailable
// to the reviewer role at the protocol layer and refused by the sandbox too.
var writeTools = []string{ToolEdit, ToolWrite, ToolDelete, ToolPublishPR, ToolSyncBase}

// ErrPolicyDenied reports a tool call rejected by the role matrix or by a
// read-only tool policy.
var ErrPolicyDenied = errors.New("agent: tool call denied by policy")

// PolicyDenyError reports which tool call was denied and why. The loop counts
// every occurrence in the policy deny counter.
type PolicyDenyError struct {
	// Tool is the denied tool name.
	Tool string
	// Reason is the short human readable denial cause.
	Reason string
}

// Error implements the error interface.
func (e *PolicyDenyError) Error() string {
	return fmt.Sprintf("agent: %s denied: %s", e.Tool, e.Reason)
}

// Unwrap exposes ErrPolicyDenied to errors.Is.
func (e *PolicyDenyError) Unwrap() error { return ErrPolicyDenied }

// Call is one tool invocation handed to a handler.
type Call struct {
	// Name is the tool name.
	Name string
	// Args is the raw JSON arguments the model produced.
	Args json.RawMessage
}

// Result is the outcome of one tool call as handed back to the model. A tool
// level failure sets IsError so the model can recover; policy denials and
// internal failures are returned as errors instead.
type Result struct {
	// Text is the content shown to the model.
	Text string
	// IsError marks a tool level failure.
	IsError bool
	// ModifiedFiles lists the workspace paths the call changed.
	ModifiedFiles []string
}

// Handler executes one tool call.
type Handler func(ctx context.Context, call Call) (Result, error)

// Tool binds a model facing definition to its handler and governance metadata.
type Tool struct {
	// Name is the unique tool name.
	Name string
	// Description tells the model when to use the tool.
	Description string
	// Parameters is the JSON Schema of the arguments.
	Parameters json.RawMessage
	// ReadOnly marks a tool that cannot change repository state.
	ReadOnly bool
	// Source is SourceCore or "mcp:<server>".
	Source  string
	handler Handler
}

// ToolInfo is the catalog entry CodeMode scripts search over.
type ToolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	ReadOnly    bool   `json:"readOnly"`
	Source      string `json:"source"`
}

// RoleTools returns the core tool names of a role in registration order. MCP
// tools are added on top of this matrix when their server is bridged.
func RoleTools(role protocol.SubagentRole) []string {
	if role == protocol.RoleReviewer {
		return []string{ToolRead, ToolGrep, ToolGlob, ToolRunPreset, ToolCodemode, ToolSubmitReview}
	}
	return []string{ToolRead, ToolGrep, ToolGlob, ToolEdit, ToolWrite, ToolDelete, ToolRunPreset, ToolCodemode, ToolPublishPR, ToolSyncBase}
}

// coreToolVerdict resolves one core tool name against the role matrix. The
// second return value is false for names that are not core tools, which are
// then judged by their registration metadata instead.
func coreToolVerdict(role protocol.SubagentRole, name string) (allowed bool, reason string, known bool) {
	if slices.Contains(RoleTools(role), name) {
		return true, "", true
	}
	if role == protocol.RoleReviewer {
		if slices.Contains(writeTools, name) {
			return false, "the reviewer role is read-only", true
		}
		return false, "", false
	}
	if name == ToolSubmitReview {
		return false, "only a reviewer may submit a review", true
	}
	return false, "", false
}

// Registry holds the tools of one session and enforces the role matrix.
type Registry struct {
	mu    sync.RWMutex
	role  protocol.SubagentRole
	tools map[string]*Tool
	order []string
	// gate, when set, may refuse a tool the role allows. It is set while the
	// session is built and never changes afterwards.
	gate func(tool *Tool) error
}

// newRegistry builds an empty registry for role.
func newRegistry(role protocol.SubagentRole) *Registry {
	return &Registry{role: role, tools: make(map[string]*Tool)}
}

// register adds tool to the registry. Duplicate names are rejected so a
// bridged MCP tool can never shadow a core tool.
func (r *Registry) register(tool *Tool) error {
	if tool == nil {
		return fmt.Errorf("%w: tool must not be nil", ErrInvalidConfig)
	}
	name := strings.TrimSpace(tool.Name)
	if name == "" {
		return fmt.Errorf("%w: tool name is required", ErrInvalidConfig)
	}
	if tool.handler == nil {
		return fmt.Errorf("%w: tool %q has no handler", ErrInvalidConfig, name)
	}
	if strings.TrimSpace(tool.Source) == "" {
		tool.Source = SourceCore
	}
	tool.Name = name

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[name]; exists {
		return fmt.Errorf("%w: tool %q is already registered", ErrInvalidConfig, name)
	}
	r.tools[name] = tool
	r.order = append(r.order, name)
	return nil
}

// Tool returns the registered tool called name.
func (r *Registry) Tool(name string) (*Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	tool, ok := r.tools[name]
	return tool, ok
}

// Names returns the registered tool names in registration order.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string(nil), r.order...)
}

// Defs returns the model facing tool definitions sorted by name, so the prompt
// prefix is identical no matter in which order tools were registered.
func (r *Registry) Defs() []llm.ToolDef {
	r.mu.RLock()
	defs := make([]llm.ToolDef, 0, len(r.order))
	for _, name := range r.order {
		tool := r.tools[name]
		defs = append(defs, llm.ToolDef{
			Name:        tool.Name,
			Description: tool.Description,
			Parameters:  tool.Parameters,
		})
	}
	r.mu.RUnlock()
	sort.Slice(defs, func(i, j int) bool { return defs[i].Name < defs[j].Name })
	return defs
}

// Catalog returns the searchable description of every registered tool.
func (r *Registry) Catalog() []ToolInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	infos := make([]ToolInfo, 0, len(r.order))
	for _, name := range r.order {
		tool := r.tools[name]
		infos = append(infos, ToolInfo{
			Name:        tool.Name,
			Description: tool.Description,
			ReadOnly:    tool.ReadOnly,
			Source:      tool.Source,
		})
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].Name < infos[j].Name })
	return infos
}

// Call runs one tool call under the role matrix. A denied or unknown tool
// returns a *PolicyDenyError so the caller can count it.
func (r *Registry) Call(ctx context.Context, name string, args json.RawMessage) (Result, error) {
	r.mu.RLock()
	role := r.role
	tool, registered := r.tools[name]
	r.mu.RUnlock()

	if allowed, reason, known := coreToolVerdict(role, name); known && !allowed {
		return Result{}, &PolicyDenyError{Tool: name, Reason: reason}
	}
	if !registered {
		return Result{}, &PolicyDenyError{Tool: name, Reason: "unknown tool"}
	}
	if role == protocol.RoleReviewer && !tool.ReadOnly {
		return Result{}, &PolicyDenyError{Tool: name, Reason: "the reviewer role is read-only"}
	}
	if r.gate != nil {
		if err := r.gate(tool); err != nil {
			return Result{}, err
		}
	}
	return tool.handler(ctx, Call{Name: name, Args: args})
}
