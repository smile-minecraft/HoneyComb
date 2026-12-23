package studio

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

func TestProblemsAreWordedForPeople(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&daemonlink.RPCError{Code: -32010, Message: "the project changed in the same files: main.go"}, "The project changed in the same files: main.go"},
		{&daemonlink.RPCError{Code: -32010}, "honeycombd refused the request (-32010)"},
		{fmt.Errorf("%w: dial unix /tmp/x.sock: refused", daemonlink.ErrUnavailable), "The background service does not answer. Open Settings, then General, to check it."},
		{fmt.Errorf("%w: %w", daemonlink.ErrUnavailable, context.DeadlineExceeded), "The background service took too long to answer. Try again."},
		{errors.New("daemonlink: decode session.state result: EOF"), "Decode session.state result: EOF"},
	} {
		if got := sentence(tc.err); got != tc.want {
			t.Errorf("sentence(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestFullSentence(t *testing.T) {
	for text, want := range map[string]string{
		"":                               "",
		"it is gone: /tmp/plan-copy":     "It is gone: /tmp/plan-copy.",
		"It ended.":                      "It ended.",
		"honeycombd stopped":             "honeycombd stopped.",
		" the copy was kept as asked\n ": "The copy was kept as asked.",
	} {
		if got := fullSentence(text); got != want {
			t.Errorf("fullSentence(%q) = %q, want %q", text, got, want)
		}
	}
}
