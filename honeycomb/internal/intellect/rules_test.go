package intellect

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestVerifyFailedRuleEscalatesOnlyTheSelectedFailureToTierTwo pins the tier of
// both failure shapes: the selected item may switch the deck to its failing
// output, every other failure stays a suggestion pill.
func TestVerifyFailedRuleEscalatesOnlyTheSelectedFailureToTierTwo(t *testing.T) {
	obs := Observation{
		ProjectID:      testProjectID,
		SelectedWorkID: "work-a",
		Work:           []WorkObservation{failingWork("work-a", "sig-a"), failingWork("work-b", "sig-b")},
	}
	findings := VerifyFailedRule{}.Evaluate(obs)
	if len(findings) != 2 {
		t.Fatalf("findings = %d, want one per failing work item (%+v)", len(findings), findings)
	}
	for _, finding := range findings {
		if finding.RuleID != RuleVerifyFailed {
			t.Fatalf("finding rule id = %q, want %q", finding.RuleID, RuleVerifyFailed)
		}
		if finding.TargetArea != protocol.IntellectAreaDeck {
			t.Fatalf("finding target area = %q, want the deck", finding.TargetArea)
		}
		if finding.Action != ActionOpenVerifyOutput {
			t.Fatalf("finding action = %q, want %q", finding.Action, ActionOpenVerifyOutput)
		}
		if finding.Priority != protocol.PriorityHigh {
			t.Fatalf("finding priority = %q, want high", finding.Priority)
		}
		if finding.TTL != VerifyFailedTTL {
			t.Fatalf("finding ttl = %s, want %s", finding.TTL, VerifyFailedTTL)
		}
		if !strings.HasPrefix(finding.DedupeKey, RuleVerifyFailed+":") {
			t.Fatalf("finding dedupe key = %q, want the rule prefix", finding.DedupeKey)
		}
	}
	if got := tierOfWork(findings, "work-a"); got != protocol.IntellectTierInterrupt {
		t.Fatalf("tier of the selected failure = %d, want tier 2", got)
	}
	if got := tierOfWork(findings, "work-b"); got != protocol.IntellectTierSuggestion {
		t.Fatalf("tier of the other failure = %d, want tier 1", got)
	}
}

// tierOfWork reports the tier the verify rule gave one work item.
func tierOfWork(findings []Finding, workID string) protocol.IntellectTier {
	for _, finding := range findings {
		if strings.Contains(finding.DedupeKey, workID) {
			return finding.Tier
		}
	}
	return protocol.IntellectTier(-1)
}

// TestVerifyFailedRuleIgnoresPassingWork pins that a work item whose last
// verification run passed produces no directive.
func TestVerifyFailedRuleIgnoresPassingWork(t *testing.T) {
	work := openWork("work-ok", "honeycomb/a")
	work.Status = WorkStatusInProgress
	work.VerifySignature = ""
	if findings := (VerifyFailedRule{}).Evaluate(Observation{
		ProjectID:      testProjectID,
		SelectedWorkID: work.WorkID,
		Work:           []WorkObservation{work},
	}); len(findings) != 0 {
		t.Fatalf("findings = %+v, want none for a work item that passed", findings)
	}
}

// TestVerifyFailedRuleKeysOnTheFailureSignature pins that a new failure earns a
// new dedupe key while a repeat of the same failure keeps the old one.
func TestVerifyFailedRuleKeysOnTheFailureSignature(t *testing.T) {
	first := failingWork("work-a", "signature-one")
	second := failingWork("work-a", "signature-two")
	obsOne := Observation{ProjectID: testProjectID, Work: []WorkObservation{first}}
	obsTwo := Observation{ProjectID: testProjectID, Work: []WorkObservation{second}}

	keyOne := (VerifyFailedRule{}).Evaluate(obsOne)[0].DedupeKey
	keyTwo := (VerifyFailedRule{}).Evaluate(obsTwo)[0].DedupeKey
	if keyOne == keyTwo {
		t.Fatalf("dedupe keys of two distinct failures are equal (%q)", keyOne)
	}
	repeat := (VerifyFailedRule{}).Evaluate(obsOne)[0].DedupeKey
	if repeat != keyOne {
		t.Fatalf("repeat dedupe key = %q, want %q", repeat, keyOne)
	}
}

// TestReviewReadyRuleStaysAHintWithoutHighRiskChanges pins the quiet tier of a
// review that touches nothing risky.
func TestReviewReadyRuleStaysAHintWithoutHighRiskChanges(t *testing.T) {
	work := openWork("work-review", "honeycomb/a")
	work.Status = WorkStatusReview
	findings := ReviewReadyRule{}.Evaluate(Observation{
		ProjectID:      testProjectID,
		SelectedWorkID: work.WorkID,
		Work:           []WorkObservation{work},
	})
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(findings))
	}
	finding := findings[0]
	if finding.Tier != protocol.IntellectTierHint {
		t.Fatalf("tier = %d, want tier 0", finding.Tier)
	}
	if finding.TargetArea != protocol.IntellectAreaDeck || finding.Action != ActionOpenReviewDiff {
		t.Fatalf("finding = %+v, want the deck diff action", finding)
	}
	if finding.DedupeKey != RuleReviewReady+":"+work.WorkID {
		t.Fatalf("dedupe key = %q, want the work scoped key", finding.DedupeKey)
	}
	if finding.TTL != ReviewReadyTTL {
		t.Fatalf("ttl = %s, want %s", finding.TTL, ReviewReadyTTL)
	}
}

// TestReviewReadyRuleEscalatesAHighRiskReviewToTierTwo pins that a review of
// risky changes may switch the deck to the diff.
func TestReviewReadyRuleEscalatesAHighRiskReviewToTierTwo(t *testing.T) {
	work := openWork("work-review", "honeycomb/a")
	work.Status = WorkStatusReview
	work.ReviewHighRiskFiles = []string{"internal/auth/token.go", "cmd/main.go"}
	findings := ReviewReadyRule{}.Evaluate(Observation{
		ProjectID:      testProjectID,
		SelectedWorkID: work.WorkID,
		Work:           []WorkObservation{work},
	})
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(findings))
	}
	if findings[0].Tier != protocol.IntellectTierInterrupt {
		t.Fatalf("tier = %d, want tier 2", findings[0].Tier)
	}
	if !strings.Contains(findings[0].Reason, "2 high risk files") {
		t.Fatalf("reason = %q, want the high risk file count", findings[0].Reason)
	}
}

// TestReviewReadyRuleOnlySpeaksAboutTheSelectedWork pins that a review nobody
// looks at stays silent.
func TestReviewReadyRuleOnlySpeaksAboutTheSelectedWork(t *testing.T) {
	work := openWork("work-review", "honeycomb/a")
	work.Status = WorkStatusReview
	cases := []struct {
		name   string
		obs    Observation
		reason string
	}{
		{
			name:   "nothing selected",
			obs:    Observation{ProjectID: testProjectID, Work: []WorkObservation{work}},
			reason: "no selection",
		},
		{
			name:   "another work selected",
			obs:    Observation{ProjectID: testProjectID, SelectedWorkID: "work-other", Work: []WorkObservation{work}},
			reason: "another selection",
		},
		{
			name: "selected work is not in review",
			obs: Observation{ProjectID: testProjectID, SelectedWorkID: work.WorkID, Work: []WorkObservation{func() WorkObservation {
				other := work
				other.Status = WorkStatusInProgress
				return other
			}()}},
			reason: "not in review",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if findings := (ReviewReadyRule{}).Evaluate(tc.obs); len(findings) != 0 {
				t.Fatalf("findings = %+v, want none (%s)", findings, tc.reason)
			}
		})
	}
}

// TestContextPressureRuleFiresAtTheThreshold pins the 80 percent boundary and
// the quota warning that fires below it.
func TestContextPressureRuleFiresAtTheThreshold(t *testing.T) {
	cases := []struct {
		name     string
		context  ContextObservation
		wantFire bool
		wantText string
	}{
		{
			name:     "just below the threshold",
			context:  ContextObservation{SessionID: "sess-1", ProjectID: testProjectID, Percent: 79.9},
			wantFire: false,
		},
		{
			name:     "exactly at the threshold",
			context:  ContextObservation{SessionID: "sess-1", ProjectID: testProjectID, Percent: 80},
			wantFire: true,
			wantText: "80%",
		},
		{
			name:     "well past the threshold",
			context:  ContextObservation{SessionID: "sess-1", ProjectID: testProjectID, Percent: 92.4},
			wantFire: true,
			wantText: "92%",
		},
		{
			name:     "quota warning below the threshold",
			context:  ContextObservation{SessionID: "sess-1", ProjectID: testProjectID, Percent: 12, QuotaWarnings: []string{"anthropic/daily"}},
			wantFire: true,
			wantText: "anthropic/daily",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			findings := ContextPressureRule{}.Evaluate(Observation{
				ProjectID: testProjectID,
				Contexts:  []ContextObservation{tc.context},
			})
			if !tc.wantFire {
				if len(findings) != 0 {
					t.Fatalf("findings = %+v, want none", findings)
				}
				return
			}
			if len(findings) != 1 {
				t.Fatalf("findings = %d, want 1", len(findings))
			}
			finding := findings[0]
			if finding.Tier != protocol.IntellectTierSuggestion {
				t.Fatalf("tier = %d, want tier 1", finding.Tier)
			}
			if finding.TargetArea != protocol.IntellectAreaUsage || finding.Action != ActionSuggestCompact {
				t.Fatalf("finding = %+v, want the usage compaction action", finding)
			}
			if finding.DedupeKey != RuleContextPressure+":"+tc.context.SessionID {
				t.Fatalf("dedupe key = %q, want the session scoped key", finding.DedupeKey)
			}
			if !strings.Contains(finding.Reason, tc.wantText) {
				t.Fatalf("reason = %q, want it to mention %q", finding.Reason, tc.wantText)
			}
		})
	}
}

// TestHumanGateWaitingRuleAggregatesAtMostThreeCards pins the aggregate: the
// most urgent card first, never more than three of them, and a dedupe key that
// covers every waiting card so a newly arrived card is a new observation.
func TestHumanGateWaitingRuleAggregatesAtMostThreeCards(t *testing.T) {
	oldest := testBaseTime.Add(-time.Hour)
	gates := []GateObservation{
		{GateID: "card-1", Kind: GateApproval, ProjectID: testProjectID, Priority: "normal", WaitingSince: oldest},
		{GateID: "card-2", Kind: GateApproval, ProjectID: testProjectID, Priority: "normal", WaitingSince: testBaseTime},
		{GateID: "card-3", Kind: GateApproval, ProjectID: testProjectID, Priority: "normal", WaitingSince: testBaseTime},
		{GateID: "card-4", Kind: GateLoopBreaker, ProjectID: testProjectID, Priority: "urgent", WaitingSince: testBaseTime},
		{GateID: "card-5", Kind: GateApproval, ProjectID: testProjectID, Priority: "normal", WaitingSince: testBaseTime},
	}
	findings := HumanGateWaitingRule{}.Evaluate(Observation{ProjectID: testProjectID, Gates: gates})
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want one aggregate per project", len(findings))
	}
	finding := findings[0]
	if finding.Tier != protocol.IntellectTierSuggestion {
		t.Fatalf("tier = %d, want tier 1", finding.Tier)
	}
	if finding.Priority != protocol.PriorityUrgent {
		t.Fatalf("priority = %q, want urgent", finding.Priority)
	}
	if finding.TargetArea != protocol.IntellectAreaNotifications || finding.Action != ActionOpenHumanGate {
		t.Fatalf("finding = %+v, want the notification gate action", finding)
	}
	if !strings.HasPrefix(finding.Reason, "3 of 5 human decisions waiting: card-4, card-1, card-2") {
		t.Fatalf("reason = %q, want the urgent card then the two oldest", finding.Reason)
	}
	for _, gateID := range []string{"card-1", "card-2", "card-3", "card-4", "card-5"} {
		if !strings.Contains(finding.DedupeKey, gateID) {
			t.Fatalf("dedupe key = %q, want it to cover %q", finding.DedupeKey, gateID)
		}
	}

	// A sixth card changes the aggregate, so it must change the key.
	extended := append(append([]GateObservation(nil), gates...), GateObservation{
		GateID: "card-6", Kind: GateApproval, ProjectID: testProjectID, Priority: "normal", WaitingSince: testBaseTime,
	})
	next := (HumanGateWaitingRule{}).Evaluate(Observation{ProjectID: testProjectID, Gates: extended})
	if next[0].DedupeKey == finding.DedupeKey {
		t.Fatalf("dedupe key did not change after a new decision arrived (%q)", finding.DedupeKey)
	}
}

// TestHumanGateWaitingRuleKeepsProjectsApart pins that one directive never
// speaks for the decisions of two projects.
func TestHumanGateWaitingRuleKeepsProjectsApart(t *testing.T) {
	gates := []GateObservation{
		{GateID: "card-a", Kind: GateApproval, ProjectID: "prj-a", Priority: "high"},
		{GateID: "card-b", Kind: GateApproval, ProjectID: "prj-b", Priority: "high"},
	}
	findings := HumanGateWaitingRule{}.Evaluate(Observation{Gates: gates})
	if len(findings) != 2 {
		t.Fatalf("findings = %d, want one per project", len(findings))
	}
	projects := map[string]string{}
	for _, finding := range findings {
		projects[finding.ProjectID] = finding.Reason
	}
	if !strings.Contains(projects["prj-a"], "card-a") || strings.Contains(projects["prj-a"], "card-b") {
		t.Fatalf("project a reason = %q, want only its own card", projects["prj-a"])
	}
	if !strings.Contains(projects["prj-b"], "card-b") || strings.Contains(projects["prj-b"], "card-a") {
		t.Fatalf("project b reason = %q, want only its own card", projects["prj-b"])
	}
}

// TestHumanGateWaitingRuleIgnoresGatesWithoutAnId pins that a decision the
// directive cannot name is dropped instead of published nameless.
func TestHumanGateWaitingRuleIgnoresGatesWithoutAnId(t *testing.T) {
	gates := []GateObservation{
		{Kind: GateApproval, ProjectID: testProjectID, Priority: "high"},
		{GateID: "  ", Kind: GateApproval, ProjectID: testProjectID, Priority: "high"},
	}
	if findings := (HumanGateWaitingRule{}).Evaluate(Observation{Gates: gates}); len(findings) != 0 {
		t.Fatalf("findings = %+v, want none for nameless gates", findings)
	}
}

// TestDisjointBatchReadyRuleNeedsTwoDisjointOpenItems pins the two conditions
// of the parallel batch: at least two items, and no shared scope between them.
func TestDisjointBatchReadyRuleNeedsTwoDisjointOpenItems(t *testing.T) {
	cases := []struct {
		name     string
		work     []WorkObservation
		wantFind bool
		wantSize int
	}{
		{
			name: "two disjoint open items",
			work: []WorkObservation{
				openWork("work-a", "honeycomb/internal/intellect/**"),
				openWork("work-b", "honeycomb/cmd/honeycombd/*.go"),
			},
			wantFind: true,
			wantSize: 2,
		},
		{
			name: "two open items that touch the same file",
			work: []WorkObservation{
				openWork("work-a", "honeycomb/internal/intellect/rules.go"),
				openWork("work-b", "honeycomb/internal/intellect/rules.go"),
			},
		},
		{
			name: "two open items of different files in one directory",
			work: []WorkObservation{
				openWork("work-a", "honeycomb/internal/intellect/rules.go"),
				openWork("work-b", "honeycomb/internal/intellect/engine.go"),
			},
			wantFind: true,
			wantSize: 2,
		},
		{
			name: "one open item and one claimed item",
			work: []WorkObservation{
				openWork("work-a", "honeycomb/a"),
				func() WorkObservation {
					claimed := openWork("work-b", "honeycomb/b")
					claimed.Status = WorkStatusInProgress
					return claimed
				}(),
			},
		},
		{
			name: "an item without a scope claims the whole tree",
			work: []WorkObservation{
				openWork("work-a", "honeycomb/a"),
				openWork("work-b"),
			},
		},
		{
			name: "a parent directory conflicts with its child",
			work: []WorkObservation{
				openWork("work-a", "honeycomb/internal"),
				openWork("work-b", "honeycomb/internal/intellect"),
			},
		},
		{
			name: "three disjoint items",
			work: []WorkObservation{
				openWork("work-a", "honeycomb/a"),
				openWork("work-b", "honeycomb/b"),
				openWork("work-c", "honeycomb/c"),
			},
			wantFind: true,
			wantSize: 3,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			findings := DisjointBatchReadyRule{}.Evaluate(Observation{
				ProjectID: testProjectID,
				Work:      tc.work,
			})
			if !tc.wantFind {
				if len(findings) != 0 {
					t.Fatalf("findings = %+v, want none", findings)
				}
				return
			}
			if len(findings) != 1 {
				t.Fatalf("findings = %d, want 1", len(findings))
			}
			finding := findings[0]
			if finding.Tier != protocol.IntellectTierHint {
				t.Fatalf("tier = %d, want tier 0", finding.Tier)
			}
			if finding.TargetArea != protocol.IntellectAreaKanban || finding.Action != ActionShowParallelBatch {
				t.Fatalf("finding = %+v, want the kanban batch action", finding)
			}
			if !strings.Contains(finding.Reason, strconv.Itoa(tc.wantSize)+" open work items can run in parallel safely") {
				t.Fatalf("reason = %q, want the batch size %d", finding.Reason, tc.wantSize)
			}
		})
	}
}

// TestDisjointBatchReadyRuleFindsTheLargestSafeBatch pins that a conflicting
// item never hides a larger safe batch behind it.
func TestDisjointBatchReadyRuleFindsTheLargestSafeBatch(t *testing.T) {
	obs := Observation{
		ProjectID: testProjectID,
		Work: []WorkObservation{
			// work-a conflicts with both b and c, which do not conflict with each
			// other, so the largest safe batch is b and c. A greedy walk that took
			// the first item in id order would report nothing here.
			openWork("work-a", "honeycomb/shared", "honeycomb/other"),
			openWork("work-b", "honeycomb/shared/b"),
			openWork("work-c", "honeycomb/other/c"),
		},
	}
	findings := DisjointBatchReadyRule{}.Evaluate(obs)
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(findings))
	}
	if !strings.Contains(findings[0].DedupeKey, "work-b,work-c") {
		t.Fatalf("dedupe key = %q, want the safe batch work-b,work-c", findings[0].DedupeKey)
	}
}

// TestDisjointBatchReadyRuleBreaksTiesOnTheWorkID pins that two batches of the
// same size always resolve to the lexicographically first one, so the dedupe key
// of one board does not flip between evaluations.
func TestDisjointBatchReadyRuleBreaksTiesOnTheWorkID(t *testing.T) {
	obs := Observation{
		ProjectID: testProjectID,
		Work: []WorkObservation{
			openWork("work-a", "honeycomb/shared"),
			openWork("work-b", "honeycomb/shared/b"),
			openWork("work-c", "honeycomb/other"),
		},
	}
	findings := DisjointBatchReadyRule{}.Evaluate(obs)
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(findings))
	}
	if !strings.Contains(findings[0].DedupeKey, "work-a,work-c") {
		t.Fatalf("dedupe key = %q, want the first batch in work id order", findings[0].DedupeKey)
	}
}

// TestDisjointBatchReadyRuleKeepsProjectsApart pins that the batch of one
// project never counts the items of another.
func TestDisjointBatchReadyRuleKeepsProjectsApart(t *testing.T) {
	first := openWork("work-a", "honeycomb/a")
	second := openWork("work-b", "honeycomb/b")
	second.ProjectID = "prj_other"
	findings := DisjointBatchReadyRule{}.Evaluate(Observation{Work: []WorkObservation{first, second}})
	if len(findings) != 0 {
		t.Fatalf("findings = %+v, want none across two projects", findings)
	}
}

// TestScopeOverlap pins the scope comparison the parallel batch rests on.
func TestScopeOverlap(t *testing.T) {
	cases := []struct {
		name     string
		left     []string
		right    []string
		overlaps bool
	}{
		{name: "same path", left: []string{"honeycomb/a"}, right: []string{"honeycomb/a"}, overlaps: true},
		{name: "sibling directories", left: []string{"honeycomb/a"}, right: []string{"honeycomb/b"}},
		{name: "parent and child", left: []string{"honeycomb"}, right: []string{"honeycomb/a"}, overlaps: true},
		{name: "trailing separator", left: []string{"honeycomb/a/"}, right: []string{"honeycomb/a"}, overlaps: true},
		{name: "leading dot separator", left: []string{"./honeycomb/a"}, right: []string{"honeycomb/a"}, overlaps: true},
		{name: "doublestar suffix", left: []string{"honeycomb/a/**"}, right: []string{"honeycomb/a"}, overlaps: true},
		{name: "glob segment", left: []string{"honeycomb/cmd/intellect*.go"}, right: []string{"honeycomb/cmd/daemon.go"}, overlaps: true},
		{name: "one list is empty", left: []string{}, right: []string{"honeycomb/a"}, overlaps: true},
		{name: "disjoint lists", left: []string{"honeycomb/a", "pkg/protocol"}, right: []string{"honeycomb/b"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := scopesOverlap(tc.left, tc.right); got != tc.overlaps {
				t.Fatalf("scopesOverlap(%v, %v) = %v, want %v", tc.left, tc.right, got, tc.overlaps)
			}
		})
	}
}

// TestRuleRankOrdersTheTierOnePill pins the documented order of the tier 1
// pill: a waiting human, then a failing verification, then a context under
// pressure, then the quiet surfaces.
func TestRuleRankOrdersTheTierOnePill(t *testing.T) {
	ordered := []string{RuleHumanGateWaiting, RuleVerifyFailed, RuleContextPressure, RuleReviewReady, RuleDisjointBatchReady}
	for i := 1; i < len(ordered); i++ {
		if RuleRank(ordered[i-1]) >= RuleRank(ordered[i]) {
			t.Fatalf("rank(%s) = %d must be smaller than rank(%s) = %d",
				ordered[i-1], RuleRank(ordered[i-1]), ordered[i], RuleRank(ordered[i]))
		}
	}
	if got := RuleRank("inferred_suggestion"); got <= RuleRank(RuleDisjointBatchReady) {
		t.Fatalf("rank of an unknown rule = %d, want it behind every built-in rule", got)
	}
}

// TestFindingOfRuleCarriesAReasonAndAKey pins that every finding of the default
// rules names the observation it came from.
func TestFindingOfRuleCarriesAReasonAndAKey(t *testing.T) {
	obs := fullObservation()
	var findings []Finding
	for _, rule := range DefaultRules() {
		findings = append(findings, rule.Evaluate(obs)...)
	}
	if len(findings) == 0 {
		t.Fatal("the default rules produced no finding for a full observation")
	}
	for _, finding := range findings {
		if strings.TrimSpace(finding.Reason) == "" || strings.TrimSpace(finding.DedupeKey) == "" {
			t.Fatalf("finding %+v left its reason or dedupe key empty", finding)
		}
		if !finding.Tier.IsValid() || !finding.Priority.IsValid() || !finding.TargetArea.IsValid() {
			t.Fatalf("finding %+v carries an unknown tier, priority or target area", finding)
		}
	}
}
