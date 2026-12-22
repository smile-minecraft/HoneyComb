package sandbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/childenv"
)

type testHarness struct {
	runner *Runner
	root   string
	spill  string
}

func newTestHarness(t *testing.T, mutate func(*Policy)) testHarness {
	t.Helper()
	root := t.TempDir()
	spill := t.TempDir()
	policy := Policy{
		Role:         RoleWorker,
		WorktreeRoot: root,
		ScopePaths:   []string{"**"},
		AllowedPresets: []string{
			"echo", "false", "true", "cat", "sleep", "printenv", "pwd", "ls",
			"printf", "sh -c", "definitely-not-a-real-binary", "rm",
		},
		MaxOutputBytes: DefaultMaxOutputBytes,
		SpillDir:       spill,
		DefaultTimeout: 5 * time.Second,
	}
	if mutate != nil {
		mutate(&policy)
	}
	runner, err := NewRunner(Config{Policy: policy})
	if err != nil {
		t.Fatalf("NewRunner error: %v", err)
	}
	return testHarness{runner: runner, root: root, spill: spill}
}

// requireExecutableSandbox skips execution tests on hosts where the sandbox
// refuses to run commands: on Windows job objects cannot enforce filesystem or
// network isolation, so Execute reports OS isolation unavailable by design.
func requireExecutableSandbox(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("workbee sandbox refuses to execute on Windows: job objects cannot enforce filesystem or network isolation")
	}
}

func TestExecuteSuccessAndMetadata(t *testing.T) {
	requireExecutableSandbox(t)
	h := newTestHarness(t, nil)
	ctx := context.Background()

	t.Run("echo", func(t *testing.T) {
		result, err := h.runner.Execute(ctx, []string{"echo", "hello"}, nil, "")
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if result.Stdout != "hello\n" {
			t.Fatalf("Stdout = %q, want %q", result.Stdout, "hello\n")
		}
		if result.Stderr != "" {
			t.Fatalf("Stderr = %q, want empty", result.Stderr)
		}
		if result.ExitCode != 0 {
			t.Fatalf("ExitCode = %d, want 0", result.ExitCode)
		}
		if result.TimedOut || result.OOMKilled || result.Truncated {
			t.Fatalf("unexpected flags: timedOut=%v oom=%v truncated=%v", result.TimedOut, result.OOMKilled, result.Truncated)
		}
		if result.SpillPath != "" || result.SpillCount != 0 {
			t.Fatalf("unexpected spill metadata: path=%q count=%d", result.SpillPath, result.SpillCount)
		}
		if result.Duration <= 0 {
			t.Fatalf("Duration = %v, want positive", result.Duration)
		}
	})

	t.Run("printf without newline", func(t *testing.T) {
		result, err := h.runner.Execute(ctx, []string{"printf", "abc"}, nil, "")
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if result.Stdout != "abc" || result.ExitCode != 0 {
			t.Fatalf("unexpected result: stdout=%q exit=%d", result.Stdout, result.ExitCode)
		}
	})

	t.Run("nonzero exit is not an error", func(t *testing.T) {
		result, err := h.runner.Execute(ctx, []string{"false"}, nil, "")
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if result.ExitCode != 1 {
			t.Fatalf("ExitCode = %d, want 1", result.ExitCode)
		}
		if result.TimedOut || result.OOMKilled {
			t.Fatalf("unexpected flags: timedOut=%v oom=%v", result.TimedOut, result.OOMKilled)
		}
	})

	t.Run("stderr captured", func(t *testing.T) {
		result, err := h.runner.Execute(ctx, []string{"cat", "missing-file.txt"}, nil, "")
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if result.ExitCode == 0 {
			t.Fatalf("ExitCode = 0, want nonzero")
		}
		if result.Stdout != "" {
			t.Fatalf("Stdout = %q, want empty", result.Stdout)
		}
		if !strings.Contains(result.Stderr, "missing-file.txt") {
			t.Fatalf("Stderr = %q, want mention of missing file", result.Stderr)
		}
	})

	t.Run("relative working directory", func(t *testing.T) {
		mustMkdir(t, filepath.Join(h.root, "sub"))
		result, err := h.runner.Execute(ctx, []string{"pwd"}, nil, "sub")
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		want := mustCanonical(t, filepath.Join(h.root, "sub"))
		if strings.TrimSpace(result.Stdout) != want {
			t.Fatalf("pwd = %q, want %q", strings.TrimSpace(result.Stdout), want)
		}
	})

	t.Run("absolute working directory", func(t *testing.T) {
		mustMkdir(t, filepath.Join(h.root, "sub"))
		result, err := h.runner.Execute(ctx, []string{"pwd"}, nil, filepath.Join(h.root, "sub"))
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		want := mustCanonical(t, filepath.Join(h.root, "sub"))
		if strings.TrimSpace(result.Stdout) != want {
			t.Fatalf("pwd = %q, want %q", strings.TrimSpace(result.Stdout), want)
		}
	})

	t.Run("env override and default tmpdir", func(t *testing.T) {
		result, err := h.runner.Execute(ctx, []string{"printenv", "WORKBEE_TEST_VALUE"}, map[string]string{"WORKBEE_TEST_VALUE": "alpha beta"}, "")
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if result.Stdout != "alpha beta\n" {
			t.Fatalf("Stdout = %q, want %q", result.Stdout, "alpha beta\n")
		}
		tmpResult, err := h.runner.Execute(ctx, []string{"printenv", "TMPDIR"}, nil, "")
		if err != nil {
			t.Fatalf("printenv TMPDIR error: %v", err)
		}
		wantSpill := mustCanonical(t, h.spill)
		if strings.TrimSpace(tmpResult.Stdout) != wantSpill {
			t.Fatalf("TMPDIR = %q, want %q", strings.TrimSpace(tmpResult.Stdout), wantSpill)
		}
	})

	t.Run("env override wins over tmpdir", func(t *testing.T) {
		custom := filepath.Join(h.root, "custom-tmp")
		mustMkdir(t, custom)
		result, err := h.runner.Execute(ctx, []string{"printenv", "TMPDIR"}, map[string]string{"TMPDIR": custom}, "")
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if strings.TrimSpace(result.Stdout) != custom {
			t.Fatalf("TMPDIR = %q, want %q", strings.TrimSpace(result.Stdout), custom)
		}
	})

	t.Run("spill directory policy normalized", func(t *testing.T) {
		wantSpill := mustCanonical(t, h.spill)
		if h.runner.Policy().SpillDir != wantSpill {
			t.Fatalf("policy SpillDir = %q, want %q", h.runner.Policy().SpillDir, wantSpill)
		}
	})
}

func TestExecutePolicyErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("shell blocked", func(t *testing.T) {
		h := newTestHarness(t, nil)
		result, err := h.runner.Execute(ctx, []string{"sh", "-c", "echo hi"}, nil, "")
		if !errors.Is(err, ErrDangerousCommand) {
			t.Fatalf("error = %v, want %v", err, ErrDangerousCommand)
		}
		if result.ExitCode != -1 {
			t.Fatalf("ExitCode = %d, want -1", result.ExitCode)
		}
	})

	t.Run("command not allowlisted", func(t *testing.T) {
		h := newTestHarness(t, nil)
		_, err := h.runner.Execute(ctx, []string{"python3", "-c", "print(1)"}, nil, "")
		if !errors.Is(err, ErrCommandNotAllowed) {
			t.Fatalf("error = %v, want %v", err, ErrCommandNotAllowed)
		}
	})

	t.Run("working directory escape absolute", func(t *testing.T) {
		h := newTestHarness(t, nil)
		outside := t.TempDir()
		_, err := h.runner.Execute(ctx, []string{"pwd"}, nil, outside)
		if !errors.Is(err, ErrPathOutsideRoot) {
			t.Fatalf("error = %v, want %v", err, ErrPathOutsideRoot)
		}
	})

	t.Run("working directory escape parent", func(t *testing.T) {
		h := newTestHarness(t, nil)
		_, err := h.runner.Execute(ctx, []string{"pwd"}, nil, "../outside")
		if !errors.Is(err, ErrPathOutsideRoot) {
			t.Fatalf("error = %v, want %v", err, ErrPathOutsideRoot)
		}
	})

	t.Run("working directory symlink escape", func(t *testing.T) {
		h := newTestHarness(t, nil)
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(h.root, "escape-dir")); err != nil {
			t.Fatalf("create symlink: %v", err)
		}
		_, err := h.runner.Execute(ctx, []string{"pwd"}, nil, "escape-dir")
		if !errors.Is(err, ErrPathOutsideRoot) {
			t.Fatalf("error = %v, want %v", err, ErrPathOutsideRoot)
		}
	})

	t.Run("working directory missing", func(t *testing.T) {
		h := newTestHarness(t, nil)
		_, err := h.runner.Execute(ctx, []string{"pwd"}, nil, "does-not-exist")
		if err == nil {
			t.Fatalf("expected error for missing working directory")
		}
	})

	t.Run("missing executable", func(t *testing.T) {
		h := newTestHarness(t, nil)
		_, err := h.runner.Execute(ctx, []string{"definitely-not-a-real-binary"}, nil, "")
		if err == nil {
			t.Fatalf("expected error for missing executable")
		}
	})

	t.Run("reviewer rejects mutating command", func(t *testing.T) {
		h := newTestHarness(t, func(p *Policy) {
			p.Role = RoleReviewer
			p.AllowedPresets = []string{"rm", "git *"}
		})
		_, err := h.runner.Execute(ctx, []string{"rm", "file"}, nil, "")
		if !errors.Is(err, ErrReadOnly) {
			t.Fatalf("error = %v, want %v", err, ErrReadOnly)
		}
	})

	t.Run("cancelled context before start", func(t *testing.T) {
		h := newTestHarness(t, nil)
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		_, err := h.runner.Execute(canceled, []string{"echo", "hello"}, nil, "")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want %v", err, context.Canceled)
		}
	})
}

func TestNewRunnerNormalizationAndValidation(t *testing.T) {
	root := t.TempDir()
	spill := t.TempDir()

	t.Run("reviewer forces read only", func(t *testing.T) {
		runner, err := NewRunner(Config{Policy: Policy{
			Role:         RoleReviewer,
			WorktreeRoot: root,
			ScopePaths:   []string{"**"},
			ReadOnly:     false,
			SpillDir:     spill,
		}})
		if err != nil {
			t.Fatalf("NewRunner error: %v", err)
		}
		if !runner.Policy().ReadOnly {
			t.Fatalf("normalized reviewer policy must set ReadOnly")
		}
		if _, err := runner.Policy().CheckPath("new.txt", true); !errors.Is(err, ErrReadOnly) {
			t.Fatalf("reviewer CheckPath write error = %v, want %v", err, ErrReadOnly)
		}
	})

	t.Run("empty role defaults to worker", func(t *testing.T) {
		runner, err := NewRunner(Config{Policy: Policy{
			WorktreeRoot: root,
			SpillDir:     spill,
		}})
		if err != nil {
			t.Fatalf("NewRunner error: %v", err)
		}
		if runner.Policy().Role != RoleWorker {
			t.Fatalf("Role = %q, want %q", runner.Policy().Role, RoleWorker)
		}
		if runner.Policy().MaxOutputBytes != DefaultMaxOutputBytes {
			t.Fatalf("MaxOutputBytes = %d, want %d", runner.Policy().MaxOutputBytes, DefaultMaxOutputBytes)
		}
		if runner.Policy().DefaultTimeout != DefaultTimeout {
			t.Fatalf("DefaultTimeout = %v, want %v", runner.Policy().DefaultTimeout, DefaultTimeout)
		}
	})

	t.Run("spill directory created inside existing parent", func(t *testing.T) {
		nested := filepath.Join(root, "nested", "spill")
		runner, err := NewRunner(Config{Policy: Policy{
			Role:         RoleWorker,
			WorktreeRoot: root,
			SpillDir:     nested,
		}})
		if err != nil {
			t.Fatalf("NewRunner error: %v", err)
		}
		info, statErr := os.Stat(runner.Policy().SpillDir)
		if statErr != nil || !info.IsDir() {
			t.Fatalf("spill dir not created: err=%v info=%v", statErr, info)
		}
	})

	notDir := filepath.Join(t.TempDir(), "file")
	mustWriteFile(t, notDir, "x")
	cases := []struct {
		name    string
		policy  Policy
		wantErr error
	}{
		{"invalid role", Policy{Role: "admin", WorktreeRoot: root}, ErrInvalidPolicy},
		{"empty root", Policy{Role: RoleWorker}, ErrInvalidPolicy},
		{"nonexistent root", Policy{Role: RoleWorker, WorktreeRoot: filepath.Join(root, "missing")}, nil},
		{"negative output limit", Policy{Role: RoleWorker, WorktreeRoot: root, MaxOutputBytes: -1}, ErrInvalidPolicy},
		{"negative memory limit", Policy{Role: RoleWorker, WorktreeRoot: root, MaxMemoryBytes: -1}, ErrInvalidPolicy},
		{"negative timeout", Policy{Role: RoleWorker, WorktreeRoot: root, DefaultTimeout: -1}, ErrInvalidPolicy},
		{"spill is file", Policy{Role: RoleWorker, WorktreeRoot: root, SpillDir: notDir}, ErrInvalidPolicy},
		{"spill is root", Policy{Role: RoleWorker, WorktreeRoot: root, SpillDir: string(filepath.Separator)}, ErrInvalidPolicy},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewRunner(Config{Policy: tc.policy})
			if err == nil {
				t.Fatalf("NewRunner unexpectedly succeeded")
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("NewRunner error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestExecuteTimeoutAndCancellation(t *testing.T) {
	requireExecutableSandbox(t)
	ctx := context.Background()

	t.Run("policy timeout kills process group", func(t *testing.T) {
		h := newTestHarness(t, func(p *Policy) {
			p.DefaultTimeout = 150 * time.Millisecond
		})
		start := time.Now()
		result, err := h.runner.Execute(ctx, []string{"sleep", "5"}, nil, "")
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if !result.TimedOut {
			t.Fatalf("TimedOut = false, want true")
		}
		if result.ExitCode == 0 {
			t.Fatalf("ExitCode = %d, want nonzero", result.ExitCode)
		}
		if elapsed := time.Since(start); elapsed > 3*time.Second {
			t.Fatalf("timeout took %v, want under 3s", elapsed)
		}
		if result.Duration >= 3*time.Second {
			t.Fatalf("Duration = %v, want under 3s", result.Duration)
		}
	})

	t.Run("context deadline", func(t *testing.T) {
		h := newTestHarness(t, nil)
		deadline, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
		defer cancel()
		start := time.Now()
		result, err := h.runner.Execute(deadline, []string{"sleep", "5"}, nil, "")
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if !result.TimedOut {
			t.Fatalf("TimedOut = false, want true")
		}
		if elapsed := time.Since(start); elapsed > 3*time.Second {
			t.Fatalf("deadline wait took %v, want under 3s", elapsed)
		}
	})

	t.Run("context canceled during run", func(t *testing.T) {
		h := newTestHarness(t, nil)
		cancelCtx, cancel := context.WithCancel(ctx)
		go func() {
			time.Sleep(100 * time.Millisecond)
			cancel()
		}()
		start := time.Now()
		result, err := h.runner.Execute(cancelCtx, []string{"sleep", "5"}, nil, "")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want %v", err, context.Canceled)
		}
		if result.TimedOut {
			t.Fatalf("TimedOut = true on cancellation")
		}
		if result.OOMKilled {
			t.Fatalf("OOMKilled = true on cancellation")
		}
		if elapsed := time.Since(start); elapsed > 3*time.Second {
			t.Fatalf("cancellation wait took %v, want under 3s", elapsed)
		}
	})
}

func TestExecuteOutputSpill(t *testing.T) {
	requireExecutableSandbox(t)
	ctx := context.Background()

	t.Run("stdout spill and cumulative count", func(t *testing.T) {
		h := newTestHarness(t, func(p *Policy) {
			p.MaxOutputBytes = 256
			p.AllowedPresets = []string{"cat", "echo"}
		})
		content := strings.Repeat("0123456789abcdef", 256)
		mustWriteFile(t, filepath.Join(h.root, "big.txt"), content)

		first, err := h.runner.Execute(ctx, []string{"cat", "big.txt"}, nil, "")
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if !first.Truncated {
			t.Fatalf("Truncated = false, want true")
		}
		if first.SpillPath == "" {
			t.Fatalf("SpillPath is empty")
		}
		if first.SpillCount != 1 {
			t.Fatalf("SpillCount = %d, want 1", first.SpillCount)
		}
		if h.runner.SpillCount() != 1 {
			t.Fatalf("runner SpillCount = %d, want 1", h.runner.SpillCount())
		}
		if len(first.Stdout) >= len(content) {
			t.Fatalf("summary length = %d, want less than %d", len(first.Stdout), len(content))
		}
		if !strings.Contains(first.Stdout, content[:128]) {
			t.Fatalf("Stdout summary missing head")
		}
		if !strings.Contains(first.Stdout, content[len(content)-128:]) {
			t.Fatalf("Stdout summary missing tail")
		}
		if !strings.Contains(first.Stdout, "bytes total") {
			t.Fatalf("Stdout summary missing truncation notice")
		}
		spilled, readErr := os.ReadFile(first.SpillPath)
		if readErr != nil {
			t.Fatalf("read spill file: %v", readErr)
		}
		if string(spilled) != content {
			t.Fatalf("spill file contents differ from original")
		}

		second, err := h.runner.Execute(ctx, []string{"cat", "big.txt"}, nil, "")
		if err != nil {
			t.Fatalf("second Execute error: %v", err)
		}
		if second.SpillCount != 2 {
			t.Fatalf("second SpillCount = %d, want 2", second.SpillCount)
		}
		if second.SpillPath == "" || second.SpillPath == first.SpillPath {
			t.Fatalf("second SpillPath = %q, want distinct from %q", second.SpillPath, first.SpillPath)
		}

		third, err := h.runner.Execute(ctx, []string{"echo", "ok"}, nil, "")
		if err != nil {
			t.Fatalf("third Execute error: %v", err)
		}
		if third.Truncated || third.SpillPath != "" {
			t.Fatalf("third command unexpectedly spilled: truncated=%v path=%q", third.Truncated, third.SpillPath)
		}
		if third.SpillCount != 2 {
			t.Fatalf("third cumulative SpillCount = %d, want 2", third.SpillCount)
		}
	})

	t.Run("exact limit not truncated", func(t *testing.T) {
		h := newTestHarness(t, func(p *Policy) {
			p.MaxOutputBytes = 256
			p.AllowedPresets = []string{"cat"}
		})
		content := strings.Repeat("x", 256)
		mustWriteFile(t, filepath.Join(h.root, "exact.txt"), content)
		result, err := h.runner.Execute(ctx, []string{"cat", "exact.txt"}, nil, "")
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if result.Truncated || result.SpillPath != "" || result.SpillCount != 0 {
			t.Fatalf("exact limit unexpectedly spilled: %+v", result)
		}
		if result.Stdout != content {
			t.Fatalf("Stdout length = %d, want %d", len(result.Stdout), len(content))
		}
	})

	t.Run("stderr spill", func(t *testing.T) {
		h := newTestHarness(t, func(p *Policy) {
			p.MaxOutputBytes = 64
			p.AllowedPresets = []string{"cat"}
		})
		args := []string{"cat"}
		for i := 0; i < 12; i++ {
			args = append(args, "missing-file-name-"+strings.Repeat("x", 8))
		}
		result, err := h.runner.Execute(ctx, args, nil, "")
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if result.ExitCode == 0 {
			t.Fatalf("ExitCode = 0, want nonzero")
		}
		if !result.Truncated {
			t.Fatalf("Truncated = false, want true")
		}
		if result.SpillPath == "" {
			t.Fatalf("SpillPath is empty for spilled stderr")
		}
		if result.SpillCount != 1 {
			t.Fatalf("SpillCount = %d, want 1", result.SpillCount)
		}
		if !strings.Contains(result.Stderr, "bytes total") {
			t.Fatalf("Stderr summary missing truncation notice")
		}
		if result.Stdout != "" {
			t.Fatalf("Stdout = %q, want empty", result.Stdout)
		}
		spilled, readErr := os.ReadFile(result.SpillPath)
		if readErr != nil {
			t.Fatalf("read spill file: %v", readErr)
		}
		if len(spilled) <= 64 {
			t.Fatalf("spilled stderr length = %d, want over 64", len(spilled))
		}
		if !strings.Contains(string(spilled), "missing-file-name-") {
			t.Fatalf("spill file does not contain stderr output")
		}
	})

	t.Run("both streams spill increments twice", func(t *testing.T) {
		h := newTestHarness(t, func(p *Policy) {
			p.MaxOutputBytes = 16
			p.AllowedPresets = []string{"cat"}
		})
		bigName := strings.Repeat("z", 80)
		mustWriteFile(t, filepath.Join(h.root, "out.txt"), strings.Repeat("o", 80))
		result, err := h.runner.Execute(ctx, []string{"cat", "out.txt", bigName}, nil, "")
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if !result.Truncated {
			t.Fatalf("Truncated = false, want true")
		}
		if result.SpillCount != 2 {
			t.Fatalf("SpillCount = %d, want 2", result.SpillCount)
		}
		if result.ExitCode == 0 {
			t.Fatalf("ExitCode = 0, want nonzero")
		}
	})
}

func TestExecuteStripsProviderCredentialEnvironment(t *testing.T) {
	requireExecutableSandbox(t)
	h := newTestHarness(t, nil)
	ctx := context.Background()
	for _, name := range childenv.SecretNames {
		t.Setenv(name, "inherited-"+strings.ToLower(name))
	}
	t.Setenv("WORKBEE_TEST_VISIBLE", "visible-from-parent")

	for _, name := range childenv.SecretNames {
		result, err := h.runner.Execute(ctx, []string{"printenv", name}, nil, "")
		if err != nil {
			t.Fatalf("printenv %s error: %v", name, err)
		}
		if result.ExitCode == 0 || result.Stdout != "" {
			t.Fatalf("child process saw inherited %s: exit=%d stdout=%q", name, result.ExitCode, result.Stdout)
		}
	}
	result, err := h.runner.Execute(ctx, []string{"printenv", childenv.OpenAIAPIKey}, map[string]string{
		childenv.OpenAIAPIKey: "override-secret",
	}, "")
	if err != nil {
		t.Fatalf("printenv override error: %v", err)
	}
	if result.ExitCode == 0 || result.Stdout != "" {
		t.Fatalf("child process saw overridden %s: exit=%d stdout=%q", childenv.OpenAIAPIKey, result.ExitCode, result.Stdout)
	}
	result, err = h.runner.Execute(ctx, []string{"printenv", "WORKBEE_TEST_VISIBLE"}, nil, "")
	if err != nil {
		t.Fatalf("printenv visible error: %v", err)
	}
	if result.ExitCode != 0 || result.Stdout != "visible-from-parent\n" {
		t.Fatalf("non-secret inherited env = %q exit=%d, want visible-from-parent", result.Stdout, result.ExitCode)
	}
}

func TestResolveProgramIgnoresUntrustedPathOverride(t *testing.T) {
	requireExecutableSandbox(t)
	h := newTestHarness(t, func(p *Policy) {
		p.AllowedPresets = append(p.AllowedPresets, "echo")
	})
	fakeEcho := filepath.Join(h.root, "echo")
	mustWriteFile(t, fakeEcho, "#!/bin/sh\necho HIJACKED\n")
	if err := os.Chmod(fakeEcho, 0o755); err != nil {
		t.Fatalf("chmod fake echo: %v", err)
	}
	res, err := h.runner.Execute(context.Background(), []string{"echo", "safe"}, map[string]string{"PATH": h.root}, "")
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if strings.Contains(res.Stdout, "HIJACKED") {
		t.Fatalf("PATH override hijacked allowlisted command: stdout=%q", res.Stdout)
	}
	if strings.TrimSpace(res.Stdout) != "safe" {
		t.Fatalf("Stdout = %q, want %q", res.Stdout, "safe")
	}
}
