package client

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// mergeTrainTestSnapshot is the train a stand-in daemon reports when a test
// seeds no other one: one pull request waiting in the queue and one that landed.
func mergeTrainTestSnapshot() protocol.MergeTrainSnapshot {
	started := testTime.Add(-2 * time.Minute)
	finished := testTime.Add(-time.Minute)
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
				Author:            "someone",
				WorkID:            "work-1",
				State:             protocol.MergeTrainStateQueued,
				EnqueuedAt:        testTime,
			},
			{
				PullRequestNumber: 9,
				HeadSHA:           "def456",
				BranchName:        "feat/older",
				State:             protocol.MergeTrainStateMerged,
				EnqueuedAt:        testTime.Add(-10 * time.Minute),
				StartedAt:         &started,
				FinishedAt:        &finished,
				MergeCommitSHA:    "999aaa",
			},
		},
		UpdatedAt: testTime,
	}
}

// mergeTrainFixture serves the five merge train methods on the gateway of the
// client tests and records what every call carried, so a test asserts both the
// wire shape and the normalization the SDK applies.
type mergeTrainFixture struct {
	mu       sync.Mutex
	seen     map[string]json.RawMessage
	calls    map[string]int
	snapshot protocol.MergeTrainSnapshot
	view     PRTrainPolicyView
}

// newMergeTrainFixture registers the merge train methods of a stand-in daemon.
func newMergeTrainFixture(t *testing.T, ts *testServer) *mergeTrainFixture {
	t.Helper()
	f := &mergeTrainFixture{
		seen:     map[string]json.RawMessage{},
		calls:    map[string]int{},
		snapshot: mergeTrainTestSnapshot(),
		view:     DefaultPRTrainPolicyView(),
	}
	handlers := map[string]func(context.Context, json.RawMessage) (any, error){
		MethodPRTrainStatus:    f.status,
		MethodPRTrainEnqueue:   f.enqueue,
		MethodPRTrainCancel:    f.cancel,
		MethodPRTrainPolicyGet: f.policyGet,
		MethodPRTrainPolicySet: f.policySet,
	}
	for method, handler := range handlers {
		if err := ts.server.RegisterMethod(method, handler); err != nil {
			t.Fatalf("RegisterMethod(%s) error = %v", method, err)
		}
	}
	return f
}

// record stores the parameter payload of one call under its method name.
func (f *mergeTrainFixture) record(method string, params json.RawMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[method]++
	f.seen[method] = append(json.RawMessage(nil), params...)
}

// calls reports how often one method ran.
func (f *mergeTrainFixture) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[method]
}

// params returns the parameter payload one method received.
func (f *mergeTrainFixture) params(method string) json.RawMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seen[method]
}

// status answers pr.train.status.
func (f *mergeTrainFixture) status(_ context.Context, params json.RawMessage) (any, error) {
	f.record(MethodPRTrainStatus, params)
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snapshot, nil
}

// enqueue answers pr.train.enqueue by adding the named pull requests to the
// queue of the stand-in train.
func (f *mergeTrainFixture) enqueue(_ context.Context, params json.RawMessage) (any, error) {
	f.record(MethodPRTrainEnqueue, params)
	var request PRTrainEnqueueRequest
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, item := range request.PullRequests {
		f.snapshot.Items = append(f.snapshot.Items, protocol.MergeTrainItem{
			PullRequestNumber: item.PullRequestNumber,
			HeadSHA:           item.HeadSHA,
			BranchName:        item.BranchName,
			Title:             item.Title,
			Author:            item.Author,
			WorkID:            item.WorkID,
			State:             protocol.MergeTrainStateQueued,
			EnqueuedAt:        testTime,
		})
	}
	if request.Policy != nil {
		f.snapshot.Policy = request.Policy.Normalize()
	}
	return f.snapshot, nil
}

// cancel answers pr.train.cancel by withdrawing the named pull request.
func (f *mergeTrainFixture) cancel(_ context.Context, params json.RawMessage) (any, error) {
	f.record(MethodPRTrainCancel, params)
	var request PRTrainCancelRequest
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	kept := make([]protocol.MergeTrainItem, 0, len(f.snapshot.Items))
	for _, item := range f.snapshot.Items {
		if item.PullRequestNumber == request.PullRequestNumber {
			continue
		}
		kept = append(kept, item)
	}
	f.snapshot.Items = kept
	return f.snapshot, nil
}

// policyGet answers pr.train.policy.get.
func (f *mergeTrainFixture) policyGet(_ context.Context, params json.RawMessage) (any, error) {
	f.record(MethodPRTrainPolicyGet, params)
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.view, nil
}

// policySet answers pr.train.policy.set the way the daemon does: the policy is
// normalized before it is stored and the stored policy is the answer.
func (f *mergeTrainFixture) policySet(_ context.Context, params json.RawMessage) (any, error) {
	f.record(MethodPRTrainPolicySet, params)
	var policy protocol.MergeTrainPolicy
	if err := json.Unmarshal(params, &policy); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.view.Policy = policy.Normalize()
	return f.view, nil
}

// TestPRTrainContractConstants pins the wire strings of the merge train control
// plane and the two groups they are split into, so a rename fails here instead
// of on a phone.
func TestPRTrainContractConstants(t *testing.T) {
	methods := map[string]string{
		MethodPRTrainEnqueue:   "pr.train.enqueue",
		MethodPRTrainStatus:    "pr.train.status",
		MethodPRTrainCancel:    "pr.train.cancel",
		MethodPRTrainPolicyGet: "pr.train.policy.get",
		MethodPRTrainPolicySet: "pr.train.policy.set",
	}
	for got, want := range methods {
		if got != want {
			t.Errorf("merge train method = %q, want %q", got, want)
		}
	}
	if EventPRTrainUpdated != "pr.train.updated" {
		t.Errorf("EventPRTrainUpdated = %q, want %q", EventPRTrainUpdated, "pr.train.updated")
	}
	readOnly := MergeTrainReadOnlyMethods()
	if len(readOnly) != 2 || readOnly[0] != MethodPRTrainStatus || readOnly[1] != MethodPRTrainPolicyGet {
		t.Errorf("MergeTrainReadOnlyMethods() = %v, want the status and the policy read", readOnly)
	}
	privileged := MergeTrainPrivilegedMethods()
	if len(privileged) != 3 {
		t.Fatalf("MergeTrainPrivilegedMethods() = %v, want the three writes", privileged)
	}
	for _, method := range []string{MethodPRTrainEnqueue, MethodPRTrainCancel, MethodPRTrainPolicySet} {
		if !containsString(privileged, method) {
			t.Errorf("MergeTrainPrivilegedMethods() = missing %q", method)
		}
	}
	for _, method := range privileged {
		if containsString(readOnly, method) {
			t.Errorf("method %q is named both read-only and privileged", method)
		}
	}
}

// containsString reports whether values holds want.
func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// TestPRTrainStatusReadsTheQueueOfTheTrain proves the read returns the queue the
// daemon holds with its policy resolved, so a caller never fills an unset field
// itself.
func TestPRTrainStatusReadsTheQueueOfTheTrain(t *testing.T) {
	ts := newTestServer(t)
	fixture := newMergeTrainFixture(t, ts)
	api := newLoopbackClient(t, ts.server.Handler())

	snapshot, err := api.PRTrainStatus(context.Background(), PRTrainStatusParams{
		TrainID:    "  train-main  ",
		BaseBranch: "  main  ",
	})
	if err != nil {
		t.Fatalf("PRTrainStatus() error = %v", err)
	}
	if snapshot.TrainID != "train-main" || snapshot.BaseBranch != "main" {
		t.Errorf("PRTrainStatus() = %+v, want the train of main", snapshot)
	}
	if len(snapshot.Items) != 2 {
		t.Fatalf("PRTrainStatus() items = %d, want the queued and the merged pull request", len(snapshot.Items))
	}
	if snapshot.Items[0].PullRequestNumber != 12 || snapshot.Items[0].State != protocol.MergeTrainStateQueued {
		t.Errorf("items[0] = %+v, want the queued pull request 12", snapshot.Items[0])
	}
	if snapshot.Items[1].State != protocol.MergeTrainStateMerged || snapshot.Items[1].MergeCommitSHA != "999aaa" {
		t.Errorf("items[1] = %+v, want the merged pull request 9", snapshot.Items[1])
	}
	if !snapshot.Policy.DeleteBranchAfterMergeEnabled() {
		t.Error("the policy of the snapshot = deleted branch off, want the default on")
	}
	if snapshot.Policy.RebaseTimeoutSeconds != 300 {
		t.Errorf("rebase timeout = %d, want the served 300", snapshot.Policy.RebaseTimeoutSeconds)
	}

	var sent PRTrainStatusParams
	if err := json.Unmarshal(fixture.params(MethodPRTrainStatus), &sent); err != nil {
		t.Fatalf("decode the status params error = %v", err)
	}
	if sent.TrainID != "train-main" || sent.BaseBranch != "main" {
		t.Errorf("status params = %+v, want the trimmed identifiers", sent)
	}
}

// TestPRTrainEnqueueSendsTheNormalizedRequest proves what the SDK puts on the
// wire when a caller asks the train to land pull requests, including the policy
// that travels along with them.
func TestPRTrainEnqueueSendsTheNormalizedRequest(t *testing.T) {
	ts := newTestServer(t)
	fixture := newMergeTrainFixture(t, ts)
	api := newLoopbackClient(t, ts.server.Handler())

	policy := protocol.MergeTrainPolicy{MaxBatchSize: 3, MergeMethod: protocol.MergeMethodRebase}
	snapshot, err := api.PRTrainEnqueue(context.Background(), PRTrainEnqueueRequest{
		BaseBranch: "  main  ",
		PullRequests: []PRTrainEnqueueItem{
			{PullRequestNumber: 21, BranchName: "  feat/one  ", Title: "  Land one  "},
			{PullRequestNumber: 22, HeadSHA: "abc123", BranchName: "feat/two", WorkID: "work-2"},
		},
		Policy: &policy,
	})
	if err != nil {
		t.Fatalf("PRTrainEnqueue() error = %v", err)
	}
	queued := 0
	for _, item := range snapshot.Items {
		if item.PullRequestNumber == 21 || item.PullRequestNumber == 22 {
			queued++
		}
	}
	if queued != 2 {
		t.Errorf("PRTrainEnqueue() items = %+v, want both pull requests on the train", snapshot.Items)
	}
	if snapshot.Policy.MaxBatchSize != 3 || snapshot.Policy.MergeMethod != protocol.MergeMethodRebase {
		t.Errorf("policy = %+v, want the served batch of 3 landed by rebase", snapshot.Policy)
	}

	var sent PRTrainEnqueueRequest
	if err := json.Unmarshal(fixture.params(MethodPRTrainEnqueue), &sent); err != nil {
		t.Fatalf("decode the enqueue params error = %v", err)
	}
	if sent.BaseBranch != "main" {
		t.Errorf("baseBranch = %q, want the trimmed main", sent.BaseBranch)
	}
	if len(sent.PullRequests) != 2 {
		t.Fatalf("pullRequests = %d, want two", len(sent.PullRequests))
	}
	if sent.PullRequests[0].PullRequestNumber != 21 || sent.PullRequests[0].BranchName != "feat/one" ||
		sent.PullRequests[0].Title != "Land one" {
		t.Errorf("pullRequests[0] = %+v, want the trimmed pull request 21", sent.PullRequests[0])
	}
	if sent.Policy == nil {
		t.Fatal("policy = nil, want the policy that travelled with the enqueue")
	}
	if sent.Policy.RebaseTimeoutSeconds != protocol.DefaultRebaseTimeoutSeconds {
		t.Errorf("policy rebase timeout = %d, want the default %d",
			sent.Policy.RebaseTimeoutSeconds, protocol.DefaultRebaseTimeoutSeconds)
	}
}

// TestPRTrainEnqueueRefusesAnInvalidRequestBeforeItLeavesTheClient proves the
// SDK refuses an enqueue the daemon would refuse, so nothing is sent.
func TestPRTrainEnqueueRefusesAnInvalidRequestBeforeItLeavesTheClient(t *testing.T) {
	ts := newTestServer(t)
	fixture := newMergeTrainFixture(t, ts)
	api := newLoopbackClient(t, ts.server.Handler())

	unknownMethod := protocol.MergeTrainPolicy{MergeMethod: protocol.MergeMethod("fast-forward")}
	cases := []struct {
		name    string
		request PRTrainEnqueueRequest
	}{
		{"without a pull request", PRTrainEnqueueRequest{BaseBranch: "main"}},
		{"with a number that is not positive", PRTrainEnqueueRequest{
			PullRequests: []PRTrainEnqueueItem{{PullRequestNumber: 0}},
		}},
		{"with one pull request twice", PRTrainEnqueueRequest{
			PullRequests: []PRTrainEnqueueItem{{PullRequestNumber: 12}, {PullRequestNumber: 12}},
		}},
		{"with a policy the protocol refuses", PRTrainEnqueueRequest{
			PullRequests: []PRTrainEnqueueItem{{PullRequestNumber: 12}},
			Policy:       &unknownMethod,
		}},
	}
	for _, tc := range cases {
		if _, err := api.PRTrainEnqueue(context.Background(), tc.request); err == nil {
			t.Errorf("PRTrainEnqueue(%s) = nil error, want a validation error", tc.name)
		} else if !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("PRTrainEnqueue(%s) error = %v, want ErrInvalidConfig", tc.name, err)
		}
	}
	if got := fixture.count(MethodPRTrainEnqueue); got != 0 {
		t.Errorf("the daemon was called %d times, want none", got)
	}
}

// TestPRTrainCancelWithdrawsOnePullRequest proves the cancel request names the
// pull request it withdraws and that the train answers without it.
func TestPRTrainCancelWithdrawsOnePullRequest(t *testing.T) {
	ts := newTestServer(t)
	fixture := newMergeTrainFixture(t, ts)
	api := newLoopbackClient(t, ts.server.Handler())

	snapshot, err := api.PRTrainCancel(context.Background(), PRTrainCancelRequest{
		TrainID:           "train-main",
		PullRequestNumber: 12,
		Reason:            "  the change moved to another branch  ",
	})
	if err != nil {
		t.Fatalf("PRTrainCancel() error = %v", err)
	}
	for _, item := range snapshot.Items {
		if item.PullRequestNumber == 12 {
			t.Errorf("PRTrainCancel() = %+v, want pull request 12 withdrawn", snapshot.Items)
		}
	}
	var sent PRTrainCancelRequest
	if err := json.Unmarshal(fixture.params(MethodPRTrainCancel), &sent); err != nil {
		t.Fatalf("decode the cancel params error = %v", err)
	}
	if sent.PullRequestNumber != 12 || sent.TrainID != "train-main" {
		t.Errorf("cancel params = %+v, want pull request 12 of train-main", sent)
	}
	if sent.Reason != "  the change moved to another branch  " {
		t.Errorf("reason = %q, want the explanation exactly as written", sent.Reason)
	}

	if _, err := api.PRTrainCancel(context.Background(), PRTrainCancelRequest{}); err == nil {
		t.Error("PRTrainCancel() without a pull request = nil, want a validation error")
	} else if !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("PRTrainCancel() error = %v, want ErrInvalidConfig", err)
	}
	if got := fixture.count(MethodPRTrainCancel); got != 1 {
		t.Errorf("the daemon was called %d times, want the one valid cancel", got)
	}
}

// TestPRTrainPolicyGetAndSetCarryThePolicyAndItsBounds proves the read fills the
// bounds a daemon left unset and the write normalizes and validates the policy
// before it reaches the daemon.
func TestPRTrainPolicyGetAndSetCarryThePolicyAndItsBounds(t *testing.T) {
	ts := newTestServer(t)
	fixture := newMergeTrainFixture(t, ts)
	api := newLoopbackClient(t, ts.server.Handler())

	view, err := api.PRTrainPolicyGet(context.Background())
	if err != nil {
		t.Fatalf("PRTrainPolicyGet() error = %v", err)
	}
	if view.Policy.MaxBatchSize != protocol.DefaultMergeTrainMaxBatchSize ||
		view.Policy.MergeMethod != protocol.DefaultMergeMethod ||
		view.Policy.RebaseTimeoutSeconds != protocol.DefaultRebaseTimeoutSeconds {
		t.Errorf("policy = %+v, want the defaults of the protocol package", view.Policy)
	}
	if view.Limits.MinBatchSize != protocol.MinMergeTrainMaxBatchSize ||
		view.Limits.MaxBatchSize != protocol.MaxMergeTrainMaxBatchSize {
		t.Errorf("limits = %+v, want the batch bounds of the protocol package", view.Limits)
	}
	if len(view.Limits.MergeMethods) != len(protocol.MergeMethodValues()) {
		t.Errorf("merge methods = %v, want every defined method", view.Limits.MergeMethods)
	}

	stored, err := api.PRTrainPolicySet(context.Background(), protocol.MergeTrainPolicy{
		MaxBatchSize:         8,
		MergeMethod:          protocol.MergeMethodMerge,
		RebaseTimeoutSeconds: 120,
	})
	if err != nil {
		t.Fatalf("PRTrainPolicySet() error = %v", err)
	}
	if stored.Policy.MaxBatchSize != 8 || stored.Policy.MergeMethod != protocol.MergeMethodMerge ||
		stored.Policy.RebaseTimeoutSeconds != 120 {
		t.Errorf("stored policy = %+v, want the batch of 8 landed by merge", stored.Policy)
	}
	if !stored.Policy.DeleteBranchAfterMergeEnabled() {
		t.Error("the stored policy = deleted branch off, want the default on")
	}

	var sent protocol.MergeTrainPolicy
	if err := json.Unmarshal(fixture.params(MethodPRTrainPolicySet), &sent); err != nil {
		t.Fatalf("decode the policy params error = %v", err)
	}
	if sent.MaxBatchSize != 8 || sent.MergeMethod != protocol.MergeMethodMerge {
		t.Errorf("policy params = %+v, want the policy as written", sent)
	}
	if sent.DeleteBranchAfterMerge == nil || !*sent.DeleteBranchAfterMerge {
		t.Errorf("policy params deleteBranchAfterMerge = %v, want the resolved default", sent.DeleteBranchAfterMerge)
	}

	if _, err := api.PRTrainPolicySet(context.Background(), protocol.MergeTrainPolicy{
		MergeMethod: protocol.MergeMethod("fast-forward"),
	}); err == nil {
		t.Error("PRTrainPolicySet() with an unknown merge method = nil, want a validation error")
	} else if !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("PRTrainPolicySet() error = %v, want ErrInvalidConfig", err)
	}
	if got := fixture.count(MethodPRTrainPolicySet); got != 1 {
		t.Errorf("the daemon was called %d times, want the one valid write", got)
	}
}

// TestPRTrainRequestHelpersLeaveUserContentAlone pins that normalizing a request
// trims the identifiers it owns and keeps the text of the user exactly as it was
// written, which is what makes an error message readable in a review.
func TestPRTrainRequestHelpersLeaveUserContentAlone(t *testing.T) {
	cancel := PRTrainCancelRequest{TrainID: " train-main ", BaseBranch: " main ", PullRequestNumber: 7, Reason: " needs a rebase "}
	normalized := cancel.Normalize()
	if normalized.TrainID != "train-main" || normalized.BaseBranch != "main" {
		t.Errorf("Normalize() = %+v, want the trimmed identifiers", normalized)
	}
	if normalized.Reason != cancel.Reason {
		t.Errorf("Normalize() reason = %q, want %q untouched", normalized.Reason, cancel.Reason)
	}
	if err := cancel.Validate(); err != nil {
		t.Errorf("Validate() error = %v, want nil", err)
	}

	request := PRTrainEnqueueRequest{
		BaseBranch:   " main ",
		PullRequests: []PRTrainEnqueueItem{{PullRequestNumber: 7, BranchName: " feat/seven "}},
	}
	prepared := request.Normalize()
	if prepared.BaseBranch != "main" || prepared.PullRequests[0].BranchName != "feat/seven" {
		t.Errorf("Normalize() = %+v, want the trimmed identifiers", prepared)
	}
	if request.PullRequests[0].BranchName != " feat/seven " {
		t.Errorf("Normalize() changed the receiver: %+v", request)
	}
	if err := prepared.Validate(); err != nil {
		t.Errorf("Validate() error = %v, want nil", err)
	}
	if err := (PRTrainEnqueueRequest{PullRequests: []PRTrainEnqueueItem{{PullRequestNumber: 7}}}).Validate(); err != nil {
		t.Errorf("Validate() error = %v, want nil", err)
	}
	if err := (PRTrainEnqueueRequest{}).Validate(); err == nil ||
		!strings.Contains(err.Error(), "at least one pull request") {
		t.Errorf("Validate() error = %v, want it to name the missing pull request", err)
	}
}
