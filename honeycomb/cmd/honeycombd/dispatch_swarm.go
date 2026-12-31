package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// A swarm is one conversation that hands out many tasks at once: a wave of
// WorkBee workers that each own a slice of the work, or a few heavy peer agents
// beside them. This is the part of the daemon that keeps such a wave inside its
// concurrency quota, that refuses a wave whose tasks would write the same file,
// and that waits for a whole wave with one call instead of one task at a time.
//
// The two pools are independent. A WorkBee worker takes a slot of the WorkBee
// pool alone and a peer agent takes one of the peer pool alone, so a wave of
// sixteen workers never waits behind a peer agent and never takes the slot a
// peer agent could have used.
//
// Nothing here loosens the rule that work is handed on once: every swarm call
// goes through dispatchCall, so a conversation that was handed out itself hands
// out no swarm either.

// The swarm methods the dispatch server calls on the local socket. They are of
// no use to anybody without a token, so they are no part of the client package.
const (
	methodDispatchStartBatch = "dispatch.startBatch"
	methodDispatchWaitMany   = "dispatch.waitMany"
)

// Bounds and words of a swarm call.
const (
	// maxBatchTasks is how many tasks one batch may hold, whatever the pools
	// allow. A wave that does not fit into one call is two waves, and a wave
	// that holds more than one conversation may run in the pool of its agents
	// is refused as well: the quota of the conversation, not this bound, is
	// what a caller meets first.
	maxBatchTasks = 20
	// workBeeAgentID is the id of the WorkBee agent: the one agent that works in
	// the WorkBee pool. Every other agent is a peer agent.
	workBeeAgentID = "workbee"
	// swarmWaitAny returns as soon as one watched task has settled.
	swarmWaitAny = "any"
	// swarmWaitAll returns once every watched task has settled.
	swarmWaitAll = "all"
	// swarmNoteTaskGone is what a wait says about a task the user deleted.
	swarmNoteTaskGone = "the user deleted this task, so it does not run any more"
)

// swarmPool names one of the two concurrency pools of a swarm.
type swarmPool string

const (
	// swarmPoolWorkBee holds the WorkBee workers: cheap, numerous, and counted
	// apart from the heavy agents.
	swarmPoolWorkBee swarmPool = "workbee"
	// swarmPoolPeer holds every other agent, which is a heavy peer.
	swarmPoolPeer swarmPool = "peer"
)

// swarmPoolOf names the pool an agent works in.
func swarmPoolOf(agent string) swarmPool {
	if strings.EqualFold(strings.TrimSpace(agent), workBeeAgentID) {
		return swarmPoolWorkBee
	}
	return swarmPoolPeer
}

// swarmScope is what one task of a batch may touch, and in which project. Scope
// paths are relative to the folder of their project, so the same words in two
// projects are two different files.
type swarmScope struct {
	projectID  string
	scopePaths []string
}

// swarmTracker keeps the two-pool quota of one daemon, the slots that are held
// for tasks that have not started yet, and the scope paths of the tasks a batch
// started. The pools are counted apart: what the WorkBee pool holds says nothing
// about the peer pool and the other way round.
type swarmTracker struct {
	mu sync.Mutex
	// quota is the two-pool concurrency quota, in its normalized form.
	quota protocol.SwarmConcurrencyPolicy
	// held counts the slots reserved for tasks that have not started yet, by
	// pool and then by the session that handed the task out.
	held map[swarmPool]map[string]int
	// scopes are the paths every task of a batch may touch, by the session of
	// the task, so a later batch is refused before it starts.
	scopes map[string]swarmScope
}

func newSwarmTracker() *swarmTracker {
	return &swarmTracker{
		quota:  protocol.DefaultSwarmConcurrencyPolicy(),
		held:   map[swarmPool]map[string]int{},
		scopes: map[string]swarmScope{},
	}
}

// swarmTrackers holds the swarm tracker of every dispatcher. A dispatcher is
// made once per daemon and lives as long as it does, so the map stays small, and
// it lives here so the two-pool quota needs no field of its own in the
// dispatcher.
var swarmTrackers sync.Map

// swarm returns the two-pool quota tracker of a dispatcher, making it the first
// time it is asked for.
func (r *dispatcher) swarm() *swarmTracker {
	if found, ok := swarmTrackers.Load(r); ok {
		return found.(*swarmTracker)
	}
	created, _ := swarmTrackers.LoadOrStore(r, newSwarmTracker())
	return created.(*swarmTracker)
}

// policy returns the quota as the daemon holds it.
func (t *swarmTracker) policy() protocol.SwarmConcurrencyPolicy {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.quota
}

// setPolicy replaces the quota. A quota the protocol does not allow is refused
// whole, so the daemon never holds a value it would not enforce.
func (t *swarmTracker) setPolicy(p protocol.SwarmConcurrencyPolicy) error {
	if err := p.Validate(); err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.quota = p.Normalize()
	return nil
}

// limits returns the quota of one session and the quota of all sessions of one
// pool. The caller holds the mutex.
func (t *swarmTracker) limits(pool swarmPool) (perSession, overall int) {
	return swarmLimits(t.quota, pool)
}

// swarmLimits reads the two bounds of one pool out of a quota.
func swarmLimits(quota protocol.SwarmConcurrencyPolicy, pool swarmPool) (perSession, overall int) {
	if pool == swarmPoolWorkBee {
		return quota.WorkBeePerSession, quota.WorkBeeOverall
	}
	return quota.PeerPerSession, quota.PeerOverall
}

// take reserves one slot of a pool for a task of a session, or says why not.
// busy counts the tasks of the pool that work right now, by the session that
// handed them out. A task that works counts, whoever it works for.
func (t *swarmTracker) take(pool swarmPool, parentID string, busy map[string]int) (*swarmSlot, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	perSession, overall := t.limits(pool)
	own, all := busy[parentID]+t.held[pool][parentID], 0
	for _, count := range busy {
		all += count
	}
	for _, count := range t.held[pool] {
		all += count
	}
	switch {
	case own >= perSession:
		return nil, refused(fmt.Errorf("%d tasks of this conversation work already in the %s pool, which is as many as may at a time; wait for one of them or stop one", own, pool))
	case all >= overall:
		return nil, refused(fmt.Errorf("%d tasks work already in the %s pool in all conversations together, which is as many as may at a time; try again when one has ended", all, pool))
	}
	if t.held[pool] == nil {
		t.held[pool] = map[string]int{}
	}
	t.held[pool][parentID]++
	return &swarmSlot{tracker: t, pool: pool, parentID: parentID, held: true}, nil
}

// give gives one slot of a pool back.
func (t *swarmTracker) give(pool swarmPool, parentID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.held[pool] == nil {
		return
	}
	if t.held[pool][parentID]--; t.held[pool][parentID] <= 0 {
		delete(t.held[pool], parentID)
	}
}

// heldCounts returns how many slots of every pool are held right now.
func (t *swarmTracker) heldCounts() map[swarmPool]int {
	t.mu.Lock()
	defer t.mu.Unlock()
	counts := map[swarmPool]int{}
	for pool, byParent := range t.held {
		for _, count := range byParent {
			counts[pool] += count
		}
	}
	return counts
}

// recordScope remembers what a task of a batch may touch, so the next batch can
// be checked against it.
func (t *swarmTracker) recordScope(taskID, projectID string, scopePaths []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.scopes[taskID] = swarmScope{projectID: projectID, scopePaths: slices.Clone(scopePaths)}
}

// liveScopes returns the scopes of the tasks that still work, and drops the ones
// of tasks that do not: their files are free again.
func (t *swarmTracker) liveScopes(working map[string]bool) map[string]swarmScope {
	t.mu.Lock()
	defer t.mu.Unlock()
	live := make(map[string]swarmScope, len(t.scopes))
	for id, scope := range t.scopes {
		if !working[id] {
			delete(t.scopes, id)
			continue
		}
		live[id] = scope
	}
	return live
}

// swarmSlot is one place of a task in the pool of its agent. It is taken before
// the session of the task is made, so a batch never starts more tasks than its
// pool allows, and it is given back once the task works or once it failed.
type swarmSlot struct {
	tracker  *swarmTracker
	pool     swarmPool
	parentID string
	held     bool
}

// release gives the slot back, once.
func (s *swarmSlot) release() {
	if s == nil || !s.held {
		return
	}
	s.held = false
	s.tracker.give(s.pool, s.parentID)
}

// swarmPlaces are the places of one batch: the place the dispatcher counts and
// the slot the pool counts, one of each per task, taken together and given back
// together.
type swarmPlaces struct {
	// places holds the place of every task of the batch, in the order of the
	// tasks.
	places []*place
	// slots holds the slot of every task in its pool, in the same order. A task
	// that only reads holds none, so its entry stays nil.
	slots []*swarmSlot
}

// swarmBusy counts the tasks that work right now, by pool and then by the
// session that handed them out.
func (d *Daemon) swarmBusy() map[swarmPool]map[string]int {
	busy := map[swarmPool]map[string]int{}
	working := d.workingSessions()
	for _, task := range d.sessions.HandedOut() {
		if !working[task.ID] {
			continue
		}
		pool := swarmPoolOf(task.Agent)
		if busy[pool] == nil {
			busy[pool] = map[string]int{}
		}
		busy[pool][task.ParentID]++
	}
	return busy
}

// workingSessions names the sessions whose agent is inside a turn right now.
func (d *Daemon) workingSessions() map[string]bool {
	if d.agents == nil {
		return map[string]bool{}
	}
	return d.agents.Busy()
}

// reserveSwarm reserves one slot per task of a batch, all of them or none. The
// caller holds the mutex of the dispatcher, so no other start slips between the
// count and the reservation.
func (d *Daemon) reserveSwarm(parentID string, pools []swarmPool) ([]*swarmSlot, error) {
	busy := d.swarmBusy()
	slots := make([]*swarmSlot, 0, len(pools))
	for _, pool := range pools {
		slot, err := d.dispatch.swarm().take(pool, parentID, busy[pool])
		if err != nil {
			for _, taken := range slots {
				taken.release()
			}
			return nil, err
		}
		slots = append(slots, slot)
	}
	return slots, nil
}

// takeSwarmPlaces takes a place and a slot for every task of a batch, all of
// them or none. It is the swarm counterpart of takePlace: a wave of WorkBee
// workers is counted in the WorkBee pool alone, so it neither waits behind a
// peer agent nor takes a slot a peer agent could have used.
func (d *Daemon) takeSwarmPlaces(parentID string, plans []swarmPlan) (*swarmPlaces, error) {
	d.dispatch.mu.Lock()
	defer d.dispatch.mu.Unlock()
	if d.stopping(parentID) {
		return nil, refused(errParentStopped)
	}
	if _, deleting := d.deleting.Load(parentID); deleting {
		return nil, refused(errParentBeingDeleted)
	}
	pools := make([]swarmPool, 0, len(plans))
	for _, plan := range plans {
		if plan.readOnly {
			// A task that only reads writes nothing, so it waits for no slot of
			// the pool of its agent and holds none of it.
			continue
		}
		pools = append(pools, plan.pool)
	}
	slots, err := d.reserveSwarm(parentID, pools)
	if err != nil {
		return nil, err
	}
	taken := &swarmPlaces{slots: make([]*swarmSlot, len(plans))}
	at := 0
	for i, plan := range plans {
		if plan.readOnly {
			continue
		}
		taken.slots[i], at = slots[at], at+1
	}
	for range plans {
		taken.places = append(taken.places, &place{parentID: parentID, stops: d.dispatch.stops[parentID], held: true})
	}
	d.dispatch.starting[parentID] += len(plans)
	return taken, nil
}

// releaseSwarmPlace gives the place and the slot of the task at index i back. A
// place addTask gave back already is not given back twice.
func (d *Daemon) releaseSwarmPlace(taken *swarmPlaces, i int) {
	d.dispatch.mu.Lock()
	defer d.dispatch.mu.Unlock()
	d.dispatch.leave(taken.places[i])
	taken.slots[i].release()
}

// releaseSwarmPlaces gives back everything a batch still holds. A task that
// started gave its own back already and a task that failed gives its back here,
// so no slot of a batch outlives the batch.
func (d *Daemon) releaseSwarmPlaces(taken *swarmPlaces) {
	for i := range taken.places {
		d.releaseSwarmPlace(taken, i)
	}
}

// swarmUsage reports what both pools hold right now: the tasks that work, the
// slots held for tasks that have not started yet, and the quota of each pool.
func (d *Daemon) swarmUsage() swarmPoolUsage {
	tracker := d.dispatch.swarm()
	busy, held := d.swarmBusy(), tracker.heldCounts()
	quota := tracker.policy()
	return swarmPoolUsage{
		WorkBee: swarmPoolCounts{
			Running: swarmTotal(busy[swarmPoolWorkBee]), Reserved: held[swarmPoolWorkBee],
			LimitPerSession: quota.WorkBeePerSession, LimitOverall: quota.WorkBeeOverall,
		},
		Peer: swarmPoolCounts{
			Running: swarmTotal(busy[swarmPoolPeer]), Reserved: held[swarmPoolPeer],
			LimitPerSession: quota.PeerPerSession, LimitOverall: quota.PeerOverall,
		},
	}
}

// swarmTotal adds up the counts of every session.
func swarmTotal(byParent map[string]int) int {
	total := 0
	for _, count := range byParent {
		total += count
	}
	return total
}

// runningScopedTasks returns the tasks of a project that work right now and that
// a batch gave scope paths to, as the scope tasks a conflict check reads.
func (d *Daemon) runningScopedTasks(projectID string) []protocol.ScopeTask {
	scopes := d.dispatch.swarm().liveScopes(d.workingSessions())
	out := make([]protocol.ScopeTask, 0, len(scopes))
	for _, id := range slices.Sorted(maps.Keys(scopes)) {
		if scope := scopes[id]; scope.projectID == projectID {
			out = append(out, protocol.ScopeTask{ID: id, ScopePaths: scope.scopePaths})
		}
	}
	return out
}

// swarmParams is one swarm call: it carries the token of the conversation that
// makes it, and nothing else about who asks.
type swarmParams interface {
	// dispatchToken is the token the call was made with.
	dispatchToken() string
}

// swarmCall decodes a swarm call and finds the session that makes it. The token
// is read by dispatchCall alone, so a swarm call is refused wherever a task call
// is refused, and a conversation that was handed out itself hands out no swarm
// either.
func (d *Daemon) swarmCall(params json.RawMessage, into swarmParams) (sessionRecord, error) {
	if err := decodeParams(params, into); err != nil {
		return sessionRecord{}, err
	}
	raw, err := json.Marshal(map[string]string{"token": into.dispatchToken()})
	if err != nil {
		return sessionRecord{}, internalError(err)
	}
	_, parent, err := d.dispatchCall(raw)
	return parent, err
}

// swarmBatchParams is the payload of dispatch.startBatch.
type swarmBatchParams struct {
	Token string `json:"token"`
	// Agent is the agent every task of the batch runs on, when the task itself
	// names none. WorkBee when this is empty too.
	Agent string `json:"agent,omitempty"`
	// OwnCopy gives every task a working copy of its own. A task of a batch gets
	// one unless this says otherwise: a wave of agents that write into one folder
	// collides, whatever their scopes say.
	OwnCopy *bool `json:"ownCopy,omitempty"`
	// Tasks are the tasks of the batch, in the order they are started.
	Tasks []swarmTaskParams `json:"tasks"`
}

// dispatchToken is the token the call was made with.
func (p swarmBatchParams) dispatchToken() string { return p.Token }

// swarmTaskParams is one task of a batch.
type swarmTaskParams struct {
	// Agent is the agent of this task. The agent of the batch when left out.
	Agent string `json:"agent,omitempty"`
	// Text is the whole task. The agent sees nothing of the conversation that
	// handed it out.
	Text string `json:"text,omitempty"`
	// Title is the name of the conversation. The first line of the task when
	// left out.
	Title string `json:"title,omitempty"`
	// Model is the model the task runs on. The usual one of the agent when left
	// out.
	Model string `json:"model,omitempty"`
	// OwnCopy gives this task a working copy of its own. The choice of the batch
	// when left out, and never for a task that only reads: such a task changes
	// nothing, so a copy of its own would be cost without a use.
	OwnCopy *bool `json:"ownCopy,omitempty"`
	// ReadOnly hands the task out for reading alone. Its agent works in the folder
	// of the project instead of a working copy of its own, it is read-only while
	// it runs, and it collides with no other task: two tasks that read the same
	// file do not write it.
	ReadOnly bool `json:"readOnly,omitempty"`
	// ScopePaths are the paths the task may touch, as the caller declared them.
	// A task that only reads names none and is still accepted.
	ScopePaths []string `json:"scopePaths,omitempty"`
}

// swarmPlan is one task of a batch once it has been checked: everything its
// start needs and nothing that can still be refused before a slot is held.
type swarmPlan struct {
	// agent is the agent the task runs on.
	agent string
	// pool is the concurrency pool of that agent.
	pool swarmPool
	// title is the name of the conversation.
	title string
	// text is the whole task.
	text string
	// model is the model the task runs on, empty for the usual one.
	model string
	// ownCopy gives the task a working copy of its own.
	ownCopy bool
	// readOnly hands the task out for reading alone, so it never gets a working
	// copy of its own and takes part in no scope conflict.
	readOnly bool
	// scopePaths are the paths the task may touch.
	scopePaths []string
}

// swarmTask is one task of a batch as the caller that started it reads it: the
// same fields as every other task, with its place in the batch and the scope it
// declared.
type swarmTask struct {
	dispatchTask
	// Index is the place of the task in the batch, from zero.
	Index int `json:"index"`
	// ScopePaths are the paths the task may touch.
	ScopePaths []string `json:"scope_paths,omitempty"`
}

// swarmBatchFailure says which task of a batch did not start, and why.
type swarmBatchFailure struct {
	// Index is the place of the task in the batch, from zero.
	Index int `json:"index"`
	// Title is the name the task would have had.
	Title string `json:"title,omitempty"`
	// Error says what spoke against the task, in words for the caller.
	Error string `json:"error"`
}

// swarmBatchResult is what a batch answers: every task that started and every
// task that did not, in the order the tasks were given, and what the pools hold
// now.
type swarmBatchResult struct {
	// Tasks are the tasks that started.
	Tasks []swarmTask `json:"tasks"`
	// Failed are the tasks that did not start.
	Failed []swarmBatchFailure `json:"failed,omitempty"`
	// Pool is what both pools hold once the batch is through.
	Pool swarmPoolUsage `json:"pool"`
}

// swarmPoolUsage says what both pools hold right now.
type swarmPoolUsage struct {
	// WorkBee is the WorkBee pool.
	WorkBee swarmPoolCounts `json:"workbee"`
	// Peer is the peer pool.
	Peer swarmPoolCounts `json:"peer"`
}

// swarmPoolCounts are the slots of one pool: what works, what is held for tasks
// that have not started yet, and what the pool allows.
type swarmPoolCounts struct {
	// Running is how many tasks of the pool work right now.
	Running int `json:"running"`
	// Reserved is how many slots are held for tasks that have not started yet.
	Reserved int `json:"reserved"`
	// LimitPerSession is how many tasks of one conversation the pool allows.
	LimitPerSession int `json:"limit_per_session"`
	// LimitOverall is how many tasks the pool allows in all conversations.
	LimitOverall int `json:"limit_overall"`
}

// handleDispatchStartBatch answers dispatch.startBatch: it starts a whole wave of
// tasks with one call, so the wave begins together instead of one task at a
// time.
//
// Nothing starts before the whole batch has been checked. The scope paths of the
// tasks must not overlap, neither among themselves nor with a task of the same
// project that works right now, and every task must fit into the pool of its
// agent. A batch that fails either check is refused whole: no task of it starts
// and no slot is held.
func (d *Daemon) handleDispatchStartBatch(ctx context.Context, params json.RawMessage) (any, error) {
	var p swarmBatchParams
	parent, err := d.swarmCall(params, &p)
	if err != nil {
		return nil, err
	}
	// The token has done its work; nothing below keeps it.
	p.Token = ""
	plans, err := d.swarmPlans(p)
	if err != nil {
		return nil, err
	}
	if err := d.checkSwarmBatchRoom(plans); err != nil {
		return nil, err
	}
	if err := d.checkSwarmScopes(parent, plans); err != nil {
		return nil, err
	}
	// Asking an agent what models it offers takes a moment, so every model is
	// picked before a slot is held: a batch that names a model no agent offers
	// holds nothing and starts nothing.
	options := make([]map[string]string, len(plans))
	for i, plan := range plans {
		if options[i], err = d.pickModel(ctx, plan.agent, d.projectRoot(parent.Session.ProjectID), plan.model); err != nil {
			return nil, err
		}
	}
	baseRef := ""
	if slices.ContainsFunc(plans, func(plan swarmPlan) bool { return plan.ownCopy }) {
		if baseRef, err = d.commitOf(ctx, parent); err != nil {
			return nil, err
		}
	}
	places, err := d.takeSwarmPlaces(parent.Session.ID, plans)
	if err != nil {
		return nil, err
	}
	defer d.releaseSwarmPlaces(places)

	result := swarmBatchResult{Tasks: []swarmTask{}, Failed: []swarmBatchFailure{}}
	for i, plan := range plans {
		task, err := d.startSwarmTask(ctx, parent, plan, options[i], baseRef, places, i)
		if err != nil {
			result.Failed = append(result.Failed, swarmBatchFailure{Index: i, Title: plan.title, Error: spoken(err)})
			continue
		}
		result.Tasks = append(result.Tasks, task)
	}
	result.Pool = d.swarmUsage()
	return result, nil
}

// swarmPlans checks the shape of a batch before anything of it is started and
// turns it into one plan per task. Every task gets the agent it names, or the
// agent of the batch, or WorkBee; a working copy of its own unless it says
// otherwise; and a scope list, without which a swarm item cannot be checked
// against its siblings.
func (d *Daemon) swarmPlans(p swarmBatchParams) ([]swarmPlan, error) {
	if len(p.Tasks) == 0 {
		return nil, invalidParams("a batch holds at least one task")
	}
	if len(p.Tasks) > maxBatchTasks {
		return nil, invalidParams("a batch holds at most %d tasks (got %d); split the wave in two", maxBatchTasks, len(p.Tasks))
	}
	plans := make([]swarmPlan, 0, len(p.Tasks))
	for i, task := range p.Tasks {
		plan, err := d.swarmPlan(p, i, task)
		if err != nil {
			return nil, err
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

// checkSwarmBatchRoom refuses a batch that holds more tasks of one pool than a
// conversation may run in it at a time. The bound of a call is not the only one
// a wave meets: a batch of seventeen WorkBee workers does not fit into the
// sixteen a conversation may run by default, so the caller is told before any
// slot is asked for instead of meeting the refusal of the pool.
//
// A task that only reads takes no slot of its pool, so it is counted in no
// bound; a task of the peer pool is counted against the peer quota alone.
func (d *Daemon) checkSwarmBatchRoom(plans []swarmPlan) error {
	counts := map[swarmPool]int{}
	for _, plan := range plans {
		if plan.readOnly {
			continue
		}
		counts[plan.pool]++
	}
	quota := d.dispatch.swarm().policy()
	for _, pool := range []swarmPool{swarmPoolWorkBee, swarmPoolPeer} {
		perSession, _ := swarmLimits(quota, pool)
		if counts[pool] > perSession {
			return refused(fmt.Errorf("a batch from one conversation holds at most %d tasks in the %s pool at a time, which is what the conversation may run there; this one holds %d, so split the wave in two or raise the quota", perSession, pool, counts[pool]))
		}
	}
	return nil
}

// swarmPlan checks one task of a batch.
func (d *Daemon) swarmPlan(p swarmBatchParams, i int, task swarmTaskParams) (swarmPlan, error) {
	label := swarmBatchLabel(i)
	agent := swarmFirstText(task.Agent, p.Agent, workBeeAgentID)
	if err := d.checkDispatchAgent(agent); err != nil {
		return swarmPlan{}, invalidParams("the task %s: %s", label, spoken(err))
	}
	if err := checkTaskText(task.Text); err != nil {
		return swarmPlan{}, invalidParams("the task %s: %s", label, spoken(err))
	}
	scopes := swarmScopePaths(task.ScopePaths)
	if len(scopes) == 0 && !task.ReadOnly {
		return swarmPlan{}, invalidParams("the task %s names no scope paths; a task of a batch says which paths it may touch, so the batch can be checked for two tasks writing the same file", label)
	}
	// A task that only reads is never given a working copy of its own, whatever
	// the caller asked for: it changes nothing, so a copy costs disk and a branch
	// for nothing.
	ownCopy := !task.ReadOnly && swarmOwnCopy(task.OwnCopy, p.OwnCopy)
	return swarmPlan{
		agent: agent, pool: swarmPoolOf(agent),
		title: taskTitle(task.Title, task.Text), text: task.Text,
		model:      strings.TrimSpace(task.Model),
		ownCopy:    ownCopy,
		readOnly:   task.ReadOnly,
		scopePaths: scopes,
	}, nil
}

// swarmBatchLabel names the task at index i of a batch. It can not be mistaken
// for the id of a task, which is a conversation of its own.
func swarmBatchLabel(i int) string {
	return "#" + strconv.Itoa(i)
}

// swarmFirstText returns the first text that is not empty.
func swarmFirstText(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// swarmScopePaths tidies the scope paths a caller declared, dropping the empty
// ones. The order stays the order the caller wrote them in, so a conflict names
// the paths as they were given.
func swarmScopePaths(declared []string) []string {
	out := make([]string, 0, len(declared))
	for _, path := range declared {
		if trimmed := strings.TrimSpace(path); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// swarmOwnCopy says whether a task gets a working copy of its own. A task of a
// batch does unless it says otherwise: a wave of agents that write into one
// folder collides, whatever their scopes say.
func swarmOwnCopy(task, batch *bool) bool {
	switch {
	case task != nil:
		return *task
	case batch != nil:
		return *batch
	}
	return true
}

// checkSwarmScopes refuses a batch whose tasks could write the same file. Two
// tasks of the batch that touch one file are refused, and so is a task that
// touches a file a task of the same project works on right now: the point of a
// swarm is that its workers never collide, and a collision found before the wave
// starts costs nothing.
//
// Every pair is named, so a caller reshapes the whole batch in one go instead of
// one refusal at a time.
func (d *Daemon) checkSwarmScopes(parent sessionRecord, plans []swarmPlan) error {
	labels := make(map[string]bool, len(plans))
	tasks := make([]protocol.ScopeTask, 0, len(plans))
	for i, plan := range plans {
		if plan.readOnly {
			// A task that only reads writes nothing, so two of them reading the
			// same file are no collision at all.
			continue
		}
		label := swarmBatchLabel(i)
		labels[label] = true
		tasks = append(tasks, protocol.ScopeTask{ID: label, Title: plan.title, ScopePaths: plan.scopePaths})
	}
	// The tasks that work right now take part in the same question. Only the
	// ones of this project are compared: a scope path is relative to the folder
	// of its project, so the same words in two projects are two files.
	tasks = append(tasks, d.runningScopedTasks(parent.Session.ProjectID)...)
	conflicts := make([]protocol.ScopeConflict, 0, len(tasks))
	for _, conflict := range protocol.FindScopeConflicts(tasks) {
		if labels[conflict.TaskA] || labels[conflict.TaskB] {
			conflicts = append(conflicts, conflict)
		}
	}
	if len(conflicts) == 0 {
		return nil
	}
	return refused(fmt.Errorf("the batch was refused, because no two tasks may touch the same file: %s", swarmConflictText(conflicts)))
}

// swarmConflictText words the pairs a batch was refused for.
func swarmConflictText(conflicts []protocol.ScopeConflict) string {
	parts := make([]string, 0, len(conflicts))
	for _, conflict := range conflicts {
		if conflict.PathA == conflict.PathB {
			parts = append(parts, fmt.Sprintf("%s and %s both touch %q (%s)", conflict.TaskA, conflict.TaskB, conflict.PathA, conflict.Reason))
			continue
		}
		parts = append(parts, fmt.Sprintf("%s touches %q and %s touches %q (%s)", conflict.TaskA, conflict.PathA, conflict.TaskB, conflict.PathB, conflict.Reason))
	}
	return strings.Join(parts, "; ")
}

// startSwarmTask opens the session of one task of a batch and sends it the task.
// The place and the slot of the task go back whatever happens: a task that works
// counts through the sessions that work, and one that never started holds
// nothing.
func (d *Daemon) startSwarmTask(ctx context.Context, parent sessionRecord, plan swarmPlan, options map[string]string, baseRef string, places *swarmPlaces, i int) (swarmTask, error) {
	defer d.releaseSwarmPlace(places, i)
	in := client.SessionCreate{
		ProjectID: parent.Session.ProjectID, Title: plan.title, Agent: plan.agent,
		Options: options, Worktree: plan.ownCopy, ParentID: parent.Session.ID,
	}
	if plan.ownCopy {
		in.BaseRef = baseRef
	}
	opening, err := d.prepareSession(ctx, in)
	if err != nil {
		return swarmTask{}, err
	}
	if plan.readOnly {
		// The mark has to be there before the first message, because that message
		// is what starts the agent of the task: a task that only reads starts
		// read-only, and nothing of it can be changed afterwards.
		d.markReadOnlySession(opening.session.ID)
	}
	message, err := d.addTask(ctx, parent, opening, places.places[i], plan.text)
	if err != nil {
		return swarmTask{}, err
	}
	if !plan.readOnly {
		d.dispatch.swarm().recordScope(message.SessionID, parent.Session.ProjectID, plan.scopePaths)
	}
	task, err := d.taskNow(message.SessionID)
	if err != nil {
		return swarmTask{}, err
	}
	d.logger.Info("work handed out in a batch", "session", parent.Session.ID, "task", message.SessionID, "agent", plan.agent)
	return swarmTask{dispatchTask: task, Index: i, ScopePaths: plan.scopePaths}, nil
}

// swarmWaitParams is the payload of dispatch.waitMany.
type swarmWaitParams struct {
	Token string `json:"token"`
	// TaskIDs names the tasks to wait for. Every task of the conversation that
	// works right now is waited for when this is empty.
	TaskIDs []string `json:"taskIds,omitempty"`
	// Mode is any (the default) or all.
	Mode string `json:"mode,omitempty"`
	// WaitSeconds bounds the wait.
	WaitSeconds int `json:"waitSeconds,omitempty"`
}

// dispatchToken is the token the call was made with.
func (p swarmWaitParams) dispatchToken() string { return p.Token }

// swarmWaitResult is what a wait answers: every watched task as it is, and the
// ones that still work.
type swarmWaitResult struct {
	// Mode is the mode the wait ran with.
	Mode string `json:"mode"`
	// Settled reports whether the wait ended because the tasks settled, and not
	// because the time was up.
	Settled bool `json:"settled"`
	// Tasks are the watched tasks, in the order they were watched.
	Tasks []dispatchTask `json:"tasks"`
	// Running names the tasks that have not settled yet: the ones that work and
	// the ones that wait for the user.
	Running []string `json:"running,omitempty"`
}

// handleDispatchWaitMany answers dispatch.waitMany: it waits for a whole list of
// tasks at once, so an agent that handed out a wave neither walks the list one
// task at a time nor polls in a loop.
//
// With mode any the call returns as soon as one of the tasks has settled, and
// with mode all once every one of them has, or when the time is up. A task that
// rests, that failed, that was stopped or that the user deleted does not run any
// more, so it has settled. A task that waits for the user has not: its agent
// goes on as soon as the answer comes, so the wait keeps watching it, the same
// way a wait of get_task does.
func (d *Daemon) handleDispatchWaitMany(ctx context.Context, params json.RawMessage) (any, error) {
	var p swarmWaitParams
	parent, err := d.swarmCall(params, &p)
	if err != nil {
		return nil, err
	}
	// The token has done its work; nothing below keeps it.
	p.Token = ""
	mode := strings.ToLower(strings.TrimSpace(p.Mode))
	if mode == "" {
		mode = swarmWaitAny
	}
	if mode != swarmWaitAny && mode != swarmWaitAll {
		return nil, invalidParams("the mode of a wait is %q or %q (got %q)", swarmWaitAny, swarmWaitAll, p.Mode)
	}
	ids, err := d.swarmWatchList(parent, p.TaskIDs)
	if err != nil {
		return nil, err
	}
	longest := int(maxTaskWait / time.Second)
	return d.waitForTasks(ctx, ids, mode, time.Duration(min(max(p.WaitSeconds, 0), longest))*time.Second)
}

// swarmWatchList names the tasks a wait watches: the ones the caller named, or
// every task of the conversation that works right now when it named none.
func (d *Daemon) swarmWatchList(parent sessionRecord, named []string) ([]string, error) {
	if len(named) == 0 {
		ids := []string{}
		for _, child := range d.sessions.Children(parent.Session.ID) {
			// A task that has already settled is nothing to wait for: one that
			// works still counts, and so does one that waits for the user, whose
			// agent goes on once the answer comes.
			if task, err := d.taskNow(child.ID); err == nil && (task.Status == taskRunning || task.Status == taskWaiting) {
				ids = append(ids, child.ID)
			}
		}
		return ids, nil
	}
	ids := make([]string, 0, len(named))
	seen := make(map[string]bool, len(named))
	for _, id := range named {
		task, err := d.ownTask(parent, id)
		if err != nil {
			return nil, err
		}
		if seen[task.ID] {
			continue
		}
		seen[task.ID] = true
		ids = append(ids, task.ID)
	}
	return ids, nil
}

// waitForTasks waits until one task of the list has settled, until every one of
// them has, or until the time is up.
func (d *Daemon) waitForTasks(ctx context.Context, ids []string, mode string, wait time.Duration) (swarmWaitResult, error) {
	enough := time.NewTimer(wait)
	defer enough.Stop()
	for {
		// The channels come before the look, so a change between the two counts.
		wake, stop := d.dispatch.swarmWakeup(ids)
		tasks, running, err := d.swarmStates(ids)
		if err != nil {
			stop()
			return swarmWaitResult{}, err
		}
		settled := len(running) == 0 || mode == swarmWaitAny && len(running) < len(ids)
		if settled || wait <= 0 {
			stop()
			return swarmWaitResult{Mode: mode, Settled: settled, Tasks: tasks, Running: running}, nil
		}
		select {
		case <-wake:
		case <-enough.C:
			wait = 0
		case <-ctx.Done():
			stop()
			return swarmWaitResult{}, ctx.Err()
		case <-d.dispatch.ctx.Done():
			stop()
			return swarmWaitResult{}, refused(errClosing)
		}
		stop()
	}
}

// swarmStates reads every watched task as it is and names the ones that have
// not settled yet: a task that works, and a task that waits for the user in its
// own conversation, whose agent goes on as soon as the answer comes. A task
// whose conversation the user deleted is gone and works no more.
func (d *Daemon) swarmStates(ids []string) (tasks []dispatchTask, running []string, err error) {
	tasks = make([]dispatchTask, 0, len(ids))
	running = []string{}
	for _, id := range ids {
		task, err := d.taskNow(id)
		if err != nil {
			if !d.taskGone(id) {
				return nil, nil, err
			}
			task = dispatchTask{TaskID: id, Status: taskIdle, Note: swarmNoteTaskGone}
		}
		if task.Status == taskRunning || task.Status == taskWaiting {
			running = append(running, id)
		}
		tasks = append(tasks, task)
	}
	return tasks, running, nil
}

// swarmWakeup returns a channel that closes with the next change of any of the
// sessions, and a function that stops watching. It is how one wait follows a
// whole wave without polling: every session keeps its own channel, and the first
// one to change wakes the wait.
func (r *dispatcher) swarmWakeup(ids []string) (<-chan struct{}, func()) {
	wake, stop := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var watching sync.WaitGroup
	for _, id := range ids {
		changed := r.next(id)
		watching.Add(1)
		go func() {
			defer watching.Done()
			select {
			case <-changed:
				once.Do(func() { close(wake) })
			case <-stop:
			}
		}()
	}
	return wake, func() {
		close(stop)
		watching.Wait()
	}
}

// handleSwarmQuotaGet answers with the live two-pool quota enforced by the
// swarm tracker and the hard ceilings of both pools.
func (d *Daemon) handleSwarmQuotaGet(_ context.Context, _ json.RawMessage) (any, error) {
	return d.swarmQuotaView(), nil
}

// swarmQuotaView is the quota as the swarm tracker holds it, with the ceilings
// of both pools. The quota a caller sets travels the registered path
// (dispatch.quota.set, handleDispatchQuotaSetNow), which stores it, enforces it
// and publishes it; this view only reports what this boot enforces.
func (d *Daemon) swarmQuotaView() client.DispatchQuotaView {
	view := client.DefaultDispatchQuotaView()
	view.Policy = d.dispatch.swarm().policy()
	return view.Normalized()
}
