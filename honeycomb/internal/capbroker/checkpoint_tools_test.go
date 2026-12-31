package capbroker

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

type checkpointSinkStub struct {
	lines    []CheckpointLine
	sessions []SessionContext
}

func (s *checkpointSinkStub) RecordCheckpoint(_ context.Context, sess SessionContext, line CheckpointLine) (protocol.ProgressCheckpoint, error) {
	s.lines = append(s.lines, line)
	s.sessions = append(s.sessions, sess)
	checkpoint := protocol.ProgressCheckpoint{
		ID:         line.DispatchID + "#1",
		DispatchID: line.DispatchID,
		WorkID:     line.WorkID,
		Sequence:   1,
		Phase:      line.Phase,
		Percent:    line.Percent,
		Activity:   line.Activity,
		At:         time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC),
	}
	if err := checkpoint.Validate(); err != nil {
		return protocol.ProgressCheckpoint{}, err
	}
	return checkpoint, nil
}

func TestCheckpointToolSpecDescribesOneLineOfProgress(t *testing.T) {
	tool := CheckpointTool()
	if tool.Name != HiveWorkToolCheckpoint {
		t.Fatalf("tool name = %q, want %q", tool.Name, HiveWorkToolCheckpoint)
	}
	if tool.ReadOnly || !tool.BindContext {
		t.Fatalf("tool = %+v, want a bound write tool", tool)
	}
	var schema map[string]any
	if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
		t.Fatalf("schema is not JSON: %v", err)
	}
	if _, ok := schema["properties"].(map[string]any)["activity"]; !ok {
		t.Fatalf("schema = %s, want an activity property", tool.InputSchema)
	}
}

func TestCheckpointToolPostsOneLineUnderTheSessionBinding(t *testing.T) {
	sink := &checkpointSinkStub{}
	handler := (&checkpointTool{sink: sink}).handle
	sess := SessionContext{Actor: "worker-1", Role: protocol.RunRoleWorker, WorkID: "work-1"}
	result, err := handler(context.Background(), sess, map[string]any{
		"dispatch_id": "dispatch-1",
		"phase":       "verifying",
		"percent":     40.0,
		"activity":    "running the checks",
		"work_id":     "work-other",
	})
	if err != nil {
		t.Fatalf("handle() error = %v", err)
	}
	if len(sink.lines) != 1 {
		t.Fatalf("sink received %d lines, want 1", len(sink.lines))
	}
	line := sink.lines[0]
	if line.DispatchID != "dispatch-1" || line.WorkID != "work-1" {
		t.Fatalf("line = %+v, want the session work binding", line)
	}
	if line.Phase != protocol.OrchestrationPhaseVerifying || line.Percent != 40 || line.Activity != "running the checks" {
		t.Fatalf("line = %+v, want the parsed progress", line)
	}
	if sink.sessions[0].Actor != "worker-1" {
		t.Fatalf("sink session actor = %q, want worker-1", sink.sessions[0].Actor)
	}
	if len(result.Content) != 1 || result.IsError {
		t.Fatalf("result = %+v, want the stored checkpoint as one content block", result)
	}
}

func TestCheckpointToolRefusesMissingDispatchAndActivity(t *testing.T) {
	handler := (&checkpointTool{sink: &checkpointSinkStub{}}).handle
	sess := SessionContext{Actor: "worker-1", Role: protocol.RunRoleWorker}
	if _, err := handler(context.Background(), sess, map[string]any{"dispatch_id": "dispatch-1"}); err == nil {
		t.Fatal("a checkpoint without activity must be refused")
	}
	if _, err := handler(context.Background(), sess, map[string]any{"activity": "working"}); err == nil {
		t.Fatal("a checkpoint without a dispatch must be refused")
	}
	if err := RegisterCheckpointTool(nil, &checkpointSinkStub{}); err == nil {
		t.Fatal("registering without a firewall must fail")
	}
	if _, err := (&checkpointTool{}).handle(context.Background(), SessionContext{Actor: "worker-1", Role: protocol.RunRoleWorker}, map[string]any{"dispatch_id": "d", "activity": "x"}); err == nil {
		t.Fatal("a tool without a sink must fail closed")
	}
}
