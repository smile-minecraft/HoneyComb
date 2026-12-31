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
	// intellectDependencyLimit bounds the dependency reads one observation makes.
	// The listing carries only unfinished work, so a dependency of an open item
	// is usually missing from it; telling a finished dependency from an unknown
	// one takes one read per dependency, and the builder spends at most this
	// many reads. The rest stays unknown, which the parallel batch rule treats as
	// unfinished, so the limit can only hold work back, never claim too much.
	intellectDependencyLimit = 16
	// intellectLoopBreakerStreak is the repeated single error signature count
	// HiveWork blocks a work item on (loopBreakerStreak of
	// hivework/internal/work/verify.go). A blocked item below it, without an
	// exhausted verification budget, was blocked by a human or by a block call and
	// is not a loop the breaker tripped.
	intellectLoopBreakerStreak = 3
)

// intellectWorkStatuses are the lifecycle states the rules can speak about.
// Completed and cancelled work needs no nudge, so it is never listed.
var intellectWorkStatuses = []string{
	intellect.WorkStatusOpen,
	intellect.WorkStatusInProgress,
	intellect.WorkStatusBlocked,
	intellect.WorkStatusReview,
}

// intellectEventTracker remembers what the gateway event log reported since the
// last observation: the sessions whose usage snapshot the daemon recorded, and
// the work item the daemon changed last.
//
// Both facts come from the event stream on purpose. The gateway stores a usage
// snapshot per session behind its id and exposes no listing, so the sessions
// have to be named by their usage.reported events. The work store offers no
// ordering or filtering knob either, so a paged listing cannot name the item
// that was touched last; the newest work.changed event can, because the daemon
// publishes one whenever a work item of the Studio changes.
type intellectEventTracker struct {
	mu       sync.Mutex
	scanned  int64
	sessions map[string]struct{}
	focus    string
	focusSeq int64
}

// newIntellectEventTracker returns an empty tracker.
func newIntellectEventTracker() *intellectEventTracker {
	return &intellectEventTracker{sessions: make(map[string]struct{})}
}

// track ingests the events after the last scanned sequence and reports every
// session the new usage reports named, sorted so one observation always lists
// the same sessions in the same order. A work.changed event also records the
// work item it names as the focus of the next observation.
func (t *intellectEventTracker) track(events []gateway.GatewayEvent) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, event := range events {
		if event.Seq > t.scanned {
			t.scanned = event.Seq
		}
		switch event.Type {
		case eventUsageReported:
			var body struct {
				SessionID string `json:"sessionId"`
			}
			if err := json.Unmarshal(event.Payload, &body); err != nil {
				continue
			}
			if sessionID := strings.TrimSpace(body.SessionID); sessionID != "" {
				t.sessions[sessionID] = struct{}{}
			}
		case eventWorkChanged:
			var body struct {
				WorkID string `json:"workId"`
			}
			if err := json.Unmarshal(event.Payload, &body); err != nil {
				continue
			}
			workID := strings.TrimSpace(body.WorkID)
			if workID == "" || event.Seq < t.focusSeq {
				continue
			}
			t.focus, t.focusSeq = workID, event.Seq
		}
	}
	out := make([]string, 0, len(t.sessions))
	for sessionID := range t.sessions {
		out = append(out, sessionID)
	}
	sort.Strings(out)
	return out
}

// forget drops one session from the tracker, so a session that left the daemon
// and keeps no usage reading stops being read by every later pass of the loop.
func (t *intellectEventTracker) forget(sessionID string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	delete(t.sessions, sessionID)
	t.mu.Unlock()
}

// scannedSeq reports the highest event sequence the tracker already ingested.
func (t *intellectEventTracker) scannedSeq() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.scanned
}

// focusWorkID reports the work item the newest work.changed event named, or an
// empty string when the log carried none.
func (t *intellectEventTracker) focusWorkID() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.focus
}

// intellectObservation turns the daemon sources into the one Observation the
// rules see: the work items of the board, the usage of the recorded sessions and
// the human gates the supervision tree still waits for.
//
// The daemon holds no UI selection, so the focused work item is the one the
// daemon changed last: the newest work.changed event names it, and only when the
// log names nothing is it taken from the listed items by the newest update time.
// The selection is never confirmed, so no rule escalates the focus to a tier 2
// auto-follow until the desktop sends its real selection over. The focused item
// is also the only item whose work detail the builder reads, because a detail
// read per item would turn one evaluation into a hundred queries.
func (d *Daemon) intellectObservation(ctx context.Context, tracker *intellectEventTracker) (intellect.Observation, error) {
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
	// A bot the daemon keeps asks a person too. Its open requests are human gates
	// exactly like an approval card of the supervision tree, so a rule that
	// reports waiting decisions reports them as well instead of seeing a bot that
	// waits forever as an idle one.
	obs.Gates = append(obs.Gates, d.botEscalationGates()...)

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

	// The usage snapshots and the focus signal both come from the event log, so
	// the new events are ingested before the focus is derived from them.
	obs.Contexts = d.intellectContexts(tracker)
	focusID := intellectFocusWorkID(items, tracker.focusWorkID())
	obs.SelectedWorkID = focusID
	obs.RelatedStatus = intellectRelatedStatuses(ctx, hive, items)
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
	return obs, nil
}

// botEscalationGates reports the escalations of the bots this daemon keeps that
// a person still has to answer. A daemon without an escalation store, as a test
// builds one, has none.
func (d *Daemon) botEscalationGates() []intellect.GateObservation {
	if d.botEscalations == nil {
		return nil
	}
	pending := d.botEscalations.pending()
	out := make([]intellect.GateObservation, 0, len(pending))
	for _, escalation := range pending {
		title := strings.TrimSpace(escalation.Title)
		if title == "" {
			title = strings.TrimSpace(escalation.Question)
		}
		out = append(out, intellect.GateObservation{
			GateID:       escalation.ID,
			Kind:         intellect.GateBotEscalation,
			Title:        title,
			ProjectID:    escalation.ProjectID,
			Priority:     string(protocol.PriorityHigh),
			WaitingSince: escalation.CreatedAt,
		})
	}
	return out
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
// one. The work the daemon changed last wins when the listing carries it, which
// is the only signal that does not depend on the listing order: the work store
// lists by creation time with a bounded page, so the newest update of a long
// running project need not be in it. Without such an event the item with the
// newest update time of the listing is the focus, with the smaller work id
// breaking a tie, so the same board always focuses the same item.
func intellectFocusWorkID(items []engine.Work, touched string) string {
	if touched != "" {
		for _, item := range items {
			if item.WorkID == touched {
				return touched
			}
		}
	}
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

// intellectRelatedStatuses reports the lifecycle status of the work items the
// listed ones depend on but the listing does not carry, so the parallel batch
// rule can tell a finished dependency from an unknown one. At most
// intellectDependencyLimit reads are spent per observation.
func intellectRelatedStatuses(ctx context.Context, hive engine.Engine, items []engine.Work) map[string]string {
	listed := make(map[string]struct{}, len(items))
	for _, item := range items {
		listed[item.WorkID] = struct{}{}
	}
	pending := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		if item.Status != intellect.WorkStatusOpen {
			continue
		}
		for _, dependency := range item.DependsOn {
			if dependency == "" {
				continue
			}
			if _, ok := listed[dependency]; ok {
				continue
			}
			if _, ok := seen[dependency]; ok {
				continue
			}
			seen[dependency] = struct{}{}
			pending = append(pending, dependency)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	sort.Strings(pending)
	if len(pending) > intellectDependencyLimit {
		pending = pending[:intellectDependencyLimit]
	}
	statuses := make(map[string]string, len(pending))
	for _, dependency := range pending {
		// A read that fails leaves the dependency unknown, which holds its item
		// out of a parallel batch instead of dropping the whole observation.
		detail, err := hive.GetWork(ctx, dependency)
		if err != nil {
			continue
		}
		statuses[dependency] = detail.Work.Status
	}
	return statuses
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
		DependsOn:          append([]string(nil), item.DependsOn...),
		CreatedAt:          item.CreatedAt,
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
// repeated identical verification failures, or an exhausted verify budget. It
// mirrors the condition HiveWork blocks on (hivework/internal/work/verify.go,
// loopBreakerStreak), so an item a human blocked or a block call parked stays
// out of the human gate rule: a block is a decision, not a loop waiting for a
// breaker.
func workLoopBreakerTripped(item engine.Work) bool {
	if item.Status != intellect.WorkStatusBlocked {
		return false
	}
	// The breaker only ever trips on a failing verification run.
	if item.VerifyAttempts == 0 || strings.TrimSpace(item.LastErrorSig) == "" {
		return false
	}
	if item.SameErrorStreak >= intellectLoopBreakerStreak {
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
func (d *Daemon) intellectContexts(tracker *intellectEventTracker) []intellect.ContextObservation {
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
			// A session that is gone and keeps no usage reading is forgotten for
			// good. Without this the tracker holds every session the daemon ever
			// saw, and the loop reads one snapshot per session for the rest of
			// its life.
			if _, live := d.sessions.Find(sessionID); !live {
				tracker.forget(sessionID)
			}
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
