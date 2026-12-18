package orchestrator

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestKillSwitchEngageCancelsRegisteredExecutionsAndAudits pins the workspace
// emergency switch as a unit: engaging it cancels every registered execution,
// refuses new registrations, records an audit event and changes nothing when it
// is flipped twice.
func TestKillSwitchEngageCancelsRegisteredExecutionsAndAudits(t *testing.T) {
	clock := newTestClock()
	kill := NewKillSwitch(clock.Now)
	var observed []KillSwitchEvent
	kill.SetObserver(func(event KillSwitchEvent) { observed = append(observed, event) })

	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	secondCanceled := 0
	if err := kill.Register("subagent:run-1", cancel1); err != nil {
		t.Fatalf("Register() = %v", err)
	}
	if err := kill.Register("subagent:run-2", func() { secondCanceled++ }); err != nil {
		t.Fatalf("Register() = %v", err)
	}
	if err := kill.Register("subagent:run-1", cancel1); err != nil {
		t.Fatalf("Register() of the same id = %v", err)
	}
	if state := kill.State(); state.Active != 2 || state.Engaged {
		t.Errorf("state = %+v, want two admitted executions on a disengaged switch", state)
	}

	if canceled := kill.Engage("operator:alice", "stop the workspace"); canceled != 2 {
		t.Errorf("Engage() = %d canceled, want 2", canceled)
	}
	if ctx1.Err() == nil {
		t.Error("the registered context was not canceled by Engage")
	}
	if secondCanceled != 1 {
		t.Errorf("the second cancel ran %d times, want 1", secondCanceled)
	}
	if !kill.Engaged() {
		t.Error("Engaged() is false after Engage()")
	}
	if err := kill.Err(); !errors.Is(err, ErrKillSwitchEngaged) {
		t.Errorf("Err() = %v, want %v", err, ErrKillSwitchEngaged)
	}
	if err := kill.Register("subagent:run-3", func() {}); !errors.Is(err, ErrKillSwitchEngaged) {
		t.Errorf("Register() while engaged = %v, want %v", err, ErrKillSwitchEngaged)
	}

	state := kill.State()
	if !state.Engaged || state.Actor != "operator:alice" || state.Reason != "stop the workspace" {
		t.Errorf("state = %+v, want the operator decision recorded", state)
	}
	if state.Active != 0 {
		t.Errorf("state.Active = %d, want no execution admitted while engaged", state.Active)
	}
	if state.EngagedAt == nil || !state.EngagedAt.Equal(clock.Now()) {
		t.Errorf("EngagedAt = %v, want the injected clock", state.EngagedAt)
	}
	if got := kill.Engage("operator:alice", "again"); got != 0 {
		t.Errorf("second Engage() = %d canceled, want a no-op", got)
	}
	events := kill.Events()
	if len(events) != 1 {
		t.Fatalf("audit events = %d, want the one engagement", len(events))
	}
	if events[0].Kind != KillSwitchEngaged || events[0].Canceled != 2 || events[0].Actor != "operator:alice" {
		t.Errorf("event = %+v, want the engagement audit record", events[0])
	}

	kill.Reset("operator:alice", "resume the workspace")
	if kill.Engaged() {
		t.Error("Engaged() is true after Reset()")
	}
	if err := kill.Err(); err != nil {
		t.Errorf("Err() after Reset() = %v, want nil", err)
	}
	kill.Reset("operator:alice", "again")
	events = kill.Events()
	if len(events) != 2 {
		t.Fatalf("audit events = %d, want the engagement and the reset", len(events))
	}
	if events[1].Kind != KillSwitchReset {
		t.Errorf("second event = %+v, want a reset", events[1])
	}
	if len(observed) != 2 {
		t.Errorf("observer saw %d transitions, want 2", len(observed))
	}

	if err := kill.Register("subagent:run-4", func() {}); err != nil {
		t.Fatalf("Register() after Reset() = %v", err)
	}
	if state := kill.State(); state.Active != 1 {
		t.Errorf("state.Active = %d, want the new execution admitted", state.Active)
	}
	kill.Release("subagent:run-4")
	if state := kill.State(); state.Active != 0 {
		t.Errorf("state.Active = %d, want the released execution gone", state.Active)
	}
}

// TestSupervisorKillSwitchStopsActiveRunsAndRefusesDispatch pins the emergency
// switch inside the tree: engaging it cancels the run in flight at once, refuses
// the next dispatch and the next bot turn, and resetting it lets work flow again.
func TestSupervisorKillSwitchStopsActiveRunsAndRefusesDispatch(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	env.readyWork("work-1")
	lead := env.lead()
	if _, err := lead.Dispatch(ctx); err != nil {
		t.Fatalf("Dispatch() = %v", err)
	}
	run := env.launcher.awaitRun(t, 0)

	if canceled := env.sup.KillSwitch().Engage("operator:alice", "emergency stop"); canceled == 0 {
		t.Fatal("Engage() canceled no execution while a worker run was in flight")
	}
	waitFor(t, testTimeout, func() bool {
		canceled, _ := run.wasCanceled()
		return canceled
	})
	if !env.sup.KillSwitch().Engaged() {
		t.Fatal("the tree reports a disengaged switch after Engage()")
	}
	if env.events.count(EventKillSwitchEngaged) != 1 {
		t.Errorf("published %d engagement events, want 1", env.events.count(EventKillSwitchEngaged))
	}

	env.readyWork("work-2")
	status, err := lead.Dispatch(ctx)
	if err != nil {
		t.Fatalf("Dispatch() while engaged = %v", err)
	}
	if status.Dispatched != 1 {
		t.Errorf("Dispatched = %d, want the engaged switch to refuse new work", status.Dispatched)
	}
	if !strings.Contains(status.LastDispatchError, "kill switch is engaged") {
		t.Errorf("LastDispatchError = %q, want the refusal recorded", status.LastDispatchError)
	}
	if runs := env.launcher.runCount(); runs != 1 {
		t.Errorf("launched %d runs, want no new run while engaged", runs)
	}
	if _, err := env.bot("work").Prompt(ctx, "hello"); !errors.Is(err, ErrKillSwitchEngaged) {
		t.Errorf("Prompt() while engaged = %v, want %v", err, ErrKillSwitchEngaged)
	}

	env.sup.KillSwitch().Reset("operator:alice", "resume the workspace")
	if env.events.count(EventKillSwitchReset) != 1 {
		t.Errorf("published %d reset events, want 1", env.events.count(EventKillSwitchReset))
	}
	if _, err := lead.Dispatch(ctx); err != nil {
		t.Fatalf("Dispatch() after Reset() = %v", err)
	}
	waitFor(t, testTimeout, func() bool { return env.launcher.runCount() >= 2 })
	if _, err := env.bot("work").Prompt(ctx, "hello"); err != nil {
		t.Errorf("Prompt() after Reset() = %v", err)
	}
}
