package bot

import (
	"strings"

	"github.com/bwmarrin/discordgo"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The Discord budgets the GenUI renderer keeps, so a large card stays inside the
// limits the platform accepts.
const (
	discordMaxEmbedDescription = 4096
	discordMaxEmbedFields      = 25
	discordMaxFieldName        = 256
	discordMaxEmbedTitle       = 256
	discordMaxFooterText       = 2048
	discordMaxButtonLabel      = 80
	discordMaxActionRows       = 5
	discordMaxRowButtons       = 5
	// discordMaxCustomID is the longest custom id Discord accepts on a button.
	discordMaxCustomID = 100
	// discordMaxEmbedTotal is the character budget Discord counts over the
	// title, the description, the fields and the footer of one embed.
	discordMaxEmbedTotal = 6000
)

// discordGenUITruncationName is the field name of the notice a card carries
// when its tail did not fit the embed budget.
const discordGenUITruncationName = "Card truncated"

// The embed colours the GenUI renderer uses.
const (
	discordColorApproval  = 0xE8A33D
	discordColorApproved  = 0x3BA55D
	discordColorRejected  = 0xE5484D
	discordColorGenUIInfo = 0x3D9BE8
)

// discordGenUIMessage renders one translated GenUI card into a Discord embed
// with the action rows of its buttons. Prose blocks become embed description
// lines, metrics, approvals and the degraded summaries of complex primitives
// become embed fields, so the reading order of a chat message survives.
func discordGenUIMessage(card GenUICard) *discordgo.MessageSend {
	title := clipText(discordDefuseMentions(card.Title), discordMaxEmbedTitle)
	footer := ""
	if text := genUIFooter(card); text != "" {
		footer = clipText(discordDefuseMentions(text), discordMaxFooterText)
	}
	description := make([]string, 0, len(card.Blocks)*2)
	fields := make([]*discordgo.MessageEmbedField, 0, len(card.Blocks))

	// The whole embed shares one character budget, so the notice that replaces
	// a tail the budget could not hold is reserved up front and the blocks are
	// added in reading order until one of them no longer fits.
	notice := clipText(discordDefuseMentions(discordGenUITruncationNotice(card)), discordMaxFieldValue)
	used := len(title) + len(footer) + len(discordGenUITruncationName) + len(notice)
	described := 0
	truncated := false

blocks:
	for _, block := range card.Blocks {
		switch block.Kind {
		case GenUIBlockMetric, GenUIBlockApproval, GenUIBlockFallback:
			field, ok := discordGenUIBlockField(block)
			if !ok {
				continue
			}
			cost := len(field.Name) + len(field.Value)
			// One field slot stays free for the truncation notice.
			if len(fields) >= discordMaxEmbedFields-1 || used+cost > discordMaxEmbedTotal {
				truncated = true
				break blocks
			}
			fields = append(fields, field)
			used += cost
		default:
			lines := discordDefuseLines(genUIBlockText(block, true))
			if len(lines) == 0 {
				continue
			}
			cost := len(strings.Join(lines, "\n")) + 1
			if described+cost > discordMaxEmbedDescription || used+cost > discordMaxEmbedTotal {
				truncated = true
				break blocks
			}
			description = append(description, lines...)
			described += cost
			used += cost
		}
	}
	if truncated {
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:  discordGenUITruncationName,
			Value: notice,
		})
	}
	embed := &discordgo.MessageEmbed{
		Title:       title,
		Description: clipText(strings.Join(description, "\n"), discordMaxEmbedDescription),
		Color:       discordGenUIColor(card),
	}
	embed.Fields = fields
	if footer != "" {
		embed.Footer = &discordgo.MessageEmbedFooter{Text: footer}
	}
	return &discordgo.MessageSend{
		Embeds:          []*discordgo.MessageEmbed{embed},
		Components:      discordGenUIComponents(card),
		AllowedMentions: discordGenUIAllowedMentions(),
	}
}

// discordGenUIBlockField renders the blocks Discord shows as embed fields.
func discordGenUIBlockField(block GenUIBlock) (*discordgo.MessageEmbedField, bool) {
	switch block.Kind {
	case GenUIBlockMetric:
		return discordGenUIMetricField(block)
	case GenUIBlockApproval:
		return discordGenUIApprovalField(block)
	case GenUIBlockFallback:
		return discordGenUIFallbackField(block), true
	default:
		return nil, false
	}
}

// discordGenUITruncationNotice is the summary of the card tail the embed
// budget could not hold: it says the card was cut and where to read the rest.
func discordGenUITruncationNotice(card GenUICard) string {
	notice := "This card is longer than one Discord embed holds."
	if link := strings.TrimSpace(card.CompanionURL); link != "" {
		return notice + " Open in HoneyComb Companion to read the rest: " + link
	}
	return notice + " Open HoneyComb Companion to read the rest."
}

// discordGenUIAllowedMentions turns off every mention a message could carry,
// so no text an artifact supplied can ping a role, a user or a whole channel.
func discordGenUIAllowedMentions() *discordgo.MessageAllowedMentions {
	return &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}}
}

// discordDefuseLines defuses every line of one rendered block.
func discordDefuseLines(lines []string) []string {
	for i, line := range lines {
		lines[i] = discordDefuseMentions(line)
	}
	return lines
}

// discordDefuseMentions breaks every mention an artifact supplied text could
// carry: the @everyone and @here broadcasts and the <@id>, <@&id> and <#id>
// references. A single visible space is inserted, so the text stays readable
// ASCII, Discord no longer reads a mention and no zero width character or emoji
// is involved.
func discordDefuseMentions(in string) string {
	out := strings.NewReplacer("<@&", "<@& ", "<@", "<@ ", "<#", "<# ").Replace(in)
	out = discordDefuseBroadcast(out, "@everyone", "@ everyone")
	out = discordDefuseBroadcast(out, "@here", "@ here")
	return out
}

// discordDefuseBroadcast breaks one broadcast mention, matching it whatever
// case it was written in.
func discordDefuseBroadcast(in, mention, replacement string) string {
	lowered := strings.ToLower(in)
	if !strings.Contains(lowered, mention) {
		return in
	}
	var b strings.Builder
	for i := 0; i < len(in); {
		if i+len(mention) <= len(in) && strings.ToLower(in[i:i+len(mention)]) == mention {
			b.WriteString(replacement)
			i += len(mention)
			continue
		}
		b.WriteByte(in[i])
		i++
	}
	return b.String()
}

// discordGenUIInteractionData renders one card as the data of an interaction
// response, which is how the message of a pressed button is updated in place.
func discordGenUIInteractionData(card GenUICard) *discordgo.InteractionResponseData {
	send := discordGenUIMessage(card)
	return &discordgo.InteractionResponseData{
		Embeds:          send.Embeds,
		Components:      send.Components,
		AllowedMentions: send.AllowedMentions,
	}
}

// discordGenUIComponents renders the buttons of a card into action rows.
func discordGenUIComponents(card GenUICard) []discordgo.MessageComponent {
	rows := make([]discordgo.MessageComponent, 0, discordMaxActionRows)
	row := make([]discordgo.MessageComponent, 0, discordMaxRowButtons)
	flush := func() {
		if len(row) == 0 || len(rows) >= discordMaxActionRows {
			row = row[:0]
			return
		}
		rows = append(rows, discordgo.ActionsRow{Components: row})
		row = make([]discordgo.MessageComponent, 0, discordMaxRowButtons)
	}
	for _, action := range card.Actions {
		if len(rows) >= discordMaxActionRows {
			break
		}
		button, ok := discordGenUIButton(action)
		if !ok {
			continue
		}
		row = append(row, button)
		if len(row) == discordMaxRowButtons {
			flush()
		}
	}
	flush()
	return rows
}

// discordGenUIButton renders one button. A button without signed callback data
// is not pressable and is skipped, so an unpublished card never offers a button
// that cannot be verified.
func discordGenUIButton(action GenUIAction) (discordgo.Button, bool) {
	label := clipText(discordDefuseMentions(strings.TrimSpace(action.Label)), discordMaxButtonLabel)
	if label == "" {
		return discordgo.Button{}, false
	}
	if action.URL != "" {
		if !genUILinkButton(action.URL) {
			return discordgo.Button{}, false
		}
		return discordgo.Button{Label: label, Style: discordgo.LinkButton, URL: action.URL}, true
	}
	payload := strings.TrimSpace(action.CallbackData)
	// A payload Discord would refuse is not offered at all, the same way the
	// Telegram keyboard skips one that does not fit its callback budget.
	if payload == "" || len(payload) > discordMaxCustomID {
		return discordgo.Button{}, false
	}
	return discordgo.Button{
		Label:    label,
		Style:    discordGenUIButtonStyle(action.Style),
		CustomID: payload,
		Disabled: action.Disabled,
	}, true
}

// discordGenUIButtonStyle maps the weight of a GenUI button onto Discord.
func discordGenUIButtonStyle(style GenUIActionStyle) discordgo.ButtonStyle {
	switch style {
	case GenUIActionPrimary:
		return discordgo.PrimaryButton
	case GenUIActionDanger:
		return discordgo.DangerButton
	default:
		return discordgo.SecondaryButton
	}
}

// discordGenUIColor picks the embed colour of a card: the decision once one was
// taken, then the strongest tone of its blocks.
func discordGenUIColor(card GenUICard) int {
	switch card.Decided {
	case protocol.ApprovalStatusApproved:
		return discordColorApproved
	case protocol.ApprovalStatusRejected:
		return discordColorRejected
	}
	color := discordColorGenUIInfo
	for _, block := range card.Blocks {
		tone := block.Tone
		if block.Approval != nil {
			tone = genUIApprovalTone(block.Approval)
		}
		if block.Metric != nil && block.Metric.Tone != "" {
			tone = block.Metric.Tone
		}
		switch tone {
		case protocol.UIToneDanger:
			return discordColorRejected
		case protocol.UIToneWarning:
			color = discordColorApproval
		case protocol.UIToneSuccess:
			if color == discordColorGenUIInfo {
				color = discordColorApproved
			}
		}
	}
	return color
}

// genUIApprovalTone picks the tone of one approval from its status and risk.
func genUIApprovalTone(approval *protocol.ApprovalProps) protocol.UITone {
	if approval == nil {
		return ""
	}
	switch approval.Status {
	case protocol.ApprovalStatusApproved:
		return protocol.UIToneSuccess
	case protocol.ApprovalStatusRejected:
		return protocol.UIToneDanger
	case protocol.ApprovalStatusCancelled, protocol.ApprovalStatusExpired:
		return protocol.UIToneNeutral
	}
	switch approval.Risk {
	case protocol.ApprovalRiskHigh:
		return protocol.UIToneDanger
	case protocol.ApprovalRiskMedium:
		return protocol.UIToneWarning
	default:
		return protocol.UIToneNeutral
	}
}

// discordGenUIMetricField renders one metric as an inline embed field.
func discordGenUIMetricField(block GenUIBlock) (*discordgo.MessageEmbedField, bool) {
	if block.Metric == nil {
		return nil, false
	}
	name := discordDefuseMentions(strings.TrimSpace(block.Metric.Label))
	if name == "" {
		return nil, false
	}
	return &discordgo.MessageEmbedField{
		Name:   clipText(name, discordMaxFieldName),
		Value:  clipText(discordDefuseMentions(genUIMetricValue(block.Metric)), discordMaxFieldValue),
		Inline: true,
	}, true
}

// discordGenUIApprovalField renders one approval as an embed field.
func discordGenUIApprovalField(block GenUIBlock) (*discordgo.MessageEmbedField, bool) {
	if block.Approval == nil {
		return nil, false
	}
	name := "Approval"
	if title := strings.TrimSpace(block.Approval.Title); title != "" {
		name = "Approval: " + title
	}
	name = discordDefuseMentions(name)
	lines := genUIApprovalLines(block, true)
	value := strings.Join(discordDefuseLines(lines[1:]), "\n")
	if strings.TrimSpace(value) == "" {
		value = "No further detail."
	}
	return &discordgo.MessageEmbedField{
		Name:  clipText(name, discordMaxFieldName),
		Value: clipText(value, discordMaxFieldValue),
	}, true
}

// discordGenUIFallbackField renders the summary of a primitive Discord cannot
// render, with the Companion link that opens it.
func discordGenUIFallbackField(block GenUIBlock) *discordgo.MessageEmbedField {
	name := discordDefuseMentions(strings.TrimSpace(block.Title))
	if name == "" {
		name = "Not rendered in this client"
	}
	lines := genUIFallbackLines(block)
	value := strings.Join(discordDefuseLines(lines[1:]), "\n")
	if strings.TrimSpace(value) == "" {
		value = "Open HoneyComb Companion to read it."
	}
	return &discordgo.MessageEmbedField{
		Name:  clipText(name, discordMaxFieldName),
		Value: clipText(value, discordMaxFieldValue),
	}
}
