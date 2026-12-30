package agent

import (
	"context"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

// TranscriptCheckpoint is a deep copied snapshot of the transcript and of the
// run state at a step boundary, and once more when the run ends. A host stores
// the newest checkpoint and hands its Messages back to NewSession as
// Config.InitialMessages, so a retry after a failure or a steering turn
// continues the same conversation instead of restarting from an empty one.
type TranscriptCheckpoint struct {
	// Messages is the governed transcript at the checkpoint. It is a deep copy:
	// the session keeps no reference to it, so the receiver may retain or
	// mutate it freely.
	Messages []llm.Message
	// Steps counts the model requests the run issued so far.
	Steps int64
	// ModifiedFiles lists every workspace path the run changed, in first touch
	// order.
	ModifiedFiles []string
	// StopReason is the reason the run stopped. It is empty while the run is
	// still going and set on the checkpoint that closes the run, whatever ended
	// it.
	StopReason string
}

// checkpoint hands the newest transcript to Config.OnCheckpoint.
//
// It runs after every completed step, after every governed prune or compact,
// and once when the run ends, so the host always holds a transcript it can
// resume from. The hook runs outside the session lock, so it may call back into
// the session, and with a context that ignores cancellation: the checkpoint of
// a cancelled or failed run is exactly the one that has to be delivered.
func (s *Session) checkpoint(ctx context.Context, stopReason string) {
	hook := s.cfg.OnCheckpoint
	if hook == nil {
		return
	}

	s.mu.Lock()
	snapshot := TranscriptCheckpoint{
		Messages:      copyMessages(s.messages),
		Steps:         s.counters.Steps,
		ModifiedFiles: append([]string(nil), s.modifiedOrder...),
		StopReason:    stopReason,
	}
	s.mu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	hook(context.WithoutCancel(ctx), snapshot)
}
