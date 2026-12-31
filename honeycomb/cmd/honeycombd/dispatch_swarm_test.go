package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession/agenttest"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// These tests are about a wave of tasks: how the two pools count it, what
// happens to a wave that would write the same file twice, and how one call waits
// for the whole wave.

// swarmDaemon is a daemon whose project is a folder of files and whose agents
// include WorkBee, so a swarm runs both pools without an installed agent.
func swarmDaemon(t *testing.T) *agentDaemon {
	t.Helper()
	d := startAgentDaemon(t)
	declareWorkBeeAgent(t, d.daemon)
	return d
}

// declareWorkBeeAgent makes the agent id "workbee" one of the test agents. The
// catalog is dropped at the same time: the real WorkBee entry would be probed on
// PATH, where a test may not look.
func declareWorkBeeAgent(t *testing.T, d *Daemon) {
	t.Helper()
	d.acp.registry = acp.NewRegistry()
	caps, err := agenttest.Capabilities(workBeeAgentID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.acp.matrix.Register(caps); err != nil {
		t.Fatal(err)
	}
}

// swarmCode reports the JSON-RPC code of an answer a swarm handler gave. The
// handlers are called straight in these tests, so the code is still on the error
// of the gateway, which a caller over the socket reads as a client.RPCError.
func swarmCode(err error) int {
	var answer *gateway.RPCError
	if errors.As(err, &answer) {
		return answer.Code
	}
	return 0
}

// swarmBool is a flag a swarm call may leave out.
func swarmBool(value bool) *bool { return &value }

// swarmStart makes a batch call the way the dispatch server of a parent does.
func swarmStart(t *testing.T, parent *taskCaller, p swarmBatchParams) (swarmBatchResult, error) {
	t.Helper()
	p.Token = parent.token
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	out, err := parent.d.daemon.handleDispatchStartBatch(context.Background(), raw)
	if err != nil {
		return swarmBatchResult{}, err
	}
	result, ok := out.(swarmBatchResult)
	if !ok {
		t.Fatalf("the batch answered %T, want a batch result", out)
	}
	return result, nil
}

// swarmMustStart fails the test unless every task of a batch starts.
func swarmMustStart(t *testing.T, parent *taskCaller, p swarmBatchParams) swarmBatchResult {
	t.Helper()
	result, err := swarmStart(t, parent, p)
	if err != nil {
		t.Fatalf("the batch = %v", err)
	}
	if len(result.Failed) != 0 {
		t.Fatalf("the batch reported %+v, want every task of it started", result.Failed)
	}
	return result
}

// swarmWait makes a wait call the way the dispatch server of a parent does.
func swarmWait(t *testing.T, parent *taskCaller, p swarmWaitParams) (swarmWaitResult, error) {
	t.Helper()
	p.Token = parent.token
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	out, err := parent.d.daemon.handleDispatchWaitMany(context.Background(), raw)
	if err != nil {
		return swarmWaitResult{}, err
	}
	result, ok := out.(swarmWaitResult)
	if !ok {
		t.Fatalf("the wait answered %T, want a wait result", out)
	}
	return result, nil
}

// swarmRunning waits until this many tasks of a pool work.
func (d *agentDaemon) swarmRunning(pool swarmPool, want int) swarmPoolUsage {
	d.t.Helper()
	var usage swarmPoolUsage
	d.until(fmt.Sprintf("%d tasks of the %s pool work", want, pool), func() bool {
		usage = d.daemon.swarmUsage()
		if pool == swarmPoolWorkBee {
			return usage.WorkBee.Running == want
		}
		return usage.Peer.Running == want
	})
	return usage
}

// swarmTasks is a wave of n tasks with scopes that touch nothing of each other.
func swarmTasks(agent, prefix string, n int) []swarmTaskParams {
	tasks := make([]swarmTaskParams, 0, n)
	for i := range n {
		tasks = append(tasks, swarmTaskParams{Agent: agent, Text: "hang", ScopePaths: []string{fmt.Sprintf("%s/%d/**", prefix, i)}})
	}
	return tasks
}

// TestTheTwoPoolsKeepTheirOwnSlots opens a full wave of sixteen WorkBee workers
// and then a full wave of four peer agents: neither wave waits for the other and
// neither takes a slot the other could have used.
func TestTheTwoPoolsKeepTheirOwnSlots(t *testing.T) {
	d := swarmDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	wave := swarmMustStart(t, parent, swarmBatchParams{
		OwnCopy: swarmBool(false), Tasks: swarmTasks("", "worker", protocol.DefaultWorkBeePerSession),
	})
	if len(wave.Tasks) != protocol.DefaultWorkBeePerSession {
		t.Fatalf("the wave started %d tasks, want %d", len(wave.Tasks), protocol.DefaultWorkBeePerSession)
	}
	usage := d.swarmRunning(swarmPoolWorkBee, protocol.DefaultWorkBeePerSession)
	if usage.WorkBee.Reserved != 0 {
		t.Errorf("the wave holds %d reserved slots, want none once its tasks work", usage.WorkBee.Reserved)
	}
	for _, task := range wave.Tasks {
		if task.Agent != workBeeAgentID || task.ScopePaths == nil {
			t.Fatalf("a worker of the wave = %+v, want a WorkBee with its scope", task)
		}
		if now, err := d.daemon.taskNow(task.TaskID); err != nil || now.Status != taskRunning {
			t.Errorf("the worker %s = %+v, %v, want it running", task.TaskID, now, err)
		}
	}

	peers := swarmMustStart(t, parent, swarmBatchParams{
		OwnCopy: swarmBool(false), Tasks: swarmTasks("tester", "peer", protocol.DefaultPeerPerSession),
	})
	if len(peers.Tasks) != protocol.DefaultPeerPerSession {
		t.Fatalf("the peer wave started %d tasks, want %d", len(peers.Tasks), protocol.DefaultPeerPerSession)
	}
	usage = d.swarmRunning(swarmPoolPeer, protocol.DefaultPeerPerSession)
	if usage.WorkBee.Running != protocol.DefaultWorkBeePerSession {
		t.Errorf("the WorkBee pool holds %d working tasks, want %d: a peer wave took no slot of it", usage.WorkBee.Running, protocol.DefaultWorkBeePerSession)
	}
	if usage.Peer.Reserved != 0 {
		t.Errorf("the peer wave holds %d reserved slots, want none", usage.Peer.Reserved)
	}

	// Each pool refuses one more task of its own, and names the pool it counted.
	for name, task := range map[string]swarmTaskParams{
		"peer":    {Agent: "tester", Text: "say hi", ScopePaths: []string{"more-peer/**"}},
		"workbee": {Agent: workBeeAgentID, Text: "say hi", ScopePaths: []string{"more-workbee/**"}},
	} {
		_, err := swarmStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: []swarmTaskParams{task}})
		if swarmCode(err) != codeRefused || !strings.Contains(err.Error(), name+" pool") {
			t.Errorf("one more %s task = %v, want a refusal that names the %s pool", name, err, name)
		}
	}
}

// TestABatchWithOverlappingScopesIsRefusedWhole hands in a wave whose tasks would
// write the same file. Nothing of it starts, and the refusal names the pair.
func TestABatchWithOverlappingScopesIsRefusedWhole(t *testing.T) {
	d := swarmDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	_, err := swarmStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: []swarmTaskParams{
		{Text: "say one", ScopePaths: []string{"honeycomb/cmd/**"}},
		{Text: "say two", ScopePaths: []string{"honeycomb/cmd/honeycombd/dispatch_swarm.go"}},
	}})
	for _, words := range []string{"#0", "#1", "honeycomb/cmd/**", protocol.ScopeConflictGlobOverlap} {
		if swarmCode(err) != codeRefused || !strings.Contains(err.Error(), words) {
			t.Fatalf("the batch = %v, want a refusal that names %q", err, words)
		}
	}
	// One file named by two tasks is the same refusal, for the same reason.
	_, err = swarmStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: []swarmTaskParams{
		{Text: "say one", ScopePaths: []string{"honeycomb/cmd/honeycombd/dispatch.go"}},
		{Text: "say two", ScopePaths: []string{"honeycomb/cmd/honeycombd/dispatch.go"}},
	}})
	if swarmCode(err) != codeRefused || !strings.Contains(err.Error(), protocol.ScopeConflictExactPath) {
		t.Fatalf("two tasks on one file = %v, want a refusal that names %q", err, protocol.ScopeConflictExactPath)
	}
	if children := d.daemon.sessions.Children(parent.session.ID); len(children) != 0 {
		t.Errorf("a refused batch left %+v behind", children)
	}
	if usage := d.daemon.swarmUsage(); usage.WorkBee.Reserved != 0 || usage.WorkBee.Running != 0 {
		t.Errorf("a refused batch holds %+v, want nothing", usage.WorkBee)
	}
}

// TestABatchIsRefusedWhenARunningTaskHoldsTheFiles covers the second half of the
// same rule: a wave does not touch what a task of the same project works on
// right now.
func TestABatchIsRefusedWhenARunningTaskHoldsTheFiles(t *testing.T) {
	d := swarmDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	first := swarmMustStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: []swarmTaskParams{
		{Text: "hang", ScopePaths: []string{"honeycomb/cmd/**"}},
	}})
	d.swarmRunning(swarmPoolWorkBee, 1)
	held := first.Tasks[0].TaskID

	_, err := swarmStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: []swarmTaskParams{
		{Text: "say hi", ScopePaths: []string{"honeycomb/cmd/honeycombd/dispatch_swarm.go"}},
	}})
	if swarmCode(err) != codeRefused || !strings.Contains(err.Error(), held) {
		t.Fatalf("a batch against a task that works = %v, want a refusal that names %s", err, held)
	}
	if children := d.daemon.sessions.Children(parent.session.ID); len(children) != 1 {
		t.Errorf("the conversation handed out %d tasks, want the one that worked", len(children))
	}

	// A path the working task does not hold is still free.
	if _, err := swarmStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: []swarmTaskParams{
		{Text: "say hi", ScopePaths: []string{"hivework/cmd/**"}},
	}}); err != nil {
		t.Errorf("a batch with a scope of its own = %v, want it started", err)
	}
}

// TestABatchThatCannotStartHoldsNoSlot lets every task of a batch fail on the
// working copy it asks for. The pool is as free afterwards as it was before.
func TestABatchThatCannotStartHoldsNoSlot(t *testing.T) {
	d := swarmDaemon(t)
	d.daemon.worktreeGit.Binary = filepath.Join(t.TempDir(), "no-such-git")
	parent := d.callerOf(d.open("Plan the garden"))
	// own_copy is left out, so every task asks for a working copy of its own and
	// the daemon has no git to make one.
	result, err := swarmStart(t, parent, swarmBatchParams{Tasks: []swarmTaskParams{
		{Text: "say hi", ScopePaths: []string{"worker/a.go"}},
		{Text: "say hi", ScopePaths: []string{"worker/b.go"}},
	}})
	if err != nil {
		t.Fatalf("a batch whose tasks cannot start = %v, want the failures reported task by task", err)
	}
	if len(result.Tasks) != 0 || len(result.Failed) != 2 {
		t.Fatalf("the batch = %+v, want two tasks that did not start", result)
	}
	for i, failed := range result.Failed {
		if failed.Index != i || failed.Error == "" {
			t.Errorf("the failure %d = %+v, want its place in the batch and why", i, failed)
		}
	}
	if usage := d.daemon.swarmUsage(); usage.WorkBee.Reserved != 0 || usage.WorkBee.Running != 0 {
		t.Fatalf("the pool holds %+v after a batch that started nothing, want it free", usage.WorkBee)
	}
	if children := d.daemon.sessions.Children(parent.session.ID); len(children) != 0 {
		t.Fatalf("a batch that started nothing left %+v behind", children)
	}

	// The whole pool is still there for a batch that can start.
	next := swarmMustStart(t, parent, swarmBatchParams{
		OwnCopy: swarmBool(false), Tasks: swarmTasks("", "worker", protocol.DefaultWorkBeePerSession),
	})
	if len(next.Tasks) != protocol.DefaultWorkBeePerSession {
		t.Errorf("the next batch started %d tasks, want %d", len(next.Tasks), protocol.DefaultWorkBeePerSession)
	}
}

// TestABatchThatDoesNotFitStartsNothing hands in more tasks than the pool of the
// conversation allows. The whole batch is refused and its slots stay free.
func TestABatchThatDoesNotFitStartsNothing(t *testing.T) {
	d := swarmDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	small := protocol.SwarmConcurrencyPolicy{WorkBeePerSession: 2, WorkBeeOverall: 2, PeerPerSession: 1, PeerOverall: 1}
	if err := d.daemon.dispatch.swarm().setPolicy(small); err != nil {
		t.Fatal(err)
	}
	_, err := swarmStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: swarmTasks("", "worker", 3)})
	if swarmCode(err) != codeRefused || !strings.Contains(err.Error(), "workbee pool") {
		t.Fatalf("a batch of three tasks with room for two = %v, want a refusal", err)
	}
	if children := d.daemon.sessions.Children(parent.session.ID); len(children) != 0 {
		t.Errorf("a batch that did not fit started %+v", children)
	}
	if usage := d.daemon.swarmUsage(); usage.WorkBee.Reserved != 0 {
		t.Fatalf("a batch that did not fit holds %d slots, want none", usage.WorkBee.Reserved)
	}
	if fit := swarmMustStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: swarmTasks("", "worker", 2)}); len(fit.Tasks) != 2 {
		t.Errorf("the batch that fits started %d tasks, want two", len(fit.Tasks))
	}
}

// TestABatchRunsWorkBeeInItsOwnCopyByDefault leaves the agent and the working
// copy of a task out: the task runs on WorkBee, in a working copy of its own.
func TestABatchRunsWorkBeeInItsOwnCopyByDefault(t *testing.T) {
	requireGitForTest(t)
	d := startGardenDaemon(t, nil)
	declareWorkBeeAgent(t, d.daemon)
	parent := d.callerOf(d.open("Plan the garden"))
	result := swarmMustStart(t, parent, swarmBatchParams{Tasks: []swarmTaskParams{
		{Text: "say hi", ScopePaths: []string{"worker/a.go"}},
	}})
	task := result.Tasks[0]
	if task.Agent != workBeeAgentID {
		t.Errorf("the task runs on %q, want %q", task.Agent, workBeeAgentID)
	}
	if task.Folder == "" || task.Branch == "" {
		t.Errorf("the task = %+v, want a working copy and a branch of its own", task)
	}
	if len(task.ScopePaths) != 1 || task.ScopePaths[0] != "worker/a.go" {
		t.Errorf("the scope of the task = %v, want the one it declared", task.ScopePaths)
	}
	if done, err := d.daemon.taskNow(task.TaskID); err != nil || done.Status != taskRunning && done.Status != taskDone {
		t.Errorf("the task = %+v, %v", done, err)
	}
}

// TestABatchNamesTheTaskThatCannotStart hands in one task with nothing to do:
// the whole call is refused before anything of it starts.
func TestABatchNamesTheTaskThatCannotStart(t *testing.T) {
	d := swarmDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	for name, tasks := range map[string][]swarmTaskParams{
		"no text":  {{Text: "  ", ScopePaths: []string{"a/**"}}},
		"no scope": {{Text: "say hi"}},
		"no agent": {{Agent: "nobody", Text: "say hi", ScopePaths: []string{"a/**"}}},
		"no task":  nil,
	} {
		_, err := swarmStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: tasks})
		if swarmCode(err) != codeInvalidParams {
			t.Errorf("a batch with %s = %v, want invalid params", name, err)
		}
	}
	many := swarmTasks("", "worker", maxBatchTasks+1)
	if _, err := swarmStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: many}); swarmCode(err) != codeInvalidParams {
		t.Errorf("a batch of %d tasks = %v, want invalid params", len(many), err)
	}
	if children := d.daemon.sessions.Children(parent.session.ID); len(children) != 0 {
		t.Errorf("a batch that was refused started %+v", children)
	}
}

// TestWaitManyReturnsAtTheFirstSettledTask waits for a wave of two with mode
// any: the task that answers ends the wait and the one that works is named.
func TestWaitManyReturnsAtTheFirstSettledTask(t *testing.T) {
	d := swarmDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	wave := swarmMustStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: []swarmTaskParams{
		{Text: "say hi", ScopePaths: []string{"quick/**"}},
		{Text: "hang", ScopePaths: []string{"slow/**"}},
	}})
	d.swarmRunning(swarmPoolWorkBee, 1)
	began := time.Now()
	result, err := swarmWait(t, parent, swarmWaitParams{
		TaskIDs: []string{wave.Tasks[0].TaskID, wave.Tasks[1].TaskID}, Mode: swarmWaitAny, WaitSeconds: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(began); elapsed > 15*time.Second {
		t.Errorf("the wait took %s, want it to return as soon as a task settles", elapsed)
	}
	if !result.Settled || len(result.Running) != 1 || result.Running[0] != wave.Tasks[1].TaskID {
		t.Fatalf("the wait = %+v, want it settled with the hanging task still running", result)
	}
	if len(result.Tasks) != 2 || result.Tasks[0].Status != taskDone || result.Tasks[0].Result != "hi" {
		t.Fatalf("the settled task = %+v, want its answer", result.Tasks)
	}
}

// TestWaitManyAllWaitsForTheWholeWave waits with mode all: it returns when every
// task has settled, and when the time is up it says so and names what still
// works.
func TestWaitManyAllWaitsForTheWholeWave(t *testing.T) {
	d := swarmDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	wave := swarmMustStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: []swarmTaskParams{
		{Text: "say hi", ScopePaths: []string{"quick/**"}},
		{Text: "say bye", ScopePaths: []string{"also-quick/**"}},
	}})
	ids := []string{wave.Tasks[0].TaskID, wave.Tasks[1].TaskID}
	result, err := swarmWait(t, parent, swarmWaitParams{TaskIDs: ids, Mode: swarmWaitAll, WaitSeconds: 20})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Settled || len(result.Running) != 0 || len(result.Tasks) != 2 {
		t.Fatalf("the wait = %+v, want both tasks settled", result)
	}

	// A task that works keeps the wave open until the time is up.
	slow := swarmMustStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: []swarmTaskParams{
		{Text: "hang", ScopePaths: []string{"slow/**"}},
	}})
	d.swarmRunning(swarmPoolWorkBee, 1)
	began := time.Now()
	timedOut, err := swarmWait(t, parent, swarmWaitParams{TaskIDs: []string{slow.Tasks[0].TaskID}, Mode: swarmWaitAll, WaitSeconds: 1})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(began); elapsed < 500*time.Millisecond {
		t.Errorf("the wait came back after %s, want it to hold out until its time is up", elapsed)
	}
	if timedOut.Settled || len(timedOut.Running) != 1 || timedOut.Running[0] != slow.Tasks[0].TaskID {
		t.Fatalf("the wait = %+v, want it to report the task that still works", timedOut)
	}

	// Once the task is stopped, the same wait settles.
	d.call(client.MethodSessionCancel, map[string]string{"sessionId": slow.Tasks[0].TaskID}, nil)
	d.rest(slow.Tasks[0].TaskID)
	settled, err := swarmWait(t, parent, swarmWaitParams{TaskIDs: []string{slow.Tasks[0].TaskID}, Mode: swarmWaitAll, WaitSeconds: 20})
	if err != nil {
		t.Fatal(err)
	}
	if !settled.Settled || len(settled.Running) != 0 {
		t.Fatalf("the wait after the stop = %+v, want it settled", settled)
	}
}

// TestWaitManyWatchesTheWaveWithoutTaskIDs leaves the list out: the wait follows
// every task of the conversation that works right now.
func TestWaitManyWatchesTheWaveWithoutTaskIDs(t *testing.T) {
	d := swarmDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	wave := swarmMustStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: swarmTasks("", "worker", 2)})
	d.swarmRunning(swarmPoolWorkBee, 2)
	result, err := swarmWait(t, parent, swarmWaitParams{Mode: swarmWaitAll, WaitSeconds: 1})
	if err != nil {
		t.Fatal(err)
	}
	if result.Settled || len(result.Running) != 2 || len(result.Tasks) != 2 {
		t.Fatalf("the wait = %+v, want both tasks of the wave watched", result)
	}
	for i, running := range result.Running {
		if running != wave.Tasks[i].TaskID {
			t.Errorf("the task %d = %s, want %s", i, running, wave.Tasks[i].TaskID)
		}
	}
}

// TestWaitManyRefusesWhatIsNotATaskOfTheConversation covers the list: a task
// somebody else handed out is answered like one that does not exist, and a mode
// that is neither any nor all is refused.
func TestWaitManyRefusesWhatIsNotATaskOfTheConversation(t *testing.T) {
	d := swarmDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	other := d.callerOf(d.open("Plan the roses"))
	theirs := swarmMustStart(t, other, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: []swarmTaskParams{
		{Text: "hang", ScopePaths: []string{"roses/**"}},
	}})
	if _, err := swarmWait(t, parent, swarmWaitParams{TaskIDs: []string{theirs.Tasks[0].TaskID}, Mode: swarmWaitAny, WaitSeconds: 1}); swarmCode(err) != codeNotFound {
		t.Errorf("a wait on the task of another conversation = %v, want not found", err)
	}
	if _, err := swarmWait(t, parent, swarmWaitParams{Mode: "some", WaitSeconds: 1}); swarmCode(err) != codeInvalidParams {
		t.Errorf("a wait with an unknown mode = %v, want invalid params", err)
	}
	if _, err := swarmWait(t, parent, swarmWaitParams{TaskIDs: []string{""}, Mode: swarmWaitAny}); swarmCode(err) != codeInvalidParams {
		t.Errorf("a wait on an empty task id = %v, want invalid params", err)
	}
}

// TestASwarmCallNeedsTheTokenOfItsConversation keeps the two swarm calls behind
// the same rule as every other dispatch call: without a token they answer
// nothing, and a conversation that was handed out itself hands out no swarm.
func TestASwarmCallNeedsTheTokenOfItsConversation(t *testing.T) {
	d := swarmDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	batch := swarmBatchParams{OwnCopy: swarmBool(false), Tasks: swarmTasks("", "worker", 1)}
	for name, p := range map[string]swarmBatchParams{
		"no token":      batch,
		"unknown token": {Token: "not-a-token", Tasks: batch.Tasks, OwnCopy: batch.OwnCopy},
	} {
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.daemon.handleDispatchStartBatch(context.Background(), raw); swarmCode(err) != codeUnauthorized {
			t.Errorf("a batch with %s = %v, want unauthorized", name, err)
		}
		waited, err := json.Marshal(swarmWaitParams{Token: p.Token, Mode: swarmWaitAny})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.daemon.handleDispatchWaitMany(context.Background(), waited); swarmCode(err) != codeUnauthorized {
			t.Errorf("a wait with %s = %v, want unauthorized", name, err)
		}
	}

	// A task that was handed out itself may hand out nothing, the same way.
	wave := swarmMustStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: swarmTasks("", "worker", 1)})
	child := d.callerOf(client.Session{ID: wave.Tasks[0].TaskID})
	if _, err := swarmStart(t, child, batch); swarmCode(err) != codeRefused {
		t.Errorf("a batch handed out by a task = %v, want a refusal", err)
	}
}

// TestTheSwarmQuotaIsReadAndWritten pins the two-pool quota of the daemon: what
// it answers before anything is set, what it refuses, and what it keeps. The
// quota travels the one registered path (dispatch.quota.set), so what is stored
// is also what this boot enforces and what the shells are told.
func TestTheSwarmQuotaIsReadAndWritten(t *testing.T) {
	d := swarmDaemon(t)
	view, err := d.daemon.handleSwarmQuotaGet(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	quota, ok := view.(client.DispatchQuotaView)
	if !ok {
		t.Fatalf("the quota = %T, want a quota view", view)
	}
	if quota.Policy != protocol.DefaultSwarmConcurrencyPolicy() {
		t.Errorf("the quota = %+v, want the default one", quota.Policy)
	}
	if quota.Limits.MaxWorkBeeConcurrency != protocol.MaxWorkBeeConcurrency || quota.Limits.MaxPeerConcurrency != protocol.MaxPeerConcurrency {
		t.Errorf("the limits = %+v, want the ceilings of both pools", quota.Limits)
	}

	bad, err := json.Marshal(protocol.SwarmConcurrencyPolicy{WorkBeePerSession: protocol.MaxWorkBeeConcurrency + 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.daemon.handleDispatchQuotaSetNow(context.Background(), bad); swarmCode(err) != codeInvalidParams {
		t.Errorf("a quota above the ceiling = %v, want invalid params", err)
	}

	want := protocol.SwarmConcurrencyPolicy{WorkBeePerSession: 8, WorkBeeOverall: 12, PeerPerSession: 2, PeerOverall: 4}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	set, err := d.daemon.handleDispatchQuotaSetNow(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := set.(client.DispatchQuotaView); !ok || got.Policy != want {
		t.Errorf("the quota after the set = %+v, want %+v", set, want)
	}
	again, err := d.daemon.handleSwarmQuotaGet(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := again.(client.DispatchQuotaView); !ok || got.Policy != want {
		t.Errorf("the quota the daemon holds = %+v, want %+v", again, want)
	}
}

// TestTheSwarmPoolOfAnAgent pins which pool an agent works in.
func TestTheSwarmPoolOfAnAgent(t *testing.T) {
	for agent, want := range map[string]swarmPool{
		"workbee": swarmPoolWorkBee, " WorkBee ": swarmPoolWorkBee,
		"claude": swarmPoolPeer, "codex": swarmPoolPeer, "": swarmPoolPeer,
	} {
		if got := swarmPoolOf(agent); got != want {
			t.Errorf("swarmPoolOf(%q) = %q, want %q", agent, got, want)
		}
	}
}

// TestABatchHoldsNoMoreThanAConversationMayRunInItsPool pins the bound of a
// batch against the quota of one conversation: a wave wider than what the
// conversation may run in the pool of its agent is refused whole and says which
// bound it broke, and raising the quota is what makes the wider wave fit.
func TestABatchHoldsNoMoreThanAConversationMayRunInItsPool(t *testing.T) {
	d := swarmDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	wide := protocol.DefaultWorkBeePerSession + 1
	_, err := swarmStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: swarmTasks("", "worker", wide)})
	if swarmCode(err) != codeRefused || !strings.Contains(err.Error(), "workbee pool") {
		t.Fatalf("a batch of %d tasks = %v, want a refusal that names the pool", wide, err)
	}
	if want := fmt.Sprintf("holds at most %d tasks", protocol.DefaultWorkBeePerSession); !strings.Contains(err.Error(), want) {
		t.Errorf("the refusal = %v, want it to name the %q a conversation may run", err, want)
	}
	if children := d.daemon.sessions.Children(parent.session.ID); len(children) != 0 {
		t.Fatalf("a batch that was refused started %+v", children)
	}
	if usage := d.daemon.swarmUsage(); usage.WorkBee.Reserved != 0 || usage.WorkBee.Running != 0 {
		t.Fatalf("the pool holds %+v after a refused batch, want it free", usage.WorkBee)
	}

	// The same wave fits once the person raises what a conversation may run.
	raised := protocol.SwarmConcurrencyPolicy{
		WorkBeePerSession: protocol.DefaultWorkBeePerSession + 4, WorkBeeOverall: protocol.DefaultWorkBeeOverall,
		PeerPerSession: protocol.DefaultPeerPerSession, PeerOverall: protocol.DefaultPeerOverall,
	}
	if err := d.daemon.dispatch.swarm().setPolicy(raised); err != nil {
		t.Fatal(err)
	}
	if wave := swarmMustStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: swarmTasks("", "worker", wide)}); len(wave.Tasks) != wide {
		t.Errorf("the batch started %d tasks, want %d", len(wave.Tasks), wide)
	}
}

// TestATaskThatOnlyReadsTakesNoSlotOfItsPool fills the WorkBee pool of a
// conversation and then hands out a wave of tasks that only read: a task that
// reads waits for no slot of the pool, so the wave starts while the pool is
// full and holds none of it.
func TestATaskThatOnlyReadsTakesNoSlotOfItsPool(t *testing.T) {
	d := swarmDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	if err := d.daemon.dispatch.swarm().setPolicy(protocol.SwarmConcurrencyPolicy{
		WorkBeePerSession: 1, WorkBeeOverall: 1, PeerPerSession: 1, PeerOverall: 1,
	}); err != nil {
		t.Fatal(err)
	}
	wave := swarmMustStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: swarmTasks("", "worker", 1)})
	d.swarmRunning(swarmPoolWorkBee, 1)

	// The pool is full: one more task that writes is refused.
	if _, err := swarmStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: swarmTasks("", "writer", 1)}); swarmCode(err) != codeRefused {
		t.Errorf("a task that writes with a full pool = %v, want a refusal", err)
	}
	reads := swarmMustStart(t, parent, swarmBatchParams{Tasks: []swarmTaskParams{
		{Text: "say the roses are red", ReadOnly: true},
		{Text: "say the roses are wet", ReadOnly: true},
	}})
	if len(reads.Tasks) != 2 {
		t.Fatalf("the read-only wave started %d tasks, want two", len(reads.Tasks))
	}
	if usage := d.daemon.swarmUsage(); usage.WorkBee.Reserved != 0 {
		t.Errorf("the read-only wave holds %d slots, want none", usage.WorkBee.Reserved)
	}
	// The one slot of the pool is still the one the writing task holds: the two
	// tasks that only read took none of it.
	if _, err := swarmStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: swarmTasks("", "writer-b", 1)}); swarmCode(err) != codeRefused {
		t.Errorf("a second task that writes with a pool of one = %v, want a refusal", err)
	}
	if len(wave.Tasks) != 1 {
		t.Errorf("the writing wave started %d tasks, want one", len(wave.Tasks))
	}
}

// TestAWaveKeepsWatchingATaskThatAsksTheUser waits for a wave that holds a task
// which asks the user a question: the task has not settled, because its agent
// goes on as soon as the answer comes, so the wait keeps watching until the time
// is up instead of calling the wave settled.
func TestAWaveKeepsWatchingATaskThatAsksTheUser(t *testing.T) {
	d := swarmDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	wave := swarmMustStart(t, parent, swarmBatchParams{OwnCopy: swarmBool(false), Tasks: []swarmTaskParams{
		{Text: "ask", ScopePaths: []string{"worker/a.go"}},
		{Text: "hang", ScopePaths: []string{"worker/b.go"}},
	}})
	awaitPermission(t, d, wave.Tasks[0].TaskID)
	begun := time.Now()
	waited, err := swarmWait(t, parent, swarmWaitParams{Mode: swarmWaitAll, WaitSeconds: 1})
	if err != nil {
		t.Fatalf("the wait = %v", err)
	}
	if waited.Settled {
		t.Errorf("the wait called a wave with a task that asks the user settled: %+v", waited)
	}
	if waited := time.Since(begun); waited < 900*time.Millisecond {
		t.Errorf("the wait ended after %v, want it to watch the whole second", waited)
	}
	if len(waited.Running) != 2 {
		t.Errorf("the tasks that have not settled yet = %v, want both", waited.Running)
	}
}
