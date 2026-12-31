package protocol

import (
	"errors"
	"testing"
	"time"
)

func TestOrchestrationEnums(t *testing.T) {
	t.Run("OrchestrationPhase", func(t *testing.T) {
		assertEnumAccessors(t, orchestrationPhases, OrchestrationPhaseValues,
			OrchestrationPhase.IsValid, OrchestrationPhase.Validate)
	})
	t.Run("DecisionGate", func(t *testing.T) {
		assertEnumAccessors(t, decisionGates, DecisionGateValues,
			DecisionGate.IsValid, DecisionGate.Validate)
	})
	t.Run("DecisionGateOutcome", func(t *testing.T) {
		assertEnumAccessors(t, decisionGateOutcomes, DecisionGateOutcomeValues,
			DecisionGateOutcome.IsValid, DecisionGateOutcome.Validate)
	})
}

func TestOrchestrationTransitions(t *testing.T) {
	t.Run("the happy path walks working to completed", func(t *testing.T) {
		steps := []OrchestrationPhase{
			OrchestrationPhaseQueued,
			OrchestrationPhaseClaimed,
			OrchestrationPhaseWorking,
			OrchestrationPhaseVerifying,
			OrchestrationPhaseReviewing,
			OrchestrationPhaseMerging,
			OrchestrationPhaseCompleted,
		}
		for i := 1; i < len(steps); i++ {
			if !CanAdvanceOrchestration(steps[i-1], steps[i]) {
				t.Fatalf("%q should advance to %q", steps[i-1], steps[i])
			}
		}
	})

	t.Run("a run never skips verification", func(t *testing.T) {
		for _, to := range []OrchestrationPhase{
			OrchestrationPhaseReviewing, OrchestrationPhaseMerging, OrchestrationPhaseCompleted,
		} {
			if CanAdvanceOrchestration(OrchestrationPhaseWorking, to) {
				t.Fatalf("working should not advance straight to %q", to)
			}
		}
	})

	t.Run("a failed verification or review returns to working", func(t *testing.T) {
		if !CanAdvanceOrchestration(OrchestrationPhaseVerifying, OrchestrationPhaseWorking) {
			t.Fatalf("a failed verification should send the run back to working")
		}
		if !CanAdvanceOrchestration(OrchestrationPhaseReviewing, OrchestrationPhaseWorking) {
			t.Fatalf("a rejected review should send the run back to working")
		}
		if !CanAdvanceOrchestration(OrchestrationPhaseMerging, OrchestrationPhaseWorking) {
			t.Fatalf("a failed merge should send the run back to working")
		}
	})

	t.Run("a blocked run resumes where it stopped", func(t *testing.T) {
		for _, to := range []OrchestrationPhase{
			OrchestrationPhaseClaimed, OrchestrationPhaseWorking, OrchestrationPhaseVerifying,
			OrchestrationPhaseReviewing, OrchestrationPhaseMerging,
		} {
			if !CanAdvanceOrchestration(OrchestrationPhaseBlocked, to) {
				t.Fatalf("blocked should resume at %q", to)
			}
		}
	})

	t.Run("every phase may be stopped", func(t *testing.T) {
		for _, from := range []OrchestrationPhase{
			OrchestrationPhaseQueued, OrchestrationPhaseClaimed, OrchestrationPhaseWorking,
			OrchestrationPhaseVerifying, OrchestrationPhaseReviewing, OrchestrationPhaseMerging,
			OrchestrationPhaseBlocked,
		} {
			if !CanAdvanceOrchestration(from, OrchestrationPhaseCancelled) {
				t.Fatalf("%q should be cancellable", from)
			}
		}
	})

	t.Run("a terminal phase is history", func(t *testing.T) {
		for _, phase := range []OrchestrationPhase{
			OrchestrationPhaseCompleted, OrchestrationPhaseFailed, OrchestrationPhaseCancelled,
		} {
			if !phase.Terminal() {
				t.Fatalf("%q should be terminal", phase)
			}
			if len(OrchestrationTransitions(phase)) != 0 {
				t.Fatalf("%q should have no transitions", phase)
			}
			for _, to := range OrchestrationPhaseValues() {
				if CanAdvanceOrchestration(phase, to) {
					t.Fatalf("terminal phase %q should not advance to %q", phase, to)
				}
			}
		}
		for _, phase := range []OrchestrationPhase{
			OrchestrationPhaseQueued, OrchestrationPhaseClaimed, OrchestrationPhaseWorking,
			OrchestrationPhaseVerifying, OrchestrationPhaseReviewing, OrchestrationPhaseMerging,
			OrchestrationPhaseBlocked,
		} {
			if phase.Terminal() {
				t.Fatalf("%q should not be terminal", phase)
			}
		}
	})

	t.Run("transitions are returned as a copy", func(t *testing.T) {
		next := OrchestrationTransitions(OrchestrationPhaseWorking)
		next[0] = OrchestrationPhaseCompleted
		if CanAdvanceOrchestration(OrchestrationPhaseWorking, OrchestrationPhaseCompleted) {
			t.Fatalf("the transition table was mutated through the returned slice")
		}
	})
}

func TestDispatchRunLifecycle(t *testing.T) {
	start := refTime()

	t.Run("a new run is queued by the lead", func(t *testing.T) {
		run, err := NewDispatchRun("disp_1", "work_1", "proj_1", RoleWorker, start)
		requireValid(t, err)
		if run.Phase != OrchestrationPhaseQueued || run.Tier != TierSubagent {
			t.Fatalf("unexpected run %+v", run)
		}
		if len(run.History) != 1 || run.History[0].Tier != TierLead {
			t.Fatalf("the lead opens the dispatch: %+v", run.History)
		}
		requireValid(t, run.Validate())
	})

	t.Run("advancing records the history and counts verification rounds", func(t *testing.T) {
		run, err := NewDispatchRun("disp_1", "work_1", "proj_1", RoleWorker, start)
		requireValid(t, err)
		at := start.Add(time.Minute)
		run, err = run.Advance(OrchestrationPhaseClaimed, TierSubagent, "worker", "took the task", at)
		requireValid(t, err)
		run, err = run.Advance(OrchestrationPhaseWorking, TierSubagent, "worker", "", at.Add(time.Minute))
		requireValid(t, err)
		run, err = run.Advance(OrchestrationPhaseVerifying, TierSubagent, "worker", "go test ./...", at.Add(2*time.Minute))
		requireValid(t, err)
		if run.VerifyAttempts != 1 {
			t.Fatalf("verifyAttempts = %d, want 1", run.VerifyAttempts)
		}
		// A failed verification sends the run back to working; the next attempt
		// increments the counter.
		run, err = run.Advance(OrchestrationPhaseWorking, TierSubagent, "worker", "fix the failing test", at.Add(3*time.Minute))
		requireValid(t, err)
		run, err = run.Advance(OrchestrationPhaseVerifying, TierSubagent, "worker", "go test ./...", at.Add(4*time.Minute))
		requireValid(t, err)
		if run.VerifyAttempts != 2 {
			t.Fatalf("verifyAttempts = %d, want 2", run.VerifyAttempts)
		}
		if len(run.History) != 6 {
			t.Fatalf("history has %d steps", len(run.History))
		}
		if run.History[5].From != OrchestrationPhaseWorking {
			t.Fatalf("the last step starts at %q", run.History[5].From)
		}
		requireValid(t, run.Validate())
	})

	t.Run("a forbidden transition is refused and leaves the run alone", func(t *testing.T) {
		run, err := NewDispatchRun("disp_1", "work_1", "proj_1", RoleWorker, start)
		requireValid(t, err)
		run, err = run.Advance(OrchestrationPhaseClaimed, TierSubagent, "worker", "", start.Add(time.Minute))
		requireValid(t, err)
		run, err = run.Advance(OrchestrationPhaseWorking, TierSubagent, "worker", "", start.Add(2*time.Minute))
		requireValid(t, err)
		before := len(run.History)
		_, err = run.Advance(OrchestrationPhaseCompleted, TierLead, "lead", "done", start.Add(3*time.Minute))
		if !errors.Is(err, ErrOrchestrationTransition) {
			t.Fatalf("expected ErrOrchestrationTransition, got %v", err)
		}
		if len(run.History) != before {
			t.Fatalf("a refused transition changed the history")
		}
	})

	t.Run("an unnamed actor is refused", func(t *testing.T) {
		run, err := NewDispatchRun("disp_1", "work_1", "proj_1", RoleWorker, start)
		requireValid(t, err)
		if _, err := run.Advance(OrchestrationPhaseClaimed, TierSubagent, "  ", "", start.Add(time.Minute)); !errors.Is(err, ErrOrchestrationTransition) {
			t.Fatalf("expected ErrOrchestrationTransition, got %v", err)
		}
	})

	t.Run("a time before the start is refused", func(t *testing.T) {
		run, err := NewDispatchRun("disp_1", "work_1", "proj_1", RoleWorker, start)
		requireValid(t, err)
		if _, err := run.Advance(OrchestrationPhaseClaimed, TierSubagent, "worker", "", start.Add(-time.Minute)); !errors.Is(err, ErrOrchestrationTransition) {
			t.Fatalf("expected ErrOrchestrationTransition, got %v", err)
		}
	})

	t.Run("a reviewer run validates", func(t *testing.T) {
		run, err := NewDispatchRun("disp_2", "work_2", "proj_2", RoleReviewer, start)
		requireValid(t, err)
		run, err = run.Advance(OrchestrationPhaseClaimed, TierSubagent, "reviewer", "", start.Add(time.Minute))
		requireValid(t, err)
		requireValid(t, run.Validate())
	})

	t.Run("validate catches a history that disagrees with the phase", func(t *testing.T) {
		run, err := NewDispatchRun("disp_1", "work_1", "proj_1", RoleWorker, start)
		requireValid(t, err)
		run.Phase = OrchestrationPhaseWorking
		requireFieldViolation(t, run.Validate(), "phase")
	})

	t.Run("validate catches a forbidden step in the history", func(t *testing.T) {
		run, err := NewDispatchRun("disp_1", "work_1", "proj_1", RoleWorker, start)
		requireValid(t, err)
		run.History = append(run.History, OrchestrationTransition{
			From:  OrchestrationPhaseQueued,
			To:    OrchestrationPhaseCompleted,
			Tier:  TierLead,
			Actor: "lead",
			At:    start.Add(time.Minute),
		})
		run.Phase = OrchestrationPhaseCompleted
		requireFieldViolation(t, run.Validate(), "history[1].to")
	})

	t.Run("a run survives a json round trip", func(t *testing.T) {
		run, err := NewDispatchRun("disp_1", "work_1", "proj_1", RoleWorker, start)
		requireValid(t, err)
		run, err = run.Advance(OrchestrationPhaseClaimed, TierSubagent, "worker", "", start.Add(time.Minute))
		requireValid(t, err)
		out := assertJSONRoundTrip(t, run)
		requireValid(t, out.Validate())
	})
}

func TestOrchestrationGateRequirements(t *testing.T) {
	cases := []struct {
		to   OrchestrationPhase
		want []DecisionGate
	}{
		{to: OrchestrationPhaseReviewing, want: []DecisionGate{DecisionGateScope, DecisionGateVerify}},
		{to: OrchestrationPhaseMerging, want: []DecisionGate{DecisionGateReview, DecisionGateMerge}},
		{to: OrchestrationPhaseCompleted, want: []DecisionGate{DecisionGateMerge}},
		{to: OrchestrationPhaseWorking, want: nil},
		{to: OrchestrationPhaseVerifying, want: nil},
		{to: OrchestrationPhaseBlocked, want: nil},
		{to: OrchestrationPhaseCancelled, want: nil},
	}
	for _, tc := range cases {
		t.Run(string(tc.to), func(t *testing.T) {
			got := OrchestrationGateRequirements(tc.to)
			if len(got) != len(tc.want) {
				t.Fatalf("gate requirements = %+v, want %+v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("gate requirements = %+v, want %+v", got, tc.want)
				}
			}
		})
	}
}

// passedGate builds a passed gate decision for one dispatch.
func passedGate(gate DecisionGate, at time.Time) DecisionGateDecision {
	return DecisionGateDecision{
		Gate:       gate,
		DispatchID: "disp_1",
		Outcome:    DecisionGatePassed,
		Summary:    string(gate) + " looks fine",
		DecidedBy:  "lead",
		Tier:       TierLead,
		DecidedAt:  &at,
	}
}

func TestDecisionGateSet(t *testing.T) {
	at := refTime()
	set := DecisionGateSet{DispatchID: "disp_1"}

	t.Run("a gate nobody answered is pending", func(t *testing.T) {
		if set.Outcome(DecisionGateVerify) != DecisionGatePending {
			t.Fatalf("outcome = %q", set.Outcome(DecisionGateVerify))
		}
		if err := set.Passes(DecisionGateVerify); err == nil {
			t.Fatalf("a pending gate should not pass")
		}
	})

	t.Run("deciding a gate twice keeps the last answer", func(t *testing.T) {
		first, err := set.Decide(passedGate(DecisionGateVerify, at))
		requireValid(t, err)
		second, err := first.Decide(DecisionGateDecision{
			Gate:       DecisionGateVerify,
			DispatchID: "disp_1",
			Outcome:    DecisionGateFailed,
			Summary:    "the evidence is for an older tree",
			DecidedBy:  "lead",
			Tier:       TierLead,
			DecidedAt:  &at,
		})
		requireValid(t, err)
		if len(second.Decisions) != 1 {
			t.Fatalf("decisions = %+v", second.Decisions)
		}
		if second.Outcome(DecisionGateVerify) != DecisionGateFailed {
			t.Fatalf("outcome = %q", second.Outcome(DecisionGateVerify))
		}
	})

	t.Run("a decision for another dispatch is refused", func(t *testing.T) {
		other := passedGate(DecisionGateVerify, at)
		other.DispatchID = "disp_2"
		if _, err := set.Decide(other); err == nil {
			t.Fatalf("expected an error for a foreign dispatch")
		}
	})

	t.Run("a pending decision carries no time and no decision", func(t *testing.T) {
		pending := DecisionGateDecision{
			Gate:       DecisionGateMerge,
			DispatchID: "disp_1",
			Outcome:    DecisionGatePending,
			DecidedAt:  &at,
		}
		if _, err := set.Decide(pending); err == nil {
			t.Fatalf("a pending decision must not carry decide time")
		}
		answered := passedGate(DecisionGateMerge, at)
		answered.DecidedAt = nil
		if _, err := set.Decide(answered); err == nil {
			t.Fatalf("an answered decision needs a time")
		}
	})

	t.Run("a waiver names the person who waived it", func(t *testing.T) {
		waived := passedGate(DecisionGateMerge, at)
		waived.Outcome = DecisionGateWaived
		waived.DecidedBy = ""
		if _, err := set.Decide(waived); err == nil {
			t.Fatalf("a waiver must name who waived it")
		}
	})

	t.Run("a waiver still lets the run pass", func(t *testing.T) {
		waived := passedGate(DecisionGateMerge, at)
		waived.Outcome = DecisionGateWaived
		withWaiver, err := set.Decide(passedGate(DecisionGateReview, at))
		requireValid(t, err)
		withWaiver, err = withWaiver.Decide(waived)
		requireValid(t, err)
		requireValid(t, withWaiver.Passes(OrchestrationGateRequirements(OrchestrationPhaseMerging)...))
	})

	t.Run("validate catches duplicate gates and a foreign dispatch", func(t *testing.T) {
		duplicate := DecisionGateSet{
			DispatchID: "disp_1",
			Decisions: []DecisionGateDecision{
				passedGate(DecisionGateVerify, at),
				passedGate(DecisionGateVerify, at),
			},
		}
		requireFieldViolation(t, duplicate.Validate(), "decisions[1].gate")
	})

	t.Run("a decision must belong to the set dispatch", func(t *testing.T) {
		foreign := passedGate(DecisionGateVerify, at)
		foreign.DispatchID = "disp_2"
		broken := DecisionGateSet{DispatchID: "disp_1", Decisions: []DecisionGateDecision{foreign}}
		requireFieldViolation(t, broken.Validate(), "decisions[0].dispatchId")
	})
}

func TestDecisionGateSetAdmit(t *testing.T) {
	at := refTime()
	base := DecisionGateSet{DispatchID: "disp_1"}

	t.Run("an open transition is admitted without gates", func(t *testing.T) {
		requireValid(t, base.Admit(OrchestrationPhaseWorking, OrchestrationPhaseVerifying))
	})

	t.Run("a forbidden transition is refused even with every gate passed", func(t *testing.T) {
		set, err := base.Decide(passedGate(DecisionGateVerify, at))
		requireValid(t, err)
		set, err = set.Decide(passedGate(DecisionGateScope, at))
		requireValid(t, err)
		if err := set.Admit(OrchestrationPhaseWorking, OrchestrationPhaseReviewing); !errors.Is(err, ErrOrchestrationTransition) {
			t.Fatalf("expected ErrOrchestrationTransition, got %v", err)
		}
	})

	t.Run("entering review needs scope and verification", func(t *testing.T) {
		set, err := base.Decide(passedGate(DecisionGateScope, at))
		requireValid(t, err)
		err = set.Admit(OrchestrationPhaseVerifying, OrchestrationPhaseReviewing)
		if !errors.Is(err, ErrOrchestrationTransition) {
			t.Fatalf("expected ErrOrchestrationTransition, got %v", err)
		}
		set, err = set.Decide(passedGate(DecisionGateVerify, at))
		requireValid(t, err)
		requireValid(t, set.Admit(OrchestrationPhaseVerifying, OrchestrationPhaseReviewing))
	})

	t.Run("entering the merge needs review and merge", func(t *testing.T) {
		set, err := base.Decide(passedGate(DecisionGateReview, at))
		requireValid(t, err)
		if err := set.Admit(OrchestrationPhaseReviewing, OrchestrationPhaseMerging); !errors.Is(err, ErrOrchestrationTransition) {
			t.Fatalf("expected ErrOrchestrationTransition, got %v", err)
		}
		set, err = set.Decide(passedGate(DecisionGateMerge, at))
		requireValid(t, err)
		requireValid(t, set.Admit(OrchestrationPhaseReviewing, OrchestrationPhaseMerging))
	})

	t.Run("a failed gate blocks the merge", func(t *testing.T) {
		failed := passedGate(DecisionGateMerge, at)
		failed.Outcome = DecisionGateFailed
		set, err := base.Decide(passedGate(DecisionGateReview, at))
		requireValid(t, err)
		set, err = set.Decide(failed)
		requireValid(t, err)
		if err := set.Admit(OrchestrationPhaseReviewing, OrchestrationPhaseMerging); !errors.Is(err, ErrOrchestrationTransition) {
			t.Fatalf("expected ErrOrchestrationTransition, got %v", err)
		}
	})

	t.Run("the set survives a json round trip", func(t *testing.T) {
		set, err := base.Decide(passedGate(DecisionGateReview, at))
		requireValid(t, err)
		out := assertJSONRoundTrip(t, set)
		requireValid(t, out.Validate())
		if out.Outcome(DecisionGateReview) != DecisionGatePassed {
			t.Fatalf("round trip lost the decision: %+v", out)
		}
	})
}
