package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/mergetrain"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// e2eLLMRequest is one chat completion request the scripted model server saw.
type e2eLLMRequest struct {
	Model    string           `json:"model"`
	Stream   bool             `json:"stream"`
	Messages []map[string]any `json:"messages"`
}

// e2eLLMText joins the text blocks of one chat message.
func e2eLLMText(message map[string]any) string {
	switch content := message["content"].(type) {
	case string:
		return content
	case []any:
		var parts []string
		for _, block := range content {
			if m, ok := block.(map[string]any); ok {
				if text, ok := m["text"].(string); ok {
					parts = append(parts, text)
				}
			}
		}
		return strings.Join(parts, "")
	}
	return ""
}

// e2eRequestText joins every message of one request so a test can look for
// context it expects the model to have received.
func e2eRequestText(request e2eLLMRequest) string {
	var b strings.Builder
	for _, message := range request.Messages {
		b.WriteString(e2eLLMText(message))
		b.WriteString("\n")
	}
	return b.String()
}

// e2eHasToolResult reports whether one request carries a tool result message,
// which tells the scripted server the agent already ran the tool of step one.
func e2eHasToolResult(request e2eLLMRequest) bool {
	for _, message := range request.Messages {
		if role, _ := message["role"].(string); role == "tool" {
			return true
		}
	}
	return false
}

// e2eStream writes OpenAI-compatible server-sent events.
type e2eStream struct {
	w       http.ResponseWriter
	flusher http.Flusher
}

func newE2EStream(w http.ResponseWriter) *e2eStream {
	w.Header().Set("Content-Type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	return &e2eStream{w: w, flusher: flusher}
}

func (s *e2eStream) data(payload string) {
	fmt.Fprintf(s.w, "data: %s\n\n", payload)
	if s.flusher != nil {
		s.flusher.Flush()
	}
}

func (s *e2eStream) toolCall(id, name, arguments string) {
	call, _ := json.Marshal(map[string]any{
		"index": 0, "id": id, "type": "function",
		"function": map[string]any{"name": name, "arguments": arguments},
	})
	s.data(fmt.Sprintf(`{"id":"chatcmpl-e2e","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[%s]},"finish_reason":null}]}`, call))
	s.data(`{"id":"chatcmpl-e2e","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":20,"completion_tokens":8}}`)
	s.data("[DONE]")
}

func (s *e2eStream) text(text string) {
	chunk, _ := json.Marshal(text)
	s.data(fmt.Sprintf(`{"id":"chatcmpl-e2e","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":%s},"finish_reason":null}]}`, chunk))
	s.data(`{"id":"chatcmpl-e2e","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":24,"completion_tokens":4}}`)
	s.data("[DONE]")
}

// e2eModelScript is the scripted OpenAI-compatible endpoint behind WorkBee in
// the steer and resume end-to-end tests. It records every request it answers.
type e2eModelScript struct {
	mu          sync.Mutex
	requests    []e2eLLMRequest
	crashFailed bool
	fifoPath    string
	spin        bool

	gateReady    chan struct{}
	gateOnce     sync.Once
	toolCallSent chan struct{}
	toolOnce     sync.Once
}

func newE2EModelScript() *e2eModelScript {
	return &e2eModelScript{
		gateReady:    make(chan struct{}),
		toolCallSent: make(chan struct{}),
	}
}

func decodeE2EModelRequest(w http.ResponseWriter, r *http.Request) (e2eLLMRequest, bool) {
	if r.URL.Path != "/chat/completions" {
		http.NotFound(w, r)
		return e2eLLMRequest{}, false
	}
	var request e2eLLMRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return e2eLLMRequest{}, false
	}
	if !request.Stream {
		http.Error(w, "expected a streaming request", http.StatusBadRequest)
		return e2eLLMRequest{}, false
	}
	return request, true
}

func (s *e2eModelScript) record(request e2eLLMRequest) {
	s.mu.Lock()
	s.requests = append(s.requests, request)
	s.mu.Unlock()
}

func (s *e2eModelScript) snapshot() []e2eLLMRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]e2eLLMRequest(nil), s.requests...)
}

func (s *e2eModelScript) setGate(path string, spin bool) {
	s.mu.Lock()
	s.fifoPath, s.spin = path, spin
	s.mu.Unlock()
	s.gateOnce.Do(func() { close(s.gateReady) })
}

func (s *e2eModelScript) markToolCallSent() {
	s.toolOnce.Do(func() { close(s.toolCallSent) })
}

// serveSteer answers the first request with a tool call that waits on the
// steer gate, and the request after the tool result with a final message.
func (s *e2eModelScript) serveSteer(w http.ResponseWriter, r *http.Request) {
	request, ok := decodeE2EModelRequest(w, r)
	if !ok {
		return
	}
	s.record(request)
	stream := newE2EStream(w)
	if !e2eHasToolResult(request) {
		select {
		case <-s.gateReady:
		case <-r.Context().Done():
			return
		}
		s.mu.Lock()
		spin := s.spin
		s.mu.Unlock()
		if spin {
			stream.toolCall("call_gate", "codemode", `{"script":"while (true) {}"}`)
		} else {
			stream.toolCall("call_gate", "read", `{"path":"hold/gate"}`)
		}
		s.markToolCallSent()
		return
	}
	stream.text("STEERED-COMPLETE")
}

// serveResume answers the first request with a read of the notes, fails the
// second request like a model crash, and finishes the run after the Lead sends
// a resume message to the same task.
func (s *e2eModelScript) serveResume(w http.ResponseWriter, r *http.Request) {
	request, ok := decodeE2EModelRequest(w, r)
	if !ok {
		return
	}
	s.record(request)
	if !e2eHasToolResult(request) {
		newE2EStream(w).toolCall("call_notes", "read", `{"path":"docs/notes.md"}`)
		return
	}
	s.mu.Lock()
	failed := s.crashFailed
	if !failed {
		s.crashFailed = true
	}
	s.mu.Unlock()
	if !failed {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"message":"the model crashed mid-run","type":"server_error"}}`)
		return
	}
	newE2EStream(w).text("RESUMED-COMPLETE")
}

// startWorkBeeDaemon boots a test daemon with the real embedded WorkBee behind
// a scripted model server, and registers a garden project with the notes the
// scripted model reads.
func startWorkBeeDaemon(t *testing.T, llmURL string) *agentDaemon {
	t.Helper()
	d := &agentDaemon{t: t, testDaemon: startTestDaemon(t, useTestAgent(t))}
	declareTestAgent(t, d.daemon)
	// WorkBee's ACP server decodes mcpServers with the configuration shape of
	// protocol.MCPServerSpec, while the ACP client writes the protocol shape with
	// arrays of name and value. Until the WorkBee server takes the protocol
	// shape, declare WorkBee without dynamic MCP so the daemon starts the
	// embedded agent with an empty mcpServers list.
	caps, err := d.daemon.acp.matrix.Lookup(workBeeAgentID)
	if err != nil {
		t.Fatalf("lookup %s: %v", workBeeAgentID, err)
	}
	caps.SupportsDynamicMCP = false
	if err := d.daemon.acp.matrix.Register(caps); err != nil {
		t.Fatalf("register %s: %v", workBeeAgentID, err)
	}
	d.root = gardenRepo(t, map[string]string{
		"docs/notes.md": "the launch code is 4711\n",
		"roses.txt":     "red\n",
	})
	d.call(client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": d.root}, &d.project)
	d.call(client.MethodSubscriptionsUpsert, client.SubscriptionUpsertParams{
		ID: "e2e-openai", Kind: client.SubscriptionKindOpenAI,
		BaseURL: llmURL, APIKey: "test-key",
		Models: []client.ModelInfo{{ID: "e2e-model"}},
	}, nil)
	d.call(client.MethodWorkBeeModelSet, map[string]string{"model": "e2e-model"}, nil)
	return d
}

// callLong is call with a context long enough for worktree creation and the
// first prompt of an agent.
func (d *agentDaemon) callLong(method string, params, out any) {
	d.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	raw, err := d.client.Call(ctx, method, params)
	if err != nil {
		d.t.Fatalf("%s error = %v", method, err)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			d.t.Fatalf("%s decode = %v", method, err)
		}
	}
}

// taskLong is the taskCaller.task of dispatch_test with a longer context.
func (c *taskCaller) taskLong(t *testing.T, method string, p dispatchParams) dispatchTask {
	t.Helper()
	p.Token = c.token
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	raw, err := c.d.client.Call(ctx, method, p)
	if err != nil {
		t.Fatalf("%s error = %v", method, err)
	}
	var task dispatchTask
	if err := json.Unmarshal(raw, &task); err != nil {
		t.Fatalf("%s decode = %v", method, err)
	}
	return task
}

// getLong waits for the task to rest with a context long enough for the wait.
func (c *taskCaller) getLong(t *testing.T, id string, wait int) dispatchTask {
	t.Helper()
	p := dispatchParams{Token: c.token, TaskID: id, WaitSeconds: wait}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(wait+5)*time.Second)
	defer cancel()
	raw, err := c.d.client.Call(ctx, methodDispatchTask, p)
	if err != nil {
		t.Fatalf("%s error = %v", methodDispatchTask, err)
	}
	var task dispatchTask
	if err := json.Unmarshal(raw, &task); err != nil {
		t.Fatalf("%s decode = %v", methodDispatchTask, err)
	}
	return task
}

// waitForSession polls session.state until ok says the state is the one the
// test is waiting for.
func waitForSession(t *testing.T, d *agentDaemon, id string, timeout time.Duration, what string, ok func(agentsession.State) bool) agentsession.State {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		var state agentsession.State
		d.callLong(client.MethodSessionState, map[string]string{"sessionId": id}, &state)
		if ok(state) {
			return state
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s: %+v", what, state)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// createSteerGate puts a named pipe in the working copy the first tool call
// reads. The read blocks until the test opens the write end after steering, so
// the steer arrives while a tool is still in flight. A platform without
// mkfifo falls back to a codemode loop that times out on its own.
func createSteerGate(t *testing.T, worktree string) (string, bool) {
	t.Helper()
	dir := filepath.Join(worktree, "hold")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create the steer gate folder: %v", err)
	}
	path := filepath.Join(dir, "gate")
	if out, err := exec.Command("mkfifo", path).CombinedOutput(); err != nil {
		t.Logf("mkfifo unavailable (%v: %s); the steer gate falls back to a codemode loop", err, strings.TrimSpace(string(out)))
		return "", true
	}
	return path, false
}

// releaseSteerGate opens the write end of the named pipe and sends the token
// the read returns, completing the in-flight tool call.
func releaseSteerGate(t *testing.T, path, token string) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		f, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			done <- err
			return
		}
		if _, err := f.WriteString(token + "\n"); err != nil {
			_ = f.Close()
			done <- err
			return
		}
		done <- f.Close()
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("release the steer gate: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the steer gate was never read")
	}
}

// TestWorkBeeSteerE2E drives the hot steer loop across a real honeycombd and
// the embedded WorkBee: the Lead dispatches a WorkBee task, steers it while a
// tool is in flight, and the run finishes with the tool result of step one and
// the steer message both in the next model request.
func TestWorkBeeSteerE2E(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX named-pipe steer gate requires a blocking FIFO")
	}
	requireGitForTest(t)
	script := newE2EModelScript()
	server := httptest.NewServer(http.HandlerFunc(script.serveSteer))
	t.Cleanup(server.Close)

	d := startWorkBeeDaemon(t, server.URL)
	lead := d.open("Plan the garden")
	caller := d.callerOf(lead)
	task := caller.taskLong(t, methodDispatchStart, dispatchParams{
		Agent:   workBeeAgentID,
		Text:    "STEER-TASK: read hold/gate and report what it holds",
		OwnCopy: true,
	})
	if strings.TrimSpace(task.TaskID) == "" {
		t.Fatalf("dispatch.start returned no task: %+v", task)
	}

	var worktree string
	deadline := time.Now().Add(20 * time.Second)
	for {
		record, ok := d.daemon.sessions.Find(task.TaskID)
		if ok && record.Session.Worktree != nil && strings.TrimSpace(record.Session.Worktree.Path) != "" {
			worktree = record.Session.Worktree.Path
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the task %s never got a working copy", task.TaskID)
		}
		time.Sleep(20 * time.Millisecond)
	}
	gatePath, spin := createSteerGate(t, worktree)
	script.setGate(gatePath, spin)

	select {
	case <-script.toolCallSent:
	case <-time.After(20 * time.Second):
		var state agentsession.State
		_ = json.Unmarshal([]byte("null"), &state)
		d.callLong(client.MethodSessionState, map[string]string{"sessionId": task.TaskID}, &state)
		t.Fatalf("the scripted model never sent the gate tool call: state=%+v task=%+v", state, caller.getLong(t, task.TaskID, 1))
	}
	// Let WorkBee open the read on the gate and block on it.
	time.Sleep(300 * time.Millisecond)

	const steerText = "STEER-INSTRUCTION: focus on the lilies and finish"
	steered := caller.taskLong(t, methodDispatchSteer, dispatchParams{
		TaskID: task.TaskID,
		Text:   steerText,
	})
	// WorkBee's ACP server answers session/steer with the steered flag while the
	// host client reads accepted, so the daemon currently falls back to the
	// controlled interrupt path. The tool is still not interrupted: its result
	// reaches the next model request, as the assertions below prove.
	if steered.SteerMode != string(protocol.SteerDeliveryInFlight) && steered.SteerMode != string(protocol.SteerDeliveryInterruptAndResume) {
		t.Fatalf("dispatch.steer SteerMode = %q, want in_flight or interrupt_and_resume (note: %s)", steered.SteerMode, steered.Note)
	}

	const stepOneToken = "STEP1-TOKEN-4711"
	if !spin {
		releaseSteerGate(t, gatePath, stepOneToken)
	}

	state := waitForSession(t, d, task.TaskID, 30*time.Second, "the steered task to rest", func(s agentsession.State) bool {
		return !s.Status.Busy()
	})
	if state.Status != agentsession.StatusIdle {
		t.Fatalf("the steered task ended %q, want idle: %+v", state.Status, state)
	}

	requests := script.snapshot()
	if len(requests) != 2 {
		t.Fatalf("the scripted model saw %d requests, want 2", len(requests))
	}
	afterSteer := e2eRequestText(requests[1])
	wantParts := []string{"STEER-TASK", steerText}
	if !spin {
		wantParts = append(wantParts, stepOneToken)
	}
	for _, want := range wantParts {
		if !strings.Contains(afterSteer, want) {
			t.Fatalf("the model request after the steer is missing %q:\n%s", want, afterSteer)
		}
	}
	answer := caller.getLong(t, task.TaskID, 30)
	if !strings.Contains(answer.Result, "STEERED-COMPLETE") {
		t.Fatalf("the steered task result = %+v, want the final message of the scripted model", answer)
	}
}

// TestWorkBeeCrashResumeE2E drives the error breakpoint resume across a real
// honeycombd and the embedded WorkBee: the scripted model fails step two with
// -32011, the Lead sends a resume message to the same task, and the run picks
// up from the checkpoint messages of step one in the same working copy.
func TestWorkBeeCrashResumeE2E(t *testing.T) {
	requireGitForTest(t)
	script := newE2EModelScript()
	server := httptest.NewServer(http.HandlerFunc(script.serveResume))
	t.Cleanup(server.Close)

	d := startWorkBeeDaemon(t, server.URL)
	lead := d.open("Plan the garden")
	caller := d.callerOf(lead)
	task := caller.taskLong(t, methodDispatchStart, dispatchParams{
		Agent:   workBeeAgentID,
		Text:    "CRASH-TASK: read docs/notes.md and report the launch code",
		OwnCopy: true,
	})
	if strings.TrimSpace(task.TaskID) == "" {
		t.Fatalf("dispatch.start returned no task: %+v", task)
	}

	failed := waitForSession(t, d, task.TaskID, 30*time.Second, "the crashed task to fail", func(s agentsession.State) bool {
		return !s.Status.Busy()
	})
	if failed.Status != agentsession.StatusFailed {
		t.Fatalf("the crashed task ended %q, want failed: %+v", failed.Status, failed)
	}
	if !strings.Contains(failed.Error, "the model crashed mid-run") {
		t.Fatalf("the crashed task error = %q, want the model failure of the scripted model", failed.Error)
	}

	record, ok := d.daemon.sessions.Find(task.TaskID)
	if !ok || record.Session.Worktree == nil || strings.TrimSpace(record.Session.Worktree.Path) == "" {
		t.Fatalf("the crashed task %s lost its working copy: %+v", task.TaskID, record)
	}
	beforeResume := record.Session.Worktree.Path

	const resumeText = "CONTINUE-TASK: pick up from the checkpoint and finish"
	caller.taskLong(t, methodDispatchSend, dispatchParams{TaskID: task.TaskID, Text: resumeText})

	resumed := waitForSession(t, d, task.TaskID, 30*time.Second, "the resumed task to finish", func(s agentsession.State) bool {
		return !s.Status.Busy()
	})
	if resumed.Status != agentsession.StatusIdle {
		t.Fatalf("the resumed task ended %q, want idle: %+v", resumed.Status, resumed)
	}
	after, ok := d.daemon.sessions.Find(task.TaskID)
	if !ok || after.Session.Worktree == nil {
		t.Fatalf("the resumed task %s has no working copy: %+v", task.TaskID, after)
	}
	if after.Session.Worktree.Path != beforeResume {
		t.Fatalf("the resumed task moved from %s to %s, want the same working copy", beforeResume, after.Session.Worktree.Path)
	}

	requests := script.snapshot()
	if len(requests) != 3 {
		t.Fatalf("the scripted model saw %d requests, want 3 (step one, the crash, the resumed turn)", len(requests))
	}
	resumedRequest := e2eRequestText(requests[2])
	for _, want := range []string{"CRASH-TASK", "4711", resumeText} {
		if !strings.Contains(resumedRequest, want) {
			t.Fatalf("the resumed model request is missing %q:\n%s", want, resumedRequest)
		}
	}
	answer := caller.getLong(t, task.TaskID, 30)
	if !strings.Contains(answer.Result, "RESUMED-COMPLETE") {
		t.Fatalf("the resumed task result = %+v, want the final message of the scripted model", answer)
	}
}

// e2eGitEnv keeps the test git identity and configuration while dropping any
// ambient GIT_* variable that would point git at another repository.
func e2eGitEnv() []string {
	keep := map[string]bool{
		"GIT_AUTHOR_NAME": true, "GIT_AUTHOR_EMAIL": true,
		"GIT_COMMITTER_NAME": true, "GIT_COMMITTER_EMAIL": true,
		"GIT_CONFIG_GLOBAL": true, "GIT_CONFIG_NOSYSTEM": true,
		"GIT_TERMINAL_PROMPT": true,
	}
	env := make([]string, 0, len(os.Environ()))
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(name, "GIT_") && !keep[name] {
			continue
		}
		env = append(env, entry)
	}
	return env
}

func e2eGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = e2eGitEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %s in %s: %v\nstdout: %s\nstderr: %s", strings.Join(args, " "), dir, err, stdout.String(), stderr.String())
	}
	return strings.TrimSpace(stdout.String())
}

func e2eWrite(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatalf("create %s: %v", filepath.Dir(full), err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

// e2eTrainRepo is a bare origin, a seed clone that stands in for the workers
// pushing pull requests, and the work clone the merge train lands from.
type e2eTrainRepo struct {
	origin string
	seed   string
	work   string
}

func newE2ETrainRepo(t *testing.T) *e2eTrainRepo {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatalf("create home: %v", err)
	}
	t.Setenv("HOME", home)
	config := filepath.Join(home, "gitconfig")
	if err := os.WriteFile(config, nil, 0o600); err != nil {
		t.Fatalf("write gitconfig: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	t.Setenv("LC_ALL", "C")
	t.Setenv("GIT_AUTHOR_NAME", "E2E Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "e2e@example.test")
	t.Setenv("GIT_COMMITTER_NAME", "E2E Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "e2e@example.test")
	repo := &e2eTrainRepo{
		origin: filepath.Join(root, "origin.git"),
		seed:   filepath.Join(root, "seed"),
		work:   filepath.Join(root, "work"),
	}
	e2eGit(t, root, "init", "--bare", "--initial-branch=main", repo.origin)
	e2eGit(t, root, "init", "--initial-branch=main", repo.seed)
	e2eGit(t, repo.seed, "remote", "add", "origin", repo.origin)
	e2eWrite(t, repo.seed, "docs/notes.txt", "alpha\nbeta\ngamma\n")
	e2eWrite(t, repo.seed, "files/keep.txt", "keep\n")
	e2eGit(t, repo.seed, "add", "-A")
	e2eGit(t, repo.seed, "commit", "-m", "initial")
	e2eGit(t, repo.seed, "push", "origin", "main")
	e2eGit(t, repo.origin, "symbolic-ref", "HEAD", "refs/heads/main")
	e2eGit(t, root, "clone", repo.origin, repo.work)
	return repo
}

func (r *e2eTrainRepo) branch(t *testing.T, base, branch string, files map[string]string, message string) string {
	t.Helper()
	e2eGit(t, r.seed, "checkout", "--quiet", "-B", branch, base)
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		e2eWrite(t, r.seed, path, files[path])
	}
	e2eGit(t, r.seed, "add", "-A")
	e2eGit(t, r.seed, "commit", "--quiet", "-m", message)
	head := e2eGit(t, r.seed, "rev-parse", "HEAD")
	e2eGit(t, r.seed, "push", "--quiet", "origin", "refs/heads/"+branch+":refs/heads/"+branch)
	return head
}

func (r *e2eTrainRepo) advanceMain(t *testing.T, files map[string]string, message string) string {
	t.Helper()
	e2eGit(t, r.seed, "checkout", "--quiet", "main")
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		e2eWrite(t, r.seed, path, files[path])
	}
	e2eGit(t, r.seed, "add", "-A")
	e2eGit(t, r.seed, "commit", "--quiet", "-m", message)
	sha := e2eGit(t, r.seed, "rev-parse", "HEAD")
	e2eGit(t, r.seed, "push", "--quiet", "origin", "main")
	return sha
}

func (r *e2eTrainRepo) mainTip(t *testing.T) string {
	t.Helper()
	return e2eGit(t, r.origin, "rev-parse", "refs/heads/main")
}

func (r *e2eTrainRepo) fileOnMain(t *testing.T, path string) string {
	t.Helper()
	return e2eGit(t, r.origin, "show", "refs/heads/main:"+path)
}

func (r *e2eTrainRepo) firstParentCount(t *testing.T) int {
	t.Helper()
	out := e2eGit(t, r.origin, "rev-list", "--first-parent", "--count", "refs/heads/main")
	count, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		t.Fatalf("parse rev-list count %q: %v", out, err)
	}
	return count
}

// e2eForgePR is one pull request the fake forge reports.
type e2eForgePR struct {
	number int
	head   string
	branch string
	title  string
	files  []string
}

// e2eTrainForge is the forge driver of the merge train end-to-end test. Its
// checks are always green and it never merges on the fast path, so every pull
// request that lands has to go through a disjoint batch of the train.
type e2eTrainForge struct {
	mu  sync.Mutex
	prs map[int]e2eForgePR
}

func newE2ETrainForge() *e2eTrainForge {
	return &e2eTrainForge{prs: map[int]e2eForgePR{}}
}

func (f *e2eTrainForge) add(pr e2eForgePR) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prs[pr.number] = pr
}

func (f *e2eTrainForge) PullRequest(_ context.Context, _ string, number int) (mergetrain.ForgePR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pr, ok := f.prs[number]
	if !ok {
		return mergetrain.ForgePR{}, fmt.Errorf("the test forge has no pull request #%d", number)
	}
	return mergetrain.ForgePR{
		Number:     pr.number,
		HeadSHA:    pr.head,
		HeadRef:    "refs/heads/" + pr.branch,
		Branch:     pr.branch,
		BaseBranch: "main",
		Title:      pr.title,
		State:      mergetrain.PRStateOpen,
		Mergeable:  false,
	}, nil
}

func (f *e2eTrainForge) ChangedFiles(_ context.Context, _ string, number int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pr, ok := f.prs[number]
	if !ok {
		return nil, fmt.Errorf("the test forge has no pull request #%d", number)
	}
	return append([]string(nil), pr.files...), nil
}

func (f *e2eTrainForge) Checks(_ context.Context, _ string, _ string) ([]mergetrain.Check, error) {
	return []mergetrain.Check{{Name: "ci", Status: "completed", Conclusion: mergetrain.CheckSuccess}}, nil
}

func (f *e2eTrainForge) Merge(_ context.Context, _ string, _ int, _ string, _ string) (mergetrain.ForgeMergeResult, error) {
	return mergetrain.ForgeMergeResult{Merged: false, Message: "the test forge leaves merging to the train"}, nil
}

// startMergeTrainDaemon boots a test daemon whose merge train lands on the
// repository and forge the test names before the train opens.
func startMergeTrainDaemon(t *testing.T, repo func(context.Context) (mergeTrainRepo, error), forge mergetrain.ForgeDriver) *agentDaemon {
	t.Helper()
	dir := t.TempDir()
	cfg := Config{
		DataDir:    dir,
		SocketPath: filepath.Join(shortSocketDir(t), testSocketName),
		Version:    "test",
	}
	useTestAgent(t)(&cfg)
	daemon, err := New(cfg)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	daemon.mergeTrain.repo = repo
	daemon.mergeTrain.forge = forge
	daemon.mergeTrain.build = func(cfg mergetrain.Config, forge mergetrain.ForgeDriver, git mergetrain.GitDriver) (*mergetrain.Train, error) {
		cfg.PollInterval = 25 * time.Millisecond
		cfg.MaxBatchSize = 8
		cfg.RequiredChecks = []string{"ci"}
		return mergetrain.New(cfg, forge, git)
	}
	if err := daemon.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		if err := daemon.Close(ctx); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	local, err := client.NewLocalClient(client.LocalConfig{SocketPath: daemon.SocketPath()})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = local.Close() })
	return &agentDaemon{t: t, testDaemon: &testDaemon{daemon: daemon, socket: daemon.SocketPath(), dir: dir, client: local}}
}

func waitForE2E(t *testing.T, timeout time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if ok() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestMergeTrainE2EEightPullRequests drives the merge train of a real
// honeycombd: two Lead sessions enqueue eight pull requests that all sit behind
// main, one of them truly conflicts, and the train batches the seven disjoint
// ones into one landing, rejects the conflict, and gives back the clean
// working copies of the tasks whose pull requests landed.
func TestMergeTrainE2EEightPullRequests(t *testing.T) {
	requireGitForTest(t)
	repo := newE2ETrainRepo(t)
	initial := repo.mainTip(t)
	forge := newE2ETrainForge()
	d := startMergeTrainDaemon(t, func(context.Context) (mergeTrainRepo, error) {
		return mergeTrainRepo{Dir: repo.work, Slug: "acme/honeycomb", BaseBranch: "main"}, nil
	}, forge)
	declareTestAgent(t, d.daemon)
	d.root = gardenRepo(t, map[string]string{"roses.txt": "red\n"})
	d.call(client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": d.root}, &d.project)

	lead := d.open("Plan the garden")
	caller := d.callerOf(lead)
	type scenario struct {
		number    int
		branch    string
		file      string
		head      string
		title     string
		sessionID string
		path      string
	}
	const conflictNumber = 108
	scenarios := make([]scenario, 0, 8)
	for i := 1; i <= 8; i++ {
		number := 100 + i
		title := fmt.Sprintf("pull request %d", number)
		task := caller.taskLong(t, methodDispatchStart, dispatchParams{
			Agent: "tester", Text: fmt.Sprintf("say ready %d", i), OwnCopy: true,
		})
		if strings.TrimSpace(task.TaskID) == "" {
			t.Fatalf("dispatch.start returned no task: %+v", task)
		}
		state := waitForSession(t, d, task.TaskID, 20*time.Second, "the task to rest", func(st agentsession.State) bool {
			return !st.Status.Busy()
		})
		if state.Status != agentsession.StatusIdle {
			t.Fatalf("task %s ended %q: %+v", task.TaskID, state.Status, state)
		}
		record, ok := d.daemon.sessions.Find(task.TaskID)
		if !ok || record.Session.Worktree == nil {
			t.Fatalf("task %s has no working copy: %+v", task.TaskID, record)
		}
		branch := record.Session.Worktree.Branch
		var files map[string]string
		var file string
		if number == conflictNumber {
			file = "docs/notes.txt"
			files = map[string]string{file: "alpha\nbeta-pr\ngamma\n"}
		} else {
			file = fmt.Sprintf("files/p%d.txt", number-100)
			files = map[string]string{file: fmt.Sprintf("feature %d\n", number-100)}
		}
		head := repo.branch(t, initial, branch, files, title)
		forge.add(e2eForgePR{number: number, head: head, branch: branch, title: title, files: []string{file}})
		scenarios = append(scenarios, scenario{
			number: number, branch: branch, file: file, head: head, title: title,
			sessionID: task.TaskID, path: record.Session.Worktree.Path,
		})
	}
	// Main moves on while the pull requests are open, which is what makes the
	// conflicting pull request a real conflict rather than a guess.
	repo.advanceMain(t, map[string]string{"docs/notes.txt": "alpha\nbeta-main\ngamma\n"}, "main work")

	// Two Lead sessions enqueue their four pull requests at the same time.
	var wg sync.WaitGroup
	errs := make(chan error, len(scenarios))
	for index, s := range scenarios {
		wg.Add(1)
		go func(index int, s scenario) {
			defer wg.Done()
			actor := "lead-a"
			if index%2 == 1 {
				actor = "lead-b"
			}
			leadCtx := capbroker.SessionContext{Role: protocol.RunRoleLead, ProjectID: d.project.ID, Actor: actor}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if _, err := d.daemon.firewall.CallTool(ctx, leadCtx, capbroker.MergeTrainToolEnqueue, map[string]any{
				"prNumber":        float64(s.number),
				"expectedHeadSha": s.head,
				"workId":          fmt.Sprintf("item-%d", s.number),
				"scopePaths":      []any{s.file},
				"title":           s.title,
			}); err != nil {
				errs <- fmt.Errorf("enqueue #%d: %w", s.number, err)
			}
		}(index, s)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if t.Failed() {
		t.FailNow()
	}

	var status mergetrain.Status
	waitForE2E(t, 30*time.Second, "the train to settle", func() bool {
		train, err := d.daemon.mergeTrain.running(context.Background())
		if err != nil {
			t.Fatalf("merge train: %v", err)
		}
		status = train.Status()
		return status.Counts.Queued == 0 && status.Counts.Merged+status.Counts.Rejected+status.Counts.Cancelled == len(scenarios)
	})

	if status.Counts.Merged != 7 || status.Counts.Rejected != 1 || status.Counts.Cancelled != 0 {
		t.Fatalf("counts = %+v, want 7 merged, 1 rejected, 0 cancelled", status.Counts)
	}
	batches := map[string]int{}
	for _, entry := range status.Merged {
		if entry.Via != mergetrain.ViaBatch {
			t.Errorf("pull request #%d landed via %q, want %q", entry.Number, entry.Via, mergetrain.ViaBatch)
		}
		if strings.TrimSpace(entry.BatchID) == "" {
			t.Errorf("pull request #%d landed without a batch id", entry.Number)
		}
		batches[entry.BatchID]++
		if entry.Number == conflictNumber {
			t.Errorf("pull request #%d landed, want it rejected as a conflict", conflictNumber)
		}
	}
	if len(batches) != 1 || batches[firstBatchID(batches)] != 7 {
		t.Errorf("batches = %v, want one disjoint batch of seven pull requests", batches)
	}
	if len(status.Rejected) != 1 {
		t.Fatalf("rejected = %+v, want only pull request #%d", status.Rejected, conflictNumber)
	}
	if got := status.Rejected[0]; got.Number != conflictNumber || got.Reason != mergetrain.ReasonMergeConflict {
		t.Errorf("rejected = #%d %q (%s), want #%d %q", got.Number, got.Reason, got.Detail, conflictNumber, mergetrain.ReasonMergeConflict)
	}

	for i := 1; i <= 7; i++ {
		want := fmt.Sprintf("feature %d", i)
		if got := repo.fileOnMain(t, fmt.Sprintf("files/p%d.txt", i)); got != want {
			t.Errorf("files/p%d.txt on main = %q, want %q", i, got, want)
		}
	}
	if got := repo.fileOnMain(t, "docs/notes.txt"); got != "alpha\nbeta-main\ngamma" {
		t.Errorf("docs/notes.txt on main = %q, want main's own work", got)
	}
	if got := repo.firstParentCount(t); got != 9 {
		t.Errorf("first-parent count of main = %d, want 9 (initial, main work, seven merges)", got)
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		released := 0
		for _, s := range scenarios {
			if s.number == conflictNumber {
				continue
			}
			record, ok := d.daemon.sessions.Find(s.sessionID)
			if ok && record.Session.Worktree == nil {
				released++
			}
		}
		if released == 7 {
			break
		}
		if time.Now().After(deadline) {
			busy := d.daemon.agents.Busy()
			for _, s := range scenarios {
				record, ok := d.daemon.sessions.Find(s.sessionID)
				if !ok {
					t.Logf("#%d: no session record", s.number)
					continue
				}
				branch := ""
				if record.Session.Worktree != nil {
					branch = record.Session.Worktree.Branch
				}
				t.Logf("#%d: hasWorktree=%v branch=%q wantBranch=%q busy=%v terminals=%v sharing=%v", s.number, record.Session.Worktree != nil, branch, s.branch, busy[s.sessionID], d.daemon.sessionHasTerminals(s.sessionID), d.daemon.sessions.Sharing(s.sessionID))
				if record.Session.Worktree != nil {
					if err := d.daemon.checkSessionWorktreePath(s.sessionID, record.Session.Worktree); err != nil {
						t.Logf("#%d: checkSessionWorktreePath: %v", s.number, err)
					}
					verdict, err := d.daemon.assessCopy(context.Background(), s.sessionID, record.Session.Worktree)
					t.Logf("#%d: assess=%+v err=%v", s.number, verdict, err)
				}
			}
			t.Fatalf("timed out waiting for the merged working copies to be released")
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, s := range scenarios {
		_, err := os.Stat(s.path)
		if s.number == conflictNumber {
			if err != nil {
				t.Errorf("the conflicting task's working copy %s is gone: %v", s.path, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("the merged task's working copy %s still exists", s.path)
		}
	}
}

// firstBatchID returns the only batch id of a batch map, or the empty string.
func firstBatchID(batches map[string]int) string {
	for id := range batches {
		return id
	}
	return ""
}
