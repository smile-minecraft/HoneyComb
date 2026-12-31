package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/intellect"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// intellectTestProjectID is the project the bridge tests observe.
const intellectTestProjectID = "prj_intellect_bridge"

// parallelBatchObservation is an observation one rule has something to say
// about: two open work items whose scopes do not conflict.
func parallelBatchObservation() intellect.Observation {
	return intellect.Observation{
		ProjectID: intellectTestProjectID,
		Work: []intellect.WorkObservation{
			{
				WorkID: "work-a", ProjectID: intellectTestProjectID, Title: "work a",
				Status: intellect.WorkStatusOpen, ScopePaths: []string{"honeycomb/a"},
			},
			{
				WorkID: "work-b", ProjectID: intellectTestProjectID, Title: "work b",
				Status: intellect.WorkStatusOpen, ScopePaths: []string{"honeycomb/b"},
			},
		},
	}
}

// intellectDirectiveEvents returns the directive events of one daemon event log.
func intellectDirectiveEvents(t *testing.T, events *gateway.MemoryEventSource) []gateway.GatewayEvent {
	t.Helper()
	all, err := events.ListAfter(context.Background(), 0)
	if err != nil {
		t.Fatalf("ListAfter() error = %v", err)
	}
	out := make([]gateway.GatewayEvent, 0, len(all))
	for _, event := range all {
		if event.Type == string(protocol.GenUIEventIntellectDirective) {
			out = append(out, event)
		}
	}
	return out
}

// decodeDirective decodes the payload of one directive event.
func decodeDirective(t *testing.T, event gateway.GatewayEvent) protocol.IntellectDirective {
	t.Helper()
	var directive protocol.IntellectDirective
	if err := json.Unmarshal(event.Payload, &directive); err != nil {
		t.Fatalf("decode directive payload: %v (%s)", err, event.Payload)
	}
	if err := directive.Validate(); err != nil {
		t.Fatalf("directive %+v is invalid: %v", directive, err)
	}
	return directive
}

// fakeCollector returns a collector that always reports one observation.
func fakeCollector(obs intellect.Observation) func(context.Context) (intellect.Observation, error) {
	return func(context.Context) (intellect.Observation, error) { return obs, nil }
}

// manualBridge builds a bridge a test drives by hand: the idle gate is off, so
// every evaluateOnce call really reads its collector instead of reusing the last
// observation, and the other options of the test are applied after it.
func manualBridge(daemon *Daemon, opts ...intellectOption) *intellectBridge {
	return newIntellectBridge(daemon, append([]intellectOption{withIntellectIdleRefresh(0)}, opts...)...)
}

// stopIntellectLoop stops the background loop of a started daemon, so a test
// of the daemon sources drives the bridge itself instead of racing the ticker
// that the daemon started.
func stopIntellectLoop(t *testing.T, daemon *Daemon) {
	t.Helper()
	if err := daemon.intellect.Close(testContext(t)); err != nil {
		t.Fatalf("intellect.Close() error = %v", err)
	}
}

// TestIntellectBridgePublishesDirectivesOnTheGatewayEventLog pins the wiring: one
// evaluation turns the observation into a directive event a client can read,
// tagged with the boot id of the event log.
func TestIntellectBridgePublishesDirectivesOnTheGatewayEventLog(t *testing.T) {
	daemon := genuiTestDaemon(t, t.TempDir(), &bytes.Buffer{})
	bridge := manualBridge(daemon, withIntellectCollector(fakeCollector(parallelBatchObservation())))

	published := bridge.evaluateOnce(context.Background())
	if len(published) != 1 {
		t.Fatalf("published = %d, want the parallel batch directive", len(published))
	}
	if published[0].RuleID != intellect.RuleDisjointBatchReady {
		t.Fatalf("rule = %q, want %q", published[0].RuleID, intellect.RuleDisjointBatchReady)
	}

	events := intellectDirectiveEvents(t, daemon.events)
	if len(events) != 1 {
		t.Fatalf("directive events = %d, want 1", len(events))
	}
	if events[0].BootID == "" || events[0].BootID != daemon.events.BootID() {
		t.Fatalf("event boot id = %q, want the boot id of the event log", events[0].BootID)
	}
	if events[0].Seq == 0 || events[0].Timestamp.IsZero() {
		t.Fatalf("event is not sequenced or stamped: %+v", events[0])
	}
	decoded := decodeDirective(t, events[0])
	if decoded != published[0] {
		t.Fatalf("event directive = %+v, want the published one %+v", decoded, published[0])
	}
	if decoded.Tier != protocol.IntellectTierHint || decoded.TargetArea != protocol.IntellectAreaKanban {
		t.Fatalf("directive = %+v, want the tier 0 kanban hint", decoded)
	}
	if decoded.Reason == "" || decoded.DedupeKey == "" || decoded.Priority == "" {
		t.Fatalf("directive = %+v, want priority, reason and dedupe key", decoded)
	}
}

// TestIntellectBridgeStaysSilentOnARepeatedObservation pins that the bridge does
// not flood the event log when the daemon state did not change: the second
// evaluation of the same observation appends nothing.
func TestIntellectBridgeStaysSilentOnARepeatedObservation(t *testing.T) {
	daemon := genuiTestDaemon(t, t.TempDir(), &bytes.Buffer{})
	bridge := manualBridge(daemon, withIntellectCollector(fakeCollector(parallelBatchObservation())))

	bridge.evaluateOnce(context.Background())
	for i := 0; i < 10; i++ {
		if published := bridge.evaluateOnce(context.Background()); len(published) != 0 {
			t.Fatalf("evaluation %d republished %+v, want silence", i+2, published)
		}
	}
	if events := intellectDirectiveEvents(t, daemon.events); len(events) != 1 {
		t.Fatalf("directive events = %d, want 1 for one observation", len(events))
	}
}

// TestIntellectBridgeLoopStopsOnClose pins that the background loop ends with
// Close, and that Start and Close are both idempotent.
func TestIntellectBridgeLoopStopsOnClose(t *testing.T) {
	daemon := genuiTestDaemon(t, t.TempDir(), &bytes.Buffer{})

	var mu sync.Mutex
	evaluations := 0
	collect := func(context.Context) (intellect.Observation, error) {
		mu.Lock()
		evaluations++
		mu.Unlock()
		return intellect.Observation{}, nil
	}
	bridge := newIntellectBridge(daemon,
		withIntellectCollector(collect),
		withIntellectInterval(time.Millisecond),
		withIntellectIdleRefresh(0),
	)
	bridge.Start()
	bridge.Start()

	deadline := time.Now().Add(testTimeout)
	for {
		mu.Lock()
		ran := evaluations
		mu.Unlock()
		if ran > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the bridge loop never evaluated")
		}
		time.Sleep(time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if err := bridge.Close(ctx); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	mu.Lock()
	stopped := evaluations
	mu.Unlock()

	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	stillRunning := evaluations
	mu.Unlock()
	if stillRunning != stopped {
		t.Fatalf("evaluations after Close = %d, want the loop to stop at %d", stillRunning, stopped)
	}
	if err := bridge.Close(ctx); err != nil {
		t.Fatalf("second Close() error = %v, want nil", err)
	}
}

// TestIntellectBridgeSkipsIdleTicksUntilAnEventArrives pins the observation
// throttle: with the event log untouched and the idle window open, a tick costs
// no listing at all, and the next event in the log wakes the read again.
func TestIntellectBridgeSkipsIdleTicksUntilAnEventArrives(t *testing.T) {
	daemon := genuiTestDaemon(t, t.TempDir(), &bytes.Buffer{})

	var mu sync.Mutex
	collections := 0
	collect := func(context.Context) (intellect.Observation, error) {
		mu.Lock()
		collections++
		mu.Unlock()
		return intellect.Observation{}, nil
	}
	observed := func() int {
		mu.Lock()
		defer mu.Unlock()
		return collections
	}
	bridge := newIntellectBridge(daemon,
		withIntellectCollector(collect),
		withIntellectIdleRefresh(time.Hour),
	)

	bridge.evaluateOnce(context.Background())
	bridge.evaluateOnce(context.Background())
	bridge.evaluateOnce(context.Background())
	if got := observed(); got != 1 {
		t.Fatalf("collections = %d, want the idle window to reuse the first observation", got)
	}

	// A Studio event moved the daemon state, so the next tick reads it again and
	// the tick after it is idle once more.
	daemon.publish(eventWorkChanged, map[string]string{
		"workId": "work-1", "projectId": intellectTestProjectID, "status": intellect.WorkStatusOpen,
	})
	bridge.evaluateOnce(context.Background())
	if got := observed(); got != 2 {
		t.Fatalf("collections = %d after an event, want the next tick to read the daemon", got)
	}
	bridge.evaluateOnce(context.Background())
	bridge.evaluateOnce(context.Background())
	if got := observed(); got != 2 {
		t.Fatalf("collections = %d, want the idle tick after the event to be skipped", got)
	}
}

// TestIntellectBridgeSurvivesAFailingCollector pins that a source error costs
// one evaluation instead of the loop: nothing is published and the next tick
// still runs.
func TestIntellectBridgeSurvivesAFailingCollector(t *testing.T) {
	daemon := genuiTestDaemon(t, t.TempDir(), &bytes.Buffer{})
	calls := 0
	bridge := manualBridge(daemon, withIntellectCollector(func(context.Context) (intellect.Observation, error) {
		calls++
		if calls == 1 {
			return intellect.Observation{}, errors.New("test collector failed")
		}
		return parallelBatchObservation(), nil
	}))
	if published := bridge.evaluateOnce(context.Background()); len(published) != 0 {
		t.Fatalf("published = %+v, want nothing while the source fails", published)
	}
	if published := bridge.evaluateOnce(context.Background()); len(published) != 1 {
		t.Fatalf("published = %d after the source recovered, want 1", len(published))
	}
}

// TestIntellectObservationReadsTheDaemonWorkStore pins the wiring of the real
// sources: the two open work items of a project reach the rules, the newest one
// stands in for the selected item, and the parallel batch directive reaches the
// event log.
func TestIntellectObservationReadsTheDaemonWorkStore(t *testing.T) {
	started := startTestDaemon(t, nil)
	root := t.TempDir()
	var project engine.Project
	call(t, started, client.MethodProjectRegister, map[string]string{"name": "Intellect", "rootPath": root}, &project)

	first := createIntellectWork(t, started, engine.CreateWorkInput{
		ProjectID: project.ID, Title: "First task", ScopePaths: []string{"honeycomb/a"},
	})
	second := createIntellectWork(t, started, engine.CreateWorkInput{
		ProjectID: project.ID, Title: "Second task", ScopePaths: []string{"honeycomb/b"},
	})

	stopIntellectLoop(t, started.daemon)
	observation, err := started.daemon.intellectObservation(testContext(t), newIntellectEventTracker())
	if err != nil {
		t.Fatalf("intellectObservation() error = %v", err)
	}
	if len(observation.Work) != 2 {
		t.Fatalf("work items = %d, want the two open items", len(observation.Work))
	}
	if observation.SelectedWorkID != second.WorkID {
		t.Fatalf("selected work = %q, want the work item created last %q", observation.SelectedWorkID, second.WorkID)
	}
	if observation.SelectionConfirmed {
		t.Fatal("selection confirmed = true, want the daemon to report no confirmed selection")
	}
	if len(observation.Gates) != 0 {
		t.Fatalf("gates = %+v, want none without a pending decision", observation.Gates)
	}

	published := manualBridge(started.daemon).evaluateOnce(testContext(t))
	if len(published) != 1 {
		t.Fatalf("published = %d, want the parallel batch directive (%+v)", len(published), published)
	}
	if published[0].RuleID != intellect.RuleDisjointBatchReady || published[0].Tier != protocol.IntellectTierHint {
		t.Fatalf("directive = %+v, want the tier 0 parallel batch hint", published[0])
	}
	if published[0].ProjectID != project.ID {
		t.Fatalf("directive project = %q, want %q", published[0].ProjectID, project.ID)
	}
	for _, work := range []struct{ id, title string }{{first.WorkID, "First task"}, {second.WorkID, "Second task"}} {
		if !strings.Contains(published[0].Reason, work.title) || strings.Contains(published[0].Reason, work.id) {
			t.Fatalf("reason = %q, want it to name %q by title and not by id", published[0].Reason, work.title)
		}
	}
	events := intellectDirectiveEvents(t, started.daemon.events)
	if len(events) != 1 {
		t.Fatalf("directive events = %d, want 1", len(events))
	}
	if decoded := decodeDirective(t, events[0]); decoded.DedupeKey != published[0].DedupeKey {
		t.Fatalf("event directive = %+v, want %+v", decoded, published[0])
	}
}

// TestIntellectObservationReportsContextPressureFromRecordedUsage pins the
// usage path: a session that reported 85 percent of its context window reaches
// the context pressure rule through the snapshot the gateway stores.
func TestIntellectObservationReportsContextPressureFromRecordedUsage(t *testing.T) {
	started := startTestDaemon(t, nil)
	root := t.TempDir()
	var project engine.Project
	call(t, started, client.MethodProjectRegister, map[string]string{"name": "Intellect", "rootPath": root}, &project)

	call(t, started, client.MethodUsageReport, protocol.UsageAndContextSnapshot{
		SessionID: "sess_intellect", ProjectID: project.ID,
		Context: protocol.ContextThreshold{UsedTokens: 85000, MaxTokens: 100000, Percent: 85},
	}, nil)

	stopIntellectLoop(t, started.daemon)
	observation, err := started.daemon.intellectObservation(testContext(t), newIntellectEventTracker())
	if err != nil {
		t.Fatalf("intellectObservation() error = %v", err)
	}
	if len(observation.Contexts) != 1 {
		t.Fatalf("contexts = %d, want the reported session", len(observation.Contexts))
	}
	if observation.Contexts[0].SessionID != "sess_intellect" || observation.Contexts[0].Percent != 85 {
		t.Fatalf("context = %+v, want the recorded snapshot", observation.Contexts[0])
	}

	published := manualBridge(started.daemon).evaluateOnce(testContext(t))
	if len(published) != 1 {
		t.Fatalf("published = %d, want the context pressure directive (%+v)", len(published), published)
	}
	if published[0].RuleID != intellect.RuleContextPressure {
		t.Fatalf("rule = %q, want %q", published[0].RuleID, intellect.RuleContextPressure)
	}
	if published[0].Tier != protocol.IntellectTierSuggestion || published[0].TargetArea != protocol.IntellectAreaUsage {
		t.Fatalf("directive = %+v, want the tier 1 usage suggestion", published[0])
	}
	if published[0].Action != intellect.ActionSuggestCompact {
		t.Fatalf("action = %q, want %q", published[0].Action, intellect.ActionSuggestCompact)
	}
}

// TestIntellectGatesIncludeThePendingEscalationsOfABot pins the second source of
// human gates: a request of a bot that a person still has to answer is a gate the
// rules see, exactly like an approval card of the supervision tree, and answering
// it takes the gate away.
func TestIntellectGatesIncludeThePendingEscalationsOfABot(t *testing.T) {
	started := startTestDaemon(t, nil)
	created := botCreate(t, started.daemon, client.BotCreateParams{Name: "Gardener"})
	raised := botInvoke(t, started.daemon.handleBotEscalate, client.BotEscalateParams{
		BotID: created.ID, Title: "Plant the tomatoes", Question: "May I plant the tomatoes?",
	}).(botEscalationAnswer)

	stopIntellectLoop(t, started.daemon)
	observation, err := started.daemon.intellectObservation(testContext(t), newIntellectEventTracker())
	if err != nil {
		t.Fatalf("intellectObservation() error = %v", err)
	}
	gate := gateByID(observation.Gates, raised.ID)
	if gate == nil {
		t.Fatalf("gates = %+v, want the escalation %q among them", observation.Gates, raised.ID)
	}
	if gate.Kind != intellect.GateBotEscalation || gate.Title != "Plant the tomatoes" {
		t.Fatalf("the gate of the escalation = %+v, want a %q gate naming the request", gate, intellect.GateBotEscalation)
	}
	if gate.ProjectID != raised.ProjectID || gate.Priority != string(protocol.PriorityHigh) {
		t.Fatalf("the gate of the escalation = %+v, want the project and priority of the request", gate)
	}

	botInvoke(t, started.daemon.handleBotEscalationDecide, client.BotEscalationDecideParams{
		EscalationID: raised.ID, Decision: client.BotEscalationReject, Note: "not this season",
	})
	after, err := started.daemon.intellectObservation(testContext(t), newIntellectEventTracker())
	if err != nil {
		t.Fatalf("intellectObservation() after an answer error = %v", err)
	}
	if gate := gateByID(after.Gates, raised.ID); gate != nil {
		t.Fatalf("gates after the escalation was answered = %+v, want %q gone", after.Gates, raised.ID)
	}
}

// gateByID finds one gate of an observation.
func gateByID(gates []intellect.GateObservation, gateID string) *intellect.GateObservation {
	for i := range gates {
		if gates[i].GateID == gateID {
			return &gates[i]
		}
	}
	return nil
}

// TestIntellectForgetsTheUsageOfADeletedSession pins the bound of the context
// read: a session that left the daemon and keeps no usage reading is dropped from
// the tracker, so a session of yesterday does not count as context pressure for
// the rest of the daemon's life.
func TestIntellectForgetsTheUsageOfADeletedSession(t *testing.T) {
	started := startTestDaemon(t, nil)
	stopIntellectLoop(t, started.daemon)
	tracker := newIntellectEventTracker()
	call(t, started, client.MethodUsageReport, protocol.UsageAndContextSnapshot{
		SessionID: "sess_gone", ProjectID: "prj_gone",
		Context: protocol.ContextThreshold{UsedTokens: 90000, MaxTokens: 100000, Percent: 90},
	}, nil)
	if contexts := started.daemon.intellectContexts(tracker); len(contexts) != 1 {
		t.Fatalf("contexts = %+v, want the reported session", contexts)
	}
	started.daemon.forgetSessionUsage("sess_gone")
	if contexts := started.daemon.intellectContexts(tracker); len(contexts) != 0 {
		t.Fatalf("contexts after the reading was forgotten = %+v, want none", contexts)
	}
	tracker.mu.Lock()
	tracked := len(tracker.sessions)
	tracker.mu.Unlock()
	if tracked != 0 {
		t.Fatalf("the tracker holds %d sessions, want a session that is gone forgotten", tracked)
	}
}

// TestIntellectObservationStaysQuietBelowTheThreshold pins the quiet half of the
// context rule: a session at 40 percent of its window publishes nothing.
func TestIntellectObservationStaysQuietBelowTheThreshold(t *testing.T) {
	started := startTestDaemon(t, nil)
	root := t.TempDir()
	var project engine.Project
	call(t, started, client.MethodProjectRegister, map[string]string{"name": "Intellect", "rootPath": root}, &project)
	call(t, started, client.MethodUsageReport, protocol.UsageAndContextSnapshot{
		SessionID: "sess_intellect", ProjectID: project.ID,
		Context: protocol.ContextThreshold{UsedTokens: 40000, MaxTokens: 100000, Percent: 40},
	}, nil)

	stopIntellectLoop(t, started.daemon)
	if published := manualBridge(started.daemon).evaluateOnce(testContext(t)); len(published) != 0 {
		t.Fatalf("published = %+v, want nothing below the threshold", published)
	}
	if events := intellectDirectiveEvents(t, started.daemon.events); len(events) != 0 {
		t.Fatalf("directive events = %d, want 0", len(events))
	}
}

// TestIntellectWorkObservationTranslatesTheWorkItem pins the translation of one
// HiveWork item into what the rules read.
func TestIntellectWorkObservationTranslatesTheWorkItem(t *testing.T) {
	attempts := 2
	exitCode := 7
	item := engine.Work{
		WorkID: "work-1", ProjectID: "prj", Title: "Fix the rail", Status: intellect.WorkStatusBlocked,
		Priority: "high", Risk: "high", ScopePaths: []string{"honeycomb/a"},
		VerifyAttempts: 2, LastErrorSig: "sig-1", SameErrorStreak: 3, MaxVerifyAttempts: &attempts,
	}
	detail := engine.WorkDetail{
		Work: item,
		Evidence: []engine.Evidence{
			{Kind: intellectEvidenceVerify, Command: "go test ./...", OutputPath: "/tmp/verify.out", ExitCode: &exitCode},
		},
	}

	work := intellectWorkObservation(item, &detail)
	if !work.VerifyFailed || work.VerifySignature != "sig-1" {
		t.Fatalf("work = %+v, want the recorded verification failure", work)
	}
	if work.VerifyOutputRef != "/tmp/verify.out" {
		t.Fatalf("verify output ref = %q, want the recorded output file", work.VerifyOutputRef)
	}
	if !work.LoopBreakerTripped {
		t.Fatalf("work = %+v, want the tripped loop breaker", work)
	}
	if !work.ReviewHighRisk {
		t.Fatalf("work = %+v, want the high risk level of the item", work)
	}

	// Without the detail the failure is still reported, only without the output
	// reference, and a passing run reports no failure at all.
	bare := intellectWorkObservation(item, nil)
	if !bare.VerifyFailed || bare.VerifyOutputRef != "" {
		t.Fatalf("work = %+v, want the failure without an output reference", bare)
	}
	passing := item
	passing.LastErrorSig = ""
	passing.Status = intellect.WorkStatusInProgress
	passing.SameErrorStreak = 0
	passing.MaxVerifyAttempts = nil
	if passed := intellectWorkObservation(passing, nil); passed.VerifyFailed || passed.LoopBreakerTripped {
		t.Fatalf("work = %+v, want no failure and no loop breaker", passed)
	}
}

// TestIntellectLoopBreakerGates pins that a tripped loop breaker becomes a human
// gate, so the human gate rule aggregates it with the pending approvals.
func TestIntellectLoopBreakerGates(t *testing.T) {
	works := []intellect.WorkObservation{
		{
			WorkID: "work-1", ProjectID: "prj", Title: "Blocked work", Priority: "high",
			Status: intellect.WorkStatusBlocked, LoopBreakerTripped: true,
		},
		{WorkID: "work-2", ProjectID: "prj", Status: intellect.WorkStatusInProgress},
		{WorkID: "work-3", ProjectID: "", Status: intellect.WorkStatusBlocked, LoopBreakerTripped: true},
	}
	gates := intellectLoopBreakerGates(works)
	if len(gates) != 1 {
		t.Fatalf("gates = %+v, want only the blocked work of a project", gates)
	}
	gate := gates[0]
	if gate.GateID != "work-1" || gate.Kind != intellect.GateLoopBreaker || gate.Priority != "high" {
		t.Fatalf("gate = %+v, want the loop breaker gate of work-1", gate)
	}
}

// TestIntellectLoopBreakerTripsOnlyOnRepeatedIdenticalFailures pins the mirror
// of the HiveWork blocking condition (hivework/internal/work/verify.go): a
// blocked item whose verification did not repeat one error and whose budget is
// not spent was blocked by a human or a block call, so it is not a loop the
// breaker tripped and stays out of the human gate rule.
func TestIntellectLoopBreakerTripsOnlyOnRepeatedIdenticalFailures(t *testing.T) {
	attempts := 2
	exhausted := 2
	cases := []struct {
		name        string
		item        engine.Work
		wantTripped bool
	}{
		{
			name: "a human blocked the item before any verification",
			item: engine.Work{Status: intellect.WorkStatusBlocked},
		},
		{
			name: "a block call parked an item after one failure",
			item: engine.Work{
				Status:         intellect.WorkStatusBlocked,
				VerifyAttempts: 1, LastErrorSig: "sig-1", SameErrorStreak: 1, MaxVerifyAttempts: &attempts,
			},
		},
		{
			name: "the same failure repeated to the breaker threshold",
			item: engine.Work{
				Status:         intellect.WorkStatusBlocked,
				VerifyAttempts: 3, LastErrorSig: "sig-1", SameErrorStreak: 3, MaxVerifyAttempts: &attempts,
			},
			wantTripped: true,
		},
		{
			name: "the verify budget ran out",
			item: engine.Work{
				Status:         intellect.WorkStatusBlocked,
				VerifyAttempts: 2, LastErrorSig: "sig-1", SameErrorStreak: 1, MaxVerifyAttempts: &exhausted,
			},
			wantTripped: true,
		},
		{
			name: "a blocked item without a failing verification",
			item: engine.Work{
				Status:         intellect.WorkStatusBlocked,
				VerifyAttempts: 2, SameErrorStreak: 0, MaxVerifyAttempts: &exhausted,
			},
		},
		{
			name: "the repeated failure while the item is still in progress",
			item: engine.Work{
				Status:         intellect.WorkStatusInProgress,
				VerifyAttempts: 3, LastErrorSig: "sig-1", SameErrorStreak: 3, MaxVerifyAttempts: &attempts,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := workLoopBreakerTripped(tc.item); got != tc.wantTripped {
				t.Fatalf("workLoopBreakerTripped(%+v) = %t, want %t", tc.item, got, tc.wantTripped)
			}
		})
	}
}

// TestIntellectEventTrackerRemembersTheNewestChangedWork pins the event reader:
// the tracker reports the sessions of the usage reports and the work item the
// newest work.changed event named, and it ignores payloads it cannot read.
func TestIntellectEventTrackerRemembersTheNewestChangedWork(t *testing.T) {
	tracker := newIntellectEventTracker()
	sessions := tracker.track([]gateway.GatewayEvent{
		{Seq: 1, Type: eventUsageReported, Payload: []byte(`{"sessionId":"sess-a"}`)},
		{Seq: 2, Type: eventWorkChanged, Payload: []byte(`{"workId":"work-a"}`)},
		{Seq: 3, Type: eventUsageReported, Payload: []byte("not json")},
		{Seq: 4, Type: eventWorkChanged, Payload: []byte(`{"workId":"work-b"}`)},
	})
	if len(sessions) != 1 || sessions[0] != "sess-a" {
		t.Fatalf("sessions = %v, want the one readable usage report", sessions)
	}
	if got := tracker.scannedSeq(); got != 4 {
		t.Fatalf("scanned seq = %d, want the newest ingested event", got)
	}
	if got := tracker.focusWorkID(); got != "work-b" {
		t.Fatalf("focus = %q, want the work item of the newest work.changed event", got)
	}

	// An older work.changed event cannot take the focus back, and an empty work
	// id names nothing.
	tracker.track([]gateway.GatewayEvent{
		{Seq: 2, Type: eventWorkChanged, Payload: []byte(`{"workId":"work-a"}`)},
		{Seq: 5, Type: eventWorkChanged, Payload: []byte(`{"workId":""}`)},
	})
	if got := tracker.focusWorkID(); got != "work-b" {
		t.Fatalf("focus = %q, want the newest named work item to stay", got)
	}
}

// TestIntellectObservationFocusesTheWorkChangedLast pins the focus signal of
// the daemon: the work store lists by creation time with a bounded page, so the
// item the daemon changed last is taken from the newest work.changed event,
// which names a work item the listing order cannot.
func TestIntellectObservationFocusesTheWorkChangedLast(t *testing.T) {
	started := startTestDaemon(t, nil)
	stopIntellectLoop(t, started.daemon)
	root := t.TempDir()
	var project engine.Project
	call(t, started, client.MethodProjectRegister, map[string]string{"name": "Intellect", "rootPath": root}, &project)

	first := createIntellectWork(t, started, engine.CreateWorkInput{
		ProjectID: project.ID, Title: "First task", ScopePaths: []string{"honeycomb/a"},
	})
	createIntellectWork(t, started, engine.CreateWorkInput{
		ProjectID: project.ID, Title: "Second task", ScopePaths: []string{"honeycomb/b"},
	})
	createIntellectWork(t, started, engine.CreateWorkInput{
		ProjectID: project.ID, Title: "Third task", ScopePaths: []string{"honeycomb/c"},
	})

	title := "First task, revised"
	var updated engine.Work
	call(t, started, client.MethodWorkUpdate, engine.UpdateWorkInput{
		WorkID: first.WorkID, ExpectedVersion: first.Version, Actor: "claude-code", Title: &title,
	}, &updated)

	observation, err := started.daemon.intellectObservation(testContext(t), newIntellectEventTracker())
	if err != nil {
		t.Fatalf("intellectObservation() error = %v", err)
	}
	if len(observation.Work) != 3 {
		t.Fatalf("work items = %d, want the three open items", len(observation.Work))
	}
	if observation.SelectedWorkID != first.WorkID {
		t.Fatalf("selected work = %q, want the work item changed last %q",
			observation.SelectedWorkID, first.WorkID)
	}
	if observation.SelectionConfirmed {
		t.Fatal("selection confirmed = true, want the focus to stay unconfirmed")
	}
}

// TestIntellectFocusWorkIDFallsBackToTheNewestUpdate pins the fallback of the
// focus: without a work.changed event, or when the event names a work item the
// listing does not carry, the newest update time of the listing decides.
func TestIntellectFocusWorkIDFallsBackToTheNewestUpdate(t *testing.T) {
	items := []engine.Work{
		{WorkID: "work-a", UpdatedAt: time.Unix(100, 0)},
		{WorkID: "work-b", UpdatedAt: time.Unix(200, 0)},
	}
	if got := intellectFocusWorkID(items, "work-a"); got != "work-a" {
		t.Fatalf("focus = %q, want the work item the event named", got)
	}
	if got := intellectFocusWorkID(items, ""); got != "work-b" {
		t.Fatalf("focus = %q, want the newest updated work item without an event", got)
	}
	if got := intellectFocusWorkID(items, "work-gone"); got != "work-b" {
		t.Fatalf("focus = %q, want the newest updated work item when the event names an unlisted one", got)
	}
}

// TestIntellectDirectivesReachAClientOverTheSocket pins the whole path a desktop
// client walks: the bridge evaluates, the directive lands in the event log, and
// the client reads it back through events.list.
func TestIntellectDirectivesReachAClientOverTheSocket(t *testing.T) {
	started := startTestDaemon(t, nil)
	root := t.TempDir()
	var project engine.Project
	call(t, started, client.MethodProjectRegister, map[string]string{"name": "Intellect", "rootPath": root}, &project)
	createIntellectWork(t, started, engine.CreateWorkInput{
		ProjectID: project.ID, Title: "First task", ScopePaths: []string{"honeycomb/a"},
	})
	createIntellectWork(t, started, engine.CreateWorkInput{
		ProjectID: project.ID, Title: "Second task", ScopePaths: []string{"honeycomb/b"},
	})

	stopIntellectLoop(t, started.daemon)
	before := started.daemon.events.LastSeq()
	if published := manualBridge(started.daemon).evaluateOnce(testContext(t)); len(published) != 1 {
		t.Fatalf("published = %d, want the parallel batch directive", len(published))
	}

	events, err := started.client.ListEvents(testContext(t), before)
	if err != nil {
		t.Fatalf("ListEvents() error = %v", err)
	}
	found := 0
	for _, event := range events {
		if event.Type != string(protocol.GenUIEventIntellectDirective) {
			continue
		}
		found++
		var directive protocol.IntellectDirective
		if err := json.Unmarshal(event.Payload, &directive); err != nil {
			t.Fatalf("decode directive payload: %v (%s)", err, event.Payload)
		}
		if err := directive.Validate(); err != nil {
			t.Fatalf("directive %+v is invalid: %v", directive, err)
		}
		if directive.RuleID != intellect.RuleDisjointBatchReady {
			t.Fatalf("rule = %q, want %q", directive.RuleID, intellect.RuleDisjointBatchReady)
		}
	}
	if found != 1 {
		t.Fatalf("intellect.directive events = %d, want 1", found)
	}
}

// createIntellectWork creates one work item through the socket.
func createIntellectWork(t *testing.T, started *testDaemon, input engine.CreateWorkInput) engine.Work {
	t.Helper()
	var work engine.Work
	call(t, started, client.MethodWorkCreate, input, &work)
	if work.WorkID == "" {
		t.Fatalf("work.create = %+v, want a created work item", work)
	}
	return work
}
