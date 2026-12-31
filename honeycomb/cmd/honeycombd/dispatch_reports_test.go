package main

import (
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestDispatchProgressStampsSequenceAndRefusesStaleLines(t *testing.T) {
	d := budgetDaemon(t)
	var first protocol.ProgressCheckpoint
	d.call(client.MethodDispatchProgress, client.ProgressCheckpointRequest{
		DispatchID: "dispatch-1",
		WorkID:     "work-1",
		Phase:      protocol.OrchestrationPhaseWorking,
		Percent:    10,
		Activity:   "reading the task",
	}, &first)
	if first.ID != "dispatch-1#1" || first.Sequence != 1 {
		t.Fatalf("first checkpoint = %+v, want dispatch-1#1", first)
	}
	if first.At.IsZero() {
		t.Fatal("the daemon must stamp the time of the checkpoint")
	}
	var second protocol.ProgressCheckpoint
	d.call(client.MethodDispatchProgress, client.ProgressCheckpointRequest{
		DispatchID: "dispatch-1",
		Phase:      protocol.OrchestrationPhaseVerifying,
		Percent:    60,
		Activity:   "running the checks",
	}, &second)
	if second.ID != "dispatch-1#2" || second.Sequence != 2 {
		t.Fatalf("second checkpoint = %+v, want dispatch-1#2", second)
	}
	if err := d.try(client.MethodDispatchProgress, client.ProgressCheckpointRequest{
		DispatchID: "dispatch-1",
		Sequence:   1,
		Phase:      protocol.OrchestrationPhaseWorking,
		Percent:    5,
		Activity:   "a late line",
	}, nil); err == nil {
		t.Fatal("a stale sequence must be refused instead of overwriting a newer line")
	}
	if err := d.try(client.MethodDispatchProgress, client.ProgressCheckpointRequest{
		DispatchID: "dispatch-1",
		Phase:      protocol.OrchestrationPhaseWorking,
		Percent:    200,
		Activity:   "out of range",
	}, nil); err == nil {
		t.Fatal("a checkpoint with a percentage above 100 must be refused")
	}
	checkpoints := d.daemon.dispatch.reports.Checkpoints("dispatch-1")
	if len(checkpoints) != 2 || checkpoints[1].Activity != "running the checks" {
		t.Fatalf("checkpoints = %+v, want the two accepted lines", checkpoints)
	}
}

func TestDispatchCompleteStoresExactlyOneReportPerDispatch(t *testing.T) {
	d := budgetDaemon(t)
	report := protocol.CompletionReport{
		ID:         "report-1",
		DispatchID: "dispatch-1",
		WorkID:     "work-1",
		ProjectID:  "project-1",
		Tier:       protocol.TierSubagent,
		Role:       protocol.RoleWorker,
		Worker:     "worker-1",
		Outcome:    protocol.CompletionOutcomeFailed,
		Summary:    "stopped without a change",
		CreatedAt:  time.Now().UTC(),
	}
	// The test daemon has a HiveWork engine, so a report that names a work item
	// HiveWork does not know is refused and nothing is stored for the dispatch.
	if err := d.try(client.MethodDispatchComplete, report, nil); err == nil {
		t.Fatal("a report for an unknown work item must be refused by HiveWork")
	}
	if _, ok := d.daemon.dispatch.reports.Report("dispatch-1"); ok {
		t.Fatal("a refused report must not be stored for the dispatch")
	}
	if err := d.try(client.MethodDispatchComplete, protocol.CompletionReport{}, nil); err == nil {
		t.Fatal("an invalid completion report must be refused")
	}
}

func TestDispatchReportsKeepOneReportPerDispatchAndMovingSequences(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	reports := newDispatchReports(func() time.Time { return now })

	first, err := reports.AppendCheckpoint(client.ProgressCheckpointRequest{
		DispatchID: "dispatch-1", WorkID: "work-1", Phase: protocol.OrchestrationPhaseWorking, Percent: 5, Activity: "starting",
	})
	if err != nil {
		t.Fatalf("AppendCheckpoint() error = %v", err)
	}
	if first.ID != "dispatch-1#1" || first.Sequence != 1 || !first.At.Equal(now) {
		t.Fatalf("first checkpoint = %+v, want a stamped first line", first)
	}
	second, err := reports.AppendCheckpoint(client.ProgressCheckpointRequest{
		DispatchID: "dispatch-1", WorkID: "work-1", Phase: protocol.OrchestrationPhaseVerifying, Percent: 50, Activity: "running the checks",
	})
	if err != nil {
		t.Fatalf("AppendCheckpoint() error = %v", err)
	}
	if second.Sequence != 2 {
		t.Fatalf("second sequence = %d, want 2", second.Sequence)
	}
	if _, err := reports.AppendCheckpoint(client.ProgressCheckpointRequest{
		DispatchID: "dispatch-1", Sequence: 1, Phase: protocol.OrchestrationPhaseWorking, Percent: 10, Activity: "late",
	}); err == nil {
		t.Fatal("a sequence behind the last one must be refused")
	}
	if _, err := reports.AppendCheckpoint(client.ProgressCheckpointRequest{
		DispatchID: "dispatch-1", Phase: protocol.OrchestrationPhaseWorking, Percent: 10,
	}); err == nil {
		t.Fatal("a checkpoint without activity must be refused")
	}
	if got := reports.Checkpoints("dispatch-1"); len(got) != 2 || got[1].Activity != "running the checks" {
		t.Fatalf("checkpoints = %+v, want the two accepted lines", got)
	}

	completion := protocol.CompletionReport{
		ID: "report-1", DispatchID: "dispatch-1", WorkID: "work-1", ProjectID: "project-1",
		Tier: protocol.TierSubagent, Role: protocol.RoleWorker, Worker: "worker-1",
		Outcome: protocol.CompletionOutcomeFailed, Summary: "stopped", CreatedAt: now,
	}
	stored, err := reports.RecordCompletion(completion)
	if err != nil {
		t.Fatalf("RecordCompletion() error = %v", err)
	}
	if stored.ID != "report-1" {
		t.Fatalf("stored report = %+v, want the posted report", stored)
	}
	if _, err := reports.RecordCompletion(completion); err == nil {
		t.Fatal("a second completion report for the same dispatch must be refused")
	}
	if _, err := reports.RecordCompletion(protocol.CompletionReport{}); err == nil {
		t.Fatal("an invalid completion report must be refused")
	}
	kept, ok := reports.Report("dispatch-1")
	if !ok || kept.ID != "report-1" {
		t.Fatalf("Report() = %+v, %v; want the first report kept", kept, ok)
	}
}
