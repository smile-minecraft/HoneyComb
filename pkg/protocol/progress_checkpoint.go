package protocol

import (
	"fmt"
	"strings"
	"time"
)

// MaxProgressActivityChars bounds the activity line of a checkpoint, so a
// checkpoint stays what it is meant to be: one line a person reads at a glance
// while the run works.
const MaxProgressActivityChars = 160

// ProgressCheckpoint is the one-line progress report a dispatched run appends
// while it works. A run posts it without waiting for a turn to end, and every
// reader - the plan view, the phone and the CLI - renders the same single line
// from it, so the progress of a run is one small record instead of a stream of
// text.
type ProgressCheckpoint struct {
	// ID is the identifier of this checkpoint.
	ID string `json:"id"`
	// DispatchID is the dispatch the checkpoint reports on.
	DispatchID string `json:"dispatchId"`
	// WorkID is the work item of the dispatch, so a reader of a plan can group
	// checkpoints without looking the dispatch up.
	WorkID string `json:"workId,omitempty"`
	// Sequence orders the checkpoints of one dispatch. It grows by one per
	// checkpoint and is what a reader uses to drop a line that arrived late.
	Sequence int64 `json:"sequence"`
	// Phase is the orchestration phase the run is in when it posts.
	Phase OrchestrationPhase `json:"phase"`
	// Percent is how far the run believes it is, from 0 to 100.
	Percent float64 `json:"percent"`
	// Activity is the one line about what the run is doing right now.
	Activity string `json:"activity"`
	// At is when the checkpoint was appended.
	At time.Time `json:"at"`
}

// Validate returns a *ValidationError describing every invalid checkpoint field.
func (c ProgressCheckpoint) Validate() error {
	var v ValidationError
	requireField(&v, "id", c.ID)
	requireField(&v, "dispatchId", c.DispatchID)
	requirePositive(&v, "sequence", c.Sequence)
	v.absorb("phase", c.Phase.Validate())
	requireRange(&v, "percent", c.Percent, 0, 100)
	activity := strings.TrimSpace(c.Activity)
	if activity == "" {
		v.add("activity", "is required")
	}
	if strings.ContainsAny(c.Activity, "\r\n") {
		v.add("activity", "must be a single line: a checkpoint carries one line, not a block of text")
	}
	for _, r := range c.Activity {
		if r < 0x20 && r != '	' {
			v.add("activity", "must not contain control characters")
			break
		}
	}
	if len([]rune(c.Activity)) > MaxProgressActivityChars {
		v.add("activity", fmt.Sprintf("must be at most %d characters", MaxProgressActivityChars))
	}
	requireTime(&v, "at", c.At)
	return v.err()
}

// Line renders the checkpoint as the single line every reader shows: the
// dispatch and its sequence, the percentage, the phase and the activity. The
// rendering is stable so a CLI, a desktop view and a phone list show the same
// text for the same checkpoint.
func (c ProgressCheckpoint) Line() string {
	activity := strings.Join(strings.Fields(strings.ReplaceAll(c.Activity, "\r", " ")), " ")
	line := fmt.Sprintf("%s #%d %.0f%%", strings.TrimSpace(c.DispatchID), c.Sequence, c.Percent)
	if phase := strings.TrimSpace(string(c.Phase)); phase != "" {
		line += " " + phase
	}
	if activity != "" {
		line += ": " + activity
	}
	return line
}

// NextProgressCheckpoint builds the next checkpoint of one dispatch from the
// previous one: the identifier is derived from the dispatch and the sequence,
// and the sequence is the previous sequence plus one. A nil previous opens the
// first checkpoint. The caller still has to set the phase, the percentage, the
// activity and the time, and Validate the result.
func NextProgressCheckpoint(previous *ProgressCheckpoint, dispatchID, workID string, at time.Time) ProgressCheckpoint {
	next := ProgressCheckpoint{
		DispatchID: strings.TrimSpace(dispatchID),
		WorkID:     strings.TrimSpace(workID),
		Sequence:   1,
		At:         at,
	}
	if previous != nil {
		next.Sequence = previous.Sequence + 1
		if next.WorkID == "" {
			next.WorkID = previous.WorkID
		}
	}
	next.ID = fmt.Sprintf("%s#%d", next.DispatchID, next.Sequence)
	return next
}
