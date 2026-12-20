package intellect

import (
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Engine knobs. They bound how loudly one observation may speak.
const (
	// DefaultThrottleWindow is the window the per window ceiling counts over.
	DefaultThrottleWindow = 30 * time.Second
	// DefaultMaxPerWindow is the number of directives one throttle window may
	// publish. A call that would exceed it publishes nothing and leaves the
	// findings for a later window, so an observation that changes on every tick
	// still cannot flood the event stream.
	DefaultMaxPerWindow = 6
	// ContextUsageFreshness bounds the age of a usage snapshot the context
	// pressure rule speaks about. A snapshot older than this is stale: the
	// window it describes moved on, and a repeated evaluation of the same old
	// sample would keep raising a pressure the human already resolved.
	ContextUsageFreshness = 10 * time.Minute
)

// directiveIDPrefix starts every directive id the engine assigns.
const directiveIDPrefix = "intellect-"

// Engine turns Observations into protocol.IntellectDirective values.
//
// An Engine is safe for concurrent use: the dedupe bookkeeping, the throttle
// window and the id sequence live behind one mutex, so a caller may evaluate
// from its own goroutine while a test evaluates the same engine.
//
// The zero value is not usable; build one with New.
type Engine struct {
	mu       sync.Mutex
	now      func() time.Time
	rules    []Rule
	inferrer Inferrer

	// silenced maps one dedupe key to the instant until which a repeat of that
	// key stays suppressed. The entry is the expiry of the directive the key
	// produced, so the map never outlives the directives it stands for.
	silenced map[string]time.Time

	// pillKey and pillUntil stand for the one suggestion pill the window may show
	// at a time: while the published pill is still valid no other tier 1 finding
	// takes its place, so a client never shows two pills at once.
	pillKey   string
	pillUntil time.Time
	// lastPillKey names the key that holds or held the pill slot last. When the
	// slot frees, the engine hands it to another candidate first, so one key
	// that keeps qualifying can never starve the others; only when it is the
	// sole candidate does the key take the slot again.
	lastPillKey string
	// contextFreshness bounds the age of a usage snapshot, so a stale sample
	// cannot keep firing context pressure. A non positive value keeps every
	// sample.
	contextFreshness time.Duration

	// windowStart and windowCount implement the throttle: windowCount
	// directives were published since windowStart, and the window restarts once
	// it is throttleWindow old.
	windowStart  time.Time
	windowCount  int
	windowLength time.Duration
	maxPerWindow int

	// seq numbers the directive ids the engine assigns.
	seq uint64
}

// Option configures one Engine.
type Option func(*Engine)

// WithClock replaces the clock the engine reads. A nil clock keeps time.Now.
func WithClock(now func() time.Time) Option {
	return func(e *Engine) {
		if now != nil {
			e.now = now
		}
	}
}

// WithRules replaces the rule set of the engine. Calling it without a rule
// removes every rule, which leaves an engine that only publishes what its
// Inferrer suggests.
func WithRules(rules ...Rule) Option {
	return func(e *Engine) {
		if len(rules) == 0 {
			e.rules = nil
			return
		}
		e.rules = append([]Rule(nil), rules...)
	}
}

// WithInferrer installs the optional inference extension point. A nil Inferrer
// removes it again; the engine then runs on its deterministic rules alone.
func WithInferrer(inferrer Inferrer) Option {
	return func(e *Engine) {
		e.inferrer = inferrer
	}
}

// WithContextFreshness replaces how old a usage snapshot may be before the
// engine drops it. A non positive duration keeps every snapshot, which a test
// uses to drive the rule without a clock.
func WithContextFreshness(freshness time.Duration) Option {
	return func(e *Engine) {
		e.contextFreshness = freshness
	}
}

// WithThrottle replaces the throttle window and its ceiling. A non positive
// window or ceiling keeps the default of that knob.
func WithThrottle(window time.Duration, maxPerWindow int) Option {
	return func(e *Engine) {
		if window > 0 {
			e.windowLength = window
		}
		if maxPerWindow > 0 {
			e.maxPerWindow = maxPerWindow
		}
	}
}

// New builds an engine over the default rules. Without options it reads the wall
// clock, runs DefaultRules and has no Inferrer, which is the zero LLM setup the
// daemon ships.
func New(opts ...Option) *Engine {
	e := &Engine{
		now:              time.Now,
		rules:            DefaultRules(),
		silenced:         make(map[string]time.Time),
		windowLength:     DefaultThrottleWindow,
		maxPerWindow:     DefaultMaxPerWindow,
		contextFreshness: ContextUsageFreshness,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(e)
		}
	}
	return e
}

// Rules reports the rule ids the engine evaluates, in the order it evaluates
// them.
func (e *Engine) Rules() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, 0, len(e.rules))
	for _, rule := range e.rules {
		if rule == nil {
			continue
		}
		out = append(out, rule.ID())
	}
	return out
}

// Inferrer reports the installed inference source, or nil when the engine runs
// on its deterministic rules alone.
func (e *Engine) Inferrer() Inferrer {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.inferrer
}

// Silenced reports how many dedupe keys the engine still suppresses. A caller
// uses it to observe that the bookkeeping of an expired directive is gone.
func (e *Engine) Silenced() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.silenced)
}

// Evaluate runs every rule over one observation and returns the directives that
// survived dedupe, the tier 1 ceiling, the throttle window and validation.
//
// The findings are ordered by the rule rank (RuleRank), then by priority, then
// by dedupe key, so a caller that renders the result in order shows the most
// important nudge first. Usage snapshots older than the freshness window are
// dropped before the rules see them. At most one tier 1 finding is published per
// evaluation, and none while the pill it already published is still valid,
// because the window shows one suggestion pill at a time; the slot frees itself
// when that pill expires. The freed slot goes to the best candidate that is not
// the pill of the previous round, so two findings of the same rank take turns
// instead of one of them holding the slot forever.
func (e *Engine) Evaluate(obs Observation) []protocol.IntellectDirective {
	e.mu.Lock()
	defer e.mu.Unlock()

	now := e.now()
	e.pruneLocked(now)

	findings := e.collectLocked(e.freshObservationLocked(obs, now))
	if len(findings) == 0 {
		return nil
	}
	sortFindings(findings)

	pillBusy := e.pillKey != "" && now.Before(e.pillUntil)
	pillTaken := false
	// The pill of the previous round goes last: while any other tier 1 candidate
	// is eligible, the slot is reserved for that one, so two findings of the same
	// rank take turns instead of one of them holding the slot forever. A key that
	// is the only candidate still gets its own slot back.
	rotated := false
	for _, finding := range findings {
		if finding.Tier != protocol.IntellectTierSuggestion || e.silencedLocked(finding.DedupeKey, now) {
			continue
		}
		if finding.DedupeKey != e.lastPillKey {
			rotated = true
			break
		}
	}

	directives := make([]protocol.IntellectDirective, 0, len(findings))
	for _, finding := range findings {
		if e.silencedLocked(finding.DedupeKey, now) {
			continue
		}
		if finding.Tier == protocol.IntellectTierSuggestion {
			if pillBusy || pillTaken {
				continue
			}
			if rotated && finding.DedupeKey == e.lastPillKey {
				continue
			}
		}
		directive, ok := e.directiveLocked(finding, now)
		if !ok {
			continue
		}
		if !e.spendLocked(now) {
			break
		}
		if finding.Tier == protocol.IntellectTierSuggestion {
			e.pillKey, e.pillUntil = finding.DedupeKey, directive.ExpiresAt
			e.lastPillKey = finding.DedupeKey
			pillTaken = true
		}
		e.silenced[finding.DedupeKey] = directive.ExpiresAt
		directives = append(directives, directive)
	}
	return directives
}

// silencedLocked reports whether a directive with this dedupe key is still
// valid, so the engine stays quiet about a finding it already published.
func (e *Engine) silencedLocked(key string, now time.Time) bool {
	until, ok := e.silenced[key]
	return ok && now.Before(until)
}

// freshObservationLocked drops the usage snapshots older than the freshness
// window, so a stale sample cannot keep firing context pressure. A snapshot
// without a timestamp is kept: the caller did not report an age, and a rule
// driven by a test fixture carries none. The observation is a copy, so the
// caller keeps its own slice untouched.
func (e *Engine) freshObservationLocked(obs Observation, now time.Time) Observation {
	if e.contextFreshness <= 0 || len(obs.Contexts) == 0 {
		return obs
	}
	fresh := make([]ContextObservation, 0, len(obs.Contexts))
	for _, ctx := range obs.Contexts {
		if ctx.UpdatedAt.IsZero() || now.Sub(ctx.UpdatedAt) <= e.contextFreshness {
			fresh = append(fresh, ctx)
		}
	}
	obs.Contexts = fresh
	return obs
}

// collectLocked runs the rules and the optional Inferrer and keeps only the
// findings that can become a valid directive.
func (e *Engine) collectLocked(obs Observation) []Finding {
	var findings []Finding
	for _, rule := range e.rules {
		if rule == nil {
			continue
		}
		for _, finding := range rule.Evaluate(obs) {
			if normalized, ok := normalizeFinding(finding, obs); ok {
				findings = append(findings, normalized)
			}
		}
	}
	if e.inferrer != nil {
		for _, finding := range e.inferrer.Suggest(obs) {
			if normalized, ok := normalizeFinding(finding, obs); ok {
				findings = append(findings, normalized)
			}
		}
	}
	return findings
}

// normalizeFinding fills the defaults a finding may leave open and reports
// whether the finding names everything a valid directive needs. It cannot tell a
// tier a rule left out from an intended tier 0, because tier 0 is the zero value
// of protocol.IntellectTier and a valid tier, so the tier is a required part of
// every rule and the rule tests pin the tier each case produces.
func normalizeFinding(finding Finding, obs Observation) (Finding, bool) {
	if finding.ProjectID == "" {
		finding.ProjectID = obs.ProjectID
	}
	if finding.TTL <= 0 {
		finding.TTL = defaultTTL(finding.RuleID)
	}
	switch {
	case finding.RuleID == "":
		return finding, false
	case finding.ProjectID == "":
		return finding, false
	case finding.DedupeKey == "":
		return finding, false
	case finding.Action == "":
		return finding, false
	case finding.Reason == "":
		return finding, false
	}
	if !finding.Tier.IsValid() || !finding.Priority.IsValid() || !finding.TargetArea.IsValid() {
		return finding, false
	}
	return finding, true
}

// defaultTTL reports the lifetime of a rule, or DefaultTTL for a rule this
// package does not know, for example one an Inferrer suggests.
func defaultTTL(ruleID string) time.Duration {
	switch ruleID {
	case RuleVerifyFailed:
		return VerifyFailedTTL
	case RuleReviewReady:
		return ReviewReadyTTL
	case RuleContextPressure:
		return ContextPressureTTL
	case RuleHumanGateWaiting:
		return HumanGateTTL
	case RuleDisjointBatchReady:
		return DisjointBatchTTL
	default:
		return DefaultTTL
	}
}

// directiveLocked turns one finding into the directive it publishes and reports
// whether the result passes protocol validation. A finding that does not, for
// example one carrying markup the protocol refuses, is dropped instead of
// reaching a client.
func (e *Engine) directiveLocked(finding Finding, now time.Time) (protocol.IntellectDirective, bool) {
	e.seq++
	directive := protocol.IntellectDirective{
		ID:         fmt.Sprintf("%s%s-%d", directiveIDPrefix, finding.RuleID, e.seq),
		ProjectID:  finding.ProjectID,
		Tier:       finding.Tier,
		RuleID:     finding.RuleID,
		Priority:   finding.Priority,
		TargetArea: finding.TargetArea,
		Action:     finding.Action,
		Reason:     finding.Reason,
		DedupeKey:  finding.DedupeKey,
		ExpiresAt:  now.Add(finding.TTL).UTC(),
	}
	if err := directive.Validate(); err != nil {
		return protocol.IntellectDirective{}, false
	}
	return directive, true
}

// pruneLocked drops every dedupe entry whose directive expired, so a daemon
// that runs for weeks keeps a map that only holds live directives. The pill it
// holds is released the same way, which frees the slot for the next finding;
// lastPillKey survives, so the slot goes to another candidate first.
func (e *Engine) pruneLocked(now time.Time) int {
	dropped := 0
	for key, until := range e.silenced {
		if !now.Before(until) {
			delete(e.silenced, key)
			dropped++
		}
	}
	if e.pillKey != "" && !now.Before(e.pillUntil) {
		e.pillKey, e.pillUntil = "", time.Time{}
	}
	return dropped
}

// spendLocked charges one directive against the throttle window and reports
// whether the window still had room. The window restarts once it is
// windowLength old, so a suppressed finding is free to publish in the next one.
func (e *Engine) spendLocked(now time.Time) bool {
	if e.windowStart.IsZero() || !now.Before(e.windowStart.Add(e.windowLength)) {
		e.windowStart = now
		e.windowCount = 0
	}
	if e.windowCount >= e.maxPerWindow {
		return false
	}
	e.windowCount++
	return true
}

// sortFindings orders findings by rule rank, then by the more urgent priority,
// then by dedupe key, so the caps and the returned directive slice are stable
// for one observation.
func sortFindings(findings []Finding) {
	sort.SliceStable(findings, func(i, j int) bool {
		left, right := findings[i], findings[j]
		if l, r := RuleRank(left.RuleID), RuleRank(right.RuleID); l != r {
			return l < r
		}
		if l, r := priorityRank(left.Priority), priorityRank(right.Priority); l != r {
			return l > r
		}
		if left.DedupeKey != right.DedupeKey {
			return left.DedupeKey < right.DedupeKey
		}
		return left.RuleID < right.RuleID
	})
}
