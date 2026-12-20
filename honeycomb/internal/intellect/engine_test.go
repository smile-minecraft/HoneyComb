package intellect

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// fullObservation builds one observation that every default rule has something
// to say about: a waiting decision, a failing verification, a context at the
// threshold, the selected work in review, and two open items that can run in
// parallel.
func fullObservation() Observation {
	review := openWork("work-review", "honeycomb/review")
	review.Status = WorkStatusReview
	review.ReviewHighRisk = true

	return Observation{
		ProjectID:          testProjectID,
		SelectedWorkID:     review.WorkID,
		SelectionConfirmed: true,
		Work: []WorkObservation{
			review,
			failingWork("work-fail", "sig-1"),
			openWork("work-open-a", "honeycomb/a"),
			openWork("work-open-b", "honeycomb/b"),
		},
		Contexts: []ContextObservation{
			{SessionID: "sess-1", ProjectID: testProjectID, Percent: 84},
		},
		Gates: []GateObservation{
			{GateID: "card-1", Kind: GateApproval, ProjectID: testProjectID, Priority: "high", WorkID: review.WorkID},
		},
	}
}

// TestEngineDefaultsToTheFiveRulesWithoutAnInferrer pins the zero LLM setup: an
// engine built without options runs the five deterministic rules and installs no
// inference source.
func TestEngineDefaultsToTheFiveRulesWithoutAnInferrer(t *testing.T) {
	engine := New()
	got := engine.Rules()
	want := []string{RuleHumanGateWaiting, RuleVerifyFailed, RuleContextPressure, RuleReviewReady, RuleDisjointBatchReady}
	if len(got) != len(want) {
		t.Fatalf("rules = %v, want %v", got, want)
	}
	for i, ruleID := range want {
		if got[i] != ruleID {
			t.Fatalf("rule %d = %q, want %q", i, got[i], ruleID)
		}
	}
	if engine.Inferrer() != nil {
		t.Fatalf("inferrer = %v, want none", engine.Inferrer())
	}
}

// TestEnginePublishesValidDirectivesForEveryRule pins that one observation
// yields one directive per surviving rule, that every directive passes the
// protocol validation, and that only one of them is a tier 1 pill.
func TestEnginePublishesValidDirectivesForEveryRule(t *testing.T) {
	clock := newTestClock()
	engine := New(WithClock(clock.now))
	directives := engine.Evaluate(fullObservation())
	for _, directive := range directives {
		requireValidDirective(t, directive)
	}
	pills := 0
	for _, directive := range directives {
		if directive.Tier == protocol.IntellectTierSuggestion {
			pills++
		}
	}
	if pills != 1 {
		t.Fatalf("tier 1 directives = %d, want exactly one pill per evaluation (%+v)", pills, directives)
	}
	gate := directiveOfRule(t, directives, RuleHumanGateWaiting)
	if gate.Tier != protocol.IntellectTierSuggestion {
		t.Fatalf("human gate tier = %d, want the pill", gate.Tier)
	}
	if gate.Priority != protocol.PriorityUrgent {
		t.Fatalf("human gate priority = %q, want urgent", gate.Priority)
	}
	review := directiveOfRule(t, directives, RuleReviewReady)
	if review.Tier != protocol.IntellectTierInterrupt {
		t.Fatalf("high risk review tier = %d, want tier 2", review.Tier)
	}
	batch := directiveOfRule(t, directives, RuleDisjointBatchReady)
	if batch.Tier != protocol.IntellectTierHint {
		t.Fatalf("parallel batch tier = %d, want tier 0", batch.Tier)
	}
	if !review.ExpiresAt.Equal(testBaseTime.Add(ReviewReadyTTL)) {
		t.Fatalf("review expires at %s, want %s", review.ExpiresAt, testBaseTime.Add(ReviewReadyTTL))
	}
}

// TestEngineKeepsTheMostImportantTierOneFinding pins the pill order: the
// waiting human wins over the failing verification, the context pressure and the
// parallel batch of one observation.
func TestEngineKeepsTheMostImportantTierOneFinding(t *testing.T) {
	projectID := testProjectID
	clock := newTestClock()
	engine := New(WithClock(clock.now))
	directives := engine.Evaluate(Observation{
		ProjectID: projectID,
		Work: []WorkObservation{
			failingWork("work-fail", "sig-1"),
			openWork("work-open-a", "honeycomb/a"),
			openWork("work-open-b", "honeycomb/b"),
		},
		Contexts: []ContextObservation{{SessionID: "sess-1", ProjectID: projectID, Percent: 91}},
		Gates:    []GateObservation{{GateID: "card-1", Kind: GateApproval, ProjectID: projectID, Priority: "high"}},
	})
	var pills []protocol.IntellectDirective
	for _, directive := range directives {
		if directive.Tier == protocol.IntellectTierSuggestion {
			pills = append(pills, directive)
		}
	}
	if len(pills) != 1 {
		t.Fatalf("tier 1 directives = %d, want 1 (%+v)", len(pills), directives)
	}
	if pills[0].RuleID != RuleHumanGateWaiting {
		t.Fatalf("pill rule = %q, want %q", pills[0].RuleID, RuleHumanGateWaiting)
	}

	// Without the waiting human the failing verification takes the pill.
	clock2 := newTestClock()
	next := New(WithClock(clock2.now))
	withoutGate := next.Evaluate(Observation{
		ProjectID: projectID,
		Work:      []WorkObservation{failingWork("work-fail", "sig-1")},
		Contexts:  []ContextObservation{{SessionID: "sess-1", ProjectID: projectID, Percent: 91}},
	})
	if pill := onlyPill(t, withoutGate); pill.RuleID != RuleVerifyFailed {
		t.Fatalf("pill rule = %q, want %q", pill.RuleID, RuleVerifyFailed)
	}

	// Without the failure the context pressure takes the pill.
	clock3 := newTestClock()
	pressure := New(WithClock(clock3.now))
	withoutFailure := pressure.Evaluate(Observation{
		ProjectID: projectID,
		Contexts:  []ContextObservation{{SessionID: "sess-1", ProjectID: projectID, Percent: 91}},
		Work:      []WorkObservation{openWork("work-open-a", "honeycomb/a"), openWork("work-open-b", "honeycomb/b")},
	})
	if pill := onlyPill(t, withoutFailure); pill.RuleID != RuleContextPressure {
		t.Fatalf("pill rule = %q, want %q", pill.RuleID, RuleContextPressure)
	}
}

// onlyPill reports the single tier 1 directive of a result.
func onlyPill(t *testing.T, directives []protocol.IntellectDirective) protocol.IntellectDirective {
	t.Helper()
	var pills []protocol.IntellectDirective
	for _, directive := range directives {
		if directive.Tier == protocol.IntellectTierSuggestion {
			pills = append(pills, directive)
		}
	}
	if len(pills) != 1 {
		t.Fatalf("tier 1 directives = %d, want 1 (%+v)", len(pills), directives)
	}
	return pills[0]
}

// TestEngineDeduplicatesOneObservation pins that the same observation evaluated
// again publishes nothing until its directive expired.
func TestEngineDeduplicatesOneObservation(t *testing.T) {
	clock := newTestClock()
	engine := New(WithClock(clock.now))
	obs := fullObservation()

	first := engine.Evaluate(obs)
	if len(first) == 0 {
		t.Fatal("the first evaluation published nothing")
	}
	if silenced := engine.Silenced(); silenced != len(first) {
		t.Fatalf("silenced keys = %d, want %d", silenced, len(first))
	}
	for i := 0; i < 5; i++ {
		if again := engine.Evaluate(obs); len(again) != 0 {
			t.Fatalf("evaluation %d republished %+v, want silence while the directives are valid", i+2, again)
		}
	}
}

// TestEngineForgetsExpiredDirectives pins the expiry: once a directive expired
// its dedupe entry is dropped, the bookkeeping shrinks again, and the same
// observation speaks once more.
func TestEngineForgetsExpiredDirectives(t *testing.T) {
	clock := newTestClock()
	engine := New(WithClock(clock.now))
	obs := Observation{
		ProjectID: testProjectID,
		Contexts:  []ContextObservation{{SessionID: "sess-1", ProjectID: testProjectID, Percent: 85}},
	}
	if published := engine.Evaluate(obs); len(published) != 1 {
		t.Fatalf("published = %d, want 1", len(published))
	}
	if silenced := engine.Silenced(); silenced != 1 {
		t.Fatalf("silenced keys = %d, want 1", silenced)
	}

	clock.advance(ContextPressureTTL - time.Second)
	if published := engine.Evaluate(obs); len(published) != 0 {
		t.Fatalf("published = %d one second before expiry, want 0", len(published))
	}
	if silenced := engine.Silenced(); silenced != 1 {
		t.Fatalf("silenced keys = %d before expiry, want 1", silenced)
	}

	clock.advance(2 * time.Second)
	if silenced := engine.Silenced(); silenced != 1 {
		t.Fatalf("silenced keys = %d, want the entry to survive until evaluated", silenced)
	}
	// An observation without any pressure prunes the expired state and stays
	// silent.
	if published := engine.Evaluate(Observation{ProjectID: testProjectID}); len(published) != 0 {
		t.Fatalf("published = %+v, want nothing", published)
	}
	if silenced := engine.Silenced(); silenced != 0 {
		t.Fatalf("silenced keys = %d after expiry, want 0", silenced)
	}
	if published := engine.Evaluate(obs); len(published) != 1 {
		t.Fatalf("published = %d after the directive expired, want 1", len(published))
	}
}

// TestEngineThrottlesTheWindow pins the ceiling that bounds the event stream:
// more fresh observations than the window allows publish only up to the ceiling,
// and the rest wait for the next window instead of being lost.
func TestEngineThrottlesTheWindow(t *testing.T) {
	clock := newTestClock()
	engine := New(WithClock(clock.now), WithThrottle(time.Minute, 2))

	published := 0
	for _, workID := range []string{"work-a", "work-b", "work-c", "work-d"} {
		// The selected failure is a tier 2 directive, so it competes with the
		// other failures for the throttle window rather than for the one pill.
		obs := Observation{
			ProjectID:          testProjectID,
			SelectedWorkID:     workID,
			SelectionConfirmed: true,
			Work:               []WorkObservation{failingWork(workID, "sig-"+workID)},
		}
		published += len(engine.Evaluate(obs))
	}
	if published != 2 {
		t.Fatalf("published = %d in one window, want the ceiling of 2", published)
	}

	// The window restarts once it is a minute old, so the findings the ceiling
	// held back publish then.
	clock.advance(time.Minute)
	if got := engine.Evaluate(Observation{
		ProjectID:          testProjectID,
		SelectedWorkID:     "work-c",
		SelectionConfirmed: true,
		Work:               []WorkObservation{failingWork("work-c", "sig-work-c")},
	}); len(got) != 1 {
		t.Fatalf("published = %d in the next window, want 1", len(got))
	}
}

// TestEngineDropsInvalidFindings pins the fail-closed path: a finding a client
// could not render never reaches the event stream.
func TestEngineDropsInvalidFindings(t *testing.T) {
	cases := []struct {
		name    string
		finding Finding
	}{
		{
			name: "no reason",
			finding: Finding{
				RuleID: "custom", ProjectID: testProjectID, Tier: protocol.IntellectTierHint,
				Priority: protocol.PriorityLow, TargetArea: protocol.IntellectAreaKanban,
				Action: "kanban.refresh", DedupeKey: "custom:1",
			},
		},
		{
			name: "no action",
			finding: Finding{
				RuleID: "custom", ProjectID: testProjectID, Tier: protocol.IntellectTierHint,
				Priority: protocol.PriorityLow, TargetArea: protocol.IntellectAreaKanban,
				Reason: "a reason", DedupeKey: "custom:1",
			},
		},
		{
			name: "no dedupe key",
			finding: Finding{
				RuleID: "custom", ProjectID: testProjectID, Tier: protocol.IntellectTierHint,
				Priority: protocol.PriorityLow, TargetArea: protocol.IntellectAreaKanban,
				Action: "kanban.refresh", Reason: "a reason",
			},
		},
		{
			name: "unknown tier",
			finding: Finding{
				RuleID: "custom", ProjectID: testProjectID, Tier: protocol.IntellectTier(7),
				Priority: protocol.PriorityLow, TargetArea: protocol.IntellectAreaKanban,
				Action: "kanban.refresh", Reason: "a reason", DedupeKey: "custom:1",
			},
		},
		{
			name: "project the observation cannot fill",
			finding: Finding{
				RuleID: "custom", Tier: protocol.IntellectTierHint,
				Priority: protocol.PriorityLow, TargetArea: protocol.IntellectAreaKanban,
				Action: "kanban.refresh", Reason: "a reason", DedupeKey: "custom:1",
			},
		},
		{
			name: "markup the protocol refuses",
			finding: Finding{
				RuleID: "custom", ProjectID: testProjectID, Tier: protocol.IntellectTierHint,
				Priority: protocol.PriorityLow, TargetArea: protocol.IntellectAreaKanban,
				Action: "kanban.refresh", Reason: "<script>alert(1)</script>", DedupeKey: "custom:1",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine := New(WithClock(newTestClock().now), WithRules(RuleFunc{
				RuleID:       "custom",
				RuleEvaluate: func(Observation) []Finding { return []Finding{tc.finding} },
			}))
			if published := engine.Evaluate(Observation{}); len(published) != 0 {
				t.Fatalf("published = %+v, want the invalid finding dropped", published)
			}
		})
	}
}

// TestEngineAcceptsAWellFormedCustomFinding pins that a rule the package does
// not know still publishes, with the lifetime and the project of the observation
// it left open.
func TestEngineAcceptsAWellFormedCustomFinding(t *testing.T) {
	engine := New(WithClock(newTestClock().now), WithRules(RuleFunc{
		RuleID: "custom",
		RuleEvaluate: func(Observation) []Finding {
			return []Finding{{
				RuleID: "custom", Tier: protocol.IntellectTierHint,
				Priority: protocol.PriorityLow, TargetArea: protocol.IntellectAreaKanban,
				Action: "kanban.refresh", Reason: "the board can be refreshed", DedupeKey: "custom:1",
			}}
		},
	}))
	published := engine.Evaluate(Observation{ProjectID: testProjectID})
	if len(published) != 1 {
		t.Fatalf("published = %d, want 1", len(published))
	}
	requireValidDirective(t, published[0])
	if published[0].ProjectID != testProjectID {
		t.Fatalf("project = %q, want the project of the observation", published[0].ProjectID)
	}
	if !published[0].ExpiresAt.Equal(testBaseTime.Add(DefaultTTL)) {
		t.Fatalf("expires at %s, want the default lifetime %s", published[0].ExpiresAt, testBaseTime.Add(DefaultTTL))
	}
}

// TestEngineRunsTheOptionalInferrer pins the extension point: an engine without
// rules publishes what its Inferrer suggests, and the same dedupe and tier
// ceiling apply to it.
func TestEngineRunsTheOptionalInferrer(t *testing.T) {
	clock := newTestClock()
	suggests := 0
	engine := New(
		WithClock(clock.now),
		WithRules(),
		WithInferrer(InferrerFunc{
			InferrerName: "test-inferrer",
			Infer: func(Observation) []Finding {
				second := Finding{
					RuleID: "inferred", ProjectID: testProjectID, Tier: protocol.IntellectTierSuggestion,
					Priority: protocol.PriorityLow, TargetArea: protocol.IntellectAreaUsage,
					Action: "usage.refresh", Reason: "the usage panel can be refreshed", DedupeKey: "inferred:2",
				}
				suggests++
				if suggests > 1 {
					return []Finding{second}
				}
				return []Finding{
					{
						RuleID: "inferred", ProjectID: testProjectID, Tier: protocol.IntellectTierSuggestion,
						Priority: protocol.PriorityNormal, TargetArea: protocol.IntellectAreaKanban,
						Action: "kanban.refresh", Reason: "the board can be refreshed", DedupeKey: "inferred:1",
					},
					second,
				}
			},
		}),
	)
	if rules := engine.Rules(); len(rules) != 0 {
		t.Fatalf("rules = %v, want none", rules)
	}
	if engine.Inferrer() == nil || engine.Inferrer().Name() != "test-inferrer" {
		t.Fatalf("inferrer = %v, want the installed one", engine.Inferrer())
	}

	published := engine.Evaluate(Observation{ProjectID: testProjectID})
	if len(published) != 1 {
		t.Fatalf("published = %d, want the single pill the ceiling allows", len(published))
	}
	requireValidDirective(t, published[0])
	if published[0].DedupeKey != "inferred:1" {
		t.Fatalf("dedupe key = %q, want the more urgent finding", published[0].DedupeKey)
	}
	if again := engine.Evaluate(Observation{ProjectID: testProjectID}); len(again) != 0 {
		t.Fatalf("second evaluation published %+v, want silence while the pill is held", again)
	}

	// Once the suggested pill expired, the finding the ceiling held back takes
	// the slot.
	clock.advance(DefaultTTL)
	next := engine.Evaluate(Observation{ProjectID: testProjectID})
	if len(next) != 1 || next[0].DedupeKey != "inferred:2" {
		t.Fatalf("published = %+v, want the suppressed second finding", next)
	}
}

// TestEngineHoldsTheSinglePillUntilItExpires pins the pill ceiling across
// evaluations: while the published pill is valid no other tier 1 finding takes
// the slot, and once it expired the next finding inherits it.
func TestEngineHoldsTheSinglePillUntilItExpires(t *testing.T) {
	clock := newTestClock()
	engine := New(WithClock(clock.now))

	gate := Observation{
		ProjectID: testProjectID,
		Gates:     []GateObservation{{GateID: "card-1", Kind: GateApproval, ProjectID: testProjectID, Priority: "high"}},
	}
	if published := engine.Evaluate(gate); len(published) != 1 {
		t.Fatalf("published = %d, want the human gate pill", len(published))
	}

	failure := Observation{ProjectID: testProjectID, Work: []WorkObservation{failingWork("work-fail", "sig-1")}}
	if published := engine.Evaluate(failure); len(published) != 0 {
		t.Fatalf("published = %+v, want nothing while the pill is taken", published)
	}

	// A tier 0 hint still slips through while the pill is held.
	hint := Observation{
		ProjectID: testProjectID,
		Work: []WorkObservation{
			openWork("work-open-a", "honeycomb/a"),
			openWork("work-open-b", "honeycomb/b"),
		},
	}
	if published := engine.Evaluate(hint); len(published) != 1 {
		t.Fatalf("published = %d, want the tier 0 batch hint", len(published))
	}

	clock.advance(HumanGateTTL)
	if published := engine.Evaluate(failure); len(published) != 1 {
		t.Fatalf("published = %d after the pill expired, want the failing verification", len(published))
	}
}

// TestEngineIsSilentWhenNothingObserved pins that an observation without any
// pressure publishes nothing at all.
func TestEngineIsSilentWhenNothingObserved(t *testing.T) {
	engine := New(WithClock(newTestClock().now))
	if published := engine.Evaluate(Observation{
		ProjectID: testProjectID,
		Work:      []WorkObservation{openWork("work-a", "honeycomb/a")},
		Contexts:  []ContextObservation{{SessionID: "sess-1", ProjectID: testProjectID, Percent: 10}},
	}); len(published) != 0 {
		t.Fatalf("published = %+v, want nothing", published)
	}
	if silenced := engine.Silenced(); silenced != 0 {
		t.Fatalf("silenced keys = %d, want 0", silenced)
	}
}

// TestEngineIsSafeForConcurrentEvaluation pins that the bookkeeping lives behind
// the engine mutex: parallel evaluations of one observation race under the race
// detector and still publish each dedupe key exactly once.
func TestEngineIsSafeForConcurrentEvaluation(t *testing.T) {
	clock := &lockedClock{at: testBaseTime}
	engine := New(WithClock(clock.now))
	obs := fullObservation()

	const workers = 8
	const perWorker = 25
	var mu sync.Mutex
	keys := map[string]int{}
	var waitGroup sync.WaitGroup
	waitGroup.Add(workers)
	for worker := 0; worker < workers; worker++ {
		go func() {
			defer waitGroup.Done()
			for i := 0; i < perWorker; i++ {
				for _, directive := range engine.Evaluate(obs) {
					mu.Lock()
					keys[directive.DedupeKey]++
					mu.Unlock()
				}
			}
		}()
	}
	waitGroup.Wait()

	if len(keys) == 0 {
		t.Fatal("parallel evaluation published nothing")
	}
	for key, count := range keys {
		if count != 1 {
			t.Fatalf("dedupe key %q published %d times, want exactly once", key, count)
		}
	}
}

// lockedClock is a thread safe test clock, so the concurrent evaluation test
// runs under the race detector.
type lockedClock struct {
	mu sync.Mutex
	at time.Time
}

// now reports the current instant.
func (c *lockedClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

// TestEngineDirectiveIDsAreUnique pins that every published directive can be
// told apart, so a client can key its own state on the id. The observation
// yields several directives at once, because a board with open work, a waiting
// decision and one project per iteration publishes a hint and a pill together.
func TestEngineDirectiveIDsAreUnique(t *testing.T) {
	clock := newTestClock()
	engine := New(WithClock(clock.now))
	seen := map[string]struct{}{}
	published := 0
	for i := 0; i < 10; i++ {
		// A project per iteration keeps the dedupe keys apart, and the expired
		// pill slot frees the next project's pill.
		projectID := "prj_intellect_" + strings.Repeat("x", i+1)
		obs := Observation{
			ProjectID: projectID,
			Work: []WorkObservation{
				openWorkOfProject("work-a-"+projectID, projectID, "honeycomb/a"),
				openWorkOfProject("work-b-"+projectID, projectID, "honeycomb/b"),
			},
		}
		directives := engine.Evaluate(obs)
		if len(directives) == 0 {
			t.Fatalf("iteration %d published nothing", i)
		}
		for _, directive := range directives {
			published++
			if _, duplicate := seen[directive.ID]; duplicate {
				t.Fatalf("directive id %q was published twice", directive.ID)
			}
			seen[directive.ID] = struct{}{}
			if !strings.HasPrefix(directive.ID, directiveIDPrefix) {
				t.Fatalf("directive id = %q, want the engine prefix", directive.ID)
			}
		}
		clock.advance(DisjointBatchTTL)
	}
	if published != 10 {
		t.Fatalf("published = %d directives, want one tier 0 hint per project", published)
	}
	if len(seen) != published {
		t.Fatalf("distinct ids = %d, want %d", len(seen), published)
	}
}

// TestEngineRotatesTheTierOnePillBetweenTwoWaitingHumans pins the rotation: two
// projects each wait for a human, and the single pill slot alternates between
// them once the held pill expires, so neither project starves.
func TestEngineRotatesTheTierOnePillBetweenTwoWaitingHumans(t *testing.T) {
	clock := newTestClock()
	engine := New(WithClock(clock.now))
	obs := Observation{
		Gates: []GateObservation{
			{GateID: "card-a", Kind: GateApproval, ProjectID: "prj-a", Priority: "normal"},
			{GateID: "card-b", Kind: GateApproval, ProjectID: "prj-b", Priority: "normal"},
		},
	}

	pilled := map[string]int{}
	for round := 0; round < 4; round++ {
		directives := engine.Evaluate(obs)
		var pills []protocol.IntellectDirective
		for _, directive := range directives {
			if directive.Tier == protocol.IntellectTierSuggestion {
				pills = append(pills, directive)
			}
		}
		if len(pills) != 1 {
			t.Fatalf("round %d: tier 1 directives = %d, want 1 (%+v)", round, len(pills), directives)
		}
		requireValidDirective(t, pills[0])
		pilled[pills[0].ProjectID]++
		clock.advance(HumanGateTTL)
	}
	for _, projectID := range []string{"prj-a", "prj-b"} {
		if pilled[projectID] != 2 {
			t.Fatalf("pills of %s = %d, want it to take the slot twice in four rounds (%v)", projectID, pilled[projectID], pilled)
		}
	}
}

// TestEngineRotatesTheTierOnePillBetweenTwoFailures pins the same rotation for
// two verification failures of the same rank: the second failure takes the pill
// once the first one expired, and returns after that.
func TestEngineRotatesTheTierOnePillBetweenTwoFailures(t *testing.T) {
	clock := newTestClock()
	engine := New(WithClock(clock.now))
	obs := Observation{
		ProjectID: testProjectID,
		Work:      []WorkObservation{failingWork("work-a", "sig-a"), failingWork("work-b", "sig-b")},
	}

	var order []string
	for round := 0; round < 4; round++ {
		pill := onlyPill(t, engine.Evaluate(obs))
		if pill.RuleID != RuleVerifyFailed {
			t.Fatalf("round %d: pill rule = %q, want %q", round, pill.RuleID, RuleVerifyFailed)
		}
		requireValidDirective(t, pill)
		order = append(order, pill.DedupeKey)
		clock.advance(VerifyFailedTTL)
	}
	if strings.Contains(order[0], "work-b") {
		t.Fatalf("pill order = %v, want the smaller dedupe key first", order)
	}
	for round := 0; round+1 < len(order); round++ {
		if order[round] == order[round+1] {
			t.Fatalf("pill order = %v, want the slot to alternate between the two failures", order)
		}
	}
}

// TestEngineKeepsTheOnlyCandidateInThePillSlot pins the other half of the
// rotation: a key that is the only candidate takes the slot back after its own
// pill expired, so rotation never silences a lone warning.
func TestEngineKeepsTheOnlyCandidateInThePillSlot(t *testing.T) {
	clock := newTestClock()
	engine := New(WithClock(clock.now))
	obs := Observation{ProjectID: testProjectID, Gates: []GateObservation{
		{GateID: "card-a", Kind: GateApproval, ProjectID: testProjectID, Priority: "high"},
	}}
	if pill := onlyPill(t, engine.Evaluate(obs)); pill.RuleID != RuleHumanGateWaiting {
		t.Fatalf("pill rule = %q, want the waiting human", pill.RuleID)
	}
	clock.advance(HumanGateTTL)
	if pill := onlyPill(t, engine.Evaluate(obs)); pill.RuleID != RuleHumanGateWaiting {
		t.Fatalf("pill rule = %q, want the same lone gate after its pill expired", pill.RuleID)
	}
}

// TestEngineKeepsAnUnconfirmedSelectionAtPillAndHint pins the fail closed tier
// of an unconfirmed selection: the failing verification of the guessed focus
// stays a tier 1 pill and its review stays an ambient tier 0 hint.
func TestEngineKeepsAnUnconfirmedSelectionAtPillAndHint(t *testing.T) {
	clock := newTestClock()
	engine := New(WithClock(clock.now))
	review := openWork("work-review", "honeycomb/review")
	review.Status = WorkStatusReview
	review.ReviewHighRisk = true
	failure := failingWork("work-fail", "sig-1")

	directives := engine.Evaluate(Observation{
		ProjectID:      testProjectID,
		SelectedWorkID: failure.WorkID,
		Work:           []WorkObservation{review, failure},
	})
	clock.advance(HumanGateTTL)

	// The review speaks only about the selected item, so evaluate it alone.
	reviewOnly := New(WithClock(newTestClock().now)).Evaluate(Observation{
		ProjectID:      testProjectID,
		SelectedWorkID: review.WorkID,
		Work:           []WorkObservation{review},
	})
	if len(reviewOnly) != 1 || reviewOnly[0].Tier != protocol.IntellectTierHint {
		t.Fatalf("review directives = %+v, want one tier 0 hint for an unconfirmed selection", reviewOnly)
	}
	if pill := onlyPill(t, directives); pill.RuleID != RuleVerifyFailed {
		t.Fatalf("pill rule = %q, want the failing verification at tier 1", pill.RuleID)
	}
}

// TestEngineDropsStaleContextUsage pins the freshness bound of the context
// pressure rule: a snapshot older than ContextUsageFreshness is dropped before
// the rules see it, so a repeated evaluation cannot keep firing a pressure the
// human already resolved.
func TestEngineDropsStaleContextUsage(t *testing.T) {
	clock := newTestClock()
	engine := New(WithClock(clock.now))
	stale := Observation{
		ProjectID: testProjectID,
		Contexts: []ContextObservation{{
			SessionID: "sess-stale", ProjectID: testProjectID, Percent: 95,
			UpdatedAt: testBaseTime.Add(-ContextUsageFreshness - time.Second),
		}},
	}
	if directives := engine.Evaluate(stale); len(directives) != 0 {
		t.Fatalf("directives = %+v, want none for a stale usage snapshot", directives)
	}

	fresh := Observation{
		ProjectID: testProjectID,
		Contexts: []ContextObservation{{
			SessionID: "sess-fresh", ProjectID: testProjectID, Percent: 95,
			UpdatedAt: testBaseTime.Add(-ContextUsageFreshness),
		}},
	}
	directives := engine.Evaluate(fresh)
	if len(directives) != 1 || directives[0].RuleID != RuleContextPressure {
		t.Fatalf("directives = %+v, want the context pressure of the snapshot at the bound", directives)
	}
	requireValidDirective(t, directives[0])

	// The same snapshot goes stale on the engine clock without any new event.
	clock.advance(time.Second)
	if again := New(WithClock(clock.now), WithContextFreshness(time.Minute)).Evaluate(stale); len(again) != 0 {
		t.Fatalf("directives = %+v, want none under a tighter freshness knob", again)
	}
	kept := New(WithClock(clock.now), WithContextFreshness(0)).Evaluate(stale)
	if len(kept) != 1 || kept[0].RuleID != RuleContextPressure {
		t.Fatalf("directives = %+v, want the snapshot kept when freshness is disabled", kept)
	}
}

// openWorkOfProject builds one open work item of another project, so a test can
// keep the dedupe keys of several projects apart.
func openWorkOfProject(workID, projectID string, scope ...string) WorkObservation {
	work := openWork(workID, scope...)
	work.ProjectID = projectID
	return work
}
