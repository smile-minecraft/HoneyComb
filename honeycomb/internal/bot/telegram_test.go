package bot

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
)

const testTelegramChat = int64(-1001234)

func newTestTelegram(t *testing.T, topics map[Domain]int) (*TelegramAdapter, *fakeTelegram) {
	t.Helper()
	transport := newFakeTelegram()
	adapter, err := NewTelegramAdapter(TelegramConfig{
		ChatID:    testTelegramChat,
		Topics:    topics,
		Transport: transport,
		Now:       func() time.Time { return fixedTime },
	})
	if err != nil {
		t.Fatalf("NewTelegramAdapter() error = %v", err)
	}
	return adapter, transport
}

func TestNewTelegramAdapterValidatesConfig(t *testing.T) {
	if _, err := NewTelegramAdapter(TelegramConfig{}); !errors.Is(err, ErrDomainUnmapped) {
		t.Fatalf("NewTelegramAdapter() without a chat = %v, want ErrDomainUnmapped", err)
	}
	if _, err := NewTelegramAdapter(TelegramConfig{ChatID: testTelegramChat, Topics: map[Domain]int{"hobby": 4}}); !errors.Is(err, ErrInvalidDomain) {
		t.Fatalf("NewTelegramAdapter() with a bad domain = %v, want ErrInvalidDomain", err)
	}
	if _, err := NewTelegramAdapter(TelegramConfig{ChatID: testTelegramChat, Topics: map[Domain]int{DomainWork: -1}}); !errors.Is(err, ErrInvalidChannel) {
		t.Fatalf("NewTelegramAdapter() with a negative topic = %v, want ErrInvalidChannel", err)
	}
	adapter, err := NewTelegramAdapter(TelegramConfig{ChatID: testTelegramChat, Topics: map[Domain]int{DomainWork: 12}})
	if err != nil {
		t.Fatalf("NewTelegramAdapter() error = %v", err)
	}
	if got := adapter.Domains(); len(got) != 3 {
		t.Fatalf("Domains() = %v, want the three domains", got)
	}
}

func TestTelegramAdapterLifecycle(t *testing.T) {
	adapter, _ := newTestTelegram(t, map[Domain]int{DomainWork: 11, DomainLife: 12, DomainStudy: 13})
	if adapter.Name() != AdapterTelegram {
		t.Fatalf("Name() = %q, want %q", adapter.Name(), AdapterTelegram)
	}
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if err := adapter.Start(context.Background()); !errors.Is(err, ErrAlreadyStarted) {
		t.Fatalf("second Start() = %v, want ErrAlreadyStarted", err)
	}
	if err := adapter.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	if err := adapter.Stop(context.Background()); err != nil {
		t.Fatalf("second Stop() = %v, want nil", err)
	}
	if _, err := adapter.SendMessage(context.Background(), ChannelRef{
		Domain: DomainWork, Kind: ChannelTopic, ID: "-1001234", ThreadID: 11,
	}, Message{Text: "hello"}); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("SendMessage() after Stop = %v, want ErrNotStarted", err)
	}
}

func TestTelegramAdapterStartWithoutTransportNeedsToken(t *testing.T) {
	adapter, err := NewTelegramAdapter(TelegramConfig{ChatID: testTelegramChat})
	if err != nil {
		t.Fatalf("NewTelegramAdapter() error = %v", err)
	}
	if err := adapter.Start(context.Background()); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("Start() without a token = %v, want ErrNotConfigured", err)
	}
}

func TestTelegramAdapterDomainChannels(t *testing.T) {
	adapter, _ := newTestTelegram(t, map[Domain]int{DomainWork: 11, DomainLife: 12})
	work, err := adapter.DomainChannel(DomainWork)
	if err != nil {
		t.Fatalf("DomainChannel(work) error = %v", err)
	}
	if work.Kind != ChannelTopic || work.ThreadID != 11 || work.ID != "-1001234" {
		t.Fatalf("DomainChannel(work) = %+v, want the work topic", work)
	}
	study, err := adapter.DomainChannel(DomainStudy)
	if err != nil {
		t.Fatalf("DomainChannel(study) error = %v", err)
	}
	if study.Kind != ChannelDirect || study.ThreadID != 0 {
		t.Fatalf("DomainChannel(study) = %+v, want the chat itself", study)
	}
	if _, err := adapter.DomainChannel("hobby"); !errors.Is(err, ErrInvalidDomain) {
		t.Fatalf("DomainChannel(hobby) = %v, want ErrInvalidDomain", err)
	}
}

func TestTelegramAdapterEnsureTopicCreatesOneForumTopicPerTask(t *testing.T) {
	adapter, transport := newTestTelegram(t, map[Domain]int{DomainWork: 11})
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	spec := ThreadSpec{Domain: DomainWork, ProjectID: "proj-a", WorkID: "work-1", Title: "Release train"}
	first, err := adapter.EnsureTopic(context.Background(), spec)
	if err != nil {
		t.Fatalf("EnsureTopic() error = %v", err)
	}
	if first.Kind != ChannelTopic || first.ThreadID != 901 {
		t.Fatalf("EnsureTopic() = %+v, want the created topic", first)
	}
	if len(transport.topics) != 1 || transport.topics[0] != "Release train" {
		t.Fatalf("created topics = %v, want [Release train]", transport.topics)
	}
	second, err := adapter.EnsureTopic(context.Background(), spec)
	if err != nil {
		t.Fatalf("second EnsureTopic() error = %v", err)
	}
	if second.ID != first.ID || second.ThreadID != first.ThreadID {
		t.Fatalf("second EnsureTopic() = %+v, want the cached %+v", second, first)
	}
	if len(transport.topics) != 1 {
		t.Fatalf("created topics = %d, want 1", len(transport.topics))
	}
}

func TestTelegramAdapterEnsureTopicFallsBackWithoutTopics(t *testing.T) {
	adapter, transport := newTestTelegram(t, nil)
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	ref, err := adapter.EnsureTopic(context.Background(), ThreadSpec{Domain: DomainWork, ProjectID: "proj-a"})
	if err != nil {
		t.Fatalf("EnsureTopic() error = %v", err)
	}
	if ref.Kind != ChannelDirect {
		t.Fatalf("EnsureTopic() = %+v, want the chat fallback", ref)
	}
	if len(transport.topics) != 0 {
		t.Fatalf("created topics = %d, want none", len(transport.topics))
	}
}

func TestTelegramAdapterSendEscalationCard(t *testing.T) {
	adapter, transport := newTestTelegram(t, map[Domain]int{DomainWork: 11})
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	ref, err := adapter.DomainChannel(DomainWork)
	if err != nil {
		t.Fatalf("DomainChannel(work) error = %v", err)
	}
	card := orchestrator.EscalationCard{
		CardID:          "card-1",
		DomainID:        "work",
		TargetProjectID: "proj-a",
		PlanID:          "plan-7",
		Title:           "Escalate to project",
		Objective:       "Ship the release notes.",
		DraftAcceptance: []string{"notes published"},
		NonGoals:        []string{"rewrite the changelog"},
	}
	receipt, err := adapter.SendEscalationCard(context.Background(), ref, card)
	if err != nil {
		t.Fatalf("SendEscalationCard() error = %v", err)
	}
	if receipt.Adapter != AdapterTelegram || receipt.CardID != "card-1" || receipt.ThreadID != 11 {
		t.Fatalf("receipt = %+v, want the escalation card in the work topic", receipt)
	}
	if !receipt.SentAt.Equal(fixedTime) {
		t.Fatalf("receipt.SentAt = %v, want %v", receipt.SentAt, fixedTime)
	}
	params := transport.lastParams()
	if params == nil {
		t.Fatalf("sent = nil, want one message")
	}
	if params.MessageThreadID != 11 {
		t.Fatalf("MessageThreadID = %d, want 11", params.MessageThreadID)
	}
	if params.ChatID != testTelegramChat {
		t.Fatalf("ChatID = %v, want %d", params.ChatID, testTelegramChat)
	}
	for _, want := range []string{"ESCALATION: Escalate to project", "Ship the release notes.", "Project: proj-a", "- notes published", "- rewrite the changelog"} {
		if !strings.Contains(params.Text, want) {
			t.Fatalf("card text = %q, want it to contain %q", params.Text, want)
		}
	}
	data := telegramCallbackData(params)
	wantActions := ActionsOf(CardEscalation)
	if len(data) != len(wantActions) {
		t.Fatalf("buttons = %d, want %d", len(data), len(wantActions))
	}
	for i, payload := range data {
		kind, action, cardID, derr := DecodeActionData(payload)
		if derr != nil {
			t.Fatalf("button %q is not decodable: %v", payload, derr)
		}
		if kind != CardEscalation || cardID != "card-1" || action != wantActions[i] {
			t.Fatalf("button %d = (%q, %q, %q), want (escalation, %q, card-1)", i, kind, action, cardID, wantActions[i])
		}
	}
}

func TestTelegramAdapterSendPRApprovalCard(t *testing.T) {
	adapter, transport := newTestTelegram(t, map[Domain]int{DomainLife: 12})
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	ref, err := adapter.DomainChannel(DomainLife)
	if err != nil {
		t.Fatalf("DomainChannel(life) error = %v", err)
	}
	card := PRApprovalCard{
		CardID:       "pr-9",
		Domain:       DomainLife,
		WorkID:       "work-3",
		Title:        "Merge the garden planner",
		Summary:      "Adds a watering schedule.",
		BranchName:   "feat/garden",
		HeadSHA:      "abc123",
		FilesChanged: 4,
		Additions:    120,
		Deletions:    18,
		Verification: "verify passed",
	}
	receipt, err := adapter.SendPRApprovalCard(context.Background(), ref, card)
	if err != nil {
		t.Fatalf("SendPRApprovalCard() error = %v", err)
	}
	if receipt.CardID != "pr-9" || receipt.Kind != CardPRApproval {
		t.Fatalf("receipt = %+v, want the pull request card", receipt)
	}
	params := transport.lastParams()
	for _, want := range []string{"PULL REQUEST: Merge the garden planner", "Adds a watering schedule.", "Work: work-3", "Diff: 4 files, +120 -18", "Verification: verify passed"} {
		if !strings.Contains(params.Text, want) {
			t.Fatalf("card text = %q, want it to contain %q", params.Text, want)
		}
	}
	data := telegramCallbackData(params)
	wantActions := ActionsOf(CardPRApproval)
	if len(data) != len(wantActions) {
		t.Fatalf("buttons = %d, want %d", len(data), len(wantActions))
	}
	for i, payload := range data {
		kind, action, cardID, derr := DecodeActionData(payload)
		if derr != nil {
			t.Fatalf("button %q is not decodable: %v", payload, derr)
		}
		if kind != CardPRApproval || cardID != "pr-9" || action != wantActions[i] {
			t.Fatalf("button %d = (%q, %q, %q), want (pr_approval, %q, pr-9)", i, kind, action, cardID, wantActions[i])
		}
	}
	if _, err := adapter.SendPRApprovalCard(context.Background(), ref, PRApprovalCard{}); !errors.Is(err, ErrInvalidCard) {
		t.Fatalf("SendPRApprovalCard() without a card id = %v, want ErrInvalidCard", err)
	}
}

func TestTelegramAdapterSendAlertCard(t *testing.T) {
	adapter, transport := newTestTelegram(t, map[Domain]int{DomainWork: 11})
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	ref, err := adapter.DomainChannel(DomainWork)
	if err != nil {
		t.Fatalf("DomainChannel(work) error = %v", err)
	}
	if _, err := adapter.SendAlert(context.Background(), ref, orchestrator.Alert{
		Kind: "quota", Severity: "critical", Message: "Token budget exhausted.", ProjectID: "proj-a",
	}); err != nil {
		t.Fatalf("SendAlert() error = %v", err)
	}
	params := transport.lastParams()
	if !strings.HasPrefix(params.Text, "ALERT: quota (critical)") {
		t.Fatalf("alert text = %q, want the alert header", params.Text)
	}
	if !strings.Contains(params.Text, "Token budget exhausted.") {
		t.Fatalf("alert text = %q, want the message", params.Text)
	}
	if params.ReplyMarkup != nil {
		t.Fatalf("alert markup = %v, want none", params.ReplyMarkup)
	}
	if _, err := adapter.SendAlert(context.Background(), ref, orchestrator.Alert{}); !errors.Is(err, ErrInvalidCard) {
		t.Fatalf("SendAlert() without a message = %v, want ErrInvalidCard", err)
	}
}

func TestTelegramAdapterSendMessage(t *testing.T) {
	adapter, transport := newTestTelegram(t, map[Domain]int{DomainStudy: 13})
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	ref, err := adapter.DomainChannel(DomainStudy)
	if err != nil {
		t.Fatalf("DomainChannel(study) error = %v", err)
	}
	if _, err := adapter.SendMessage(context.Background(), ref, Message{Text: "class moved to 9am"}); err != nil {
		t.Fatalf("SendMessage() error = %v", err)
	}
	if got := transport.lastParams().Text; got != "class moved to 9am" {
		t.Fatalf("message text = %q, want the plain body", got)
	}
	if _, err := adapter.SendMessage(context.Background(), ref, Message{Title: "Reminder", Text: "class moved"}); err != nil {
		t.Fatalf("SendMessage() with a title error = %v", err)
	}
	if got := transport.lastParams().Text; got != "Reminder\n\nclass moved" {
		t.Fatalf("message text = %q, want the title above the body", got)
	}
	if _, err := adapter.SendMessage(context.Background(), ref, Message{Text: " "}); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("SendMessage() with an empty body = %v, want ErrInvalidMessage", err)
	}
	if transport.sentCount() != 2 {
		t.Fatalf("sent = %d messages, want 2", transport.sentCount())
	}
}

func TestTelegramAdapterCallbackPressReachesHandler(t *testing.T) {
	adapter, transport := newTestTelegram(t, map[Domain]int{DomainWork: 11})
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	var got ActionEvent
	adapter.OnAction(func(_ context.Context, ev ActionEvent) (ActionResult, error) {
		got = ev
		return ActionResult{Accepted: true, Text: "merge queued"}, nil
	})
	payload := EncodeActionData(CardPRApproval, ActionMerge, "pr-9")
	if err := transport.press(payload, 4242, "alice"); err != nil {
		t.Fatalf("press() error = %v", err)
	}
	if got.Adapter != AdapterTelegram || got.ActorID != "4242" || got.ActorName != "alice" {
		t.Fatalf("action event = %+v, want the telegram actor", got)
	}
	if got.Kind != CardPRApproval || got.Action != ActionMerge || got.CardID != "pr-9" {
		t.Fatalf("action event = %+v, want the merge button of pr-9", got)
	}
	if got.ChannelID != "-1001234" || got.MessageID != "77" {
		t.Fatalf("action event = %+v, want the originating chat and message", got)
	}
	if want := "merge queued"; transport.lastAnswer() != want {
		t.Fatalf("callback answer = %q, want %q", transport.lastAnswer(), want)
	}
}

func TestTelegramAdapterCallbackRejectsBadPayloadAndMissingHandler(t *testing.T) {
	adapter, transport := newTestTelegram(t, map[Domain]int{DomainWork: 11})
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if err := transport.press("promo:click:now", 4242, "alice"); err != nil {
		t.Fatalf("press() error = %v", err)
	}
	if !strings.Contains(transport.lastAnswer(), "invalid button") {
		t.Fatalf("answer for a foreign button = %q, want a refusal", transport.lastAnswer())
	}
	called := false
	adapter.OnAction(func(_ context.Context, _ ActionEvent) (ActionResult, error) {
		called = true
		return ActionResult{}, errors.New("decision backend down")
	})
	if err := transport.press(EncodeActionData(CardEscalation, ActionApprove, "card-1"), 4242, "alice"); err != nil {
		t.Fatalf("press() error = %v", err)
	}
	if !called {
		t.Fatal("an authorized press did not reach the handler")
	}
	if !strings.Contains(transport.lastAnswer(), "failed") {
		t.Fatalf("answer after a handler error = %q, want a failure notice", transport.lastAnswer())
	}
}

func TestTelegramAdapterDomainCommandSwitchesPrivateChat(t *testing.T) {
	adapter, transport := newTestTelegram(t, map[Domain]int{DomainWork: 11})
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	const chat = int64(555)
	if got := adapter.DMDomain(chat); got != DomainWork {
		t.Fatalf("DMDomain() = %q, want the default work", got)
	}
	if err := transport.command("/domain life", chat); err != nil {
		t.Fatalf("command() error = %v", err)
	}
	if got := adapter.DMDomain(chat); got != DomainLife {
		t.Fatalf("DMDomain() = %q, want life after the switch", got)
	}
	if !strings.Contains(transport.lastParams().Text, "life") {
		t.Fatalf("reply = %q, want the new domain", transport.lastParams().Text)
	}
	if err := transport.command("/domain hobby", chat); err != nil {
		t.Fatalf("command() error = %v", err)
	}
	if got := adapter.DMDomain(chat); got != DomainLife {
		t.Fatalf("DMDomain() = %q after an unknown domain, want life", got)
	}
	if !strings.Contains(transport.lastParams().Text, "unknown domain") {
		t.Fatalf("reply = %q, want a refusal", transport.lastParams().Text)
	}
	if err := transport.command("/domain", chat); err != nil {
		t.Fatalf("command() error = %v", err)
	}
	if !strings.Contains(transport.lastParams().Text, "life") {
		t.Fatalf("reply = %q, want the current domain", transport.lastParams().Text)
	}
	if err := adapter.SetDMDomain(chat, "hobby"); !errors.Is(err, ErrInvalidDomain) {
		t.Fatalf("SetDMDomain(hobby) = %v, want ErrInvalidDomain", err)
	}
}
