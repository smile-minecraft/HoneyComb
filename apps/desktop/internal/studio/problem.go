package studio

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// reason words an error for the user, to follow a colon. A refusal of the
// daemon already says what to do; transport errors would only show addresses
// and package names.
func reason(err error) string {
	var refusal *daemonlink.RPCError
	switch {
	case errors.As(err, &refusal):
		return refusal.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "The background service took too long to answer. Try again."
	case errors.Is(err, daemonlink.ErrUnavailable):
		return "The background service does not answer. Open Settings, then General, to check it."
	}
	return strings.TrimPrefix(err.Error(), "daemonlink: ")
}

// sentence words an error for the user on a line of its own. Names that are
// written in lower case stay that way.
func sentence(err error) string { return startSentence(reason(err)) }

func startSentence(text string) string {
	first, size := utf8.DecodeRuneInString(text)
	if size == 0 || strings.HasPrefix(text, "honeycombd") {
		return text
	}
	return string(unicode.ToUpper(first)) + text[size:]
}

// fullSentence makes a text that others stand beside a sentence of its own, so
// the next one does not run on from it.
func fullSentence(text string) string {
	text = startSentence(strings.TrimSpace(text))
	if text != "" && !strings.ContainsAny(text[len(text)-1:], ".!?") {
		text += "."
	}
	return text
}
