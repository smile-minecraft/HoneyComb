package intellect

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Rule identifiers. Each constant is the RuleID of every directive its rule
// emits, so a client can switch on the rule it read in the directive.
const (
	// RuleVerifyFailed reports verification failures.
	RuleVerifyFailed = "verify_failed"
	// RuleReviewReady reports the selected work item waiting in review.
	RuleReviewReady = "review_ready"
	// RuleContextPressure reports a context window or quota under pressure.
	RuleContextPressure = "context_pressure"
	// RuleHumanGateWaiting reports decisions waiting for a human.
	RuleHumanGateWaiting = "human_gate_waiting"
	// RuleDisjointBatchReady reports open work items that can run in parallel.
	RuleDisjointBatchReady = "disjoint_batch_ready"
)

// Rule actions. They are the machine readable verb of a directive, so a surface
// knows what to open without parsing the reason.
const (
	// ActionOpenVerifyOutput opens the failing output of a verification run.
	ActionOpenVerifyOutput = "deck.open_verify_output"
	// ActionOpenReviewDiff opens the diff of the selected work item in review.
	ActionOpenReviewDiff = "deck.open_review_diff"
	// ActionSuggestCompact opens the usage surface and suggests a compaction.
	ActionSuggestCompact = "usage.suggest_compact"
	// ActionOpenHumanGate opens the notification surface and its decision cards.
	ActionOpenHumanGate = "notifications.open_gate"
	// ActionShowParallelBatch shows the parallel safe batch on the board header.
	ActionShowParallelBatch = "kanban.show_parallel_batch"
)

// Rule thresholds and ceilings.
const (
	// ContextPressurePercent is the share of the context window at which the
	// context pressure rule fires.
	ContextPressurePercent = 80.0
	// MinParallelBatch is the smallest number of disjoint open work items the
	// parallel batch rule reports.
	MinParallelBatch = 2
	// MaxAggregatedGates is the largest number of decision cards the human gate
	// rule aggregates into one directive.
	MaxAggregatedGates = 3
)

// Directive lifetimes per rule. A directive stays valid, and a repeat of its
// dedupe key stays suppressed, for exactly this long.
const (
	// VerifyFailedTTL bounds a verification failure directive.
	VerifyFailedTTL = 5 * time.Minute
	// ReviewReadyTTL bounds a review directive, because a review waits longer
	// than a failing run.
	ReviewReadyTTL = 10 * time.Minute
	// ContextPressureTTL bounds a context pressure directive, so a shrinking
	// window is reported again quickly.
	ContextPressureTTL = 2 * time.Minute
	// HumanGateTTL bounds a human gate directive.
	HumanGateTTL = 5 * time.Minute
	// DisjointBatchTTL bounds a parallel batch directive.
	DisjointBatchTTL = 10 * time.Minute
	// DefaultTTL bounds a finding whose rule and finding name no lifetime.
	DefaultTTL = 5 * time.Minute
)

// Rule ranks decide which finding wins the single tier 1 pill slot. The order
// is the one the Intellect UI spec pins: a waiting human first, then a broken
// verification, then a context under pressure, then the quieter surfaces.
const (
	// RankHumanGateWaiting is the highest tier 1 rank.
	RankHumanGateWaiting = 0
	// RankVerifyFailed ranks a failing verification run.
	RankVerifyFailed = 1
	// RankContextPressure ranks a context or quota under pressure.
	RankContextPressure = 2
	// RankReviewReady ranks a review directive.
	RankReviewReady = 3
	// RankDisjointBatchReady ranks the parallel safe batch.
	RankDisjointBatchReady = 4
)

// ruleRanks maps every rule id to its rank. A rule that is not listed here, for
// example one an Inferrer suggests, ranks behind every built-in rule.
var ruleRanks = map[string]int{
	RuleHumanGateWaiting:   RankHumanGateWaiting,
	RuleVerifyFailed:       RankVerifyFailed,
	RuleContextPressure:    RankContextPressure,
	RuleReviewReady:        RankReviewReady,
	RuleDisjointBatchReady: RankDisjointBatchReady,
}

// RuleRank reports the evaluation rank of a rule id. A smaller rank wins the
// tier 1 pill slot.
func RuleRank(ruleID string) int {
	if rank, ok := ruleRanks[ruleID]; ok {
		return rank
	}
	return len(ruleRanks)
}

// DefaultRules returns the five deterministic rules of the engine. Every rule is
// stateless and pure, so the slice can be handed to any number of engines.
func DefaultRules() []Rule {
	return []Rule{
		HumanGateWaitingRule{},
		VerifyFailedRule{},
		ContextPressureRule{},
		ReviewReadyRule{},
		DisjointBatchReadyRule{},
	}
}

// HumanGateWaitingRule reports the decisions a human still owes the pipeline: a
// pending approval card and a work item the loop breaker blocked both qualify.
// The rule aggregates the highest priority gates of one project into a single
// directive, at most MaxAggregatedGates of them, and it publishes one directive
// per project so a card of one project never speaks for another.
type HumanGateWaitingRule struct{}

// ID reports the rule id.
func (HumanGateWaitingRule) ID() string { return RuleHumanGateWaiting }

// Evaluate returns one finding per project that owes a human decision.
func (HumanGateWaitingRule) Evaluate(obs Observation) []Finding {
	byProject := make(map[string][]GateObservation, len(obs.Gates))
	projects := make([]string, 0, len(obs.Gates))
	for _, gate := range obs.Gates {
		if strings.TrimSpace(gate.GateID) == "" {
			continue
		}
		projectID := gate.ProjectID
		if projectID == "" {
			projectID = obs.ProjectID
		}
		if projectID == "" {
			continue
		}
		if _, seen := byProject[projectID]; !seen {
			projects = append(projects, projectID)
		}
		byProject[projectID] = append(byProject[projectID], gate)
	}
	sort.Strings(projects)

	findings := make([]Finding, 0, len(projects))
	for _, projectID := range projects {
		gates := byProject[projectID]
		sortGates(gates)
		aggregated := gates
		if len(aggregated) > MaxAggregatedGates {
			aggregated = aggregated[:MaxAggregatedGates]
		}
		ids := gateIDs(aggregated)
		findings = append(findings, Finding{
			RuleID:     RuleHumanGateWaiting,
			ProjectID:  projectID,
			Tier:       protocol.IntellectTierSuggestion,
			Priority:   protocol.PriorityUrgent,
			TargetArea: protocol.IntellectAreaNotifications,
			Action:     ActionOpenHumanGate,
			Reason: fmt.Sprintf("%d of %d human decisions waiting: %s",
				len(aggregated), len(gates), strings.Join(ids, ", ")),
			DedupeKey: RuleHumanGateWaiting + ":" + projectID + ":" + strings.Join(gateIDs(gates), ","),
			TTL:       HumanGateTTL,
		})
	}
	return findings
}

// sortGates orders the gates of one project: the most urgent first, then the
// one that waited longest, then the gate id, so the aggregation is stable.
func sortGates(gates []GateObservation) {
	sort.SliceStable(gates, func(i, j int) bool {
		left, right := gates[i], gates[j]
		if l, r := priorityRank(protocol.Priority(left.Priority)), priorityRank(protocol.Priority(right.Priority)); l != r {
			return l > r
		}
		if !left.WaitingSince.Equal(right.WaitingSince) {
			return left.WaitingSince.Before(right.WaitingSince)
		}
		return left.GateID < right.GateID
	})
}

// gateIDs lists the ids of gates in their current order.
func gateIDs(gates []GateObservation) []string {
	out := make([]string, 0, len(gates))
	for _, gate := range gates {
		out = append(out, gate.GateID)
	}
	return out
}

// VerifyFailedRule reports every work item whose newest verification run
// failed. The selected item escalates to tier 2, because the desktop may switch
// the deck straight to its failing output, but only once the caller confirmed
// the selection: an unconfirmed focus keeps the tier 1 pill as well.
type VerifyFailedRule struct{}

// ID reports the rule id.
func (VerifyFailedRule) ID() string { return RuleVerifyFailed }

// Evaluate returns one finding per failing work item.
func (VerifyFailedRule) Evaluate(obs Observation) []Finding {
	findings := make([]Finding, 0, len(obs.Work))
	for _, work := range obs.Work {
		if !work.VerifyFailed || work.WorkID == "" || work.ProjectID == "" {
			continue
		}
		tier := protocol.IntellectTierSuggestion
		reason := fmt.Sprintf("verification failed for work %s", work.WorkID)
		// Only a confirmed selection earns the tier 2 auto-follow: the daemon
		// knows no desktop focus of its own, and switching the deck under a
		// human who looks at another item is worse than a quiet pill.
		if obs.SelectionConfirmed && work.WorkID == obs.SelectedWorkID {
			tier = protocol.IntellectTierInterrupt
			reason = fmt.Sprintf("verification failed for the selected work %s; switch to its failing output", work.WorkID)
		}
		findings = append(findings, Finding{
			RuleID:     RuleVerifyFailed,
			ProjectID:  work.ProjectID,
			Tier:       tier,
			Priority:   protocol.PriorityHigh,
			TargetArea: protocol.IntellectAreaDeck,
			Action:     ActionOpenVerifyOutput,
			Reason:     reason,
			DedupeKey:  verifyFailedKey(work),
			TTL:        VerifyFailedTTL,
		})
	}
	return findings
}

// verifyFailedKey names the underlying failure: the work item and, when the
// caller knows it, the error signature of the run. A repeated evaluation of the
// same failure keeps the key; a different failure earns a new directive.
func verifyFailedKey(work WorkObservation) string {
	key := RuleVerifyFailed + ":" + work.WorkID
	if signature := strings.TrimSpace(work.VerifySignature); signature != "" {
		key += ":" + signature
	}
	return key
}

// ReviewReadyRule reports the selected work item waiting in review. When the
// caller confirmed the selection and the review touches a high risk change the
// rule escalates to tier 2, so the desktop may switch the deck to the diff;
// otherwise it stays a tier 0 hint that moves nothing.
type ReviewReadyRule struct{}

// ID reports the rule id.
func (ReviewReadyRule) ID() string { return RuleReviewReady }

// Evaluate returns at most one finding, for the selected work item only.
func (ReviewReadyRule) Evaluate(obs Observation) []Finding {
	work, ok := selectedWork(obs)
	if !ok {
		return nil
	}
	if work.Status != WorkStatusReview || work.ProjectID == "" {
		return nil
	}
	highRisk := work.ReviewHighRisk || len(work.ReviewHighRiskFiles) > 0
	tier := protocol.IntellectTierHint
	reason := fmt.Sprintf("work %s is ready for review", work.WorkID)
	if highRisk {
		reason = fmt.Sprintf("work %s is ready for review with high risk changes", work.WorkID)
		if files := len(work.ReviewHighRiskFiles); files > 0 {
			reason = fmt.Sprintf("work %s is ready for review with %d high risk file%s",
				work.WorkID, files, plural(files))
		}
		// The deck only switches to the diff of a selection the desktop
		// confirmed; an unconfirmed selection stays an ambient hint.
		if obs.SelectionConfirmed {
			tier = protocol.IntellectTierInterrupt
			reason += "; switch to its diff"
		}
	}
	return []Finding{{
		RuleID:     RuleReviewReady,
		ProjectID:  work.ProjectID,
		Tier:       tier,
		Priority:   protocol.PriorityNormal,
		TargetArea: protocol.IntellectAreaDeck,
		Action:     ActionOpenReviewDiff,
		Reason:     reason,
		DedupeKey:  RuleReviewReady + ":" + work.WorkID,
		TTL:        ReviewReadyTTL,
	}}
}

// selectedWork reports the work item the human is looking at.
func selectedWork(obs Observation) (WorkObservation, bool) {
	if obs.SelectedWorkID == "" {
		return WorkObservation{}, false
	}
	for _, work := range obs.Work {
		if work.WorkID == obs.SelectedWorkID {
			return work, true
		}
	}
	return WorkObservation{}, false
}

// ContextPressureRule reports a session whose context window reached
// ContextPressurePercent of its budget, or that carries a quota warning. It
// addresses the usage surface and suggests a compaction, because the next
// action of a nearly full window is to shrink it. The engine drops usage
// snapshots older than ContextUsageFreshness before the rule reads them.
type ContextPressureRule struct{}

// ID reports the rule id.
func (ContextPressureRule) ID() string { return RuleContextPressure }

// Evaluate returns one finding per session under pressure.
func (ContextPressureRule) Evaluate(obs Observation) []Finding {
	findings := make([]Finding, 0, len(obs.Contexts))
	for _, ctx := range obs.Contexts {
		if ctx.SessionID == "" {
			continue
		}
		projectID := ctx.ProjectID
		if projectID == "" {
			projectID = obs.ProjectID
		}
		if projectID == "" {
			continue
		}
		reason := contextPressureReason(ctx)
		if reason == "" {
			continue
		}
		findings = append(findings, Finding{
			RuleID:     RuleContextPressure,
			ProjectID:  projectID,
			Tier:       protocol.IntellectTierSuggestion,
			Priority:   protocol.PriorityHigh,
			TargetArea: protocol.IntellectAreaUsage,
			Action:     ActionSuggestCompact,
			Reason:     reason,
			DedupeKey:  RuleContextPressure + ":" + ctx.SessionID,
			TTL:        ContextPressureTTL,
		})
	}
	return findings
}

// contextPressureReason explains why a session is under pressure, or returns an
// empty string when it is not: the context window filled past the threshold, or
// at least one quota bucket warned. When both happened the window wins, because
// it is the number the human can act on right now.
func contextPressureReason(ctx ContextObservation) string {
	if ctx.Percent >= ContextPressurePercent {
		return fmt.Sprintf("context is at %d%% of the window for session %s",
			int(math.Round(ctx.Percent)), ctx.SessionID)
	}
	warnings := normalizedWarnings(ctx.QuotaWarnings)
	if len(warnings) == 0 {
		return ""
	}
	return fmt.Sprintf("quota warning for session %s: %s", ctx.SessionID, strings.Join(warnings, ", "))
}

// normalizedWarnings trims, de-duplicates and sorts the quota warnings of one
// context, so a reason never depends on the order a caller reported them in.
func normalizedWarnings(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, warning := range in {
		trimmed := strings.TrimSpace(warning)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}

// maxNamedBatch is the size up to which a batch is told by the titles of its
// items. A larger one only says how many they are, on one line.
const maxNamedBatch = 4

// DisjointBatchReadyRule reports the open work items of one project a lead may
// dispatch in parallel: their dependencies are done, their scopes conflict with
// no in-progress item and with no other item of the batch, and there are at
// least MinParallelBatch of them. The candidates are taken greedily in the order
// HiveWork dispatches them, so the reported batch is the one a lead picks, not a
// batch nobody would ever run. It is a tier 0 hint: the board header states the
// count quietly and nothing moves.
type DisjointBatchReadyRule struct{}

// ID reports the rule id.
func (DisjointBatchReadyRule) ID() string { return RuleDisjointBatchReady }

// Evaluate returns at most one finding per project.
func (DisjointBatchReadyRule) Evaluate(obs Observation) []Finding {
	statuses := knownWorkStatuses(obs)
	open := make(map[string][]WorkObservation, len(obs.Work))
	inFlight := make(map[string][]WorkObservation, len(obs.Work))
	projects := make([]string, 0, len(obs.Work))
	for _, work := range obs.Work {
		if work.WorkID == "" || work.ProjectID == "" {
			continue
		}
		switch work.Status {
		case WorkStatusOpen:
			if _, seen := open[work.ProjectID]; !seen {
				projects = append(projects, work.ProjectID)
			}
			open[work.ProjectID] = append(open[work.ProjectID], work)
		case WorkStatusInProgress:
			inFlight[work.ProjectID] = append(inFlight[work.ProjectID], work)
		}
	}
	sort.Strings(projects)

	findings := make([]Finding, 0, len(projects))
	for _, projectID := range projects {
		batch := parallelBatch(open[projectID], inFlight[projectID], statuses)
		if len(batch) < MinParallelBatch {
			continue
		}
		ids := make([]string, 0, len(batch))
		titles := make([]string, 0, len(batch))
		for _, work := range batch {
			ids = append(ids, work.WorkID)
			if title := strings.TrimSpace(work.Title); title != "" {
				titles = append(titles, title)
			}
		}
		reason := fmt.Sprintf("%d open work items can run in parallel", len(ids))
		if len(titles) == len(ids) && len(titles) <= maxNamedBatch {
			reason += ": " + strings.Join(titles, ", ")
		}
		findings = append(findings, Finding{
			RuleID:     RuleDisjointBatchReady,
			ProjectID:  projectID,
			Tier:       protocol.IntellectTierHint,
			Priority:   protocol.PriorityLow,
			TargetArea: protocol.IntellectAreaKanban,
			Action:     ActionShowParallelBatch,
			Reason:     reason,
			DedupeKey:  RuleDisjointBatchReady + ":" + projectID + ":" + strings.Join(ids, ","),
			TTL:        DisjointBatchTTL,
		})
	}
	return findings
}

// parallelBatch picks the greedy parallel safe batch of one project. It mirrors
// ReadyWork of HiveWork, the call a lead dispatches with, so a batch this rule
// reports is one the lead really runs side by side. The mirrored source is
// hivework/internal/work/ready.go, which this package cannot import:
//
//   - a candidate is an open item whose dependencies are all done, where a
//     dependency nobody reported a status for counts as unfinished;
//   - a candidate whose scope overlaps an in-progress item is withheld, so the
//     batch never collides with the work already in flight;
//   - the survivors are taken greedily in the order HiveWork lists them, by
//     priority, then age, then work id, and a candidate is added when its scope
//     is disjoint from every item already picked.
func parallelBatch(open, inFlight []WorkObservation, statuses map[string]string) []WorkObservation {
	candidates := make([]WorkObservation, 0, len(open))
	for _, work := range open {
		if !dependenciesSatisfied(work, statuses) {
			continue
		}
		if conflictsWithInFlight(work, inFlight) {
			continue
		}
		candidates = append(candidates, work)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		left, right := candidates[i], candidates[j]
		if l, r := dispatchRank(left.Priority), dispatchRank(right.Priority); l != r {
			return l > r
		}
		if !left.CreatedAt.Equal(right.CreatedAt) {
			return left.CreatedAt.Before(right.CreatedAt)
		}
		return left.WorkID < right.WorkID
	})

	selected := make([]WorkObservation, 0, len(candidates))
	for _, candidate := range candidates {
		disjoint := true
		for _, picked := range selected {
			if scopesOverlap(candidate.ScopePaths, picked.ScopePaths) {
				disjoint = false
				break
			}
		}
		if disjoint {
			selected = append(selected, candidate)
		}
	}
	return selected
}

// knownWorkStatuses names the lifecycle status of every work item the
// observation can tell anything about: the listed items, plus the related items
// the caller reported a status for.
func knownWorkStatuses(obs Observation) map[string]string {
	statuses := make(map[string]string, len(obs.Work)+len(obs.RelatedStatus))
	for _, work := range obs.Work {
		if work.WorkID == "" || work.Status == "" {
			continue
		}
		statuses[work.WorkID] = work.Status
	}
	for workID, status := range obs.RelatedStatus {
		if workID == "" || status == "" {
			continue
		}
		if _, listed := statuses[workID]; listed {
			continue
		}
		statuses[workID] = status
	}
	return statuses
}

// dependenciesSatisfied reports whether every dependency of work is done. A
// dependency of unknown state leaves the item out of the batch, which is the
// same decision HiveWork takes for a dependency missing from its graph.
func dependenciesSatisfied(work WorkObservation, statuses map[string]string) bool {
	for _, dependency := range work.DependsOn {
		if dependency == work.WorkID {
			return false
		}
		if statuses[dependency] != WorkStatusDone {
			return false
		}
	}
	return true
}

// conflictsWithInFlight reports whether the scope of work overlaps a work item
// that is already claimed. An item without a declared scope overlaps nothing, so
// it is never held back here.
func conflictsWithInFlight(work WorkObservation, inFlight []WorkObservation) bool {
	for _, other := range inFlight {
		if other.WorkID == work.WorkID {
			continue
		}
		if scopesOverlap(work.ScopePaths, other.ScopePaths) {
			return true
		}
	}
	return false
}

// dispatchRank orders parallel batch candidates the way HiveWork ranks the work
// it dispatches: the higher priority wins, and an unknown priority sits in the
// middle, like an item of normal priority.
func dispatchRank(priority string) int {
	switch priority {
	case "high":
		return 2
	case "normal":
		return 1
	case "low":
		return 0
	default:
		return 1
	}
}

// priorityRank orders the protocol priorities, larger meaning more urgent.
func priorityRank(priority protocol.Priority) int {
	switch priority {
	case protocol.PriorityUrgent:
		return 3
	case protocol.PriorityHigh:
		return 2
	case protocol.PriorityNormal:
		return 1
	default:
		return 0
	}
}

// plural returns the English plural suffix of a count.
func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
