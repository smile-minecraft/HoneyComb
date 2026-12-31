package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testEnv bundles an engine and a server over a temporary database.
type testEnv struct {
	t       *testing.T
	ctx     context.Context
	engine  engine.Engine
	server  *Server
	domain  engine.Domain
	project engine.Project
}

// newTestEnv opens an engine, registers one domain and project, and wires a
// server on top of it.
func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	open, err := engine.Open(ctx, filepath.Join(t.TempDir(), "hivework.db"))
	if err != nil {
		t.Fatalf("engine.Open() = %v", err)
	}
	t.Cleanup(func() { _ = open.Close() })

	domain, err := open.EnsureDomain(ctx, engine.EnsureDomainInput{Slug: "work", Name: "Work"})
	if err != nil {
		t.Fatalf("EnsureDomain() = %v", err)
	}
	project, err := open.RegisterProject(ctx, engine.RegisterProjectInput{
		ProjectID: "proj-alpha",
		DomainID:  domain.ID,
		CommonDir: filepath.Join(t.TempDir(), "repo", ".git"),
		RootPath:  filepath.Join(t.TempDir(), "repo"),
		Name:      "alpha",
	})
	if err != nil {
		t.Fatalf("RegisterProject() = %v", err)
	}
	server, err := New(open)
	if err != nil {
		t.Fatalf("New() = %v", err)
	}
	return &testEnv{t: t, ctx: ctx, engine: open, server: server, domain: domain, project: project}
}

// rawResponse mirrors the JSON-RPC envelope of one server reply.
type rawResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// exchange writes every message to the server and returns the decoded replies.
func (e *testEnv) exchange(messages ...string) []rawResponse {
	e.t.Helper()
	input := strings.Join(messages, "\n") + "\n"
	var out bytes.Buffer
	if err := e.server.Serve(e.ctx, strings.NewReader(input), &out); err != nil {
		e.t.Fatalf("Serve() = %v", err)
	}
	replies := make([]rawResponse, 0, len(messages))
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var reply rawResponse
		if err := json.Unmarshal([]byte(line), &reply); err != nil {
			e.t.Fatalf("decode reply %q: %v", line, err)
		}
		replies = append(replies, reply)
	}
	return replies
}

// call runs one tools/call and returns the decoded structured payload, or the
// error text when the tool reported a failure.
func (e *testEnv) call(name string, arguments map[string]any) (map[string]any, string) {
	e.t.Helper()
	payload := map[string]any{"name": name}
	if arguments != nil {
		payload["arguments"] = arguments
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		e.t.Fatalf("marshal params: %v", err)
	}
	replies := e.exchange(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":` + string(encoded) + "}")
	if len(replies) != 1 {
		e.t.Fatalf("tools/call produced %d replies, want 1", len(replies))
	}
	if replies[0].Error != nil {
		e.t.Fatalf("tools/call %s failed: %+v", name, replies[0].Error)
	}
	var result struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StructuredContent map[string]any `json:"structuredContent"`
		IsError           bool           `json:"isError"`
	}
	if err := json.Unmarshal(replies[0].Result, &result); err != nil {
		e.t.Fatalf("decode tool result: %v", err)
	}
	if len(result.Content) == 0 {
		e.t.Fatalf("tools/call %s returned no content blocks", name)
	}
	if result.IsError {
		return nil, result.Content[0].Text
	}
	if result.StructuredContent == nil {
		e.t.Fatalf("tools/call %s returned no structured content", name)
	}
	return result.StructuredContent, ""
}

func TestServeRejectsMissingStreams(t *testing.T) {
	env := newTestEnv(t)
	if err := env.server.Serve(env.ctx, nil, io.Discard); err == nil {
		t.Fatal("Serve without an input reader must fail")
	}
	if err := env.server.Serve(env.ctx, strings.NewReader(""), nil); err == nil {
		t.Fatal("Serve without an output writer must fail")
	}
}

func TestNewRejectsNilEngine(t *testing.T) {
	if _, err := New(nil); err == nil {
		t.Fatal("New(nil) must fail")
	}
}

func TestInitializeNegotiatesProtocolVersion(t *testing.T) {
	env := newTestEnv(t)
	replies := env.exchange(
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"test","version":"1.0.0"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`,
	)
	if len(replies) != 2 {
		t.Fatalf("initialize produced %d replies, want 2", len(replies))
	}
	var supported struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
		Capabilities struct {
			Tools map[string]any `json:"tools"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(replies[0].Result, &supported); err != nil {
		t.Fatalf("decode initialize result: %v", err)
	}
	if supported.ProtocolVersion != "2025-06-18" {
		t.Fatalf("protocolVersion = %q, want 2025-06-18", supported.ProtocolVersion)
	}
	if supported.ServerInfo.Name != ServerName {
		t.Fatalf("serverInfo.name = %q, want %q", supported.ServerInfo.Name, ServerName)
	}
	if supported.ServerInfo.Version == "" {
		t.Fatal("serverInfo.version is empty")
	}
	if _, ok := supported.Capabilities.Tools["listChanged"]; !ok {
		t.Fatalf("capabilities.tools = %v, want listChanged", supported.Capabilities.Tools)
	}

	var fallback struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(replies[1].Result, &fallback); err != nil {
		t.Fatalf("decode fallback initialize result: %v", err)
	}
	if fallback.ProtocolVersion != DefaultProtocolVersion {
		t.Fatalf("protocolVersion fallback = %q, want %q", fallback.ProtocolVersion, DefaultProtocolVersion)
	}
}

func TestPingAndUnknownMethod(t *testing.T) {
	env := newTestEnv(t)
	replies := env.exchange(
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
	)
	if len(replies) != 2 {
		t.Fatalf("exchange produced %d replies, want 2", len(replies))
	}
	if replies[0].Error != nil {
		t.Fatalf("ping failed: %+v", replies[0].Error)
	}
	if replies[1].Error == nil {
		t.Fatal("unknown method must return an error")
	}
	if replies[1].Error.Code != codeMethodNotFound {
		t.Fatalf("unknown method code = %d, want %d", replies[1].Error.Code, codeMethodNotFound)
	}
}

func TestMalformedMessageReturnsParseError(t *testing.T) {
	env := newTestEnv(t)
	replies := env.exchange("{not json")
	if len(replies) != 1 {
		t.Fatalf("exchange produced %d replies, want 1", len(replies))
	}
	if replies[0].Error == nil || replies[0].Error.Code != codeParseError {
		t.Fatalf("malformed message reply = %+v, want parse error", replies[0])
	}
	if string(replies[0].ID) != "null" {
		t.Fatalf("parse error id = %s, want null", replies[0].ID)
	}
}

func TestToolsListExposesFullyAnnotatedTools(t *testing.T) {
	env := newTestEnv(t)
	replies := env.exchange(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if len(replies) != 1 || replies[0].Error != nil {
		t.Fatalf("tools/list failed: %+v", replies[0])
	}
	var listing struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
			Annotations map[string]any `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(replies[0].Result, &listing); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	if len(listing.Tools) < 21 {
		t.Fatalf("tools/list returned %d tools, want at least 21", len(listing.Tools))
	}

	required := map[string]bool{
		"status": false, "work_create": false, "work_get": false, "work_list": false,
		"work_ready": false, "work_update": false, "work_review": false, "work_complete": false,
		"verify_run": false, "signal_note": false, "signal_list": false, "signal_mark": false,
		"knowledge_search": false, "knowledge_read": false, "knowledge_write": false,
		"knowledge_retire": false, "knowledge_promote": false, "knowledge_history": false,
		"knowledge_revert": false, "transcript_search": false, "transcript_read": false,
		"telemetry_ingest": false, "scorecard": false, "project_register": false,
	}
	hints := []string{"readOnlyHint", "destructiveHint", "idempotentHint", "openWorldHint"}
	readOnly := 0

	for _, spec := range listing.Tools {
		if strings.TrimSpace(spec.Name) == "" {
			t.Fatal("a tool has an empty name")
		}
		if len(strings.TrimSpace(spec.Description)) < 20 {
			t.Fatalf("tool %s has a missing or too short description", spec.Name)
		}
		if spec.InputSchema["type"] != "object" {
			t.Fatalf("tool %s inputSchema.type = %v, want object", spec.Name, spec.InputSchema["type"])
		}
		if _, ok := spec.InputSchema["properties"]; !ok {
			t.Fatalf("tool %s inputSchema has no properties", spec.Name)
		}
		for _, hint := range hints {
			value, ok := spec.Annotations[hint]
			if !ok {
				t.Fatalf("tool %s annotation %s is missing", spec.Name, hint)
			}
			if _, isBool := value.(bool); !isBool {
				t.Fatalf("tool %s annotation %s = %v, want a boolean", spec.Name, hint, value)
			}
		}
		if spec.Annotations["readOnlyHint"] == true {
			readOnly++
		}
		switch spec.Name {
		case "status", "work_get", "knowledge_search":
			if spec.Annotations["readOnlyHint"] != true {
				t.Fatalf("read tool %s is not marked readOnlyHint", spec.Name)
			}
		case "work_create", "knowledge_write":
			if spec.Annotations["readOnlyHint"] != false {
				t.Fatalf("write tool %s is marked readOnlyHint", spec.Name)
			}
		}
		if _, tracked := required[spec.Name]; tracked {
			required[spec.Name] = true
		}
	}
	for name, seen := range required {
		if !seen {
			t.Fatalf("tools/list is missing the tool %q", name)
		}
	}
	if readOnly < 4 {
		t.Fatalf("tools/list exposes %d read-only tools, want at least 4", readOnly)
	}
}

func TestStatusToolReportsTheDatabase(t *testing.T) {
	env := newTestEnv(t)
	if _, err := env.engine.CreateWork(env.ctx, engine.CreateWorkInput{
		ProjectID:  env.project.ID,
		Title:      "Wire the MCP server",
		WorkType:   "feature",
		Objective:  "expose the engine over stdio",
		ScopePaths: []string{"hivework/internal/mcpserver/**"},
		Acceptance: []string{"tools are annotated"},
		Risk:       "medium",
		Actor:      "lead",
	}); err != nil {
		t.Fatalf("CreateWork() = %v", err)
	}

	payload, errText := env.call("status", map[string]any{"projectId": env.project.ID})
	if errText != "" {
		t.Fatalf("status tool failed: %s", errText)
	}
	if payload["totalWork"] != float64(1) {
		t.Fatalf("status.totalWork = %v, want 1", payload["totalWork"])
	}
	domains, ok := payload["domains"].([]any)
	if !ok || len(domains) != 1 {
		t.Fatalf("status.domains = %v, want one domain", payload["domains"])
	}
	projects, ok := payload["projects"].([]any)
	if !ok || len(projects) != 1 {
		t.Fatalf("status.projects = %v, want one project", payload["projects"])
	}
}

func TestWorkToolsRoundTrip(t *testing.T) {
	env := newTestEnv(t)
	created, errText := env.call("work_create", map[string]any{
		"projectId":  env.project.ID,
		"title":      "Annotate every MCP tool",
		"workType":   "feature",
		"objective":  "ship the annotated tool catalog",
		"scopePaths": []string{"hivework/internal/mcpserver/**"},
		"acceptance": []string{"every tool declares four hints"},
		"risk":       "medium",
		"actor":      "lead",
	})
	if errText != "" {
		t.Fatalf("work_create failed: %s", errText)
	}
	workID, _ := created["workId"].(string)
	if workID == "" {
		t.Fatalf("work_create returned %v, want a work id", created)
	}

	detail, errText := env.call("work_get", map[string]any{"workId": workID})
	if errText != "" {
		t.Fatalf("work_get failed: %s", errText)
	}
	work, ok := detail["work"].(map[string]any)
	if !ok {
		t.Fatalf("work_get returned %v, want a work object", detail)
	}
	if work["workId"] != workID {
		t.Fatalf("work_get work = %v, want %s", work["workId"], workID)
	}

	listed, errText := env.call("work_list", map[string]any{"projectId": env.project.ID})
	if errText != "" {
		t.Fatalf("work_list failed: %s", errText)
	}
	if listed["count"] != float64(1) {
		t.Fatalf("work_list count = %v, want 1", listed["count"])
	}

	ready, errText := env.call("work_ready", map[string]any{"projectId": env.project.ID})
	if errText != "" {
		t.Fatalf("work_ready failed: %s", errText)
	}
	items, ok := ready["ready"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("work_ready ready = %v, want one item", ready["ready"])
	}
}

func TestWorkGetReportsUnknownWorkAsToolError(t *testing.T) {
	env := newTestEnv(t)
	payload, errText := env.call("work_get", map[string]any{"workId": "work-does-not-exist"})
	if errText == "" {
		t.Fatalf("work_get returned %v, want a tool error", payload)
	}
	if !strings.Contains(errText, "work-does-not-exist") {
		t.Fatalf("work_get error = %q, want it to name the missing work", errText)
	}
}

func TestUnknownToolIsAProtocolError(t *testing.T) {
	env := newTestEnv(t)
	replies := env.exchange(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"delete_everything","arguments":{}}}`)
	if len(replies) != 1 {
		t.Fatalf("exchange produced %d replies, want 1", len(replies))
	}
	if replies[0].Error == nil {
		t.Fatal("unknown tool must return a protocol error")
	}
	if replies[0].Error.Code != codeInvalidParams {
		t.Fatalf("unknown tool code = %d, want %d", replies[0].Error.Code, codeInvalidParams)
	}
	if !strings.Contains(replies[0].Error.Message, "delete_everything") {
		t.Fatalf("unknown tool message = %q", replies[0].Error.Message)
	}
}

func TestKnowledgeAndSignalToolsRoundTrip(t *testing.T) {
	env := newTestEnv(t)
	written, errText := env.call("knowledge_write", map[string]any{
		"layer":       string(protocol.KnowledgeLayerDomain),
		"domainId":    env.domain.ID,
		"kind":        string(protocol.KnowledgeKindMemory),
		"type":        string(protocol.KnowledgeDecision),
		"title":       "MCP tools carry all four hints",
		"description": "clients rely on the annotations",
		"body":        "Every tool declares readOnly, destructive, idempotent and openWorld.",
		"createdBy":   "lead",
		"updatedBy":   "lead",
	})
	if errText != "" {
		t.Fatalf("knowledge_write failed: %s", errText)
	}
	knowledgeID, _ := written["knowledgeId"].(string)
	if knowledgeID == "" {
		t.Fatalf("knowledge_write returned %v, want a knowledge id", written)
	}

	read, errText := env.call("knowledge_read", map[string]any{"knowledgeId": knowledgeID})
	if errText != "" {
		t.Fatalf("knowledge_read failed: %s", errText)
	}
	if read["title"] != "MCP tools carry all four hints" {
		t.Fatalf("knowledge_read title = %v", read["title"])
	}

	hits, errText := env.call("knowledge_search", map[string]any{
		"text":     "annotations",
		"layer":    string(protocol.KnowledgeLayerDomain),
		"domainId": env.domain.ID,
	})
	if errText != "" {
		t.Fatalf("knowledge_search failed: %s", errText)
	}
	if hits["count"] != float64(1) {
		t.Fatalf("knowledge_search count = %v, want 1", hits["count"])
	}

	history, errText := env.call("knowledge_history", map[string]any{"knowledgeId": knowledgeID})
	if errText != "" {
		t.Fatalf("knowledge_history failed: %s", errText)
	}
	if history["count"] != float64(1) {
		t.Fatalf("knowledge_history count = %v, want 1", history["count"])
	}

	recorded, errText := env.call("signal_note", map[string]any{
		"scope":    string(protocol.SignalScopeDomain),
		"domainId": env.domain.ID,
		"kind":     string(protocol.SignalKindLesson),
		"content":  "Read the engine summary before dispatching work.",
		"severity": string(protocol.SignalSeverityInfo),
		"actor":    "worker-1",
	})
	if errText != "" {
		t.Fatalf("signal_note failed: %s", errText)
	}
	signalID, _ := recorded["id"].(string)
	if signalID == "" {
		t.Fatalf("signal_note returned %v, want a signal id", recorded)
	}

	signals, errText := env.call("signal_list", map[string]any{
		"scope":    string(protocol.SignalScopeDomain),
		"domainId": env.domain.ID,
	})
	if errText != "" {
		t.Fatalf("signal_list failed: %s", errText)
	}
	if signals["count"] != float64(1) {
		t.Fatalf("signal_list count = %v, want 1", signals["count"])
	}

	marked, errText := env.call("signal_mark", map[string]any{
		"signalId": signalID,
		"status":   string(protocol.SignalStatusTriaged),
		"actor":    "lead",
	})
	if errText != "" {
		t.Fatalf("signal_mark failed: %s", errText)
	}
	if marked["status"] != string(protocol.SignalStatusTriaged) {
		t.Fatalf("signal_mark status = %v, want triaged", marked["status"])
	}
}

func TestScorecardToolReadsIngestedTelemetry(t *testing.T) {
	env := newTestEnv(t)
	started := time.Now().UTC().Add(-time.Hour)
	if _, err := env.engine.IngestTelemetry(env.ctx, protocol.RunTelemetry{
		RunID:            "run-mcp-1",
		SessionID:        "session-alpha",
		ProjectID:        env.project.ID,
		Harness:          "hivework",
		Model:            "model-alpha",
		Role:             protocol.RunRoleWorker,
		StartedAt:        started,
		Steps:            8,
		InputTokens:      1000,
		OutputTokens:     500,
		EstimatedCostUSD: 0.2,
	}); err != nil {
		t.Fatalf("IngestTelemetry() = %v", err)
	}

	payload, errText := env.call("scorecard", map[string]any{
		"role":  protocol.RunRoleWorker,
		"model": "model-alpha",
	})
	if errText != "" {
		t.Fatalf("scorecard failed: %s", errText)
	}
	card, ok := payload["scorecard"].(map[string]any)
	if !ok {
		t.Fatalf("scorecard payload = %v, want a scorecard object", payload)
	}
	if card["samples"] != float64(1) {
		t.Fatalf("scorecard samples = %v, want 1", card["samples"])
	}
	if card["role"] != protocol.RunRoleWorker {
		t.Fatalf("scorecard role = %v, want %s", card["role"], protocol.RunRoleWorker)
	}
	if _, ok := payload["recommendation"]; !ok {
		t.Fatalf("scorecard payload = %v, want a recommendation", payload)
	}
}

func TestServeStopsWhenTheContextIsCancelled(t *testing.T) {
	env := newTestEnv(t)
	ctx, cancel := context.WithCancel(env.ctx)
	cancel()
	var out bytes.Buffer
	err := env.server.Serve(ctx, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), &out)
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("Serve() = %v, want nil or context.Canceled", err)
	}
	if out.Len() != 0 {
		t.Fatalf("Serve() wrote %q after cancellation", out.String())
	}
}
