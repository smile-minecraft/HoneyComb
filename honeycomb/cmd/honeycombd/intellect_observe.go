package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/intellect"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Intellect limits and HiveWork vocabulary the observation builder reads. The
// states and the risk strings are the HiveWork values themselves, so the builder
// never keeps a second list that could drift from the engine.
const (
	// intellectWorkLimit bounds the work items one observation lists, so one
	// evaluation stays a bounded read of the work store.
	intellectWorkLimit = 200
	// intellectRiskHigh and intellectRiskCritical are the HiveWork risk levels a
	// review has to name as high risk before the review directive escalates.
	intellectRiskHigh     = "high"
	intellectRiskCritical = "critical"
	// intellectEvidenceVerify is the HiveWork evidence kind of a verification
	// run.
	intellectEvidenceVerify = "verify"
)

// intellectWorkStatuses are the lifecycle states the rules can speak about.
// Completed and cancelled work needs no nudge, so it is never listed.
var intellectWorkStatuses = []string{
	intellect.WorkStatusOpen,
	intellect.WorkStatusInProgress,
	intellect.WorkStatusBlocked,
	intellect.WorkStatusReview,
}

// intellectUsageTracker remembers the sessions whose usage snapshot the daemon
// recorded. The gateway stores a snapshot per session and exposes no listing, so
// the bridge watches the usage.reported events of the event log and reads the
// snapshot of every session one of them named.
type intellectUsageTracker struct {
	mu       sync.Mutex
	scanned  int64
	sessions map[string]struct{}
}

// newIntellectUsageTracker returns an empty tracker.
func newIntellectUsageTracker() *intellectUsageTracker {
	return &intellectUsageTracker{sessions: make(map[string]struct{})}
}

// track ingests the events after the last scanned sequence and reports every
// session the new usage reports named, sorted so one observation always lists
// the same sessions in the same order.
func (t *intellectUsageTracker) track(events []gateway.GatewayEvent) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, event := range events {
		if event.Seq > t.scanned {
			t.scanned = event.Seq
		}
		if event.Type != eventUsageReported {
			continue
		}
		var body struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(event.Payload, &body); err != nil {
			continue
		}
		if sessionID := strings.TrimSpace(body.SessionID); sessionID != "" {
			t.sessions[sessionID] = struct{}{}
		}
	}
	out := make([]string, 0, len(t.sessions))
	for sessionID := range t.sessions {
		out = append(out, sessionID)
	}
	sort.Strings(out)
	return out
}

// scannedSeq reports the highest event sequence the tracker already ingested.
func (t *intellectUsageTracker) scannedSeq() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.scanned
}

// intellectObservation turns the daemon sources into the one Observation the
// rules see: the work items of the board, the usage of the recorded sessions and
// the human gates the supervision tree still waits for.
//
// The daemon holds no UI selection, so the focused work item is the one the
// daemon touched last, taken over the listed items. That is the item a tier 2
// auto-follow may steer to, and it is the only item whose work detail the
// builder reads, because a detail read per item would turn one evaluation into a
// hundred queries.
func (d *Daemon) intellectObservation(ctx context.Context, tracker *intellectUsageTracker) (intellect.Observation, error) {
	obs := intellect.Observation{}
	rt := d.Runtime()
	if rt == nil {
		return obs, nil
	}

	if supervisor := rt.Supervisor(); supervisor != nil {
		for _, card := range supervisor.Escalations() {
			if card.Status != orchestrator.EscalationPending {
				continue
			}
			obs.Gates = append(obs.Gates, intellect.GateObservation{
				GateID:       card.CardID,
				Kind:         intellect.GateApproval,
				Title:        card.Title,
				ProjectID:    card.TargetProjectID,
				Priority:     string(protocol.PriorityHigh),
				WaitingSince: card.CreatedAt,
			})
		}
	}

	hive := rt.Engine()
	if hive == nil {
		return obs, nil
	}
	items, err := hive.ListWork(ctx, engine.ListWorkInput{
		Statuses: intellectWorkStatuses,
		Limit:    intellectWorkLimit,
	})
	if err != nil {
		return obs, fmt.Errorf("honeycombd: list work for the intellect engine: %w", err)
	}

	focusID := intellectFocusWorkID(items)
	obs.SelectedWorkID = focusID
	var focus engine.WorkDetail
	haveFocus := false
	if focusID != "" {
		// A detail read that fails leaves the focus without its evidence. That is
		// not worth dropping the whole observation for: every other rule still
		// sees a complete board.
		if detail, detailErr := hive.GetWork(ctx, focusID); detailErr == nil {
			focus, haveFocus = detail, true
		}
	}

	for _, item := range items {
		var detail *engine.WorkDetail
		if haveFocus && item.WorkID == focusID {
			detail = &focus
		}
		obs.Work = append(obs.Work, intellectWorkObservation(item, detail))
	}
	obs.Gates = append(obs.Gates, intellectLoopBreakerGates(obs.Work)...)
	obs.Contexts = d.intellectContexts(tracker)
	return obs, nil
}

// intellectLoopBreakerGates reports the work items the loop breaker blocked as
// human gates, because the next step of such an item needs a human decision.
func intellectLoopBreakerGates(works []intellect.WorkObservation) []intellect.GateObservation {
	out := make([]intellect.GateObservation, 0, len(works))
	for _, work := range works {
		if !work.LoopBreakerTripped || work.WorkID == "" || work.ProjectID == "" {
			continue
		}
		out = append(out, intellect.GateObservation{
			GateID:       work.WorkID,
			Kind:         intellect.GateLoopBreaker,
			Title:        work.Title,
			WorkID:       work.WorkID,
			ProjectID:    work.ProjectID,
			Priority:     work.Priority,
			WaitingSince: work.UpdatedAt,
		})
	}
	return out
}

// intellectFocusWorkID reports the work item that stands in for the selected
// one: the item the daemon touched last. A tie breaks on the smaller work id, so
// the same board always focuses the same item.
func intellectFocusWorkID(items []engine.Work) string {
	focus := ""
	var focusAt time.Time
	for _, item := range items {
		if item.WorkID == "" {
			continue
		}
		switch {
		case focus == "":
		case item.UpdatedAt.After(focusAt):
		case item.UpdatedAt.Equal(focusAt) && item.WorkID < focus:
		default:
			continue
		}
		focus, focusAt = item.WorkID, item.UpdatedAt
	}
	return focus
}

// intellectWorkObservation translates one HiveWork item into what the rules
// read. detail is the work detail of the focused item when the caller has it,
// and it only enriches the failing output reference.
func intellectWorkObservation(item engine.Work, detail *engine.WorkDetail) intellect.WorkObservation {
	work := intellect.WorkObservation{
		WorkID:             item.WorkID,
		ProjectID:          item.ProjectID,
		Title:              item.Title,
		Status:             item.Status,
		Priority:           item.Priority,
		Risk:               item.Risk,
		ScopePaths:         append([]string(nil), item.ScopePaths...),
		VerifyFailed:       item.VerifyAttempts > 0 && strings.TrimSpace(item.LastErrorSig) != "",
		VerifySignature:    item.LastErrorSig,
		LoopBreakerTripped: workLoopBreakerTripped(item),
		ReviewHighRisk:     item.Risk == intellectRiskHigh || item.Risk == intellectRiskCritical,
		UpdatedAt:          item.UpdatedAt,
	}
	if detail == nil {
		return work
	}
	for _, evidence := range detail.Evidence {
		if evidence.Kind != intellectEvidenceVerify {
			continue
		}
		if evidence.ExitCode == nil || *evidence.ExitCode == 0 {
			continue
		}
		work.VerifyOutputRef = intellectVerifyOutputRef(evidence)
	}
	return work
}

// workLoopBreakerTripped reports whether the loop breaker blocked the item:
// repeated identical verification failures, or an exhausted verify budget.
func workLoopBreakerTripped(item engine.Work) bool {
	if item.Status != intellect.WorkStatusBlocked {
		return false
	}
	if item.SameErrorStreak > 0 {
		return true
	}
	return item.MaxVerifyAttempts != nil && item.VerifyAttempts >= *item.MaxVerifyAttempts
}

// intellectVerifyOutputRef names where the failing output of a verification run
// lives, preferring the recorded output file over the command.
func intellectVerifyOutputRef(evidence engine.Evidence) string {
	if output := strings.TrimSpace(evidence.OutputPath); output != "" {
		return output
	}
	return strings.TrimSpace(evidence.Command)
}

// intellectContexts reads the usage snapshot of every session the daemon
// recorded and reports the buckets that warn.
func (d *Daemon) intellectContexts(tracker *intellectUsageTracker) []intellect.ContextObservation {
	if tracker == nil || d.events == nil || d.readModels == nil {
		return nil
	}
	events, err := d.events.ListAfter(context.Background(), tracker.scannedSeq())
	if err != nil {
		return nil
	}
	sessions := tracker.track(events)
	out := make([]intellect.ContextObservation, 0, len(sessions))
	for _, sessionID := range sessions {
		snapshot, ok := d.readModels.UsageSnapshot(sessionID)
		if !ok {
			continue
		}
		observation := intellect.ContextObservation{
			SessionID: snapshot.SessionID,
			ProjectID: snapshot.ProjectID,
			Percent:   snapshot.Context.Percent,
			UpdatedAt: snapshot.UpdatedAt,
		}
		for _, quota := range snapshot.Quotas {
			if !quotaWarns(quota) {
				continue
			}
			label := strings.TrimSpace(strings.Trim(quota.Provider+"/"+quota.Label, "/"))
			if label == "" {
				label = "quota"
			}
			observation.QuotaWarnings = append(observation.QuotaWarnings, label)
		}
		out = append(out, observation)
	}
	return out
}

// quotaWarns reports whether a quota bucket is a warning: the bucket used the
// context pressure share of its window, or it runs ahead of the pace marker that
// says where it should be at this point of the window.
func quotaWarns(bucket protocol.QuotaBucket) bool {
	if bucket.Percent >= intellect.ContextPressurePercent {
		return true
	}
	return bucket.PaceMarkerPercent > 0 && bucket.Percent > bucket.PaceMarkerPercent
}
