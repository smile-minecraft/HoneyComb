package protocol

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// OrchestrationPhase is the phase of one dispatched run inside the HoneyComb
// three-tier hierarchy: the L1 domain bot keeps the human intent and the
// mailbox, the L2 project lead plans, dispatches and judges the outcome, and the
// L3 run does the work, whether that is a worker changing a worktree or a
// reviewer reading it.
type OrchestrationPhase string

const (
	// OrchestrationPhaseQueued marks a dispatch the L2 lead admitted that is
	// waiting for a free L3 slot.
	OrchestrationPhaseQueued OrchestrationPhase = "queued"
	// OrchestrationPhaseClaimed marks a run whose L3 actor bound the work item
	// and is preparing its worktree.
	OrchestrationPhaseClaimed OrchestrationPhase = "claimed"
	// OrchestrationPhaseWorking marks a run that is changing the worktree.
	OrchestrationPhaseWorking OrchestrationPhase = "working"
	// OrchestrationPhaseVerifying marks a run that is collecting verification
	// evidence for the tree it produced.
	OrchestrationPhaseVerifying OrchestrationPhase = "verifying"
	// OrchestrationPhaseReviewing marks a change an independent reviewer reads.
	OrchestrationPhaseReviewing OrchestrationPhase = "reviewing"
	// OrchestrationPhaseMerging marks an approved change that is landing on the
	// base branch.
	OrchestrationPhaseMerging OrchestrationPhase = "merging"
	// OrchestrationPhaseBlocked marks a run waiting on a person or on another
	// work item.
	OrchestrationPhaseBlocked OrchestrationPhase = "blocked"
	// OrchestrationPhaseCompleted marks a run that delivered a verified,
	// reviewed and landed change.
	OrchestrationPhaseCompleted OrchestrationPhase = "completed"
	// OrchestrationPhaseFailed marks a run that ended without a deliverable.
	OrchestrationPhaseFailed OrchestrationPhase = "failed"
	// OrchestrationPhaseCancelled marks a run somebody stopped.
	OrchestrationPhaseCancelled OrchestrationPhase = "cancelled"
)

var orchestrationPhases = newEnumSet("phase",
	OrchestrationPhaseQueued, OrchestrationPhaseClaimed, OrchestrationPhaseWorking,
	OrchestrationPhaseVerifying, OrchestrationPhaseReviewing, OrchestrationPhaseMerging,
	OrchestrationPhaseBlocked, OrchestrationPhaseCompleted, OrchestrationPhaseFailed,
	OrchestrationPhaseCancelled)

// OrchestrationPhaseValues returns every defined orchestration phase.
func OrchestrationPhaseValues() []OrchestrationPhase { return orchestrationPhases.Values() }

// IsValid reports whether p is a defined orchestration phase.
func (p OrchestrationPhase) IsValid() bool { return orchestrationPhases.IsValid(p) }

// Validate returns a *ValidationError when p is not a defined phase.
func (p OrchestrationPhase) Validate() error { return orchestrationPhases.Validate(p) }

// Terminal reports whether no further phase may follow p. A terminal run is
// history: a retry opens a new dispatch instead of reviving the old one.
func (p OrchestrationPhase) Terminal() bool {
	switch p {
	case OrchestrationPhaseCompleted, OrchestrationPhaseFailed, OrchestrationPhaseCancelled:
		return true
	default:
		return false
	}
}

// orchestrationAdvances is the closed transition table of a dispatch run. A
// failed verification or a rejected review sends the run back to working, so
// the table allows those backward steps and nothing else: a run never skips
// verification to reach review, and never merges a change a reviewer did not
// approve.
var orchestrationAdvances = map[OrchestrationPhase][]OrchestrationPhase{
	OrchestrationPhaseQueued: {
		OrchestrationPhaseClaimed, OrchestrationPhaseBlocked, OrchestrationPhaseCancelled,
	},
	OrchestrationPhaseClaimed: {
		OrchestrationPhaseWorking, OrchestrationPhaseBlocked,
		OrchestrationPhaseFailed, OrchestrationPhaseCancelled,
	},
	OrchestrationPhaseWorking: {
		OrchestrationPhaseVerifying, OrchestrationPhaseBlocked,
		OrchestrationPhaseFailed, OrchestrationPhaseCancelled,
	},
	OrchestrationPhaseVerifying: {
		OrchestrationPhaseReviewing, OrchestrationPhaseWorking, OrchestrationPhaseBlocked,
		OrchestrationPhaseFailed, OrchestrationPhaseCancelled,
	},
	OrchestrationPhaseReviewing: {
		OrchestrationPhaseMerging, OrchestrationPhaseWorking, OrchestrationPhaseBlocked,
		OrchestrationPhaseFailed, OrchestrationPhaseCancelled,
	},
	OrchestrationPhaseMerging: {
		OrchestrationPhaseCompleted, OrchestrationPhaseWorking, OrchestrationPhaseBlocked,
		OrchestrationPhaseFailed, OrchestrationPhaseCancelled,
	},
	OrchestrationPhaseBlocked: {
		OrchestrationPhaseClaimed, OrchestrationPhaseWorking, OrchestrationPhaseVerifying,
		OrchestrationPhaseReviewing, OrchestrationPhaseMerging,
		OrchestrationPhaseFailed, OrchestrationPhaseCancelled,
	},
}

// OrchestrationTransitions returns the phases that may follow from, in a stable
// order. A terminal phase has none.
func OrchestrationTransitions(from OrchestrationPhase) []OrchestrationPhase {
	next := orchestrationAdvances[from]
	return append([]OrchestrationPhase(nil), next...)
}

// CanAdvanceOrchestration reports whether a dispatch run may move from one
// phase to the other.
func CanAdvanceOrchestration(from, to OrchestrationPhase) bool {
	for _, candidate := range orchestrationAdvances[from] {
		if candidate == to {
			return true
		}
	}
	return false
}

// OrchestrationTransition is one recorded phase change of a dispatch run.
type OrchestrationTransition struct {
	// From is the phase the run left. It is empty for the first transition,
	// which opens the run.
	From OrchestrationPhase `json:"from,omitempty"`
	// To is the phase the run entered.
	To OrchestrationPhase `json:"to"`
	// Tier is the tier whose actor drove the change: the L2 lead dispatches and
	// admits a merge, the L3 run works, verifies and is reviewed.
	Tier AgentTier `json:"tier"`
	// Actor names the agent or the person that drove the change.
	Actor string `json:"actor"`
	// Reason is the one line explaining the change.
	Reason string `json:"reason,omitempty"`
	// At is when the change was recorded.
	At time.Time `json:"at"`
}

// Validate returns a *ValidationError describing every invalid transition field.
func (t OrchestrationTransition) Validate() error {
	var v ValidationError
	if t.From != "" {
		v.absorb("from", t.From.Validate())
	}
	v.absorb("to", t.To.Validate())
	v.absorb("tier", t.Tier.Validate())
	requireField(&v, "actor", t.Actor)
	requireTime(&v, "at", t.At)
	return v.err()
}

// DispatchRun is one L3 run the L2 project lead dispatched for one work item.
// The dispatch identifier is what a progress checkpoint, a completion report and
// the verification evidence all quote back, so a reader joins them without
// guessing which run a line belongs to.
type DispatchRun struct {
	// DispatchID is the stable identifier of this dispatch.
	DispatchID string `json:"dispatchId"`
	// WorkID is the work item the dispatch was opened for.
	WorkID string `json:"workId"`
	// ProjectID is the project the lead of which dispatched the run.
	ProjectID string `json:"projectId"`
	// PlanID is the plan work item this dispatch belongs to, when the work item
	// came from a plan.
	PlanID string `json:"planId,omitempty"`
	// Tier is the tier of the run itself: a subagent for a worker or a reviewer.
	Tier AgentTier `json:"tier"`
	// Role says whether the run writes code or reads it.
	Role SubagentRole `json:"role"`
	// Phase is the phase the run is in right now.
	Phase OrchestrationPhase `json:"phase"`
	// SessionID is the provider session the run talks through.
	SessionID string `json:"sessionId,omitempty"`
	// WorktreePath is the isolated checkout the run works in.
	WorktreePath string `json:"worktreePath,omitempty"`
	// BranchName is the branch of that worktree.
	BranchName string `json:"branchName,omitempty"`
	// BaseCommit is the commit the worktree was cut from.
	BaseCommit string `json:"baseCommit,omitempty"`
	// VerifyAttempts counts the verification rounds the run has spent.
	VerifyAttempts int `json:"verifyAttempts"`
	// History is the phase path the run walked, oldest first.
	History []OrchestrationTransition `json:"history,omitempty"`
	// StartedAt is when the lead opened the dispatch.
	StartedAt time.Time `json:"startedAt"`
	// UpdatedAt is when the run last changed phase.
	UpdatedAt time.Time `json:"updatedAt"`
}

// Validate returns a *ValidationError describing every invalid dispatch field.
func (r DispatchRun) Validate() error {
	var v ValidationError
	requireField(&v, "dispatchId", r.DispatchID)
	requireField(&v, "workId", r.WorkID)
	requireField(&v, "projectId", r.ProjectID)
	v.absorb("tier", r.Tier.Validate())
	v.absorb("role", r.Role.Validate())
	v.absorb("phase", r.Phase.Validate())
	requireNonNegative(&v, "verifyAttempts", r.VerifyAttempts)
	requireTime(&v, "startedAt", r.StartedAt)
	requireTime(&v, "updatedAt", r.UpdatedAt)
	requireNotBefore(&v, "updatedAt", r.StartedAt, r.UpdatedAt)
	for i, step := range r.History {
		prefix := fmt.Sprintf("history[%d]", i)
		v.absorb(prefix, step.Validate())
		if step.From != "" && !CanAdvanceOrchestration(step.From, step.To) {
			v.add(prefix+".to", fmt.Sprintf("%q may not follow %q", step.To, step.From))
		}
	}
	if len(r.History) > 0 {
		last := r.History[len(r.History)-1]
		if last.To != r.Phase {
			v.add("phase", fmt.Sprintf("must match the last recorded transition (%q)", last.To))
		}
	}
	return v.err()
}

// NewDispatchRun opens a queued dispatch run at the given time.
func NewDispatchRun(dispatchID, workID, projectID string, role SubagentRole, at time.Time) (DispatchRun, error) {
	run := DispatchRun{
		DispatchID: dispatchID,
		WorkID:     workID,
		ProjectID:  projectID,
		Tier:       TierSubagent,
		Role:       role,
		Phase:      OrchestrationPhaseQueued,
		StartedAt:  at,
		UpdatedAt:  at,
		History: []OrchestrationTransition{{
			To:     OrchestrationPhaseQueued,
			Tier:   TierLead,
			Actor:  "lead",
			Reason: "dispatch opened",
			At:     at,
		}},
	}
	if err := run.Validate(); err != nil {
		return DispatchRun{}, err
	}
	return run, nil
}

// ErrOrchestrationTransition reports a phase change the transition table does
// not allow. Callers compare with errors.Is.
var ErrOrchestrationTransition = errors.New("protocol: orchestration transition not allowed")

// Advance returns a copy of the run moved to the next phase, with the change
// appended to its history. A transition the table does not allow, an actor
// without a name, or a time before the run started is refused, so a run can
// never jump from working to merging without a verification.
func (r DispatchRun) Advance(to OrchestrationPhase, tier AgentTier, actor, reason string, at time.Time) (DispatchRun, error) {
	if err := to.Validate(); err != nil {
		return DispatchRun{}, fmt.Errorf("%w: %v", ErrOrchestrationTransition, err)
	}
	if !CanAdvanceOrchestration(r.Phase, to) {
		return DispatchRun{}, fmt.Errorf("%w: %q may not follow %q", ErrOrchestrationTransition, to, r.Phase)
	}
	if strings.TrimSpace(actor) == "" {
		return DispatchRun{}, fmt.Errorf("%w: an actor is required", ErrOrchestrationTransition)
	}
	if tier == "" {
		return DispatchRun{}, fmt.Errorf("%w: a tier is required", ErrOrchestrationTransition)
	}
	if !r.StartedAt.IsZero() && at.Before(r.StartedAt) {
		return DispatchRun{}, fmt.Errorf("%w: %s is before the run started at %s",
			ErrOrchestrationTransition, at.Format(time.RFC3339), r.StartedAt.Format(time.RFC3339))
	}
	out := r
	out.Phase = to
	out.UpdatedAt = at
	out.History = append(append([]OrchestrationTransition(nil), r.History...), OrchestrationTransition{
		From:   r.Phase,
		To:     to,
		Tier:   tier,
		Actor:  strings.TrimSpace(actor),
		Reason: strings.TrimSpace(reason),
		At:     at,
	})
	if to == OrchestrationPhaseVerifying {
		out.VerifyAttempts = r.VerifyAttempts + 1
	}
	if err := out.Validate(); err != nil {
		return DispatchRun{}, err
	}
	return out, nil
}

// DecisionGate names a gate a dispatch run has to pass before the L2 lead may
// move it on. The gates are the decisions the HoneyComb workflow already makes;
// naming them lets a caller ask about one decision instead of inferring it from
// a status.
type DecisionGate string

const (
	// DecisionGateScope requires the changed files to stay inside the scope of
	// the work item.
	DecisionGateScope DecisionGate = "scope"
	// DecisionGateVerify requires server issued verification evidence for the
	// tree that is about to be reviewed.
	DecisionGateVerify DecisionGate = "verify"
	// DecisionGateReview requires an independent reviewer to have approved the
	// change. The author of a change never reviews it.
	DecisionGateReview DecisionGate = "review"
	// DecisionGateMerge requires the pull request to be mergeable on the base
	// branch, for example after the checks passed.
	DecisionGateMerge DecisionGate = "merge"
	// DecisionGateEscalate requires a person to decide, because the run ran
	// outside what its tier may decide alone.
	DecisionGateEscalate DecisionGate = "escalate"
)

var decisionGates = newEnumSet("gate",
	DecisionGateScope, DecisionGateVerify, DecisionGateReview,
	DecisionGateMerge, DecisionGateEscalate)

// DecisionGateValues returns every defined decision gate.
func DecisionGateValues() []DecisionGate { return decisionGates.Values() }

// IsValid reports whether g is a defined decision gate.
func (g DecisionGate) IsValid() bool { return decisionGates.IsValid(g) }

// Validate returns a *ValidationError when g is not a defined decision gate.
func (g DecisionGate) Validate() error { return decisionGates.Validate(g) }

// DecisionGateOutcome is the answer of one gate.
type DecisionGateOutcome string

const (
	// DecisionGatePending means nobody answered the gate yet.
	DecisionGatePending DecisionGateOutcome = "pending"
	// DecisionGatePassed means the gate is satisfied.
	DecisionGatePassed DecisionGateOutcome = "passed"
	// DecisionGateFailed means the gate is not satisfied and the run must not
	// move on.
	DecisionGateFailed DecisionGateOutcome = "failed"
	// DecisionGateWaived means a person explicitly let the run pass without the
	// gate, which is recorded so the waiver stays visible.
	DecisionGateWaived DecisionGateOutcome = "waived"
)

var decisionGateOutcomes = newEnumSet("outcome",
	DecisionGatePending, DecisionGatePassed, DecisionGateFailed, DecisionGateWaived)

// DecisionGateOutcomeValues returns every defined gate outcome.
func DecisionGateOutcomeValues() []DecisionGateOutcome { return decisionGateOutcomes.Values() }

// IsValid reports whether o is a defined gate outcome.
func (o DecisionGateOutcome) IsValid() bool { return decisionGateOutcomes.IsValid(o) }

// Validate returns a *ValidationError when o is not a defined gate outcome.
func (o DecisionGateOutcome) Validate() error { return decisionGateOutcomes.Validate(o) }

// DecisionGateDecision is one gate answered for one dispatch run.
type DecisionGateDecision struct {
	// Gate is the gate that was answered.
	Gate DecisionGate `json:"gate"`
	// DispatchID is the dispatch the answer belongs to.
	DispatchID string `json:"dispatchId"`
	// Outcome is the answer.
	Outcome DecisionGateOutcome `json:"outcome"`
	// Summary is the one line a person reads.
	Summary string `json:"summary,omitempty"`
	// EvidenceIDs names the evidence behind the answer, for example the
	// verification run that satisfied the verify gate.
	EvidenceIDs []string `json:"evidenceIds,omitempty"`
	// Tier is the tier whose actor answered the gate.
	Tier AgentTier `json:"tier,omitempty"`
	// DecidedBy names the agent or the person that answered the gate.
	DecidedBy string `json:"decidedBy,omitempty"`
	// DecidedAt is when the gate was answered. It is nil while the gate is
	// pending.
	DecidedAt *time.Time `json:"decidedAt,omitempty"`
}

// Validate returns a *ValidationError describing every invalid decision field.
func (d DecisionGateDecision) Validate() error {
	var v ValidationError
	v.absorb("gate", d.Gate.Validate())
	requireField(&v, "dispatchId", d.DispatchID)
	v.absorb("outcome", d.Outcome.Validate())
	if d.Tier != "" {
		v.absorb("tier", d.Tier.Validate())
	}
	outcome := d.Outcome
	if outcome == "" {
		outcome = DecisionGatePending
	}
	if outcome != DecisionGatePending && d.DecidedAt == nil {
		v.add("decidedAt", "is required once a gate is answered")
	}
	if outcome == DecisionGatePending && d.DecidedAt != nil {
		v.add("decidedAt", "must be empty while the gate is pending")
	}
	if outcome == DecisionGateWaived && strings.TrimSpace(d.DecidedBy) == "" {
		v.add("decidedBy", "is required for a waiver: a waived gate names the person who waived it")
	}
	return v.err()
}

// OrchestrationGateRequirements names the gates that must pass before a run
// enters a phase. Entering review needs the change to stay inside its scope and
// to carry verification evidence; entering the merge needs an independent
// approval and a mergeable pull request; completing needs the merge gate. A
// phase with no requirement is bookkeeping: it records where the run is without
// deciding anything.
func OrchestrationGateRequirements(to OrchestrationPhase) []DecisionGate {
	switch to {
	case OrchestrationPhaseReviewing:
		return []DecisionGate{DecisionGateScope, DecisionGateVerify}
	case OrchestrationPhaseMerging:
		return []DecisionGate{DecisionGateReview, DecisionGateMerge}
	case OrchestrationPhaseCompleted:
		return []DecisionGate{DecisionGateMerge}
	default:
		return nil
	}
}

// DecisionGateSet collects the gate decisions of one dispatch run, newest
// decision per gate.
type DecisionGateSet struct {
	// DispatchID is the dispatch every decision in the set belongs to.
	DispatchID string `json:"dispatchId"`
	// Decisions holds at most one answer per gate; deciding a gate again
	// replaces the earlier answer.
	Decisions []DecisionGateDecision `json:"decisions,omitempty"`
}

// Validate returns a *ValidationError describing every invalid decision in the
// set.
func (s DecisionGateSet) Validate() error {
	var v ValidationError
	requireField(&v, "dispatchId", s.DispatchID)
	seen := make(map[DecisionGate]struct{}, len(s.Decisions))
	for i, decision := range s.Decisions {
		prefix := fmt.Sprintf("decisions[%d]", i)
		v.absorb(prefix, decision.Validate())
		if _, duplicate := seen[decision.Gate]; duplicate {
			v.add(prefix+".gate", fmt.Sprintf("duplicate gate %q", decision.Gate))
			continue
		}
		seen[decision.Gate] = struct{}{}
		if s.DispatchID != "" && decision.DispatchID != "" && decision.DispatchID != s.DispatchID {
			v.add(prefix+".dispatchId", fmt.Sprintf("must be %q", s.DispatchID))
		}
	}
	return v.err()
}

// Decide returns a copy of the set with decision recorded, replacing any
// earlier answer for the same gate. A decision for another dispatch is refused
// instead of silently joining the set.
func (s DecisionGateSet) Decide(decision DecisionGateDecision) (DecisionGateSet, error) {
	if s.DispatchID != "" && decision.DispatchID != "" && decision.DispatchID != s.DispatchID {
		return DecisionGateSet{}, fmt.Errorf("protocol: gate decision for dispatch %q does not belong to dispatch %q",
			decision.DispatchID, s.DispatchID)
	}
	if err := decision.Validate(); err != nil {
		return DecisionGateSet{}, err
	}
	out := DecisionGateSet{DispatchID: s.DispatchID, Decisions: append([]DecisionGateDecision(nil), s.Decisions...)}
	if out.DispatchID == "" {
		out.DispatchID = decision.DispatchID
	}
	for i, existing := range out.Decisions {
		if existing.Gate == decision.Gate {
			out.Decisions[i] = decision
			return out, nil
		}
	}
	out.Decisions = append(out.Decisions, decision)
	return out, nil
}

// Outcome returns the answer of one gate. A gate nobody answered is pending.
func (s DecisionGateSet) Outcome(gate DecisionGate) DecisionGateOutcome {
	for _, decision := range s.Decisions {
		if decision.Gate == gate {
			if decision.Outcome == "" {
				return DecisionGatePending
			}
			return decision.Outcome
		}
	}
	return DecisionGatePending
}

// Passes returns nil when every named gate passed or was waived, and an error
// naming the gates that are still pending or failed.
func (s DecisionGateSet) Passes(gates ...DecisionGate) error {
	var blocked []string
	for _, gate := range gates {
		switch s.Outcome(gate) {
		case DecisionGatePassed, DecisionGateWaived:
		case DecisionGateFailed:
			blocked = append(blocked, string(gate)+" (failed)")
		default:
			blocked = append(blocked, string(gate)+" (pending)")
		}
	}
	if len(blocked) == 0 {
		return nil
	}
	return fmt.Errorf("protocol: decision gates not passed: %s", strings.Join(blocked, ", "))
}

// Admit reports whether the run may move from one phase to the next: the
// transition has to be allowed by the state machine and every gate the change
// requires has to be passed or waived.
func (s DecisionGateSet) Admit(from, to OrchestrationPhase) error {
	if !CanAdvanceOrchestration(from, to) {
		return fmt.Errorf("%w: %q may not follow %q", ErrOrchestrationTransition, to, from)
	}
	if err := s.Passes(OrchestrationGateRequirements(to)...); err != nil {
		return fmt.Errorf("%w: %v", ErrOrchestrationTransition, err)
	}
	return nil
}
