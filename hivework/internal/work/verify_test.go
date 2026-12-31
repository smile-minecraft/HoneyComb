package work

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// unitContractsJSON declares one contract governing every hivework path, which
// is the shape the repository uses.
const unitContractsJSON = `{
  "version": 1,
  "contracts": [
    {"id": "unit", "name": "unit suite", "paths": ["hivework/**"], "command": ["go", "test", "./..."]}
  ]
}`

// unitContractCommand is the command line the contract above runs.
const unitContractCommand = "go test ./..."

// cleanDiff is a diff that only adds a harmless line inside the work scope.
func cleanDiff() string {
	return diffFor("hivework/internal/work/x.go", "func helper() {}")
}

// failingOutput is a verification failure whose only volatile difference from
// failingOutputAgain is the timing token.
const (
	failingOutput      = "FAIL\thivework/internal/work\t0.12s\n--- FAIL: TestClaim (0.12s)"
	failingOutputAgain = "FAIL\thivework/internal/work\t9.98s\n--- FAIL: TestClaim (9.98s)"
	otherFailingOutput = "panic: runtime error: index out of range [3] with length 2"
)

func TestDefaultErrorSignatureStability(t *testing.T) {
	tests := []struct {
		name       string
		left       string
		right      string
		wantEquals bool
	}{
		{name: "same failure with different timings", left: failingOutput, right: failingOutputAgain, wantEquals: true},
		{name: "different failures differ", left: failingOutput, right: otherFailingOutput, wantEquals: false},
		{name: "identical output", left: failingOutput, right: failingOutput, wantEquals: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			left := defaultErrorSignature(test.left)
			right := defaultErrorSignature(test.right)
			if len(left) != 16 {
				t.Fatalf("signature = %q, want 16 hex characters", left)
			}
			if (left == right) != test.wantEquals {
				t.Fatalf("signatures %q and %q equal = %v, want %v", left, right, left == right, test.wantEquals)
			}
		})
	}
	if got := defaultErrorSignature("$ go test ./...\nall good\n"); got == "" {
		t.Error("signature of a clean output = empty, want a stable fallback signature")
	}
}

// verifyWith runs one verification pass with a canned command result.
func (f *fixture) verifyWith(work Work, result CommandResult, input VerifyInput) VerifyResult {
	f.t.Helper()
	f.runner.set(unitContractCommand, result)
	input.WorkID = work.WorkID
	input.ExpectedVersion = work.Version
	if input.Actor == "" {
		input.Actor = testActor
	}
	verified, err := f.svc.VerifyRun(f.ctx, input)
	if err != nil {
		f.t.Fatalf("VerifyRun() error = %v", err)
	}
	return verified
}

func TestVerifyRunRecordsServerIssuedEvidence(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "verify me", ScopePaths: []string{"hivework/**"}, BaseCommit: testBase1})
	claimed := f.claimWithContracts(created, "verify")
	f.git.setDiff(cleanDiff())

	result := f.verifyWith(claimed, CommandResult{ExitCode: 0, Stdout: "ok  hivework/internal/work  0.01s", Duration: 500 * time.Millisecond}, VerifyInput{})

	if !result.Passed {
		t.Fatalf("passed = false, want true")
	}
	if result.ExitCode != 0 {
		t.Errorf("exit_code = %d, want 0", result.ExitCode)
	}
	if result.WorktreeHash != "hash-1" {
		t.Errorf("worktree_hash = %q, want the current fingerprint", result.WorktreeHash)
	}
	if got := strings.Join(result.ContractIDs, ","); got != "unit" {
		t.Errorf("contract ids = %q, want unit", got)
	}
	if !result.Evidence.ServerIssued {
		t.Error("evidence server_issued = false, want true")
	}
	if result.Evidence.Command != unitContractCommand {
		t.Errorf("evidence command = %q, want %q", result.Evidence.Command, unitContractCommand)
	}
	if result.Evidence.DurationMS == nil || *result.Evidence.DurationMS != 500 {
		t.Errorf("evidence duration_ms = %v, want 500", result.Evidence.DurationMS)
	}
	if result.Work.VerifyAttempts != 1 {
		t.Errorf("verify_attempts = %d, want 1", result.Work.VerifyAttempts)
	}
	if result.Work.SameErrorStreak != 0 {
		t.Errorf("same_error_streak = %d, want 0 after a pass", result.Work.SameErrorStreak)
	}
	if got := f.countEvents(created.WorkID, EventWorkVerifyCompleted); got != 1 {
		t.Errorf("work.verify_completed events = %d, want 1", got)
	}
	rows := f.evidenceRows(created.WorkID)
	if len(rows) != 1 {
		t.Fatalf("evidence rows = %d, want 1", len(rows))
	}
	if !rows[0].ServerIssued || rows[0].WorktreeHash != "hash-1" {
		t.Errorf("stored evidence = %+v, want a server issued row for hash-1", rows[0])
	}
	if rows[0].ExitCode == nil || *rows[0].ExitCode != 0 {
		t.Errorf("stored exit_code = %v, want 0", rows[0].ExitCode)
	}
	if got := f.runner.callList(); len(got) != 1 || got[0] != unitContractCommand {
		t.Errorf("runner calls = %v, want [%s]", got, unitContractCommand)
	}
}

// claimWithContracts claims a work item on a worktree that declares the unit
// contract, which is what the verification flows need.
func (f *fixture) claimWithContracts(work Work, name string) Work {
	f.t.Helper()
	worktree := f.worktree(name)
	f.writeContracts(worktree, unitContractsJSON)
	return f.claim(work, name)
}

func TestVerifyRunRejectsUnknownContract(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "unknown contract", ScopePaths: []string{"hivework/**"}})
	claimed := f.claimWithContracts(created, "unknown")

	_, err := f.svc.VerifyRun(f.ctx, VerifyInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           testActor,
		Contracts:       []string{"does-not-exist"},
	})
	expectCode(t, err, CodeInvalidArgument)
	if got := f.countRows("evidence"); got != 0 {
		t.Errorf("evidence rows = %d, want 0 after a rejected verify", got)
	}
}

func TestVerifyRunRequiresWorktreeAndActor(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "no worktree", ScopePaths: []string{"hivework/**"}})

	_, err := f.svc.VerifyRun(f.ctx, VerifyInput{
		WorkID:          created.WorkID,
		ExpectedVersion: created.Version,
		Actor:           testActor,
	})
	expectCode(t, err, CodeInvalidArgument)

	claimed := f.claimWithContracts(created, "no-actor")
	_, err = f.svc.VerifyRun(f.ctx, VerifyInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
	})
	expectCode(t, err, CodeInvalidArgument)
}

func TestVerifyRunRejectsStaleVersion(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "stale verify", ScopePaths: []string{"hivework/**"}})
	claimed := f.claimWithContracts(created, "stale")
	f.git.setDiff(cleanDiff())

	_, err := f.svc.VerifyRun(f.ctx, VerifyInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version - 1,
		Actor:           testActor,
	})
	expectCode(t, err, CodeVersionConflict)
}

func TestVerifyRunLoopBreakerOnRepeatedFailure(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "loop breaker", ScopePaths: []string{"hivework/**"}, BaseCommit: testBase1})
	claimed := f.claimWithContracts(created, "loop-breaker")
	f.git.setDiff(cleanDiff())

	work := claimed
	for attempt := 1; attempt <= loopBreakerStreak; attempt++ {
		result := f.verifyWith(work, CommandResult{ExitCode: 1, Stdout: failingOutput, Stderr: "exit status 1"}, VerifyInput{})
		work = result.Work
		if result.Passed {
			t.Fatalf("attempt %d passed = true, want a failure", attempt)
		}
		if result.Work.VerifyAttempts != attempt {
			t.Errorf("attempt %d verify_attempts = %d, want %d", attempt, result.Work.VerifyAttempts, attempt)
		}
		if result.Work.SameErrorStreak != attempt {
			t.Errorf("attempt %d same_error_streak = %d, want %d", attempt, result.Work.SameErrorStreak, attempt)
		}
		wantTripped := attempt == loopBreakerStreak
		if result.LoopBreakerTripped != wantTripped {
			t.Errorf("attempt %d loop_breaker_tripped = %v, want %v", attempt, result.LoopBreakerTripped, wantTripped)
		}
		if wantTripped && result.Work.Status != StatusBlocked {
			t.Errorf("attempt %d status = %q, want blocked", attempt, result.Work.Status)
		}
		if !wantTripped && result.Work.Status != StatusInProgress {
			t.Errorf("attempt %d status = %q, want in_progress", attempt, result.Work.Status)
		}
	}

	if got := f.countEvents(created.WorkID, EventWorkLoopBreakerTripped); got != 1 {
		t.Errorf("work.loop_breaker_tripped events = %d, want 1", got)
	}
	if got := f.reload(created.WorkID); got.Status != StatusBlocked || got.SameErrorStreak != loopBreakerStreak {
		t.Errorf("stored work = %+v, want a blocked item with streak %d", got.Status, loopBreakerStreak)
	}
	tripped := f.events(created.WorkID)
	last := tripped[len(tripped)-1]
	if last.Kind != EventWorkLoopBreakerTripped {
		t.Fatalf("last event = %q, want %q", last.Kind, EventWorkLoopBreakerTripped)
	}
	if !strings.Contains(last.Payload, "same-error-streak") {
		t.Errorf("payload = %s, want the trip reason", last.Payload)
	}
}

func TestVerifyRunLoopBreakerOnMaxAttempts(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{
		Title:             "attempt ceiling",
		ScopePaths:        []string{"hivework/**"},
		BaseCommit:        testBase1,
		MaxVerifyAttempts: intPtr(2),
	})
	claimed := f.claimWithContracts(created, "ceiling")
	f.git.setDiff(cleanDiff())

	first := f.verifyWith(claimed, CommandResult{ExitCode: 1, Stdout: failingOutput}, VerifyInput{})
	if first.LoopBreakerTripped {
		t.Fatal("first attempt tripped the loop breaker, want it to wait for the ceiling")
	}
	second := f.verifyWith(first.Work, CommandResult{ExitCode: 1, Stdout: otherFailingOutput}, VerifyInput{})
	if !second.LoopBreakerTripped {
		t.Fatal("second attempt did not trip the loop breaker at the attempt ceiling")
	}
	if second.Work.SameErrorStreak != 1 {
		t.Errorf("same_error_streak = %d, want 1 because the failure changed", second.Work.SameErrorStreak)
	}
	if second.Work.Status != StatusBlocked {
		t.Errorf("status = %q, want blocked", second.Work.Status)
	}
	payload := f.events(created.WorkID)
	last := payload[len(payload)-1]
	if !strings.Contains(last.Payload, "max-verify-attempts") {
		t.Errorf("payload = %s, want the max-verify-attempts reason", last.Payload)
	}
}

func TestVerifyRunClearsStreakOnSuccess(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "recover", ScopePaths: []string{"hivework/**"}, BaseCommit: testBase1})
	claimed := f.claimWithContracts(created, "recover")
	f.git.setDiff(cleanDiff())

	failed := f.verifyWith(claimed, CommandResult{ExitCode: 1, Stdout: failingOutput}, VerifyInput{})
	if failed.Work.SameErrorStreak != 1 {
		t.Fatalf("same_error_streak = %d, want 1", failed.Work.SameErrorStreak)
	}
	passed := f.verifyWith(failed.Work, CommandResult{ExitCode: 0, Stdout: "ok  hivework/internal/work  0.02s"}, VerifyInput{})
	if !passed.Passed {
		t.Fatal("passed = false, want true")
	}
	if passed.Work.SameErrorStreak != 0 || passed.Work.LastErrorSig != "" {
		t.Errorf("streak = %d, signature = %q, want both cleared", passed.Work.SameErrorStreak, passed.Work.LastErrorSig)
	}
	if passed.Work.VerifyAttempts != 2 {
		t.Errorf("verify_attempts = %d, want 2 because attempts are cumulative", passed.Work.VerifyAttempts)
	}
	if got := f.countEvents(created.WorkID, EventWorkLoopBreakerTripped); got != 0 {
		t.Errorf("work.loop_breaker_tripped events = %d, want 0", got)
	}
}

// twoContractsJSON declares two contracts the changed path matches, so a test
// can tell a named selection from an automatic one.
const twoContractsJSON = `{
  "version": 1,
  "contracts": [
    {"id": "unit", "name": "unit suite", "paths": ["hivework/**"], "command": ["go", "test", "./..."]},
    {"id": "ui", "name": "ui suite", "paths": ["hivework/**"], "command": ["bun", "test"]}
  ]
}`

func TestVerifyRunExplicitContractSelection(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "explicit contracts", ScopePaths: []string{"hivework/**"}, BaseCommit: testBase1})
	worktree := f.worktree("explicit")
	f.writeContracts(worktree, twoContractsJSON)
	claimed := f.claim(created, "explicit")
	f.git.setDiff(cleanDiff())

	// Both contracts cover the change, but the caller names the one it wants.
	result := f.verifyWith(claimed, CommandResult{ExitCode: 0, Stdout: "ok"}, VerifyInput{Contracts: []string{"unit"}})
	if !result.Passed {
		t.Error("explicit selection passed = false, want true")
	}
	if got := strings.Join(result.ContractIDs, ","); got != "unit" {
		t.Errorf("contract ids = %q, want the named contract only", got)
	}
	if got := f.runner.callList(); len(got) != 1 || got[0] != unitContractCommand {
		t.Errorf("runner calls = %v, want [%s]", got, unitContractCommand)
	}
	if got := result.Evidence.Details["selection"]; got != verifySelectionExplicit {
		t.Errorf("evidence details selection = %v, want %q", got, verifySelectionExplicit)
	}
}

func TestVerifyRunRejectsMalformedContractsFile(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "malformed contracts", ScopePaths: []string{"hivework/**"}})
	worktree := f.worktree("malformed")
	f.writeContracts(worktree, "{not json")
	claimed := f.claim(created, "malformed")
	if claimed.WorktreePath != worktree {
		t.Fatalf("worktree_path = %q, want %q", claimed.WorktreePath, worktree)
	}
	_, err := f.svc.VerifyRun(f.ctx, VerifyInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           testActor,
	})
	expectCode(t, err, CodeVerificationUnavailable)
}
func TestLoadVerifyContractsValidatesContractDir(t *testing.T) {
	tests := []struct {
		name    string
		dir     string
		wantDir string
		wantErr bool
	}{
		{name: "absent dir runs at the worktree root", dir: "", wantDir: ""},
		{name: "relative dir", dir: "hivework", wantDir: "hivework"},
		{name: "relative dir with a leading dot", dir: "./hivework/internal", wantDir: "hivework/internal"},
		{name: "relative dir with a trailing separator", dir: "hivework/", wantDir: "hivework"},
		{name: "dot means the root", dir: ".", wantDir: ""},
		{name: "absolute path", dir: "/etc", wantErr: true},
		{name: "climbs out of the worktree", dir: "../outside", wantErr: true},
		{name: "climbs out through a nested path", dir: "hivework/../../outside", wantErr: true},
		{name: "glob pattern", dir: "packages/*", wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			worktree := t.TempDir()
			document := VerifyContractDocument{
				Version: verifyContractDocumentVersion,
				Contracts: []VerifyContract{{
					ID:      "unit",
					Name:    "unit suite",
					Paths:   []string{"hivework/**"},
					Command: []string{"go", "test", "./..."},
					Dir:     test.dir,
				}},
			}
			encoded, marshalErr := json.Marshal(document)
			if marshalErr != nil {
				t.Fatalf("Marshal() error = %v", marshalErr)
			}
			if err := os.MkdirAll(filepath.Join(worktree, ".hivework"), 0o755); err != nil {
				t.Fatalf("MkdirAll() error = %v", err)
			}
			if err := os.WriteFile(filepath.Join(worktree, ".hivework", "verify-contracts.json"), encoded, 0o600); err != nil {
				t.Fatalf("WriteFile() error = %v", err)
			}

			contracts, declared, err := loadVerifyContracts(worktree)
			if test.wantErr {
				expectCode(t, err, CodeVerificationUnavailable)
				return
			}
			if err != nil {
				t.Fatalf("loadVerifyContracts() error = %v", err)
			}
			if !declared {
				t.Error("declared = false, want true because the file is readable")
			}
			if len(contracts) != 1 {
				t.Fatalf("contracts = %v, want one", contracts)
			}
			if contracts[0].Dir != test.wantDir {
				t.Errorf("contract dir = %q, want %q", contracts[0].Dir, test.wantDir)
			}
		})
	}
}

func TestVerifyRunRunsContractInItsDeclaredDirectory(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "nested contract", ScopePaths: []string{"hivework/**"}, BaseCommit: testBase1})
	worktree := f.worktree("nested")
	f.writeContracts(worktree, `{
  "version": 1,
  "contracts": [
    {"id": "unit", "name": "unit suite", "paths": ["hivework/**"], "command": ["go", "test", "./..."], "dir": "hivework"}
  ]
}`)
	claimed := f.claim(created, "nested")
	if claimed.WorktreePath != worktree {
		t.Fatalf("worktree_path = %q, want %q", claimed.WorktreePath, worktree)
	}
	f.git.setDiff(cleanDiff())

	result := f.verifyWith(claimed, CommandResult{ExitCode: 0, Stdout: "ok"}, VerifyInput{})
	if !result.Passed {
		t.Fatalf("passed = false, want true")
	}
	dirs := f.runner.dirList()
	if len(dirs) != 1 {
		t.Fatalf("runner dirs = %v, want one run", dirs)
	}
	if want := filepath.Join(worktree, "hivework"); dirs[0] != want {
		t.Errorf("run dir = %q, want %q", dirs[0], want)
	}
}

func TestVerifyRunAttachesSuggestedContractsWhenNoneAreDeclared(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "no contracts", ScopePaths: []string{"hivework/**"}, BaseCommit: testBase1})
	worktree := f.worktree("suggested")
	if err := os.WriteFile(filepath.Join(worktree, "go.mod"), []byte("module example.com/demo\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(go.mod) error = %v", err)
	}
	claimed := f.claim(created, "suggested")
	f.git.setDiff(cleanDiff())

	_, err := f.svc.VerifyRun(f.ctx, VerifyInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           testActor,
	})
	expectCode(t, err, CodeVerificationUnavailable)
	suggestions := suggestedContractsOf(t, err)
	ids := make([]string, 0, len(suggestions))
	for _, suggestion := range suggestions {
		ids = append(ids, suggestion.ID)
	}
	if !strings.Contains(strings.Join(ids, ","), "go-test") {
		t.Errorf("suggested ids = %v, want the go module contracts", ids)
	}
}

func TestVerifyRunAttachesSuggestedContractsWhenNoneApply(t *testing.T) {
	f := newFixture(t)
	created := f.create(CreateInput{Title: "unmatched contract", ScopePaths: []string{"hivework/**"}, BaseCommit: testBase1})
	worktree := f.worktree("unmatched")
	f.writeContracts(worktree, `{
  "version": 1,
  "contracts": [
    {"id": "other", "name": "other paths", "paths": ["apps/**"], "command": ["go", "test", "./..."]}
  ]
}`)
	if err := os.WriteFile(filepath.Join(worktree, "package.json"), []byte(`{"scripts":{"test":"vitest"}}`), 0o600); err != nil {
		t.Fatalf("WriteFile(package.json) error = %v", err)
	}
	claimed := f.claim(created, "unmatched")
	f.git.setDiff(cleanDiff())

	_, err := f.svc.VerifyRun(f.ctx, VerifyInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           testActor,
	})
	expectCode(t, err, CodeVerificationUnavailable)
	suggestions := suggestedContractsOf(t, err)
	ids := make([]string, 0, len(suggestions))
	for _, suggestion := range suggestions {
		ids = append(ids, suggestion.ID)
	}
	if !strings.Contains(strings.Join(ids, ","), "node-test") {
		t.Errorf("suggested ids = %v, want the package.json test script", ids)
	}
}

// suggestedContractsOf reads the suggestion list attached to a verification
// error that reports the absence of a usable contract.
func suggestedContractsOf(t *testing.T, err error) []VerifyContract {
	t.Helper()
	var structured *Error
	if !errors.As(err, &structured) {
		t.Fatalf("error = %v, want a structured error", err)
	}
	suggestions, ok := structured.Details["suggested_contracts"].([]VerifyContract)
	if !ok || len(suggestions) == 0 {
		t.Fatalf("details = %v, want suggested_contracts", structured.Details)
	}
	return suggestions
}

// requirePOSIXShell skips a process tree test on platforms without a POSIX
// shell to build the tree with.
func requirePOSIXShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("process tree test needs a POSIX shell")
	}
}

// leakyCommand builds a shell command that leaves a background descendant
// holding the contract's output pipe and writing a marker file shortly after
// the timeout, so both a stuck pipe and an unreaped descendant are visible.
func leakyCommand(marker string) string {
	return fmt.Sprintf("(sleep 1; touch %q) & sleep 60", marker)
}

// assertNoDescendantLeak waits past the descendant's delay and reports whether
// the marker file was written, which only a surviving descendant can do.
func assertNoDescendantLeak(t *testing.T, marker string) {
	t.Helper()
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("background descendant survived the timeout: stat(%q) error = %v", marker, err)
	}
}

func TestRunVerifyContractsTimesOutAndReclaimsProcessTree(t *testing.T) {
	requirePOSIXShell(t)
	svc := &Service{runner: execRunner{}}
	worktree := t.TempDir()
	marker := filepath.Join(worktree, "leaked")
	contract := VerifyContract{
		ID:      "slow",
		Name:    "slow contract",
		Paths:   []string{"hivework/**"},
		Command: []string{"sh", "-c", leakyCommand(marker)},
	}

	started := time.Now()
	execution, err := svc.runVerifyContracts(context.Background(), worktree, []VerifyContract{contract}, 300*time.Millisecond)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("runVerifyContracts() error = %v", err)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("runVerifyContracts() took %v, want the timeout to end the process tree promptly", elapsed)
	}
	if len(execution.Outcomes) != 1 {
		t.Fatalf("outcomes = %v, want one", execution.Outcomes)
	}
	outcome := execution.Outcomes[0]
	if !outcome.TimedOut {
		t.Errorf("timed_out = false, want true: the contract exceeded its timeout")
	}
	if outcome.ExitCode != 124 {
		t.Errorf("contract exit_code = %d, want 124", outcome.ExitCode)
	}
	if execution.ExitCode != 124 {
		t.Errorf("execution exit_code = %d, want 124", execution.ExitCode)
	}
	if !strings.Contains(execution.Output, "timed out after") {
		t.Errorf("output = %q, want a timeout annotation", execution.Output)
	}
	assertNoDescendantLeak(t, marker)
}

func TestExecRunnerReclaimsProcessTreeOnContextTimeout(t *testing.T) {
	requirePOSIXShell(t)
	worktree := t.TempDir()
	marker := filepath.Join(worktree, "leaked")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	started := time.Now()
	result, err := execRunner{}.Run(ctx, "sh", []string{"-c", leakyCommand(marker)}, worktree)
	elapsed := time.Since(started)
	if elapsed > 10*time.Second {
		t.Fatalf("Run() took %v, want the timeout to end the process tree promptly", elapsed)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run() error = %v, want context.DeadlineExceeded", err)
	}
	if result.ExitCode == 0 {
		t.Errorf("exit_code = %d, want a failure code for a timed out command", result.ExitCode)
	}
	assertNoDescendantLeak(t, marker)
}

func TestVerifyRunRecordsContractTimeout(t *testing.T) {
	requirePOSIXShell(t)
	f := newFixture(t)
	created := f.create(CreateInput{Title: "timeout contract", ScopePaths: []string{"hivework/**"}, BaseCommit: testBase1})
	worktree := f.worktree("timeout")
	marker := filepath.Join(worktree, "leaked")
	f.writeContracts(worktree, fmt.Sprintf(`{
  "version": 1,
  "contracts": [
    {"id": "slow", "name": "slow suite", "paths": ["hivework/**"], "command": ["sh", "-c", %q]}
  ]
}`, leakyCommand(marker)))
	claimed := f.claim(created, "timeout")
	f.git.setDiff(cleanDiff())

	svc, err := New(f.store, WithClock(f.clock), WithGitInspector(f.git), WithCommandRunner(execRunner{}))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	started := time.Now()
	result, err := svc.VerifyRun(f.ctx, VerifyInput{
		WorkID:          claimed.WorkID,
		ExpectedVersion: claimed.Version,
		Actor:           testActor,
		Timeout:         300 * time.Millisecond,
	})
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("VerifyRun() error = %v", err)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("VerifyRun() took %v, want the timeout to end the process tree promptly", elapsed)
	}
	if result.Passed {
		t.Error("passed = true, want false")
	}
	if result.ExitCode != 124 {
		t.Errorf("exit_code = %d, want 124", result.ExitCode)
	}
	if len(result.Outcomes) != 1 || !result.Outcomes[0].TimedOut {
		t.Errorf("outcomes = %v, want one timed out contract", result.Outcomes)
	}
	if !strings.Contains(result.Evidence.Output, "timed out after") {
		t.Errorf("evidence output = %q, want a timeout annotation", result.Evidence.Output)
	}
	assertNoDescendantLeak(t, marker)
}
