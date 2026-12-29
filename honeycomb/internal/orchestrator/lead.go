package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	hive "github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// LeadState is the observable state of one L2 project lead.
type LeadState string

const (
	// LeadStateIdle reports a lead that is awake with nothing in flight.
	LeadStateIdle LeadState = "idle"
	// LeadStateWorking reports a lead that has at least one L3 run in flight.
	LeadStateWorking LeadState = "working"
	// LeadStateFrozen reports a lead that slept after its idle timeout. It wakes
	// again on the next message.
	LeadStateFrozen LeadState = "frozen"
	// LeadStateStopped reports a lead whose actor ended.
	LeadStateStopped LeadState = "stopped"
)

// taskPhase is where one work item sits inside the lead.
type taskPhase string

const (
	phaseWorking   taskPhase = "working"
	phaseReviewing taskPhase = "reviewing"
)

// Escalation reasons a lead reports to the human and the owning bot.
const (
	// ReasonReviewRejects reports a work item rejected too many times in a row.
	ReasonReviewRejects = "review_rejects"
	// ReasonLoopBreaker reports a worker run that tripped its loop breaker.
	ReasonLoopBreaker = "loop_breaker"
	// ReasonQuotaExceeded reports a run canceled by a quota bucket.
	ReasonQuotaExceeded = "quota_exceeded"
	// ReasonReviewerHeterogeneity reports a reviewer refused for sharing the
	// author model or instance.
	ReasonReviewerHeterogeneity = "reviewer_heterogeneity"
	// ReasonKillSwitch reports a dispatch the engaged kill switch refused.
	ReasonKillSwitch = "kill_switch"
)

// TaskStatus is the observable snapshot of one work item the lead is driving.
type TaskStatus struct {
	// WorkID is the work item the task belongs to.
	WorkID string `json:"workId"`
	// Phase is the run the task is waiting for.
	Phase taskPhase `json:"phase"`
	// Attempt counts the worker attempts started for this task.
	Attempt int `json:"attempt"`
	// RunID is the L3 run in flight.
	RunID string `json:"runId,omitempty"`
	// WorkerModel and WorkerInstance name the author of the change.
	WorkerModel    string `json:"workerModel,omitempty"`
	WorkerInstance string `json:"workerInstance,omitempty"`
	// ReviewerModel and ReviewerInstance name the reviewer, when one was started.
	ReviewerModel    string `json:"reviewerModel,omitempty"`
	ReviewerInstance string `json:"reviewerInstance,omitempty"`
	// WorktreePath is the isolated checkout the run works in.
	WorktreePath string `json:"worktreePath,omitempty"`
}

// LeadStatus is the observable snapshot of one L2 project lead.
type LeadStatus struct {
	// ProjectID and DomainID identify the lead and the bot that speaks for it.
	ProjectID string    `json:"projectId"`
	DomainID  string    `json:"domainId,omitempty"`
	State     LeadState `json:"state"`
	// ActiveRuns counts the L3 runs in flight.
	ActiveRuns int `json:"activeRuns"`
	// Tasks are the work items the lead is driving right now.
	Tasks []TaskStatus `json:"tasks,omitempty"`
	// Paused maps a paused work item to the reason it was paused.
	Paused map[string]string `json:"paused,omitempty"`
	// RejectStreaks maps a work item to its consecutive rejections.
	RejectStreaks map[string]int `json:"rejectStreaks,omitempty"`
	// Messages is the bot-to-lead channel log in arrival order, capped at the
	// lead message cap so a long-lived project cannot grow the snapshot.
	Messages []BotMessage `json:"messages,omitempty"`
	// LastDispatchError is the failure of the last dispatch poll, empty when the
	// last poll succeeded.
	LastDispatchError string `json:"lastDispatchError,omitempty"`
	// Dispatched, Completed, Rejected and Escalated are lifetime counters.
	Dispatched int `json:"dispatched"`
	Completed  int `json:"completed"`
	Rejected   int `json:"rejected"`
	Escalated  int `json:"escalated"`
	// FrozenAt is when the lead froze, empty while it is awake.
	FrozenAt *time.Time `json:"frozenAt,omitempty"`
}

// clone returns a deep copy so a caller never aliases actor state.
func (s LeadStatus) clone() LeadStatus {
	out := s
	out.Tasks = append([]TaskStatus(nil), s.Tasks...)
	out.Messages = append([]BotMessage(nil), s.Messages...)
	if s.Paused != nil {
		out.Paused = make(map[string]string, len(s.Paused))
		for key, value := range s.Paused {
			out.Paused[key] = value
		}
	}
	if s.RejectStreaks != nil {
		out.RejectStreaks = make(map[string]int, len(s.RejectStreaks))
		for key, value := range s.RejectStreaks {
			out.RejectStreaks[key] = value
		}
	}
	if s.FrozenAt != nil {
		at := *s.FrozenAt
		out.FrozenAt = &at
	}
	return out
}

// Lead is the handle of one L2 project-scoped lead actor. Every method is a
// message to the actor goroutine, so a handle is safe for concurrent use.
type Lead struct {
	projectID string
	mb        *mailbox[leadRequest]
	sup       *Supervisor
}

// ProjectID reports the project the lead serves.
func (l *Lead) ProjectID() string { return l.projectID }

// err reports the closed state of the tree the lead belongs to, so a call after
// Close fails at once instead of waiting for an actor that already stopped.
func (l *Lead) err() error {
	if l.sup == nil {
		return nil
	}
	return l.sup.closedErr()
}

// Wake hands one channel message to the lead and polls the ready work of the
// project. It is the call the supervisor makes after a plan is approved.
func (l *Lead) Wake(ctx context.Context, msg BotMessage) (LeadStatus, error) {
	if err := l.err(); err != nil {
		return LeadStatus{}, err
	}
	reply := newReply[leadResponse]()
	if err := l.mb.send(ctx, leadRequest{kind: leadRequestMessage, message: msg, reply: reply}); err != nil {
		return LeadStatus{}, err
	}
	out, err := await(ctx, reply)
	if err != nil {
		return LeadStatus{}, err
	}
	return out.status, out.err
}

// Dispatch polls the ready work of the project once and starts an L3 worker for
// every ready item that the disjoint batch admits. A lead also polls on a wake;
// the explicit call lets a host re-poll on its own schedule.
func (l *Lead) Dispatch(ctx context.Context) (LeadStatus, error) {
	if err := l.err(); err != nil {
		return LeadStatus{}, err
	}
	reply := newReply[leadResponse]()
	if err := l.mb.send(ctx, leadRequest{kind: leadRequestDispatch, reply: reply}); err != nil {
		return LeadStatus{}, err
	}
	out, err := await(ctx, reply)
	if err != nil {
		return LeadStatus{}, err
	}
	return out.status, out.err
}

// Status reports the observable state of the lead.
func (l *Lead) Status(ctx context.Context) (LeadStatus, error) {
	if err := l.err(); err != nil {
		return LeadStatus{}, err
	}
	reply := newReply[leadResponse]()
	if err := l.mb.send(ctx, leadRequest{kind: leadRequestStatus, reply: reply}); err != nil {
		return LeadStatus{}, err
	}
	out, err := await(ctx, reply)
	if err != nil {
		return LeadStatus{}, err
	}
	return out.status, out.err
}

// SetMessageCap changes how many channel messages the lead retains, so a host
// can bound the message log to what it is willing to render. A capacity of zero
// or less restores DefaultLeadMessageCap.
func (l *Lead) SetMessageCap(ctx context.Context, capacity int) (LeadStatus, error) {
	if err := l.err(); err != nil {
		return LeadStatus{}, err
	}
	reply := newReply[leadResponse]()
	if err := l.mb.send(ctx, leadRequest{kind: leadRequestMessageCap, messageCap: capacity, reply: reply}); err != nil {
		return LeadStatus{}, err
	}
	out, err := await(ctx, reply)
	if err != nil {
		return LeadStatus{}, err
	}
	return out.status, out.err
}

// leadRequestKind enumerates the messages an L2 lead actor accepts.
type leadRequestKind int

const (
	leadRequestStatus leadRequestKind = iota
	leadRequestMessage
	leadRequestDispatch
	leadRequestMessageCap
)

// leadRequest is one message handed to an L2 lead actor.
type leadRequest struct {
	kind       leadRequestKind
	message    BotMessage
	messageCap int
	reply      chan leadResponse
}

// leadResponse is the single answer every lead request produces.
type leadResponse struct {
	status LeadStatus
	err    error
}

// taskState is the bookkeeping of one work item the lead drives. It is owned by
// the lead actor goroutine.
type taskState struct {
	workID       string
	title        string
	version      int
	planID       string
	worktreePath string
	branchName   string
	scopePaths   []string
	phase        taskPhase
	attempt      int
	runID        string
	workerModel  string
	workerInst   string
	reviewModel  string
	reviewInst   string
	reviewed     bool
}

// subagentOutcome is one terminal report of an L3 actor, delivered to the lead
// that started it.
type subagentOutcome struct {
	workID string
	role   protocol.SubagentRole
	result SubagentResult
	err    error
}

// DefaultLeadMessageCap is how many bot-to-lead channel messages a lead keeps.
// The log is a rolling buffer, so a long-lived project cannot grow its memory or
// the cost of a status snapshot without bound.
const DefaultLeadMessageCap = 200

// messageLog is a bounded FIFO of the bot messages a lead received. It keeps the
// newest messages in arrival order and never retains more than its capacity, so
// the memory it holds and the copy a status snapshot costs stay constant however
// long the project lives.
type messageLog struct {
	buf  []BotMessage
	head int
	size int
}

// newMessageLog builds an empty log that retains at most capacity messages. A
// capacity of zero or less selects DefaultLeadMessageCap.
func newMessageLog(capacity int) messageLog {
	if capacity <= 0 {
		capacity = DefaultLeadMessageCap
	}
	return messageLog{buf: make([]BotMessage, capacity)}
}

// push appends one message, dropping the oldest entry once the log is full.
func (m *messageLog) push(msg BotMessage) {
	if len(m.buf) == 0 {
		return
	}
	if m.size == len(m.buf) {
		m.buf[m.head] = msg
		m.head = (m.head + 1) % len(m.buf)
		return
	}
	m.buf[(m.head+m.size)%len(m.buf)] = msg
	m.size++
}

// snapshot copies the retained messages in arrival order.
func (m *messageLog) snapshot() []BotMessage {
	if m.size == 0 {
		return nil
	}
	out := make([]BotMessage, m.size)
	for i := range out {
		out[i] = m.buf[(m.head+i)%len(m.buf)]
	}
	return out
}

// resize changes the capacity, keeping the newest retained messages in arrival
// order. A capacity of zero or less selects DefaultLeadMessageCap.
func (m *messageLog) resize(capacity int) {
	if capacity <= 0 {
		capacity = DefaultLeadMessageCap
	}
	if capacity == len(m.buf) {
		return
	}
	kept := m.snapshot()
	if len(kept) > capacity {
		kept = kept[len(kept)-capacity:]
	}
	next := newMessageLog(capacity)
	for _, msg := range kept {
		next.push(msg)
	}
	*m = next
}

// lead is one L2 project-scoped lead actor. It owns its state and is reached
// only through its mailbox and its results channel.
type lead struct {
	sup       *Supervisor
	projectID string
	domainID  string
	mb        *mailbox[leadRequest]
	results   chan subagentOutcome

	childCtx    context.Context
	childCancel context.CancelFunc

	state       LeadState
	frozenAt    time.Time
	idleTimeout time.Duration
	idle        *time.Timer
	idleArmed   bool
	maxParallel int
	maxRejects  int

	tasks    map[string]*taskState
	streaks  map[string]int
	paused   map[string]string
	messages messageLog

	lastDispatchError string
	dispatched        int
	completed         int
	rejected          int
	escalated         int
}

// newLead builds a lead actor in the idle state.
func newLead(sup *Supervisor, projectID, domainID string) *lead {
	idle := sup.cfg.IdleTimeout
	if idle <= 0 {
		idle = DefaultIdleTimeout
	}
	return &lead{
		sup:         sup,
		projectID:   projectID,
		domainID:    domainID,
		mb:          newMailbox[leadRequest](sup.cfg.MailboxCapacity),
		results:     make(chan subagentOutcome, maxInt(sup.cfg.MailboxCapacity, DefaultMaxParallelRuns*2)),
		state:       LeadStateIdle,
		idleTimeout: idle,
		maxParallel: sup.cfg.MaxParallelRuns,
		maxRejects:  sup.cfg.MaxReviewRejects,
		tasks:       make(map[string]*taskState),
		streaks:     make(map[string]int),
		paused:      make(map[string]string),
		messages:    newMessageLog(DefaultLeadMessageCap),
	}
}

// maxInt returns the larger of a and b.
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// run is the actor loop. It sleeps in the select until a message arrives, an L3
// actor reports its outcome, the idle timeout expires or the supervisor context
// ends. The children of the lead derive their context from childCtx, so a lead
// that stops cancels its own runs.
func (l *lead) run(ctx context.Context) {
	l.childCtx, l.childCancel = context.WithCancel(ctx)
	l.idle = time.NewTimer(l.idleTimeout)
	defer func() {
		l.stopIdle()
		l.childCancel()
		l.state = LeadStateStopped
		l.sup.wg.Done()
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case req := <-l.mb.recv():
			replySend(req.reply, l.handle(ctx, req))
			l.resetIdle()
		case outcome := <-l.results:
			l.handleOutcome(ctx, outcome)
			l.resetIdle()
		case <-l.idle.C:
			l.idleArmed = false
			l.freeze()
		}
	}
}

// handle serves one request on the actor goroutine.
func (l *lead) handle(ctx context.Context, req leadRequest) leadResponse {
	switch req.kind {
	case leadRequestStatus:
		return leadResponse{status: l.status()}
	case leadRequestMessage:
		l.recordMessage(req.message)
		l.wake()
		l.dispatch(ctx)
		return leadResponse{status: l.status()}
	case leadRequestDispatch:
		l.dispatch(ctx)
		return leadResponse{status: l.status()}
	case leadRequestMessageCap:
		l.messages.resize(req.messageCap)
		return leadResponse{status: l.status()}
	default:
		return leadResponse{err: fmt.Errorf("%w: unknown lead request", ErrInvalidConfig)}
	}
}

// recordMessage appends one channel message to the log the app renders.
func (l *lead) recordMessage(msg BotMessage) {
	if msg.SentAt.IsZero() {
		msg.SentAt = l.sup.now()
	}
	if msg.ReplyContext.ProjectID == "" {
		msg.ReplyContext.ProjectID = l.projectID
	}
	if msg.ReplyContext.DomainID == "" {
		msg.ReplyContext.DomainID = l.domainID
	}
	l.messages.push(msg)
	if msg.ReplyContext.DomainID != "" {
		l.domainID = msg.ReplyContext.DomainID
	}
}

// wake brings a frozen lead back and refreshes its idle timer.
func (l *lead) wake() {
	if l.state == LeadStateFrozen {
		l.state = LeadStateIdle
		l.frozenAt = time.Time{}
	}
	l.syncState()
}

// freeze puts a lead to sleep once it has nothing in flight. A lead with a run in
// flight stays awake, and the idle timer re-arms so the freeze is retried later.
func (l *lead) freeze() {
	if len(l.tasks) > 0 {
		l.resetIdle()
		return
	}
	l.state = LeadStateFrozen
	l.frozenAt = l.sup.now()
}

// syncState derives the awake state from the number of runs in flight.
func (l *lead) syncState() {
	if l.state == LeadStateFrozen || l.state == LeadStateStopped {
		return
	}
	if len(l.tasks) > 0 {
		l.state = LeadStateWorking
		return
	}
	l.state = LeadStateIdle
}

// resetIdle re-arms the idle timer after any activity.
func (l *lead) resetIdle() {
	if l.idle == nil {
		return
	}
	if !l.idle.Stop() {
		select {
		case <-l.idle.C:
		default:
		}
	}
	l.idle.Reset(l.idleTimeout)
	l.idleArmed = true
}

// stopIdle retires the idle timer.
func (l *lead) stopIdle() {
	if l.idle == nil {
		return
	}
	if !l.idle.Stop() {
		select {
		case <-l.idle.C:
		default:
		}
	}
	l.idleArmed = false
}

// dispatch polls the ready work of the project in one disjoint batch and starts
// an L3 worker for every item the batch admits. An engaged kill switch refuses
// the dispatch before anything is started.
func (l *lead) dispatch(ctx context.Context) {
	if err := l.sup.closedErr(); err != nil {
		l.lastDispatchError = err.Error()
		return
	}
	if l.sup.kill.Engaged() {
		l.lastDispatchError = ErrKillSwitchEngaged.Error()
		return
	}
	limit := l.maxParallel - len(l.tasks)
	if limit <= 0 {
		return
	}
	result, err := l.sup.cfg.Work.ReadyWork(ctx, hive.ReadyWorkInput{
		ProjectID:     l.projectID,
		Limit:         limit,
		DisjointBatch: true,
	})
	if err != nil {
		l.lastDispatchError = err.Error()
		l.sup.alert(ctx, Alert{
			Kind:      EventDispatchFailed,
			Severity:  SeverityWarning,
			DomainID:  l.domainID,
			ProjectID: l.projectID,
			Actor:     l.sup.actorName(),
			Message:   fmt.Sprintf("project %s could not poll ready work: %v", l.projectID, err),
		})
		return
	}
	l.lastDispatchError = ""

	batch := result.Batch
	if len(batch) == 0 {
		batch = result.Ready
	}
	for _, work := range batch {
		if limit <= 0 {
			break
		}
		if l.skipWork(work.WorkID) {
			continue
		}
		if err := l.startWorker(ctx, work); err != nil {
			l.dispatchFailed(ctx, work, err)
			continue
		}
		limit--
	}
}

// skipWork reports whether a ready item must not be dispatched again: it is
// already in flight, it is paused, or it belongs to another project.
func (l *lead) skipWork(workID string) bool {
	if _, busy := l.tasks[workID]; busy {
		return true
	}
	if _, paused := l.paused[workID]; paused {
		return true
	}
	return false
}

// dispatchFailed records and reports a work item whose L3 actor could not be
// started. A refusal by the kill switch pauses the item, so a stopped workspace
// does not spin on the same ready work.
func (l *lead) dispatchFailed(ctx context.Context, work hive.Work, cause error) {
	if errors.Is(cause, ErrKillSwitchEngaged) {
		l.paused[work.WorkID] = ReasonKillSwitch
	}
	l.sup.alert(ctx, Alert{
		Kind:      EventDispatchFailed,
		Severity:  SeverityWarning,
		DomainID:  l.domainID,
		ProjectID: l.projectID,
		WorkID:    work.WorkID,
		Actor:     l.sup.actorName(),
		Message:   fmt.Sprintf("project %s could not dispatch %s: %v", l.projectID, work.WorkID, cause),
		Detail:    map[string]any{"workId": work.WorkID, "error": cause.Error()},
	})
}

// startWorker builds the task bookkeeping of one ready work item and starts its
// L3 worker actor.
func (l *lead) startWorker(ctx context.Context, work hive.Work) error {
	task := &taskState{
		workID:       work.WorkID,
		title:        work.Title,
		version:      work.Version,
		worktreePath: l.worktreeOf(work),
		branchName:   work.BranchName,
		scopePaths:   append([]string(nil), work.ScopePaths...),
		phase:        phaseWorking,
		attempt:      l.streaks[work.WorkID] + 1,
	}
	if task.planID == "" && work.ParentID != "" {
		task.planID = work.ParentID
	}
	model := l.sup.workerModel(task.attempt)
	instance := fmt.Sprintf("%s@%s#worker-%d", model, task.workID, task.attempt)
	if claimed, err := l.claimWork(ctx, work, instance, task.worktreePath, task.branchName); err != nil {
		return err
	} else if claimed.Version > 0 {
		task.version = claimed.Version
	}
	spec := SubagentSpec{
		RunID:        l.sup.nextRunID("worker", task.workID, task.attempt),
		ProjectID:    l.projectID,
		WorkID:       task.workID,
		Role:         protocol.RoleWorker,
		Model:        model,
		Instance:     instance,
		Prompt:       workerPrompt(work, task.worktreePath),
		WorktreePath: task.worktreePath,
		BranchName:   task.branchName,
		ScopePaths:   task.scopePaths,
		Budget:       l.sup.cfg.TaskBudget,
	}
	if err := l.sup.startSubagent(l.childCtx, spec, l.report); err != nil {
		// Release the claim we just took so a retryable launch failure does not
		// strand the work item in in_progress.
		if work.Status == "open" || work.Status == "blocked" {
			l.reopenWork(ctx, task)
		}
		return err
	}
	task.runID = spec.RunID
	task.workerModel = model
	task.workerInst = instance
	l.tasks[task.workID] = task
	l.dispatched++
	l.syncState()
	return nil
}

// worktreeOf reports the isolated checkout of one work item. A work item that
// names its own worktree keeps it; every other item gets a path below the
// configured worktree root. The lead never creates or removes the directory: the
// provisioner owns it, and a canceled run leaves it in place for inspection.
func (l *lead) worktreeOf(work hive.Work) string {
	if path := strings.TrimSpace(work.WorktreePath); path != "" {
		return path
	}
	if root := strings.TrimSpace(l.sup.cfg.WorktreeRoot); root != "" {
		return filepath.Join(root, l.projectID, work.WorkID)
	}
	return ""
}

// report hands one L3 outcome to the lead actor. It runs on the actor goroutine
// of the run that finished.
func (l *lead) report(outcome subagentOutcome) {
	select {
	case l.results <- outcome:
	case <-l.childCtx.Done():
	}
}

// handleOutcome routes one finished L3 run.
func (l *lead) handleOutcome(ctx context.Context, outcome subagentOutcome) {
	task := l.tasks[outcome.workID]
	if task == nil {
		return
	}
	if outcome.role == protocol.RoleReviewer {
		l.handleReviewer(ctx, task, outcome)
		return
	}
	l.handleWorker(ctx, task, outcome)
}

// handleWorker decides what follows one finished worker run.
func (l *lead) handleWorker(ctx context.Context, task *taskState, outcome subagentOutcome) {
	result := outcome.result
	switch {
	case outcome.err != nil:
		l.reopenWork(ctx, task)
		l.sup.alert(ctx, Alert{
			Kind:      EventRunFailed,
			Severity:  SeverityWarning,
			DomainID:  l.domainID,
			ProjectID: l.projectID,
			WorkID:    task.workID,
			Actor:     task.workerInst,
			Message:   fmt.Sprintf("worker run of %s could not start: %v", task.workID, outcome.err),
			Detail:    map[string]any{"workId": task.workID, "runId": result.RunID, "error": outcome.err.Error()},
		})
	case result.QuotaExceeded:
		l.pause(ctx, task, ReasonQuotaExceeded, SeverityCritical,
			fmt.Sprintf("quota bucket canceled the worker run of %s; worktree %s was kept", task.workID, result.WorktreePath),
			map[string]any{"workId": task.workID, "runId": result.RunID, "worktreePath": result.WorktreePath, "role": string(protocol.RoleWorker)})
	case result.Blocked():
		l.pause(ctx, task, ReasonLoopBreaker, SeverityCritical,
			fmt.Sprintf("worker run of %s tripped its loop breaker (%s); the work item was paused", task.workID, result.StopDetail),
			map[string]any{"workId": task.workID, "runId": result.RunID, "stopReason": result.StopReason, "worktreePath": result.WorktreePath})
	case result.State != RunCompleted:
		l.reopenWork(ctx, task)
		l.sup.alert(ctx, Alert{
			Kind:      EventRunFailed,
			Severity:  SeverityWarning,
			DomainID:  l.domainID,
			ProjectID: l.projectID,
			WorkID:    task.workID,
			Actor:     task.workerInst,
			Message:   fmt.Sprintf("worker run of %s ended %s: %s", task.workID, result.State, firstNonEmpty(result.Error, result.StopDetail)),
			Detail:    map[string]any{"workId": task.workID, "runId": result.RunID, "state": string(result.State)},
		})
	default:
		l.startReviewer(ctx, task, result)
	}
}

// startReviewer dispatches the heterogeneous reviewer of a finished worker run.
// A reviewer that would share the author model or instance is refused: the work
// item is paused and reported instead of being approved by its own author.
func (l *lead) startReviewer(ctx context.Context, task *taskState, worker SubagentResult) {
	spec, err := l.sup.heterogeneousReviewer(l.projectID, task, worker)
	if err != nil {
		l.pause(ctx, task, ReasonReviewerHeterogeneity, SeverityCritical,
			fmt.Sprintf("review of %s was refused: %v", task.workID, err),
			map[string]any{
				"workId":       task.workID,
				"workerModel":  worker.Model,
				"workerInst":   worker.Instance,
				"reviewerPool": l.sup.cfg.ReviewerModels,
			})
		return
	}
	if err := l.sup.startSubagent(l.childCtx, spec, l.report); err != nil {
		l.handleWorker(ctx, task, subagentOutcome{workID: task.workID, role: protocol.RoleReviewer, err: err,
			result: SubagentResult{RunID: spec.RunID}})
		return
	}
	task.phase = phaseReviewing
	task.runID = spec.RunID
	task.reviewModel = spec.Model
	task.reviewInst = spec.Instance
	l.syncState()
}

// handleReviewer decides what follows one finished reviewer run.
func (l *lead) handleReviewer(ctx context.Context, task *taskState, outcome subagentOutcome) {
	result := outcome.result
	switch {
	case outcome.err != nil:
		l.reopenWork(ctx, task)
		l.sup.alert(ctx, Alert{
			Kind:      EventRunFailed,
			Severity:  SeverityWarning,
			DomainID:  l.domainID,
			ProjectID: l.projectID,
			WorkID:    task.workID,
			Actor:     task.reviewInst,
			Message:   fmt.Sprintf("reviewer run of %s could not start: %v", task.workID, outcome.err),
			Detail:    map[string]any{"workId": task.workID, "runId": result.RunID, "error": outcome.err.Error()},
		})
	case result.QuotaExceeded:
		l.pause(ctx, task, ReasonQuotaExceeded, SeverityCritical,
			fmt.Sprintf("quota bucket canceled the review of %s; worktree %s was kept", task.workID, result.WorktreePath),
			map[string]any{"workId": task.workID, "runId": result.RunID, "worktreePath": result.WorktreePath, "role": string(protocol.RoleReviewer)})
	case result.Blocked():
		l.recordReject(ctx, task, result, l.sup.cfg.MaxReviewRejects)
	case result.Verdict == VerdictApprove && result.State == RunCompleted:
		l.recordApprove(ctx, task, result)
	default:
		l.recordReject(ctx, task, result, l.maxRejects)
	}
}

// recordApprove records an accepted review in HiveWork and releases the task.
func (l *lead) recordApprove(ctx context.Context, task *taskState, result SubagentResult) {
	review, err := l.reviewWork(ctx, task, result, "approve")
	if err != nil {
		l.pause(ctx, task, "review_record_failed", SeverityCritical,
			fmt.Sprintf("HiveWork refused the approval of %s: %v", task.workID, err),
			map[string]any{"workId": task.workID, "error": err.Error(), "worktreePath": task.worktreePath})
		return
	}
	task.reviewed = true
	task.version = review.Version
	task.phase = phaseWorking
	// The work item is settled, so its streak leaves the map with it: a closed
	// work id must not linger in the snapshot the app renders.
	delete(l.streaks, task.workID)
	l.completed++
	l.release(task)
	delete(l.paused, task.workID)
}

// recordReject records a rejection, reopens the work item for rework, and hands
// it to the human and the owning bot once the consecutive count reaches the limit.
func (l *lead) recordReject(ctx context.Context, task *taskState, result SubagentResult, limit int) {
	review, err := l.reviewWork(ctx, task, result, "reject")
	if err != nil {
		l.pause(ctx, task, "review_record_failed", SeverityCritical,
			fmt.Sprintf("HiveWork refused the rejection of %s: %v", task.workID, err),
			map[string]any{"workId": task.workID, "error": err.Error(), "worktreePath": task.worktreePath})
		return
	}
	task.version = review.Version
	streak := l.streaks[task.workID] + 1
	l.streaks[task.workID] = streak
	l.rejected++
	l.sup.emit(ctx, EventReviewRejected, eventFields{
		DomainID:  l.domainID,
		ProjectID: l.projectID,
		WorkID:    task.workID,
		Actor:     task.reviewInst,
	}, map[string]any{
		"workId":       task.workID,
		"rejectStreak": streak,
		"verdict":      result.Verdict,
		"runId":        result.RunID,
		"summary":      result.FinalMessage,
	})
	if streak >= limit {
		l.pause(ctx, task, ReasonReviewRejects, SeverityCritical,
			fmt.Sprintf("%s was rejected %d times in a row; the work item was paused for a human decision", task.workID, streak),
			map[string]any{
				"workId":       task.workID,
				"rejectStreak": streak,
				"worktreePath": task.worktreePath,
				"reviewer":     task.reviewInst,
				"summary":      result.FinalMessage,
			})
		return
	}
	l.reopenWork(ctx, task)
}

// reopenWork moves an in_progress or review work item back to open so HiveWork's
// ReadyWork will return it on the next dispatch pass. If HiveWork refuses the
// transition, the task is paused with a critical alert instead of being dropped.
func (l *lead) reopenWork(ctx context.Context, task *taskState) {
	workerActor := firstNonEmpty(task.workerInst, l.sup.actorName())
	detail, err := l.sup.cfg.Work.GetWork(ctx, task.workID)
	if err != nil {
		l.pause(ctx, task, "reopen_failed", SeverityCritical,
			fmt.Sprintf("could not load %s to reopen it for retry: %v", task.workID, err),
			map[string]any{"workId": task.workID, "error": err.Error(), "worktreePath": task.worktreePath})
		return
	}
	version := detail.Work.Version
	status := detail.Work.Status
	if status == "review" {
		inProgress := "in_progress"
		updated, err := l.sup.cfg.Work.UpdateWork(ctx, hive.UpdateWorkInput{
			WorkID:          task.workID,
			ExpectedVersion: version,
			Actor:           workerActor,
			Status:          &inProgress,
		})
		if err != nil {
			l.pause(ctx, task, "reopen_failed", SeverityCritical,
				fmt.Sprintf("HiveWork refused to move %s from review to in_progress: %v", task.workID, err),
				map[string]any{"workId": task.workID, "error": err.Error(), "worktreePath": task.worktreePath})
			return
		}
		version = updated.Version
		status = updated.Status
	}
	if status == "in_progress" {
		openStatus := "open"
		updated, err := l.sup.cfg.Work.UpdateWork(ctx, hive.UpdateWorkInput{
			WorkID:          task.workID,
			ExpectedVersion: version,
			Actor:           workerActor,
			Status:          &openStatus,
		})
		if err != nil {
			l.pause(ctx, task, "reopen_failed", SeverityCritical,
				fmt.Sprintf("HiveWork refused to reopen %s for retry: %v", task.workID, err),
				map[string]any{"workId": task.workID, "error": err.Error(), "worktreePath": task.worktreePath})
			return
		}
		version = updated.Version
	}
	task.version = version
	l.release(task)
}

// claimWork moves an open or blocked work item into in_progress so subsequent
// review transitions satisfy HiveWork's state machine.
func (l *lead) claimWork(ctx context.Context, work hive.Work, actor, worktreePath, branchName string) (hive.Work, error) {
	if work.Status == "in_progress" || work.Status == "review" {
		return work, nil
	}
	if work.Status != "open" && work.Status != "blocked" {
		return work, nil
	}
	status := "in_progress"
	in := hive.UpdateWorkInput{
		WorkID:          work.WorkID,
		ExpectedVersion: work.Version,
		Actor:           actor,
		Status:          &status,
		Owner:           &actor,
	}
	if worktreePath != "" {
		wt := worktreePath
		in.WorktreePath = &wt
	}
	if branchName != "" {
		br := branchName
		in.BranchName = &br
	}
	return l.sup.cfg.Work.UpdateWork(ctx, in)
}

// reviewWork advances the work item to review when needed and records one
// verdict in HiveWork against its current version.
func (l *lead) reviewWork(ctx context.Context, task *taskState, result SubagentResult, verdict string) (hive.Work, error) {
	version := task.version
	status := ""
	workerActor := firstNonEmpty(task.workerInst, l.sup.actorName())
	if detail, err := l.sup.cfg.Work.GetWork(ctx, task.workID); err == nil {
		version = detail.Work.Version
		status = detail.Work.Status
		if status == "open" || status == "blocked" {
			claimed, err := l.claimWork(ctx, detail.Work, workerActor, task.worktreePath, task.branchName)
			if err != nil {
				return hive.Work{WorkID: task.workID, Version: version}, err
			}
			version = claimed.Version
			status = claimed.Status
		}
		if status == "in_progress" {
			reviewStatus := "review"
			updated, err := l.sup.cfg.Work.UpdateWork(ctx, hive.UpdateWorkInput{
				WorkID:          task.workID,
				ExpectedVersion: version,
				Actor:           workerActor,
				Status:          &reviewStatus,
			})
			if err != nil {
				return hive.Work{WorkID: task.workID, Version: version}, err
			}
			version = updated.Version
		}
	}
	reviewed, err := l.sup.cfg.Work.ReviewWork(ctx, hive.ReviewWorkInput{
		WorkID:          task.workID,
		ExpectedVersion: version,
		Reviewer:        firstNonEmpty(task.reviewInst, result.Instance, l.sup.actorName()),
		Verdict:         verdict,
		Summary:         strings.TrimSpace(result.FinalMessage),
	})
	if err != nil {
		return hive.Work{WorkID: task.workID, Version: version}, err
	}
	return reviewed.Work, nil
}

// pause stops a work item, hands it to the human and the owning bot, and drops
// its L3 bookkeeping. A paused item is never dispatched again by this lead.
func (l *lead) pause(ctx context.Context, task *taskState, reason, severity, message string, detail map[string]any) {
	l.paused[task.workID] = reason
	l.escalated++
	delete(l.tasks, task.workID)
	l.syncState()
	detail["reason"] = reason
	detail["planId"] = task.planID
	l.sup.alert(ctx, Alert{
		Kind:      EventLeadEscalated,
		Severity:  severity,
		DomainID:  l.domainID,
		ProjectID: l.projectID,
		WorkID:    task.workID,
		PlanID:    task.planID,
		Actor:     l.sup.actorName(),
		Message:   message,
		Detail:    detail,
	})
}

// release drops the L3 bookkeeping of one finished task.
func (l *lead) release(task *taskState) {
	delete(l.tasks, task.workID)
	l.syncState()
}

// status builds the observable snapshot of the lead.
func (l *lead) status() LeadStatus {
	out := LeadStatus{
		ProjectID:         l.projectID,
		DomainID:          l.domainID,
		State:             l.state,
		ActiveRuns:        len(l.tasks),
		Paused:            l.paused,
		RejectStreaks:     l.streaks,
		Messages:          l.messages.snapshot(),
		LastDispatchError: l.lastDispatchError,
		Dispatched:        l.dispatched,
		Completed:         l.completed,
		Rejected:          l.rejected,
		Escalated:         l.escalated,
	}
	for _, task := range l.tasks {
		out.Tasks = append(out.Tasks, TaskStatus{
			WorkID:           task.workID,
			Phase:            task.phase,
			Attempt:          task.attempt,
			RunID:            task.runID,
			WorkerModel:      task.workerModel,
			WorkerInstance:   task.workerInst,
			ReviewerModel:    task.reviewModel,
			ReviewerInstance: task.reviewInst,
			WorktreePath:     task.worktreePath,
		})
	}
	sortTaskStatus(out.Tasks)
	if !l.frozenAt.IsZero() {
		at := l.frozenAt
		out.FrozenAt = &at
	}
	return out.clone()
}

// sortTaskStatus orders task snapshots by work id so a status report is stable.
func sortTaskStatus(tasks []TaskStatus) {
	for i := 1; i < len(tasks); i++ {
		for j := i; j > 0 && tasks[j].WorkID < tasks[j-1].WorkID; j-- {
			tasks[j], tasks[j-1] = tasks[j-1], tasks[j]
		}
	}
}

// workerPrompt renders the task statement of one work item. It carries the
// objective, the acceptance criteria, the scope and the worktree boundary, and it
// never carries a tracking comment.
func workerPrompt(work hive.Work, worktreePath string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Work %s: %s\n\n", work.WorkID, strings.TrimSpace(work.Title))
	objective := strings.TrimSpace(work.Objective)
	if objective == "" {
		objective = strings.TrimSpace(work.Title)
	}
	b.WriteString("### Objective\n")
	b.WriteString(objective)
	b.WriteString("\n")
	if len(work.Acceptance) > 0 {
		b.WriteString("\n### Acceptance criteria\n")
		for _, item := range work.Acceptance {
			fmt.Fprintf(&b, "- %s\n", strings.TrimSpace(item))
		}
	}
	if len(work.ScopePaths) > 0 {
		b.WriteString("\n### Scope\n")
		for _, path := range work.ScopePaths {
			fmt.Fprintf(&b, "- %s\n", strings.TrimSpace(path))
		}
	}
	if worktreePath != "" {
		fmt.Fprintf(&b, "\n### Worktree\nWork only inside %s.\n", worktreePath)
	}
	b.WriteString("\n### Constraints\n")
	b.WriteString("- Stay inside the scope paths.\n")
	b.WriteString("- Do not add tracking comments or notes about who wrote the change.\n")
	return b.String()
}

// firstNonEmpty returns the first trimmed non-empty value.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
