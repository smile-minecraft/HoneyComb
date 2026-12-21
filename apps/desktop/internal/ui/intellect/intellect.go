// Package intellect holds the desktop guard rails of the Intellect UI.
//
// honeycombd evaluates its rules every few seconds and publishes the findings
// that survive as protocol.IntellectDirective values on the gateway event
// stream. The daemon only grades how loudly a finding would like to speak:
// tier 0 is ambient, tier 1 is a suggestion and tier 2 asks to move a surface.
// This controller is the window's only arbiter of what such a grade may
// become. Every surface of the window asks it first: which single suggestion
// the window carries, which ambient hint a target area shows, and whether an
// automatic follow may move a pane.
//
// Five guard rails live here and nowhere else:
//
//   - Focus and input: after the user focused an editor, a terminal, a text
//     input or a form, or typed in one, nothing is louder than a tier 0 hint
//     for FocusCooldown, and nothing moves.
//   - Pin lock: an automatic follow never leaves a surface the user pinned.
//     The pin refuses the follow instead of queuing it.
//   - Debounce and pacing: a finding has to hold its standing for Debounce
//     before the window shows it, so a rule that flaps never paints a second
//     suggestion, and two automatic follows are at least MinFollowInterval
//     apart.
//   - One slot: the whole window carries at most one tier 1 suggestion, the
//     highest priority finding wins it, and a loser waits instead of stacking
//     a second strip.
//   - Memory: ignoring a finding remembers its dedupe key, so the same
//     observation never returns until the daemon names a new one, and one
//     switch silences every Intellect surface at once.
//
// The package is pure Go like ui/rail, ui/sidebar and ui/deck: it performs no
// I/O, imports no UI toolkit, is owned by the UI goroutine and is not safe for
// concurrent use. The clock is injected, so every guard rail is covered by a
// deterministic test instead of a real second passing.
package intellect

import (
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Guard durations. The tests drive them through the injected clock rather than
// by shortening them, so what they cover is what the window ships.
const (
	// FocusCooldown is how long the user's focus or typing protects the window
	// from anything louder than a tier 0 hint.
	FocusCooldown = 15 * time.Second
	// Debounce is how long a finding has to hold its standing before the
	// window shows it.
	Debounce = 500 * time.Millisecond
	// MinFollowInterval is the shortest gap between two automatic follows.
	MinFollowInterval = 30 * time.Second
)

// FocusKind names the guarded surface that took the keyboard focus or received
// input. The window reports it to the controller, which is the only place that
// decides what such a gesture protects.
type FocusKind string

const (
	// FocusNone means no guarded surface holds focus.
	FocusNone FocusKind = ""
	// FocusEditor means the deck editor or diff surface took focus.
	FocusEditor FocusKind = "editor"
	// FocusTerminal means the deck terminal took focus.
	FocusTerminal FocusKind = "terminal"
	// FocusTextInput means a text input, such as the composer or a search
	// field, received input.
	FocusTextInput FocusKind = "text_input"
	// FocusForm means a form field received input.
	FocusForm FocusKind = "form"
)

// IsValid reports whether k is one of the guarded surfaces.
func (k FocusKind) IsValid() bool {
	switch k {
	case FocusEditor, FocusTerminal, FocusTextInput, FocusForm:
		return true
	default:
		return false
	}
}

// Follow is the automatic follow the controller hands the window: the finding
// that asked for it and the surface area it addresses. It is an instruction to
// bring that area into view, never an instruction to decide for the user.
type Follow struct {
	Directive protocol.IntellectDirective
	Area      protocol.IntellectTargetArea
}

// Controller is the window's single Intellect arbiter. It is owned by the UI
// goroutine: the window hands it the directives the daemon published and the
// gestures the user made, and paints what it answers.
type Controller struct {
	now func() time.Time

	autoFollow bool
	muted      bool
	pinned     bool

	focus     FocusKind
	lastInput time.Time

	// active holds the findings that have not expired, keyed by dedupe key,
	// arrival keeps the order their keys were first offered in and arrived
	// when each of them appeared, which is what the debounce measures.
	active  map[string]protocol.IntellectDirective
	arrival map[string]int
	arrived map[string]time.Time
	nextSeq int

	// dismissed remembers the observations the user ignored.
	dismissed map[string]time.Time

	// slotKey names the finding the single suggestion slot holds and slotSince
	// when it entered the slot.
	slotKey   string
	slotSince time.Time

	// lastFollow is the instant of the last automatic follow and followed the
	// keys that already had one.
	lastFollow time.Time
	followed   map[string]bool
}

// New builds an empty controller on clock. A nil clock reads the wall clock;
// the window and the tests inject their own, so every guard is deterministic.
func New(clock func() time.Time) *Controller {
	if clock == nil {
		clock = time.Now
	}
	return &Controller{
		now:       clock,
		active:    make(map[string]protocol.IntellectDirective),
		arrival:   make(map[string]int),
		arrived:   make(map[string]time.Time),
		dismissed: make(map[string]time.Time),
		followed:  make(map[string]bool),
	}
}

// AutoFollow reports whether an automatic follow may move a surface. It is off
// until the user turns it on: the window never moves on its own initiative.
func (c *Controller) AutoFollow() bool { return c.autoFollow }

// SetAutoFollow turns the automatic follow on or off and reports the new
// state. Turning it off stops follows only: the suggestion slot keeps working.
func (c *Controller) SetAutoFollow(on bool) bool {
	c.autoFollow = on
	return c.autoFollow
}

// ToggleAutoFollow flips the switch and reports the new state.
func (c *Controller) ToggleAutoFollow() bool { return c.SetAutoFollow(!c.autoFollow) }

// Muted reports whether the user silenced every Intellect surface.
func (c *Controller) Muted() bool { return c.muted }

// SetMuted silences or unsilences every Intellect surface and reports the new
// state. Silencing drops the suggestion the window carries and releases the
// pending winner right away; unsilencing lets the next evaluation show them.
func (c *Controller) SetMuted(muted bool) bool {
	c.muted = muted
	if muted {
		c.reset()
	}
	return c.muted
}

// ToggleMuted flips the one-click mute and reports the new state.
func (c *Controller) ToggleMuted() bool { return c.SetMuted(!c.muted) }

// SetPinned records whether the window holds a surface the user pinned. A pin
// lock refuses every automatic follow and leaves the suggestion slot alone.
func (c *Controller) SetPinned(pinned bool) bool {
	c.pinned = pinned
	return c.pinned
}

// Pinned reports the pin lock.
func (c *Controller) Pinned() bool { return c.pinned }

// NotifyInput records that the user focused or typed in a guarded surface. It
// opens a full FocusCooldown window from now.
func (c *Controller) NotifyInput(kind FocusKind) {
	if !kind.IsValid() {
		return
	}
	c.focus = kind
	c.lastInput = c.now()
}

// NotifyIdle records that the user left the guarded surface. The cool down the
// last input opened still runs out in full, so leaving an editor does not cut
// the protection short.
func (c *Controller) NotifyIdle() { c.focus = FocusNone }

// Focus reports the guarded surface that took focus last.
func (c *Controller) Focus() FocusKind { return c.focus }

// Cooling reports whether the focus and input cool down currently protects the
// window.
func (c *Controller) Cooling() bool { return c.coolingAt(c.now()) }

// CoolingUntil reports when the running cool down ends, and the zero time
// while the window is not protected.
func (c *Controller) CoolingUntil() time.Time {
	if c.lastInput.IsZero() {
		return time.Time{}
	}
	until := c.lastInput.Add(FocusCooldown)
	if !c.now().Before(until) {
		return time.Time{}
	}
	return until
}

// CoolingKind reports the guarded surface whose focus opened the running cool
// down, and FocusNone while the window is not protected.
func (c *Controller) CoolingKind() FocusKind {
	if !c.Cooling() {
		return FocusNone
	}
	return c.focus
}

// coolingAt reports whether now is still inside the protection the last input
// opened.
func (c *Controller) coolingAt(now time.Time) bool {
	if c.lastInput.IsZero() {
		return false
	}
	return now.Before(c.lastInput.Add(FocusCooldown))
}

// Offer records one directive the daemon published. It reports whether the
// controller took it: a directive that does not validate, whose lifetime is
// already over, or whose dedupe key the user ignored is refused, so a stale
// replay never resurrects an ignored finding.
func (c *Controller) Offer(d protocol.IntellectDirective) bool {
	if err := d.Validate(); err != nil {
		return false
	}
	now := c.now()
	// Retire what has already expired before taking anything new, so a finding
	// the daemon re-issues under a key that timed out arrives as a new arrival
	// and earns its debounce again instead of inheriting the standing of the
	// observation that is gone.
	c.sweep()
	if !d.ExpiresAt.After(now) {
		return false
	}
	if _, ignored := c.dismissed[d.DedupeKey]; ignored {
		return false
	}
	// A finding offered again under the same dedupe key is the same
	// observation the daemon re-evaluated: it keeps its arrival, so appearing
	// again never restarts the debounce.
	if _, known := c.active[d.DedupeKey]; !known {
		c.arrival[d.DedupeKey] = c.nextSeq
		c.arrived[d.DedupeKey] = now
		c.nextSeq++
	}
	c.active[d.DedupeKey] = d
	return true
}

// Dismiss remembers that the user ignored the observation key names, so the
// window never shows it again: the daemon has to name a new observation with a
// new key before the window speaks of it again. It reports false when the key
// is empty or was already ignored.
func (c *Controller) Dismiss(dedupeKey string) bool {
	if dedupeKey == "" {
		return false
	}
	if _, ignored := c.dismissed[dedupeKey]; ignored {
		return false
	}
	c.dismissed[dedupeKey] = c.now()
	c.forget(dedupeKey)
	return true
}

// DismissSlot ignores the finding the suggestion slot shows, which is what the
// ignore button of the suggestion strip does, and reports the key it ignored.
func (c *Controller) DismissSlot() (string, bool) {
	c.sweep()
	if c.slotKey == "" {
		return "", false
	}
	key := c.slotKey
	if !c.Dismiss(key) {
		return "", false
	}
	return key, true
}

// Dismissed reports whether the user ignored the observation key names.
func (c *Controller) Dismissed(dedupeKey string) bool {
	_, ignored := c.dismissed[dedupeKey]
	return ignored
}

// Suggestion returns the finding the single window-wide suggestion slot shows.
// It reports false while the slot is empty, the window is muted, or the focus
// and input cool down holds the slot back.
func (c *Controller) Suggestion() (protocol.IntellectDirective, bool) {
	c.sweep()
	if c.muted || c.slotKey == "" {
		return protocol.IntellectDirective{}, false
	}
	if c.coolingAt(c.now()) {
		return protocol.IntellectDirective{}, false
	}
	d, ok := c.active[c.slotKey]
	if !ok {
		return protocol.IntellectDirective{}, false
	}
	return d, true
}

// SuggestionSince reports when the finding in the suggestion slot entered it,
// and the zero time while the slot is empty.
func (c *Controller) SuggestionSince() time.Time {
	c.sweep()
	if c.slotKey == "" {
		return time.Time{}
	}
	return c.slotSince
}

// Active returns the findings that have not expired and were not ignored, in
// the order the controller ranks them: the highest priority first.
func (c *Controller) Active() []protocol.IntellectDirective { return c.ranked() }

// forget drops one key from the active set and from the slot it may hold.
func (c *Controller) forget(dedupeKey string) {
	delete(c.active, dedupeKey)
	delete(c.arrival, dedupeKey)
	delete(c.arrived, dedupeKey)
	if c.slotKey == dedupeKey {
		c.slotKey, c.slotSince = "", time.Time{}
	}
}

// reset empties the suggestion slot.
func (c *Controller) reset() { c.slotKey, c.slotSince = "", time.Time{} }

// arrivedAt reports when key appeared, falling back to now for a finding the
// controller did not record.
func (c *Controller) arrivedAt(dedupeKey string, now time.Time) time.Time {
	if at, ok := c.arrived[dedupeKey]; ok {
		return at
	}
	return now
}

// sweep retires the findings whose lifetime is over.
func (c *Controller) sweep() {
	now := c.now()
	for key, d := range c.active {
		if !d.ExpiresAt.After(now) {
			c.forget(key)
		}
	}
}
