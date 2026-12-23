package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/worktree"
)

// fakeRunnerCommand is the first argument that turns the test binary into the
// test runner the careful mode tests list, so they run real processes on every
// platform without a toolchain.
const fakeRunnerCommand = "fake-test-runner"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == fakeRunnerCommand {
		os.Exit(fakeTestRunner(os.Args[2:]))
	}
	os.Exit(m.Run())
}

// fakeTestRunner behaves like go test -v for a project in which calc.txt is the
// product and calc_test.txt lists "<test name> <expected content>" lines.
func fakeTestRunner(args []string) int {
	product, _ := os.ReadFile("calc.txt")
	tests, _ := os.ReadFile("calc_test.txt")
	if slices.Contains(args, "-rewrite") {
		_ = os.WriteFile("calc.txt", []byte("rewritten "+time.Now().String()), 0o600)
	}
	if slices.Contains(args, "-create") {
		if err := os.WriteFile("new.txt", nil, 0o600); err != nil {
			fmt.Println(err)
			return 1
		}
		return 0
	}
	if strings.Contains(string(product), "syntax error") {
		fmt.Println("calc.txt:1: syntax error\nFAIL\tcalc [build failed]")
		return 1
	}
	ran, failed := 0, 0
	for _, line := range strings.Split(string(tests), "\n") {
		name, want, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok || !slices.Contains(args, name) {
			continue
		}
		ran++
		if strings.TrimSpace(string(product)) == want || os.Getenv("ALWAYS_PASS") != "" {
			fmt.Printf("=== RUN   %s\n--- PASS: %s (0.00s)\n", name, name)
			continue
		}
		failed++
		fmt.Printf("=== RUN   %s\n    got %q, want %q\n--- FAIL: %s (0.00s)\n", name, product, want, name)
	}
	switch {
	case ran == 0:
		fmt.Println("testing: warning: no tests to run\nPASS\nok  \tcalc\t0.001s [no tests to run]")
	case failed > 0:
		fmt.Println("FAIL\nFAIL\tcalc\t0.001s")
		return 1
	default:
		fmt.Println("PASS\nok  \tcalc\t0.001s")
	}
	return 0
}

// carefulProject is a git worktree on a feature branch with a local bare remote
// and a pull request client that only remembers what it was asked.
type carefulProject struct {
	*testEnv
	git    worktree.GitRunner
	bare   string
	exe    string
	client *memoryPRClient
}

type memoryPRClient struct {
	mu        sync.Mutex
	created   []worktree.PRSpec
	createErr error
}

func (c *memoryPRClient) FindPRByBranch(context.Context, string) (*worktree.PR, error) {
	return nil, nil
}

func (c *memoryPRClient) CreatePR(_ context.Context, spec worktree.PRSpec) (*worktree.PR, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.createErr != nil {
		return nil, c.createErr
	}
	c.created = append(c.created, spec)
	return &worktree.PR{Number: len(c.created), URL: "https://example.test/pr/1"}, nil
}

func (c *memoryPRClient) MarkReady(context.Context, string) (*worktree.PR, error) { return nil, nil }

func (c *memoryPRClient) UpdatePR(context.Context, string, worktree.PRSpec) (*worktree.PR, error) {
	return nil, nil
}

func (c *memoryPRClient) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.created)
}

func newCarefulProject(t *testing.T) *carefulProject {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: %v", err)
	}
	env := newTestEnv(t)
	config := filepath.Join(env.base, "gitconfig")
	if err := os.WriteFile(config, []byte("[user]\n\tname = Test Author\n\temail = author@example.com\n[commit]\n\tgpgsign = false\n[core]\n\tautocrlf = false\n"), 0o600); err != nil {
		t.Fatalf("write the git config: %v", err)
	}
	project := &carefulProject{
		testEnv: env,
		git:     worktree.CLIGit{Env: []string{"HOME=" + env.base, "GIT_CONFIG_GLOBAL=" + config, "GIT_CONFIG_NOSYSTEM=1"}},
		bare:    filepath.Join(env.base, "remote.git"),
		exe:     exe,
		client:  &memoryPRClient{},
	}
	if err := os.MkdirAll(project.bare, 0o755); err != nil {
		t.Fatalf("create the remote: %v", err)
	}
	project.mustGit(t, project.bare, "init", "--bare", "--initial-branch=main", ".")
	project.mustGit(t, env.root, "init", "--initial-branch=main", ".")
	env.writeFile(t, "calc.txt", "1\n")
	env.writeFile(t, "calc_test.txt", "TestOld 1\n")
	project.mustGit(t, env.root, "add", "--", "calc.txt", "calc_test.txt")
	project.mustGit(t, env.root, "commit", "-m", "chore: seed")
	project.mustGit(t, env.root, "remote", "add", "origin", project.bare)
	project.mustGit(t, env.root, "push", "origin", "main")
	project.mustGit(t, env.root, "fetch", "origin")
	project.mustGit(t, env.root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	project.mustGit(t, env.root, "checkout", "-b", "feat/calc")
	return project
}

func (p *carefulProject) mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	res, err := p.git.Run(context.Background(), dir, args...)
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(res.Stdout)
}

// published returns the content of a file on the pushed branch, and whether the
// branch was pushed at all.
func (p *carefulProject) published(t *testing.T, file string) (string, bool) {
	t.Helper()
	res, err := p.git.Run(context.Background(), p.bare, "show", "refs/heads/feat/calc:"+file)
	return res.Stdout, err == nil
}

// carefulConfig is a worker in careful mode on the project.
func (p *carefulProject) carefulConfig(t *testing.T, client llm.Client) Config {
	t.Helper()
	cfg := p.config(t, protocol.RoleWorker, client)
	runner, err := sandbox.NewRunner(sandbox.Config{Policy: sandbox.Policy{
		Role: sandbox.RoleWorker, WorktreeRoot: p.root, ScopePaths: []string{"**"}, SpillDir: p.spill,
		AllowedPresets: []string{p.exe + " *", "git *", "gh *", "touch *", "echo *"},
		DefaultTimeout: 20 * time.Second, AllowUnisolated: true,
	}})
	if err != nil {
		t.Fatalf("sandbox.NewRunner: %v", err)
	}
	cfg.Sandbox = runner
	cfg.Careful = CarefulConfig{Enabled: true}
	cfg.HeadBranch = "feat/calc"
	cfg.Git = p.git
	cfg.PRClient = p.client
	cfg.Instructions = "Make calc return 2 for the task statement."
	cfg.Now = time.Now
	return cfg
}

func (p *carefulProject) command(names ...string) []string {
	return append([]string{p.exe, fakeRunnerCommand}, names...)
}

// testRisk is a list item settled by a fake runner test.
func (p *carefulProject) testRisk(id, name string) map[string]any {
	return map[string]any{
		"id": id, "risk": "calc returns the wrong number when it is asked for " + name,
		"test": map[string]any{"command": p.command(name), "name": name},
	}
}

// call runs one tool the way the loop does, and turns a refusal into its text.
func call(t *testing.T, session *Session, tool string, args any) (string, bool) {
	t.Helper()
	result, err := session.Registry().Call(context.Background(), tool, toolCallJSON(t, args))
	if err != nil {
		return err.Error(), false
	}
	return result.Text, !result.IsError
}

// must runs one tool that has to succeed.
func must(t *testing.T, session *Session, tool string, args any) string {
	t.Helper()
	text, ok := call(t, session, tool, args)
	if !ok {
		t.Fatalf("%s failed: %s", tool, text)
	}
	return text
}

func wantRefusal(t *testing.T, session *Session, tool string, args any, fragments ...string) string {
	t.Helper()
	text, ok := call(t, session, tool, args)
	if ok {
		t.Fatalf("%s succeeded, want a refusal: %s", tool, text)
	}
	for _, fragment := range fragments {
		if !strings.Contains(text, fragment) {
			t.Fatalf("%s said %q, want it to mention %q", tool, text, fragment)
		}
	}
	return text
}

func submit(t *testing.T, session *Session, risks ...map[string]any) string {
	t.Helper()
	return must(t, session, ToolSubmitRiskList, map[string]any{"risks": risks})
}

// runTest runs the fake runner and returns its text, whatever the outcome.
func (p *carefulProject) runTest(t *testing.T, session *Session, names ...string) string {
	t.Helper()
	text, _ := call(t, session, ToolRunPreset, map[string]any{"args": p.command(names...)})
	return text
}

func write(t *testing.T, session *Session, file, content string) {
	t.Helper()
	must(t, session, ToolWrite, map[string]any{"path": file, "content": content})
}

var publishArgs = map[string]any{
	"commitMessage": "feat: return two", "title": "feat: return two",
	"body": "The author says every edge case is covered.",
}

// proveTwo takes the project from the seed to a proven change.
func (p *carefulProject) proveTwo(t *testing.T, session *Session) {
	t.Helper()
	submit(t, session, p.testRisk("R1", "TestTwo"))
	write(t, session, "calc_test.txt", "TestTwo 2\n")
	if text := p.runTest(t, session, "TestTwo"); !strings.Contains(text, "TestTwo: failed, recorded") {
		t.Fatalf("the failing run said %q", text)
	}
	write(t, session, "calc.txt", "2\n")
	if text := p.runTest(t, session, "TestTwo"); !strings.Contains(text, "passes now with unchanged tests, recorded") {
		t.Fatalf("the passing run said %q", text)
	}
}

// modelFunc is a model whose answer a test decides per request.
type modelFunc func(ctx context.Context, request llm.StreamRequest) scriptedTurn

func (f modelFunc) Provider() llm.Provider { return llm.ProviderAnthropic }

func (f modelFunc) Stream(ctx context.Context, request llm.StreamRequest) (<-chan llm.StreamEvent, error) {
	return newScriptedClient(f(ctx, request)).Stream(ctx, request)
}

func isReviewer(request llm.StreamRequest) bool {
	return strings.Contains(request.System, "You are WorkBee Reviewer")
}

func toolTurn(t *testing.T, tool string, args any) scriptedTurn {
	t.Helper()
	return scriptedTurn{
		calls: []llm.ToolCall{{ID: "call-1", Name: tool, Arguments: toolCallJSON(t, args)}},
		usage: llm.Usage{InputTokens: 100, OutputTokens: 10}, stopReason: "tool_use",
	}
}

func verdictTurn(t *testing.T, verdict string) scriptedTurn {
	t.Helper()
	args := map[string]any{"verdict": verdict, "summary": "summary of " + verdict}
	if verdict != "approve" {
		args["findings"] = []map[string]string{{
			"location": "calc.txt:1", "trigger": "zero input", "impact": "wrong number",
			"verification": "run it with zero", "suggestion": "handle zero",
		}}
	}
	return toolTurn(t, ToolSubmitReview, args)
}

// messagesText is everything a request tells the model besides the system
// prompt.
func messagesText(messages []llm.Message) string {
	var out strings.Builder
	for _, message := range messages {
		for _, block := range message.Blocks {
			out.WriteString(block.Text)
			if block.ToolResult != nil {
				fmt.Fprintf(&out, "%+v", *block.ToolResult)
			}
		}
	}
	return out.String()
}

func replaceOnce(t *testing.T, text, from, to string) string {
	t.Helper()
	if strings.Count(text, from) != 1 {
		t.Fatalf("%q occurs %d times, want once", from, strings.Count(text, from))
	}
	return strings.Replace(text, from, to, 1)
}
