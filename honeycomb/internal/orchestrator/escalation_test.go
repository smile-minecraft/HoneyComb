package orchestrator

import (
	"errors"
	"strings"
	"testing"
)

// planDraft is the draft a bot asks for in the escalation tests.
func planDraft() EscalatePlanInput {
	return EscalatePlanInput{
		Title:           "Ship the bot-to-lead channel",
		Objective:       "let an L1 bot hand an approved plan to a project lead",
		DraftAcceptance: []string{"a human approves the card before any work starts"},
		NonGoals:        []string{"no external chat SDK and no gateway"},
		ContextRefs:     []string{"honeycomb/internal/orchestrator/doc.go"},
	}
}

// TestEscalatePlanDraftsAnOpenPlanAndReturnsAPendingCard pins the draft half of
// the workflow: a bot can only create an open plan with an objective and draft
// acceptance criteria, and it gets back a pending card to show a human.
func TestEscalatePlanDraftsAnOpenPlanAndReturnsAPendingCard(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	bot := env.bot("work")

	card, err := bot.EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() = %v", err)
	}
	if card.Status != EscalationPending {
		t.Errorf("Status = %q, want %q", card.Status, EscalationPending)
	}
	if card.CardID == "" || card.PlanID == "" {
		t.Fatalf("card = %+v, want a card id and a plan id", card)
	}
	if card.DomainID != "work" || card.BotName != "Work Bot" || card.Avatar != "work.png" {
		t.Errorf("card author = %q/%q/%q, want the configured bot identity", card.DomainID, card.BotName, card.Avatar)
	}
	if card.TargetProjectID != "proj-1" {
		t.Errorf("TargetProjectID = %q, want the default project", card.TargetProjectID)
	}
	if card.Objective != planDraft().Objective {
		t.Errorf("Objective = %q, want the requested objective", card.Objective)
	}
	if len(card.DraftAcceptance) != 1 || len(card.NonGoals) != 1 {
		t.Errorf("card = %+v, want the draft acceptance and non goals", card)
	}
	if card.ApprovedAt != nil || card.ApprovedBy != "" {
		t.Errorf("card = %+v, want an unapproved card", card)
	}
	if !card.CreatedAt.Equal(env.clock.Now()) || !card.UpdatedAt.Equal(env.clock.Now()) {
		t.Errorf("card timestamps = %s/%s, want the injected clock", card.CreatedAt, card.UpdatedAt)
	}

	created := env.work.createdInputs()
	if len(created) != 1 {
		t.Fatalf("CreateWork calls = %d, want the one plan draft", len(created))
	}
	draft := created[0]
	if draft.Kind != planKind {
		t.Errorf("Kind = %q, want %q", draft.Kind, planKind)
	}
	if draft.ProjectID != "proj-1" || draft.Objective != planDraft().Objective {
		t.Errorf("draft = %+v, want the objective on the target project", draft)
	}
	if len(draft.Acceptance) != 1 || draft.Acceptance[0] != planDraft().DraftAcceptance[0] {
		t.Errorf("Acceptance = %v, want the draft acceptance criteria", draft.Acceptance)
	}
	if draft.Actor != "Work Bot" {
		t.Errorf("Actor = %q, want the bot that asked for the escalation", draft.Actor)
	}
	detail, err := env.work.GetWork(ctx, card.PlanID)
	if err != nil {
		t.Fatalf("GetWork() = %v", err)
	}
	if detail.Work.Status != "open" {
		t.Errorf("plan status = %q, want the plan to be drafted open", detail.Work.Status)
	}

	stored, err := env.sup.Escalation(card.CardID)
	if err != nil {
		t.Fatalf("Escalation() = %v", err)
	}
	if stored.Status != EscalationPending {
		t.Errorf("stored Status = %q, want %q", stored.Status, EscalationPending)
	}
	if len(env.sup.Escalations()) != 1 {
		t.Errorf("Escalations() = %d cards, want 1", len(env.sup.Escalations()))
	}
	if env.events.count(EventEscalationCreated) != 1 {
		t.Errorf("published %d creation events, want 1", env.events.count(EventEscalationCreated))
	}
}

// TestEscalatePlanRequiresATitleOrObjective keeps an empty escalation from
// creating a work item nobody can read.
func TestEscalatePlanRequiresATitleOrObjective(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	if _, err := env.bot("work").EscalatePlan(ctx, EscalatePlanInput{}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("EscalatePlan() error = %v, want %v", err, ErrInvalidConfig)
	}
	if created := env.work.createdInputs(); len(created) != 0 {
		t.Errorf("CreateWork calls = %d, want none", len(created))
	}
}

// TestApproveEscalationWakesTheLeadWithANamedBotMessage pins the approval half:
// the card moves to approved and the project lead receives one channel message
// under the bot identity, quoting the card and the plan it belongs to.
func TestApproveEscalationWakesTheLeadWithANamedBotMessage(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	bot := env.bot("work")

	card, err := bot.EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() = %v", err)
	}
	approved, err := env.sup.ApproveEscalation(ctx, card.CardID, Approval{Actor: "human:alice", Text: "approved, split it into tasks"})
	if err != nil {
		t.Fatalf("ApproveEscalation() = %v", err)
	}
	if approved.Status != EscalationApproved {
		t.Errorf("Status = %q, want %q", approved.Status, EscalationApproved)
	}
	if approved.ApprovedBy != "human:alice" || approved.ApprovalText != "approved, split it into tasks" {
		t.Errorf("approval = %q/%q, want the recorded decision", approved.ApprovedBy, approved.ApprovalText)
	}
	if approved.ApprovedAt == nil || !approved.ApprovedAt.Equal(env.clock.Now()) {
		t.Errorf("ApprovedAt = %v, want the injected clock", approved.ApprovedAt)
	}

	status, err := env.lead().Status(ctx)
	if err != nil {
		t.Fatalf("Status() = %v", err)
	}
	if len(status.Messages) != 1 {
		t.Fatalf("lead messages = %d, want the one approval message", len(status.Messages))
	}
	msg := status.Messages[0]
	if msg.BotName != "Work Bot" || msg.Avatar != "work.png" {
		t.Errorf("message author = %q/%q, want the named bot identity", msg.BotName, msg.Avatar)
	}
	if msg.Badge != BadgeApp {
		t.Errorf("Badge = %q, want %q for a message a human approved in the app", msg.Badge, BadgeApp)
	}
	if msg.PlanID != card.PlanID {
		t.Errorf("PlanID = %q, want %q", msg.PlanID, card.PlanID)
	}
	if msg.Text != "approved, split it into tasks" {
		t.Errorf("Text = %q, want the approval text", msg.Text)
	}
	quote := msg.ReplyContext
	if quote.CardID != card.CardID || quote.PlanID != card.PlanID {
		t.Errorf("ReplyContext = %+v, want the card and plan it answers", quote)
	}
	if quote.DomainID != "work" || quote.ProjectID != "proj-1" || quote.Actor != "human:alice" {
		t.Errorf("ReplyContext = %+v, want the domain, project and actor of the approval", quote)
	}
	if msg.SentAt.IsZero() {
		t.Error("SentAt is zero, want the approval timestamp")
	}
	if env.events.count(EventChannelMessage) != 1 {
		t.Errorf("published %d channel messages, want 1", env.events.count(EventChannelMessage))
	}
	if env.events.count(EventEscalationApproved) != 1 {
		t.Errorf("published %d approval events, want 1", env.events.count(EventEscalationApproved))
	}
}

// TestApproveEscalationTwiceIsRefused pins the idempotency guard: a second
// approval fails loudly and no second message reaches the lead.
func TestApproveEscalationTwiceIsRefused(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	bot := env.bot("work")

	card, err := bot.EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() = %v", err)
	}
	if _, err := env.sup.ApproveEscalation(ctx, card.CardID, Approval{Actor: "human:alice"}); err != nil {
		t.Fatalf("ApproveEscalation() = %v", err)
	}
	again, err := env.sup.ApproveEscalation(ctx, card.CardID, Approval{Actor: "human:bob"})
	if !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("second ApproveEscalation() error = %v, want %v", err, ErrInvalidTransition)
	}
	if again.Status != EscalationApproved {
		t.Errorf("returned Status = %q, want the card left in %q", again.Status, EscalationApproved)
	}

	status, err := env.lead().Status(ctx)
	if err != nil {
		t.Fatalf("Status() = %v", err)
	}
	if len(status.Messages) != 1 {
		t.Errorf("lead messages = %d, want the plan dispatched exactly once", len(status.Messages))
	}
	if env.events.count(EventChannelMessage) != 1 {
		t.Errorf("published %d channel messages, want 1", env.events.count(EventChannelMessage))
	}
	if env.events.count(EventEscalationApproved) != 1 {
		t.Errorf("published %d approval events, want 1", env.events.count(EventEscalationApproved))
	}
}

// TestRequestRevisionSendsTheCardBackAndTheBotDraftsAReplacement pins the
// revision loop: a pending card is sent back with a note, the revised card can no
// longer be approved, and the replacement draft names the card it replaces.
func TestRequestRevisionSendsTheCardBackAndTheBotDraftsAReplacement(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	bot := env.bot("work")

	card, err := bot.EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() = %v", err)
	}
	revised, err := env.sup.RequestRevision(ctx, card.CardID, RevisionRequest{Actor: "human:bob", Note: "narrow the scope to the supervision tree"})
	if err != nil {
		t.Fatalf("RequestRevision() = %v", err)
	}
	if revised.Status != EscalationRevisionRequested {
		t.Errorf("Status = %q, want %q", revised.Status, EscalationRevisionRequested)
	}
	if revised.RevisionNote != "narrow the scope to the supervision tree" || revised.RevisionRequestedBy != "human:bob" {
		t.Errorf("revision = %q/%q, want the recorded note and actor", revised.RevisionNote, revised.RevisionRequestedBy)
	}
	if _, err := env.sup.ApproveEscalation(ctx, card.CardID, Approval{Actor: "human:alice"}); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("approving a revised card error = %v, want %v", err, ErrInvalidTransition)
	}
	if _, err := env.sup.RequestRevision(ctx, card.CardID, RevisionRequest{Actor: "human:bob"}); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("revising the same card twice error = %v, want %v", err, ErrInvalidTransition)
	}

	next := planDraft()
	next.Title = "Ship the bot-to-lead channel, supervision tree only"
	next.RevisionOf = card.CardID
	replacement, err := bot.EscalatePlan(ctx, next)
	if err != nil {
		t.Fatalf("EscalatePlan() of the replacement = %v", err)
	}
	if replacement.Status != EscalationPending {
		t.Errorf("Status = %q, want %q", replacement.Status, EscalationPending)
	}
	if replacement.RevisionOf != card.CardID {
		t.Errorf("RevisionOf = %q, want %q", replacement.RevisionOf, card.CardID)
	}
	if replacement.CardID == card.CardID || replacement.PlanID == card.PlanID {
		t.Errorf("replacement = %+v, want its own card and plan", replacement)
	}

	// A replacement of a card that is not in revision_requested is refused, so a
	// bot cannot fork a plan behind the back of the human who approved it.
	fork := planDraft()
	fork.RevisionOf = replacement.CardID
	if _, err := bot.EscalatePlan(ctx, fork); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("replacing a pending card error = %v, want %v", err, ErrInvalidTransition)
	}

	if _, err := env.sup.ApproveEscalation(ctx, replacement.CardID, Approval{Actor: "human:alice"}); err != nil {
		t.Fatalf("ApproveEscalation() of the replacement = %v", err)
	}
	if env.events.count(EventEscalationRevision) != 1 {
		t.Errorf("published %d revision events, want 1", env.events.count(EventEscalationRevision))
	}
	status, err := env.lead().Status(ctx)
	if err != nil {
		t.Fatalf("Status() = %v", err)
	}
	if len(status.Messages) != 1 {
		t.Fatalf("lead messages = %d, want the one approval of the replacement", len(status.Messages))
	}
	if status.Messages[0].PlanID != replacement.PlanID {
		t.Errorf("message PlanID = %q, want the replacement plan %q", status.Messages[0].PlanID, replacement.PlanID)
	}
}

// TestCancelEscalationWithdrawsTheCard pins the withdrawal path: a cancelled card
// can be neither approved nor cancelled again, and it never reaches the lead.
func TestCancelEscalationWithdrawsTheCard(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	bot := env.bot("work")

	card, err := bot.EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() = %v", err)
	}
	cancelled, err := env.sup.CancelEscalation(ctx, card.CardID, Cancellation{Actor: "human:carol", Reason: "duplicate of another draft"})
	if err != nil {
		t.Fatalf("CancelEscalation() = %v", err)
	}
	if cancelled.Status != EscalationCancelled {
		t.Errorf("Status = %q, want %q", cancelled.Status, EscalationCancelled)
	}
	if cancelled.CancelReason != "duplicate of another draft" || cancelled.CancelledBy != "human:carol" {
		t.Errorf("cancellation = %q/%q, want the recorded reason and actor", cancelled.CancelReason, cancelled.CancelledBy)
	}
	if _, err := env.sup.ApproveEscalation(ctx, card.CardID, Approval{Actor: "human:alice"}); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("approving a cancelled card error = %v, want %v", err, ErrInvalidTransition)
	}
	if _, err := env.sup.CancelEscalation(ctx, card.CardID, Cancellation{Actor: "human:carol"}); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("cancelling the same card twice error = %v, want %v", err, ErrInvalidTransition)
	}

	status, err := env.lead().Status(ctx)
	if err != nil {
		t.Fatalf("Status() = %v", err)
	}
	if len(status.Messages) != 0 {
		t.Errorf("lead messages = %d, want none for a withdrawn plan", len(status.Messages))
	}
	if env.events.count(EventEscalationCancelled) != 1 {
		t.Errorf("published %d cancellation events, want 1", env.events.count(EventEscalationCancelled))
	}
	if env.events.count(EventChannelMessage) != 0 {
		t.Errorf("published %d channel messages, want none", env.events.count(EventChannelMessage))
	}
}

// TestEscalationDecisionsOnAnUnknownCardFailLoudly pins that every decision on a
// card that does not exist reports ErrUnknownEscalation instead of inventing one.
func TestEscalationDecisionsOnAnUnknownCardFailLoudly(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)

	if _, err := env.sup.ApproveEscalation(ctx, "card-404", Approval{Actor: "human:alice"}); !errors.Is(err, ErrUnknownEscalation) {
		t.Errorf("ApproveEscalation() error = %v, want %v", err, ErrUnknownEscalation)
	}
	if _, err := env.sup.RequestRevision(ctx, "card-404", RevisionRequest{Actor: "human:alice"}); !errors.Is(err, ErrUnknownEscalation) {
		t.Errorf("RequestRevision() error = %v, want %v", err, ErrUnknownEscalation)
	}
	if _, err := env.sup.CancelEscalation(ctx, "card-404", Cancellation{Actor: "human:alice"}); !errors.Is(err, ErrUnknownEscalation) {
		t.Errorf("CancelEscalation() error = %v, want %v", err, ErrUnknownEscalation)
	}
	if _, err := env.sup.Escalation("card-404"); !errors.Is(err, ErrUnknownEscalation) {
		t.Errorf("Escalation() error = %v, want %v", err, ErrUnknownEscalation)
	}
}

// TestEscalationCardIDsCarryABootComponent pins that a card id names the tree
// that minted it. An approval id stored in a GenUI artifact outlives the process
// that rendered it, so two trees - two boots of the same daemon - must not mint
// the same id for their first card, or a stale artifact would name a card it never
// described.
func TestEscalationCardIDsCarryABootComponent(t *testing.T) {
	ctx := testContext(t)
	first := newTestEnv(t, nil)
	second := newTestEnv(t, nil)

	firstCard, err := first.bot("work").EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() of the first tree = %v", err)
	}
	secondCard, err := second.bot("work").EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() of the second tree = %v", err)
	}
	if firstCard.CardID == secondCard.CardID {
		t.Fatalf("both trees named their first card %q, want ids a restart cannot collide on", firstCard.CardID)
	}
	if !strings.HasPrefix(firstCard.CardID, "card-") || !strings.HasSuffix(firstCard.CardID, "-1") {
		t.Fatalf("card id = %q, want card-<boot>-<sequence>", firstCard.CardID)
	}
	bootComponent := strings.TrimSuffix(strings.TrimPrefix(firstCard.CardID, "card-"), "-1")
	if bootComponent == "" {
		t.Fatalf("card id = %q, want a boot component between card- and the sequence", firstCard.CardID)
	}

	// Inside one tree the ids still differ by their sequence, so two cards of one
	// boot never share an id either.
	other, err := first.bot("work").EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() of the second card = %v", err)
	}
	if other.CardID == firstCard.CardID {
		t.Fatalf("two cards of one tree share the id %q", other.CardID)
	}
	otherBoot := strings.TrimSuffix(strings.TrimPrefix(other.CardID, "card-"), "-2")
	if otherBoot != bootComponent {
		t.Fatalf("card ids of one tree = %q and %q, want the same boot component", firstCard.CardID, other.CardID)
	}
}

// TestApproveEscalationIsRefusedWhileTheKillSwitchIsEngaged pins that a stopped
// workspace does not dispatch an approved plan, and that the card stays pending
// so the decision can be made once the workspace is running again.
func TestApproveEscalationIsRefusedWhileTheKillSwitchIsEngaged(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	bot := env.bot("work")

	card, err := bot.EscalatePlan(ctx, planDraft())
	if err != nil {
		t.Fatalf("EscalatePlan() = %v", err)
	}
	env.sup.KillSwitch().Engage("operator", "stop the workspace")
	if _, err := env.sup.ApproveEscalation(ctx, card.CardID, Approval{Actor: "human:alice"}); !errors.Is(err, ErrKillSwitchEngaged) {
		t.Fatalf("ApproveEscalation() error = %v, want %v", err, ErrKillSwitchEngaged)
	}
	pending, err := env.sup.Escalation(card.CardID)
	if err != nil {
		t.Fatalf("Escalation() = %v", err)
	}
	if pending.Status != EscalationPending {
		t.Errorf("Status = %q, want the card to stay %q", pending.Status, EscalationPending)
	}
	if env.events.count(EventChannelMessage) != 0 {
		t.Errorf("published %d channel messages, want none while engaged", env.events.count(EventChannelMessage))
	}

	env.sup.KillSwitch().Reset("operator", "resume the workspace")
	approved, err := env.sup.ApproveEscalation(ctx, card.CardID, Approval{Actor: "human:alice"})
	if err != nil {
		t.Fatalf("ApproveEscalation() after Reset() = %v", err)
	}
	if approved.Status != EscalationApproved {
		t.Errorf("Status = %q, want %q", approved.Status, EscalationApproved)
	}
	if env.events.count(EventChannelMessage) != 1 {
		t.Errorf("published %d channel messages, want 1", env.events.count(EventChannelMessage))
	}
}

// TestPostBotMessageCarriesABotAuthoredIdentity pins the channel entry point a
// bot uses to speak to a lead outside an escalation: the message keeps the bot
// badge, the quoted context and the plan it refers to.
func TestPostBotMessageCarriesABotAuthoredIdentity(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)

	msg := BotMessage{
		BotName: "Work Bot",
		Avatar:  "work.png",
		Badge:   BadgeBot,
		ReplyContext: ReplyContext{
			CardID:    "card-7",
			PlanID:    "plan-7",
			DomainID:  "work",
			ProjectID: "proj-1",
			Actor:     "bot:work",
		},
		PlanID: "plan-7",
		Text:   "two items of plan-7 are blocked on a review",
	}
	status, err := env.sup.PostBotMessage(ctx, "proj-1", msg)
	if err != nil {
		t.Fatalf("PostBotMessage() = %v", err)
	}
	if status.ProjectID != "proj-1" {
		t.Errorf("ProjectID = %q, want proj-1", status.ProjectID)
	}
	if len(status.Messages) != 1 {
		t.Fatalf("messages = %d, want the one posted message", len(status.Messages))
	}
	got := status.Messages[0]
	if got.Badge != BadgeBot || got.BotName != "Work Bot" || got.Avatar != "work.png" {
		t.Errorf("message = %+v, want the bot authored identity", got)
	}
	if got.PlanID != "plan-7" || got.ReplyContext.CardID != "card-7" || got.ReplyContext.Actor != "bot:work" {
		t.Errorf("message = %+v, want the quoted card, plan and actor", got)
	}
	if !got.SentAt.Equal(env.clock.Now()) {
		t.Errorf("SentAt = %s, want the injected clock", got.SentAt)
	}
	if env.events.count(EventChannelMessage) != 1 {
		t.Errorf("published %d channel messages, want 1", env.events.count(EventChannelMessage))
	}
	events := env.events.byKind(EventChannelMessage)
	if !strings.Contains(string(events[0].Payload), "two items of plan-7 are blocked on a review") {
		t.Errorf("event payload = %s, want the message text", events[0].Payload)
	}
}
