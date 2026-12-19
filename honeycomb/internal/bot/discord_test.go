package bot

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
)

func newTestDiscord(t *testing.T) (*DiscordAdapter, *fakeDiscord) {
	t.Helper()
	transport := &fakeDiscord{}
	adapter, err := NewDiscordAdapter(DiscordConfig{
		GuildID: "guild-1",
		Channels: map[Domain]string{
			DomainWork:  "chan-work",
			DomainLife:  "chan-life",
			DomainStudy: "chan-study",
		},
		Transport: transport,
		Now:       func() time.Time { return fixedTime },
	})
	if err != nil {
		t.Fatalf("NewDiscordAdapter() error = %v", err)
	}
	return adapter, transport
}

func TestNewDiscordAdapterValidatesConfig(t *testing.T) {
	if _, err := NewDiscordAdapter(DiscordConfig{}); !errors.Is(err, ErrDomainUnmapped) {
		t.Fatalf("NewDiscordAdapter() without channels = %v, want ErrDomainUnmapped", err)
	}
	if _, err := NewDiscordAdapter(DiscordConfig{Channels: map[Domain]string{"hobby": "x"}}); !errors.Is(err, ErrInvalidDomain) {
		t.Fatalf("NewDiscordAdapter() with a bad domain = %v, want ErrInvalidDomain", err)
	}
	adapter, err := NewDiscordAdapter(DiscordConfig{Channels: map[Domain]string{DomainWork: " chan-work "}})
	if err != nil {
		t.Fatalf("NewDiscordAdapter() error = %v", err)
	}
	if got := adapter.Domains(); len(got) != 1 || got[0] != DomainWork {
		t.Fatalf("Domains() = %v, want [work]", got)
	}
}

func TestDiscordAdapterLifecycle(t *testing.T) {
	adapter, transport := newTestDiscord(t)
	if adapter.Name() != AdapterDiscord {
		t.Fatalf("Name() = %q, want %q", adapter.Name(), AdapterDiscord)
	}
	if got := adapter.Domains(); len(got) != 3 {
		t.Fatalf("Domains() = %v, want the three domains", got)
	}
	if ref, err := adapter.DomainChannel(DomainWork); err != nil || ref.ID != "chan-work" {
		t.Fatalf("DomainChannel(work) before Start = (%+v, %v), want the configured channel", ref, err)
	}
	if _, err := adapter.SendMessage(context.Background(), ChannelRef{
		Domain: DomainWork, Kind: ChannelChannel, ID: "chan-work",
	}, Message{Text: "hello"}); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("SendMessage() before Start = %v, want ErrNotStarted", err)
	}
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if !transport.opened {
		t.Fatal("Start() did not open the session")
	}
	if err := adapter.Start(context.Background()); !errors.Is(err, ErrAlreadyStarted) {
		t.Fatalf("second Start() = %v, want ErrAlreadyStarted", err)
	}
	if err := adapter.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	if !transport.closed {
		t.Fatal("Stop() did not close the session")
	}
	if err := adapter.Stop(context.Background()); err != nil {
		t.Fatalf("second Stop() error = %v, want nil", err)
	}
}

func TestDiscordAdapterStartWithoutTransportNeedsToken(t *testing.T) {
	adapter, err := NewDiscordAdapter(DiscordConfig{Channels: map[Domain]string{DomainWork: "chan-work"}})
	if err != nil {
		t.Fatalf("NewDiscordAdapter() error = %v", err)
	}
	if err := adapter.Start(context.Background()); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("Start() without a token = %v, want ErrNotConfigured", err)
	}
}

func TestDiscordAdapterStartFailureLeavesNothingRunning(t *testing.T) {
	transport := &fakeDiscord{openErr: errors.New("discord is down")}
	adapter, err := NewDiscordAdapter(DiscordConfig{
		Channels:  map[Domain]string{DomainWork: "chan-work"},
		Transport: transport,
	})
	if err != nil {
		t.Fatalf("NewDiscordAdapter() error = %v", err)
	}
	if err := adapter.Start(context.Background()); err == nil {
		t.Fatal("Start() = nil, want the open error")
	}
	if _, err := adapter.SendMessage(context.Background(), ChannelRef{
		Domain: DomainWork, Kind: ChannelChannel, ID: "chan-work",
	}, Message{Text: "hello"}); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("SendMessage() after a failed Start = %v, want ErrNotStarted", err)
	}
}

func TestDiscordAdapterDomainChannels(t *testing.T) {
	adapter, _ := newTestDiscord(t)
	for _, domain := range Domains() {
		ref, err := adapter.DomainChannel(domain)
		if err != nil {
			t.Fatalf("DomainChannel(%q) error = %v", domain, err)
		}
		if ref.Kind != ChannelChannel {
			t.Fatalf("DomainChannel(%q).Kind = %q, want %q", domain, ref.Kind, ChannelChannel)
		}
		if want := "chan-" + string(domain); ref.ID != want {
			t.Fatalf("DomainChannel(%q).ID = %q, want %q", domain, ref.ID, want)
		}
	}
	if _, err := adapter.DomainChannel("hobby"); !errors.Is(err, ErrInvalidDomain) {
		t.Fatalf("DomainChannel(hobby) = %v, want ErrInvalidDomain", err)
	}
	narrow, err := NewDiscordAdapter(DiscordConfig{Channels: map[Domain]string{DomainWork: "chan-work"}})
	if err != nil {
		t.Fatalf("NewDiscordAdapter() error = %v", err)
	}
	if _, err := narrow.DomainChannel(DomainLife); !errors.Is(err, ErrDomainUnmapped) {
		t.Fatalf("DomainChannel(life) = %v, want ErrDomainUnmapped", err)
	}
}

func TestDiscordAdapterEnsureTopicCreatesOneThreadPerTask(t *testing.T) {
	adapter, transport := newTestDiscord(t)
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	spec := ThreadSpec{Domain: DomainWork, ProjectID: "proj-a", WorkID: "work-1", Title: "Release train"}
	first, err := adapter.EnsureTopic(context.Background(), spec)
	if err != nil {
		t.Fatalf("EnsureTopic() error = %v", err)
	}
	if first.Kind != ChannelThread {
		t.Fatalf("EnsureTopic().Kind = %q, want %q", first.Kind, ChannelThread)
	}
	if first.ParentID != "chan-work" {
		t.Fatalf("EnsureTopic().ParentID = %q, want chan-work", first.ParentID)
	}
	if len(transport.threads) != 1 || transport.threads[0] != "Release train" {
		t.Fatalf("started threads = %v, want [Release train]", transport.threads)
	}
	second, err := adapter.EnsureTopic(context.Background(), spec)
	if err != nil {
		t.Fatalf("second EnsureTopic() error = %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("second EnsureTopic().ID = %q, want the cached %q", second.ID, first.ID)
	}
	if len(transport.threads) != 1 {
		t.Fatalf("started threads = %d, want 1", len(transport.threads))
	}
	if _, err := adapter.EnsureTopic(context.Background(), ThreadSpec{}); err == nil {
		t.Fatal("EnsureTopic() without a domain = nil, want error")
	}
}

func TestDiscordAdapterSendEscalationCard(t *testing.T) {
	adapter, transport := newTestDiscord(t)
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	adapter.OnAction(func(_ context.Context, _ ActionEvent) (ActionResult, error) {
		return ActionResult{Accepted: true, Text: "approved"}, nil
	})
	ref := ChannelRef{Domain: DomainWork, Kind: ChannelChannel, ID: "chan-work"}
	card := orchestrator.EscalationCard{
		CardID:          "card-1",
		DomainID:        "work",
		TargetProjectID: "proj-a",
		PlanID:          "plan-7",
		Title:           "Escalate to project",
		Objective:       "Ship the release notes.",
		DraftAcceptance: []string{"notes published", "links checked"},
		NonGoals:        []string{"rewrite the changelog"},
	}
	receipt, err := adapter.SendEscalationCard(context.Background(), ref, card)
	if err != nil {
		t.Fatalf("SendEscalationCard() error = %v", err)
	}
	if receipt.Adapter != AdapterDiscord || receipt.CardID != "card-1" || receipt.Kind != CardEscalation {
		t.Fatalf("receipt = %+v, want the escalation card on the discord adapter", receipt)
	}
	if !receipt.SentAt.Equal(fixedTime) {
		t.Fatalf("receipt.SentAt = %v, want %v", receipt.SentAt, fixedTime)
	}
	sent := transport.lastSent()
	if sent == nil || len(sent.Embeds) != 1 {
		t.Fatalf("sent = %+v, want one embed", sent)
	}
	embed := sent.Embeds[0]
	if embed.Title != "Escalate to project" || embed.Color != discordColorEscalation {
		t.Fatalf("embed = %+v, want the escalation title and colour", embed)
	}
	if !strings.Contains(embed.Description, "Ship the release notes.") {
		t.Fatalf("embed description = %q, want the objective", embed.Description)
	}
	fields := map[string]string{}
	for _, field := range embed.Fields {
		fields[field.Name] = field.Value
	}
	if fields["Project"] != "proj-a" || fields["Plan"] != "plan-7" {
		t.Fatalf("embed fields = %v, want the project and the plan", fields)
	}
	if !strings.Contains(fields["Acceptance"], "notes published") {
		t.Fatalf("acceptance field = %q, want the draft acceptance list", fields["Acceptance"])
	}

	data := discordCallbackData(sent)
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

func TestDiscordAdapterSendPRApprovalCard(t *testing.T) {
	adapter, transport := newTestDiscord(t)
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	ref := ChannelRef{Domain: DomainLife, Kind: ChannelChannel, ID: "chan-life"}
	card := PRApprovalCard{
		CardID:       "pr-9",
		Domain:       DomainLife,
		ProjectID:    "proj-b",
		WorkID:       "work-3",
		Title:        "Merge the garden planner",
		Summary:      "Adds a watering schedule.",
		PRURL:        "https://example.test/pr/9",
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
	sent := transport.lastSent()
	if sent == nil || len(sent.Embeds) != 1 {
		t.Fatalf("sent = %+v, want one embed", sent)
	}
	embed := sent.Embeds[0]
	if embed.Color != discordColorPR || embed.URL != "https://example.test/pr/9" {
		t.Fatalf("embed = %+v, want the pull request colour and url", embed)
	}
	data := discordCallbackData(sent)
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

func TestDiscordAdapterSendAlertIsRed(t *testing.T) {
	adapter, transport := newTestDiscord(t)
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	ref := ChannelRef{Domain: DomainWork, Kind: ChannelChannel, ID: "chan-work"}
	alert := orchestrator.Alert{
		Kind:      "quota",
		Severity:  "critical",
		Message:   "Token budget exhausted.",
		ProjectID: "proj-a",
		WorkID:    "work-2",
		CardID:    "card-5",
		Actor:     "supervisor",
	}
	if _, err := adapter.SendAlert(context.Background(), ref, alert); err != nil {
		t.Fatalf("SendAlert() error = %v", err)
	}
	sent := transport.lastSent()
	if sent == nil || len(sent.Embeds) != 1 {
		t.Fatalf("sent = %+v, want one embed", sent)
	}
	embed := sent.Embeds[0]
	if embed.Color != discordColorAlert {
		t.Fatalf("alert colour = %#x, want %#x", embed.Color, discordColorAlert)
	}
	if !strings.Contains(embed.Title, "quota") || !strings.Contains(embed.Title, "critical") {
		t.Fatalf("alert title = %q, want the kind and the severity", embed.Title)
	}
	if !strings.Contains(embed.Description, "Token budget exhausted.") {
		t.Fatalf("alert description = %q, want the message", embed.Description)
	}
	if len(sent.Components) != 0 {
		t.Fatalf("alert components = %d, want none", len(sent.Components))
	}
}

func TestDiscordAdapterSendMessage(t *testing.T) {
	adapter, transport := newTestDiscord(t)
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	ref := ChannelRef{Domain: DomainStudy, Kind: ChannelChannel, ID: "chan-study"}
	if _, err := adapter.SendMessage(context.Background(), ref, Message{Text: "class moved to 9am"}); err != nil {
		t.Fatalf("SendMessage() error = %v", err)
	}
	sent := transport.lastSent()
	if sent == nil || sent.Content != "class moved to 9am" {
		t.Fatalf("sent = %+v, want the plain body", sent)
	}
	if _, err := adapter.SendMessage(context.Background(), ref, Message{Title: "Reminder", Text: "class moved"}); err != nil {
		t.Fatalf("SendMessage() with a title error = %v", err)
	}
	sent = transport.lastSent()
	if len(sent.Embeds) != 1 || sent.Embeds[0].Title != "Reminder" {
		t.Fatalf("sent = %+v, want an embed with the title", sent)
	}
	if _, err := adapter.SendMessage(context.Background(), ref, Message{Text: "  "}); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("SendMessage() with an empty body = %v, want ErrInvalidMessage", err)
	}
}

func TestDiscordAdapterButtonPressReachesHandler(t *testing.T) {
	adapter, transport := newTestDiscord(t)
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	var got ActionEvent
	adapter.OnAction(func(_ context.Context, ev ActionEvent) (ActionResult, error) {
		got = ev
		return ActionResult{Accepted: true, Text: "merge queued"}, nil
	})
	payload := EncodeActionData(CardPRApproval, ActionMerge, "pr-9")
	if err := transport.press(payload, "user-1", "alice"); err != nil {
		t.Fatalf("press() error = %v", err)
	}
	if got.Adapter != AdapterDiscord || got.ActorID != "user-1" || got.ActorName != "alice" {
		t.Fatalf("action event = %+v, want the discord actor", got)
	}
	if got.Kind != CardPRApproval || got.Action != ActionMerge || got.CardID != "pr-9" {
		t.Fatalf("action event = %+v, want the merge button of pr-9", got)
	}
	if want := "merge queued"; transport.lastResponse() != want {
		t.Fatalf("interaction response = %q, want %q", transport.lastResponse(), want)
	}
}

func TestDiscordAdapterRejectsForeignAndBadButtons(t *testing.T) {
	adapter, transport := newTestDiscord(t)
	called := false
	adapter.OnAction(func(_ context.Context, ev ActionEvent) (ActionResult, error) {
		called = true
		return ActionResult{Accepted: true, Text: "ok"}, nil
	})
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	adapter.OnAction(nil)
	if err := transport.press("hcb:escalation:approve:card-1", "user-1", "alice"); err != nil {
		t.Fatalf("press() error = %v", err)
	}
	if !strings.Contains(transport.lastResponse(), "no handler") {
		t.Fatalf("response without a handler = %q, want a refusal", transport.lastResponse())
	}
	adapter.OnAction(func(_ context.Context, _ ActionEvent) (ActionResult, error) {
		called = true
		return ActionResult{Accepted: true, Text: "ok"}, nil
	})
	if err := transport.press("promo:click:now", "user-1", "alice"); err != nil {
		t.Fatalf("press() error = %v", err)
	}
	if called {
		t.Fatal("a foreign button reached the handler")
	}
	if !strings.Contains(transport.lastResponse(), "invalid button") {
		t.Fatalf("response for a foreign button = %q, want a refusal", transport.lastResponse())
	}
}

func TestDiscordAdapterRendersButtonsOfEveryCard(t *testing.T) {
	adapter, transport := newTestDiscord(t)
	if err := adapter.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	ref := ChannelRef{Domain: DomainWork, Kind: ChannelChannel, ID: "chan-work"}
	if _, err := adapter.SendEscalationCard(context.Background(), ref, orchestrator.EscalationCard{
		CardID: "card-1", DomainID: "work", Title: "Escalate",
	}); err != nil {
		t.Fatalf("SendEscalationCard() error = %v", err)
	}
	if _, err := adapter.SendPRApprovalCard(context.Background(), ref, PRApprovalCard{
		CardID: "pr-1", Domain: DomainWork, Title: "Merge",
	}); err != nil {
		t.Fatalf("SendPRApprovalCard() error = %v", err)
	}
	if transport.sentCount() != 2 {
		t.Fatalf("sent = %d messages, want 2", transport.sentCount())
	}
	label := func(payload string) string {
		for _, send := range transport.sent {
			if send == nil {
				continue
			}
			for _, component := range send.Components {
				row, ok := component.(discordgo.ActionsRow)
				if !ok {
					continue
				}
				for _, inner := range row.Components {
					button, ok := inner.(discordgo.Button)
					if ok && button.CustomID == payload {
						return button.Label
					}
				}
			}
		}
		return ""
	}
	if got := label(EncodeActionData(CardEscalation, ActionApprove, "card-1")); got != "Approve" {
		t.Fatalf("escalation approve label = %q, want Approve", got)
	}
	if got := label(EncodeActionData(CardPRApproval, ActionOpenADE, "pr-1")); got != "Open in editor" {
		t.Fatalf("pull request open_ade label = %q, want Open in editor", got)
	}
}
