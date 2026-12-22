package app

import (
	"errors"
	"fmt"
	"sync"
)

// OnboardingStep identifies one page of the first run wizard.
type OnboardingStep string

// The pages of the first run wizard, in order.
const (
	// OnboardingStepAgents shows which coding agents are ready and gets the
	// others ready.
	OnboardingStepAgents OnboardingStep = "agents"
	// OnboardingStepProject opens the folder the agents work in.
	OnboardingStepProject OnboardingStep = "project"
)

// ErrUnknownOnboardingStep reports a step that is not part of the wizard.
var ErrUnknownOnboardingStep = errors.New("app: unknown onboarding step")

// onboardingSteps lists the wizard pages in order.
var onboardingSteps = []OnboardingStep{OnboardingStepAgents, OnboardingStepProject}

// onboardingStepCopy is the static title and summary of each page.
var onboardingStepCopy = map[OnboardingStep]struct{ title, summary string }{
	OnboardingStepAgents: {
		title:   "Agents",
		summary: "HoneyComb runs the coding agents you already use, with their own accounts and settings.",
	},
	OnboardingStepProject: {
		title:   "Project",
		summary: "Choose the folder your agents should work in.",
	},
}

// OnboardingStepView is one page row of the wizard.
type OnboardingStepView struct {
	ID      OnboardingStep `json:"id"`
	Title   string         `json:"title"`
	Summary string         `json:"summary"`
	Index   int            `json:"index"`
	Current bool           `json:"current"`
	Toured  bool           `json:"toured"`
}

// OnboardingSnapshot is the wizard state the settings window renders.
type OnboardingSnapshot struct {
	Open      bool                 `json:"open"`
	Step      OnboardingStep       `json:"step"`
	Index     int                  `json:"index"`
	Total     int                  `json:"total"`
	Completed bool                 `json:"completed"`
	Skipped   bool                 `json:"skipped"`
	Steps     []OnboardingStepView `json:"steps"`
}

// OnboardingController owns the first run wizard: which page is open and
// whether it was finished. The completion flag lives in the persisted settings
// so the wizard opens on a clean install and stays closed afterwards.
type OnboardingController struct {
	mu       sync.RWMutex
	settings *SettingsController

	open      bool
	index     int
	skipped   bool
	completed bool

	listeners []func(OnboardingSnapshot)
}

// NewOnboardingController builds the wizard over the settings controller. A nil
// settings controller keeps the completion flag in memory, which is what tests
// that do not assemble a settings window use.
func NewOnboardingController(settings *SettingsController) *OnboardingController {
	return &OnboardingController{settings: settings}
}

// Subscribe registers a listener that receives every wizard state change.
// Listeners run synchronously on the changing goroutine, so the wizard renders
// complete before the call returns.
func (o *OnboardingController) Subscribe(listener func(OnboardingSnapshot)) {
	if listener == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.listeners = append(o.listeners, listener)
}

// Open shows the wizard at its first page. Rerunning the tour after completion
// clears the skipped marker but never clears the persisted completion flag.
func (o *OnboardingController) Open() OnboardingSnapshot {
	return o.mutate(func() {
		o.open = true
		o.index = 0
		o.skipped = false
	})
}

// Close hides the wizard without finishing it, so the next start shows it
// again on a clean install.
func (o *OnboardingController) Close() OnboardingSnapshot {
	return o.mutate(func() {
		o.open = false
	})
}

// Next advances one page and completes the wizard from the last page.
func (o *OnboardingController) Next() OnboardingSnapshot {
	return o.mutate(func() {
		if o.index >= len(onboardingSteps)-1 {
			o.finish()
			return
		}
		o.index++
	})
}

// Prev moves back one page and stops at the first page.
func (o *OnboardingController) Prev() OnboardingSnapshot {
	return o.mutate(func() {
		if o.index > 0 {
			o.index--
		}
	})
}

// GoTo jumps to a named page and reports an unknown page as an error.
func (o *OnboardingController) GoTo(step OnboardingStep) (OnboardingSnapshot, error) {
	index, ok := onboardingStepIndex(step)
	if !ok {
		return OnboardingSnapshot{}, fmt.Errorf("%w: %q", ErrUnknownOnboardingStep, string(step))
	}
	return o.mutate(func() {
		o.index = index
	}), nil
}

// Complete finishes the wizard from wherever it is and closes it.
func (o *OnboardingController) Complete() OnboardingSnapshot {
	return o.mutate(func() {
		o.finish()
	})
}

// Skip dismisses the wizard without walking the remaining pages. A skipped
// wizard still counts as completed, so it does not open again on the next
// launch.
func (o *OnboardingController) Skip() OnboardingSnapshot {
	return o.mutate(func() {
		o.open = false
		o.skipped = true
		o.markCompleted()
	})
}

// Step returns the page the wizard currently points at.
func (o *OnboardingController) Step() OnboardingStep {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return onboardingSteps[o.index]
}

// Index returns the zero based page index the wizard currently points at.
func (o *OnboardingController) Index() int {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.index
}

// IsOpen reports whether the wizard is visible.
func (o *OnboardingController) IsOpen() bool {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.open
}

// Skipped reports whether the last run dismissed the wizard instead of walking
// it to the end.
func (o *OnboardingController) Skipped() bool {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.skipped
}

// Completed reports whether the wizard has been finished or skipped. The
// persisted settings flag is authoritative when a settings controller is
// attached.
func (o *OnboardingController) Completed() bool {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.completedLocked()
}

// Reset clears the wizard state so a rerun starts from the first page.
func (o *OnboardingController) Reset() OnboardingSnapshot {
	return o.mutateWithSettings(func() {
		o.open = false
		o.index = 0
		o.skipped = false
		o.completed = false
	}, onboardingSyncReset)
}

// Snapshot returns the current wizard state without changing it.
func (o *OnboardingController) Snapshot() OnboardingSnapshot {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.snapshotLocked()
}

type onboardingSyncMode int

const (
	onboardingSyncNone onboardingSyncMode = iota
	onboardingSyncComplete
	onboardingSyncReset
)

// mutate applies one state change under the write lock, then synchronizes
// settings and notifies listeners outside o.mu so callbacks never deadlock.
func (o *OnboardingController) mutate(apply func()) OnboardingSnapshot {
	return o.mutateWithSettings(apply, onboardingSyncNone)
}

func (o *OnboardingController) mutateWithSettings(apply func(), syncMode onboardingSyncMode) OnboardingSnapshot {
	o.mu.Lock()
	wasCompleted := o.completed
	apply()
	if syncMode == onboardingSyncNone && !wasCompleted && o.completed {
		syncMode = onboardingSyncComplete
	}
	settings := o.settings
	o.mu.Unlock()

	if settings != nil {
		switch syncMode {
		case onboardingSyncComplete:
			_, _ = settings.CompleteOnboarding()
		case onboardingSyncReset:
			_, _ = settings.ResetOnboarding()
		}
	}

	o.mu.RLock()
	update := o.snapshotLocked()
	listeners := make([]func(OnboardingSnapshot), len(o.listeners))
	copy(listeners, o.listeners)
	o.mu.RUnlock()
	for _, listener := range listeners {
		listener(update)
	}
	return update
}

// finish walks the wizard to its last page, marks it completed and closes it.
// The caller holds the lock.
func (o *OnboardingController) finish() {
	o.index = len(onboardingSteps) - 1
	o.open = false
	o.skipped = false
	o.markCompleted()
}

// markCompleted records the completion flag in the local state; settings sync
// runs outside o.mu in mutateWithSettings. The caller holds the lock.
func (o *OnboardingController) markCompleted() {
	o.completed = true
}

// completedLocked resolves the completion flag. The caller holds the lock.
func (o *OnboardingController) completedLocked() bool {
	if o.settings != nil {
		return o.settings.OnboardingCompleted()
	}
	return o.completed
}

// snapshotLocked projects the live state onto the published snapshot. The
// caller holds the lock.
func (o *OnboardingController) snapshotLocked() OnboardingSnapshot {
	total := len(onboardingSteps)
	step := onboardingSteps[o.index]
	completed := o.completedLocked()
	steps := make([]OnboardingStepView, 0, total)
	for i, id := range onboardingSteps {
		page := onboardingStepCopy[id]
		steps = append(steps, OnboardingStepView{
			ID:      id,
			Title:   page.title,
			Summary: page.summary,
			Index:   i,
			Current: i == o.index,
			Toured:  completed || i < o.index,
		})
	}
	return OnboardingSnapshot{
		Open:      o.open,
		Step:      step,
		Index:     o.index,
		Total:     total,
		Completed: completed,
		Skipped:   o.skipped,
		Steps:     steps,
	}
}

// onboardingStepIndex resolves a named wizard page to its index.
func onboardingStepIndex(step OnboardingStep) (int, bool) {
	for i, known := range onboardingSteps {
		if known == step {
			return i, true
		}
	}
	return 0, false
}
