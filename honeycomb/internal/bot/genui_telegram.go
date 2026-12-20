package bot

import (
	"strings"

	"github.com/go-telegram/bot/models"
)

// The Telegram budgets the GenUI renderer keeps. A Telegram button carries its
// callback data inside 64 bytes, which the signed GenUI envelope stays inside
// with margin to spare.
const (
	telegramMaxGenUICallbackBytes = 64
	telegramMaxGenUIButtonLabel   = 48
	telegramMaxGenUIButtonsPerRow = 3
	telegramMaxGenUIKeyboardRows  = 8
)

// telegramGenUIMessage renders one translated GenUI card into the text and the
// inline keyboard of a Telegram message. A Telegram message carries no embeds,
// so the whole card is the plain text rendering with a keyboard of its buttons.
func telegramGenUIMessage(card GenUICard) (string, *models.InlineKeyboardMarkup) {
	return clipText(card.Text(), telegramMaxText), telegramGenUIKeyboard(card)
}

// telegramGenUIKeyboard renders the buttons of a card into inline keyboard rows.
func telegramGenUIKeyboard(card GenUICard) *models.InlineKeyboardMarkup {
	rows := make([][]models.InlineKeyboardButton, 0, telegramMaxGenUIKeyboardRows)
	row := make([]models.InlineKeyboardButton, 0, telegramMaxGenUIButtonsPerRow)
	flush := func() {
		if len(row) == 0 || len(rows) >= telegramMaxGenUIKeyboardRows {
			row = row[:0]
			return
		}
		rows = append(rows, row)
		row = make([]models.InlineKeyboardButton, 0, telegramMaxGenUIButtonsPerRow)
	}
	for _, action := range card.Actions {
		if len(rows) >= telegramMaxGenUIKeyboardRows {
			break
		}
		button, ok := telegramGenUIButton(action)
		if !ok {
			continue
		}
		row = append(row, button)
		if len(row) == telegramMaxGenUIButtonsPerRow {
			flush()
		}
	}
	flush()
	if len(rows) == 0 {
		return nil
	}
	return &models.InlineKeyboardMarkup{InlineKeyboard: rows}
}

// telegramGenUIButton renders one button. A button whose signed payload does not
// fit the Telegram callback budget, or that was never published, is skipped so
// the keyboard never offers a button Telegram would refuse.
func telegramGenUIButton(action GenUIAction) (models.InlineKeyboardButton, bool) {
	label := clipText(strings.TrimSpace(action.Label), telegramMaxGenUIButtonLabel)
	if label == "" {
		return models.InlineKeyboardButton{}, false
	}
	if action.URL != "" {
		// Only an https link becomes a button, exactly as on Discord.
		if !genUILinkButton(action.URL) {
			return models.InlineKeyboardButton{}, false
		}
		return models.InlineKeyboardButton{Text: label, URL: action.URL}, true
	}
	payload := strings.TrimSpace(action.CallbackData)
	if payload == "" || len(payload) > telegramMaxGenUICallbackBytes {
		return models.InlineKeyboardButton{}, false
	}
	button := models.InlineKeyboardButton{Text: label, CallbackData: payload}
	if action.Disabled {
		button.Disabled = &models.DisabledButton{}
	}
	return button, true
}
