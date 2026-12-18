package orchestrator

import (
	"context"
	"sync"
	"time"
)

// Kill switch audit event kinds.
const (
	// KillSwitchEngaged records that the workspace stopped.
	KillSwitchEngaged = "engaged"
	// KillSwitchReset records that the workspace resumed dispatching.
	KillSwitchReset = "reset"
)

// KillSwitchEvent is one audit record of the workspace emergency switch.
type KillSwitchEvent struct {
	// Kind is KillSwitchEngaged or KillSwitchReset.
	Kind string `json:"kind"`
	// Actor is the operator that flipped the switch.
	Actor string `json:"actor,omitempty"`
	// Reason explains the flip.
	Reason string `json:"reason,omitempty"`
	// Canceled counts the active executions the flip stopped.
	Canceled int `json:"canceled"`
	// At is the flip timestamp.
	At time.Time `json:"at"`
}

// KillSwitchState reports the current state of the switch together with its
// audit log.
type KillSwitchState struct {
	Engaged   bool              `json:"engaged"`
	Actor     string            `json:"actor,omitempty"`
	Reason    string            `json:"reason,omitempty"`
	EngagedAt *time.Time        `json:"engagedAt,omitempty"`
	Active    int               `json:"active"`
	Events    []KillSwitchEvent `json:"events,omitempty"`
}

// KillSwitch is the workspace wide emergency switch.
//
// Engaging it cancels every active L1, L2 and L3 execution immediately and
// refuses every new dispatch until it is reset. Both transitions are recorded in
// an audit log and handed to the observer, so the switch never changes state
// silently. A cancelled run keeps its worktree: stopping the workspace must not
// destroy the evidence of what was running.
type KillSwitch struct {
	now func() time.Time

	mu        sync.Mutex
	engaged   bool
	actor     string
	reason    string
	engagedAt time.Time
	cancels   map[string]context.CancelFunc
	events    []KillSwitchEvent
	observer  func(KillSwitchEvent)
}

// NewKillSwitch builds a disengaged switch. A nil clock selects time.Now.
func NewKillSwitch(now func() time.Time) *KillSwitch {
	if now == nil {
		now = time.Now
	}
	return &KillSwitch{now: now, cancels: make(map[string]context.CancelFunc)}
}

// SetObserver installs the hook that publishes every audit event. It is called
// once, before the switch is used.
func (k *KillSwitch) SetObserver(observer func(KillSwitchEvent)) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.observer = observer
}

// Register admits one execution to the switch and records the cancel that stops
// it. It returns ErrKillSwitchEngaged while the switch is engaged, which is how
// a new dispatch is refused. Registering the same id twice replaces the earlier
// cancel function.
func (k *KillSwitch) Register(id string, cancel context.CancelFunc) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.engaged {
		return ErrKillSwitchEngaged
	}
	if cancel == nil {
		cancel = func() {}
	}
	k.cancels[id] = cancel
	return nil
}

// Release forgets one execution that finished on its own. It is a no-op for an
// id that was never registered or was already canceled by Engage.
func (k *KillSwitch) Release(id string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.cancels, id)
}

// Engage stops every active execution and refuses new dispatches. Engaging an
// engaged switch is a no-op that cancels nothing and records nothing, so a
// repeated operator command cannot rewrite the audit trail.
func (k *KillSwitch) Engage(actor, reason string) int {
	k.mu.Lock()
	if k.engaged {
		k.mu.Unlock()
		return 0
	}
	now := k.now()
	k.engaged = true
	k.actor = actor
	k.reason = reason
	k.engagedAt = now
	stoppers := make([]context.CancelFunc, 0, len(k.cancels))
	for _, cancel := range k.cancels {
		stoppers = append(stoppers, cancel)
	}
	canceled := len(stoppers)
	k.cancels = make(map[string]context.CancelFunc)
	event := KillSwitchEvent{Kind: KillSwitchEngaged, Actor: actor, Reason: reason, Canceled: canceled, At: now}
	k.events = append(k.events, event)
	observer := k.observer
	k.mu.Unlock()

	for _, cancel := range stoppers {
		cancel()
	}
	if observer != nil {
		observer(event)
	}
	return canceled
}

// Reset re-arms the workspace. Dispatching is allowed again once Reset returns,
// and every new execution is admitted through Register. Resetting a disengaged
// switch is a no-op that records nothing.
func (k *KillSwitch) Reset(actor, reason string) {
	k.mu.Lock()
	if !k.engaged {
		k.mu.Unlock()
		return
	}
	k.engaged = false
	k.actor = ""
	k.reason = ""
	k.engagedAt = time.Time{}
	event := KillSwitchEvent{Kind: KillSwitchReset, Actor: actor, Reason: reason, At: k.now()}
	k.events = append(k.events, event)
	observer := k.observer
	k.mu.Unlock()

	if observer != nil {
		observer(event)
	}
}

// State reports the switch state and a copy of its audit log.
func (k *KillSwitch) State() KillSwitchState {
	k.mu.Lock()
	defer k.mu.Unlock()
	state := KillSwitchState{
		Engaged: k.engaged,
		Actor:   k.actor,
		Reason:  k.reason,
		Active:  len(k.cancels),
		Events:  append([]KillSwitchEvent(nil), k.events...),
	}
	if k.engaged && !k.engagedAt.IsZero() {
		at := k.engagedAt
		state.EngagedAt = &at
	}
	return state
}

// Engaged reports whether the workspace is stopped.
func (k *KillSwitch) Engaged() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.engaged
}

// Err reports ErrKillSwitchEngaged while the switch is engaged and nil
// otherwise, so a caller can refuse work with one sentinel check.
func (k *KillSwitch) Err() error {
	if k.Engaged() {
		return ErrKillSwitchEngaged
	}
	return nil
}

// Events reports a copy of the audit log.
func (k *KillSwitch) Events() []KillSwitchEvent {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]KillSwitchEvent(nil), k.events...)
}
