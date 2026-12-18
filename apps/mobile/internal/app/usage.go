package app

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// KillSwitchConfirmWindow is how long an armed kill switch waits for its
// confirmation tap before it disarms itself again.
const KillSwitchConfirmWindow = 5 * time.Second

// Labels rendered on the kill switch control.
const (
	KillSwitchLabelIdle    = "Halt all runs"
	KillSwitchLabelArmed   = "Tap again to halt all runs"
	KillSwitchLabelEngaged = "All runs halted"
)

// KillSwitchState is the two-step confirmation state of the emergency stop.
type KillSwitchState string

// Kill switch states.
const (
	KillSwitchIdle    KillSwitchState = "idle"
	KillSwitchArmed   KillSwitchState = "armed"
	KillSwitchEngaged KillSwitchState = "engaged"
)

// Kill switch errors.
var (
	ErrKillSwitchArmed      = errors.New("app: kill switch is already armed")
	ErrKillSwitchNotArmed   = errors.New("app: kill switch is not armed")
	ErrKillSwitchExpired    = errors.New("app: kill switch confirmation expired")
	ErrKillSwitchEngaged    = errors.New("app: kill switch is engaged")
	ErrKillSwitchNotEngaged = errors.New("app: kill switch is not engaged")
)

// KillSwitch is the emergency stop of the companion client.
//
// It always needs two separate taps: Request arms the switch and Confirm
// engages it. An armed switch disarms itself after the confirmation window, so
// a stray tap can never halt the fleet on its own.
type KillSwitch struct {
	mu      sync.Mutex
	state   KillSwitchState
	armedAt time.Time
	window  time.Duration
	now     func() time.Time
}

// NewKillSwitch returns an idle kill switch driven by the given clock. A nil
// clock falls back to time.Now.
func NewKillSwitch(now func() time.Time) *KillSwitch {
	if now == nil {
		now = time.Now
	}
	return &KillSwitch{state: KillSwitchIdle, window: KillSwitchConfirmWindow, now: now}
}

// State returns the current state, disarming an expired arm first.
func (k *KillSwitch) State() KillSwitchState {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.expireLocked()
	return k.state
}

// Armed reports whether the switch waits for its confirmation tap.
func (k *KillSwitch) Armed() bool { return k.State() == KillSwitchArmed }

// Engaged reports whether the emergency stop was confirmed.
func (k *KillSwitch) Engaged() bool { return k.State() == KillSwitchEngaged }

// ArmedUntil returns the deadline of an armed switch.
func (k *KillSwitch) ArmedUntil() (time.Time, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.expireLocked()
	if k.state != KillSwitchArmed {
		return time.Time{}, false
	}
	return k.armedAt.Add(k.window), true
}

// Label returns the button label of the current state.
func (k *KillSwitch) Label() string {
	switch k.State() {
	case KillSwitchArmed:
		return KillSwitchLabelArmed
	case KillSwitchEngaged:
		return KillSwitchLabelEngaged
	default:
		return KillSwitchLabelIdle
	}
}

// Request arms the kill switch. It never engages it on its own.
func (k *KillSwitch) Request() (KillSwitchState, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.expireLocked()
	switch k.state {
	case KillSwitchEngaged:
		return k.state, ErrKillSwitchEngaged
	case KillSwitchArmed:
		return k.state, ErrKillSwitchArmed
	}
	k.state = KillSwitchArmed
	k.armedAt = k.now()
	return k.state, nil
}

// Confirm engages an armed kill switch. An arm that already expired is
// rejected and the switch returns to idle.
func (k *KillSwitch) Confirm() (KillSwitchState, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	switch k.state {
	case KillSwitchEngaged:
		return k.state, ErrKillSwitchEngaged
	case KillSwitchArmed:
	default:
		return k.state, ErrKillSwitchNotArmed
	}
	if k.expiredLocked() {
		k.state = KillSwitchIdle
		k.armedAt = time.Time{}
		return k.state, ErrKillSwitchExpired
	}
	k.state = KillSwitchEngaged
	return k.state, nil
}

// Cancel disarms an armed switch. Cancelling an idle switch is a no-op.
func (k *KillSwitch) Cancel() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.expireLocked()
	if k.state == KillSwitchEngaged {
		return ErrKillSwitchEngaged
	}
	k.state = KillSwitchIdle
	k.armedAt = time.Time{}
	return nil
}

// Release clears an engaged switch after the operator restarted the fleet.
func (k *KillSwitch) Release() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.state != KillSwitchEngaged {
		return ErrKillSwitchNotEngaged
	}
	k.state = KillSwitchIdle
	k.armedAt = time.Time{}
	return nil
}

// expireLocked disarms an arm whose window has passed. The caller holds the
// lock.
func (k *KillSwitch) expireLocked() {
	if k.expiredLocked() {
		k.state = KillSwitchIdle
		k.armedAt = time.Time{}
	}
}

// expiredLocked reports whether an armed switch missed its confirmation
// window. The caller holds the lock.
func (k *KillSwitch) expiredLocked() bool {
	if k.state != KillSwitchArmed {
		return false
	}
	window := k.window
	if window <= 0 {
		window = KillSwitchConfirmWindow
	}
	return !k.now().Before(k.armedAt.Add(window))
}

// QuotaMeter is the rendered state of one provider quota bucket.
type QuotaMeter struct {
	// Provider is the provider the bucket belongs to.
	Provider string
	// Label is the bucket label.
	Label string
	// Window is the accounting window of the bucket.
	Window protocol.QuotaWindow
	// Used is the used amount.
	Used float64
	// Limit is the bucket limit.
	Limit float64
	// Percent is the used percentage clamped to the track range.
	Percent float64
	// PaceMarkerPercent is where an even pace would sit in the window.
	PaceMarkerPercent float64
	// OverPace reports whether usage runs ahead of the pace marker.
	OverPace bool
	// ResetAt is when the window resets, when reported.
	ResetAt *time.Time
	// Fill is the bar fill token.
	Fill Token
	// Track is the bar track token.
	Track Token
	// Text is the label token.
	Text Token
}

// ContextMeter is the rendered state of the model context window meter.
type ContextMeter struct {
	// UsedTokens is the context used so far.
	UsedTokens int64
	// MaxTokens is the size of the context window.
	MaxTokens int64
	// Percent is the used percentage clamped to the track range.
	Percent float64
	// PruneThresholdPercent is where old tool output is pruned.
	PruneThresholdPercent float64
	// CompactThresholdPercent is where the transcript is compacted.
	CompactThresholdPercent float64
	// NeedsPrune reports whether the prune threshold was passed.
	NeedsPrune bool
	// NeedsCompact reports whether the compact threshold was passed.
	NeedsCompact bool
	// Fill is the bar fill token.
	Fill Token
	// Track is the bar track token.
	Track Token
	// Text is the label token.
	Text Token
}

// UsageState is the state of the Usage tab: the quota meters, the context
// meter, and the kill switch.
type UsageState struct {
	mu       sync.RWMutex
	snapshot protocol.UsageAndContextSnapshot
	quotas   []QuotaMeter
	context  ContextMeter
	kill     *KillSwitch
}

// NewUsageState returns an empty Usage tab state whose kill switch is driven by
// the given clock. A nil clock falls back to time.Now.
func NewUsageState(now func() time.Time) *UsageState {
	return &UsageState{kill: NewKillSwitch(now)}
}

// ApplySnapshot validates one usage snapshot and rebuilds the meters.
func (s *UsageState) ApplySnapshot(snapshot protocol.UsageAndContextSnapshot) error {
	if err := snapshot.Validate(); err != nil {
		return fmt.Errorf("app: usage snapshot: %w", err)
	}
	quotas := make([]QuotaMeter, 0, len(snapshot.Quotas))
	for _, quota := range snapshot.Quotas {
		quotas = append(quotas, buildQuotaMeter(quota))
	}
	context := buildContextMeter(snapshot.Context)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshot = snapshot
	s.quotas = quotas
	s.context = context
	return nil
}

// buildQuotaMeter projects one quota bucket into its rendered meter.
func buildQuotaMeter(quota protocol.QuotaBucket) QuotaMeter {
	percent := clampPercent(quota.Percent)
	meter := QuotaMeter{
		Provider:          quota.Provider,
		Label:             quota.Label,
		Window:            quota.Window,
		Used:              quota.Used,
		Limit:             quota.Limit,
		Percent:           percent,
		PaceMarkerPercent: clampPercent(quota.PaceMarkerPercent),
		OverPace:          percent > quota.PaceMarkerPercent,
		ResetAt:           quota.ResetAt,
		Fill:              TokenTrackFill,
		Track:             TokenTrackBg,
		Text:              TokenTextPrimary,
	}
	if percent >= 100 {
		meter.Fill = TokenSignalRed
	}
	return meter
}

// buildContextMeter projects the context threshold into its rendered meter.
func buildContextMeter(threshold protocol.ContextThreshold) ContextMeter {
	normalized := threshold.Normalize()
	percent := clampPercent(threshold.Percent)
	meter := ContextMeter{
		UsedTokens:              threshold.UsedTokens,
		MaxTokens:               threshold.MaxTokens,
		Percent:                 percent,
		PruneThresholdPercent:   normalized.PruneThresholdPercent,
		CompactThresholdPercent: normalized.CompactThresholdPercent,
		NeedsPrune:              percent >= normalized.PruneThresholdPercent,
		NeedsCompact:            percent >= normalized.CompactThresholdPercent,
		Fill:                    TokenTrackFill,
		Track:                   TokenTrackBg,
		Text:                    TokenTextPrimary,
	}
	switch {
	case meter.NeedsCompact:
		meter.Fill = TokenSignalRed
	case meter.NeedsPrune:
		meter.Fill = TokenStatusReview
	}
	return meter
}

// clampPercent limits a percentage to the range of a progress track.
func clampPercent(value float64) float64 {
	switch {
	case math.IsNaN(value), value < 0:
		return 0
	case value > 100:
		return 100
	default:
		return value
	}
}

// Snapshot returns the last applied usage snapshot.
func (s *UsageState) Snapshot() protocol.UsageAndContextSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshot
}

// SessionID returns the session the meters describe.
func (s *UsageState) SessionID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshot.SessionID
}

// Quotas returns the quota meters in broker order.
func (s *UsageState) Quotas() []QuotaMeter {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]QuotaMeter(nil), s.quotas...)
}

// QuotaFor returns the meter of one provider window.
func (s *UsageState) QuotaFor(provider string, window protocol.QuotaWindow) (QuotaMeter, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, quota := range s.quotas {
		if quota.Provider == provider && quota.Window == window {
			return quota, true
		}
	}
	return QuotaMeter{}, false
}

// Context returns the context window meter.
func (s *UsageState) Context() ContextMeter {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.context
}

// KillSwitch returns the emergency stop of the usage panel.
func (s *UsageState) KillSwitch() *KillSwitch { return s.kill }
