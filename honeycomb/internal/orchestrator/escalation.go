package orchestrator

import "time"

// EscalationState is the lifecycle state of one escalate_to_project card.
type EscalationState string

const (
	// EscalationPending reports a card that waits for a human decision.
	EscalationPending EscalationState = "pending"
	// EscalationApproved reports a card a human accepted; the plan was handed to
	// the project lead.
	EscalationApproved EscalationState = "approved"
	// EscalationRevisionRequested reports a card a human sent back for a rewrite.
	EscalationRevisionRequested EscalationState = "revision_requested"
	// EscalationCancelled reports a card that was withdrawn.
	EscalationCancelled EscalationState = "cancelled"
)

// Badge values a channel message carries next to its author name.
const (
	// BadgeBot marks a message produced by a bot itself.
	BadgeBot = "BOT"
	// BadgeApp marks a message a human produced inside the app, on behalf of the
	// named bot.
	BadgeApp = "APP"
)

// ReplyContext is the thread context a channel message quotes, so a reader can
// follow a message back to the card, the plan and the approval it belongs to.
type ReplyContext struct {
	// CardID is the escalation card the message answers.
	CardID string `json:"cardId,omitempty"`
	// PlanID is the HiveWork plan draft the message belongs to.
	PlanID string `json:"planId,omitempty"`
	// DomainID is the domain of the bot that spoke.
	DomainID string `json:"domainId,omitempty"`
	// ProjectID is the project the plan targets.
	ProjectID string `json:"projectId,omitempty"`
	// Actor is the human or actor that produced the message.
	Actor string `json:"actor,omitempty"`
}

// BotMessage is one message the bot-to-lead channel carries. It always arrives
// under a named bot identity, so the lead can label the message in the UI
// without asking who sent it.
type BotMessage struct {
	// BotName is the display name the message is signed with.
	BotName string `json:"botName"`
	// Avatar is the avatar reference the UI renders next to the name.
	Avatar string `json:"avatar,omitempty"`
	// Badge is BadgeBot for a bot authored message and BadgeApp for a message a
	// human approved through the app.
	Badge string `json:"badge"`
	// ReplyContext quotes the card and the plan the message belongs to.
	ReplyContext ReplyContext `json:"replyContext"`
	// PlanID is the HiveWork plan draft the message refers to.
	PlanID string `json:"planId,omitempty"`
	// Text is the message body.
	Text string `json:"text"`
	// SentAt is the timestamp the message entered the channel.
	SentAt time.Time `json:"sentAt"`
}

// EscalatePlanInput is the argument of Bot.EscalatePlan.
//
// A bot may only ask for a plan draft: the input carries an objective and draft
// acceptance criteria, never code, a patch, a branch or a command. That is why
// the request cannot express a coding instruction even if a provider tried to
// emit one.
type EscalatePlanInput struct {
	// Title is the plan title the card and the work item show.
	Title string `json:"title"`
	// Objective is the outcome the plan should reach.
	Objective string `json:"objective"`
	// DraftAcceptance lists the acceptance criteria the human may edit before the
	// plan is approved.
	DraftAcceptance []string `json:"draftAcceptance,omitempty"`
	// NonGoals lists what the plan must not do.
	NonGoals []string `json:"nonGoals,omitempty"`
	// ContextRefs lists references the lead should read.
	ContextRefs []string `json:"contextRefs,omitempty"`
	// TargetProjectID is the project the plan targets. Empty selects the default
	// project of the supervisor configuration.
	TargetProjectID string `json:"targetProjectId"`
	// RevisionOf names a card in revision_requested state that this draft
	// replaces.
	RevisionOf string `json:"revisionOf,omitempty"`
	// RequestedBy names the human or bot that asked for the escalation. Empty
	// selects the bot that owns the domain.
	RequestedBy string `json:"requestedBy,omitempty"`
}

// Approval is the human decision that promotes a plan draft.
type Approval struct {
	// Actor is the human or agent that approved the card.
	Actor string `json:"actor"`
	// Text is the message body the channel carries to the project lead. Empty
	// selects a default that quotes the plan objective.
	Text string `json:"text,omitempty"`
}

// RevisionRequest is the human decision that sends a card back for a rewrite.
type RevisionRequest struct {
	// Actor is the human or agent that asked for the revision.
	Actor string `json:"actor"`
	// Note explains what the next draft must change.
	Note string `json:"note,omitempty"`
}

// Cancellation withdraws a card.
type Cancellation struct {
	// Actor is the human or agent that withdrew the card.
	Actor string `json:"actor"`
	// Reason explains the withdrawal.
	Reason string `json:"reason,omitempty"`
}

// EscalationCard is the approval card the app renders for an
// escalate_to_project request. It is an immutable snapshot: a later read of the
// same card returns the state of that moment.
type EscalationCard struct {
	// CardID identifies the card.
	CardID string `json:"cardId"`
	// Status is the lifecycle state.
	Status EscalationState `json:"status"`
	// DomainID is the domain of the bot that raised the card.
	DomainID string `json:"domainId"`
	// BotName and Avatar identify the bot the card speaks for.
	BotName string `json:"botName"`
	Avatar  string `json:"avatar,omitempty"`
	// TargetProjectID is the project the plan targets.
	TargetProjectID string `json:"targetProjectId"`
	// Title and Objective describe the plan.
	Title     string `json:"title"`
	Objective string `json:"objective"`
	// DraftAcceptance and NonGoals carry the draft the human may edit.
	DraftAcceptance []string `json:"draftAcceptance,omitempty"`
	NonGoals        []string `json:"nonGoals,omitempty"`
	// PlanID is the HiveWork plan draft the card stands for.
	PlanID string `json:"planId"`
	// RevisionOf names the card this draft replaced, when it replaced one.
	RevisionOf string `json:"revisionOf,omitempty"`
	// CreatedAt and UpdatedAt bound the card lifetime.
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	// ApprovedAt, ApprovedBy and ApprovalText record the approval.
	ApprovedAt   *time.Time `json:"approvedAt,omitempty"`
	ApprovedBy   string     `json:"approvedBy,omitempty"`
	ApprovalText string     `json:"approvalText,omitempty"`
	// RevisionNote records why the card was sent back.
	RevisionNote string `json:"revisionNote,omitempty"`
	// CancelReason records why the card was withdrawn.
	CancelReason string `json:"cancelReason,omitempty"`
	// RevisionRequestedBy and CancelledBy name the actor of those transitions.
	RevisionRequestedBy string `json:"revisionRequestedBy,omitempty"`
	CancelledBy         string `json:"cancelledBy,omitempty"`
}

// clone returns a deep copy so a caller can never mutate card state.
func (c EscalationCard) clone() EscalationCard {
	out := c
	out.DraftAcceptance = append([]string(nil), c.DraftAcceptance...)
	out.NonGoals = append([]string(nil), c.NonGoals...)
	if c.ApprovedAt != nil {
		at := *c.ApprovedAt
		out.ApprovedAt = &at
	}
	return out
}

// transition applies one legal state change to the card. Every illegal change
// returns ErrInvalidTransition naming the state the card is in, which is what
// makes a repeated approval or a late cancellation fail loudly instead of
// dispatching the same plan twice.
func (c *EscalationCard) transition(target EscalationState, at time.Time) error {
	current := c.Status
	if current != EscalationPending {
		return transitionError(current, target)
	}
	c.Status = target
	c.UpdatedAt = at
	return nil
}

// transitionError builds the error of an illegal cardinal transition.
func transitionError(current, target EscalationState) error {
	return &TransitionError{Current: current, Target: target}
}

// TransitionError reports an escalation transition the state machine refuses. It
// wraps ErrInvalidTransition.
type TransitionError struct {
	// Current is the state the card is in.
	Current EscalationState
	// Target is the state the caller asked for.
	Target EscalationState
}

// Error implements error.
func (e *TransitionError) Error() string {
	return "orchestrator: escalation card in state " + string(e.Current) + " cannot move to " + string(e.Target)
}

// Unwrap makes errors.Is match ErrInvalidTransition.
func (e *TransitionError) Unwrap() error { return ErrInvalidTransition }

// noticeOf builds the notice of one alert so the bot and the human see the same
// text for the same event.
func noticeOf(alert Alert) Notice {
	return Notice{
		Kind:     alert.Kind,
		Severity: alert.Severity,
		Text:     alert.Message,
		CardID:   alert.CardID,
		PlanID:   alert.PlanID,
		WorkID:   alert.WorkID,
		At:       alert.At,
	}
}
