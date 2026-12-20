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
// the deck straight to its failing output; every other failure stays a tier 1
// pill.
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
		if work.WorkID == obs.SelectedWorkID {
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
// review touches a high risk change the rule escalates to tier 2, so the
// desktop may switch the deck to the diff; otherwise it stays a tier 0 hint
// that moves nothing.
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
		tier = protocol.IntellectTierInterrupt
		reason = fmt.Sprintf("work %s is ready for review with high risk changes; switch to its diff", work.WorkID)
		if files := len(work.ReviewHighRiskFiles); files > 0 {
			reason = fmt.Sprintf("work %s is ready for review with %d high risk file%s; switch to its diff",
				work.WorkID, files, plural(files))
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
// action of a nearly full window is to shrink it.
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

// DisjointBatchReadyRule reports the open work items of one project whose scope
// paths no longer conflict, once there are at least MinParallelBatch of them.
// It is a tier 0 hint: the board header states the count quietly and nothing
// moves.
type DisjointBatchReadyRule struct{}

// ID reports the rule id.
func (DisjointBatchReadyRule) ID() string { return RuleDisjointBatchReady }

// Evaluate returns at most one finding per project.
func (DisjointBatchReadyRule) Evaluate(obs Observation) []Finding {
	byProject := make(map[string][]WorkObservation, len(obs.Work))
	projects := make([]string, 0, len(obs.Work))
	for _, work := range obs.Work {
		if work.Status != WorkStatusOpen || work.WorkID == "" || work.ProjectID == "" {
			continue
		}
		// A work item that names no scope claims the whole tree, so it can never
		// be part of a batch that is declared safe to run in parallel.
		if len(normalizeScopePaths(work.ScopePaths)) == 0 {
			continue
		}
		if _, seen := byProject[work.ProjectID]; !seen {
			projects = append(projects, work.ProjectID)
		}
		byProject[work.ProjectID] = append(byProject[work.ProjectID], work)
	}
	sort.Strings(projects)

	findings := make([]Finding, 0, len(projects))
	for _, projectID := range projects {
		batch := maxDisjointBatch(byProject[projectID])
		if len(batch) < MinParallelBatch {
			continue
		}
		ids := make([]string, 0, len(batch))
		for _, work := range batch {
			ids = append(ids, work.WorkID)
		}
		findings = append(findings, Finding{
			RuleID:     RuleDisjointBatchReady,
			ProjectID:  projectID,
			Tier:       protocol.IntellectTierHint,
			Priority:   protocol.PriorityLow,
			TargetArea: protocol.IntellectAreaKanban,
			Action:     ActionShowParallelBatch,
			Reason: fmt.Sprintf("%d open work items can run in parallel safely: %s",
				len(ids), strings.Join(ids, ", ")),
			DedupeKey: RuleDisjointBatchReady + ":" + projectID + ":" + strings.Join(ids, ","),
			TTL:       DisjointBatchTTL,
		})
	}
	return findings
}

// maxDisjointBatch returns a largest subset of works whose scopes are pairwise
// disjoint. The search is exhaustive but budgeted, and it keeps the
// lexicographically first batch among the ones of equal size, so the same board
// always yields the same batch and the same dedupe key.
func maxDisjointBatch(works []WorkObservation) []WorkObservation {
	sorted := append([]WorkObservation(nil), works...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].WorkID < sorted[j].WorkID })

	var best []WorkObservation
	budget := maxBatchSearchNodes
	var search func(start int, current []WorkObservation)
	search = func(start int, current []WorkObservation) {
		if budget <= 0 {
			return
		}
		budget--
		if len(current) > len(best) {
			best = append([]WorkObservation(nil), current...)
		}
		for i := start; i < len(sorted); i++ {
			if budget <= 0 {
				return
			}
			if !disjointFromBatch(current, sorted[i]) {
				continue
			}
			search(i+1, append(current, sorted[i]))
		}
	}
	search(0, nil)
	return best
}

// maxBatchSearchNodes bounds the exhaustive batch search, so a board with many
// open items cannot turn one evaluation into an unbounded walk. When the budget
// runs out the best batch found so far is reported.
const maxBatchSearchNodes = 4096

// disjointFromBatch reports whether a work item conflicts with none of the
// items already chosen.
func disjointFromBatch(batch []WorkObservation, candidate WorkObservation) bool {
	for _, chosen := range batch {
		if scopesOverlap(chosen.ScopePaths, candidate.ScopePaths) {
			return false
		}
	}
	return true
}

// normalizeScopePaths trims every pattern and drops the empty ones.
func normalizeScopePaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		if normalized := normalizeScope(path); normalized != "" {
			out = append(out, normalized)
		}
	}
	return out
}

// normalizeScope turns one scope pattern into its comparable form: separators
// are unified, a leading "./" and a trailing directory marker are dropped, so
// "honeycomb/internal/intellect/" and "honeycomb/internal/intellect" name the
// same directory.
func normalizeScope(path string) string {
	normalized := strings.TrimSpace(path)
	normalized = strings.ReplaceAll(normalized, "\\", "/")
	for {
		trimmed := normalized
		trimmed = strings.TrimPrefix(trimmed, "./")
		trimmed = strings.TrimSuffix(trimmed, "/")
		trimmed = strings.TrimSuffix(trimmed, "/**")
		trimmed = strings.TrimSuffix(trimmed, "/*")
		if trimmed == normalized {
			return normalized
		}
		normalized = trimmed
	}
}

// scopesOverlap reports whether two scope path lists can touch the same file.
// A list without a pattern claims the whole tree, so it overlaps everything;
// that keeps an item without a scope out of every parallel safe batch.
func scopesOverlap(a, b []string) bool {
	left, right := normalizeScopePaths(a), normalizeScopePaths(b)
	if len(left) == 0 || len(right) == 0 {
		return true
	}
	for _, pa := range left {
		for _, pb := range right {
			if patternsOverlap(pa, pb) {
				return true
			}
		}
	}
	return false
}

// patternsOverlap compares two scope patterns segment by segment: two patterns
// overlap when every shared leading segment can name the same directory. One
// pattern running out first means it names a parent or a child of the other, so
// the two overlap as well.
func patternsOverlap(a, b string) bool {
	left, right := strings.Split(a, "/"), strings.Split(b, "/")
	shared := len(left)
	if len(right) < shared {
		shared = len(right)
	}
	for i := 0; i < shared; i++ {
		if !segmentsOverlap(left[i], right[i]) {
			return false
		}
	}
	return true
}

// segmentsOverlap reports whether two path segments can name the same file. A
// segment that carries a glob character on either side is treated as
// overlapping, which errs on the side of never reporting two items as parallel
// safe.
func segmentsOverlap(a, b string) bool {
	if a == b {
		return true
	}
	return strings.ContainsAny(a, "*?[") || strings.ContainsAny(b, "*?[")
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
