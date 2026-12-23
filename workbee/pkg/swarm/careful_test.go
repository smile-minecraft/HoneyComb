package swarm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
)

// carefulRunnerArg turns the test binary into the test runner of the bee.
const carefulRunnerArg = "careful-test-runner"

// TestMain lets the test binary stand in for the two programs a careful run
// starts: gh, when it is found under that name, and the project's test runner.
func TestMain(m *testing.M) {
	if strings.TrimSuffix(strings.ToLower(filepath.Base(os.Args[0])), ".exe") == "gh" {
		os.Exit(fakeGh(os.Args[1:]))
	}
	if len(os.Args) > 1 && os.Args[1] == carefulRunnerArg {
		if content, _ := os.ReadFile("calc.txt"); strings.TrimSpace(string(content)) == "2" {
			fmt.Println("--- PASS: TestTwo (0.00s)")
			os.Exit(0)
		}
		fmt.Println("--- FAIL: TestTwo (0.00s)")
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func fakeGh(args []string) int {
	switch strings.Join(args[:min(2, len(args))], " ") {
	case "auth status":
	case "pr list":
		fmt.Println("[]")
	case "pr create":
		_, _ = io.Copy(io.Discard, os.Stdin)
		fmt.Println("https://github.com/example/calc/pull/7")
	default:
		return 1
	}
	return 0
}

// scriptedBee answers the worker with the next call of its script and hands
// every request of the reviewer to review.
type scriptedBee struct {
	script []llm.ToolCall
	review func(ctx context.Context) llm.ToolCall

	mu   sync.Mutex
	next int
}

func (b *scriptedBee) Provider() llm.Provider { return llm.ProviderAnthropic }

func (b *scriptedBee) Stream(ctx context.Context, request llm.StreamRequest) (<-chan llm.StreamEvent, error) {
	var call *llm.ToolCall
	if strings.Contains(request.System, "You are WorkBee Reviewer") {
		answer := b.review(ctx)
		call = &answer
	} else {
		b.mu.Lock()
		if b.next < len(b.script) {
			call = &b.script[b.next]
			b.next++
		}
		b.mu.Unlock()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	usage := llm.Usage{InputTokens: 100, OutputTokens: 10}
	events := make(chan llm.StreamEvent, 3)
	stop := llm.StopEndTurn
	if call == nil {
		events <- llm.StreamEvent{Kind: llm.EventTextDelta, Text: "done"}
	} else {
		events <- llm.StreamEvent{Kind: llm.EventToolCallDelta, ToolCall: &llm.ToolCallDelta{ID: call.ID, Name: call.Name, ArgumentsDelta: string(call.Arguments)}}
		stop = llm.StopToolUse
	}
	events <- llm.StreamEvent{Kind: llm.EventUsage, Usage: &usage}
	events <- llm.StreamEvent{Kind: llm.EventDone, Usage: &usage, StopReason: stop}
	close(events)
	return events, nil
}

func beeCall(t *testing.T, name string, args any) llm.ToolCall {
	t.Helper()
	encoded, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return llm.ToolCall{ID: "call-" + name, Name: name, Arguments: encoded}
}

// carefulBee prepares a repository whose remote looks like GitHub and is a
// folder, a gh on PATH that talks to nobody, and the script of a worker that
// proves one test and publishes.
func carefulBee(t *testing.T) (RunSpec, *scriptedBee, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	bin, bare, work := filepath.Join(base, "bin"), filepath.Join(base, "remote.git"), filepath.Join(base, "work")
	for _, dir := range []string{bin, bare, work} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	program, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	gh := filepath.Join(bin, "gh")
	if runtime.GOOS == "windows" {
		gh += ".exe"
	}
	if err := os.WriteFile(gh, program, 0o755); err != nil {
		t.Fatal(err)
	}
	// Pushes to the GitHub address land in the folder, and nothing may use the
	// network.
	config := "[user]\n\tname = Test Author\n\temail = author@example.com\n[commit]\n\tgpgsign = false\n[core]\n\tautocrlf = false\n" +
		"[protocol \"https\"]\n\tallow = never\n[url \"" + filepath.ToSlash(bare) + "\"]\n\tpushInsteadOf = https://github.com/example/calc.git\n"
	configPath := filepath.Join(base, "gitconfig")
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_CONFIG_GLOBAL", configPath)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	if err := os.WriteFile(filepath.Join(work, "calc.txt"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	carefulGit(t, bare, "init", "--bare", "--initial-branch=main", ".")
	for _, args := range [][]string{
		{"init", "--initial-branch=main", "."}, {"add", "--", "calc.txt"}, {"commit", "-m", "chore: seed"},
		{"remote", "add", "origin", "https://github.com/example/calc.git"}, {"push", "origin", "main"},
		{"update-ref", "refs/remotes/origin/main", "HEAD"}, {"symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main"},
		{"checkout", "-b", "feat/calc"},
	} {
		carefulGit(t, work, args...)
	}

	test := []string{exe, carefulRunnerArg}
	run := beeCall(t, "runPreset", map[string]any{"args": test})
	bee := &scriptedBee{script: []llm.ToolCall{
		beeCall(t, "submitRiskList", map[string]any{"risks": []map[string]any{{
			"id": "R1", "risk": "calc returns one instead of two", "test": map[string]any{"command": test, "name": "TestTwo"},
		}}}),
		run,
		beeCall(t, "write", map[string]any{"path": "calc.txt", "content": "2\n"}),
		run,
		beeCall(t, "publishPr", map[string]any{"commitMessage": "feat: return two", "title": "feat: return two", "body": "Returns two."}),
	}}
	spec := newTestSpec(t, "careful-run")
	spec.WorktreePath, spec.BranchName = work, "feat/calc"
	spec.ScopePaths, spec.AllowedPresets = []string{"**"}, []string{exe + " *"}
	spec.Careful = true
	return spec, bee, bare
}

func carefulGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// carefulBroker runs one bee at a time.
func carefulBroker(t *testing.T, bee llm.Client, telemetry *telemetryRecorder) *LocalBroker {
	t.Helper()
	spill := t.TempDir()
	return newTestBroker(t, bee, func(cfg *Config) {
		cfg.MaxConcurrentBees = 1
		cfg.TelemetrySink = telemetry
		cfg.RunnerFactory = func(_ context.Context, spec RunSpec) (*sandbox.Runner, error) {
			return sandbox.NewRunner(sandbox.Config{Policy: sandbox.Policy{
				Role: sandbox.RoleWorker, WorktreeRoot: spec.WorktreePath, ScopePaths: spec.ScopePaths,
				AllowedPresets: spec.AllowedPresets, SpillDir: spill, DefaultTimeout: 20 * time.Second, AllowUnisolated: true,
			}})
		}
	})
}

func finished(t *testing.T, handle RunHandle, broker *LocalBroker) RunStatus {
	t.Helper()
	select {
	case <-handle.Done():
	case <-time.After(60 * time.Second):
		t.Fatal("the run did not end")
	}
	status, err := broker.Status(context.Background(), handle.RunID)
	if err != nil {
		t.Fatal(err)
	}
	return status
}

// TestCarefulRunReviewsItselfOnItsOnlySlot would hang if the reviewer needed a
// slot of its own.
func TestCarefulRunReviewsItselfOnItsOnlySlot(t *testing.T) {
	spec, bee, bare := carefulBee(t)
	reviews := 0
	bee.review = func(context.Context) llm.ToolCall {
		reviews++
		return beeCall(t, "submitReview", map[string]any{"verdict": "approve", "summary": "the change is right"})
	}
	telemetry := &telemetryRecorder{}
	broker := carefulBroker(t, bee, telemetry)
	handle, err := broker.Spawn(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	status := finished(t, handle, broker)
	if status.State != StateCompleted || reviews != 1 {
		t.Fatalf("status = %+v after %d reviews", status, reviews)
	}
	if got := carefulGit(t, bare, "show", "feat/calc:calc.txt"); got != "2" {
		t.Fatalf("published calc.txt = %q", got)
	}
	// Six requests of the worker and one of the reviewer.
	record, ok := telemetry.byRun(spec.RunID)
	if !ok || record.Steps != 7 || record.InputTokens != 700 || record.OutputTokens != 70 {
		t.Fatalf("telemetry = %+v, want the review counted", record)
	}
	if telemetry.count() != 1 {
		t.Fatalf("%d telemetry records, want one for the run", telemetry.count())
	}
}

func TestCancelledCarefulRunStopsItsReviewer(t *testing.T) {
	spec, bee, bare := carefulBee(t)
	started, stopped := make(chan struct{}), make(chan struct{})
	bee.review = func(ctx context.Context) llm.ToolCall {
		close(started)
		<-ctx.Done()
		close(stopped)
		return llm.ToolCall{}
	}
	broker := carefulBroker(t, bee, &telemetryRecorder{})
	handle, err := broker.Spawn(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		signal <-chan struct{}
		then   func()
	}{
		{started, func() {
			if err := broker.Cancel(context.Background(), spec.RunID); err != nil {
				t.Error(err)
			}
		}},
		{stopped, func() {}},
	} {
		select {
		case <-step.signal:
			step.then()
		case <-handle.Done():
			status, _ := broker.Status(context.Background(), spec.RunID)
			select {
			case <-step.signal:
				step.then()
			default:
				t.Fatalf("the run ended early: %+v", status)
			}
		case <-time.After(60 * time.Second):
			t.Fatal("timed out")
		}
	}
	if status := finished(t, handle, broker); status.State != StateCanceled {
		t.Fatalf("status = %+v, want canceled", status)
	}
	if branches := carefulGit(t, bare, "branch", "--list", "feat/calc"); branches != "" {
		t.Fatal("a cancelled run published its change")
	}
	// The slot is free again.
	next := newTestSpec(t, "next-run")
	next.Role = protocol.RoleWorker
	handle, err = broker.Spawn(context.Background(), next)
	if err != nil {
		t.Fatal(err)
	}
	finished(t, handle, broker)
}

func TestCarefulIsOffUnlessASpecAsksForIt(t *testing.T) {
	client := &stubClient{answer: "ok"}
	broker := newTestBroker(t, client, nil)
	handle, err := broker.Spawn(context.Background(), newTestSpec(t, "plain-run"))
	if err != nil {
		t.Fatal(err)
	}
	finished(t, handle, broker)
	request := client.requests[0]
	for _, tool := range request.Tools {
		if tool.Name == "submitRiskList" {
			t.Fatal("a plain run has the risk list tool")
		}
	}
	if strings.Contains(request.System, "Careful mode") {
		t.Fatal("a plain run is told about careful mode")
	}
}
