package intellect

import "time"

// Work lifecycle states an Observation may carry. They are the HiveWork status
// strings themselves, so the wiring layer copies a work item across without a
// second vocabulary that could drift.
const (
	// WorkStatusOpen is a work item nobody claimed yet.
	WorkStatusOpen = "open"
	// WorkStatusInProgress is a claimed work item.
	WorkStatusInProgress = "in_progress"
	// WorkStatusBlocked is a work item waiting on a dependency, a human or a
	// tripped loop breaker.
	WorkStatusBlocked = "blocked"
	// WorkStatusReview is a work item waiting for a reviewer, or for the human
	// approval an escalated review needs.
	WorkStatusReview = "review"
	// WorkStatusDone is a completed work item.
	WorkStatusDone = "done"
	// WorkStatusCancelled is a withdrawn work item.
	WorkStatusCancelled = "cancelled"
)

// WorkObservation is one work item as the rules see it. Every field is a plain
// value, so a test drives all five rules without a database, a daemon or a
// network, and the daemon owns the translation from its own sources.
type WorkObservation struct {
	// WorkID and ProjectID identify the item and the project a directive about
	// it addresses. A work without both is skipped by every rule.
	WorkID    string
	ProjectID string
	// Title is the human readable name of the item.
	Title string
	// Status is one of the WorkStatus constants.
	Status string
	// Priority and Risk carry the HiveWork priority and risk strings of the
	// item, for example "high".
	Priority string
	Risk     string
	// ScopePaths are the paths the item may touch. The parallel batch rule needs
	// them to decide whether two items can run side by side.
	ScopePaths []string
	// DependsOn names the work items this one waits for. The parallel batch rule
	// needs them to keep an item whose dependencies are not done out of a batch,
	// exactly as the HiveWork readiness check does.
	DependsOn []string
	// CreatedAt is the moment the item was created. The parallel batch rule
	// orders candidates by priority and then by age, the order HiveWork
	// dispatches in, so the reported batch is the one a lead would pick.
	CreatedAt time.Time
	// VerifyFailed reports that the newest verification run of the item failed.
	VerifyFailed bool
	// VerifySignature names that failure, for example the error signature of the
	// run. A different signature is a different observation, so the engine
	// notifies again instead of treating the second failure as a repeat.
	VerifySignature string
	// VerifyOutputRef names where the failing output lives, for example the
	// command or the output file of the run.
	VerifyOutputRef string
	// ReviewHighRisk reports that the review of the item touches a high risk
	// change, and ReviewHighRiskFiles lists the files when the caller knows
	// them. Either one promotes a review directive to tier 2.
	ReviewHighRisk      bool
	ReviewHighRiskFiles []string
	// LoopBreakerTripped reports that the item was blocked automatically after
	// repeated identical verification failures or an exhausted verify budget.
	LoopBreakerTripped bool
	// UpdatedAt is the time of the last change of the item.
	UpdatedAt time.Time
}

// GateKind names the human decision a GateObservation waits for.
type GateKind string

const (
	// GateApproval is a pending approval card.
	GateApproval GateKind = "approval"
	// GateLoopBreaker is a work item the loop breaker blocked, so its next step
	// needs a human decision.
	GateLoopBreaker GateKind = "loop_breaker"
	// GateBotEscalation is an escalation of a bot that waits for a person to
	// answer it. A bot that asked a question is a bot that stops working until
	// someone answers, so the gate rule counts it like an approval card.
	GateBotEscalation GateKind = "bot_escalation"
)

// GateObservation is one decision a human still owes the pipeline. The human
// gate rule aggregates the gates of one project into a single directive.
type GateObservation struct {
	// GateID identifies the decision, for example the approval card id. A gate
	// without an id is skipped, because a directive cannot name it.
	GateID string
	// Kind is one of the GateKind constants.
	Kind GateKind
	// Title is the human readable name of the decision.
	Title string
	// WorkID names the work item the decision belongs to, when there is one.
	WorkID string
	// ProjectID names the project the decision belongs to. An empty value falls
	// back to the project of the observation.
	ProjectID string
	// Priority is the HiveWork priority string of the decision, for example
	// "urgent". A higher priority moves a gate towards the front of the
	// aggregated card list.
	Priority string
	// WaitingSince is the moment the decision started waiting. An older gate
	// moves towards the front of the aggregated card list.
	WaitingSince time.Time
}

// ContextObservation is the context window and quota usage of one session.
type ContextObservation struct {
	// SessionID identifies the session. A context without an id is skipped.
	SessionID string
	// ProjectID names the project the session works on. An empty value falls
	// back to the project of the observation.
	ProjectID string
	// Percent is the share of the context window already used, on the 0..100
	// scale of protocol.ContextThreshold.Percent.
	Percent float64
	// QuotaWarnings names the quota buckets that are warning. Any entry raises
	// the context pressure rule even when the context window itself is still
	// small.
	QuotaWarnings []string
	// UpdatedAt is the time the usage snapshot was recorded.
	UpdatedAt time.Time
}

// Observation is everything the rules see in one evaluation. The engine never
// reaches out for more: a caller collects one observation from whatever it
// watches, and the same observation always produces the same findings.
type Observation struct {
	// ProjectID is the project a finding falls back to when the observation
	// item itself names none.
	ProjectID string
	// SelectedWorkID is the work item the human is looking at. It decides which
	// verify failure may escalate to tier 2 and which review is reported at all;
	// an empty value means nothing is selected.
	SelectedWorkID string
	// SelectionConfirmed reports that SelectedWorkID is the item the desktop
	// really has selected. The daemon holds no UI selection of its own: until the
	// desktop sends its focus over, the daemon sets this to false and the rules
	// keep every tier 2 escalation of the selected item back, because switching
	// the deck of a human who looks at something else is worse than a missed
	// nudge. A caller that knows the selection sets it and earns the tier 2
	// auto-follow.
	SelectionConfirmed bool
	// Work holds the work items of the board.
	Work []WorkObservation
	// RelatedStatus maps a work id the Work list does not carry to the lifecycle
	// status the caller knows for it, so a dependency that is already done can
	// be told from one whose state nobody knows. The parallel batch rule treats
	// a dependency that is neither listed in Work nor named here as unfinished,
	// which is what HiveWork does with a dependency missing from its graph.
	RelatedStatus map[string]string
	// Contexts holds the context and quota usage of the observed sessions.
	Contexts []ContextObservation
	// Gates holds the decisions waiting for a human.
	Gates []GateObservation
}
