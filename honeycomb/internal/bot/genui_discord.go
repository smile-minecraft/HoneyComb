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
)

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
	description := make([]string, 0, len(card.Blocks)*2)
	fields := make([]*discordgo.MessageEmbedField, 0, len(card.Blocks))
	for _, block := range card.Blocks {
		switch block.Kind {
		case GenUIBlockMetric:
			if field, ok := discordGenUIMetricField(block); ok {
				fields = append(fields, field)
			}
		case GenUIBlockApproval:
			if field, ok := discordGenUIApprovalField(block); ok {
				fields = append(fields, field)
			}
		case GenUIBlockFallback:
			fields = append(fields, discordGenUIFallbackField(block))
		default:
			description = append(description, genUIBlockText(block, true)...)
		}
	}
	embed := &discordgo.MessageEmbed{
		Title:       clipText(card.Title, discordMaxEmbedTitle),
		Description: clipText(strings.Join(description, "\n"), discordMaxEmbedDescription),
		Color:       discordGenUIColor(card),
	}
	if len(fields) > discordMaxEmbedFields {
		fields = fields[:discordMaxEmbedFields]
	}
	embed.Fields = fields
	if footer := genUIFooter(card); footer != "" {
		embed.Footer = &discordgo.MessageEmbedFooter{Text: clipText(footer, discordMaxFooterText)}
	}
	return &discordgo.MessageSend{
		Embeds:     []*discordgo.MessageEmbed{embed},
		Components: discordGenUIComponents(card),
	}
}

// discordGenUIInteractionData renders one card as the data of an interaction
// response, which is how the message of a pressed button is updated in place.
func discordGenUIInteractionData(card GenUICard) *discordgo.InteractionResponseData {
	send := discordGenUIMessage(card)
	return &discordgo.InteractionResponseData{
		Embeds:     send.Embeds,
		Components: send.Components,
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
	label := clipText(strings.TrimSpace(action.Label), discordMaxButtonLabel)
	if label == "" {
		return discordgo.Button{}, false
	}
	if action.URL != "" {
		return discordgo.Button{Label: label, Style: discordgo.LinkButton, URL: action.URL}, true
	}
	if strings.TrimSpace(action.CallbackData) == "" {
		return discordgo.Button{}, false
	}
	return discordgo.Button{
		Label:    label,
		Style:    discordGenUIButtonStyle(action.Style),
		CustomID: action.CallbackData,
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
	name := strings.TrimSpace(block.Metric.Label)
	if name == "" {
		return nil, false
	}
	return &discordgo.MessageEmbedField{
		Name:   clipText(name, discordMaxFieldName),
		Value:  clipText(genUIMetricValue(block.Metric), discordMaxFieldValue),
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
	lines := genUIApprovalLines(block, true)
	value := strings.Join(lines[1:], "\n")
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
	name := strings.TrimSpace(block.Title)
	if name == "" {
		name = "Not rendered in this client"
	}
	lines := genUIFallbackLines(block)
	value := strings.Join(lines[1:], "\n")
	if strings.TrimSpace(value) == "" {
		value = "Open HoneyComb Companion to read it."
	}
	return &discordgo.MessageEmbedField{
		Name:  clipText(name, discordMaxFieldName),
		Value: clipText(value, discordMaxFieldValue),
	}
}
