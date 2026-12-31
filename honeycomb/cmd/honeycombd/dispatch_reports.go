package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// dispatchReports keeps the one line progress checkpoints and the structured
// completion report a dispatched run posted. A run posts a checkpoint as it
// works, without waiting for a turn to end, and one report when it stops; every
// reader joins them through the dispatch identifier the daemon stamps.
type dispatchReports struct {
	mu          sync.Mutex
	checkpoints map[string][]protocol.ProgressCheckpoint
	reports     map[string]protocol.CompletionReport
	now         func() time.Time
}

func newDispatchReports(now func() time.Time) *dispatchReports {
	if now == nil {
		now = time.Now
	}
	return &dispatchReports{
		checkpoints: map[string][]protocol.ProgressCheckpoint{},
		reports:     map[string]protocol.CompletionReport{},
		now:         now,
	}
}

// AppendCheckpoint stamps one progress checkpoint of a dispatch. The daemon owns
// the identifier and the time, and the sequence has to move forward, so a line
// that arrives late is recognizable instead of overwriting a newer one.
func (r *dispatchReports) AppendCheckpoint(request client.ProgressCheckpointRequest) (protocol.ProgressCheckpoint, error) {
	dispatchID := strings.TrimSpace(request.DispatchID)
	if dispatchID == "" {
		return protocol.ProgressCheckpoint{}, invalidParams("dispatchId is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	existing := r.checkpoints[dispatchID]
	var previous *protocol.ProgressCheckpoint
	if len(existing) > 0 {
		last := existing[len(existing)-1]
		previous = &last
	}
	next := protocol.NextProgressCheckpoint(previous, dispatchID, request.WorkID, r.now().UTC())
	if request.Sequence > 0 && request.Sequence != next.Sequence {
		return protocol.ProgressCheckpoint{}, invalidParams("sequence %d must be the next sequence %d", request.Sequence, next.Sequence)
	}
	next.Phase = request.Phase
	next.Percent = request.Percent
	next.Activity = strings.TrimSpace(request.Activity)
	if err := next.Validate(); err != nil {
		return protocol.ProgressCheckpoint{}, invalidParams("%v", err)
	}
	r.checkpoints[dispatchID] = append(existing, next)
	return next, nil
}

// RecordCompletion stores the structured completion report of one dispatch. A
// dispatch posts exactly one report: the report is what its run closed out with,
// and a second report is refused instead of replacing the first.
func (r *dispatchReports) RecordCompletion(report protocol.CompletionReport) (protocol.CompletionReport, error) {
	if err := report.Validate(); err != nil {
		return protocol.CompletionReport{}, invalidParams("%v", err)
	}
	dispatchID := strings.TrimSpace(report.DispatchID)
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.reports[dispatchID]; exists {
		return protocol.CompletionReport{}, refused(errors.New("the dispatch posted its completion report already"))
	}
	stored := report
	if stored.CreatedAt.IsZero() {
		stored.CreatedAt = r.now().UTC()
	}
	r.reports[dispatchID] = stored
	return stored, nil
}

// Checkpoints returns the checkpoints a dispatch posted, oldest first.
func (r *dispatchReports) Checkpoints(dispatchID string) []protocol.ProgressCheckpoint {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]protocol.ProgressCheckpoint(nil), r.checkpoints[dispatchID]...)
}

// Report returns the completion report a dispatch posted.
func (r *dispatchReports) Report(dispatchID string) (protocol.CompletionReport, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	report, ok := r.reports[dispatchID]
	return report, ok
}

// handleDispatchProgress answers dispatch.progress: it stamps the one line a run
// posts while it works and publishes it to every screen that shows the run.
func (d *Daemon) handleDispatchProgress(_ context.Context, params json.RawMessage) (any, error) {
	var request client.ProgressCheckpointRequest
	if err := decodeParams(params, &request); err != nil {
		return nil, err
	}
	checkpoint, err := d.dispatch.reports.AppendCheckpoint(request)
	if err != nil {
		return nil, err
	}
	d.publish(client.EventDispatchCheckpoint, checkpoint)
	return checkpoint, nil
}

// handleDispatchComplete answers dispatch.complete: the structured completion
// report of a run is checked against the work item it names, recorded as server
// issued evidence of that work item when HiveWork is wired, then stored for the
// dispatch and published.
func (d *Daemon) handleDispatchComplete(ctx context.Context, params json.RawMessage) (any, error) {
	var report protocol.CompletionReport
	if err := decodeParams(params, &report); err != nil {
		return nil, err
	}
	if err := report.Validate(); err != nil {
		return nil, invalidParams("%v", err)
	}
	if workID := strings.TrimSpace(report.WorkID); workID != "" {
		hive, err := d.engine()
		if err == nil && hive != nil {
			result, reportErr := hive.ReportCompletion(ctx, engine.ReportCompletionInput{
				WorkID: workID,
				Actor:  strings.TrimSpace(report.Worker),
				Report: report,
			})
			if reportErr != nil {
				return nil, invalidParams("hivework refused the completion report: %v", reportErr)
			}
			report = result.Report
		} else {
			d.logger.Warn("a completion report arrived while no HiveWork engine is wired; the report is kept for the dispatch only",
				"dispatch", report.DispatchID, "work", workID)
		}
	}
	stored, err := d.dispatch.reports.RecordCompletion(report)
	if err != nil {
		return nil, err
	}
	d.publish(client.EventDispatchCompleted, stored)
	return stored, nil
}

// RecordCheckpoint serves the honeycomb_checkpoint tool of the capability
// broker: the one line a running dispatch posts joins the checkpoints of its
// dispatch and is published to every screen that shows the run.
func (d *Daemon) RecordCheckpoint(_ context.Context, _ capbroker.SessionContext, line capbroker.CheckpointLine) (protocol.ProgressCheckpoint, error) {
	checkpoint, err := d.dispatch.reports.AppendCheckpoint(client.ProgressCheckpointRequest{
		DispatchID: line.DispatchID,
		WorkID:     line.WorkID,
		Sequence:   line.Sequence,
		Phase:      line.Phase,
		Percent:    line.Percent,
		Activity:   line.Activity,
	})
	if err != nil {
		return protocol.ProgressCheckpoint{}, err
	}
	d.publish(client.EventDispatchCheckpoint, checkpoint)
	return checkpoint, nil
}

// registerDispatchReportMethods installs dispatch.progress and dispatch.complete
// on the trusted local socket. Both stay local: a run on this computer posts its
// own progress and its own completion report, and a paired device reads them
// through the events instead of writing them.
func (d *Daemon) registerDispatchReportMethods() error {
	for name, handler := range map[string]gateway.RPCHandlerFunc{
		client.MethodDispatchProgress: d.handleDispatchProgress,
		client.MethodDispatchComplete: d.handleDispatchComplete,
	} {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	return nil
}
