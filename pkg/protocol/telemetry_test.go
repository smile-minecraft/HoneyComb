package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"
)

// recordingTelemetrySink captures telemetry records in memory.
type recordingTelemetrySink struct {
	records []RunTelemetry
	err     error
}

// RecordTelemetry implements TelemetrySink.
func (s *recordingTelemetrySink) RecordTelemetry(_ context.Context, rec RunTelemetry) error {
	if s.err != nil {
		return s.err
	}
	s.records = append(s.records, rec)
	return nil
}

// recordingEventSink captures event envelopes in memory.
type recordingEventSink struct {
	events []Event
	err    error
}

// EmitEvent implements EventSink.
func (s *recordingEventSink) EmitEvent(_ context.Context, ev Event) error {
	if s.err != nil {
		return s.err
	}
	s.events = append(s.events, ev)
	return nil
}

// Compile-time proof that the sample sinks satisfy the sink contracts.
var (
	_ TelemetrySink = (*recordingTelemetrySink)(nil)
	_ EventSink     = (*recordingEventSink)(nil)
)

func validEvent() Event {
	return Event{
		Seq:       42,
		EventID:   "evt_1",
		DomainID:  "dom_work",
		ProjectID: "prj_honeycomb",
		WorkID:    "wrk_item",
		SessionID: "session-1",
		Kind:      "work.updated",
		Actor:     "worker-1",
		Payload:   json.RawMessage(`{"status":"review"}`),
		CreatedAt: refTime(),
	}
}

func validRunTelemetry() RunTelemetry {
	return RunTelemetry{
		RunID:                 "run_1",
		SessionID:             "session-1",
		ProjectID:             "prj_honeycomb",
		WorkID:                "wrk_item",
		WorktreePath:          "/worktrees/honeycomb-1",
		BranchName:            "feat/protocol-contracts",
		Harness:               "workbee",
		HarnessVersion:        "0.6.0",
		Model:                 "example-model",
		Role:                  RunRoleWorker,
		PromptPrefixHash:      "blake3:prefix",
		StartedAt:             refTime(),
		EndedAt:               refTimePtr(),
		DurationMs:            61000,
		StopReason:            "completed",
		BaseCommit:            "3f95a95c92f32945c55d5c0179054863d63cb20d",
		CompletedCommit:       "82d1fa508fc6e809dc405e102df3092d8be61d1a",
		Steps:                 12,
		MaxSteps:              40,
		InputTokens:           12000,
		CacheReadTokens:       8000,
		CacheWriteTokens:      1500,
		OutputTokens:          2400,
		EstimatedCostUSD:      0.42,
		PrefixDriftCount:      1,
		BrokerCacheHits:       7,
		BrokerCacheMisses:     2,
		BrokerCacheRejections: 1,
		CodemodeSearchCalls:   3,
		CodemodeExecCalls:     5,
		CodemodeHostCalls:     2,
		PreflightRejects:      1,
		SandboxOOMKills:       0,
		SandboxTimeouts:       1,
		OutputSpillCount:      4,
		PolicyDenies:          2,
		LoopBreakerTrips:      1,
		CompactionCount:       2,
		ExecQueueWaitMs:       250,
		RAMThrottleMs:         120,
		RawJSON:               json.RawMessage(`{"harness":"workbee"}`),
		IngestedAt:            refTime(),
	}
}

func validTranscriptChunk() TranscriptChunk {
	return TranscriptChunk{
		TranscriptID: "trn_1",
		SessionID:    "session-1",
		ProjectID:    "prj_honeycomb",
		WorkID:       "wrk_item",
		Source:       "workbee",
		Role:         "assistant",
		Content:      "Defining the shared contracts.",
		CreatedAt:    refTime(),
	}
}

func validAgentStreamEvent() AgentStreamEvent {
	return AgentStreamEvent{
		ID:          "ase_1",
		SessionID:   "session-1",
		WorkID:      "wrk_item",
		TurnID:      "turn-1",
		Seq:         3,
		Kind:        StreamEventToolCall,
		Actor:       "worker-1",
		Model:       "example-model",
		Title:       "Run tests",
		Text:        "go test ./pkg/protocol/...",
		ToolName:    "run_preset",
		ToolInput:   json.RawMessage(`{"preset":"go test"}`),
		ToolOutput:  "ok",
		FilePath:    "pkg/protocol/protocol.go",
		DiffSummary: "+12 -0",
		IsError:     false,
		DurationMs:  3400,
		Timestamp:   refTime(),
	}
}

func validTurnWorkStep() TurnWorkStep {
	return TurnWorkStep{
		ID:         "step_1",
		Kind:       "tool_call",
		Label:      "Run protocol tests",
		Detail:     "go test ./pkg/protocol/...",
		DurationMs: 3400,
		Status:     TurnStatusCompleted,
		FilePath:   "pkg/protocol/protocol.go",
	}
}

func validSubagentResultCard() SubagentResultCard {
	return SubagentResultCard{
		RunID:      "run_2",
		WorkID:     "wrk_item",
		Role:       RunRoleReviewer,
		Model:      "example-model",
		Title:      "Independent review",
		Verdict:    VerdictApprove,
		Summary:    "Contracts are consistent.",
		BranchName: "feat/protocol-contracts",
		PRURL:      "https://example.test/pr/1",
		DurationMs: 90000,
	}
}

func validTurnWorkGroup() TurnWorkGroup {
	return TurnWorkGroup{
		ID:              "grp_1",
		SessionID:       "session-1",
		TurnID:          "turn-1",
		Title:           "Implement protocol contracts",
		Status:          TurnStatusCompleted,
		StartedAt:       refTime(),
		EndedAt:         refTimePtr(),
		DurationMs:      93000,
		Collapsed:       true,
		Steps:           []TurnWorkStep{validTurnWorkStep()},
		SubagentResults: []SubagentResultCard{validSubagentResultCard()},
	}
}

func TestEventValidate(t *testing.T) {
	t.Run("valid event round trips", func(t *testing.T) {
		event := validEvent()
		requireValid(t, event.Validate())
		out := assertJSONRoundTrip(t, event)
		requireValid(t, out.Validate())
		if out.Seq != event.Seq || out.EventID != event.EventID {
			t.Fatalf("round trip = %+v, want %+v", out, event)
		}
	})

	t.Run("minimal event is valid", func(t *testing.T) {
		event := Event{EventID: "evt_min", Kind: "session.started", CreatedAt: refTime()}
		requireValid(t, event.Validate())
		assertJSONRoundTrip(t, event)
	})

	cases := []struct {
		name   string
		mutate func(*Event)
		field  string
	}{
		{name: "negative seq", mutate: func(e *Event) { e.Seq = -1 }, field: "seq"},
		{name: "missing eventId", mutate: func(e *Event) { e.EventID = "" }, field: "eventId"},
		{name: "missing kind", mutate: func(e *Event) { e.Kind = "" }, field: "kind"},
		{name: "broken payload", mutate: func(e *Event) { e.Payload = json.RawMessage("{") }, field: "payload"},
		{name: "missing createdAt", mutate: func(e *Event) { e.CreatedAt = time.Time{} }, field: "createdAt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event := validEvent()
			tc.mutate(&event)
			requireFieldViolation(t, event.Validate(), tc.field)
		})
	}
}

func TestRunTelemetryValidate(t *testing.T) {
	t.Run("valid record round trips", func(t *testing.T) {
		record := validRunTelemetry()
		requireValid(t, record.Validate())
		out := assertJSONRoundTrip(t, record)
		requireValid(t, out.Validate())
		if out.RunID != record.RunID || out.BrokerCacheRejections != record.BrokerCacheRejections {
			t.Fatalf("round trip = %+v, want %+v", out, record)
		}
	})

	t.Run("unfinished run is valid", func(t *testing.T) {
		record := validRunTelemetry()
		record.EndedAt = nil
		record.StopReason = ""
		record.DurationMs = 0
		record.MaxSteps = 0
		requireValid(t, record.Validate())
	})

	t.Run("every run role is accepted", func(t *testing.T) {
		for _, role := range RunRoleValues() {
			t.Run(role, func(t *testing.T) {
				if !IsValidRunRole(role) {
					t.Fatalf("IsValidRunRole(%q) = false", role)
				}
				record := validRunTelemetry()
				record.Role = role
				requireValid(t, record.Validate())
			})
		}
		if IsValidRunRole("intern") {
			t.Fatal("IsValidRunRole(intern) = true")
		}
		requireFieldViolation(t, ValidateRunRole("intern"), "role")
	})

	t.Run("json keys follow the run_telemetry columns", func(t *testing.T) {
		raw, err := json.Marshal(validRunTelemetry())
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		keys := []string{
			"runId", "sessionId", "projectId", "workId", "worktreePath", "branchName",
			"harness", "harnessVersion", "model", "role", "promptPrefixHash", "startedAt",
			"endedAt", "durationMs", "stopReason", "baseCommit", "completedCommit", "steps",
			"maxSteps", "inputTokens", "cacheReadTokens", "cacheWriteTokens", "outputTokens",
			"estimatedCostUsd", "prefixDriftCount", "brokerCacheHits", "brokerCacheMisses",
			"brokerCacheRejections", "codemodeSearchCalls", "codemodeExecCalls",
			"codemodeHostCalls", "preflightRejects", "sandboxOomKills", "sandboxTimeouts",
			"outputSpillCount", "policyDenies", "loopBreakerTrips", "compactionCount",
			"execQueueWaitMs", "ramThrottleMs", "rawJson", "ingestedAt",
		}
		for _, key := range keys {
			if _, ok := decoded[key]; !ok {
				t.Fatalf("marshalled telemetry is missing the %q key", key)
			}
		}
	})

	cases := []struct {
		name   string
		mutate func(*RunTelemetry)
		field  string
	}{
		{name: "missing runId", mutate: func(r *RunTelemetry) { r.RunID = "" }, field: "runId"},
		{name: "missing sessionId", mutate: func(r *RunTelemetry) { r.SessionID = "" }, field: "sessionId"},
		{name: "missing projectId", mutate: func(r *RunTelemetry) { r.ProjectID = "" }, field: "projectId"},
		{name: "invalid role", mutate: func(r *RunTelemetry) { r.Role = "intern" }, field: "role"},
		{name: "empty role", mutate: func(r *RunTelemetry) { r.Role = "" }, field: "role"},
		{name: "missing startedAt", mutate: func(r *RunTelemetry) { r.StartedAt = time.Time{} }, field: "startedAt"},
		{name: "missing ingestedAt", mutate: func(r *RunTelemetry) { r.IngestedAt = time.Time{} }, field: "ingestedAt"},
		{name: "endedAt before startedAt", mutate: func(r *RunTelemetry) {
			earlier := refTime().Add(-time.Second)
			r.EndedAt = &earlier
		}, field: "endedAt"},
		{name: "negative durationMs", mutate: func(r *RunTelemetry) { r.DurationMs = -1 }, field: "durationMs"},
		{name: "negative steps", mutate: func(r *RunTelemetry) { r.Steps = -1 }, field: "steps"},
		{name: "negative maxSteps", mutate: func(r *RunTelemetry) { r.MaxSteps = -1 }, field: "maxSteps"},
		{name: "negative inputTokens", mutate: func(r *RunTelemetry) { r.InputTokens = -1 }, field: "inputTokens"},
		{name: "negative cacheReadTokens", mutate: func(r *RunTelemetry) { r.CacheReadTokens = -1 }, field: "cacheReadTokens"},
		{name: "negative cacheWriteTokens", mutate: func(r *RunTelemetry) { r.CacheWriteTokens = -1 }, field: "cacheWriteTokens"},
		{name: "negative outputTokens", mutate: func(r *RunTelemetry) { r.OutputTokens = -1 }, field: "outputTokens"},
		{name: "negative cost", mutate: func(r *RunTelemetry) { r.EstimatedCostUSD = -0.01 }, field: "estimatedCostUsd"},
		{name: "non finite cost", mutate: func(r *RunTelemetry) { r.EstimatedCostUSD = math.Inf(1) }, field: "estimatedCostUsd"},
		{name: "negative prefixDriftCount", mutate: func(r *RunTelemetry) { r.PrefixDriftCount = -1 }, field: "prefixDriftCount"},
		{name: "negative brokerCacheHits", mutate: func(r *RunTelemetry) { r.BrokerCacheHits = -1 }, field: "brokerCacheHits"},
		{name: "negative brokerCacheMisses", mutate: func(r *RunTelemetry) { r.BrokerCacheMisses = -1 }, field: "brokerCacheMisses"},
		{name: "negative brokerCacheRejections", mutate: func(r *RunTelemetry) { r.BrokerCacheRejections = -1 }, field: "brokerCacheRejections"},
		{name: "negative codemodeSearchCalls", mutate: func(r *RunTelemetry) { r.CodemodeSearchCalls = -1 }, field: "codemodeSearchCalls"},
		{name: "negative codemodeExecCalls", mutate: func(r *RunTelemetry) { r.CodemodeExecCalls = -1 }, field: "codemodeExecCalls"},
		{name: "negative codemodeHostCalls", mutate: func(r *RunTelemetry) { r.CodemodeHostCalls = -1 }, field: "codemodeHostCalls"},
		{name: "negative preflightRejects", mutate: func(r *RunTelemetry) { r.PreflightRejects = -1 }, field: "preflightRejects"},
		{name: "negative sandboxOomKills", mutate: func(r *RunTelemetry) { r.SandboxOOMKills = -1 }, field: "sandboxOomKills"},
		{name: "negative sandboxTimeouts", mutate: func(r *RunTelemetry) { r.SandboxTimeouts = -1 }, field: "sandboxTimeouts"},
		{name: "negative outputSpillCount", mutate: func(r *RunTelemetry) { r.OutputSpillCount = -1 }, field: "outputSpillCount"},
		{name: "negative policyDenies", mutate: func(r *RunTelemetry) { r.PolicyDenies = -1 }, field: "policyDenies"},
		{name: "negative loopBreakerTrips", mutate: func(r *RunTelemetry) { r.LoopBreakerTrips = -1 }, field: "loopBreakerTrips"},
		{name: "negative compactionCount", mutate: func(r *RunTelemetry) { r.CompactionCount = -1 }, field: "compactionCount"},
		{name: "negative execQueueWaitMs", mutate: func(r *RunTelemetry) { r.ExecQueueWaitMs = -1 }, field: "execQueueWaitMs"},
		{name: "negative ramThrottleMs", mutate: func(r *RunTelemetry) { r.RAMThrottleMs = -1 }, field: "ramThrottleMs"},
		{name: "broken raw json", mutate: func(r *RunTelemetry) { r.RawJSON = json.RawMessage("nope") }, field: "rawJson"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			record := validRunTelemetry()
			tc.mutate(&record)
			requireFieldViolation(t, record.Validate(), tc.field)
		})
	}
}

func TestTranscriptChunkValidate(t *testing.T) {
	t.Run("valid chunk round trips", func(t *testing.T) {
		chunk := validTranscriptChunk()
		requireValid(t, chunk.Validate())
		out := assertJSONRoundTrip(t, chunk)
		requireValid(t, out.Validate())
		if out.TranscriptID != chunk.TranscriptID {
			t.Fatalf("round trip = %+v, want %+v", out, chunk)
		}
	})

	cases := []struct {
		name   string
		mutate func(*TranscriptChunk)
		field  string
	}{
		{name: "missing transcriptId", mutate: func(c *TranscriptChunk) { c.TranscriptID = "" }, field: "transcriptId"},
		{name: "missing sessionId", mutate: func(c *TranscriptChunk) { c.SessionID = "" }, field: "sessionId"},
		{name: "missing projectId", mutate: func(c *TranscriptChunk) { c.ProjectID = "" }, field: "projectId"},
		{name: "missing source", mutate: func(c *TranscriptChunk) { c.Source = "" }, field: "source"},
		{name: "missing role", mutate: func(c *TranscriptChunk) { c.Role = "" }, field: "role"},
		{name: "empty content", mutate: func(c *TranscriptChunk) { c.Content = "" }, field: "content"},
		{name: "missing createdAt", mutate: func(c *TranscriptChunk) { c.CreatedAt = time.Time{} }, field: "createdAt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chunk := validTranscriptChunk()
			tc.mutate(&chunk)
			requireFieldViolation(t, chunk.Validate(), tc.field)
		})
	}
}

func TestSinks(t *testing.T) {
	ctx := context.Background()

	t.Run("telemetry sink stores records", func(t *testing.T) {
		sink := &recordingTelemetrySink{}
		record := validRunTelemetry()
		if err := sink.RecordTelemetry(ctx, record); err != nil {
			t.Fatalf("RecordTelemetry: %v", err)
		}
		if len(sink.records) != 1 || sink.records[0].RunID != record.RunID {
			t.Fatalf("unexpected records: %+v", sink.records)
		}
	})

	t.Run("telemetry sink propagates errors", func(t *testing.T) {
		boom := errors.New("disk full")
		sink := &recordingTelemetrySink{err: boom}
		if err := sink.RecordTelemetry(ctx, validRunTelemetry()); !errors.Is(err, boom) {
			t.Fatalf("RecordTelemetry error = %v, want %v", err, boom)
		}
	})

	t.Run("event sink stores events", func(t *testing.T) {
		sink := &recordingEventSink{}
		event := validEvent()
		if err := sink.EmitEvent(ctx, event); err != nil {
			t.Fatalf("EmitEvent: %v", err)
		}
		if len(sink.events) != 1 || sink.events[0].EventID != event.EventID {
			t.Fatalf("unexpected events: %+v", sink.events)
		}
	})

	t.Run("event sink propagates errors", func(t *testing.T) {
		boom := errors.New("stream closed")
		sink := &recordingEventSink{err: boom}
		if err := sink.EmitEvent(ctx, validEvent()); !errors.Is(err, boom) {
			t.Fatalf("EmitEvent error = %v, want %v", err, boom)
		}
	})
}

func TestAgentStreamEventValidate(t *testing.T) {
	t.Run("valid event round trips", func(t *testing.T) {
		event := validAgentStreamEvent()
		requireValid(t, event.Validate())
		out := assertJSONRoundTrip(t, event)
		requireValid(t, out.Validate())
		if out.Kind != StreamEventToolCall || out.Seq != event.Seq {
			t.Fatalf("round trip = %+v, want %+v", out, event)
		}
	})

	t.Run("every stream kind is accepted", func(t *testing.T) {
		for _, kind := range AgentStreamEventKindValues() {
			t.Run(string(kind), func(t *testing.T) {
				event := validAgentStreamEvent()
				event.Kind = kind
				requireValid(t, event.Validate())
			})
		}
	})

	cases := []struct {
		name   string
		mutate func(*AgentStreamEvent)
		field  string
	}{
		{name: "missing id", mutate: func(e *AgentStreamEvent) { e.ID = "" }, field: "id"},
		{name: "missing sessionId", mutate: func(e *AgentStreamEvent) { e.SessionID = "" }, field: "sessionId"},
		{name: "negative seq", mutate: func(e *AgentStreamEvent) { e.Seq = -1 }, field: "seq"},
		{name: "invalid kind", mutate: func(e *AgentStreamEvent) { e.Kind = "delta" }, field: "kind"},
		{name: "broken tool input", mutate: func(e *AgentStreamEvent) { e.ToolInput = json.RawMessage("[") }, field: "toolInput"},
		{name: "negative durationMs", mutate: func(e *AgentStreamEvent) { e.DurationMs = -1 }, field: "durationMs"},
		{name: "missing timestamp", mutate: func(e *AgentStreamEvent) { e.Timestamp = time.Time{} }, field: "timestamp"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event := validAgentStreamEvent()
			tc.mutate(&event)
			requireFieldViolation(t, event.Validate(), tc.field)
		})
	}
}

func TestTurnWorkStepValidate(t *testing.T) {
	t.Run("valid step round trips", func(t *testing.T) {
		step := validTurnWorkStep()
		requireValid(t, step.Validate())
		out := assertJSONRoundTrip(t, step)
		requireValid(t, out.Validate())
		if out.Status != TurnStatusCompleted {
			t.Fatalf("status round trip = %q", out.Status)
		}
	})

	t.Run("structured optional fields round trip", func(t *testing.T) {
		step := validTurnWorkStep()
		step.ToolName = "bash"
		step.Input = `{"command":"go test ./pkg/protocol/..."}`
		step.Output = "ok  github.com/smile-minecraft/HoneyComb/pkg/protocol"
		step.Diff = "@@ -1,1 +1,2 @@\n+added line"
		step.IsError = true
		requireValid(t, step.Validate())
		out := assertJSONRoundTrip(t, step)
		requireValid(t, out.Validate())
		if out != step {
			t.Fatalf("structured step round trip = %+v, want %+v", out, step)
		}
	})

	t.Run("legacy json without structured fields deserializes and omits empty optional fields", func(t *testing.T) {
		legacy := `{"id":"step_legacy","kind":"tool_call","label":"Run tests","detail":"go test","durationMs":120,"status":"completed","filePath":"a.go"}`
		var step TurnWorkStep
		if err := json.Unmarshal([]byte(legacy), &step); err != nil {
			t.Fatalf("unmarshal legacy step: %v", err)
		}
		requireValid(t, step.Validate())
		if step.ToolName != "" || step.Input != "" || step.Output != "" || step.Diff != "" || step.IsError {
			t.Fatalf("expected zero optional fields, got %+v", step)
		}
		raw, err := json.Marshal(step)
		if err != nil {
			t.Fatalf("marshal step: %v", err)
		}
		var keys map[string]any
		if err := json.Unmarshal(raw, &keys); err != nil {
			t.Fatalf("unmarshal keys: %v", err)
		}
		for _, omitted := range []string{"toolName", "input", "output", "diff", "isError"} {
			if _, ok := keys[omitted]; ok {
				t.Fatalf("expected empty optional field %q to be omitted from JSON: %s", omitted, string(raw))
			}
		}
	})

	cases := []struct {
		name   string
		mutate func(*TurnWorkStep)
		field  string
	}{
		{name: "missing id", mutate: func(s *TurnWorkStep) { s.ID = "" }, field: "id"},
		{name: "missing label", mutate: func(s *TurnWorkStep) { s.Label = "" }, field: "label"},
		{name: "negative durationMs", mutate: func(s *TurnWorkStep) { s.DurationMs = -1 }, field: "durationMs"},
		{name: "invalid status", mutate: func(s *TurnWorkStep) { s.Status = "skipped" }, field: "status"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			step := validTurnWorkStep()
			tc.mutate(&step)
			requireFieldViolation(t, step.Validate(), tc.field)
		})
	}
}

func TestSubagentResultCardValidate(t *testing.T) {
	t.Run("valid card round trips", func(t *testing.T) {
		card := validSubagentResultCard()
		requireValid(t, card.Validate())
		out := assertJSONRoundTrip(t, card)
		requireValid(t, out.Validate())
		if out.Verdict != VerdictApprove || out.Role != RunRoleReviewer {
			t.Fatalf("round trip = %+v, want %+v", out, card)
		}
	})

	t.Run("worker card without verdict is valid", func(t *testing.T) {
		card := validSubagentResultCard()
		card.Role = RunRoleWorker
		card.Verdict = ""
		requireValid(t, card.Validate())
	})

	cases := []struct {
		name   string
		mutate func(*SubagentResultCard)
		field  string
	}{
		{name: "missing runId", mutate: func(c *SubagentResultCard) { c.RunID = "" }, field: "runId"},
		{name: "invalid role", mutate: func(c *SubagentResultCard) { c.Role = "intern" }, field: "role"},
		{name: "missing title", mutate: func(c *SubagentResultCard) { c.Title = "" }, field: "title"},
		{name: "invalid verdict", mutate: func(c *SubagentResultCard) { c.Verdict = "lgtm" }, field: "verdict"},
		{name: "negative durationMs", mutate: func(c *SubagentResultCard) { c.DurationMs = -1 }, field: "durationMs"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			card := validSubagentResultCard()
			tc.mutate(&card)
			requireFieldViolation(t, card.Validate(), tc.field)
		})
	}
}

func TestTurnWorkGroupValidate(t *testing.T) {
	t.Run("valid group round trips", func(t *testing.T) {
		group := validTurnWorkGroup()
		requireValid(t, group.Validate())
		out := assertJSONRoundTrip(t, group)
		requireValid(t, out.Validate())
		if len(out.Steps) != 1 || len(out.SubagentResults) != 1 {
			t.Fatalf("round trip = %+v, want %+v", out, group)
		}
	})

	t.Run("running group without end is valid", func(t *testing.T) {
		group := validTurnWorkGroup()
		group.Status = TurnStatusRunning
		group.EndedAt = nil
		group.DurationMs = 0
		requireValid(t, group.Validate())
	})

	cases := []struct {
		name   string
		mutate func(*TurnWorkGroup)
		field  string
	}{
		{name: "missing id", mutate: func(g *TurnWorkGroup) { g.ID = "" }, field: "id"},
		{name: "missing sessionId", mutate: func(g *TurnWorkGroup) { g.SessionID = "" }, field: "sessionId"},
		{name: "missing title", mutate: func(g *TurnWorkGroup) { g.Title = "" }, field: "title"},
		{name: "invalid status", mutate: func(g *TurnWorkGroup) { g.Status = "paused" }, field: "status"},
		{name: "missing startedAt", mutate: func(g *TurnWorkGroup) { g.StartedAt = time.Time{} }, field: "startedAt"},
		{name: "endedAt before startedAt", mutate: func(g *TurnWorkGroup) {
			earlier := refTime().Add(-time.Minute)
			g.EndedAt = &earlier
		}, field: "endedAt"},
		{name: "negative durationMs", mutate: func(g *TurnWorkGroup) { g.DurationMs = -1 }, field: "durationMs"},
		{name: "invalid step", mutate: func(g *TurnWorkGroup) { g.Steps[0].Label = "" }, field: "steps[0].label"},
		{name: "invalid subagent result", mutate: func(g *TurnWorkGroup) { g.SubagentResults[0].Role = "intern" }, field: "subagentResults[0].role"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			group := validTurnWorkGroup()
			tc.mutate(&group)
			requireFieldViolation(t, group.Validate(), tc.field)
		})
	}
}

func TestTelemetryEnums(t *testing.T) {
	cases := []struct {
		name  string
		check func(t *testing.T)
	}{
		{name: "AgentStreamEventKind", check: func(t *testing.T) {
			assertEnumAccessors(t, agentStreamEventKinds, AgentStreamEventKindValues,
				AgentStreamEventKind.IsValid, AgentStreamEventKind.Validate)
		}},
		{name: "TurnWorkGroupStatus", check: func(t *testing.T) {
			assertEnumAccessors(t, turnWorkGroupStatuses, TurnWorkGroupStatusValues,
				TurnWorkGroupStatus.IsValid, TurnWorkGroupStatus.Validate)
		}},
		{name: "RunRole", check: func(t *testing.T) {
			values := RunRoleValues()
			if len(values) != 4 {
				t.Fatalf("RunRoleValues() = %v, want 4 values", values)
			}
			for _, role := range values {
				if !IsValidRunRole(role) {
					t.Fatalf("IsValidRunRole(%q) = false", role)
				}
				requireValid(t, ValidateRunRole(role))
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, tc.check)
	}
}
