package intellect

import (
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testBaseTime is the fixed instant the package tests run on.
var testBaseTime = time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)

// testClock is a clock the tests can advance, so a dedupe entry or a throttle
// window expires without a sleep.
type testClock struct {
	at time.Time
}

// newTestClock returns a clock parked on testBaseTime.
func newTestClock() *testClock { return &testClock{at: testBaseTime} }

// now reports the current instant.
func (c *testClock) now() time.Time { return c.at }

// advance moves the clock forward.
func (c *testClock) advance(d time.Duration) { c.at = c.at.Add(d) }

// testProjectID is the project every fixture belongs to.
const testProjectID = "prj_intellect"

// openWork builds one open work item of the test project with the given scope
// paths.
func openWork(workID string, scope ...string) WorkObservation {
	return WorkObservation{
		WorkID:     workID,
		ProjectID:  testProjectID,
		Title:      "work " + workID,
		Status:     WorkStatusOpen,
		Priority:   "normal",
		ScopePaths: scope,
		CreatedAt:  testBaseTime,
		UpdatedAt:  testBaseTime,
	}
}

// failingWork builds one work item whose newest verification run failed.
func failingWork(workID, signature string) WorkObservation {
	work := openWork(workID, "honeycomb/"+workID)
	work.Status = WorkStatusInProgress
	work.VerifyFailed = true
	work.VerifySignature = signature
	return work
}

// findingsOfRule reports the findings one rule id contributed.
func findingsOfRule(findings []Finding, ruleID string) []Finding {
	out := make([]Finding, 0, len(findings))
	for _, finding := range findings {
		if finding.RuleID == ruleID {
			out = append(out, finding)
		}
	}
	return out
}

// directiveOfRule reports the directive one rule id contributed, and fails the
// test when there is not exactly one.
func directiveOfRule(t *testing.T, directives []protocol.IntellectDirective, ruleID string) protocol.IntellectDirective {
	t.Helper()
	var found []protocol.IntellectDirective
	for _, directive := range directives {
		if directive.RuleID == ruleID {
			found = append(found, directive)
		}
	}
	if len(found) != 1 {
		t.Fatalf("directives of rule %q = %d, want 1 (got %+v)", ruleID, len(found), directives)
	}
	return found[0]
}

// requireValidDirective fails the test when a directive would not pass the
// protocol validation a client relies on.
func requireValidDirective(t *testing.T, directive protocol.IntellectDirective) {
	t.Helper()
	if err := directive.Validate(); err != nil {
		t.Fatalf("directive %+v is invalid: %v", directive, err)
	}
	if directive.Reason == "" || directive.DedupeKey == "" {
		t.Fatalf("directive %+v is missing its reason or dedupe key", directive)
	}
}
