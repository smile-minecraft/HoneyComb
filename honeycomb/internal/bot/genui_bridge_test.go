package bot

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// fakeActionSink stands in for the GenUI action pipeline. It deduplicates a
// repeated requestId the way honeycomb/internal/genui does, so a test can prove
// that a replayed callback resolves an action once.
type fakeActionSink struct {
	mu      sync.Mutex
	events  []protocol.UIActionEvent
	actors  []string
	status  protocol.UIActionAckStatus
	message string
	err     error
	seen    map[string]protocol.UIActionAck
}

// HandleAction implements ActionSink.
func (f *fakeActionSink) HandleAction(_ context.Context, actor string, event protocol.UIActionEvent) (protocol.UIActionAck, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, event)
	f.actors = append(f.actors, actor)
	if f.err != nil {
		return protocol.UIActionAck{}, f.err
	}
	if f.seen == nil {
		f.seen = make(map[string]protocol.UIActionAck)
	}
	if _, ok := f.seen[event.RequestID]; ok {
		return protocol.UIActionAck{
			RequestID: event.RequestID,
			Status:    protocol.UIActionAckAlreadyResolved,
			Message:   "already resolved",
		}, nil
	}
	status := f.status
	if status == "" {
		status = protocol.UIActionAckDelivered
	}
	ack := protocol.UIActionAck{RequestID: event.RequestID, Status: status, Message: f.message}
	f.seen[event.RequestID] = ack
	return ack, nil
}

// calls reports how often the pipeline was called.
func (f *fakeActionSink) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.events)
}

// lastEvent returns the last event the pipeline saw.
func (f *fakeActionSink) lastEvent() protocol.UIActionEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.events) == 0 {
		return protocol.UIActionEvent{}
	}
	return f.events[len(f.events)-1]
}

// lastActor returns the actor of the last event.
func (f *fakeActionSink) lastActor() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.actors) == 0 {
		return ""
	}
	return f.actors[len(f.actors)-1]
}

// genUITestRouter builds a router over a fake pipeline and an allowlist holding
// one operator per adapter.
func genUITestRouter(t *testing.T, sink *fakeActionSink, now *time.Time) (*GenUIRouter, *CallbackSigner, *AuditLog) {
	t.Helper()
	auth := NewAuthorizer()
	if err := auth.Allow(AdapterDiscord, "user-1"); err != nil {
		t.Fatalf("Allow(discord) error = %v", err)
	}
	if err := auth.Allow(AdapterTelegram, "4242"); err != nil {
		t.Fatalf("Allow(telegram) error = %v", err)
	}
	audit := NewAuditLog(16)
	signer := genUITestSigner(t, now, CallbackSignerOptions{TTL: time.Hour})
	var pipeline ActionSink
	if sink != nil {
		pipeline = sink
	}
	router, err := NewGenUIRouter(signer, GenUIRouterOptions{
		Sink:      pipeline,
		Authorize: auth.Allowed,
		Audit:     audit,
		Now:       func() time.Time { return *now },
		Limit:     8,
	})
	if err != nil {
		t.Fatalf("NewGenUIRouter() error = %v", err)
	}
	return router, signer, audit
}

// genUIIssuedCard translates and signs the fixture card.
func genUIIssuedCard(t *testing.T, router *GenUIRouter) GenUICard {
	t.Helper()
	card, err := TranslateGenUIArtifact(genUITestArtifact(t), GenUIOptions{})
	if err != nil {
		t.Fatalf("TranslateGenUIArtifact() error = %v", err)
	}
	issued, err := router.Issue(card)
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	return issued
}

func TestGenUIRouterIssueSignsEveryCallbackButton(t *testing.T) {
	now := genUITestStamp()
	router, signer, _ := genUITestRouter(t, &fakeActionSink{}, &now)
	card := genUIIssuedCard(t, router)
	if len(card.Actions) != 3 {
		t.Fatalf("issued actions = %d, want 3", len(card.Actions))
	}
	for _, action := range card.Actions {
		if !IsGenUICallbackData(action.CallbackData) {
			t.Fatalf("action %q carries no signed payload: %q", action.ActionID, action.CallbackData)
		}
		if len(action.CallbackData) > telegramMaxGenUICallbackBytes {
			t.Fatalf("action %q payload is %d bytes", action.ActionID, len(action.CallbackData))
		}
		if strings.Contains(action.CallbackData, card.ArtifactID) {
			t.Fatalf("action %q leaks the artifact id into the payload", action.ActionID)
		}
		// The payload verifies with the deployment secret alone: nothing in it
		// claims an actor or a target of its own.
		if _, err := signer.Verify(action.CallbackData); err != nil {
			t.Fatalf("Verify(%q) error = %v", action.ActionID, err)
		}
	}
}

func TestGenUIRouterHandlePressDeliversEvent(t *testing.T) {
	now := genUITestStamp()
	sink := &fakeActionSink{}
	router, _, _ := genUITestRouter(t, sink, &now)
	card := genUIIssuedCard(t, router)
	approve := genUIActionByID(t, card, "act_approve")

	res := router.HandlePress(context.Background(), GenUIPress{
		Adapter:   AdapterDiscord,
		ActorID:   "user-1",
		ActorName: "operator",
		Data:      approve.CallbackData,
	})
	if !res.Accepted {
		t.Fatalf("press refused: %q", res.Text)
	}
	if sink.calls() != 1 {
		t.Fatalf("pipeline calls = %d, want 1", sink.calls())
	}
	event := sink.lastEvent()
	if event.ArtifactID != "art_1" || event.ArtifactVersion != 3 ||
		event.NodeID != "n_approval" || event.ActionID != "act_approve" ||
		event.Target != protocol.UIActionTargetApprovalDecision {
		t.Fatalf("event = %+v", event)
	}
	if event.Actor != "discord:user-1" {
		t.Fatalf("event actor = %q, want the authenticated platform identity", event.Actor)
	}
	if sink.lastActor() != event.Actor {
		t.Fatalf("pipeline actor = %q, want %q", sink.lastActor(), event.Actor)
	}
	if len(event.Values) != 0 {
		t.Fatalf("event values = %v, want none from a chat button", event.Values)
	}
	if !strings.HasPrefix(event.RequestID, "req_") {
		t.Fatalf("event request id = %q", event.RequestID)
	}
	if res.Updated == nil {
		t.Fatal("an approval decision returned no updated card")
	}
	if res.Updated.Decided != protocol.ApprovalStatusApproved {
		t.Fatalf("updated card decision = %q", res.Updated.Decided)
	}
	approved := genUIActionByID(t, *res.Updated, "act_approve")
	if !approved.Disabled || approved.Label != "Approved" {
		t.Fatalf("approved button = %+v, want it disabled and labelled with the decision", approved)
	}
	if rejected := genUIActionByID(t, *res.Updated, "act_reject"); !rejected.Disabled {
		t.Fatalf("rejected button = %+v, want it disabled once the card is decided", rejected)
	}
}

func TestGenUIRouterHandlePressReplayResolvesOnce(t *testing.T) {
	now := genUITestStamp()
	sink := &fakeActionSink{}
	router, _, _ := genUITestRouter(t, sink, &now)
	card := genUIIssuedCard(t, router)
	approve := genUIActionByID(t, card, "act_approve")
	press := GenUIPress{Adapter: AdapterDiscord, ActorID: "user-1", Data: approve.CallbackData}

	first := router.HandlePress(context.Background(), press)
	second := router.HandlePress(context.Background(), press)
	if !first.Accepted || !second.Accepted {
		t.Fatalf("presses = %v / %v, want both accepted", first.Accepted, second.Accepted)
	}
	if sink.calls() != 2 {
		t.Fatalf("pipeline calls = %d, want the replay to reach the idempotent pipeline", sink.calls())
	}
	firstEvent := sink.events[0]
	secondEvent := sink.events[1]
	if firstEvent.RequestID != secondEvent.RequestID {
		t.Fatalf("replayed callback carried request ids %q and %q, want the same one",
			firstEvent.RequestID, secondEvent.RequestID)
	}
	if sink.seen[firstEvent.RequestID].Status != protocol.UIActionAckDelivered {
		t.Fatalf("first acknowledgement = %+v", sink.seen[firstEvent.RequestID])
	}
	if second.Updated == nil || second.Updated.Decided != protocol.ApprovalStatusApproved {
		t.Fatalf("replayed press returned %+v, want the decided card", second.Updated)
	}
	if approved := genUIActionByID(t, *second.Updated, "act_approve"); !approved.Disabled {
		t.Fatalf("replayed card still offers the decision: %+v", approved)
	}
}

func TestGenUIRouterHandlePressRefusesSecondDecision(t *testing.T) {
	now := genUITestStamp()
	sink := &fakeActionSink{}
	router, _, audit := genUITestRouter(t, sink, &now)
	card := genUIIssuedCard(t, router)
	approve := genUIActionByID(t, card, "act_approve")
	reject := genUIActionByID(t, card, "act_reject")

	if res := router.HandlePress(context.Background(), GenUIPress{
		Adapter: AdapterDiscord, ActorID: "user-1", Data: approve.CallbackData,
	}); !res.Accepted {
		t.Fatalf("approve refused: %q", res.Text)
	}
	res := router.HandlePress(context.Background(), GenUIPress{
		Adapter: AdapterDiscord, ActorID: "user-1", Data: reject.CallbackData,
	})
	if res.Accepted {
		t.Fatal("a second decision on a decided card was accepted")
	}
	if sink.calls() != 1 {
		t.Fatalf("pipeline calls = %d, want the second decision refused before the pipeline", sink.calls())
	}
	if res.Updated == nil || res.Updated.Decided != protocol.ApprovalStatusApproved {
		t.Fatalf("refused press returned %+v, want the decided card for the message update", res.Updated)
	}
	events := audit.Events()
	if len(events) != 2 {
		t.Fatalf("audit events = %d, want every press recorded", len(events))
	}
	last := events[1]
	if last.Authorized || last.Source != AuditSourceGenUI || last.ArtifactID != "art_1" || last.ActionID != "act_reject" {
		t.Fatalf("audit event = %+v", last)
	}
}

func TestGenUIRouterHandlePressRefusesUnauthorizedActor(t *testing.T) {
	now := genUITestStamp()
	sink := &fakeActionSink{}
	router, _, audit := genUITestRouter(t, sink, &now)
	card := genUIIssuedCard(t, router)
	approve := genUIActionByID(t, card, "act_approve")

	res := router.HandlePress(context.Background(), GenUIPress{
		Adapter: AdapterDiscord, ActorID: "stranger", Data: approve.CallbackData,
	})
	if res.Accepted {
		t.Fatal("press from an actor outside the allowlist was accepted")
	}
	if sink.calls() != 0 {
		t.Fatalf("pipeline calls = %d, want the press refused before the pipeline", sink.calls())
	}
	if res.Updated != nil {
		t.Fatalf("refused press returned an updated card: %+v", res.Updated)
	}
	events := audit.Events()
	if len(events) != 1 || events[0].Authorized || events[0].ActorID != "stranger" {
		t.Fatalf("audit events = %+v", events)
	}
	// The same button pressed by an allowlisted operator on another adapter is
	// still refused, because the allowlist is per adapter.
	if cross := router.HandlePress(context.Background(), GenUIPress{
		Adapter: AdapterTelegram, ActorID: "user-1", Data: approve.CallbackData,
	}); cross.Accepted {
		t.Fatal("a Discord actor was accepted as a Telegram actor")
	}
}

func TestGenUIRouterHandlePressRefusesTamperedAndExpiredCallbacks(t *testing.T) {
	now := genUITestStamp()
	sink := &fakeActionSink{}
	router, _, _ := genUITestRouter(t, sink, &now)
	card := genUIIssuedCard(t, router)
	approve := genUIActionByID(t, card, "act_approve")

	tampered := router.HandlePress(context.Background(), GenUIPress{
		Adapter: AdapterDiscord, ActorID: "user-1", Data: flipLastChar(approve.CallbackData),
	})
	if tampered.Accepted {
		t.Fatal("a tampered payload was accepted")
	}
	if sink.calls() != 0 {
		t.Fatalf("pipeline calls = %d, want the tampered press refused", sink.calls())
	}
	cardEnvelope := router.HandlePress(context.Background(), GenUIPress{
		Adapter: AdapterDiscord, ActorID: "user-1",
		Data: EncodeActionData(CardEscalation, ActionApprove, "card_1"),
	})
	if cardEnvelope.Accepted {
		t.Fatal("an unsigned card envelope was accepted as a GenUI press")
	}

	now = now.Add(2 * time.Hour)
	expired := router.HandlePress(context.Background(), GenUIPress{
		Adapter: AdapterDiscord, ActorID: "user-1", Data: approve.CallbackData,
	})
	if expired.Accepted {
		t.Fatal("an expired payload was accepted")
	}
	if sink.calls() != 0 {
		t.Fatalf("pipeline calls = %d, want the expired press refused", sink.calls())
	}
}

func TestGenUIRouterHandlePressRefusesWithoutSink(t *testing.T) {
	now := genUITestStamp()
	router, _, _ := genUITestRouter(t, nil, &now)
	card := genUIIssuedCard(t, router)
	approve := genUIActionByID(t, card, "act_approve")
	res := router.HandlePress(context.Background(), GenUIPress{
		Adapter: AdapterDiscord, ActorID: "user-1", Data: approve.CallbackData,
	})
	if res.Accepted {
		t.Fatal("a press without an action pipeline was accepted")
	}
	if res.Updated != nil {
		t.Fatalf("a refused press returned an updated card: %+v", res.Updated)
	}
}

func TestGenUIRouterHandlePressReportsPipelineFailure(t *testing.T) {
	now := genUITestStamp()
	sink := &fakeActionSink{err: errors.New("pipeline down")}
	router, _, audit := genUITestRouter(t, sink, &now)
	card := genUIIssuedCard(t, router)
	approve := genUIActionByID(t, card, "act_approve")
	res := router.HandlePress(context.Background(), GenUIPress{
		Adapter: AdapterDiscord, ActorID: "user-1", Data: approve.CallbackData,
	})
	if res.Accepted || res.Updated != nil {
		t.Fatalf("a failed pipeline call = %+v, want a refusal", res)
	}
	events := audit.Events()
	if len(events) != 1 || !events[0].Authorized || !strings.Contains(events[0].Reason, "failed") {
		t.Fatalf("audit events = %+v", events)
	}
}

func TestNewGenUIRouterRequiresSigner(t *testing.T) {
	if _, err := NewGenUIRouter(nil, GenUIRouterOptions{}); !errors.Is(err, ErrInvalidCallbackSignature) {
		t.Fatalf("NewGenUIRouter(nil) = %v, want ErrInvalidCallbackSignature", err)
	}
}

func TestGenUIActorNeverEmptyForAuthenticatedPresses(t *testing.T) {
	if got := GenUIActor(AdapterDiscord, "user-1"); got != "discord:user-1" {
		t.Fatalf("GenUIActor() = %q", got)
	}
	if got := GenUIActor(AdapterTelegram, "4242"); got != "telegram:4242" {
		t.Fatalf("GenUIActor() = %q", got)
	}
	if got := GenUIActor(AdapterTelegram, "  "); got != "" {
		t.Fatalf("GenUIActor() without an actor id = %q, want empty", got)
	}
}
