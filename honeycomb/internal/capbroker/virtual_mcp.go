package capbroker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/genui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// JSON-RPC 2.0 error codes used by the virtual MCP endpoint.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
	codeUnauthorized   = -32001
	codePolicyDenied   = -32003
)

// SkillToolName is the broker-owned tool that loads a skill body on demand.
const SkillToolName = "honeycomb_skill_load"

// maxRequestBody caps the size of one JSON-RPC request body.
const maxRequestBody = 1 << 20

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// VirtualMCP serves one per-session MCP endpoint over HTTP. Every request is
// authenticated by its session token and filtered by the firewall, so the
// endpoint is safe to bind to 127.0.0.1 and hand to an agent process.
type VirtualMCP struct {
	fw       *Firewall
	compiler *SkillCompiler
	genui    *genui.Runtime
	hiveWork *HiveWorkAdapter
	maxBody  int64
}

// VirtualMCPOption customizes the virtual MCP endpoint at construction time.
type VirtualMCPOption func(*VirtualMCP)

// WithVirtualMCPGenUI attaches the GenUI runtime that backs the
// honeycomb_ui_render, honeycomb_ui_patch and honeycomb_ui_surface
// presentation tools.
func WithVirtualMCPGenUI(rt *genui.Runtime) VirtualMCPOption {
	return func(v *VirtualMCP) {
		if rt != nil {
			v.genui = rt
		}
	}
}

// WithVirtualMCPHiveWork attaches the HiveWork engine that backs the
// broker-owned hivework_* tools. The endpoint registers the whole adapter
// surface on its firewall, including the two Lead planning tools
// hivework_work_create and hivework_work_ready, so a session reaches real work
// items instead of the broker's stub descriptions. A nil engine is accepted:
// every hivework_* call then fails closed with ErrHiveWorkEngineMissing.
func WithVirtualMCPHiveWork(eng engine.Engine) VirtualMCPOption {
	return func(v *VirtualMCP) {
		v.hiveWork = NewHiveWorkHandlers(eng)
	}
}

// NewVirtualMCP builds the virtual MCP endpoint for a firewall. When a skill
// compiler is supplied the honeycomb_skill_load tool is registered on the
// firewall so sessions can pull skill bodies on demand. The GenUI presentation
// tools are always registered; they answer with a tool error until a runtime is
// attached with WithVirtualMCPGenUI.
func NewVirtualMCP(fw *Firewall, compiler *SkillCompiler, opts ...VirtualMCPOption) (*VirtualMCP, error) {
	if fw == nil {
		return nil, errors.New("capbroker: virtual mcp requires a firewall")
	}
	v := &VirtualMCP{fw: fw, compiler: compiler, maxBody: maxRequestBody}
	for _, opt := range opts {
		if opt != nil {
			opt(v)
		}
	}
	uiTools := &uiToolset{fw: fw, rt: v.genui}
	for _, tool := range uiToolSpecs() {
		if err := fw.RegisterBuiltin(tool, uiTools.handler(tool.Name)); err != nil {
			return nil, err
		}
	}
	// The HiveWork adapter is only installed when a host hands the endpoint an
	// engine, so an endpoint without one keeps the broker's stub hivework_*
	// descriptions and answers every one of them with ErrUnknownTool.
	if v.hiveWork != nil {
		if err := fw.RegisterHiveWorkAdapter(v.hiveWork); err != nil {
			return nil, err
		}
	}
	// Deferred tool exposure is a property of the MCP surface, so the two
	// broker tools that implement it are registered with the endpoint.
	if err := fw.RegisterDeferredTools(); err != nil {
		return nil, err
	}
	if compiler != nil {
		schema := json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"layer":{"type":"string","enum":["global","domain","project"]}},"required":["name"]}`)
		err := fw.RegisterBuiltin(BuiltinTool{
			Name:        SkillToolName,
			Description: "Load the full body of one indexed skill by name.",
			InputSchema: schema,
			ReadOnly:    true,
		}, v.skillLoadTool)
		if err != nil {
			return nil, err
		}
	}
	return v, nil
}

// ServeHTTP implements POST /mcp/{token} JSON-RPC 2.0.
func (v *VirtualMCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, ok := tokenFromPath(r.URL.Path)
	if !ok {
		writeRPCError(w, http.StatusNotFound, nil, codeInvalidRequest, "capbroker: unknown endpoint")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeRPCError(w, http.StatusMethodNotAllowed, nil, codeInvalidRequest, "capbroker: only POST is supported")
		return
	}
	sess, err := v.fw.ValidateToken(token)
	if err != nil {
		v.fw.emitTokenRejected(r.Context(), err)
		writeRPCError(w, http.StatusUnauthorized, nil, codeUnauthorized, err.Error())
		return
	}
	body, err := readBody(r, v.maxBody)
	if err != nil {
		writeRPCError(w, http.StatusRequestEntityTooLarge, nil, codeParseError, "capbroker: "+err.Error())
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeRPCError(w, http.StatusBadRequest, nil, codeParseError, "capbroker: invalid JSON-RPC request: "+err.Error())
		return
	}
	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		writeRPCError(w, http.StatusBadRequest, req.ID, codeInvalidRequest, "capbroker: jsonrpc must be \"2.0\" with a method")
		return
	}
	if isNotification(req.ID) {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusAccepted)
		return
	}
	result, rpcErr := v.dispatch(r.Context(), sess, req)
	if rpcErr != nil {
		writeRPCObject(w, rpcErr.status(), rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr})
		return
	}
	writeRPCObject(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result})
}

// dispatch routes one JSON-RPC request.
func (v *VirtualMCP) dispatch(ctx context.Context, sess SessionContext, req rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion": "2025-06-18",
			"serverInfo": map[string]any{
				"name":    "honeycomb-capbroker",
				"version": protocol.Version,
			},
			"capabilities": map[string]any{
				"tools": map[string]any{"listChanged": false},
			},
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		tools, err := v.fw.ListTools(ctx, sess)
		if err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "capbroker: " + err.Error()}
		}
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		return v.callTool(ctx, sess, req.Params)
	case SkillToolName:
		return v.skillLoadMethod(ctx, sess, req.Params)
	default:
		return nil, &rpcError{
			Code:    codeMethodNotFound,
			Message: fmt.Sprintf("capbroker: unknown method %q", req.Method),
		}
	}
}

func (v *VirtualMCP) callTool(ctx context.Context, sess SessionContext, raw json.RawMessage) (any, *rpcError) {
	var params struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, &rpcError{Code: codeInvalidParams, Message: "capbroker: tools/call requires params"}
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: "capbroker: invalid tools/call params: " + err.Error()}
	}
	if strings.TrimSpace(params.Name) == "" {
		return nil, &rpcError{Code: codeInvalidParams, Message: "capbroker: tools/call requires a tool name"}
	}
	result, err := v.fw.CallTool(ctx, sess, params.Name, params.Arguments)
	if err != nil {
		return nil, errorToRPCError(err)
	}
	return result, nil
}

// errorToRPCError maps a firewall or pool error onto a JSON-RPC error.
func errorToRPCError(err error) *rpcError {
	var policyErr *PolicyError
	if errors.As(err, &policyErr) {
		return &rpcError{
			Code:    codePolicyDenied,
			Message: policyErr.Error(),
			Data: map[string]any{
				"tool":   policyErr.Tool,
				"server": policyErr.Server,
				"role":   policyErr.Role,
				"reason": policyErr.Reason,
			},
		}
	}
	switch {
	case errors.Is(err, ErrPolicyDenied):
		return &rpcError{Code: codePolicyDenied, Message: err.Error()}
	case errors.Is(err, ErrUnknownTool):
		return &rpcError{Code: codeInvalidParams, Message: err.Error()}
	default:
		return &rpcError{Code: codeInternalError, Message: err.Error()}
	}
}

// skillLoadMethod implements the honeycomb_skill_load JSON-RPC method. It is not
// a way around the firewall: the call goes through the same gate as tools/call,
// so the session is validated, the role and exposure rules of the firewall
// decide whether the skill may be loaded and a refusal is audited. It answers
// with the structured skill record the method has always answered with.
func (v *VirtualMCP) skillLoadMethod(ctx context.Context, sess SessionContext, raw json.RawMessage) (any, *rpcError) {
	var params struct {
		Name  string `json:"name"`
		Layer string `json:"layer"`
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, &rpcError{Code: codeInvalidParams, Message: "capbroker: honeycomb_skill_load requires params"}
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: "capbroker: invalid skill params: " + err.Error()}
	}
	gated, err := v.fw.CallTool(ctx, sess, SkillToolName, map[string]any{"name": params.Name, "layer": params.Layer})
	if err != nil {
		return nil, errorToRPCError(err)
	}
	if gated.IsError {
		return nil, &rpcError{Code: codeInvalidParams, Message: toolResultText(gated)}
	}
	// The gate answered with the body the tool hands a model. The method answers
	// with the structured record of the same skill, so the lookup is repeated
	// after the firewall allowed it.
	result, err := v.loadSkill(params.Name, params.Layer)
	if err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: err.Error()}
	}
	return result, nil
}

// toolResultText is the text of a tool result, one content block per line.
func toolResultText(result ToolResult) string {
	parts := make([]string, 0, len(result.Content))
	for _, block := range result.Content {
		if block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// skillLoadTool implements honeycomb_skill_load when it is invoked through
// tools/call.
func (v *VirtualMCP) skillLoadTool(_ context.Context, _ SessionContext, args map[string]any) (ToolResult, error) {
	name, _ := args["name"].(string)
	layer, _ := args["layer"].(string)
	result, err := v.loadSkill(name, layer)
	if err != nil {
		return ErrorResult(err.Error()), nil
	}
	return TextResult(result.Content), nil
}

// skillLoadResult is the structured answer of the honeycomb_skill_load method.
type skillLoadResult struct {
	Name    string                  `json:"name"`
	Layer   protocol.KnowledgeLayer `json:"layer"`
	Path    string                  `json:"path"`
	Tokens  int64                   `json:"tokens"`
	Content string                  `json:"content"`
}

func (v *VirtualMCP) loadSkill(name, layer string) (skillLoadResult, error) {
	if v.compiler == nil {
		return skillLoadResult{}, errors.New("capbroker: skill compiler is not configured")
	}
	requested := protocol.KnowledgeLayer(strings.TrimSpace(layer))
	skill, err := v.compiler.locate(name, requested)
	if err != nil {
		return skillLoadResult{}, err
	}
	content, err := v.compiler.loadLocated(skill)
	if err != nil {
		return skillLoadResult{}, err
	}
	return skillLoadResult{
		Name:    skill.manifest.Name,
		Layer:   skill.manifest.Layer,
		Path:    skill.manifest.Path,
		Tokens:  skill.manifest.BodyTokens,
		Content: content,
	}, nil
}

// status maps a JSON-RPC error onto an HTTP status code.
func (e *rpcError) status() int {
	switch e.Code {
	case codeUnauthorized:
		return http.StatusUnauthorized
	case codeMethodNotFound:
		return http.StatusNotFound
	case codeInternalError:
		return http.StatusInternalServerError
	default:
		return http.StatusBadRequest
	}
}

func tokenFromPath(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, "/mcp/")
	if !ok {
		return "", false
	}
	if rest == "" || strings.Contains(rest, "/") {
		return "", false
	}
	return rest, true
}

func isNotification(id json.RawMessage) bool {
	trimmed := bytes.TrimSpace(id)
	return len(trimmed) == 0 || string(trimmed) == "null"
}

func readBody(r *http.Request, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read request body: %w", err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("request body exceeds %d bytes", limit)
	}
	return body, nil
}

func writeRPCError(w http.ResponseWriter, status int, id json.RawMessage, code int, message string) {
	if len(bytes.TrimSpace(id)) == 0 {
		id = json.RawMessage("null")
	}
	writeRPCObject(w, status, rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: message},
	})
}

func writeRPCObject(w http.ResponseWriter, status int, resp rpcResponse) {
	payload, err := json.Marshal(resp)
	if err != nil {
		http.Error(w, "capbroker: failed to encode response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}
