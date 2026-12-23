package work

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
)

// testClock is a deterministic clock shared by the service and the tests.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock() *testClock {
	return &testClock{now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// fakeGit is a scriptable GitInspector so the gates can be driven without a
// real repository.
type fakeGit struct {
	mu             sync.Mutex
	upstreamBase   string
	fingerprint    string
	diff           string
	ancestorPairs  map[string]bool
	upstreamErr    error
	fingerprintErr error
	diffErr        error
	ancestorErr    error
	diffCalls      []string
}

const (
	testBase0 = "0000000000000000000000000000000000000000"
	testBase1 = "1111111111111111111111111111111111111111"
	testBase2 = "2222222222222222222222222222222222222222"
	testBase9 = "9999999999999999999999999999999999999999"
)

func newFakeGit() *fakeGit {
	return &fakeGit{
		upstreamBase:  testBase1,
		fingerprint:   "hash-1",
		ancestorPairs: map[string]bool{},
	}
}

func (g *fakeGit) setUpstream(base string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.upstreamBase = base
}

func (g *fakeGit) setFingerprint(fingerprint string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fingerprint = fingerprint
}

func (g *fakeGit) setDiff(diff string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.diff = diff
}

func (g *fakeGit) setUpstreamErr(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.upstreamErr = err
}

func (g *fakeGit) setFingerprintErr(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fingerprintErr = err
}

func (g *fakeGit) setDiffErr(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.diffErr = err
}

func (g *fakeGit) markAncestor(ancestor, descendant string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ancestorPairs[ancestor+"->"+descendant] = true
}

func (g *fakeGit) UpstreamBase(context.Context, string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.upstreamErr != nil {
		return "", g.upstreamErr
	}
	return g.upstreamBase, nil
}

func (g *fakeGit) Fingerprint(context.Context, string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.fingerprintErr != nil {
		return "", g.fingerprintErr
	}
	return g.fingerprint, nil
}

func (g *fakeGit) Diff(_ context.Context, worktreePath, baseCommit string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.diffCalls = append(g.diffCalls, baseCommit)
	if g.diffErr != nil {
		return "", g.diffErr
	}
	return g.diff, nil
}

func (g *fakeGit) IsAncestor(_ context.Context, _ string, ancestor, descendant string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ancestorErr != nil {
		return false, g.ancestorErr
	}
	return g.ancestorPairs[ancestor+"->"+descendant], nil
}

// fakeRunner is a scriptable CommandRunner keyed by the full command line.
type fakeRunner struct {
	mu      sync.Mutex
	results map[string]CommandResult
	errs    map[string]error
	calls   []string
	dirs    []string
}

func newFakeRunner() *fakeRunner {
	return &fakeRunner{
		results: map[string]CommandResult{},
		errs:    map[string]error{},
	}
}

func (r *fakeRunner) set(command string, result CommandResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.results[command] = result
}

func (r *fakeRunner) setErr(command string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errs[command] = err
}

func (r *fakeRunner) callList() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.calls...)
}

// dirList returns the working directory of every command the runner saw.
func (r *fakeRunner) dirList() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.dirs...)
}

func (r *fakeRunner) Run(_ context.Context, name string, args []string, dir string) (CommandResult, error) {
	key := strings.Join(append([]string{name}, args...), " ")
	r.mu.Lock()
	r.calls = append(r.calls, key)
	r.dirs = append(r.dirs, dir)
	err := r.errs[key]
	result, ok := r.results[key]
	r.mu.Unlock()

	if err != nil {
		return CommandResult{ExitCode: -1}, err
	}
	if !ok {
		return CommandResult{ExitCode: 0}, nil
	}
	return result, nil
}

// fixture bundles a migrated store, the service under test and the fakes.
type fixture struct {
	t       *testing.T
	ctx     context.Context
	svc     *Service
	store   *store.Store
	clock   *testClock
	git     *fakeGit
	runner  *fakeRunner
	root    string
	project string
}

const (
	testProjectID = "proj-1"
	testDomainID  = "dom-1"
	testActor     = "worker-a"
	testReviewer  = "reviewer-b"
)

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()

	st, err := store.Open(ctx, filepath.Join(root, "hivework.db"))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("store.Close() error = %v", err)
		}
	})
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("store.Migrate() error = %v", err)
	}
	if _, err := st.EnsureDomain(ctx, store.Domain{DomainID: testDomainID, Slug: "honeycomb", Name: "HoneyComb"}); err != nil {
		t.Fatalf("store.EnsureDomain() error = %v", err)
	}
	projectRoot := filepath.Join(root, "repo")
	if err := os.MkdirAll(projectRoot, 0o755); err != nil {
		t.Fatalf("MkdirAll(repo) error = %v", err)
	}
	if _, err := st.RegisterProject(ctx, store.Project{
		ProjectID: testProjectID,
		DomainID:  testDomainID,
		CommonDir: filepath.Join(projectRoot, ".git"),
		RootPath:  projectRoot,
		Name:      "honeycomb",
	}); err != nil {
		t.Fatalf("store.RegisterProject() error = %v", err)
	}

	clock := newTestClock()
	git := newFakeGit()
	runner := newFakeRunner()
	svc, err := New(st, WithClock(clock), WithGitInspector(git), WithCommandRunner(runner))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return &fixture{t: t, ctx: ctx, svc: svc, store: st, clock: clock, git: git, runner: runner, root: root, project: testProjectID}
}

// worktree returns a per-test worktree directory to bind to a work item.
func (f *fixture) worktree(name string) string {
	f.t.Helper()
	dir := filepath.Join(f.root, "worktrees", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.t.Fatalf("MkdirAll(worktree) error = %v", err)
	}
	return dir
}

// writeContracts writes the verification contract declaration into a worktree.
func (f *fixture) writeContracts(worktreePath, body string) {
	f.t.Helper()
	dir := filepath.Join(worktreePath, ".hivework")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.t.Fatalf("MkdirAll(contracts) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "verify-contracts.json"), []byte(body), 0o600); err != nil {
		f.t.Fatalf("WriteFile(contracts) error = %v", err)
	}
}

// create inserts a work item with the fixture project and actor.
func (f *fixture) create(in CreateInput) Work {
	f.t.Helper()
	if in.ProjectID == "" {
		in.ProjectID = f.project
	}
	if in.Actor == "" {
		in.Actor = testActor
	}
	created, err := f.svc.CreateWork(f.ctx, in)
	if err != nil {
		f.t.Fatalf("CreateWork() error = %v", err)
	}
	// Advance the clock so that ties in creation time never decide an ordering
	// the tests assert on.
	f.clock.Advance(time.Second)
	return created
}

// claim moves a work item to in_progress on a fresh worktree.
func (f *fixture) claim(work Work, name string) Work {
	f.t.Helper()
	worktree := f.worktree(name)
	status := StatusInProgress
	worktreePath := worktree
	branch := "feat/" + name
	updated, err := f.svc.UpdateWork(f.ctx, UpdateInput{
		WorkID:          work.WorkID,
		ExpectedVersion: work.Version,
		Actor:           testActor,
		Status:          &status,
		WorktreePath:    &worktreePath,
		BranchName:      &branch,
	})
	if err != nil {
		f.t.Fatalf("UpdateWork(claim) error = %v", err)
	}
	return updated
}

// events returns the committed events of a work item in sequence order.
func (f *fixture) events(workID string) []store.EventRecord {
	f.t.Helper()
	records, err := f.store.ListEventsAfter(f.ctx, 0, 1000)
	if err != nil {
		f.t.Fatalf("ListEventsAfter() error = %v", err)
	}
	filtered := make([]store.EventRecord, 0, len(records))
	for _, record := range records {
		if record.WorkID == workID {
			filtered = append(filtered, record)
		}
	}
	return filtered
}

// eventKinds lists the event kinds recorded for a work item.
func (f *fixture) eventKinds(workID string) []string {
	f.t.Helper()
	records := f.events(workID)
	kinds := make([]string, 0, len(records))
	for _, record := range records {
		kinds = append(kinds, record.Kind)
	}
	return kinds
}

// countEvents counts the events of one kind for a work item.
func (f *fixture) countEvents(workID, kind string) int {
	f.t.Helper()
	count := 0
	for _, record := range f.events(workID) {
		if record.Kind == kind {
			count++
		}
	}
	return count
}

// evidenceRows returns the evidence rows of a work item in chronological order.
func (f *fixture) evidenceRows(workID string) []Evidence {
	f.t.Helper()
	rows, err := listEvidence(f.ctx, f.store.ReadDB(), workID)
	if err != nil {
		f.t.Fatalf("listEvidence() error = %v", err)
	}
	return rows
}

// countRows counts rows in a table, which is how the tests assert that a
// rejected call committed nothing.
func (f *fixture) countRows(table string) int {
	f.t.Helper()
	var count int
	if err := f.store.ReadDB().QueryRowContext(f.ctx, "SELECT COUNT(*) FROM "+table).Scan(&count); err != nil {
		f.t.Fatalf("count %s error = %v", table, err)
	}
	return count
}

// reload reads the current stored work item.
func (f *fixture) reload(workID string) Work {
	f.t.Helper()
	detail, err := f.svc.GetWork(f.ctx, workID)
	if err != nil {
		f.t.Fatalf("GetWork() error = %v", err)
	}
	return detail.Work
}

// expectCode fails when err does not carry the wanted structured code.
func expectCode(t *testing.T, err error, code string) *Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with code %s, got nil", code)
	}
	var structured *Error
	if !errors.As(err, &structured) {
		t.Fatalf("error %v is not a structured Error, want code %s", err, code)
	}
	if structured.Code != code {
		t.Fatalf("error code = %q (error = %v), want %q", structured.Code, err, code)
	}
	return structured
}

// stringPtr, durationPtr and intPtr build the pointer fields of UpdateInput.
func stringPtr(value string) *string { return &value }

func boolPtr(value bool) *bool { return &value }

func intPtr(value int) *int { return &value }

func stringsPtr(values []string) *[]string { return &values }

func durationPtr(value time.Duration) *time.Duration { return &value }

func statusPtr(value Status) *Status { return &value }
