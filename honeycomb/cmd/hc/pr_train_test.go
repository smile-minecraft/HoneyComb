package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// prTrainGateway serves the merge train methods and session.steer of honeycombd
// from memory over a loopback TCP address, so the CLI drives the real SDK client
// of the workspace without starting a daemon process and without binding a unix
// socket.
type prTrainGateway struct {
	mu           sync.Mutex
	snapshot     protocol.MergeTrainSnapshot
	view         client.PRTrainPolicyView
	steer        protocol.SteerResult
	failures     map[string]error
	enqueued     []client.PRTrainEnqueueRequest
	cancelled    []client.PRTrainCancelRequest
	statusParams []client.PRTrainStatusParams
	steered      []protocol.SteerRequest
	policyWrites []protocol.MergeTrainPolicy
}

// prTrainGatewaySnapshot is the state of the stand-in daemon after the CLI ran,
// copied under its lock so a test reads a consistent picture.
type prTrainGatewaySnapshot struct {
	snapshot     protocol.MergeTrainSnapshot
	view         client.PRTrainPolicyView
	enqueued     []client.PRTrainEnqueueRequest
	cancelled    []client.PRTrainCancelRequest
	statusParams []client.PRTrainStatusParams
	steered      []protocol.SteerRequest
	policyWrites []protocol.MergeTrainPolicy
}

// defaultPRTrainSnapshot is the train the stand-in daemon holds when a test does
// not seed another one: one pull request waiting and one that landed.
func defaultPRTrainSnapshot() protocol.MergeTrainSnapshot {
	started := timeFixture.Add(-2 * time.Minute)
	finished := timeFixture.Add(-time.Minute)
	return protocol.MergeTrainSnapshot{
		TrainID:    "train-main",
		BaseBranch: "main",
		Policy: protocol.MergeTrainPolicy{
			MaxBatchSize:         4,
			MergeMethod:          protocol.MergeMethodSquash,
			RebaseTimeoutSeconds: 300,
		},
		Items: []protocol.MergeTrainItem{
			{
				PullRequestNumber: 12,
				HeadSHA:           "abc123",
				BranchName:        "feat/train",
				Title:             "Land the merge train",
				State:             protocol.MergeTrainStateQueued,
				EnqueuedAt:        timeFixture,
			},
			{
				PullRequestNumber: 9,
				HeadSHA:           "def456",
				BranchName:        "feat/older",
				State:             protocol.MergeTrainStateMerged,
				EnqueuedAt:        timeFixture.Add(-10 * time.Minute),
				StartedAt:         &started,
				FinishedAt:        &finished,
				MergeCommitSHA:    "999aaa",
			},
		},
		UpdatedAt: timeFixture,
	}
}

// defaultSteerResult is the answer of the stand-in daemon when a test does not
// seed another one: the message was accepted and waits for the next turn.
func defaultSteerResult() protocol.SteerResult {
	return protocol.SteerResult{
		SessionID:  "sess-1",
		Mode:       protocol.SteerDeliveryQueued,
		Accepted:   true,
		AcceptedAt: timeFixture,
	}
}

// startPRTrainGateway serves the merge train surface and session.steer on a
// loopback TCP address and reports the address it bound.
func startPRTrainGateway(t *testing.T) (string, *prTrainGateway) {
	t.Helper()
	state := &prTrainGateway{
		snapshot: defaultPRTrainSnapshot(),
		view:     client.DefaultPRTrainPolicyView(),
		steer:    defaultSteerResult(),
		failures: map[string]error{},
	}
	server, err := gateway.NewServer(gateway.ServerConfig{
		Events:     gateway.NewMemoryEventSource(),
		Pairing:    gateway.NewPairingManager(),
		ReadModels: gateway.NewReadModelStore(),
	})
	if err != nil {
		t.Fatalf("gateway.NewServer() error = %v", err)
	}
	methods := map[string]gateway.RPCHandlerFunc{
		client.MethodPRTrainStatus:    state.handleStatus,
		client.MethodPRTrainEnqueue:   state.handleEnqueue,
		client.MethodPRTrainCancel:    state.handleCancel,
		client.MethodPRTrainPolicyGet: state.handlePolicyGet,
		client.MethodPRTrainPolicySet: state.handlePolicySet,
		client.MethodSessionSteer:     state.handleSteer,
	}
	for name, handler := range methods {
		if err := server.RegisterMethod(name, handler); err != nil {
			t.Fatalf("RegisterMethod(%s) error = %v", name, err)
		}
	}
	listener, err := gateway.ListenLocal(gateway.ListenConfig{Addr: gateway.DefaultListenAddr})
	if err != nil {
		t.Fatalf("gateway.ListenLocal() error = %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() { _ = server.Serve(listener) }()
	return listener.Addr().String(), state
}

// seedSnapshot stores the train the daemon reports.
func (g *prTrainGateway) seedSnapshot(snapshot protocol.MergeTrainSnapshot) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.snapshot = snapshot
}

// seedSteer stores the answer the daemon gives to a steering message.
func (g *prTrainGateway) seedSteer(result protocol.SteerResult) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.steer = result
}

// fail makes one method report err, so a test drives the failure path of the
// CLI without a broken transport.
func (g *prTrainGateway) fail(method string, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failures[method] = err
}

// snapshot copies the state of the daemon for a test to assert on.
func (g *prTrainGateway) state() prTrainGatewaySnapshot {
	g.mu.Lock()
	defer g.mu.Unlock()
	return prTrainGatewaySnapshot{
		snapshot:     g.snapshot,
		view:         g.view,
		enqueued:     append([]client.PRTrainEnqueueRequest(nil), g.enqueued...),
		cancelled:    append([]client.PRTrainCancelRequest(nil), g.cancelled...),
		statusParams: append([]client.PRTrainStatusParams(nil), g.statusParams...),
		steered:      append([]protocol.SteerRequest(nil), g.steered...),
		policyWrites: append([]protocol.MergeTrainPolicy(nil), g.policyWrites...),
	}
}

// handleStatus answers pr.train.status.
func (g *prTrainGateway) handleStatus(_ context.Context, params json.RawMessage) (any, error) {
	var request client.PRTrainStatusParams
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.failures[client.MethodPRTrainStatus]; err != nil {
		return nil, err
	}
	g.statusParams = append(g.statusParams, request)
	return g.snapshot, nil
}

// handleEnqueue answers pr.train.enqueue by adding the named pull requests to
// the queue of the stand-in train.
func (g *prTrainGateway) handleEnqueue(_ context.Context, params json.RawMessage) (any, error) {
	var request client.PRTrainEnqueueRequest
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.failures[client.MethodPRTrainEnqueue]; err != nil {
		return nil, err
	}
	g.enqueued = append(g.enqueued, request)
	for _, item := range request.PullRequests {
		g.snapshot.Items = append(g.snapshot.Items, protocol.MergeTrainItem{
			PullRequestNumber: item.PullRequestNumber,
			HeadSHA:           item.HeadSHA,
			BranchName:        item.BranchName,
			Title:             item.Title,
			State:             protocol.MergeTrainStateQueued,
			EnqueuedAt:        timeFixture,
		})
	}
	return g.snapshot, nil
}

// handleCancel answers pr.train.cancel by withdrawing the named pull request.
func (g *prTrainGateway) handleCancel(_ context.Context, params json.RawMessage) (any, error) {
	var request client.PRTrainCancelRequest
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.failures[client.MethodPRTrainCancel]; err != nil {
		return nil, err
	}
	g.cancelled = append(g.cancelled, request)
	kept := make([]protocol.MergeTrainItem, 0, len(g.snapshot.Items))
	for _, item := range g.snapshot.Items {
		if item.PullRequestNumber == request.PullRequestNumber {
			continue
		}
		kept = append(kept, item)
	}
	g.snapshot.Items = kept
	return g.snapshot, nil
}

// handlePolicyGet answers pr.train.policy.get.
func (g *prTrainGateway) handlePolicyGet(context.Context, json.RawMessage) (any, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.failures[client.MethodPRTrainPolicyGet]; err != nil {
		return nil, err
	}
	return g.view, nil
}

// handlePolicySet answers pr.train.policy.set the way the daemon does: the
// policy is normalized before it is stored and the stored policy is the answer.
func (g *prTrainGateway) handlePolicySet(_ context.Context, params json.RawMessage) (any, error) {
	var policy protocol.MergeTrainPolicy
	if err := json.Unmarshal(params, &policy); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.failures[client.MethodPRTrainPolicySet]; err != nil {
		return nil, err
	}
	stored := policy.Normalize()
	g.view.Policy = stored
	g.policyWrites = append(g.policyWrites, stored)
	return g.view, nil
}

// handleSteer answers session.steer.
func (g *prTrainGateway) handleSteer(_ context.Context, params json.RawMessage) (any, error) {
	var request protocol.SteerRequest
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.failures[client.MethodSessionSteer]; err != nil {
		return nil, err
	}
	g.steered = append(g.steered, request)
	return g.steer, nil
}

// newPRTrainCLI builds a CLI whose daemon is the mock server on address. The
// socket path a command resolves is never dialled, so no unix socket is bound.
func newPRTrainCLI(t *testing.T, address string) (*cli, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	dataDir := t.TempDir()
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	c := &cli{
		stdout: stdout,
		stderr: stderr,
		dial: func(string, time.Duration) (client.HoneyCombClient, error) {
			return client.NewLocalClient(client.LocalConfig{Address: address, Timeout: 5 * time.Second})
		},
		lookupEnv: func(key string) string {
			if key == dataDirEnv {
				return dataDir
			}
			return ""
		},
		now:        func() time.Time { return timeFixture },
		timeout:    defaultTimeout,
		findDaemon: func() (string, error) { return "/opt/honeycomb/bin/honeycombd", nil },
		probe:      func(string) bool { return false },
	}
	return c, stdout, stderr
}

// runPRTrainModule drives one command line of the CLI against the mock daemon
// and reports its exit code with everything it printed.
func runPRTrainModule(t *testing.T, address string, args ...string) (int, string, string) {
	t.Helper()
	c, stdout, stderr := newPRTrainCLI(t, address)
	command := append(append([]string{}, args...), "--socket", "pr-train-test.sock")
	return c.run(command), stdout.String(), stderr.String()
}

// prTrainSummaryLine renders one label and value pair the way the summaries of
// the module print it.
func prTrainSummaryLine(label, value string) string {
	return fmt.Sprintf("%-*s %s", prTrainLabelWidth, label, value)
}

// TestPRTrainStatusReportsTheQueueOfTheTrain pins the text summary of
// hc pr train status: what the train holds, the policy it runs with and the
// pull requests in the order it processes them.
func TestPRTrainStatusReportsTheQueueOfTheTrain(t *testing.T) {
	address, state := startPRTrainGateway(t)

	code, stdout, stderr := runPRTrainModule(t, address, "pr", "train", "status", "--base-branch", "main")
	if code != exitOK {
		t.Fatalf("pr train status = %d, want 0: %s", code, stderr)
	}
	for _, want := range []string{
		prTrainSummaryLine("train id", "train-main"),
		prTrainSummaryLine("base branch", "main"),
		prTrainSummaryLine("updated at", timeFixture.Format(time.RFC3339)),
		prTrainSummaryLine("items", "1 queued, 1 merged"),
		"policy",
		prTrainSummaryLine("batch size", "4"),
		prTrainSummaryLine("merge method", "squash"),
		prTrainSummaryLine("delete branch after merge", "yes"),
		prTrainSummaryLine("rebase timeout seconds", "300"),
		"pull requests",
		"  #12  queued  feat/train  Land the merge train",
		"  #9  merged  feat/older",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("pr train status stdout = %q, want it to hold %q", stdout, want)
		}
	}
	if params := state.state().statusParams; len(params) != 1 || params[0].BaseBranch != "main" {
		t.Errorf("status params = %+v, want the base branch the caller named", params)
	}
}

// TestPRTrainStatusPrintsOneJSONDocument pins the structured output of
// hc pr train status --json: one document on stdout and nothing else.
func TestPRTrainStatusPrintsOneJSONDocument(t *testing.T) {
	address, _ := startPRTrainGateway(t)

	code, stdout, stderr := runPRTrainModule(t, address, "pr", "train", "status", "--json")
	if code != exitOK {
		t.Fatalf("pr train status --json = %d, want 0: %s", code, stderr)
	}
	var answer protocol.MergeTrainSnapshot
	if err := json.Unmarshal([]byte(stdout), &answer); err != nil {
		t.Fatalf("decode the JSON answer error = %v: %s", err, stdout)
	}
	if answer.TrainID != "train-main" || len(answer.Items) != 2 {
		t.Errorf("answer = %+v, want the train of main with its two pull requests", answer)
	}
	if answer.Policy.MaxBatchSize != 4 || answer.Policy.MergeMethod != protocol.MergeMethodSquash {
		t.Errorf("answer policy = %+v, want the policy the daemon served", answer.Policy)
	}
}

// TestPRTrainEnqueueAddsPullRequestsInOrder pins that the pull requests reach the
// daemon in the order they were written on the command line.
func TestPRTrainEnqueueAddsPullRequestsInOrder(t *testing.T) {
	address, state := startPRTrainGateway(t)

	code, stdout, stderr := runPRTrainModule(t, address, "pr", "train", "enqueue", "21", "22", "--base-branch", "main")
	if code != exitOK {
		t.Fatalf("pr train enqueue = %d, want 0: %s", code, stderr)
	}
	if !strings.Contains(stdout, "enqueued on the merge train") {
		t.Errorf("pr train enqueue stdout = %q, want it to name the enqueue", stdout)
	}
	if !strings.Contains(stdout, "  #21  queued  -  ") && !strings.Contains(stdout, "#21  queued") {
		t.Errorf("pr train enqueue stdout = %q, want it to list pull request 21", stdout)
	}
	enqueued := state.state().enqueued
	if len(enqueued) != 1 {
		t.Fatalf("the daemon saw %d enqueue calls, want one", len(enqueued))
	}
	if enqueued[0].BaseBranch != "main" || len(enqueued[0].PullRequests) != 2 {
		t.Fatalf("enqueue request = %+v, want two pull requests of main", enqueued[0])
	}
	if enqueued[0].PullRequests[0].PullRequestNumber != 21 || enqueued[0].PullRequests[1].PullRequestNumber != 22 {
		t.Errorf("enqueue request = %+v, want 21 before 22", enqueued[0].PullRequests)
	}
}

// TestPRTrainEnqueueCarriesTheScopeItWasGiven pins that the paths a person says
// the pull requests may touch reach the daemon: the train refuses a file outside
// them before it merges anything, so a scope that stops at the command line
// would let an unasked change land.
func TestPRTrainEnqueueCarriesTheScopeItWasGiven(t *testing.T) {
	address, state := startPRTrainGateway(t)

	code, _, stderr := runPRTrainModule(t, address, "pr", "train", "enqueue", "31",
		"--base-branch", "main",
		"--scope-path", "honeycomb/**, pkg/client/**",
		"--scope-path", "docs/merge-train.md")
	if code != exitOK {
		t.Fatalf("pr train enqueue with a scope = %d, want 0: %s", code, stderr)
	}
	enqueued := state.state().enqueued
	if len(enqueued) != 1 || len(enqueued[0].PullRequests) != 1 {
		t.Fatalf("the daemon saw %+v, want one enqueue of one pull request", enqueued)
	}
	want := []string{"honeycomb/**", "pkg/client/**", "docs/merge-train.md"}
	if got := enqueued[0].PullRequests[0].ScopePaths; !slices.Equal(got, want) {
		t.Errorf("scope of the enqueued pull request = %v, want %v", got, want)
	}

	// A call that names no scope leaves the scope of the pull request empty.
	if code, _, stderr := runPRTrainModule(t, address, "pr", "train", "enqueue", "32", "--base-branch", "main"); code != exitOK {
		t.Fatalf("pr train enqueue = %d, want 0: %s", code, stderr)
	}
	enqueued = state.state().enqueued
	if len(enqueued) != 2 || len(enqueued[1].PullRequests[0].ScopePaths) != 0 {
		t.Errorf("the second enqueue = %+v, want no scope named", enqueued)
	}
}

// TestPRTrainEnqueueRefusesAnInvalidCommandLine pins that a number the daemon
// would refuse never reaches it.
func TestPRTrainEnqueueRefusesAnInvalidCommandLine(t *testing.T) {
	address, state := startPRTrainGateway(t)

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"without a pull request", []string{"pr", "train", "enqueue"}, "at least one pull request number"},
		{"with a word instead of a number", []string{"pr", "train", "enqueue", "twelve"}, "needs pull request numbers"},
		{"with one pull request twice", []string{"pr", "train", "enqueue", "12", "12"}, "duplicates pull request 12"},
		{"with zero", []string{"pr", "train", "enqueue", "0"}, "must be positive"},
	}
	for _, tc := range cases {
		code, _, stderr := runPRTrainModule(t, address, tc.args...)
		if code != exitUsage {
			t.Errorf("%s = %d, want the usage exit code %d: %s", tc.name, code, exitUsage, stderr)
		}
		if !strings.Contains(stderr, tc.want) {
			t.Errorf("%s stderr = %q, want it to hold %q", tc.name, stderr, tc.want)
		}
	}
	if got := len(state.state().enqueued); got != 0 {
		t.Errorf("the daemon saw %d enqueue calls, want none", got)
	}
}

// TestPRTrainCancelWithdrawsOnePullRequest pins that the cancel names the pull
// request and the reason, and that the train answers without it.
func TestPRTrainCancelWithdrawsOnePullRequest(t *testing.T) {
	address, state := startPRTrainGateway(t)

	code, stdout, stderr := runPRTrainModule(t, address, "pr", "train", "cancel", "12",
		"--train", "train-main", "--reason", "the change moved to another branch")
	if code != exitOK {
		t.Fatalf("pr train cancel = %d, want 0: %s", code, stderr)
	}
	if !strings.Contains(stdout, "withdrew pull request #12 from the merge train") {
		t.Errorf("pr train cancel stdout = %q, want it to name the withdrawn pull request", stdout)
	}
	if strings.Contains(stdout, "#12  queued") {
		t.Errorf("pr train cancel stdout = %q, want pull request 12 gone from the queue", stdout)
	}
	cancelled := state.state().cancelled
	if len(cancelled) != 1 || cancelled[0].PullRequestNumber != 12 || cancelled[0].TrainID != "train-main" {
		t.Fatalf("cancel request = %+v, want pull request 12 of train-main", cancelled)
	}
	if cancelled[0].Reason != "the change moved to another branch" {
		t.Errorf("cancel reason = %q, want the reason as written", cancelled[0].Reason)
	}

	if code, _, stderr := runPRTrainModule(t, address, "pr", "train", "cancel"); code != exitUsage ||
		!strings.Contains(stderr, "needs one pull request number") {
		t.Errorf("pr train cancel without a pull request = %d, %q, want a usage error", code, stderr)
	}
}

// TestPRTrainPolicyGetReportsTheBounds pins that the policy read shows the
// bounds the daemon validates the policy against.
func TestPRTrainPolicyGetReportsTheBounds(t *testing.T) {
	address, _ := startPRTrainGateway(t)

	code, stdout, stderr := runPRTrainModule(t, address, "pr", "train", "policy", "get")
	if code != exitOK {
		t.Fatalf("pr train policy get = %d, want 0: %s", code, stderr)
	}
	for _, want := range []string{
		prTrainSummaryLine("batch size", "6"),
		prTrainSummaryLine("merge method", "squash"),
		prTrainSummaryLine("delete branch after merge", "yes"),
		prTrainSummaryLine("rebase timeout seconds", "600"),
		prTrainSummaryLine("limits", "batch size 1-32 (default 6), merge methods squash, merge, rebase (default squash), "+
			"delete branch after merge yes, rebase timeout seconds 1-86400 (default 600)"),
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("pr train policy get stdout = %q, want it to hold %q", stdout, want)
		}
	}
}

// TestPRTrainPolicySetMergesTheNamedFields pins that one flag never resets the
// fields the user did not name.
func TestPRTrainPolicySetMergesTheNamedFields(t *testing.T) {
	address, state := startPRTrainGateway(t)

	code, stdout, stderr := runPRTrainModule(t, address, "pr", "train", "policy", "set",
		"--batch-size", "3", "--merge-method", "rebase", "--delete-branch-after-merge=false")
	if code != exitOK {
		t.Fatalf("pr train policy set = %d, want 0: %s", code, stderr)
	}
	if !strings.Contains(stdout, "saved merge train policy") {
		t.Errorf("pr train policy set stdout = %q, want it to name the save", stdout)
	}
	writes := state.state().policyWrites
	if len(writes) != 1 {
		t.Fatalf("the daemon saw %d policy writes, want one", len(writes))
	}
	if writes[0].MaxBatchSize != 3 || writes[0].MergeMethod != protocol.MergeMethodRebase {
		t.Errorf("policy write = %+v, want a batch of 3 landed by rebase", writes[0])
	}
	if writes[0].DeleteBranchAfterMergeEnabled() {
		t.Error("policy write = deleted branch on, want the explicit false")
	}
	if writes[0].RebaseTimeoutSeconds != protocol.DefaultRebaseTimeoutSeconds {
		t.Errorf("rebase timeout = %d, want the stored default %d",
			writes[0].RebaseTimeoutSeconds, protocol.DefaultRebaseTimeoutSeconds)
	}
	if !strings.Contains(stdout, prTrainSummaryLine("batch size", "3")) {
		t.Errorf("pr train policy set stdout = %q, want the stored batch size", stdout)
	}

	if code, _, stderr := runPRTrainModule(t, address, "pr", "train", "policy", "set"); code != exitUsage ||
		!strings.Contains(stderr, "--batch-size") {
		t.Errorf("pr train policy set without a flag = %d, %q, want a usage error", code, stderr)
	}
	if code, _, stderr := runPRTrainModule(t, address, "pr", "train", "policy", "set",
		"--merge-method", "fast-forward"); code != exitUsage {
		t.Errorf("pr train policy set with an unknown merge method = %d, %q, want a usage error", code, stderr)
	}
	if got := len(state.state().policyWrites); got != 1 {
		t.Errorf("the daemon saw %d policy writes, want only the valid one", got)
	}
}

// TestPRTrainCommandsReportADaemonFailure pins that a failing daemon exits with
// the error code and names what it was doing, instead of printing a summary.
func TestPRTrainCommandsReportADaemonFailure(t *testing.T) {
	address, state := startPRTrainGateway(t)
	state.fail(client.MethodPRTrainStatus, errTestDaemon("the train is not running"))
	state.fail(client.MethodSessionSteer, errTestDaemon("no session listens"))

	if code, _, stderr := runPRTrainModule(t, address, "pr", "train", "status"); code != exitError ||
		!strings.Contains(stderr, "read the merge train") {
		t.Errorf("pr train status = %d, %q, want the error exit code", code, stderr)
	}
	if code, _, stderr := runPRTrainModule(t, address, "session", "steer", "sess-1", "keep going"); code != exitError ||
		!strings.Contains(stderr, "steer the session") {
		t.Errorf("session steer = %d, %q, want the error exit code", code, stderr)
	}
}

// TestSessionSteerSendsAMessageToARunningSession pins what hc session steer puts
// on the wire: the session, the message of the user, the delivery mode and the
// run the message must reach.
func TestSessionSteerSendsAMessageToARunningSession(t *testing.T) {
	address, state := startPRTrainGateway(t)
	state.seedSteer(protocol.SteerResult{
		SessionID:   "sess-1",
		RunID:       "run-7",
		Mode:        protocol.SteerDeliveryInFlight,
		Accepted:    true,
		Interrupted: false,
		Reason:      "the message joined the running turn",
		AcceptedAt:  timeFixture,
	})

	code, stdout, stderr := runPRTrainModule(t, address, "session", "steer", "sess-1",
		"skip the migration", "and keep the tests green", "--mode", "in_flight", "--run", "run-7")
	if code != exitOK {
		t.Fatalf("session steer = %d, want 0: %s", code, stderr)
	}
	for _, want := range []string{
		prTrainSummaryLine("session", "sess-1"),
		prTrainSummaryLine("run", "run-7"),
		prTrainSummaryLine("mode", "in_flight"),
		prTrainSummaryLine("accepted", "yes"),
		prTrainSummaryLine("interrupted", "no"),
		prTrainSummaryLine("reason", "the message joined the running turn"),
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("session steer stdout = %q, want it to hold %q", stdout, want)
		}
	}
	steered := state.state().steered
	if len(steered) != 1 {
		t.Fatalf("the daemon saw %d steering messages, want one", len(steered))
	}
	if steered[0].SessionID != "sess-1" || steered[0].RunID != "run-7" {
		t.Errorf("steering request = %+v, want the session and the run", steered[0])
	}
	if steered[0].Mode != protocol.SteerDeliveryInFlight {
		t.Errorf("steering mode = %q, want %q", steered[0].Mode, protocol.SteerDeliveryInFlight)
	}
	if steered[0].Text != "skip the migration and keep the tests green" {
		t.Errorf("steering text = %q, want the words of the user joined into one message", steered[0].Text)
	}
}

// TestSessionSteerPrintsOneJSONDocument pins the structured output of
// hc session steer --json.
func TestSessionSteerPrintsOneJSONDocument(t *testing.T) {
	address, _ := startPRTrainGateway(t)

	code, stdout, stderr := runPRTrainModule(t, address, "session", "steer", "sess-1", "keep going", "--json")
	if code != exitOK {
		t.Fatalf("session steer --json = %d, want 0: %s", code, stderr)
	}
	var answer protocol.SteerResult
	if err := json.Unmarshal([]byte(stdout), &answer); err != nil {
		t.Fatalf("decode the JSON answer error = %v: %s", err, stdout)
	}
	if answer.SessionID != "sess-1" || !answer.Accepted || answer.Mode != protocol.SteerDeliveryQueued {
		t.Errorf("answer = %+v, want an accepted queued delivery for sess-1", answer)
	}
}

// TestSessionSteerReportsARefusedMessage pins that a daemon which refuses the
// message exits with the error code and says why, after printing the answer.
func TestSessionSteerReportsARefusedMessage(t *testing.T) {
	address, state := startPRTrainGateway(t)
	state.seedSteer(protocol.SteerResult{
		SessionID:  "sess-1",
		RunID:      "run-7",
		Mode:       protocol.SteerDeliveryInFlight,
		Accepted:   false,
		Reason:     "the agent of this session does not accept mid-flight steering",
		AcceptedAt: timeFixture,
	})

	code, stdout, stderr := runPRTrainModule(t, address, "session", "steer", "sess-1", "keep going",
		"--mode", "in_flight", "--run", "run-7")
	if code != exitError {
		t.Fatalf("session steer = %d, want the error exit code %d", code, exitError)
	}
	if !strings.Contains(stderr, "the agent of this session does not accept mid-flight steering") {
		t.Errorf("session steer stderr = %q, want the reason the daemon gave", stderr)
	}
	if !strings.Contains(stdout, prTrainSummaryLine("accepted", "no")) {
		t.Errorf("session steer stdout = %q, want the refused answer", stdout)
	}
}

// TestSessionSteerRefusesAnInvalidCommandLine pins the usage errors of
// hc session steer, so a message the daemon would refuse never reaches it.
func TestSessionSteerRefusesAnInvalidCommandLine(t *testing.T) {
	address, state := startPRTrainGateway(t)

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"without a message", []string{"session", "steer", "sess-1"}, "needs a session id and a message"},
		{"with an empty message", []string{"session", "steer", "sess-1", "   "}, "needs a message"},
		{"with an unknown mode", []string{"session", "steer", "sess-1", "keep going", "--mode", "later"},
			"needs a mode of in_flight, queued, interrupt_and_resume"},
		{"interrupting without a run", []string{"session", "steer", "sess-1", "start over",
			"--mode", "interrupt_and_resume"}, "runId"},
	}
	for _, tc := range cases {
		code, _, stderr := runPRTrainModule(t, address, tc.args...)
		if code != exitUsage {
			t.Errorf("%s = %d, want the usage exit code %d: %s", tc.name, code, exitUsage, stderr)
		}
		if !strings.Contains(stderr, tc.want) {
			t.Errorf("%s stderr = %q, want it to hold %q", tc.name, stderr, tc.want)
		}
	}
	if got := len(state.state().steered); got != 0 {
		t.Errorf("the daemon saw %d steering messages, want none", got)
	}
}

// TestPRTrainAndSessionSubcommandsNameWhatTheyNeed pins the usage errors of the
// two new command groups, so a bare command tells the user what it serves.
func TestPRTrainAndSessionSubcommandsNameWhatTheyNeed(t *testing.T) {
	address, _ := startPRTrainGateway(t)

	cases := []struct {
		args []string
		want string
	}{
		{[]string{"pr"}, "pr needs a subcommand: train"},
		{[]string{"pr", "train"}, "pr train needs a subcommand: status, enqueue, cancel or policy"},
		{[]string{"pr", "train", "policy"}, "pr train policy needs a subcommand: get or set"},
		{[]string{"pr", "merge"}, "unknown pr subcommand"},
		{[]string{"pr", "train", "land"}, "unknown pr train subcommand"},
		{[]string{"pr", "train", "policy", "reset"}, "unknown pr train policy subcommand"},
		{[]string{"session"}, "session needs a subcommand: steer"},
		{[]string{"session", "cancel"}, "unknown session subcommand"},
	}
	for _, tc := range cases {
		code, _, stderr := runPRTrainModule(t, address, tc.args...)
		if code != exitUsage {
			t.Errorf("hc %s = %d, want the usage exit code %d", strings.Join(tc.args, " "), code, exitUsage)
		}
		if !strings.Contains(stderr, tc.want) {
			t.Errorf("hc %s stderr = %q, want it to hold %q", strings.Join(tc.args, " "), stderr, tc.want)
		}
	}
}

// TestPRTrainStatusPrintsAnEmptyTrain pins that a train that holds nothing still
// prints a filled summary instead of an empty document.
func TestPRTrainStatusPrintsAnEmptyTrain(t *testing.T) {
	address, state := startPRTrainGateway(t)
	empty := defaultPRTrainSnapshot()
	empty.Items = nil
	state.seedSnapshot(empty)

	code, stdout, stderr := runPRTrainModule(t, address, "pr", "train", "status")
	if code != exitOK {
		t.Fatalf("pr train status = %d, want 0: %s", code, stderr)
	}
	if !strings.Contains(stdout, prTrainSummaryLine("items", "none")) {
		t.Errorf("pr train status stdout = %q, want it to say the train holds nothing", stdout)
	}
	if strings.Contains(stdout, "pull requests") {
		t.Errorf("pr train status stdout = %q, want no list of pull requests", stdout)
	}
}

// TestPRTrainPolicySetZeroAndEmptyKeepStoredValues verifies that passing 0 or an
// empty string for merge-train policy flags keeps the previously stored values
// instead of silently overwriting them with system defaults.
func TestPRTrainPolicySetZeroAndEmptyKeepStoredValues(t *testing.T) {
	address, state := startPRTrainGateway(t)
	deleteAfter := false
	state.mu.Lock()
	state.view.Policy = protocol.MergeTrainPolicy{
		MaxBatchSize:           3,
		MergeMethod:            protocol.MergeMethodRebase,
		DeleteBranchAfterMerge: &deleteAfter,
		RebaseTimeoutSeconds:   180,
	}
	state.mu.Unlock()

	code, stdout, stderr := runPRTrainModule(t, address,
		"pr", "train", "policy", "set",
		"--batch-size", "0",
		"--merge-method", "",
		"--rebase-timeout-seconds", "0",
		"--json",
	)
	if code != exitOK {
		t.Fatalf("pr train policy set with keep-stored values = %d, want 0: %s", code, stderr)
	}
	var view client.PRTrainPolicyView
	if err := json.Unmarshal([]byte(stdout), &view); err != nil {
		t.Fatalf("unmarshal policy view: %v\nstdout: %s", err, stdout)
	}
	if view.Policy.MaxBatchSize != 3 {
		t.Errorf("MaxBatchSize = %d, want stored 3", view.Policy.MaxBatchSize)
	}
	if view.Policy.MergeMethod != protocol.MergeMethodRebase {
		t.Errorf("MergeMethod = %q, want stored %q", view.Policy.MergeMethod, protocol.MergeMethodRebase)
	}
	if view.Policy.RebaseTimeoutSeconds != 180 {
		t.Errorf("RebaseTimeoutSeconds = %d, want stored 180", view.Policy.RebaseTimeoutSeconds)
	}
	if view.Policy.DeleteBranchAfterMergeEnabled() {
		t.Errorf("DeleteBranchAfterMerge = true, want stored false")
	}
}

// errTestDaemon is the failure a stand-in daemon reports when a test drives the
// error path of the CLI.
type errTestDaemon string

// Error implements error.
func (e errTestDaemon) Error() string { return string(e) }
