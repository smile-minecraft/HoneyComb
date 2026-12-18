package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/eval"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// baseTime is the fixed clock reading every test starts at.
var baseTime = time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)

// testClock is a settable clock.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

// newTestClock returns a clock reading baseTime.
func newTestClock() *testClock {
	return &testClock{now: baseTime}
}

// Now returns the current test time.
func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward.
func (c *testClock) Advance(by time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(by)
}

// fakeGit answers the repository questions the work gates ask.
type fakeGit struct {
	mu          sync.Mutex
	base        string
	fingerprint string
	diff        string
	ancestor    bool
}

// newFakeGit returns an inspector describing a clean worktree.
func newFakeGit() *fakeGit {
	return &fakeGit{
		base:        "1111111111111111111111111111111111111111",
		fingerprint: "blake3:worktree",
		diff:        "",
		ancestor:    true,
	}
}

// UpstreamBase returns the configured merge-base.
func (g *fakeGit) UpstreamBase(_ context.Context, _ string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.base, nil
}

// Fingerprint returns the configured worktree fingerprint.
func (g *fakeGit) Fingerprint(_ context.Context, _ string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fingerprint, nil
}

// Diff returns the configured diff.
func (g *fakeGit) Diff(_ context.Context, _, _ string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.diff, nil
}

// IsAncestor reports the configured reachability answer.
func (g *fakeGit) IsAncestor(_ context.Context, _, _, _ string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.ancestor, nil
}

// setDiff makes later Diff calls return the given unified diff.
func (g *fakeGit) setDiff(diff string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.diff = diff
}

// fakeRunner answers verification commands with a fixed result.
type fakeRunner struct {
	mu      sync.Mutex
	result  CommandResult
	fail    map[string]CommandResult
	command []string
}

// newFakeRunner returns a runner whose commands exit zero.
func newFakeRunner() *fakeRunner {
	return &fakeRunner{result: CommandResult{ExitCode: 0, Stdout: "ok", Duration: time.Second}, fail: map[string]CommandResult{}}
}

// Run returns the configured result for the command.
func (r *fakeRunner) Run(_ context.Context, name string, args []string, _ string) (CommandResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := name
	for _, arg := range args {
		key += " " + arg
	}
	r.command = append(r.command, key)
	if result, ok := r.fail[key]; ok {
		return result, nil
	}
	return r.result, nil
}

// failCommand makes the given command fail with the exit code.
func (r *fakeRunner) failCommand(name string, args []string, exitCode int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := name
	for _, arg := range args {
		key += " " + arg
	}
	r.fail[key] = CommandResult{ExitCode: exitCode, Stdout: "boom", Stderr: "failed", Duration: time.Second}
}

// harness bundles everything one engine test needs.
type harness struct {
	t       *testing.T
	ctx     context.Context
	engine  Engine
	clock   *testClock
	git     *fakeGit
	runner  *fakeRunner
	dbPath  string
	domain  Domain
	project Project
	workdir string
}

// newHarness opens an engine over a temporary database with a registered domain
// and project.
func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	h := &harness{
		t:       t,
		ctx:     context.Background(),
		clock:   newTestClock(),
		git:     newFakeGit(),
		runner:  newFakeRunner(),
		dbPath:  filepath.Join(dir, "hivework.db"),
		workdir: filepath.Join(dir, "worktree"),
	}
	if err := os.MkdirAll(filepath.Join(h.workdir, ".hivework"), 0o755); err != nil {
		t.Fatalf("create worktree: %v", err)
	}

	open, err := Open(h.ctx, h.dbPath,
		WithClock(h.clock),
		WithGitInspector(h.git),
		WithCommandRunner(h.runner),
	)
	if err != nil {
		t.Fatalf("Open() = %v", err)
	}
	h.engine = open
	t.Cleanup(func() { _ = open.Close() })

	domain, err := open.EnsureDomain(h.ctx, EnsureDomainInput{Slug: "work", Name: "Work"})
	if err != nil {
		t.Fatalf("EnsureDomain() = %v", err)
	}
	h.domain = domain

	project, err := open.RegisterProject(h.ctx, RegisterProjectInput{
		ProjectID: "proj-alpha",
		DomainID:  domain.ID,
		CommonDir: filepath.Join(dir, "repo", ".git"),
		RootPath:  filepath.Join(dir, "repo"),
		Name:      "alpha",
	})
	if err != nil {
		t.Fatalf("RegisterProject() = %v", err)
	}
	h.project = project
	return h
}

// writeContracts writes the verification contract file of the worktree.
func (h *harness) writeContracts(t *testing.T) {
	t.Helper()
	body := `{"contracts":[{"id":"unit","command":["go","test","./..."],"paths":["**"]}]}`
	path := filepath.Join(h.workdir, ".hivework", "verify-contracts.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write contracts: %v", err)
	}
}

// createWork creates one work item in the harness project.
func (h *harness) createWork(t *testing.T, title string) Work {
	t.Helper()
	created, err := h.engine.CreateWork(h.ctx, CreateWorkInput{
		ProjectID:  h.project.ID,
		Title:      title,
		WorkType:   "feature",
		Objective:  "objective of " + title,
		ScopePaths: []string{"hivework/**"},
		Acceptance: []string{"tests pass"},
		Risk:       "medium",
		BaseCommit: h.git.base,
		Actor:      "lead",
	})
	if err != nil {
		t.Fatalf("CreateWork(%q) = %v", title, err)
	}
	return created
}

// claim moves a work item into progress with a worktree and a lease.
func (h *harness) claim(t *testing.T, work Work, owner string) Work {
	t.Helper()
	status := "in_progress"
	updated, err := h.engine.UpdateWork(h.ctx, UpdateWorkInput{
		WorkID:          work.WorkID,
		ExpectedVersion: work.Version,
		Actor:           owner,
		Status:          &status,
		Owner:           &owner,
		WorktreePath:    &h.workdir,
		BranchName:      stringPtr("feat/" + work.WorkID),
	})
	if err != nil {
		t.Fatalf("claim %s = %v", work.WorkID, err)
	}
	return updated
}

// stringPtr returns a pointer to value.
func stringPtr(value string) *string { return &value }

// runTelemetry builds one valid run telemetry record.
func runTelemetry(runID, model, role string, started time.Time) protocol.RunTelemetry {
	ended := started.Add(90 * time.Second)
	return protocol.RunTelemetry{
		RunID:            runID,
		SessionID:        "session-alpha",
		ProjectID:        "proj-alpha",
		WorkID:           "work-alpha",
		Harness:          "hivework",
		HarnessVersion:   "1.0.0",
		Model:            model,
		Role:             role,
		StartedAt:        started,
		EndedAt:          &ended,
		DurationMs:       90_000,
		StopReason:       "completed",
		Steps:            12,
		InputTokens:      1200,
		CacheReadTokens:  8800,
		CacheWriteTokens: 640,
		OutputTokens:     900,
		EstimatedCostUSD: 0.42,
		RawJSON:          json.RawMessage(`{"note":"run"}`),
	}
}

// outcome builds a clean review outcome.
func outcome(attempts int) eval.Outcome {
	return eval.Outcome{Attempts: attempts, Verdict: "approve", VerifiedGreen: true}
}
