package bot

import (
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
	"github.com/go-telegram/bot/models"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// genUITestRenderedCard translates and signs the fixture card.
func genUITestRenderedCard(t *testing.T) GenUICard {
	t.Helper()
	now := genUITestStamp()
	router, _, _ := genUITestRouter(t, &fakeActionSink{}, &now)
	return genUIIssuedCard(t, router)
}

// discordButtonsOf returns the buttons of one Discord message keyed by label.
func discordButtonsOf(send *discordgo.MessageSend) map[string]discordgo.Button {
	out := map[string]discordgo.Button{}
	if send == nil {
		return out
	}
	for _, component := range send.Components {
		row, ok := component.(discordgo.ActionsRow)
		if !ok {
			continue
		}
		for _, inner := range row.Components {
			button, ok := inner.(discordgo.Button)
			if !ok {
				continue
			}
			out[button.Label] = button
		}
	}
	return out
}

// telegramButtonsOf returns the buttons of one Telegram keyboard keyed by label.
func telegramButtonsOf(markup *models.InlineKeyboardMarkup) map[string]models.InlineKeyboardButton {
	out := map[string]models.InlineKeyboardButton{}
	if markup == nil {
		return out
	}
	for _, row := range markup.InlineKeyboard {
		for _, button := range row {
			out[button.Text] = button
		}
	}
	return out
}

func TestDiscordGenUIMessageRendersEmbedAndComponents(t *testing.T) {
	card := genUITestRenderedCard(t)
	send := discordGenUIMessage(card)
	if len(send.Embeds) != 1 {
		t.Fatalf("embeds = %d, want one", len(send.Embeds))
	}
	embed := send.Embeds[0]
	if embed.Title != "Swarm summary" {
		t.Fatalf("embed title = %q", embed.Title)
	}
	for _, want := range []string{"**Swarm summary** is ready.", "- [2 approvals pending] (warning)",
		"**Review needed (warning)**", "> Two approvals wait for a human.", "```\n| Work | State |"} {
		if !strings.Contains(embed.Description, want) {
			t.Fatalf("embed description misses %q:\n%s", want, embed.Description)
		}
	}
	fields := map[string]string{}
	for _, field := range embed.Fields {
		fields[field.Name] = field.Value
	}
	if got, ok := fields["Open work"]; !ok || got != "12 (delta +3, trend up) [success]" {
		t.Fatalf("metric field = %q (present %v)", got, ok)
	}
	approval, ok := fields["Approval: Deploy the swarm"]
	if !ok {
		t.Fatalf("embed fields = %v, want the approval field", fields)
	}
	for _, want := range []string{"Risk: high", "Status: pending", "Ship revision 3 to production.",
		"Open in HoneyComb Companion: " + card.CompanionURL} {
		if !strings.Contains(approval, want) {
			t.Fatalf("approval field misses %q:\n%s", want, approval)
		}
	}
	if embed.Footer == nil || !strings.Contains(embed.Footer.Text, "HoneyComb artifact art_1 (revision 3)") {
		t.Fatalf("embed footer = %+v", embed.Footer)
	}
	buttons := discordButtonsOf(send)
	if len(buttons) != 3 {
		t.Fatalf("buttons = %v, want the button and the two approval decisions", buttons)
	}
	approve, ok := buttons["Approve deploy"]
	if !ok {
		t.Fatalf("buttons = %v, want the approve button", buttons)
	}
	if !IsGenUICallbackData(approve.CustomID) {
		t.Fatalf("approve button custom id = %q, want the signed payload", approve.CustomID)
	}
	if approve.Style != discordgo.PrimaryButton || approve.Disabled {
		t.Fatalf("approve button = %+v", approve)
	}
	if reject := buttons["Reject deploy"]; reject.Style != discordgo.DangerButton {
		t.Fatalf("reject button style = %v, want danger", reject.Style)
	}
	if refresh := buttons["Refresh"]; refresh.Style != discordgo.SecondaryButton {
		t.Fatalf("refresh button style = %v, want secondary", refresh.Style)
	}
	if protocol.ContainsSystemEmoji(embed.Description + approval + embed.Title) {
		t.Fatal("rendered Discord card carries a system emoji")
	}
}

func TestDiscordGenUIMessageResolvedDisablesButtons(t *testing.T) {
	card := genUITestRenderedCard(t)
	send := discordGenUIMessage(card.Resolved(protocol.ApprovalStatusApproved))
	buttons := discordButtonsOf(send)
	if len(buttons) != 3 {
		t.Fatalf("resolved buttons = %v, want every button kept for the message update", buttons)
	}
	for label, button := range buttons {
		if !button.Disabled {
			t.Fatalf("button %q is still pressable after the decision", label)
		}
	}
	if got := buttons["Approved"]; !IsGenUICallbackData(got.CustomID) {
		t.Fatalf("resolved approve button = %+v, want the payload it was published with", got)
	}
	embed := send.Embeds[0]
	if !strings.Contains(embed.Footer.Text, "Decision: approved") {
		t.Fatalf("resolved footer = %q, want the decision", embed.Footer.Text)
	}
	if embed.Color != discordColorApproved {
		t.Fatalf("resolved colour = %#x, want the approved colour", embed.Color)
	}
}

func TestDiscordGenUIMessageSkipsUnpublishedButtons(t *testing.T) {
	card, err := TranslateGenUIArtifact(genUITestArtifact(t), GenUIOptions{})
	if err != nil {
		t.Fatalf("TranslateGenUIArtifact() error = %v", err)
	}
	send := discordGenUIMessage(card)
	if got := discordCallbackData(send); len(got) != 0 {
		t.Fatalf("an unpublished card rendered buttons %v, want none that cannot be verified", got)
	}
}

func TestTelegramGenUIMessageRendersKeyboard(t *testing.T) {
	card := genUITestRenderedCard(t)
	text, markup := telegramGenUIMessage(card)
	if len(text) > telegramMaxText {
		t.Fatalf("telegram text = %d bytes, want at most %d", len(text), telegramMaxText)
	}
	for _, want := range []string{"Swarm summary", "- [2 approvals pending] (warning)",
		"Review needed (warning)", "Open work: 12", "Swarm: 62%", "| Work | State |",
		"Approval: Deploy the swarm", "Risk: high", "Status: pending",
		"Open in HoneyComb Companion: " + card.CompanionURL} {
		if !strings.Contains(text, want) {
			t.Fatalf("telegram text misses %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "**") || strings.Contains(text, "```") {
		t.Fatalf("telegram text keeps markdown markers:\n%s", text)
	}
	if protocol.ContainsSystemEmoji(text) {
		t.Fatal("rendered Telegram card carries a system emoji")
	}
	buttons := telegramButtonsOf(markup)
	if len(buttons) != 3 {
		t.Fatalf("keyboard buttons = %v, want three", buttons)
	}
	approve, ok := buttons["Approve deploy"]
	if !ok {
		t.Fatalf("keyboard = %v, want the approve button", buttons)
	}
	if !IsGenUICallbackData(approve.CallbackData) {
		t.Fatalf("approve callback data = %q, want the signed payload", approve.CallbackData)
	}
	if len(approve.CallbackData) > telegramMaxGenUICallbackBytes {
		t.Fatalf("approve callback data = %d bytes, want at most %d",
			len(approve.CallbackData), telegramMaxGenUICallbackBytes)
	}
	if approve.Disabled != nil {
		t.Fatal("a pending approval button is disabled")
	}
}

func TestTelegramGenUIMessageResolvedDisablesButtons(t *testing.T) {
	card := genUITestRenderedCard(t)
	_, markup := telegramGenUIMessage(card.Resolved(protocol.ApprovalStatusRejected))
	buttons := telegramButtonsOf(markup)
	if len(buttons) != 3 {
		t.Fatalf("resolved keyboard = %v, want the buttons kept for the message edit", buttons)
	}
	for label, button := range buttons {
		if button.Disabled == nil {
			t.Fatalf("button %q is still pressable after the decision", label)
		}
	}
	if got, ok := buttons["Rejected"]; !ok || !IsGenUICallbackData(got.CallbackData) {
		t.Fatalf("resolved reject button = %+v (present %v)", got, ok)
	}
}

func TestTelegramGenUIMessageRendersCompanionLinkButtonForHTTPSBase(t *testing.T) {
	card, err := TranslateGenUIArtifact(genUIComplexArtifact(t),
		GenUIOptions{CompanionBaseURL: "https://honeycomb.example.test/companion"})
	if err != nil {
		t.Fatalf("TranslateGenUIArtifact() error = %v", err)
	}
	text, markup := telegramGenUIMessage(card)
	if !strings.Contains(text, "Open in HoneyComb Companion: https://honeycomb.example.test/companion?") {
		t.Fatalf("telegram text misses the Companion link:\n%s", text)
	}
	buttons := telegramButtonsOf(markup)
	link, ok := buttons["Open in HoneyComb Companion"]
	if !ok {
		t.Fatalf("keyboard = %v, want the Companion link button", buttons)
	}
	if link.URL != card.CompanionURL || link.CallbackData != "" {
		t.Fatalf("link button = %+v, want a pure url button", link)
	}
}

func TestTelegramGenUIMessageSkipsOversizedCallbackData(t *testing.T) {
	card := GenUICard{
		ArtifactID: "art_1",
		Revision:   1,
		Title:      "Oversized",
		Actions: []GenUIAction{
			{ActionID: "act_big", Label: "Too big", CallbackData: strings.Repeat("h", telegramMaxGenUICallbackBytes+1)},
			{ActionID: "act_ok", Label: "Fits", CallbackData: "hcg:token.exp.mac"},
		},
	}
	_, markup := telegramGenUIMessage(card)
	buttons := telegramButtonsOf(markup)
	if _, ok := buttons["Too big"]; ok {
		t.Fatalf("keyboard = %v, want the oversized payload skipped", buttons)
	}
	if _, ok := buttons["Fits"]; !ok {
		t.Fatalf("keyboard = %v, want the fitting payload kept", buttons)
	}
}
