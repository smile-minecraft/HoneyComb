package bot

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/go-telegram/bot/models"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// newGenUITestGateway wires the two fake adapters behind a gateway that can
// publish GenUI cards and route their presses into a fake action pipeline.
func newGenUITestGateway(t *testing.T, sink ActionSink, now *time.Time, companionBase string) (*Gateway, *DiscordAdapter, *fakeDiscord, *TelegramAdapter, *fakeTelegram, *AuditLog) {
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
		Adapters:            []BotAdapter{discord, telegram},
		Authorizer:          auth,
		Audit:               audit,
		Now:                 func() time.Time { return *now },
		ActionSink:          sink,
		GenUICallbackSecret: []byte(testCallbackSecret),
		GenUICallbackTTL:    time.Hour,
		CompanionBaseURL:    companionBase,
	})
	if err != nil {
		t.Fatalf("NewGateway() error = %v", err)
	}
	return gateway, discord, discordTransport, telegram, telegramTransport, audit
}

// startGenUITestGateway starts one gateway and fails the test when it cannot.
func startGenUITestGateway(t *testing.T, gateway *Gateway) {
	t.Helper()
	if err := gateway.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() {
		_ = gateway.Stop(context.Background())
	})
}

func TestGatewayPublishGenUIPublishesSignedCard(t *testing.T) {
	now := genUITestStamp()
	gateway, _, discordTransport, _, _, _ := newGenUITestGateway(t, &fakeActionSink{}, &now, "")
	startGenUITestGateway(t, gateway)

	ref, err := gateway.PublishGenUI(context.Background(), DomainWork, genUITestArtifact(t))
	if err != nil {
		t.Fatalf("PublishGenUI() error = %v", err)
	}
	if ref.MessageID == "" || ref.ChannelID == "" {
		t.Fatalf("ref = %+v, want the published message", ref)
	}
	if discordTransport.sentCount() != 1 {
		t.Fatalf("sent messages = %d, want one", discordTransport.sentCount())
	}
	send := discordTransport.lastSent()
	buttons := discordButtonsOf(send)
	if len(buttons) != 3 {
		t.Fatalf("buttons = %v, want the three card buttons", buttons)
	}
	for label, button := range buttons {
		if !IsGenUICallbackData(button.CustomID) {
			t.Fatalf("button %q carries %q, want a signed payload", label, button.CustomID)
		}
		if len(button.CustomID) > telegramMaxGenUICallbackBytes {
			t.Fatalf("button %q payload is %d bytes, want at most %d",
				label, len(button.CustomID), telegramMaxGenUICallbackBytes)
		}
	}
	if embed := send.Embeds[0]; !strings.Contains(embed.Description, "Swarm summary") {
		t.Fatalf("embed description = %q", embed.Description)
	}
}

func TestGatewayPublishGenUIUsesCompanionBaseURL(t *testing.T) {
	now := genUITestStamp()
	base := "https://honeycomb.example.test/companion"
	gateway, _, discordTransport, _, _, _ := newGenUITestGateway(t, &fakeActionSink{}, &now, base)
	startGenUITestGateway(t, gateway)

	if _, err := gateway.PublishGenUI(context.Background(), DomainWork, genUIComplexArtifact(t)); err != nil {
		t.Fatalf("PublishGenUI() error = %v", err)
	}
	buttons := discordButtonsOf(discordTransport.lastSent())
	link, ok := buttons["Open in HoneyComb Companion"]
	if !ok {
		t.Fatalf("buttons = %v, want the Companion link button", buttons)
	}
	if !strings.HasPrefix(link.URL, base+"?") || link.Style != discordgo.LinkButton {
		t.Fatalf("companion button = %+v", link)
	}
	embed := discordTransport.lastSent().Embeds[0]
	found := false
	for _, field := range embed.Fields {
		if strings.Contains(field.Value, base+"?") {
			found = true
		}
	}
	if !found {
		t.Fatalf("embed fields = %v, want the degraded summaries with the Companion link", embed.Fields)
	}
}

func TestGatewayPublishGenUIRejectsInvalidArtifact(t *testing.T) {
	now := genUITestStamp()
	gateway, _, discordTransport, _, _, _ := newGenUITestGateway(t, &fakeActionSink{}, &now, "")
	startGenUITestGateway(t, gateway)

	artifact := genUITestArtifact(t)
	artifact.Tree.Children[0].Props = genUIProps(t, map[string]any{"content": "shipped " + string(rune(0x1F600))})
	if _, err := gateway.PublishGenUI(context.Background(), DomainWork, artifact); !errors.Is(err, ErrInvalidGenUIArtifact) {
		t.Fatalf("PublishGenUI() with an invalid tree = %v, want ErrInvalidGenUIArtifact", err)
	}
	if discordTransport.sentCount() != 0 {
		t.Fatalf("sent messages = %d, want nothing published", discordTransport.sentCount())
	}
}

func TestGatewayPublishGenUIRequiresCallbackSecret(t *testing.T) {
	discord, _ := newTestDiscord(t)
	auth := NewAuthorizer()
	if err := auth.Allow(AdapterDiscord, "user-1"); err != nil {
		t.Fatalf("Allow() error = %v", err)
	}
	if _, err := NewGateway(GatewayConfig{
		Adapters:   []BotAdapter{discord},
		Authorizer: auth,
		ActionSink: &fakeActionSink{},
	}); !errors.Is(err, ErrInvalidCallbackSignature) {
		t.Fatalf("NewGateway() with a sink and no secret = %v, want ErrInvalidCallbackSignature", err)
	}
	if _, err := NewGateway(GatewayConfig{
		Adapters:            []BotAdapter{discord},
		Authorizer:          auth,
		GenUICallbackSecret: []byte("too-short"),
	}); !errors.Is(err, ErrInvalidCallbackSignature) {
		t.Fatalf("NewGateway() with a short secret = %v, want ErrInvalidCallbackSignature", err)
	}
	gateway, err := NewGateway(GatewayConfig{Adapters: []BotAdapter{discord}, Authorizer: auth})
	if err != nil {
		t.Fatalf("NewGateway() without a secret error = %v", err)
	}
	if _, err := gateway.PublishGenUI(context.Background(), DomainWork, genUITestArtifact(t)); !errors.Is(err, ErrInvalidCallbackSignature) {
		t.Fatalf("PublishGenUI() without a secret = %v, want ErrInvalidCallbackSignature", err)
	}
}

func TestGatewayGenUIPressUpdatesDiscordMessage(t *testing.T) {
	now := genUITestStamp()
	sink := &fakeActionSink{}
	gateway, _, discordTransport, _, _, audit := newGenUITestGateway(t, sink, &now, "")
	startGenUITestGateway(t, gateway)

	if _, err := gateway.PublishGenUI(context.Background(), DomainWork, genUITestArtifact(t)); err != nil {
		t.Fatalf("PublishGenUI() error = %v", err)
	}
	approve := discordButtonsOf(discordTransport.lastSent())["Approve deploy"]
	if err := discordTransport.press(approve.CustomID, "user-1", "operator"); err != nil {
		t.Fatalf("press() error = %v", err)
	}
	if sink.calls() != 1 {
		t.Fatalf("pipeline calls = %d, want 1", sink.calls())
	}
	event := sink.lastEvent()
	if event.Actor != "discord:user-1" || event.ActionID != "act_approve" ||
		event.Target != protocol.UIActionTargetApprovalDecision || event.ArtifactID != "art_1" {
		t.Fatalf("event = %+v", event)
	}
	resp := discordTransport.lastFullResponse()
	if resp == nil || resp.Type != discordgo.InteractionResponseUpdateMessage {
		t.Fatalf("interaction response = %+v, want the message update", resp)
	}
	updated := discordButtonsOf(&discordgo.MessageSend{Components: resp.Data.Components})
	if len(updated) != 3 {
		t.Fatalf("updated buttons = %v, want the resolved card", updated)
	}
	for label, button := range updated {
		if !button.Disabled {
			t.Fatalf("button %q is still pressable on the updated message", label)
		}
	}
	approved, ok := updated["Approved"]
	if !ok {
		t.Fatalf("updated buttons = %v, want the decided label", updated)
	}
	if approved.CustomID != approve.CustomID {
		t.Fatalf("updated approve button payload = %q, want the published one", approved.CustomID)
	}
	if footer := resp.Data.Embeds[0].Footer.Text; !strings.Contains(footer, "Decision: approved") {
		t.Fatalf("updated footer = %q, want the decision", footer)
	}
	events := audit.Events()
	if len(events) != 1 || !events[0].Authorized || events[0].Source != AuditSourceGenUI ||
		events[0].ActorID != "user-1" || events[0].ArtifactID != "art_1" {
		t.Fatalf("audit events = %+v", events)
	}
}

func TestGatewayGenUIPressReplayResolvesOnce(t *testing.T) {
	now := genUITestStamp()
	sink := &fakeActionSink{}
	gateway, _, discordTransport, _, _, _ := newGenUITestGateway(t, sink, &now, "")
	startGenUITestGateway(t, gateway)

	if _, err := gateway.PublishGenUI(context.Background(), DomainWork, genUITestArtifact(t)); err != nil {
		t.Fatalf("PublishGenUI() error = %v", err)
	}
	approve := discordButtonsOf(discordTransport.lastSent())["Approve deploy"]
	for i := 0; i < 2; i++ {
		if err := discordTransport.press(approve.CustomID, "user-1", "operator"); err != nil {
			t.Fatalf("press() error = %v", err)
		}
	}
	if sink.calls() != 2 {
		t.Fatalf("pipeline calls = %d, want the replay to reach the idempotent pipeline", sink.calls())
	}
	if sink.events[0].RequestID != sink.events[1].RequestID {
		t.Fatalf("replayed callback carried request ids %q and %q", sink.events[0].RequestID, sink.events[1].RequestID)
	}
	resp := discordTransport.lastFullResponse()
	if resp == nil || resp.Type != discordgo.InteractionResponseUpdateMessage {
		t.Fatalf("replayed press response = %+v, want the message update", resp)
	}
	if footer := resp.Data.Embeds[0].Footer.Text; !strings.Contains(footer, "Decision: approved") {
		t.Fatalf("replayed press footer = %q", footer)
	}
}

func TestGatewayGenUIPressRefusesUnauthorizedActor(t *testing.T) {
	now := genUITestStamp()
	sink := &fakeActionSink{}
	gateway, _, discordTransport, _, _, audit := newGenUITestGateway(t, sink, &now, "")
	startGenUITestGateway(t, gateway)

	if _, err := gateway.PublishGenUI(context.Background(), DomainWork, genUITestArtifact(t)); err != nil {
		t.Fatalf("PublishGenUI() error = %v", err)
	}
	approve := discordButtonsOf(discordTransport.lastSent())["Approve deploy"]
	if err := discordTransport.press(approve.CustomID, "stranger", "stranger"); err != nil {
		t.Fatalf("press() error = %v", err)
	}
	if sink.calls() != 0 {
		t.Fatalf("pipeline calls = %d, want the press refused before the pipeline", sink.calls())
	}
	resp := discordTransport.lastFullResponse()
	if resp == nil || resp.Type == discordgo.InteractionResponseUpdateMessage {
		t.Fatalf("interaction response = %+v, want a refusal that leaves the message alone", resp)
	}
	if !strings.Contains(resp.Data.Content, "rejected") {
		t.Fatalf("refusal text = %q", resp.Data.Content)
	}
	events := audit.Events()
	if len(events) != 1 || events[0].Authorized || events[0].ActorID != "stranger" ||
		events[0].Source != AuditSourceGenUI {
		t.Fatalf("audit events = %+v", events)
	}
}

func TestGatewayGenUIPressRefusesTamperedCallback(t *testing.T) {
	now := genUITestStamp()
	sink := &fakeActionSink{}
	gateway, _, discordTransport, _, _, _ := newGenUITestGateway(t, sink, &now, "")
	startGenUITestGateway(t, gateway)

	if _, err := gateway.PublishGenUI(context.Background(), DomainWork, genUITestArtifact(t)); err != nil {
		t.Fatalf("PublishGenUI() error = %v", err)
	}
	approve := discordButtonsOf(discordTransport.lastSent())["Approve deploy"]
	if err := discordTransport.press(flipLastChar(approve.CustomID), "user-1", "operator"); err != nil {
		t.Fatalf("press() error = %v", err)
	}
	if sink.calls() != 0 {
		t.Fatalf("pipeline calls = %d, want the forged press refused", sink.calls())
	}
	resp := discordTransport.lastFullResponse()
	if resp == nil || resp.Type == discordgo.InteractionResponseUpdateMessage {
		t.Fatalf("interaction response = %+v, want a refusal", resp)
	}
}

func TestGatewayGenUIPressRefusesExpiredCallback(t *testing.T) {
	now := genUITestStamp()
	sink := &fakeActionSink{}
	gateway, _, discordTransport, _, _, _ := newGenUITestGateway(t, sink, &now, "")
	startGenUITestGateway(t, gateway)

	if _, err := gateway.PublishGenUI(context.Background(), DomainWork, genUITestArtifact(t)); err != nil {
		t.Fatalf("PublishGenUI() error = %v", err)
	}
	approve := discordButtonsOf(discordTransport.lastSent())["Approve deploy"]
	now = now.Add(2 * time.Hour)
	if err := discordTransport.press(approve.CustomID, "user-1", "operator"); err != nil {
		t.Fatalf("press() error = %v", err)
	}
	if sink.calls() != 0 {
		t.Fatalf("pipeline calls = %d, want the expired press refused", sink.calls())
	}
}

func TestGatewayGenUIPressEditsTelegramMessage(t *testing.T) {
	now := genUITestStamp()
	sink := &fakeActionSink{}
	telegram, transport := newTestTelegram(t, map[Domain]int{DomainWork: 11})
	auth := NewAuthorizer()
	if err := auth.Allow(AdapterTelegram, "4242"); err != nil {
		t.Fatalf("Allow(telegram) error = %v", err)
	}
	gateway, err := NewGateway(GatewayConfig{
		Adapters:            []BotAdapter{telegram},
		Authorizer:          auth,
		Now:                 func() time.Time { return now },
		ActionSink:          sink,
		GenUICallbackSecret: []byte(testCallbackSecret),
		GenUICallbackTTL:    time.Hour,
	})
	if err != nil {
		t.Fatalf("NewGateway() error = %v", err)
	}
	startGenUITestGateway(t, gateway)

	if _, err := gateway.PublishGenUI(context.Background(), DomainWork, genUITestArtifact(t)); err != nil {
		t.Fatalf("PublishGenUI() error = %v", err)
	}
	markup, ok := transport.lastParams().ReplyMarkup.(*models.InlineKeyboardMarkup)
	if !ok {
		t.Fatalf("published card carries no inline keyboard")
	}
	approve := telegramButtonsOf(markup)["Approve deploy"]
	if !IsGenUICallbackData(approve.CallbackData) {
		t.Fatalf("approve button = %+v, want the signed payload", approve)
	}
	if err := transport.pressGenUI(approve.CallbackData, 4242, "operator"); err != nil {
		t.Fatalf("pressGenUI() error = %v", err)
	}
	if sink.calls() != 1 {
		t.Fatalf("pipeline calls = %d, want 1", sink.calls())
	}
	if event := sink.lastEvent(); event.Actor != "telegram:4242" {
		t.Fatalf("event actor = %q, want the authenticated Telegram actor", event.Actor)
	}
	edit := transport.lastEdit()
	if edit == nil {
		t.Fatal("the decided message was not edited")
	}
	if edit.MessageID != 77 || edit.ChatID != int64(-1001234) {
		t.Fatalf("edit target = chat %v message %d", edit.ChatID, edit.MessageID)
	}
	if !strings.Contains(edit.Text, "Decision: approved") {
		t.Fatalf("edited text = %q, want the decision", edit.Text)
	}
	edited, ok := edit.ReplyMarkup.(*models.InlineKeyboardMarkup)
	if !ok {
		t.Fatalf("edited message carries no inline keyboard")
	}
	buttons := telegramButtonsOf(edited)
	for label, button := range buttons {
		if button.Disabled == nil {
			t.Fatalf("edited button %q is still pressable", label)
		}
	}
	if _, ok := buttons["Approved"]; !ok {
		t.Fatalf("edited keyboard = %v, want the decided label", buttons)
	}
	if answer := transport.lastAnswer(); answer == "" {
		t.Fatal("the callback query was answered without text")
	}
}

func TestGatewayGenUIPressWithoutSecretIsRefused(t *testing.T) {
	discord, discordTransport := newTestDiscord(t)
	auth := NewAuthorizer()
	if err := auth.Allow(AdapterDiscord, "user-1"); err != nil {
		t.Fatalf("Allow() error = %v", err)
	}
	gateway, err := NewGateway(GatewayConfig{
		Adapters:   []BotAdapter{discord},
		Authorizer: auth,
		Now:        func() time.Time { return genUITestStamp() },
	})
	if err != nil {
		t.Fatalf("NewGateway() error = %v", err)
	}
	startGenUITestGateway(t, gateway)
	if err := discordTransport.press("hcg:token.exp.mac", "user-1", "operator"); err != nil {
		t.Fatalf("press() error = %v", err)
	}
	resp := discordTransport.lastFullResponse()
	if resp == nil {
		t.Fatal("a GenUI press was not answered")
	}
	if resp.Type == discordgo.InteractionResponseUpdateMessage {
		t.Fatal("a gateway without a callback secret updated a message")
	}
	if !strings.Contains(resp.Data.Content, "rejected") {
		t.Fatalf("refusal text = %q", resp.Data.Content)
	}
}

func TestNewGatewayRejectsGenUICallbackTTLBeyondProcessedWindow(t *testing.T) {
	discord, _ := newTestDiscord(t)
	_, err := NewGateway(GatewayConfig{
		Adapters:            []BotAdapter{discord},
		GenUICallbackSecret: []byte(testCallbackSecret),
		GenUICallbackTTL:    maxGenUICallbackTTL + time.Hour,
	})
	if !errors.Is(err, ErrInvalidCallbackSignature) {
		t.Fatalf("NewGateway() with a 25h callback TTL = %v, want ErrInvalidCallbackSignature", err)
	}
	gateway, err := NewGateway(GatewayConfig{
		Adapters:            []BotAdapter{discord},
		GenUICallbackSecret: []byte(testCallbackSecret),
		GenUICallbackTTL:    maxGenUICallbackTTL,
	})
	if err != nil {
		t.Fatalf("NewGateway() with a 24h callback TTL error = %v", err)
	}
	if gateway.genui == nil {
		t.Fatal("gateway carries no GenUI router")
	}
}

func TestDiscordUpdateInteractionFallsBackToContentWithoutComponents(t *testing.T) {
	adapter, transport := newTestDiscord(t)
	decided := GenUICard{
		ArtifactID: "art_1",
		Revision:   2,
		Title:      "Decided",
		Decided:    protocol.ApprovalStatusApproved,
	}
	adapter.updateInteraction(&discordgo.Interaction{ID: "int-1", ChannelID: "chan-work"}, decided, "approved")
	resp := transport.lastFullResponse()
	if resp == nil || resp.Type != discordgo.InteractionResponseUpdateMessage {
		t.Fatalf("interaction response = %+v, want the message update", resp)
	}
	if len(resp.Data.Components) != 0 {
		t.Fatalf("updated components = %d, want none for a card without buttons", len(resp.Data.Components))
	}
	if resp.Data.Content != "approved" {
		t.Fatalf("interaction content = %q, want the acknowledgement of a card without buttons", resp.Data.Content)
	}
	withButtons := GenUICard{
		ArtifactID: "art_1",
		Revision:   2,
		Title:      "Decided",
		Actions:    []GenUIAction{{Label: "Approve", CallbackData: "hcg:token.exp.mac"}},
	}
	adapter.updateInteraction(&discordgo.Interaction{ID: "int-2", ChannelID: "chan-work"}, withButtons, "approved")
	updated := transport.lastFullResponse()
	if updated == nil || len(updated.Data.Components) == 0 {
		t.Fatalf("interaction response = %+v, want the updated buttons", updated)
	}
	if updated.Data.Content != "" {
		t.Fatalf("interaction content = %q, want the message update alone when the card carries buttons",
			updated.Data.Content)
	}
}
