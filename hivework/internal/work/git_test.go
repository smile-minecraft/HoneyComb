package work

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gitFixture wires the scripted runner behind the production git inspector so
// the plumbing parsing can be exercised without a real repository.
func gitFixture(t *testing.T) (gitClient, *fakeRunner, string) {
	t.Helper()
	runner := newFakeRunner()
	return gitClient{runner: runner}, runner, t.TempDir()
}

func TestFingerprintIsStableAndSensitive(t *testing.T) {
	client, runner, worktree := gitFixture(t)
	ctx := context.Background()

	runner.set("git rev-parse HEAD", CommandResult{Stdout: "abc123\n"})
	runner.set("git status --porcelain=v1 -z --untracked-files=all", CommandResult{Stdout: "?? notes.txt\x00"})
	runner.set("git diff --binary --no-ext-diff HEAD", CommandResult{Stdout: "diff --git a/x b/x\n"})
	runner.set("git ls-files --others --exclude-standard -z", CommandResult{Stdout: "notes.txt\x00"})
	if err := os.WriteFile(filepath.Join(worktree, "notes.txt"), []byte("first"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	first, err := client.Fingerprint(ctx, worktree)
	if err != nil {
		t.Fatalf("Fingerprint() error = %v", err)
	}
	repeat, err := client.Fingerprint(ctx, worktree)
	if err != nil {
		t.Fatalf("Fingerprint() error = %v", err)
	}
	if first != repeat {
		t.Fatalf("fingerprints differ between identical runs: %q and %q", first, repeat)
	}
	if len(first) != 64 {
		t.Errorf("fingerprint = %q, want 64 hex characters", first)
	}

	// Editing an untracked file changes the fingerprint.
	if err := os.WriteFile(filepath.Join(worktree, "notes.txt"), []byte("second"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	edited, err := client.Fingerprint(ctx, worktree)
	if err != nil {
		t.Fatalf("Fingerprint() error = %v", err)
	}
	if edited == first {
		t.Error("fingerprint unchanged after editing an untracked file, want a new value")
	}

	// A new commit changes it too.
	runner.set("git rev-parse HEAD", CommandResult{Stdout: "def456\n"})
	moved, err := client.Fingerprint(ctx, worktree)
	if err != nil {
		t.Fatalf("Fingerprint() error = %v", err)
	}
	if moved == edited {
		t.Error("fingerprint unchanged after HEAD moved, want a new value")
	}
}

func TestFingerprintRequiresWorktreeAndHead(t *testing.T) {
	client, runner, worktree := gitFixture(t)
	ctx := context.Background()

	_, err := client.Fingerprint(ctx, "   ")
	expectCode(t, err, CodeFingerprintUnavailable)

	runner.set("git rev-parse HEAD", CommandResult{ExitCode: 128, Stderr: "fatal: not a git repository"})
	_, err = client.Fingerprint(ctx, worktree)
	expectCode(t, err, CodeFingerprintUnavailable)
}

func TestUpstreamBaseFallsBackToOriginMain(t *testing.T) {
	client, runner, worktree := gitFixture(t)
	ctx := context.Background()

	runner.set("git rev-parse --verify --quiet @{upstream}^{commit}", CommandResult{ExitCode: 1})
	runner.set("git rev-parse --verify --quiet origin/HEAD^{commit}", CommandResult{ExitCode: 1})
	runner.set("git rev-parse --verify --quiet origin/main^{commit}", CommandResult{ExitCode: 0, Stdout: "def\n"})
	runner.set("git merge-base HEAD origin/main", CommandResult{Stdout: "mergebase\n"})

	base, err := client.UpstreamBase(ctx, worktree)
	if err != nil {
		t.Fatalf("UpstreamBase() error = %v", err)
	}
	if base != "mergebase" {
		t.Errorf("upstream base = %q, want mergebase", base)
	}
}

func TestUpstreamBaseReportsMissingRefs(t *testing.T) {
	client, runner, worktree := gitFixture(t)
	ctx := context.Background()
	for _, ref := range []string{"@{upstream}", "origin/HEAD", "origin/main", "origin/master", "main", "master"} {
		runner.set("git rev-parse --verify --quiet "+ref+"^{commit}", CommandResult{ExitCode: 1})
	}
	_, err := client.UpstreamBase(ctx, worktree)
	expectCode(t, err, CodeFingerprintUnavailable)
}

func TestDiffRendersUntrackedFiles(t *testing.T) {
	client, runner, worktree := gitFixture(t)
	ctx := context.Background()

	runner.set("git ls-files --others --exclude-standard -z", CommandResult{Stdout: "hivework/new.go\x00"})
	if err := os.MkdirAll(filepath.Join(worktree, "hivework"), 0o750); err != nil {
		t.Fatalf("MkdirAll error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(worktree, "hivework", "new.go"), []byte("package work\n//nolint:errcheck\n"), 0o600); err != nil {
		t.Fatalf("WriteFile error = %v", err)
	}

	diff, err := client.Diff(ctx, worktree, "base-1")
	if err != nil {
		t.Fatalf("Diff() error = %v", err)
	}
	if !strings.Contains(diff, "+++ b/hivework/new.go") {
		t.Fatalf("diff = %q, want the untracked file rendered as a new file", diff)
	}

	// The rendered diff must feed the hygiene scanner, otherwise a new file
	// could smuggle a bypass directive past the gate.
	report := ScanDiff(diff, []string{"hivework/**"})
	if len(report.Banned) != 1 || report.Banned[0].Kind != "nolint" {
		t.Fatalf("banned = %+v, want one nolint violation", report.Banned)
	}
	if got := strings.Join(report.ChangedFiles, ","); got != "hivework/new.go" {
		t.Errorf("changed files = %q, want hivework/new.go", got)
	}
}

func TestIsAncestorReadsExitCode(t *testing.T) {
	client, runner, worktree := gitFixture(t)
	ctx := context.Background()

	runner.set("git merge-base --is-ancestor base-1 base-2", CommandResult{ExitCode: 0})
	runner.set("git merge-base --is-ancestor base-2 base-1", CommandResult{ExitCode: 1})

	ancestor, err := client.IsAncestor(ctx, worktree, "base-1", "base-2")
	if err != nil {
		t.Fatalf("IsAncestor() error = %v", err)
	}
	if !ancestor {
		t.Error("IsAncestor(base-1, base-2) = false, want true on exit code 0")
	}
	ancestor, err = client.IsAncestor(ctx, worktree, "base-2", "base-1")
	if err != nil {
		t.Fatalf("IsAncestor() error = %v", err)
	}
	if ancestor {
		t.Error("IsAncestor(base-2, base-1) = true, want false on exit code 1")
	}

	if _, err := client.IsAncestor(ctx, worktree, "", "base-1"); err != nil {
		expectCode(t, err, CodeInvalidArgument)
	}
}

func TestCommandResultCombined(t *testing.T) {
	tests := []struct {
		name   string
		result CommandResult
		want   string
	}{
		{name: "stdout only", result: CommandResult{Stdout: "ok\n"}, want: "ok"},
		{name: "stderr only", result: CommandResult{Stderr: "boom\n"}, want: "boom"},
		{name: "both streams", result: CommandResult{Stdout: "ok", Stderr: "warn"}, want: "ok\nwarn"},
		{name: "empty", result: CommandResult{}, want: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.result.Combined(); got != test.want {
				t.Fatalf("Combined() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestExecRunnerReportsExitCodesAndStartFailures(t *testing.T) {
	runner := execRunner{}
	ctx := context.Background()

	result, err := runner.Run(ctx, "go", []string{"version"}, "")
	if err != nil {
		t.Fatalf("Run(go version) error = %v", err)
	}
	if result.ExitCode != 0 {
		t.Errorf("exit code = %d, want 0", result.ExitCode)
	}
	if !strings.Contains(result.Combined(), "go version") {
		t.Errorf("output = %q, want the version banner", result.Combined())
	}

	if _, err := runner.Run(ctx, "definitely-not-a-real-binary-for-tests", nil, ""); err == nil {
		t.Error("Run(missing binary) error = nil, want a start failure")
	}
}
