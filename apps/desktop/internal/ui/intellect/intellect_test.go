package intellect

import (
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testClock is the injected clock of every test below: the guard rails are
// measured in seconds and milliseconds, and no test waits for one.
type testClock struct{ at time.Time }

func newTestClock() *testClock {
	return &testClock{at: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
}

func (c *testClock) Now() time.Time          { return c.at }
func (c *testClock) advance(d time.Duration) { c.at = c.at.Add(d) }

// newDirective builds one valid directive and applies the mutations of the
// test, so each test spells out only what it is about.
func newDirective(clock *testClock, mutate func(*protocol.IntellectDirective)) protocol.IntellectDirective {
	d := protocol.IntellectDirective{
		ID:         "dir-1",
		ProjectID:  "proj-1",
		Tier:       protocol.IntellectTierSuggestion,
		RuleID:     "verify_failed",
		Priority:   protocol.PriorityNormal,
		TargetArea: protocol.IntellectAreaDeck,
		Action:     "deck.open_verify_output",
		Reason:     "Verification failed for the selected work item.",
		DedupeKey:  "verify_failed:work-1",
		ExpiresAt:  clock.Now().Add(2 * time.Minute),
	}
	if mutate != nil {
		mutate(&d)
	}
	return d
}

// offer evaluates nothing: it only records what the daemon published.
func offer(t *testing.T, c *Controller, d protocol.IntellectDirective) {
	t.Helper()
	if !c.Offer(d) {
		t.Fatalf("Offer(%s) refused a valid directive", d.DedupeKey)
	}
}

// TestSuggestionWaitsForTheDebounce covers the 500ms debounce: the finding is
// not shown before it held the slot for the whole debounce window.
func TestSuggestionWaitsForTheDebounce(t *testing.T) {
	clock := newTestClock()
	c := New(clock.Now)
	offer(t, c, newDirective(clock, nil))

	if _, ok := c.Evaluate(); ok {
		t.Fatal("Evaluate reported a follow for a tier 1 finding")
	}
	if _, ok := c.Suggestion(); ok {
		t.Fatal("suggestion appeared before the debounce ran out")
	}
	clock.advance(Debounce - time.Millisecond)
	c.Evaluate()
	if _, ok := c.Suggestion(); ok {
		t.Fatal("suggestion appeared 1ms before the debounce ran out")
	}
	clock.advance(time.Millisecond)
	c.Evaluate()
	shown, ok := c.Suggestion()
	if !ok {
		t.Fatal("suggestion did not appear after the debounce ran out")
	}
	if shown.DedupeKey != "verify_failed:work-1" {
		t.Fatalf("slot holds %q, want the offered key", shown.DedupeKey)
	}
}

// TestFocusCooldownDowngradesTheSuggestionToAHint covers the first guard rail:
// for 15 seconds after the user focused or typed in a guarded surface nothing
// is louder than a tier 0 hint.
func TestFocusCooldownDowngradesTheSuggestionToAHint(t *testing.T) {
	clock := newTestClock()
	c := New(clock.Now)
	offer(t, c, newDirective(clock, nil))
	clock.advance(Debounce)
	c.Evaluate()
	if _, ok := c.Suggestion(); !ok {
		t.Fatal("suggestion should be shown before the user focuses anything")
	}

	c.NotifyInput(FocusEditor)
	if _, ok := c.Evaluate(); ok {
		t.Fatal("Evaluate reported a follow while the focus cool down runs")
	}
	if _, ok := c.Suggestion(); ok {
		t.Fatal("suggestion stayed in the slot while the focus cool down runs")
	}
	hint, ok := c.Hint(protocol.IntellectAreaDeck)
	if !ok {
		t.Fatal("the downgraded finding lost its tier 0 hint")
	}
	if hint.DedupeKey != "verify_failed:work-1" {
		t.Fatalf("hint is %q, want the downgraded finding", hint.DedupeKey)
	}
	if got := c.CoolingKind(); got != FocusEditor {
		t.Fatalf("CoolingKind() = %q, want the editor", got)
	}

	clock.advance(FocusCooldown - time.Millisecond)
	c.Evaluate()
	if _, ok := c.Suggestion(); ok {
		t.Fatal("suggestion returned 1ms before the cool down ran out")
	}
	clock.advance(time.Millisecond)
	if c.Cooling() {
		t.Fatal("cool down is still running after 15s")
	}
	c.Evaluate()
	if _, ok := c.Suggestion(); !ok {
		t.Fatal("suggestion did not return after the debounce of the released slot")
	}
	if _, ok := c.Hint(protocol.IntellectAreaDeck); ok {
		t.Fatal("hint survived the cool down that created it")
	}
}

// TestEveryGuardedSurfaceCoolsTheWindow covers the shapes the window reports
// and the idle notification that must not cut the protection short.
func TestEveryGuardedSurfaceCoolsTheWindow(t *testing.T) {
	for _, kind := range []FocusKind{FocusEditor, FocusTerminal, FocusTextInput, FocusForm} {
		clock := newTestClock()
		c := New(clock.Now)
		c.NotifyInput(kind)
		if !c.Cooling() {
			t.Fatalf("%q did not start a cool down", kind)
		}
		if got := c.CoolingKind(); got != kind {
			t.Fatalf("CoolingKind() = %q, want %q", got, kind)
		}
		if want := clock.Now().Add(FocusCooldown); !c.CoolingUntil().Equal(want) {
			t.Fatalf("CoolingUntil() = %s, want %s", c.CoolingUntil(), want)
		}
		c.NotifyIdle()
		if !c.Cooling() {
			t.Fatalf("%q: NotifyIdle cut the cool down short", kind)
		}
		clock.advance(FocusCooldown)
		if c.Cooling() {
			t.Fatalf("%q: cool down outlived its window", kind)
		}
		if got := c.CoolingKind(); got != FocusNone {
			t.Fatalf("CoolingKind() = %q after the cool down, want none", got)
		}
	}
}

// TestFocusCooldownBlocksTheAutomaticFollow covers why the cool down exists: a
// tier 2 finding never moves a surface while the user types.
func TestFocusCooldownBlocksTheAutomaticFollow(t *testing.T) {
	clock := newTestClock()
	c := New(clock.Now)
	c.SetAutoFollow(true)
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.Tier = protocol.IntellectTierInterrupt
	}))

	c.NotifyInput(FocusTerminal)
	clock.advance(FocusCooldown - time.Millisecond)
	if _, ok := c.Evaluate(); ok {
		t.Fatal("automatic follow fired while the terminal had the focus")
	}
	clock.advance(time.Millisecond)
	follow, ok := c.Evaluate()
	if !ok {
		t.Fatal("automatic follow did not fire once the cool down ran out")
	}
	if follow.Area != protocol.IntellectAreaDeck {
		t.Fatalf("follow area = %q, want the deck", follow.Area)
	}
	if follow.Directive.DedupeKey != "verify_failed:work-1" {
		t.Fatalf("follow directive = %q, want the offered finding", follow.Directive.DedupeKey)
	}
}

// TestPinLockRefusesTheAutomaticFollow covers the second guard rail: a surface
// the user pinned is never left by an automatic follow.
func TestPinLockRefusesTheAutomaticFollow(t *testing.T) {
	clock := newTestClock()
	c := New(clock.Now)
	c.SetAutoFollow(true)
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.Tier = protocol.IntellectTierInterrupt
	}))
	c.SetPinned(true)

	clock.advance(Debounce)
	if _, ok := c.Evaluate(); ok {
		t.Fatal("automatic follow moved a pinned surface")
	}
	if _, ok := c.Suggestion(); !ok {
		t.Fatal("pin lock also dropped the suggestion the user may still click")
	}
	if !c.Pinned() {
		t.Fatal("pin lock was cleared by the evaluation")
	}

	c.SetPinned(false)
	if follow, ok := c.Evaluate(); !ok {
		t.Fatal("automatic follow stayed blocked after the pin was released")
	} else if follow.Directive.DedupeKey != "verify_failed:work-1" {
		t.Fatalf("follow directive = %q, want the offered finding", follow.Directive.DedupeKey)
	}
}

// TestAutomaticFollowStaysOffUntilTurnedOn covers the default of the switch:
// the window never moves on its own initiative.
func TestAutomaticFollowStaysOffUntilTurnedOn(t *testing.T) {
	clock := newTestClock()
	c := New(clock.Now)
	if c.AutoFollow() {
		t.Fatal("automatic follow is on by default")
	}
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.Tier = protocol.IntellectTierInterrupt
	}))
	clock.advance(Debounce)
	if _, ok := c.Evaluate(); ok {
		t.Fatal("automatic follow fired with the switch off")
	}
	shown, ok := c.Suggestion()
	if !ok {
		t.Fatal("the tier 2 finding lost its suggestion while the switch is off")
	}
	if shown.DedupeKey != "verify_failed:work-1" {
		t.Fatalf("suggestion = %q, want the offered finding", shown.DedupeKey)
	}

	if !c.ToggleAutoFollow() {
		t.Fatal("ToggleAutoFollow did not turn the switch on")
	}
	if _, ok := c.Evaluate(); !ok {
		t.Fatal("automatic follow did not fire once the switch was on")
	}
}

// TestAutomaticFollowIsPacedByTheInterval covers the 30s minimum interval
// between two automatic follows.
func TestAutomaticFollowIsPacedByTheInterval(t *testing.T) {
	clock := newTestClock()
	c := New(clock.Now)
	c.SetAutoFollow(true)
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.Tier = protocol.IntellectTierInterrupt
		d.DedupeKey = "verify_failed:work-1"
		d.ExpiresAt = clock.Now().Add(time.Second)
	}))
	clock.advance(Debounce)
	first, ok := c.Evaluate()
	if !ok {
		t.Fatal("the first automatic follow did not fire")
	}
	// The window applied the follow it was handed, so that is the instant the
	// interval is measured from.
	if !c.ConfirmFollow(first.Directive.DedupeKey) {
		t.Fatal("the follow the window applied was not recorded")
	}
	followedAt := clock.Now()

	clock.advance(500 * time.Millisecond)
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.ID = "dir-2"
		d.Tier = protocol.IntellectTierInterrupt
		d.DedupeKey = "verify_failed:work-2"
		d.ExpiresAt = clock.Now().Add(5 * time.Minute)
	}))
	clock.advance(Debounce)
	if _, ok := c.Evaluate(); ok {
		t.Fatal("the second automatic follow fired inside the 30s interval")
	}
	if shown, ok := c.Suggestion(); !ok || shown.DedupeKey != "verify_failed:work-2" {
		t.Fatal("the finding that cannot follow should still hold the suggestion slot")
	}
	due := followedAt.Add(MinFollowInterval)
	clock.advance(due.Sub(clock.Now()) - time.Millisecond)
	if follow, ok := c.Evaluate(); ok {
		t.Fatalf("the second automatic follow fired 1ms early: %s", follow.Directive.DedupeKey)
	}
	clock.advance(time.Millisecond)
	follow, ok := c.Evaluate()
	if !ok {
		t.Fatal("the second automatic follow did not fire once the interval ran out")
	}
	if follow.Directive.DedupeKey != "verify_failed:work-2" {
		t.Fatalf("follow directive = %q, want the second finding", follow.Directive.DedupeKey)
	}
	if spent := clock.Now().Sub(followedAt); spent < MinFollowInterval {
		t.Fatalf("two automatic follows were %s apart, want at least %s", spent, MinFollowInterval)
	}
}

// TestAutomaticFollowFiresOncePerFinding covers the follow memory: one finding
// asks the window to move once, not on every evaluation.
func TestAutomaticFollowFiresOncePerFinding(t *testing.T) {
	clock := newTestClock()
	c := New(clock.Now)
	c.SetAutoFollow(true)
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.Tier = protocol.IntellectTierInterrupt
		d.ExpiresAt = clock.Now().Add(10 * time.Minute)
	}))
	clock.advance(Debounce)
	first, ok := c.Evaluate()
	if !ok {
		t.Fatal("the first automatic follow did not fire")
	}
	if !c.ConfirmFollow(first.Directive.DedupeKey) {
		t.Fatal("the follow the window applied was not recorded")
	}
	clock.advance(MinFollowInterval)
	if follow, ok := c.Evaluate(); ok {
		t.Fatalf("the same finding asked for a second follow: %s", follow.Directive.DedupeKey)
	}
	if _, ok := c.Suggestion(); !ok {
		t.Fatal("the finding lost its suggestion after the follow")
	}
}

// TestSingleSlotKeepsTheHighestPriority covers the fourth guard rail: the
// window carries one suggestion, the highest priority finding wins it, and the
// loser takes over when the winner is gone.
func TestSingleSlotKeepsTheHighestPriority(t *testing.T) {
	clock := newTestClock()
	c := New(clock.Now)
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.DedupeKey = "disjoint_batch_ready:batch-1"
		d.RuleID = "disjoint_batch_ready"
		d.Priority = protocol.PriorityNormal
		d.TargetArea = protocol.IntellectAreaKanban
	}))
	clock.advance(Debounce)
	c.Evaluate()
	first, ok := c.Suggestion()
	if !ok || first.DedupeKey != "disjoint_batch_ready:batch-1" {
		t.Fatal("the first finding did not take the empty slot")
	}

	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.ID = "dir-urgent"
		d.DedupeKey = "human_gate_waiting:gate-1"
		d.RuleID = "human_gate_waiting"
		d.Priority = protocol.PriorityUrgent
		d.TargetArea = protocol.IntellectAreaNotifications
	}))
	c.Evaluate()
	if got, _ := c.Suggestion(); got.DedupeKey != "disjoint_batch_ready:batch-1" {
		t.Fatal("the slot swapped before the urgent finding held its debounce")
	}
	clock.advance(Debounce)
	c.Evaluate()
	winner, ok := c.Suggestion()
	if !ok || winner.DedupeKey != "human_gate_waiting:gate-1" {
		t.Fatalf("slot holds %q, want the urgent finding", winner.DedupeKey)
	}
	if active := c.Active(); len(active) != 2 || active[0].DedupeKey != "human_gate_waiting:gate-1" {
		t.Fatalf("Active() must rank the urgent finding first, got %d findings", len(active))
	}

	if key, ok := c.DismissSlot(); !ok || key != "human_gate_waiting:gate-1" {
		t.Fatalf("DismissSlot() = %q, %v, want the urgent finding", key, ok)
	}
	c.Evaluate()
	if got, ok := c.Suggestion(); !ok || got.DedupeKey != "disjoint_batch_ready:batch-1" {
		t.Fatal("the loser did not take the slot the dismissed finding released")
	}
}

// TestDismissRemembersTheKey covers the fifth guard rail: an ignored
// observation never returns, and only a new dedupe key speaks again.
func TestDismissRemembersTheKey(t *testing.T) {
	clock := newTestClock()
	c := New(clock.Now)
	d := newDirective(clock, nil)
	offer(t, c, d)
	clock.advance(Debounce)
	c.Evaluate()
	if !c.Dismiss("verify_failed:work-1") {
		t.Fatal("Dismiss refused an active key")
	}
	if !c.Dismissed("verify_failed:work-1") {
		t.Fatal("Dismissed did not remember the key")
	}
	if c.Dismiss("verify_failed:work-1") {
		t.Fatal("Dismiss reported a second dismissal of the same key")
	}
	if _, ok := c.Suggestion(); ok {
		t.Fatal("the dismissed finding stayed in the slot")
	}
	if c.Offer(d) {
		t.Fatal("Offer took back a dismissed dedupe key")
	}
	clock.advance(time.Hour)
	c.Evaluate()
	if _, ok := c.Suggestion(); ok {
		t.Fatal("the dismissed finding came back after an hour")
	}

	fresh := newDirective(clock, func(d *protocol.IntellectDirective) {
		d.ID = "dir-2"
		d.DedupeKey = "verify_failed:work-2"
		d.ExpiresAt = clock.Now().Add(time.Minute)
	})
	offer(t, c, fresh)
	clock.advance(Debounce)
	c.Evaluate()
	if got, ok := c.Suggestion(); !ok || got.DedupeKey != "verify_failed:work-2" {
		t.Fatal("a new dedupe key did not speak again")
	}
}

// TestMuteSilencesEverySurface covers the one-click mute: no suggestion, no
// hint and no automatic follow until the user unmutes.
func TestMuteSilencesEverySurface(t *testing.T) {
	clock := newTestClock()
	c := New(clock.Now)
	c.SetAutoFollow(true)
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.Tier = protocol.IntellectTierInterrupt
	}))
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.ID = "dir-hint"
		d.DedupeKey = "context_pressure:session-1"
		d.RuleID = "context_pressure"
		d.Tier = protocol.IntellectTierHint
		d.Priority = protocol.PriorityLow
		d.TargetArea = protocol.IntellectAreaUsage
	}))
	clock.advance(Debounce)
	// The window applied the follow the first finding asked for, so the
	// interval runs from here.
	first, ok := c.Evaluate()
	if !ok {
		t.Fatal("the first automatic follow did not fire")
	}
	if !c.ConfirmFollow(first.Directive.DedupeKey) {
		t.Fatal("the follow the window applied was not recorded")
	}
	followedAt := clock.Now()

	if !c.SetMuted(true) {
		t.Fatal("SetMuted(true) did not mute the controller")
	}
	if _, ok := c.Suggestion(); ok {
		t.Fatal("the suggestion survived the mute")
	}
	if _, ok := c.Hint(protocol.IntellectAreaUsage); ok {
		t.Fatal("an ambient hint survived the mute")
	}
	if hints := c.Hints(); len(hints) != 0 {
		t.Fatalf("Hints() = %d findings while muted, want none", len(hints))
	}
	if _, ok := c.Evaluate(); ok {
		t.Fatal("an automatic follow fired while muted")
	}
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.ID = "dir-3"
		d.DedupeKey = "verify_failed:work-3"
		d.Tier = protocol.IntellectTierInterrupt
		// Louder than the finding the window already followed, so this one is
		// the follow the mute held back and its pacing is what the test sees.
		d.Priority = protocol.PriorityUrgent
	}))
	clock.advance(Debounce)
	if _, ok := c.Evaluate(); ok {
		t.Fatal("a finding offered while muted fired an automatic follow")
	}

	if c.ToggleMuted() {
		t.Fatal("ToggleMuted did not unmute the controller")
	}
	clock.advance(Debounce)
	if _, ok := c.Evaluate(); ok {
		t.Fatal("the follow fired on the evaluation that unmuted")
	}
	clock.advance(Debounce)
	if _, ok := c.Suggestion(); !ok {
		t.Fatal("the suggestion did not return after the mute was lifted")
	}
	if _, ok := c.Hint(protocol.IntellectAreaUsage); !ok {
		t.Fatal("the ambient hint did not return after the mute was lifted")
	}

	// The unmute lifts the mute and nothing else: the finding that waited
	// under it still has to wait out the follow interval the follow applied
	// before the mute opened, and lands as soon as that interval is over.
	due := followedAt.Add(MinFollowInterval)
	clock.advance(due.Sub(clock.Now()) - time.Millisecond)
	if follow, ok := c.Evaluate(); ok {
		t.Fatalf("the follow landed 1ms before the interval ran out: %s", follow.Directive.DedupeKey)
	}
	clock.advance(time.Millisecond)
	follow, ok := c.Evaluate()
	if !ok {
		t.Fatal("the follow the mute withheld never landed after the interval ran out")
	}
	if follow.Directive.DedupeKey != "verify_failed:work-3" {
		t.Fatalf("follow directive = %q, want the finding that waited under the mute", follow.Directive.DedupeKey)
	}
}

// TestExpiredFindingsRetireThemselves covers the lifetime the daemon puts on
// every finding: the window never shows a finding that no longer applies.
func TestExpiredFindingsRetireThemselves(t *testing.T) {
	clock := newTestClock()
	c := New(clock.Now)
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.ExpiresAt = clock.Now().Add(2 * time.Second)
	}))
	clock.advance(Debounce)
	c.Evaluate()
	if _, ok := c.Suggestion(); !ok {
		t.Fatal("the finding did not enter the slot before it expired")
	}
	clock.advance(2 * time.Second)
	if _, ok := c.Suggestion(); ok {
		t.Fatal("an expired finding stayed in the slot")
	}
	if len(c.Active()) != 0 {
		t.Fatalf("Active() still holds %d expired findings", len(c.Active()))
	}
}

// TestHintIsOnePerTargetArea covers the ambient surface: one quiet hint per
// area, the highest priority one, and none for an area without a finding.
func TestHintIsOnePerTargetArea(t *testing.T) {
	clock := newTestClock()
	c := New(clock.Now)
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.ID = "dir-quiet"
		d.DedupeKey = "disjoint_batch_ready:batch-1"
		d.RuleID = "disjoint_batch_ready"
		d.Tier = protocol.IntellectTierHint
		d.Priority = protocol.PriorityLow
		d.TargetArea = protocol.IntellectAreaKanban
	}))
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.ID = "dir-loud"
		d.DedupeKey = "disjoint_batch_ready:batch-2"
		d.RuleID = "disjoint_batch_ready"
		d.Tier = protocol.IntellectTierHint
		d.Priority = protocol.PriorityHigh
		d.TargetArea = protocol.IntellectAreaKanban
	}))
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.ID = "dir-usage"
		d.DedupeKey = "context_pressure:session-1"
		d.RuleID = "context_pressure"
		d.Tier = protocol.IntellectTierHint
		d.TargetArea = protocol.IntellectAreaUsage
	}))

	hint, ok := c.Hint(protocol.IntellectAreaKanban)
	if !ok {
		t.Fatal("the kanban area has no hint")
	}
	if hint.DedupeKey != "disjoint_batch_ready:batch-2" {
		t.Fatalf("kanban hint = %q, want the high priority finding", hint.DedupeKey)
	}
	if hints := c.Hints(); len(hints) != 2 {
		t.Fatalf("Hints() = %d hints, want one per area", len(hints))
	}
	if _, ok := c.Hint(protocol.IntellectAreaHexMap); ok {
		t.Fatal("an area without a finding reported a hint")
	}
	if _, ok := c.Hint(protocol.IntellectTargetArea("nowhere")); ok {
		t.Fatal("an undefined area reported a hint")
	}
}

// TestNextDeadlineWakesTheWindow covers the timer the window arms: the
// controller names every instant its state changes on its own.
func TestNextDeadlineWakesTheWindow(t *testing.T) {
	clock := newTestClock()
	c := New(clock.Now)
	if !c.NextDeadline().IsZero() {
		t.Fatal("an empty controller scheduled a wake-up")
	}
	expires := clock.Now().Add(time.Minute)
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.ExpiresAt = expires
	}))
	c.Evaluate()
	if want := clock.Now().Add(Debounce); !c.NextDeadline().Equal(want) {
		t.Fatalf("NextDeadline() = %s, want the debounce deadline %s", c.NextDeadline(), want)
	}

	clock.advance(Debounce)
	c.Evaluate()
	c.NotifyInput(FocusForm)
	if want := clock.Now().Add(FocusCooldown); !c.NextDeadline().Equal(want) {
		t.Fatalf("NextDeadline() = %s, want the cool down deadline %s", c.NextDeadline(), want)
	}

	clock.advance(FocusCooldown)
	if got := c.NextDeadline(); !got.Equal(expires) {
		t.Fatalf("NextDeadline() = %s, want the expiry of the finding %s", got, expires)
	}

	c.SetMuted(true)
	if !c.NextDeadline().IsZero() {
		t.Fatal("a muted controller scheduled a wake-up")
	}
}

// TestNextDeadlineNamesTheFollowInterval covers the wake-up between two
// automatic follows: the finding that could not follow is due when the
// interval runs out.
func TestNextDeadlineNamesTheFollowInterval(t *testing.T) {
	clock := newTestClock()
	c := New(clock.Now)
	c.SetAutoFollow(true)
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.Tier = protocol.IntellectTierInterrupt
		d.ExpiresAt = clock.Now().Add(10 * time.Second)
	}))
	clock.advance(Debounce)
	first, ok := c.Evaluate()
	if !ok {
		t.Fatal("the first automatic follow did not fire")
	}
	if !c.ConfirmFollow(first.Directive.DedupeKey) {
		t.Fatal("the follow the window applied was not recorded")
	}
	followedAt := clock.Now()
	c.Dismiss("verify_failed:work-1")
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.ID = "dir-2"
		d.DedupeKey = "verify_failed:work-2"
		d.Tier = protocol.IntellectTierInterrupt
		d.ExpiresAt = clock.Now().Add(10 * time.Minute)
	}))
	clock.advance(Debounce)
	if _, ok := c.Evaluate(); ok {
		t.Fatal("the second automatic follow fired inside the interval")
	}
	if want := followedAt.Add(MinFollowInterval); !c.NextDeadline().Equal(want) {
		t.Fatalf("NextDeadline() = %s, want the end of the follow interval %s", c.NextDeadline(), want)
	}
}

// TestOfferRefusesInvalidAndStaleDirectives covers the front door: what the
// controller will not take never reaches a surface.
func TestOfferRefusesInvalidAndStaleDirectives(t *testing.T) {
	clock := newTestClock()
	c := New(clock.Now)
	if c.Offer(newDirective(clock, func(d *protocol.IntellectDirective) { d.Reason = "" })) {
		t.Fatal("Offer took a directive without a reason")
	}
	if c.Offer(newDirective(clock, func(d *protocol.IntellectDirective) { d.DedupeKey = "" })) {
		t.Fatal("Offer took a directive without a dedupe key")
	}
	if c.Offer(newDirective(clock, func(d *protocol.IntellectDirective) {
		d.ExpiresAt = clock.Now()
	})) {
		t.Fatal("Offer took a directive whose lifetime is over")
	}
	first := newDirective(clock, nil)
	offer(t, c, first)
	clock.advance(3 * time.Minute)
	if c.Offer(first) {
		t.Fatal("Offer took back a directive whose lifetime is over")
	}
	if !c.Offer(newDirective(clock, nil)) {
		t.Fatal("Offer refused the fresh re-publish of an expired finding")
	}
}

// TestEvaluateIsIdempotentAtOneInstant covers the window calling the
// controller after every gesture: repeated evaluations at one instant neither
// show a finding early nor move a surface twice.
func TestEvaluateIsIdempotentAtOneInstant(t *testing.T) {
	clock := newTestClock()
	c := New(clock.Now)
	c.SetAutoFollow(true)
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.Tier = protocol.IntellectTierInterrupt
	}))
	follows := 0
	for i := 0; i < 50; i++ {
		if _, ok := c.Evaluate(); ok {
			follows++
		}
	}
	if follows != 0 {
		t.Fatalf("Evaluate reported %d follows inside the debounce", follows)
	}
	clock.advance(Debounce)
	for i := 0; i < 50; i++ {
		// The window applies every follow it is handed at once, so a second
		// proposal at the same instant would be counted as a second follow.
		if follow, ok := c.Evaluate(); ok {
			follows++
			if !c.ConfirmFollow(follow.Directive.DedupeKey) {
				t.Fatal("the follow the window applied was not recorded")
			}
		}
	}
	if follows != 1 {
		t.Fatalf("Evaluate reported %d follows at one instant, want one", follows)
	}
	if since := c.SuggestionSince(); !since.Equal(clock.Now()) {
		t.Fatalf("SuggestionSince() = %s, want the instant it entered the slot", since)
	}
}

// TestExpiredFindingDebouncesAgain covers a rule that publishes, goes quiet and
// then publishes the same dedupe key again: once the first observation expired
// the second one is a new arrival, so it waits out a debounce of its own
// instead of appearing the instant the daemon repeats it.
func TestExpiredFindingDebouncesAgain(t *testing.T) {
	clock := newTestClock()
	c := New(clock.Now)
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.ExpiresAt = clock.Now().Add(2 * time.Second)
	}))
	clock.advance(Debounce)
	c.Evaluate()
	if _, ok := c.Suggestion(); !ok {
		t.Fatal("the first observation never took the slot")
	}

	clock.advance(2 * time.Second)
	c.Evaluate()
	if _, ok := c.Suggestion(); ok {
		t.Fatal("the expired observation kept the slot")
	}
	reissued := newDirective(clock, nil)
	offer(t, c, reissued)
	if shown, ok := c.Suggestion(); ok {
		t.Fatalf("the re-issued finding appeared without a debounce: %s", shown.DedupeKey)
	}
	clock.advance(Debounce - time.Millisecond)
	c.Evaluate()
	if _, ok := c.Suggestion(); ok {
		t.Fatal("the re-issued finding appeared 1ms before its debounce ran out")
	}
	clock.advance(time.Millisecond)
	c.Evaluate()
	shown, ok := c.Suggestion()
	if !ok {
		t.Fatal("the re-issued finding did not appear after its debounce ran out")
	}
	if shown.DedupeKey != reissued.DedupeKey {
		t.Fatalf("slot holds %q, want the re-issued key %q", shown.DedupeKey, reissued.DedupeKey)
	}
}

// TestUnappliedFollowIsNotRecorded covers the window refusing a follow it has no
// surface for: the controller proposes it again on the next evaluation and the
// follow interval stays untouched until a follow really is applied.
func TestUnappliedFollowIsNotRecorded(t *testing.T) {
	clock := newTestClock()
	c := New(clock.Now)
	c.SetAutoFollow(true)
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.Tier = protocol.IntellectTierInterrupt
		d.ExpiresAt = clock.Now().Add(10 * time.Minute)
	}))
	clock.advance(Debounce)
	proposed, ok := c.Evaluate()
	if !ok {
		t.Fatal("the controller proposed no follow for a due finding")
	}
	// The window could not apply it, so it never confirmed it: the proposal
	// stands and nothing was spent.
	again, ok := c.Evaluate()
	if !ok {
		t.Fatal("the refused follow was consumed without the window applying it")
	}
	if again.Directive.DedupeKey != proposed.Directive.DedupeKey {
		t.Fatalf("second proposal = %q, want the refused key %q", again.Directive.DedupeKey, proposed.Directive.DedupeKey)
	}
	if c.ConfirmFollow("verify_failed:work-unknown") {
		t.Fatal("ConfirmFollow recorded a key the controller does not hold")
	}
	if c.ConfirmFollow("") {
		t.Fatal("ConfirmFollow recorded an empty key")
	}
	if !c.ConfirmFollow(proposed.Directive.DedupeKey) {
		t.Fatal("ConfirmFollow refused the key the window applied")
	}
	if c.ConfirmFollow(proposed.Directive.DedupeKey) {
		t.Fatal("ConfirmFollow recorded the same follow twice")
	}
	if _, ok := c.Evaluate(); ok {
		t.Fatal("the confirmed follow was proposed a second time")
	}

	// The applied follow opened the interval, so the next finding waits it out.
	offer(t, c, newDirective(clock, func(d *protocol.IntellectDirective) {
		d.ID = "dir-2"
		d.DedupeKey = "review_ready:work-2"
		d.RuleID = "review_ready"
		d.Tier = protocol.IntellectTierInterrupt
		// Louder than the finding the window already followed, so this one is
		// the candidate whose pacing the test sees.
		d.Priority = protocol.PriorityUrgent
		d.ExpiresAt = clock.Now().Add(10 * time.Minute)
	}))
	clock.advance(Debounce)
	if _, ok := c.Evaluate(); ok {
		t.Fatal("a second follow landed inside the interval the applied follow opened")
	}
	clock.advance(MinFollowInterval)
	follow, ok := c.Evaluate()
	if !ok {
		t.Fatal("the second follow did not land once the interval ran out")
	}
	if follow.Directive.DedupeKey != "review_ready:work-2" {
		t.Fatalf("follow directive = %q, want the second finding", follow.Directive.DedupeKey)
	}
}
