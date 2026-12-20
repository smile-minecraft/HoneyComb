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

// discordEmbedLength counts the characters Discord charges one embed for.
func discordEmbedLength(embed *discordgo.MessageEmbed) int {
	total := len(embed.Title) + len(embed.Description)
	for _, field := range embed.Fields {
		total += len(field.Name) + len(field.Value)
	}
	if embed.Footer != nil {
		total += len(embed.Footer.Text)
	}
	return total
}

func TestDiscordDefuseMentions(t *testing.T) {
	cases := map[string]string{
		"@everyone ship it":  "@ everyone ship it",
		"@here please":       "@ here please",
		"@Here please":       "@ here please",
		"ping <@1234567890>": "ping <@ 1234567890>",
		"role <@&987654321>": "role <@& 987654321>",
		"chan <#424242>":     "chan <# 424242>",
		"no mentions here":   "no mentions here",
	}
	for in, want := range cases {
		if got := discordDefuseMentions(in); got != want {
			t.Fatalf("discordDefuseMentions(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDiscordGenUIMessageDefusesMentionsAndDisablesPings(t *testing.T) {
	card := GenUICard{
		ArtifactID: "art_mention",
		Revision:   1,
		Title:      "@everyone release",
		Blocks: []GenUIBlock{{
			Kind: GenUIBlockText,
			Text: "Ask <@123> and <@&456> and @here about <#789>.",
		}},
		Actions: []GenUIAction{{Label: "@here approve", CallbackData: "hcg:token.exp.mac"}},
	}
	send := discordGenUIMessage(card)
	embed := send.Embeds[0]
	rendered := embed.Title + "\n" + embed.Description
	for _, needle := range []string{"@everyone", "@here", "<@1", "<@&4", "<#7"} {
		if strings.Contains(rendered, needle) {
			t.Fatalf("rendered card still pings with %q:\n%s", needle, rendered)
		}
	}
	for _, want := range []string{"@ everyone release", "<@ 123>", "<@& 456>", "@ here about", "<# 789>"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered card misses %q:\n%s", want, rendered)
		}
	}
	buttons := discordButtonsOf(send)
	if _, ok := buttons["@ here approve"]; !ok {
		t.Fatalf("buttons = %v, want the defused label", buttons)
	}
	if send.AllowedMentions == nil || len(send.AllowedMentions.Parse) != 0 {
		t.Fatalf("allowed mentions = %+v, want every mention type turned off", send.AllowedMentions)
	}
	if data := discordGenUIInteractionData(card); data.AllowedMentions == nil || len(data.AllowedMentions.Parse) != 0 {
		t.Fatalf("interaction data allowed mentions = %+v, want every mention type turned off", data.AllowedMentions)
	}
}

func TestDiscordGenUIMessageSkipsOversizedCustomID(t *testing.T) {
	card := GenUICard{
		ArtifactID: "art_1",
		Revision:   1,
		Title:      "Oversized",
		Actions: []GenUIAction{
			{ActionID: "act_big", Label: "Too long", CallbackData: strings.Repeat("h", discordMaxCustomID+1)},
			{ActionID: "act_ok", Label: "Fits", CallbackData: "hcg:token.exp.mac"},
		},
	}
	buttons := discordButtonsOf(discordGenUIMessage(card))
	if _, ok := buttons["Too long"]; ok {
		t.Fatalf("buttons = %v, want the custom id Discord refuses skipped", buttons)
	}
	if _, ok := buttons["Fits"]; !ok {
		t.Fatalf("buttons = %v, want the fitting custom id kept", buttons)
	}
}

func TestDiscordGenUIMessageTruncatesDescriptionTail(t *testing.T) {
	blocks := make([]GenUIBlock, 0, 12)
	for i := 0; i < 12; i++ {
		blocks = append(blocks, GenUIBlock{Kind: GenUIBlockText, Text: strings.Repeat("x", 600)})
	}
	card := GenUICard{
		ArtifactID:   "art_big",
		Revision:     7,
		Title:        "Big card",
		Blocks:       blocks,
		CompanionURL: "https://honeycomb.example.test/companion?artifact=art_big",
	}
	send := discordGenUIMessage(card)
	embed := send.Embeds[0]
	if got := len(embed.Description); got > discordMaxEmbedDescription {
		t.Fatalf("embed description = %d characters, want at most %d", got, discordMaxEmbedDescription)
	}
	if got := discordEmbedLength(embed); got > discordMaxEmbedTotal {
		t.Fatalf("embed length = %d characters, want at most %d", got, discordMaxEmbedTotal)
	}
	if len(embed.Fields) == 0 {
		t.Fatal("embed carries no truncation notice")
	}
	notice := embed.Fields[len(embed.Fields)-1]
	if notice.Name != discordGenUITruncationName {
		t.Fatalf("last field = %q, want the truncation notice", notice.Name)
	}
	for _, want := range []string{"longer than one Discord embed", "Open in HoneyComb Companion",
		"https://honeycomb.example.test/companion?artifact=art_big"} {
		if !strings.Contains(notice.Value, want) {
			t.Fatalf("truncation notice = %q, want %q", notice.Value, want)
		}
	}
	if kept := strings.Count(embed.Description, strings.Repeat("x", 600)); kept >= 12 {
		t.Fatalf("embed description kept all %d blocks, want the tail truncated", kept)
	}
}

func TestDiscordGenUIMessageTruncatesFieldTail(t *testing.T) {
	blocks := make([]GenUIBlock, 0, 9)
	for i := 0; i < 9; i++ {
		blocks = append(blocks, GenUIBlock{
			Kind:   GenUIBlockMetric,
			Metric: &protocol.MetricProps{Label: "Metric " + strings.Repeat("A", i+1), Value: strings.Repeat("9", 900)},
		})
	}
	card := GenUICard{ArtifactID: "art_big", Revision: 2, Title: "Many metrics", Blocks: blocks}
	embed := discordGenUIMessage(card).Embeds[0]
	if got := discordEmbedLength(embed); got > discordMaxEmbedTotal {
		t.Fatalf("embed length = %d characters, want at most %d", got, discordMaxEmbedTotal)
	}
	if len(embed.Fields) >= len(blocks) {
		t.Fatalf("embed fields = %d, want the field tail truncated", len(embed.Fields))
	}
	notice := embed.Fields[len(embed.Fields)-1]
	if notice.Name != discordGenUITruncationName {
		t.Fatalf("last field = %q, want the truncation notice", notice.Name)
	}
	if !strings.Contains(notice.Value, "longer than one Discord embed") {
		t.Fatalf("truncation notice = %q", notice.Value)
	}
}

func TestGenUIRenderSkipsNonHTTPSLinkButtons(t *testing.T) {
	card := GenUICard{
		ArtifactID:   "art_link",
		Revision:     1,
		Title:        "Link",
		CompanionURL: "http://honeycomb.example.test/companion?artifact=art_link",
		Actions: []GenUIAction{{
			Label: "Open in HoneyComb Companion",
			URL:   "http://honeycomb.example.test/companion?artifact=art_link",
		}},
	}
	if _, ok := discordButtonsOf(discordGenUIMessage(card))["Open in HoneyComb Companion"]; ok {
		t.Fatal("discord rendered a link button for a plain http link")
	}
	_, markup := telegramGenUIMessage(card)
	if _, ok := telegramButtonsOf(markup)["Open in HoneyComb Companion"]; ok {
		t.Fatal("telegram rendered a link button for a plain http link")
	}
	card.Actions[0].URL = "https://honeycomb.example.test/companion?artifact=art_link"
	if _, ok := discordButtonsOf(discordGenUIMessage(card))["Open in HoneyComb Companion"]; !ok {
		t.Fatal("discord dropped the https link button")
	}
}
