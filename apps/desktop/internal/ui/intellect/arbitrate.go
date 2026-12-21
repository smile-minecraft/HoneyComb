package intellect

import (
	"sort"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Evaluate advances the controller to the clock's now. It retires the findings
// whose lifetime is over, re-arbitrates the single suggestion slot of the
// window and proposes the automatic follow the window has to apply, if one is
// due.
//
// A finding may enter the slot only once it has been active for Debounce, so a
// rule that flaps, or a daemon that republishes one observation, never paints a
// second suggestion under the user. Evaluate is idempotent at one instant, so
// the window may call it after every gesture, every event and every timer
// wake-up: only the transitions the guard rails allow change anything.
//
// A follow is only a proposal. The controller records it through ConfirmFollow
// once the window reports that it really moved the pane the finding addresses,
// so a finding the desktop has no surface for is proposed again on the next
// evaluation instead of spending the follow interval for nothing.
func (c *Controller) Evaluate() (Follow, bool) {
	now := c.now()
	c.sweep()
	if c.muted {
		c.reset()
		return Follow{}, false
	}
	if c.coolingAt(now) {
		// The user is focused or typing: nothing may interrupt, so no finding
		// takes the slot and nothing moves. Every active finding falls back to
		// the ambient hint of its target area.
		c.reset()
		return Follow{}, false
	}
	winner, ok := c.candidate()
	if !ok {
		c.reset()
		return Follow{}, false
	}
	if c.slotKey != winner.DedupeKey {
		if now.Sub(c.arrivedAt(winner.DedupeKey, now)) < Debounce {
			return Follow{}, false
		}
		c.slotKey, c.slotSince = winner.DedupeKey, now
	}
	if winner.Tier != protocol.IntellectTierInterrupt {
		return Follow{}, false
	}
	if !c.followPermitted(now, winner.DedupeKey) {
		return Follow{}, false
	}
	return Follow{Directive: winner, Area: winner.TargetArea}, true
}

// ConfirmFollow records that the window applied the automatic follow for the
// finding dedupeKey names, and reports whether it recorded a new one. It is the
// only place the pacing and the one follow per finding memory move: a proposal
// the window refused to apply leaves the interval untouched and the finding
// due. A key that is empty, no longer active or already followed is refused.
func (c *Controller) ConfirmFollow(dedupeKey string) bool {
	if dedupeKey == "" {
		return false
	}
	if _, ok := c.active[dedupeKey]; !ok {
		return false
	}
	if c.followed[dedupeKey] {
		return false
	}
	c.lastFollow = c.now()
	c.followed[dedupeKey] = true
	return true
}

// Hint returns the ambient tier 0 hint of one target area. A hint is quieter
// than the suggestion slot: it never shifts the layout and never interrupts. A
// tier 1 or tier 2 finding the focus cool down holds back becomes the hint of
// its area, so the area keeps a quiet marker instead of going silent.
func (c *Controller) Hint(area protocol.IntellectTargetArea) (protocol.IntellectDirective, bool) {
	c.sweep()
	if c.muted || !area.IsValid() {
		return protocol.IntellectDirective{}, false
	}
	cooling := c.coolingAt(c.now())
	for _, d := range c.ranked() {
		if d.TargetArea != area {
			continue
		}
		if d.Tier == protocol.IntellectTierHint || cooling {
			return d, true
		}
	}
	return protocol.IntellectDirective{}, false
}

// Hints returns the hint of every target area that has one, in the order the
// areas are defined in the protocol.
func (c *Controller) Hints() []protocol.IntellectDirective {
	areas := protocol.IntellectTargetAreaValues()
	out := make([]protocol.IntellectDirective, 0, len(areas))
	for _, area := range areas {
		if d, ok := c.Hint(area); ok {
			out = append(out, d)
		}
	}
	return out
}

// NextDeadline reports the next instant at which the controller's state
// changes without anyone touching the window: a debounce that runs out, a
// finding that expires, a cool down that ends or a follow interval that
// elapses. The window arms a timer for it so the guards run out on time. The
// zero time means nothing is scheduled.
func (c *Controller) NextDeadline() time.Time {
	now := c.now()
	var next time.Time
	consider := func(at time.Time) {
		if at.IsZero() || !at.After(now) {
			return
		}
		if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	if c.muted {
		return time.Time{}
	}
	for _, d := range c.active {
		consider(d.ExpiresAt)
	}
	if c.coolingAt(now) {
		consider(c.lastInput.Add(FocusCooldown))
	} else if winner, ok := c.candidate(); ok && c.slotKey != winner.DedupeKey {
		consider(c.arrivedAt(winner.DedupeKey, now).Add(Debounce))
	}
	if c.autoFollow && !c.pinned && !c.lastFollow.IsZero() {
		if winner, ok := c.candidate(); ok && winner.Tier == protocol.IntellectTierInterrupt && !c.followed[winner.DedupeKey] {
			consider(c.lastFollow.Add(MinFollowInterval))
		}
	}
	return next
}

// candidate returns the finding that wins the single suggestion slot: the
// highest ranked active finding loud enough to ask for one.
func (c *Controller) candidate() (protocol.IntellectDirective, bool) {
	for _, d := range c.ranked() {
		if d.Tier >= protocol.IntellectTierSuggestion {
			return d, true
		}
	}
	return protocol.IntellectDirective{}, false
}

// ranked returns the active findings in the order the window arbitrates them:
// the highest priority first, then the loudest tier, then the finding that was
// offered first, so two findings of one rank take turns deterministically
// instead of flickering.
func (c *Controller) ranked() []protocol.IntellectDirective {
	c.sweep()
	out := make([]protocol.IntellectDirective, 0, len(c.active))
	for _, d := range c.active {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Priority != b.Priority {
			return priorityRank(a.Priority) > priorityRank(b.Priority)
		}
		if a.Tier != b.Tier {
			return a.Tier > b.Tier
		}
		return c.arrival[a.DedupeKey] < c.arrival[b.DedupeKey]
	})
	return out
}

// priorityRank orders the protocol priorities from loudest to quietest.
func priorityRank(p protocol.Priority) int {
	switch p {
	case protocol.PriorityUrgent:
		return 3
	case protocol.PriorityHigh:
		return 2
	case protocol.PriorityNormal:
		return 1
	case protocol.PriorityLow:
		return 0
	default:
		return -1
	}
}

// followPermitted reports whether an automatic follow may move a surface right
// now for the finding key names.
func (c *Controller) followPermitted(now time.Time, dedupeKey string) bool {
	if !c.autoFollow || c.pinned || c.muted {
		return false
	}
	if c.followed[dedupeKey] {
		return false
	}
	if !c.lastFollow.IsZero() && now.Before(c.lastFollow.Add(MinFollowInterval)) {
		return false
	}
	return true
}
