package bot

import (
	"fmt"
	"strings"
)

// Callback envelope constants. Both adapters encode button payloads the same
// way, so one decoder serves Discord custom ids and Telegram callback data.
const (
	callbackPrefix    = "hcb"
	callbackSeparator = ":"
	callbackParts     = 4
)

// EncodeActionData builds the button payload of one card action. The payload is
// "hcb:<card kind>:<action>:<card id>", which keeps the routing to the card
// inside the button and needs no server side interaction cache.
func EncodeActionData(kind CardKind, action Action, cardID string) string {
	return strings.Join([]string{callbackPrefix, string(kind), string(action), strings.TrimSpace(cardID)}, callbackSeparator)
}

// DecodeActionData parses a button payload back into its card kind, action and
// card id. Data that does not carry the HoneyComb envelope, or an action that
// does not belong to the card kind, is rejected.
func DecodeActionData(data string) (CardKind, Action, string, error) {
	trimmed := strings.TrimSpace(data)
	if trimmed == "" {
		return "", "", "", fmt.Errorf("%w: payload is empty", ErrInvalidCallbackData)
	}
	parts := strings.SplitN(trimmed, callbackSeparator, callbackParts)
	if len(parts) != callbackParts {
		return "", "", "", fmt.Errorf("%w: %q needs four segments", ErrInvalidCallbackData, trimmed)
	}
	if parts[0] != callbackPrefix {
		return "", "", "", fmt.Errorf("%w: %q does not start with %q", ErrInvalidCallbackData, trimmed, callbackPrefix)
	}
	kind := CardKind(parts[1])
	if !kind.Valid() {
		return "", "", "", fmt.Errorf("%w: unknown card kind %q", ErrInvalidCallbackData, parts[1])
	}
	action := Action(parts[2])
	if !action.ValidFor(kind) {
		return "", "", "", fmt.Errorf("%w: %q is not a button of %q", ErrUnknownAction, parts[2], parts[1])
	}
	cardID := strings.TrimSpace(parts[3])
	if cardID == "" {
		return "", "", "", fmt.Errorf("%w: %q carries no card id", ErrInvalidCallbackData, trimmed)
	}
	return kind, action, cardID, nil
}
