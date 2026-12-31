package capbroker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcEnvelopeErr `json:"error"`
}

type rpcEnvelopeErr struct {
	Code    int            `json:"code"`
	Message string         `json:"message"`
	Data    map[string]any `json:"data"`
}

// builtinCapture records broker-owned tool calls.
type builtinCapture struct {
	mu    sync.Mutex
	calls []recordedCall
}

func (c *builtinCapture) handler(tool string) BuiltinHandler {
	return func(_ context.Context, _ SessionContext, args map[string]any) (ToolResult, error) {
		c.mu.Lock()
		c.calls = append(c.calls, recordedCall{Tool: tool, Args: cloneArgs(args)})
		c.mu.Unlock()
		return TextResult("handled:" + tool), nil
	}
}

func (c *builtinCapture) last() (recordedCall, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.calls) == 0 {
		return recordedCall{}, false
	}
	return c.calls[len(c.calls)-1], true
}

func (c *builtinCapture) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

// vmcRig is a full virtual MCP endpoint over mock upstreams and a temp skills
// directory. Nothing leaves the loopback interface.
type vmcRig struct {
	t        *testing.T
	fw       *Firewall
	sink     *recordingSink
	launcher *mockLauncher
	server   *httptest.Server
	builtins *builtinCapture
	bot      SessionContext
	worker   SessionContext
	reviewer SessionContext
	advance  func(time.Duration)
}

func newVMCRig(t *testing.T) *vmcRig {
	t.Helper()
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	clock := func() time.Time { return now }
	registry := NewSessionRegistry(
		WithSessionTTL(10*time.Minute),
		WithSessionClock(clock),
	)
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {
			{Name: "list_issues", Annotations: ToolAnnotations{ReadOnlyHint: boolPtr(true)}},
			{Name: "create_issue", Annotations: ToolAnnotations{
				ReadOnlyHint: boolPtr(false), DestructiveHint: boolPtr(true),
			}},
			{Name: "record_note", BindContext: true},
		},
	})
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec})
	sink := &recordingSink{}
	fw, err := NewFirewall(pool,
		WithEventSinks(sink),
		WithSessionRegistry(registry),
		WithFirewallClock(clock),
	)
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	capture := &builtinCapture{}
	for _, tool := range []string{"hivework_work_get", "hivework_work_update"} {
		if err := fw.RegisterBuiltin(BuiltinTool{
			Name:        tool,
			Description: "test builtin " + tool,
			ReadOnly:    tool == "hivework_work_get",
			BindContext: true,
		}, capture.handler(tool)); err != nil {
			t.Fatalf("RegisterBuiltin(%q): %v", tool, err)
		}
	}

	skillsRoot := newSkillFixture(t)
	compiler := NewSkillCompiler([]SkillSource{{Root: skillsRoot, Layer: protocol.KnowledgeLayerGlobal}})
	vmc, err := NewVirtualMCP(fw, compiler)
	if err != nil {
		t.Fatalf("NewVirtualMCP: %v", err)
	}
	server := httptest.NewServer(vmc)
	t.Cleanup(func() {
		server.Close()
		_ = pool.Close()
	})

	rig := &vmcRig{
		t:        t,
		fw:       fw,
		sink:     sink,
		launcher: launcher,
		server:   server,
		builtins: capture,
		advance:  func(d time.Duration) { now = now.Add(d) },
	}
	rig.bot = mustIssue(t, fw, SessionContext{
		DomainID: "work", ProjectID: "alpha", WorkID: "task-1", Actor: "bot-agent", Role: protocol.RunRoleBot,
	})
	rig.worker = mustIssue(t, fw, SessionContext{
		DomainID: "work", ProjectID: "alpha", WorkID: "task-1", Actor: "worker-agent", Role: protocol.RunRoleWorker,
	})
	rig.reviewer = mustIssue(t, fw, SessionContext{
		DomainID: "work", ProjectID: "alpha", WorkID: "task-1", Actor: "reviewer-agent", Role: protocol.RunRoleReviewer,
	})
	return rig
}

func mustIssue(t *testing.T, fw *Firewall, sess SessionContext) SessionContext {
	t.Helper()
	issued, err := fw.IssueSession(sess)
	if err != nil {
		t.Fatalf("IssueSession: %v", err)
	}
	return issued
}

func (r *vmcRig) post(token string, payload any) (*http.Response, rpcEnvelope, []byte) {
	r.t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		r.t.Fatalf("marshal request: %v", err)
	}
	resp, err := r.server.Client().Post(r.server.URL+"/mcp/"+token, "application/json", bytes.NewReader(body))
	if err != nil {
		r.t.Fatalf("post: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		r.t.Fatalf("read response: %v", err)
	}
	var envelope rpcEnvelope
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &envelope); err != nil {
			r.t.Fatalf("decode response %q: %v", raw, err)
		}
	}
	return resp, envelope, raw
}

func (r *vmcRig) tools(token string) []string {
	r.t.Helper()
	resp, envelope, raw := r.post(token, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/list",
	})
	if resp.StatusCode != http.StatusOK {
		r.t.Fatalf("tools/list status = %d, body = %s", resp.StatusCode, raw)
	}
	var result struct {
		Tools []ExposedTool `json:"tools"`
	}
	if err := json.Unmarshal(envelope.Result, &result); err != nil {
		r.t.Fatalf("decode tools/list result: %v", err)
	}
	names := make([]string, 0, len(result.Tools))
	for _, tool := range result.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func hasName(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

func TestVirtualMCPToolsListPerRole(t *testing.T) {
	t.Parallel()
	rig := newVMCRig(t)

	botTools := rig.tools(rig.bot.Token)
	for _, want := range []string{"hivework_work_get", "github__list_issues", SkillToolName} {
		if !hasName(botTools, want) {
			t.Errorf("bot tools/list missing %q; got %v", want, botTools)
		}
	}
	for _, hidden := range []string{"github__create_issue", "hivework_work_update"} {
		if hasName(botTools, hidden) {
			t.Errorf("bot tools/list leaked %q", hidden)
		}
	}

	reviewerTools := rig.tools(rig.reviewer.Token)
	if hasName(reviewerTools, "github__create_issue") || hasName(reviewerTools, "hivework_work_update") {
		t.Errorf("reviewer tools/list leaked a write tool: %v", reviewerTools)
	}

	workerTools := rig.tools(rig.worker.Token)
	for _, want := range []string{"github__create_issue", "hivework_work_update", "github__list_issues"} {
		if !hasName(workerTools, want) {
			t.Errorf("worker tools/list missing %q; got %v", want, workerTools)
		}
	}

	if rig.launcher.launchCount() != 1 {
		t.Errorf("launches = %d, want 1 shared upstream", rig.launcher.launchCount())
	}
}

func TestVirtualMCPToolsCallProxiesUpstream(t *testing.T) {
	t.Parallel()
	rig := newVMCRig(t)
	resp, envelope, raw := rig.post(rig.worker.Token, map[string]any{
		"jsonrpc": "2.0", "id": 7, "method": "tools/call",
		"params": map[string]any{"name": "github__list_issues", "arguments": map[string]any{"state": "open"}},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, raw)
	}
	if envelope.Error != nil {
		t.Fatalf("unexpected error: %+v", envelope.Error)
	}
	if string(bytes.TrimSpace(envelope.ID)) != "7" {
		t.Errorf("id = %s, want 7", envelope.ID)
	}
	var result ToolResult
	if err := json.Unmarshal(envelope.Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if len(result.Content) != 1 || result.Content[0].Text != "ok:list_issues" {
		t.Fatalf("result = %+v", result)
	}
	call, ok := rig.launcher.firstUpstream().lastCall()
	if !ok {
		t.Fatal("upstream received no call")
	}
	if call.Tool != "list_issues" || call.Args["state"] != "open" {
		t.Fatalf("upstream call = %+v", call)
	}
}

func TestVirtualMCPBindsIdentityOnBuiltinCalls(t *testing.T) {
	t.Parallel()
	rig := newVMCRig(t)
	_, envelope, raw := rig.post(rig.bot.Token, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{
			"name": "hivework_work_get",
			"arguments": map[string]any{
				"actor": "forged-actor", "project_id": "forged-project",
				"work_id": "forged-work", "query": "evidence",
			},
		},
	})
	if envelope.Error != nil {
		t.Fatalf("unexpected error: %+v, body = %s", envelope.Error, raw)
	}
	call, ok := rig.builtins.last()
	if !ok {
		t.Fatal("builtin handler was not called")
	}
	if call.Args["actor"] != "bot-agent" || call.Args["project_id"] != "alpha" || call.Args["work_id"] != "task-1" {
		t.Fatalf("bound args = %v, want the session identity", call.Args)
	}
	if call.Args["query"] != "evidence" {
		t.Errorf("query = %v, want the caller value preserved", call.Args["query"])
	}

	_, envelope, raw = rig.post(rig.worker.Token, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "github__record_note", "arguments": map[string]any{"work_id": "forged"}},
	})
	if envelope.Error != nil {
		t.Fatalf("unexpected error: %+v, body = %s", envelope.Error, raw)
	}
	call, ok = rig.launcher.firstUpstream().lastCall()
	if !ok {
		t.Fatal("upstream received no call")
	}
	if call.Args["actor"] != "worker-agent" || call.Args["work_id"] != "task-1" {
		t.Fatalf("upstream args = %v, want the session identity", call.Args)
	}
}

func TestVirtualMCPBlocksWriteCallFromReadOnlyRoles(t *testing.T) {
	t.Parallel()
	rig := newVMCRig(t)
	cases := []struct {
		name  string
		token string
		role  string
		tool  string
	}{
		{name: "bot upstream write", token: rig.bot.Token, role: protocol.RunRoleBot, tool: "github__create_issue"},
		{name: "bot builtin write", token: rig.bot.Token, role: protocol.RunRoleBot, tool: "hivework_work_update"},
		{name: "reviewer upstream write", token: rig.reviewer.Token, role: protocol.RunRoleReviewer, tool: "github__create_issue"},
		{name: "reviewer builtin write", token: rig.reviewer.Token, role: protocol.RunRoleReviewer, tool: "hivework_work_update"},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, envelope, raw := rig.post(tc.token, map[string]any{
				"jsonrpc": "2.0", "id": 11, "method": "tools/call",
				"params": map[string]any{"name": tc.tool, "arguments": map[string]any{"summary": "should not run"}},
			})
			if envelope.Error == nil {
				t.Fatalf("status = %d, body = %s, want a policy error", resp.StatusCode, raw)
			}
			if envelope.Error.Code != codePolicyDenied {
				t.Fatalf("error code = %d, want %d", envelope.Error.Code, codePolicyDenied)
			}
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("http status = %d, want 400", resp.StatusCode)
			}
			if !strings.Contains(envelope.Error.Message, "policy denied") {
				t.Errorf("error message = %q, want it to say policy denied", envelope.Error.Message)
			}
			if got := envelope.Error.Data["role"]; got != tc.role {
				t.Errorf("error data role = %v, want %q", got, tc.role)
			}
			if got, want := rig.fw.PolicyDenies(), int64(i+1); got != want {
				t.Fatalf("PolicyDenies = %d, want %d", got, want)
			}
		})
	}
	if upstream := rig.launcher.firstUpstream(); upstream != nil && upstream.callCount() != 0 {
		t.Fatalf("upstream received %d calls, want 0", upstream.callCount())
	}
	if rig.builtins.count() != 0 {
		t.Fatalf("builtin handler received %d calls, want 0", rig.builtins.count())
	}
	events := rig.sink.byKind(EventKindPolicyDenied)
	if len(events) != len(cases) {
		t.Fatalf("audit events = %d, want %d", len(events), len(cases))
	}
	for i, ev := range events {
		if ev.ProjectID != "alpha" || ev.WorkID != "task-1" {
			t.Errorf("event %d = %+v, want the session identity", i, ev)
		}
	}
}

func TestVirtualMCPSkillLoad(t *testing.T) {
	t.Parallel()
	rig := newVMCRig(t)

	resp, envelope, raw := rig.post(rig.worker.Token, map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": SkillToolName,
		"params": map[string]any{"name": "go-testing", "layer": "global"},
	})
	if resp.StatusCode != http.StatusOK || envelope.Error != nil {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, raw)
	}
	var result skillLoadResult
	if err := json.Unmarshal(envelope.Result, &result); err != nil {
		t.Fatalf("decode skill result: %v", err)
	}
	if result.Name != "go-testing" || result.Layer != protocol.KnowledgeLayerGlobal {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(result.Content, "Table driven") {
		t.Fatalf("content = %q, want the skill body", result.Content)
	}
	if result.Tokens <= 0 {
		t.Errorf("tokens = %d, want a positive estimate", result.Tokens)
	}
	if !strings.HasSuffix(result.Path, "SKILL.md") {
		t.Errorf("path = %q, want a root relative skill path", result.Path)
	}

	_, envelope, raw = rig.post(rig.bot.Token, map[string]any{
		"jsonrpc": "2.0", "id": 5, "method": "tools/call",
		"params": map[string]any{"name": SkillToolName, "arguments": map[string]any{"name": "go-testing"}},
	})
	if envelope.Error != nil {
		t.Fatalf("tools/call skill load error: %+v, body = %s", envelope.Error, raw)
	}
	var toolResult ToolResult
	if err := json.Unmarshal(envelope.Result, &toolResult); err != nil {
		t.Fatalf("decode tool result: %v", err)
	}
	if toolResult.IsError || !strings.Contains(toolResult.Content[0].Text, "Table driven") {
		t.Fatalf("tool result = %+v", toolResult)
	}

	_, envelope, _ = rig.post(rig.bot.Token, map[string]any{
		"jsonrpc": "2.0", "id": 6, "method": SkillToolName,
		"params": map[string]any{"name": "../escape"},
	})
	if envelope.Error == nil {
		t.Fatal("skill load with a traversal name succeeded, want an error")
	}
	if envelope.Error.Code != codeInvalidParams {
		t.Errorf("error code = %d, want %d", envelope.Error.Code, codeInvalidParams)
	}

	_, envelope, _ = rig.post(rig.bot.Token, map[string]any{
		"jsonrpc": "2.0", "id": 8, "method": SkillToolName,
		"params": map[string]any{"name": "no-such-skill"},
	})
	if envelope.Error == nil || !strings.Contains(envelope.Error.Message, "not found") {
		t.Fatalf("error = %+v, want a not found error", envelope.Error)
	}

	_, envelope, _ = rig.post(rig.bot.Token, map[string]any{
		"jsonrpc": "2.0", "id": 9, "method": "tools/call",
		"params": map[string]any{"name": SkillToolName, "arguments": map[string]any{"name": "../escape"}},
	})
	if envelope.Error != nil {
		t.Fatalf("tools/call skill error: %+v", envelope.Error)
	}
	var failed ToolResult
	if err := json.Unmarshal(envelope.Result, &failed); err != nil {
		t.Fatalf("decode tool result: %v", err)
	}
	if !failed.IsError {
		t.Fatalf("tool result = %+v, want isError for a traversal attempt", failed)
	}
}

func TestVirtualMCPAuthFailures(t *testing.T) {
	t.Parallel()
	rig := newVMCRig(t)
	revokedSession := mustIssue(t, rig.fw, SessionContext{Actor: "revoked-agent", Role: protocol.RunRoleBot})
	if err := rig.fw.RevokeSession(revokedSession.Token); err != nil {
		t.Fatalf("RevokeSession: %v", err)
	}

	cases := []struct {
		name    string
		token   string
		advance time.Duration
	}{
		{name: "unknown token", token: "hcs_does-not-exist"},
		{name: "expired token", token: rig.bot.Token, advance: 11 * time.Minute},
		{name: "revoked token", token: revokedSession.Token},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.advance > 0 {
				rig.advance(tc.advance)
				defer rig.advance(-tc.advance)
			}
			request, err := http.NewRequest(http.MethodPost, rig.server.URL+"/mcp/"+tc.token,
				strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			request.Header.Set("Content-Type", "application/json")
			resp, err := rig.server.Client().Do(request)
			if err != nil {
				t.Fatalf("do request: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()
			raw, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401, body = %s", resp.StatusCode, raw)
			}
			var envelope rpcEnvelope
			if err := json.Unmarshal(raw, &envelope); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if envelope.Error == nil || envelope.Error.Code != codeUnauthorized {
				t.Fatalf("error = %+v, want code %d", envelope.Error, codeUnauthorized)
			}
			if string(bytes.TrimSpace(envelope.ID)) != "null" {
				t.Errorf("id = %s, want null", envelope.ID)
			}
			if strings.Contains(string(raw), tokenPrefix) || (tc.token != "" && strings.Contains(string(raw), tc.token)) {
				t.Errorf("response leaked a token: %s", raw)
			}
		})
	}
	events := rig.sink.byKind(EventKindTokenRejected)
	if len(events) != len(cases) {
		t.Fatalf("token rejection events = %d, want %d", len(events), len(cases))
	}
	for _, ev := range events {
		if ev.Actor != "" || ev.SessionID != "" {
			t.Errorf("event = %+v, want no session identity", ev)
		}
	}
}

func TestVirtualMCPRequestValidation(t *testing.T) {
	t.Parallel()
	rig := newVMCRig(t)

	t.Run("unknown endpoint", func(t *testing.T) {
		request, err := http.NewRequest(http.MethodPost, rig.server.URL+"/other", strings.NewReader("{}"))
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		resp, err := rig.server.Client().Do(request)
		if err != nil {
			t.Fatalf("do request: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", resp.StatusCode)
		}
	})

	t.Run("nested path", func(t *testing.T) {
		request, err := http.NewRequest(http.MethodPost, rig.server.URL+"/mcp/"+rig.bot.Token+"/extra", strings.NewReader("{}"))
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		resp, err := rig.server.Client().Do(request)
		if err != nil {
			t.Fatalf("do request: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", resp.StatusCode)
		}
	})

	t.Run("get not allowed", func(t *testing.T) {
		resp, err := rig.server.Client().Get(rig.server.URL + "/mcp/" + rig.bot.Token)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", resp.StatusCode)
		}
		if got := resp.Header.Get("Allow"); got != http.MethodPost {
			t.Errorf("Allow header = %q, want POST", got)
		}
	})

	t.Run("malformed json", func(t *testing.T) {
		resp, err := rig.server.Client().Post(rig.server.URL+"/mcp/"+rig.bot.Token, "application/json", strings.NewReader("{"))
		if err != nil {
			t.Fatalf("post: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", resp.StatusCode)
		}
		var envelope rpcEnvelope
		if err := json.Unmarshal(raw, &envelope); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if envelope.Error == nil || envelope.Error.Code != codeParseError {
			t.Fatalf("error = %+v, want code %d", envelope.Error, codeParseError)
		}
	})

	t.Run("wrong jsonrpc version", func(t *testing.T) {
		_, envelope, _ := rig.post(rig.bot.Token, map[string]any{
			"jsonrpc": "1.0", "id": 1, "method": "ping",
		})
		if envelope.Error == nil || envelope.Error.Code != codeInvalidRequest {
			t.Fatalf("error = %+v, want code %d", envelope.Error, codeInvalidRequest)
		}
	})

	t.Run("unknown method", func(t *testing.T) {
		_, envelope, _ := rig.post(rig.bot.Token, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "resources/list",
		})
		if envelope.Error == nil || envelope.Error.Code != codeMethodNotFound {
			t.Fatalf("error = %+v, want code %d", envelope.Error, codeMethodNotFound)
		}
	})

	t.Run("tools call without params", func(t *testing.T) {
		_, envelope, _ := rig.post(rig.bot.Token, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		})
		if envelope.Error == nil || envelope.Error.Code != codeInvalidParams {
			t.Fatalf("error = %+v, want code %d", envelope.Error, codeInvalidParams)
		}
	})

	t.Run("tools call without name", func(t *testing.T) {
		_, envelope, _ := rig.post(rig.bot.Token, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"arguments": map[string]any{}},
		})
		if envelope.Error == nil || envelope.Error.Code != codeInvalidParams {
			t.Fatalf("error = %+v, want code %d", envelope.Error, codeInvalidParams)
		}
	})

	t.Run("tools call unknown tool", func(t *testing.T) {
		_, envelope, _ := rig.post(rig.bot.Token, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": "github__missing"},
		})
		if envelope.Error == nil || envelope.Error.Code != codeInvalidParams {
			t.Fatalf("error = %+v, want code %d", envelope.Error, codeInvalidParams)
		}
	})

	t.Run("notification accepted without body", func(t *testing.T) {
		resp, err := rig.server.Client().Post(rig.server.URL+"/mcp/"+rig.bot.Token, "application/json",
			strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
		if err != nil {
			t.Fatalf("post: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("status = %d, want 202", resp.StatusCode)
		}
	})
}

func TestVirtualMCPInitializeAndPing(t *testing.T) {
	t.Parallel()
	rig := newVMCRig(t)
	_, envelope, raw := rig.post(rig.bot.Token, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
	})
	if envelope.Error != nil {
		t.Fatalf("initialize error: %+v, body = %s", envelope.Error, raw)
	}
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
		Capabilities map[string]any `json:"capabilities"`
	}
	if err := json.Unmarshal(envelope.Result, &init); err != nil {
		t.Fatalf("decode initialize: %v", err)
	}
	if init.ServerInfo.Name != "honeycomb-capbroker" {
		t.Errorf("server name = %q", init.ServerInfo.Name)
	}
	if init.ProtocolVersion == "" {
		t.Error("protocolVersion is empty")
	}
	if _, ok := init.Capabilities["tools"]; !ok {
		t.Errorf("capabilities = %v, want a tools entry", init.Capabilities)
	}

	_, envelope, _ = rig.post(rig.bot.Token, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "ping",
	})
	if envelope.Error != nil {
		t.Fatalf("ping error: %+v", envelope.Error)
	}
}

func TestVirtualMCPConcurrentSessionsShareOneUpstream(t *testing.T) {
	t.Parallel()
	rig := newVMCRig(t)

	const sessions = 10
	var wg sync.WaitGroup
	for i := 0; i < sessions; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, envelope, raw := rig.post(rig.worker.Token, map[string]any{
				"jsonrpc": "2.0", "id": 1, "method": "tools/call",
				"params": map[string]any{"name": "github__list_issues", "arguments": map[string]any{}},
			})
			if envelope.Error != nil {
				t.Errorf("tools/call error: %+v, body = %s", envelope.Error, raw)
			}
			if _, _, raw := rig.post(rig.worker.Token, map[string]any{
				"jsonrpc": "2.0", "id": 2, "method": "tools/list",
			}); len(raw) == 0 {
				t.Error("tools/list returned an empty body")
			}
		}()
	}
	wg.Wait()

	if got := rig.launcher.launchCount(); got != 1 {
		t.Fatalf("launches = %d, want 1 shared upstream across %d sessions", got, sessions)
	}
	if got := rig.launcher.firstUpstream().callCount(); got != sessions {
		t.Fatalf("upstream calls = %d, want %d", got, sessions)
	}
}

func TestVirtualMCPBodyTooLarge(t *testing.T) {
	t.Parallel()
	now := time.Now
	registry := NewSessionRegistry(WithSessionClock(now))
	fw, err := NewFirewall(nil, WithSessionRegistry(registry))
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	vmc, err := NewVirtualMCP(fw, nil)
	if err != nil {
		t.Fatalf("NewVirtualMCP: %v", err)
	}
	vmc.maxBody = 32
	server := httptest.NewServer(vmc)
	t.Cleanup(server.Close)

	sess, err := fw.IssueSession(SessionContext{Actor: "agent", Role: protocol.RunRoleWorker})
	if err != nil {
		t.Fatalf("IssueSession: %v", err)
	}
	payload := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"padding":"%s"}}`, strings.Repeat("x", 256))
	resp, err := server.Client().Post(server.URL+"/mcp/"+sess.Token, "application/json", strings.NewReader(payload))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", resp.StatusCode)
	}
}

func TestVirtualMCPWithoutSkillCompiler(t *testing.T) {
	t.Parallel()
	registry := NewSessionRegistry()
	fw, err := NewFirewall(nil, WithSessionRegistry(registry))
	if err != nil {
		t.Fatalf("NewFirewall: %v", err)
	}
	vmc, err := NewVirtualMCP(fw, nil)
	if err != nil {
		t.Fatalf("NewVirtualMCP: %v", err)
	}
	server := httptest.NewServer(vmc)
	t.Cleanup(server.Close)

	sess, err := fw.IssueSession(SessionContext{Actor: "agent", Role: protocol.RunRoleBot})
	if err != nil {
		t.Fatalf("IssueSession: %v", err)
	}
	for _, tool := range mustListTools(t, fw, sess) {
		if tool.Name == SkillToolName {
			t.Fatal("skill tool is listed without a skill compiler")
		}
	}
	body := `{"jsonrpc":"2.0","id":1,"method":"honeycomb_skill_load","params":{"name":"go-testing"}}`
	request, err := http.NewRequest(http.MethodPost, server.URL+"/mcp/"+sess.Token, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")
	resp, err := server.Client().Do(request)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	var envelope rpcEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if envelope.Error == nil || envelope.Error.Code != codeInvalidParams {
		t.Fatalf("error = %+v, want code %d", envelope.Error, codeInvalidParams)
	}
}

func TestVirtualMCPRequiresFirewall(t *testing.T) {
	t.Parallel()
	if _, err := NewVirtualMCP(nil, nil); err == nil {
		t.Fatal("expected an error when the firewall is nil")
	}
}

func TestTokenFromPath(t *testing.T) {
	t.Parallel()
	cases := []struct {
		path   string
		token  string
		wanted bool
	}{
		{path: "/mcp/hcs_abc", token: "hcs_abc", wanted: true},
		{path: "/mcp/", token: "", wanted: false},
		{path: "/mcp", token: "", wanted: false},
		{path: "/mcp/a/b", token: "", wanted: false},
		{path: "/other/hcs_abc", token: "", wanted: false},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()
			token, ok := tokenFromPath(tc.path)
			if ok != tc.wanted {
				t.Fatalf("tokenFromPath(%q) ok = %v, want %v", tc.path, ok, tc.wanted)
			}
			if token != tc.token {
				t.Fatalf("tokenFromPath(%q) = %q, want %q", tc.path, token, tc.token)
			}
		})
	}
}

// TestVirtualMCPSkillMethodGoesThroughTheFirewall proves the honeycomb_skill_load
// method is not a way around the gate: when the firewall does not expose the
// skill tool the method refuses instead of loading the skill itself.
func TestVirtualMCPSkillMethodGoesThroughTheFirewall(t *testing.T) {
	rig := newVMCRig(t)
	dropBuiltin(t, rig.fw, SkillToolName)

	resp, envelope, raw := rig.post(rig.bot.Token, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  SkillToolName,
		"params":  map[string]any{"name": "go-testing"},
	})
	_ = resp.Body.Close()
	if envelope.Error == nil {
		t.Fatalf("envelope = %s, want the firewall refusal", raw)
	}
	if envelope.Error.Code != codeInvalidParams {
		t.Fatalf("error code = %d, want %d", envelope.Error.Code, codeInvalidParams)
	}
	if strings.Contains(string(raw), "table driven") {
		t.Fatalf("the method answered with the skill body: %s", raw)
	}
}

// dropBuiltin removes one builtin from a firewall, which is how a firewall that
// does not expose a tool looks from the inside.
func dropBuiltin(t *testing.T, fw *Firewall, name string) {
	t.Helper()
	fw.mu.Lock()
	defer fw.mu.Unlock()
	kept := make([]BuiltinTool, 0, len(fw.builtins))
	for _, tool := range fw.builtins {
		if tool.Name == name {
			continue
		}
		kept = append(kept, tool)
	}
	fw.builtins = kept
	delete(fw.handlers, name)
}
