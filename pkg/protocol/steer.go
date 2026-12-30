package protocol

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// SteerDeliveryMode says how a steering message reaches an agent session that
// is already running. A user types into a session while the agent works, so the
// control plane has to state whether the text rides along with the live turn,
// waits for the next turn, or cancels the turn and starts over.
type SteerDeliveryMode string

const (
	// SteerDeliveryInFlight injects the text into the run that is executing now
	// without ending the turn, so the agent picks it up mid-flight.
	SteerDeliveryInFlight SteerDeliveryMode = "in_flight"
	// SteerDeliveryQueued holds the text until the running turn reaches a safe
	// boundary, so nothing that is already executing is disturbed.
	SteerDeliveryQueued SteerDeliveryMode = "queued"
	// SteerDeliveryInterruptAndResume cancels the running turn and resumes the
	// session with the new text as its instruction.
	SteerDeliveryInterruptAndResume SteerDeliveryMode = "interrupt_and_resume"
)

// Steering defaults and limits.
const (
	// DefaultSteerDeliveryMode keeps a steering message from interrupting a
	// running turn unless the sender explicitly asks for it.
	DefaultSteerDeliveryMode = SteerDeliveryQueued
	// MaxSteerTextBytes is the largest accepted steering message (4 KiB).
	MaxSteerTextBytes = 4 * 1024
)

var steerDeliveryModes = newEnumSet("mode",
	SteerDeliveryInFlight, SteerDeliveryQueued, SteerDeliveryInterruptAndResume)

// SteerDeliveryModeValues returns every defined steering delivery mode.
func SteerDeliveryModeValues() []SteerDeliveryMode { return steerDeliveryModes.Values() }

// IsValid reports whether m is a defined steering delivery mode.
func (m SteerDeliveryMode) IsValid() bool { return steerDeliveryModes.IsValid(m) }

// Validate returns a *ValidationError when m is not a defined delivery mode.
func (m SteerDeliveryMode) Validate() error { return steerDeliveryModes.Validate(m) }

// RequiresRunningRun reports whether the mode acts on a run that is executing
// right now and therefore has to name it. Queued delivery waits for the next
// run of the session and needs no run id.
func (m SteerDeliveryMode) RequiresRunningRun() bool {
	return m == SteerDeliveryInFlight || m == SteerDeliveryInterruptAndResume
}

// SteerRequest is the control plane request that steers a live agent session
// while it works. SessionID names the session, Text carries the instruction,
// and Mode says how it must be delivered.
//
// RunID pins the run the message must reach. It is required for the two modes
// that touch a running turn, in_flight and interrupt_and_resume, and may be left
// empty for queued delivery, which simply waits for the next run.
//
// An omitted Mode means DefaultSteerDeliveryMode, so a value decoded from JSON
// keeps the default for the key it omitted. An unknown mode is left for Validate
// to report instead of being silently repaired.
type SteerRequest struct {
	// SessionID is the session that receives the steering text.
	SessionID string `json:"sessionId"`
	// RunID is the run the text must reach. Empty means the session's next run.
	RunID string `json:"runId,omitempty"`
	// Text is the steering instruction written by the user.
	Text string `json:"text"`
	// Mode is how the text is delivered. Empty means DefaultSteerDeliveryMode.
	Mode SteerDeliveryMode `json:"mode,omitempty"`
}

// Normalize returns a copy of r with its identifiers trimmed and its delivery
// mode resolved, so an omitted mode becomes DefaultSteerDeliveryMode. The text
// itself is left exactly as written because it is user content. An unknown mode
// is left untouched for Validate to report.
func (r SteerRequest) Normalize() SteerRequest {
	r.SessionID = strings.TrimSpace(r.SessionID)
	r.RunID = strings.TrimSpace(r.RunID)
	if r.Mode == "" {
		r.Mode = DefaultSteerDeliveryMode
	}
	return r
}

// Validate returns a *ValidationError describing every invalid steering request.
// The request is validated in its normalized form, so an omitted mode is accepted
// as its default. A missing session, a missing or oversized text, an unknown mode
// and a mode that acts on a running turn without naming its run are rejected.
func (r SteerRequest) Validate() error {
	var v ValidationError
	n := r.Normalize()

	requireField(&v, "sessionId", n.SessionID)
	steerDeliveryModes.collect(&v, "mode", n.Mode)
	if n.Mode.RequiresRunningRun() && n.RunID == "" {
		v.add("runId", fmt.Sprintf("is required for mode %q", string(n.Mode)))
	}
	switch {
	case strings.TrimSpace(n.Text) == "":
		v.add("text", "is required")
	case !utf8.ValidString(n.Text):
		v.add("text", "must be valid UTF-8")
	case len(n.Text) > MaxSteerTextBytes:
		v.add("text", fmt.Sprintf("must be at most %d bytes (got %d)", MaxSteerTextBytes, len(n.Text)))
	}
	return v.err()
}

// SteerResult is what the control plane reports back after trying to steer a
// session: whether the message was accepted, how it arrived, and whether a
// running turn was interrupted for it. A rejected result explains itself in
// Reason.
//
// Unlike SteerRequest, Mode is never defaulted: a result must state the mode it
// actually used, because the caller has to know how the text arrived.
type SteerResult struct {
	// SessionID is the session the request addressed.
	SessionID string `json:"sessionId"`
	// RunID is the run the text reached, when one was addressed.
	RunID string `json:"runId,omitempty"`
	// Mode is the delivery mode that was used.
	Mode SteerDeliveryMode `json:"mode"`
	// Accepted reports whether the host took the message.
	Accepted bool `json:"accepted"`
	// Interrupted reports whether a running turn was canceled for the message.
	Interrupted bool `json:"interrupted,omitempty"`
	// Reason explains a rejection, or notes why the message was handled this way.
	Reason string `json:"reason,omitempty"`
	// AcceptedAt is when the host decided on the request.
	AcceptedAt time.Time `json:"acceptedAt"`
}

// Validate returns a *ValidationError describing every invalid steering result.
// A result must name its session, state a defined mode and carry the decision
// time. Interrupting is only consistent with interrupt_and_resume, a rejected
// result must say why, and an accepted delivery that acts on a running turn must
// name the run it reached.
func (r SteerResult) Validate() error {
	var v ValidationError

	requireField(&v, "sessionId", r.SessionID)
	steerDeliveryModes.collect(&v, "mode", r.Mode)
	requireTime(&v, "acceptedAt", r.AcceptedAt)
	if r.Interrupted && r.Mode != SteerDeliveryInterruptAndResume {
		v.add("interrupted", fmt.Sprintf("is only valid for mode %q",
			string(SteerDeliveryInterruptAndResume)))
	}
	if !r.Accepted && strings.TrimSpace(r.Reason) == "" {
		v.add("reason", "is required when the request is not accepted")
	}
	if r.Accepted && r.Mode.RequiresRunningRun() && strings.TrimSpace(r.RunID) == "" {
		v.add("runId", fmt.Sprintf("is required for an accepted %q delivery", string(r.Mode)))
	}
	return v.err()
}
