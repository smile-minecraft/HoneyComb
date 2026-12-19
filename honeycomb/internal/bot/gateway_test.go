package bot

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
)

// newTestGateway wires a Discord adapter (all domains) and a Telegram adapter
// (work and life topics) behind one gateway with a single allowlisted operator.
func newTestGateway(t *testing.T, decisions DecisionHandler) (*Gateway, *DiscordAdapter, *fakeDiscord, *TelegramAdapter, *fakeTelegram, *AuditLog, *Authorizer) {
	t.Helper()
	discord, discordTransport := newTestDiscord(t)
	telegram, telegramTransport := newTestTelegram(t, map[Domain]int{DomainWork: 11, DomainLife: 12})
	auth := NewAuthorizer()
	if err := auth.Allow(AdapterDiscord, "user-1"); err != nil {
		t.Fatalf("Allow(discord) error = %v", err)
	}
	if err := auth.Allow(AdapterTelegram, "4242"); err != nil {
		t.Fatalf("Allow(telegram) error = %v", err)
	}
	audit := NewAuditLog(16)
	gateway, err := NewGateway(GatewayConfig{
		Adapters:   []BotAdapter{discord, telegram},
		Authorizer: auth,
		Audit:      audit,
		Now:        func() time.Time { return fixedTime },
		OnDecision: decisions,
	})
	if err != nil {
		t.Fatalf("NewGateway() error = %v", err)
	}
	return gateway, discord, discordTransport, telegram, telegramTransport, audit, auth
}

func TestNewGatewayValidatesConfig(t *testing.T) {
	if _, err := NewGateway(GatewayConfig{}); !errors.Is(err, ErrNoAdapter) {
		t.Fatalf("NewGateway() without adapters = %v, want ErrNoAdapter", err)
	}
	if _, err := NewGateway(GatewayConfig{Adapters: []BotAdapter{nil}}); !errors.Is(err, ErrNoAdapter) {
		t.Fatalf("NewGateway() with a nil adapter = %v, want ErrNoAdapter", err)
	}
	discord, _ := newTestDiscord(t)
	if _, err := NewGateway(GatewayConfig{Adapters: []BotAdapter{discord, discord}}); !errors.Is(err, ErrNoAdapter) {
		t.Fatalf("NewGateway() with a duplicate adapter = %v, want ErrNoAdapter", err)
	}
}

func TestGatewayStartStopLifecycle(t *testing.T) {
	gateway, _, discordTransport, _, _, _, _ := newTestGateway(t, nil)
	if len(gateway.Adapters()) != 2 {
		t.Fatalf("Adapters() = %d, want 2", len(gateway.Adapters()))
	}
	if err := gateway.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if !discordTransport.opened {
		t.Fatal("Start() did not open the discord session")
	}
	if err := gateway.Start(context.Background()); !errors.Is(err, ErrAlreadyStarted) {
		t.Fatalf("second Start() = %v, want ErrAlreadyStarted", err)
	}
	if err := gateway.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	if !discordTransport.closed {
		t.Fatal("Stop() did not close the discord session")
	}
	if err := gateway.Stop(context.Background()); err != nil {
		t.Fatalf("second Stop() = %v, want nil", err)
	}
	if err := gateway.Start(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("Start() after Stop = %v, want ErrClosed", err)
	}
}

func TestGatewayStartStopsAdaptersOnFailure(t *testing.T) {
	discord, discordTransport := newTestDiscord(t)
	failing := &failingAdapter{name: AdapterTelegram, domains: []Domain{DomainStudy}}
	gateway, err := NewGateway(GatewayConfig{Adapters: []BotAdapter{discord, failing}, Authorizer: NewAuthorizer()})
	if err != nil {
		t.Fatalf("NewGateway() error = %v", err)
	}
	if err := gateway.Start(context.Background()); err == nil {
		t.Fatal("Start() = nil, want the failing adapter error")
	}
	if !discordTransport.closed {
		t.Fatal("a failed Start did not stop the adapter that already started")
	}
}

func TestGatewayRoutesDomainToFirstAdapter(t *testing.T) {
	gateway, _, _, _, _, _, _ := newTestGateway(t, nil)
	ref, err := gateway.DomainChannel(DomainWork)
	if err != nil {
		t.Fatalf("DomainChannel(work) error = %v", err)
	}
	if ref.ID != "chan-work" || ref.Kind != ChannelChannel {
		t.Fatalf("DomainChannel(work) = %+v, want the first registered adapter", ref)
	}

	onlyTelegram, err := NewGateway(GatewayConfig{
		Adapters:   []BotAdapter{func() BotAdapter { a, _ := newTestTelegram(t, map[Domain]int{DomainLife: 12}); return a }()},
		Authorizer: NewAuthorizer(),
	})
	if err != nil {
		t.Fatalf("NewGateway() error = %v", err)
	}
	ref, err = onlyTelegram.DomainChannel(DomainLife)
	if err != nil {
		t.Fatalf("DomainChannel(life) error = %v", err)
	}
	if ref.Kind != ChannelTopic || ref.ThreadID != 12 {
		t.Fatalf("DomainChannel(life) = %+v, want the telegram life topic", ref)
	}

	narrowDiscord, _ := newTestDiscord(t)
	if _, err := narrowDiscord.DomainChannel(DomainLife); err != nil {
		t.Fatalf("DomainChannel(life) on a discord adapter with three channels error = %v", err)
	}
	empty, err := NewGateway(GatewayConfig{
		Adapters:   []BotAdapter{&failingAdapter{name: AdapterDiscord}},
		Authorizer: NewAuthorizer(),
	})
	if err != nil {
		t.Fatalf("NewGateway() error = %v", err)
	}
	if _, err := empty.DomainChannel(DomainWork); !errors.Is(err, ErrNoAdapter) {
		t.Fatalf("DomainChannel(work) without a serving adapter = %v, want ErrNoAdapter", err)
	}
}

func TestGatewayPublishEscalationRoutesToProjectThread(t *testing.T) {
	gateway, _, discordTransport, _, _, _, _ := newTestGateway(t, nil)
	if err := gateway.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	card := orchestrator.EscalationCard{
		CardID:          "card-1",
		DomainID:        "work",
		TargetProjectID: "proj-a",
		PlanID:          "plan-7",
		Title:           "Escalate to project",
		Objective:       "Ship the release notes.",
	}
	receipt, err := gateway.PublishEscalation(context.Background(), card)
	if err != nil {
		t.Fatalf("PublishEscalation() error = %v", err)
	}
	if receipt.Adapter != AdapterDiscord || receipt.CardID != "card-1" {
		t.Fatalf("receipt = %+v, want the discord escalation card", receipt)
	}
	if len(discordTransport.threads) != 1 {
		t.Fatalf("threads = %v, want one project thread", discordTransport.threads)
	}
	if len(discordTransport.sentTo) != 1 || !strings.HasPrefix(discordTransport.sentTo[0], "thread-") {
		t.Fatalf("sent to = %v, want the project thread", discordTransport.sentTo)
	}

	if _, err := gateway.PublishEscalation(context.Background(), orchestrator.EscalationCard{
		CardID: "card-2", DomainID: "hobby", Title: "Escalate",
	}); !errors.Is(err, ErrInvalidDomain) {
		t.Fatalf("PublishEscalation() with an unknown domain = %v, want ErrInvalidDomain", err)
	}
	if _, err := gateway.PublishEscalation(context.Background(), orchestrator.EscalationCard{DomainID: "work"}); !errors.Is(err, ErrInvalidCard) {
		t.Fatalf("PublishEscalation() without a card id = %v, want ErrInvalidCard", err)
	}
}

func TestGatewayPublishPRApprovalAndAlert(t *testing.T) {
	gateway, _, discordTransport, _, _, _, _ := newTestGateway(t, nil)
	if err := gateway.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	receipt, err := gateway.PublishPRApproval(context.Background(), PRApprovalCard{
		CardID: "pr-9", Domain: DomainStudy, Title: "Merge the planner",
	})
	if err != nil {
		t.Fatalf("PublishPRApproval() error = %v", err)
	}
	if receipt.CardID != "pr-9" || receipt.ChannelID != "chan-study" {
		t.Fatalf("receipt = %+v, want the study channel", receipt)
	}

	receipt, err = gateway.PublishAlert(context.Background(), orchestrator.Alert{
		Kind: "quota", Message: "Token budget exhausted.",
	})
	if err != nil {
		t.Fatalf("PublishAlert() error = %v", err)
	}
	if receipt.ChannelID != "chan-work" {
		t.Fatalf("alert channel = %q, want the work channel for an alert without a domain", receipt.ChannelID)
	}
	if _, err := gateway.PublishAlert(context.Background(), orchestrator.Alert{}); !errors.Is(err, ErrInvalidCard) {
		t.Fatalf("PublishAlert() without a message = %v, want ErrInvalidCard", err)
	}

	if _, err := gateway.SendMessage(context.Background(), DomainLife, "proj-b", "", "", Message{Text: "plan ready"}); err != nil {
		t.Fatalf("SendMessage() error = %v", err)
	}
	if got := discordTransport.sentCount(); got != 3 {
		t.Fatalf("sent = %d messages, want 3", got)
	}
	if len(discordTransport.threads) != 1 || discordTransport.threads[0] != "proj-b" {
		t.Fatalf("threads = %v, want the proj-b tracking thread", discordTransport.threads)
	}
	if _, err := gateway.SendMessage(context.Background(), DomainWork, "", "", "", Message{Text: ""}); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("SendMessage() without a body = %v, want ErrInvalidMessage", err)
	}
}

func TestGatewayRefusesUnauthorizedButtonPress(t *testing.T) {
	decisions := &recordingDecisions{}
	gateway, _, discordTransport, _, _, audit, _ := newTestGateway(t, decisions.handler)
	if err := gateway.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	payload := EncodeActionData(CardPRApproval, ActionMerge, "pr-9")
	if err := discordTransport.press(payload, "stranger", "mallory"); err != nil {
		t.Fatalf("press() error = %v", err)
	}
	if decisions.count() != 0 {
		t.Fatalf("decisions = %d, want none for an unauthorized press", decisions.count())
	}
	if !strings.Contains(discordTransport.lastResponse(), "rejected") {
		t.Fatalf("response = %q, want a refusal", discordTransport.lastResponse())
	}
	events := audit.Events()
	if len(events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(events))
	}
	if events[0].Authorized || events[0].ActorID != "stranger" || events[0].Adapter != AdapterDiscord {
		t.Fatalf("audit event = %+v, want a recorded refusal", events[0])
	}
	if !events[0].At.Equal(fixedTime) {
		t.Fatalf("audit time = %v, want %v", events[0].At, fixedTime)
	}
}

func TestGatewayDispatchesAuthorizedButtonPress(t *testing.T) {
	decisions := &recordingDecisions{text: "merge queued"}
	gateway, _, discordTransport, _, telegramTransport, audit, _ := newTestGateway(t, decisions.handler)
	if err := gateway.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if err := discordTransport.press(EncodeActionData(CardEscalation, ActionApprove, "card-1"), "user-1", "alice"); err != nil {
		t.Fatalf("discord press() error = %v", err)
	}
	ev, ok := decisions.last()
	if !ok {
		t.Fatal("an authorized discord press did not reach the decision handler")
	}
	if ev.Adapter != AdapterDiscord || ev.ActorID != "user-1" || ev.Action != ActionApprove || ev.CardID != "card-1" {
		t.Fatalf("decision event = %+v, want the approved escalation", ev)
	}
	if got := discordTransport.lastResponse(); got != "merge queued" {
		t.Fatalf("discord response = %q, want the decision text", got)
	}

	if err := telegramTransport.press(EncodeActionData(CardPRApproval, ActionOpenADE, "pr-3"), 4242, "bob"); err != nil {
		t.Fatalf("telegram press() error = %v", err)
	}
	ev, ok = decisions.last()
	if !ok || ev.Adapter != AdapterTelegram || ev.ActorID != "4242" || ev.Action != ActionOpenADE {
		t.Fatalf("decision event = %+v, want the telegram open_ade press", ev)
	}
	if got := telegramTransport.lastAnswer(); got != "merge queued" {
		t.Fatalf("telegram answer = %q, want the decision text", got)
	}
	events := audit.Events()
	if len(events) != 2 {
		t.Fatalf("audit events = %d, want 2", len(events))
	}
	for _, event := range events {
		if !event.Authorized {
			t.Fatalf("audit event = %+v, want an authorized decision", event)
		}
	}
}

func TestGatewayReportsDecisionFailure(t *testing.T) {
	decisions := &recordingDecisions{err: errors.New("supervisor offline")}
	gateway, _, discordTransport, _, _, audit, _ := newTestGateway(t, decisions.handler)
	if err := gateway.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if err := discordTransport.press(EncodeActionData(CardEscalation, ActionCancel, "card-1"), "user-1", "alice"); err != nil {
		t.Fatalf("press() error = %v", err)
	}
	if got := discordTransport.lastResponse(); !strings.Contains(got, "failed") {
		t.Fatalf("response = %q, want a failure notice", got)
	}
	if audit.Len() != 1 {
		t.Fatalf("audit events = %d, want the authorized decision to be recorded", audit.Len())
	}
}

func TestGatewayHandleActionValidatesPayload(t *testing.T) {
	gateway, _, _, _, _, audit, _ := newTestGateway(t, nil)
	cases := []struct {
		name  string
		event ActionEvent
	}{
		{
			name:  "unknown card kind",
			event: ActionEvent{Adapter: AdapterDiscord, ActorID: "user-1", Kind: CardKind("deploy"), Action: ActionApprove, CardID: "card-1"},
		},
		{
			name:  "action of another card",
			event: ActionEvent{Adapter: AdapterDiscord, ActorID: "user-1", Kind: CardEscalation, Action: ActionMerge, CardID: "card-1"},
		},
		{
			name:  "missing card id",
			event: ActionEvent{Adapter: AdapterDiscord, ActorID: "user-1", Kind: CardEscalation, Action: ActionApprove},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := gateway.HandleAction(context.Background(), tc.event)
			if res.Accepted {
				t.Fatalf("HandleAction() = %+v, want a refusal", res)
			}
		})
	}
	if audit.Len() != len(cases) {
		t.Fatalf("audit events = %d, want %d", audit.Len(), len(cases))
	}
	for _, event := range audit.Events() {
		if event.Authorized {
			t.Fatalf("audit event = %+v, want an unauthorized record", event)
		}
	}
}

func TestGatewayHandleActionWithoutDecisionHandlerAcknowledges(t *testing.T) {
	gateway, _, _, _, _, _, _ := newTestGateway(t, nil)
	res := gateway.HandleAction(context.Background(), ActionEvent{
		Adapter: AdapterDiscord, ActorID: "user-1", Kind: CardEscalation, Action: ActionApprove, CardID: "card-1",
	})
	if !res.Accepted || res.Text != "action received" {
		t.Fatalf("HandleAction() = %+v, want a plain acknowledgement", res)
	}
}

func TestGatewayTopicCreatesOneThreadPerTask(t *testing.T) {
	gateway, _, discordTransport, _, _, _, _ := newTestGateway(t, nil)
	if err := gateway.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	spec := ThreadSpec{Domain: DomainWork, ProjectID: "proj-a", WorkID: "work-1", Title: "Release train"}
	first, err := gateway.Topic(context.Background(), spec)
	if err != nil {
		t.Fatalf("Topic() error = %v", err)
	}
	second, err := gateway.Topic(context.Background(), spec)
	if err != nil {
		t.Fatalf("second Topic() error = %v", err)
	}
	if first.ID != second.ID || len(discordTransport.threads) != 1 {
		t.Fatalf("Topic() created %d threads (%q, %q), want one shared thread", len(discordTransport.threads), first.ID, second.ID)
	}
	if _, err := gateway.Topic(context.Background(), ThreadSpec{}); err == nil {
		t.Fatal("Topic() without a domain = nil, want error")
	}
}

// failingAdapter is a BotAdapter that always fails to start.
type failingAdapter struct {
	name    string
	domains []Domain
	started bool
}

func (f *failingAdapter) Name() string      { return f.name }
func (f *failingAdapter) Domains() []Domain { return f.domains }

func (f *failingAdapter) Start(_ context.Context) error {
	return errors.New("failing adapter")
}

func (f *failingAdapter) Stop(_ context.Context) error { f.started = false; return nil }

func (f *failingAdapter) DomainChannel(_ Domain) (ChannelRef, error) {
	return ChannelRef{}, ErrNoAdapter
}

func (f *failingAdapter) EnsureTopic(_ context.Context, _ ThreadSpec) (ChannelRef, error) {
	return ChannelRef{}, ErrNoAdapter
}

func (f *failingAdapter) SendMessage(_ context.Context, _ ChannelRef, _ Message) (MessageRef, error) {
	return MessageRef{}, ErrNoAdapter
}

func (f *failingAdapter) SendEscalationCard(_ context.Context, _ ChannelRef, _ orchestrator.EscalationCard) (MessageRef, error) {
	return MessageRef{}, ErrNoAdapter
}

func (f *failingAdapter) SendPRApprovalCard(_ context.Context, _ ChannelRef, _ PRApprovalCard) (MessageRef, error) {
	return MessageRef{}, ErrNoAdapter
}

func (f *failingAdapter) SendAlert(_ context.Context, _ ChannelRef, _ orchestrator.Alert) (MessageRef, error) {
	return MessageRef{}, ErrNoAdapter
}

func (f *failingAdapter) OnAction(_ ActionHandler) {}
