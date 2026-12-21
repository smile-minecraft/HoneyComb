package studio

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
)

// TestComposerIMECommitReachesARealDaemonProcess is the end-to-end half of the
// input method acceptance: the Studio client runs against a real honeycombd
// process, the Traditional Chinese composition stays in the preedit while the
// input method composes, and the committed message leaves the composer, crosses
// the wire and lands in the transcript the daemon owns.
func TestComposerIMECommitReachesARealDaemonProcess(t *testing.T) {
	_, link, _, session, _ := startSeededDaemon(t, false)
	model, err := Open(daemontest.Context(t), Options{
		Platform: app.PlatformMacOS,
		Link:     link,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(model.Close)

	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)

	click(t, tt, "live-session")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(model.Shell().Stage().Conversation().Messages()) >= 1
	}, "initial session messages loaded")
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("Focus(Message composer): %v", err)
	}

	// The input method composes: Enter sends nothing.
	tt.Compose(imePreedit, 3)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := model.composerDraft.Peek(); got != "" {
		t.Fatalf("composer draft during the composition = %q, want it empty", got)
	}

	// The commit and the send carry the committed character to the daemon.
	tt.Type(imeCommit)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	waitUntil(t, tt, 5*time.Second, func() bool {
		messages, err := link.Messages(daemontest.Context(t), session.ID)
		if err != nil {
			return false
		}
		for _, message := range messages {
			if message.Text == imeCommit {
				return true
			}
		}
		return false
	}, "the committed message reached the real honeycombd transcript")

	// The preedit never crossed the wire.
	messages, err := link.Messages(daemontest.Context(t), session.ID)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	for _, message := range messages {
		if strings.Contains(message.Text, imePreedit) {
			t.Fatalf("the preedit %q reached the daemon in %q", imePreedit, message.Text)
		}
	}
}
