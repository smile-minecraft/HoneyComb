package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	hive "github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testTimeout bounds every wait of the suite, so a stuck actor fails the test
// instead of hanging it.
const testTimeout = 5 * time.Second

// engineTimeout bounds the tests that open the HiveWork engine on a database
// file. The waits of a stub are over in milliseconds, but a fresh database is
// migrated on disk before the engine answers, and a machine whose disk is
// busy takes longer over that than testTimeout allows.
const engineTimeout = 30 * time.Second

// engineSettleTimeout bounds one wait for the lead to settle after the real
// engine recorded a change: writing the row and the actor that reads it back
// are not over in a moment on a busy machine.
const engineSettleTimeout = 15 * time.Second

// testClock is a clock a test moves forward by hand.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

// newTestClock builds a clock at a fixed instant.
func newTestClock() *testClock {
	return &testClock{now: time.Date(2025, 3, 1, 9, 0, 0, 0, time.UTC)}
}

// Now reports the current test instant.
func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward.
func (c *testClock) Advance(delta time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(delta)
}

// waitFor polls condition until it holds or the test times out.
func waitFor(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if condition() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("condition did not hold within %s", timeout)
		}
		time.Sleep(time.Millisecond)
	}
}

// testContext builds the bounded context of one test call.
func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	t.Cleanup(cancel)
	return ctx
}

// engineContext builds the bounded context of one test call that opens the
// engine on a database file. It is longer than testContext and still bounded,
// so a test that hangs fails instead of hanging the suite.
func engineContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), engineTimeout)
	t.Cleanup(cancel)
	return ctx
}

// fakeWork is an in-memory WorkStore. It records the calls the tree made so a
// test can assert on them, and it hands out ready work in the order the test
// queued it.
type fakeWork struct {
	mu        sync.Mutex
	works     map[string]hive.Work
	order     []string
	ready     []hive.Work
	nextID    int
	created   []hive.CreateWorkInput
	reviews   []hive.ReviewWorkInput
	readyIn   []hive.ReadyWorkInput
	createErr error
	readyErr  error
	reviewErr error
	// gate, when set, runs before a ready work query answers. A test uses it to
	// hold a store call the escalation chain waits for, which blocks that chain
	// without holding any lock of the tree.
	gate func(ctx context.Context)
}

// setGate installs the hook that runs before a ready work query answers.
func (w *fakeWork) setGate(fn func(ctx context.Context)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.gate = fn
}

// waitGate runs the installed gate, if any, without the store lock held.
func (w *fakeWork) waitGate(ctx context.Context) {
	w.mu.Lock()
	gate := w.gate
	w.mu.Unlock()
	if gate != nil {
		gate(ctx)
	}
}

// newFakeWork builds an empty work store.
func newFakeWork() *fakeWork {
	return &fakeWork{works: make(map[string]hive.Work)}
}

// CreateWork stores one work item in the open state at version 1.
func (w *fakeWork) CreateWork(ctx context.Context, in hive.CreateWorkInput) (hive.Work, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.createErr != nil {
		return hive.Work{}, w.createErr
	}
	w.nextID++
	w.created = append(w.created, in)
	work := hive.Work{
		WorkID:     fmt.Sprintf("%s-%d", in.Kind, w.nextID),
		ProjectID:  in.ProjectID,
		Kind:       in.Kind,
		Title:      in.Title,
		Status:     "open",
		Objective:  in.Objective,
		NonGoals:   append([]string(nil), in.NonGoals...),
		Acceptance: append([]string(nil), in.Acceptance...),
		Version:    1,
	}
	w.works[work.WorkID] = work
	w.order = append(w.order, work.WorkID)
	return work, nil
}

// GetWork reports one stored work item.
func (w *fakeWork) GetWork(ctx context.Context, workID string) (hive.WorkDetail, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	work, ok := w.works[workID]
	if !ok {
		return hive.WorkDetail{}, fmt.Errorf("fake work: unknown work %s", workID)
	}
	return hive.WorkDetail{Work: work}, nil
}

// ListWork reports every stored work item.
func (w *fakeWork) ListWork(ctx context.Context, in hive.ListWorkInput) ([]hive.Work, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]hive.Work, 0, len(w.order))
	for _, workID := range w.order {
		out = append(out, w.works[workID])
	}
	return out, nil
}

// UpdateWork rewrites one stored work item and bumps its version.
func (w *fakeWork) UpdateWork(ctx context.Context, in hive.UpdateWorkInput) (hive.Work, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	work, ok := w.works[in.WorkID]
	if !ok {
		return hive.Work{}, fmt.Errorf("fake work: unknown work %s", in.WorkID)
	}
	if in.Status != nil {
		work.Status = *in.Status
	}
	work.Version++
	w.works[work.WorkID] = work
	return work, nil
}

// ReadyWork reports the queued ready work up to the requested limit. With
// DisjointBatch it reports the same items as the batch, which is what a conflict
// free batch is for in these tests.
func (w *fakeWork) ReadyWork(ctx context.Context, in hive.ReadyWorkInput) (hive.ReadyResult, error) {
	w.waitGate(ctx)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.readyIn = append(w.readyIn, in)
	if w.readyErr != nil {
		return hive.ReadyResult{}, w.readyErr
	}
	limit := in.Limit
	if limit <= 0 || limit > len(w.ready) {
		limit = len(w.ready)
	}
	items := append([]hive.Work(nil), w.ready[:limit]...)
	result := hive.ReadyResult{Ready: items}
	if in.DisjointBatch {
		result.Batch = items
	}
	return result, nil
}

// ReviewWork records one verdict and bumps the version of the work item.
func (w *fakeWork) ReviewWork(ctx context.Context, in hive.ReviewWorkInput) (hive.ReviewResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.reviews = append(w.reviews, in)
	if w.reviewErr != nil {
		return hive.ReviewResult{}, w.reviewErr
	}
	work, ok := w.works[in.WorkID]
	if !ok {
		work = hive.Work{WorkID: in.WorkID, Version: 1}
	}
	work.Version++
	work.ReviewVerdict = in.Verdict
	w.works[work.WorkID] = work
	return hive.ReviewResult{Work: work, Verdict: in.Verdict}, nil
}

// queueReady adds one work item to the ready queue and stores it.
func (w *fakeWork) queueReady(work hive.Work) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if work.Version == 0 {
		work.Version = 1
	}
	if work.Status == "" {
		work.Status = "ready"
	}
	w.works[work.WorkID] = work
	w.order = append(w.order, work.WorkID)
	w.ready = append(w.ready, work)
}

// createdInputs reports the CreateWork calls in order.
func (w *fakeWork) createdInputs() []hive.CreateWorkInput {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]hive.CreateWorkInput(nil), w.created...)
}

// reviewInputs reports the ReviewWork calls in order.
func (w *fakeWork) reviewInputs() []hive.ReviewWorkInput {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]hive.ReviewWorkInput(nil), w.reviews...)
}

// readyInputs reports the ReadyWork calls in order.
func (w *fakeWork) readyInputs() []hive.ReadyWorkInput {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]hive.ReadyWorkInput(nil), w.readyIn...)
}

// fakeLauncher hands out scripted runs and records the specs it received.
type fakeLauncher struct {
	mu        sync.Mutex
	specs     []SubagentSpec
	runs      []*fakeRun
	launchErr error
}

// newFakeLauncher builds an empty launcher.
func newFakeLauncher() *fakeLauncher { return &fakeLauncher{} }

// Launch records the spec and returns a run the test drives.
func (l *fakeLauncher) Launch(ctx context.Context, spec SubagentSpec) (SubagentRun, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.specs = append(l.specs, spec)
	if l.launchErr != nil {
		return nil, l.launchErr
	}
	run := &fakeRun{spec: spec, done: make(chan struct{})}
	l.runs = append(l.runs, run)
	return run, nil
}

// setLaunchError makes every following Launch fail.
func (l *fakeLauncher) setLaunchError(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.launchErr = err
}

// launched reports the specs of every Launch call in order.
func (l *fakeLauncher) launched() []SubagentSpec {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]SubagentSpec(nil), l.specs...)
}

// runCount reports how many Launch calls succeeded.
func (l *fakeLauncher) runCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.runs)
}

// awaitRun waits for the nth run and returns it.
func (l *fakeLauncher) awaitRun(t *testing.T, index int) *fakeRun {
	t.Helper()
	var out *fakeRun
	waitFor(t, testTimeout, func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		if index < len(l.runs) {
			out = l.runs[index]
			return true
		}
		return false
	})
	return out
}

// fakeRun is one run a test completes, cancels or measures by hand.
type fakeRun struct {
	spec SubagentSpec
	done chan struct{}

	mu          sync.Mutex
	result      SubagentResult
	progress    SubagentProgress
	closed      bool
	canceled    bool
	cancelCalls int
}

// RunID reports the run identifier of the spec.
func (r *fakeRun) RunID() string { return r.spec.RunID }

// Done closes once the run reached a terminal state.
func (r *fakeRun) Done() <-chan struct{} { return r.done }

// Result reports the terminal result.
func (r *fakeRun) Result() SubagentResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.result
}

// Progress reports the in-flight counters of the run.
func (r *fakeRun) Progress(ctx context.Context) SubagentProgress {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.progress
}

// Cancel stops the run and reports it canceled.
func (r *fakeRun) Cancel(ctx context.Context) error {
	r.mu.Lock()
	r.canceled = true
	r.cancelCalls++
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.result.State = RunCanceled
	r.result.StopReason = "canceled"
	r.result.StopDetail = "canceled by the supervision tree"
	r.closed = true
	r.mu.Unlock()
	close(r.done)
	return nil
}

// complete ends the run with result, unless it already ended.
func (r *fakeRun) complete(result SubagentResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	result.RunID = r.spec.RunID
	result.ProjectID = r.spec.ProjectID
	result.WorkID = r.spec.WorkID
	result.Role = r.spec.Role
	result.Model = r.spec.Model
	result.Instance = r.spec.Instance
	if result.WorktreePath == "" {
		result.WorktreePath = r.spec.WorktreePath
	}
	if result.State == "" {
		result.State = RunCompleted
	}
	r.result = result
	r.closed = true
	close(r.done)
}

// setProgress replaces the in-flight counters of the run.
func (r *fakeRun) setProgress(progress SubagentProgress) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.progress = progress
}

// wasCanceled reports whether the run was canceled and how often.
func (r *fakeRun) wasCanceled() (bool, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.canceled, r.cancelCalls
}

// fakeHost is an ACP session host that answers in memory. It can be told to fail
// a number of calls, which is how the suite injects a provider disconnect.
type fakeHost struct {
	mu sync.Mutex

	caps acp.ProviderCapabilities

	newSessions   int
	loads         int
	prompts       []string
	failNew       int
	failLoad      int
	failPrompt    int
	lastHandoff   string
	sessionPrefix string

	// promptGate, when set, runs before a prompt answers. A test uses it to hold
	// one turn open while it checks that nothing waits for that turn.
	promptGate func(ctx context.Context)
}

// newFakeHost builds a healthy host.
func newFakeHost(id string, supportsLoad bool) *fakeHost {
	return &fakeHost{
		caps:          acp.ProviderCapabilities{ID: id, SupportsSessionLoad: supportsLoad},
		sessionPrefix: id,
	}
}

// Capabilities reports the provider capabilities of the host.
func (h *fakeHost) Capabilities() acp.ProviderCapabilities {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.caps
}

// NewSession opens one in-memory session.
func (h *fakeHost) NewSession(ctx context.Context) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.failNew > 0 {
		h.failNew--
		return "", errors.New("fake host: session/new failed")
	}
	h.newSessions++
	return fmt.Sprintf("%s-session-%d", h.sessionPrefix, h.newSessions), nil
}

// LoadSession resumes one in-memory session.
func (h *fakeHost) LoadSession(ctx context.Context, sessionID string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.failLoad > 0 {
		h.failLoad--
		return "", errors.New("fake host: session/load failed")
	}
	h.loads++
	if sessionID == "" {
		sessionID = fmt.Sprintf("%s-session", h.sessionPrefix)
	}
	return sessionID, nil
}

// Prompt answers one turn.
func (h *fakeHost) Prompt(ctx context.Context, sessionID string, text string) (acp.PromptResult, error) {
	h.mu.Lock()
	gate := h.promptGate
	h.mu.Unlock()
	if gate != nil {
		gate(ctx)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.failPrompt > 0 {
		h.failPrompt--
		return acp.PromptResult{}, errors.New("fake host: session/prompt failed")
	}
	h.prompts = append(h.prompts, text)
	if len(text) > 0 && text[0] == '#' {
		h.lastHandoff = text
	}
	return acp.PromptResult{StopReason: "end_turn"}, nil
}

// setPromptGate installs the hook that runs before a prompt answers. It is
// called without the host lock held, so the gate may block.
func (h *fakeHost) setPromptGate(fn func(ctx context.Context)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.promptGate = fn
}

// promptCount reports how many prompts answered.
func (h *fakeHost) promptCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.prompts)
}

// promptTexts reports the text of every prompt the host answered.
func (h *fakeHost) promptTexts() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.prompts...)
}

// hasPrompt reports whether one prompt carried the text.
func (h *fakeHost) hasPrompt(text string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, prompt := range h.prompts {
		if prompt == text {
			return true
		}
	}
	return false
}

// setFailPrompt makes the next count prompts fail.
func (h *fakeHost) setFailPrompt(count int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failPrompt = count
}

// setFailLoad makes the next count session/load calls fail.
func (h *fakeHost) setFailLoad(count int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failLoad = count
}

// setFailNew makes the next count session/new calls fail.
func (h *fakeHost) setFailNew(count int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failNew = count
}

// promptCounts reports how many prompts the host served and which texts it saw.
func (h *fakeHost) promptCounts() (int, []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.prompts), append([]string(nil), h.prompts...)
}

// sessionCounts reports how many sessions the host opened and how many it loaded.
func (h *fakeHost) sessionCounts() (int, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.newSessions, h.loads
}

// handoff reports the handoff prompt the host received, empty when it received
// none.
func (h *fakeHost) handoff() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lastHandoff
}

// fakeHosts reports a fresh fake host for every bot session.
type fakeHosts struct {
	mu    sync.Mutex
	hosts []*fakeHost
	err   error
	build func(index int) *fakeHost
}

// newFakeHosts builds a factory that hands out healthy hosts.
func newFakeHosts() *fakeHosts { return &fakeHosts{} }

// Host implements SessionHostFactory.
func (f *fakeHosts) Host(ctx context.Context, cfg SessionConfig) (acp.SessionHost, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	var host *fakeHost
	if f.build != nil {
		host = f.build(len(f.hosts))
	} else {
		host = newFakeHost("fake-"+cfg.ProviderID, true)
	}
	f.hosts = append(f.hosts, host)
	return host, nil
}

// gatePrompts makes every host the factory builds from now on hold its prompts
// until release is closed. Each held prompt signals started before it waits, so
// a test can hold one turn open while it checks that nothing waits for it.
func (f *fakeHosts) gatePrompts(started chan<- struct{}, release <-chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.build = func(index int) *fakeHost {
		host := newFakeHost(fmt.Sprintf("fake-%d", index), true)
		host.setPromptGate(func(ctx context.Context) {
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-ctx.Done():
			}
		})
		return host
	}
}

// latest reports the newest host and how many were built.
func (f *fakeHosts) latest() (*fakeHost, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.hosts) == 0 {
		return nil, 0
	}
	return f.hosts[len(f.hosts)-1], len(f.hosts)
}

// recordingSink records the events the tree published.
type recordingSink struct {
	mu     sync.Mutex
	events []protocol.Event
	err    error
}

// EmitEvent records one event.
func (s *recordingSink) EmitEvent(ctx context.Context, event protocol.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.events = append(s.events, event)
	return nil
}

// kinds reports the kinds of every recorded event in order.
func (s *recordingSink) kinds() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.events))
	for _, event := range s.events {
		out = append(out, event.Kind)
	}
	return out
}

// count reports how many recorded events have the given kind.
func (s *recordingSink) count(kind string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := 0
	for _, event := range s.events {
		if event.Kind == kind {
			total++
		}
	}
	return total
}

// byKind reports the recorded events of one kind.
func (s *recordingSink) byKind(kind string) []protocol.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]protocol.Event, 0, len(s.events))
	for _, event := range s.events {
		if event.Kind == kind {
			out = append(out, event)
		}
	}
	return out
}

// testEnv bundles one supervisor with the fakes it runs on.
type testEnv struct {
	t        *testing.T
	clock    *testClock
	work     *fakeWork
	launcher *fakeLauncher
	events   *recordingSink
	hosts    *fakeHosts
	sup      *Supervisor
	worktree string
}

// newTestEnv builds a supervisor on fakes. mutate adjusts the configuration
// before the tree starts.
func newTestEnv(t *testing.T, mutate func(*Config)) *testEnv {
	t.Helper()
	clock := newTestClock()
	work := newFakeWork()
	launcher := newFakeLauncher()
	events := &recordingSink{}
	hosts := newFakeHosts()
	root := t.TempDir()
	cfg := Config{
		Work:              work,
		Events:            events,
		Launcher:          launcher,
		Hosts:             hosts,
		Now:               clock.Now,
		Bots:              []BotConfig{{DomainID: "work", Name: "Work Bot", Avatar: "work.png", ProviderID: "fake", Goal: "keep work moving"}},
		DefaultProjectID:  "proj-1",
		WorktreeRoot:      root,
		IdleTimeout:       time.Hour,
		QuotaPollInterval: 5 * time.Millisecond,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	sup, err := NewSupervisor(context.Background(), cfg)
	if err != nil {
		t.Fatalf("NewSupervisor() = %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		if err := sup.Close(ctx); err != nil {
			t.Errorf("Close() = %v", err)
		}
	})
	return &testEnv{
		t:        t,
		clock:    clock,
		work:     work,
		launcher: launcher,
		events:   events,
		hosts:    hosts,
		sup:      sup,
		worktree: root,
	}
}

// bot reports the configured L1 bot of the environment.
func (e *testEnv) bot(domainID string) *Bot {
	e.t.Helper()
	handle, err := e.sup.Bot(domainID)
	if err != nil {
		e.t.Fatalf("Bot(%q) = %v", domainID, err)
	}
	return handle
}

// lead reports the L2 lead of the default project, starting it on demand.
func (e *testEnv) lead() *Lead {
	e.t.Helper()
	handle, err := e.sup.ProjectLead("proj-1", "work")
	if err != nil {
		e.t.Fatalf("ProjectLead() = %v", err)
	}
	return handle
}

// readyWork queues one ready work item of the default project.
func (e *testEnv) readyWork(workID string) hive.Work {
	work := hive.Work{
		WorkID:    workID,
		ProjectID: "proj-1",
		Kind:      "task",
		Title:     "Implement " + workID,
		Status:    "ready",
		Owner:     "lead:proj-1",
		Objective: "reach the objective of " + workID,
		Acceptance: []string{
			"the tests of " + workID + " pass",
		},
		ScopePaths: []string{"honeycomb/internal/orchestrator/**"},
		Version:    1,
	}
	e.work.queueReady(work)
	return work
}

// awaitLead polls the lead status until condition holds.
func (e *testEnv) awaitLead(ctx context.Context, lead *Lead, condition func(LeadStatus) bool) LeadStatus {
	e.t.Helper()
	var last LeadStatus
	waitFor(e.t, testTimeout, func() bool {
		status, err := lead.Status(ctx)
		if err != nil {
			return false
		}
		last = status
		return condition(status)
	})
	return last
}

// awaitBot polls the bot status until condition holds.
func (e *testEnv) awaitBot(ctx context.Context, bot *Bot, condition func(BotStatus) bool) BotStatus {
	e.t.Helper()
	var last BotStatus
	waitFor(e.t, testTimeout, func() bool {
		status, err := bot.Status(ctx)
		if err != nil {
			return false
		}
		last = status
		return condition(status)
	})
	return last
}
