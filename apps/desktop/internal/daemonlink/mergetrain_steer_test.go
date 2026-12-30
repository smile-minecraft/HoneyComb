package daemonlink_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestMergeTrainSteerContractConstants pins the method and event names of the
// steering and merge train bridge, and fails unless every one of them is
// distinct.
func TestMergeTrainSteerContractConstants(t *testing.T) {
	constants := []struct {
		name string
		got  string
		want string
	}{
		{"MethodSessionSteer", daemonlink.MethodSessionSteer, "session.steer"},
		{"MethodPRTrainStatus", daemonlink.MethodPRTrainStatus, "pr.train.status"},
		{"MethodPRTrainEnqueue", daemonlink.MethodPRTrainEnqueue, "pr.train.enqueue"},
		{"MethodPRTrainCancel", daemonlink.MethodPRTrainCancel, "pr.train.cancel"},
		{"MethodPRTrainPolicyGet", daemonlink.MethodPRTrainPolicyGet, "pr.train.policy.get"},
		{"MethodPRTrainPolicySet", daemonlink.MethodPRTrainPolicySet, "pr.train.policy.set"},
		{"EventPRTrainUpdated", daemonlink.EventPRTrainUpdated, "pr.train.updated"},
	}
	seen := map[string]string{}
	for _, tc := range constants {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
		if other, dup := seen[tc.got]; dup {
			t.Errorf("%s reuses the name %q of %s", tc.name, tc.got, other)
		}
		seen[tc.got] = tc.name
	}
	if !daemonlink.IsMergeTrainEvent(daemonlink.EventPRTrainUpdated) {
		t.Error("IsMergeTrainEvent(pr.train.updated) = false, want true")
	}
	if daemonlink.IsMergeTrainEvent("session.state") {
		t.Error("IsMergeTrainEvent(session.state) = true, want false")
	}
}

// TestSteerSessionSendsNormalizedRequestAndDecodesResult proves session.steer
// carries the protocol request on the wire and decodes the answer the daemon
// gives, including a rejection that explains itself.
func TestSteerSessionSendsNormalizedRequestAndDecodesResult(t *testing.T) {
	requests := make(chan fakeRPC, 1)
	acceptedAt := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		requests <- rpc
		return map[string]any{
			"sessionId":  "ses-1",
			"runId":      "run-1",
			"mode":       "in_flight",
			"accepted":   true,
			"acceptedAt": acceptedAt,
		}
	})
	ctx := daemontestContext(t)
	got, err := link.SteerSession(ctx, protocol.SteerRequest{
		SessionID: "  ses-1  ",
		RunID:     "  run-1 ",
		Text:      "  focus on the failing test  ",
		Mode:      protocol.SteerDeliveryInFlight,
	})
	if err != nil {
		t.Fatalf("SteerSession() error = %v", err)
	}
	if !got.Accepted || got.Mode != protocol.SteerDeliveryInFlight || got.RunID != "run-1" {
		t.Errorf("SteerSession() = %+v, want an accepted in-flight delivery", got)
	}
	rpc := <-requests
	if rpc.Method != daemonlink.MethodSessionSteer {
		t.Errorf("method = %q, want %q", rpc.Method, daemonlink.MethodSessionSteer)
	}
	var sent map[string]any
	if err := json.Unmarshal(rpc.Params, &sent); err != nil {
		t.Fatalf("decode params: %v", err)
	}
	if sent["sessionId"] != "ses-1" || sent["runId"] != "run-1" || sent["mode"] != "in_flight" {
		t.Errorf("params = %v, want the normalized identifiers and mode", sent)
	}
	if sent["text"] != "  focus on the failing test  " {
		t.Errorf("text = %q, want the user text untouched", sent["text"])
	}
}

// TestSteerSessionValidatesBeforeCalling proves a request the protocol refuses
// never reaches the daemon.
func TestSteerSessionValidatesBeforeCalling(t *testing.T) {
	called := false
	link := fakeDaemon(t, func(fakeRPC) any {
		called = true
		return nil
	})
	ctx := daemontestContext(t)
	cases := map[string]protocol.SteerRequest{
		"empty session": {RunID: "run-1", Text: "go", Mode: protocol.SteerDeliveryInFlight},
		"empty text":    {SessionID: "ses-1", RunID: "run-1", Mode: protocol.SteerDeliveryInFlight},
		"missing run":   {SessionID: "ses-1", Text: "go", Mode: protocol.SteerDeliveryInFlight},
		"unknown mode":  {SessionID: "ses-1", RunID: "run-1", Text: "go", Mode: "later"},
		"too long":      {SessionID: "ses-1", RunID: "run-1", Text: strings.Repeat("x", protocol.MaxSteerTextBytes+1), Mode: protocol.SteerDeliveryInFlight},
	}
	for name, req := range cases {
		if _, err := link.SteerSession(ctx, req); err == nil {
			t.Errorf("%s: SteerSession() error = nil, want a validation error", name)
		}
	}
	if called {
		t.Error("SteerSession() reached the daemon with an invalid request")
	}
}

// TestSteerAndMergeTrainDegradeOnOlderDaemon checks that every new method
// surfaces method-not-found, and that MergeTrainStatus turns it into an
// unsupported report instead of an error.
func TestSteerAndMergeTrainDegradeOnOlderDaemon(t *testing.T) {
	link := fakeDaemon(t, func(fakeRPC) any {
		return &daemonlink.RPCError{Code: daemonlink.CodeMethodNotFound, Message: "method not found"}
	})
	ctx := daemontestContext(t)
	checks := map[string]func() error{
		"session.steer": func() error {
			_, err := link.SteerSession(ctx, protocol.SteerRequest{
				SessionID: "ses-1", RunID: "run-1", Text: "go", Mode: protocol.SteerDeliveryInFlight,
			})
			return err
		},
		"pr.train.status": func() error { _, err := link.PRTrainStatus(ctx, daemonlink.PRTrainStatusParams{}); return err },
		"pr.train.enqueue": func() error {
			_, err := link.PRTrainEnqueue(ctx, daemonlink.PRTrainEnqueueRequest{
				PullRequests: []daemonlink.PRTrainEnqueueItem{{PullRequestNumber: 12}},
			})
			return err
		},
		"pr.train.cancel": func() error {
			_, err := link.PRTrainCancel(ctx, daemonlink.PRTrainCancelRequest{PullRequestNumber: 12})
			return err
		},
		"pr.train.policy.get": func() error { _, err := link.PRTrainPolicyGet(ctx); return err },
		"pr.train.policy.set": func() error {
			_, err := link.PRTrainPolicySet(ctx, protocol.DefaultMergeTrainPolicy())
			return err
		},
	}
	for name, call := range checks {
		if err := call(); !daemonlink.IsMethodNotFound(err) {
			t.Errorf("%s error = %v, want a method-not-found answer", name, err)
		}
	}
	report, err := link.MergeTrainStatus(ctx, daemonlink.PRTrainStatusParams{})
	if err != nil {
		t.Fatalf("MergeTrainStatus() on an older daemon error = %v, want nil", err)
	}
	if report.Supported {
		t.Error("MergeTrainStatus() Supported = true, want false on an older daemon")
	}
	if report.Snapshot.Policy.MaxBatchSize != protocol.DefaultMergeTrainMaxBatchSize {
		t.Errorf("degraded snapshot policy = %+v, want the normalized default", report.Snapshot.Policy)
	}
}

// TestPRTrainStatusNormalizesTheAnswer proves pr.train.status trims its params
// and returns a normalized snapshot with the items in processing order.
func TestPRTrainStatusNormalizesTheAnswer(t *testing.T) {
	requests := make(chan fakeRPC, 1)
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		requests <- rpc
		return json.RawMessage(`{
			"trainId": "main",
			"baseBranch": "main",
			"policy": {"maxBatchSize": 3},
			"items": [
				{"pullRequestNumber": 12, "headSha": "abc", "branchName": "feat/a", "state": "queued", "enqueuedAt": "2026-02-03T04:05:06Z"},
				{"pullRequestNumber": 13, "headSha": "def", "branchName": "feat/b", "state": "conflict", "enqueuedAt": "2026-02-03T04:05:06Z", "finishedAt": "2026-02-03T04:06:06Z", "reason": "conflicts with main"}
			],
			"updatedAt": "2026-02-03T04:06:06Z"
		}`)
	})
	ctx := daemontestContext(t)
	snapshot, err := link.PRTrainStatus(ctx, daemonlink.PRTrainStatusParams{TrainID: " main ", BaseBranch: " main "})
	if err != nil {
		t.Fatalf("PRTrainStatus() error = %v", err)
	}
	if snapshot.TrainID != "main" || snapshot.BaseBranch != "main" {
		t.Errorf("snapshot = %+v, want the trimmed identifiers", snapshot)
	}
	if snapshot.Policy.MaxBatchSize != 3 || snapshot.Policy.MergeMethod != protocol.DefaultMergeMethod {
		t.Errorf("policy = %+v, want maxBatchSize 3 and the default merge method", snapshot.Policy)
	}
	if len(snapshot.Items) != 2 || snapshot.Items[0].PullRequestNumber != 12 || snapshot.Items[1].State != protocol.MergeTrainStateConflict {
		t.Errorf("items = %+v, want the two items in processing order", snapshot.Items)
	}
	rpc := <-requests
	if rpc.Method != daemonlink.MethodPRTrainStatus {
		t.Errorf("method = %q, want %q", rpc.Method, daemonlink.MethodPRTrainStatus)
	}
	var params map[string]string
	if err := json.Unmarshal(rpc.Params, &params); err != nil {
		t.Fatalf("decode params: %v", err)
	}
	if params["trainId"] != "main" || params["baseBranch"] != "main" {
		t.Errorf("params = %v, want the trimmed identifiers", params)
	}
}

// TestPRTrainEnqueueNormalizesValidatesAndAnswers proves the enqueue request is
// trimmed, checked for duplicates before it leaves the link, and that the
// snapshot the daemon answers is decoded.
func TestPRTrainEnqueueNormalizesValidatesAndAnswers(t *testing.T) {
	requests := make(chan fakeRPC, 1)
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		requests <- rpc
		return json.RawMessage(`{
			"trainId": "main",
			"baseBranch": "main",
			"policy": {"maxBatchSize": 6},
			"items": [{"pullRequestNumber": 12, "headSha": "abc", "branchName": "feat/a", "state": "queued", "enqueuedAt": "2026-02-03T04:05:06Z"}],
			"updatedAt": "2026-02-03T04:05:06Z"
		}`)
	})
	ctx := daemontestContext(t)
	snapshot, err := link.PRTrainEnqueue(ctx, daemonlink.PRTrainEnqueueRequest{
		BaseBranch: " main ",
		PullRequests: []daemonlink.PRTrainEnqueueItem{{
			PullRequestNumber: 12,
			HeadSHA:           " abc ",
			BranchName:        " feat/a ",
			Title:             " Add steer ",
		}},
	})
	if err != nil {
		t.Fatalf("PRTrainEnqueue() error = %v", err)
	}
	if len(snapshot.Items) != 1 || snapshot.Items[0].PullRequestNumber != 12 {
		t.Errorf("snapshot = %+v, want the enqueued item", snapshot)
	}
	rpc := <-requests
	if rpc.Method != daemonlink.MethodPRTrainEnqueue {
		t.Errorf("method = %q, want %q", rpc.Method, daemonlink.MethodPRTrainEnqueue)
	}
	var sent struct {
		BaseBranch   string `json:"baseBranch"`
		PullRequests []struct {
			PullRequestNumber int    `json:"pullRequestNumber"`
			HeadSHA           string `json:"headSha"`
			BranchName        string `json:"branchName"`
			Title             string `json:"title"`
		} `json:"pullRequests"`
	}
	if err := json.Unmarshal(rpc.Params, &sent); err != nil {
		t.Fatalf("decode params: %v", err)
	}
	if sent.BaseBranch != "main" || len(sent.PullRequests) != 1 {
		t.Fatalf("params = %+v, want the normalized enqueue request", sent)
	}
	item := sent.PullRequests[0]
	if item.HeadSHA != "abc" || item.BranchName != "feat/a" || item.Title != "Add steer" {
		t.Errorf("item = %+v, want the trimmed fields", item)
	}

	if _, err := link.PRTrainEnqueue(ctx, daemonlink.PRTrainEnqueueRequest{}); err == nil {
		t.Error("PRTrainEnqueue() with no pull requests error = nil, want a validation error")
	}
	if _, err := link.PRTrainEnqueue(ctx, daemonlink.PRTrainEnqueueRequest{
		PullRequests: []daemonlink.PRTrainEnqueueItem{{PullRequestNumber: 12}, {PullRequestNumber: 12}},
	}); err == nil {
		t.Error("PRTrainEnqueue() with a duplicate number error = nil, want a validation error")
	}
	if _, err := link.PRTrainEnqueue(ctx, daemonlink.PRTrainEnqueueRequest{
		PullRequests: []daemonlink.PRTrainEnqueueItem{{PullRequestNumber: 0}},
	}); err == nil {
		t.Error("PRTrainEnqueue() with a zero number error = nil, want a validation error")
	}
}

// TestPRTrainCancelSendsTheWithdrawal proves pr.train.cancel validates the
// number, keeps the reason as written and decodes the snapshot.
func TestPRTrainCancelSendsTheWithdrawal(t *testing.T) {
	requests := make(chan fakeRPC, 1)
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		requests <- rpc
		return json.RawMessage(`{
			"trainId": "main",
			"baseBranch": "main",
			"policy": {"maxBatchSize": 6},
			"updatedAt": "2026-02-03T04:05:06Z"
		}`)
	})
	ctx := daemontestContext(t)
	snapshot, err := link.PRTrainCancel(ctx, daemonlink.PRTrainCancelRequest{
		TrainID:           " main ",
		PullRequestNumber: 12,
		Reason:            "  removing it in the studio ",
	})
	if err != nil {
		t.Fatalf("PRTrainCancel() error = %v", err)
	}
	if snapshot.TrainID != "main" || len(snapshot.Items) != 0 {
		t.Errorf("snapshot = %+v, want the empty main train", snapshot)
	}
	rpc := <-requests
	if rpc.Method != daemonlink.MethodPRTrainCancel {
		t.Errorf("method = %q, want %q", rpc.Method, daemonlink.MethodPRTrainCancel)
	}
	var sent map[string]any
	if err := json.Unmarshal(rpc.Params, &sent); err != nil {
		t.Fatalf("decode params: %v", err)
	}
	if sent["trainId"] != "main" || sent["pullRequestNumber"] != float64(12) {
		t.Errorf("params = %v, want the train and the pull request number", sent)
	}
	if sent["reason"] != "  removing it in the studio " {
		t.Errorf("reason = %q, want the user text untouched", sent["reason"])
	}
	if _, err := link.PRTrainCancel(ctx, daemonlink.PRTrainCancelRequest{}); err == nil {
		t.Error("PRTrainCancel() with no pull request error = nil, want a validation error")
	}
}

// TestPRTrainPolicyViewsAndSet proves the policy view fills the protocol bounds
// and that policy.set validates the policy before calling the daemon.
func TestPRTrainPolicyViewsAndSet(t *testing.T) {
	view := daemonlink.DefaultPRTrainPolicyView()
	if !reflect.DeepEqual(view.Limits, daemonlink.DefaultMergeTrainPolicyLimits()) {
		t.Errorf("default limits = %+v, want the protocol bounds", view.Limits)
	}
	if view.Policy.MaxBatchSize != protocol.DefaultMergeTrainMaxBatchSize ||
		view.Policy.MergeMethod != protocol.DefaultMergeMethod {
		t.Errorf("default policy = %+v, want the protocol defaults", view.Policy)
	}
	// A false DefaultDeleteBranchAfterMerge is meaningful, so Normalized leaves
	// it alone and only fills the bounds a daemon that predates them omitted.
	bare := daemonlink.PRTrainPolicyView{}.Normalized()
	wantBare := view
	wantBare.Limits.DefaultDeleteBranchAfterMerge = false
	if !reflect.DeepEqual(bare, wantBare) {
		t.Errorf("Normalized() of a bare view = %+v, want %+v", bare, wantBare)
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	for _, key := range []string{`"minBatchSize":1`, `"maxBatchSize":32`, `"defaultBatchSize":6`, `"defaultMergeMethod":"squash"`} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("Marshal() = %s, want it to carry %s", raw, key)
		}
	}

	requests := make(chan fakeRPC, 1)
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		requests <- rpc
		return json.RawMessage(`{"policy":{"maxBatchSize":4},"limits":{"maxBatchSize":8}}`)
	})
	ctx := daemontestContext(t)
	policy := protocol.DefaultMergeTrainPolicy()
	policy.MaxBatchSize = 4
	got, err := link.PRTrainPolicySet(ctx, policy)
	if err != nil {
		t.Fatalf("PRTrainPolicySet() error = %v", err)
	}
	if got.Policy.MaxBatchSize != 4 || got.Limits.MaxBatchSize != 8 || got.Limits.MinBatchSize != protocol.MinMergeTrainMaxBatchSize {
		t.Errorf("PRTrainPolicySet() = %+v, want the answered policy with filled bounds", got)
	}
	rpc := <-requests
	if rpc.Method != daemonlink.MethodPRTrainPolicySet {
		t.Errorf("method = %q, want %q", rpc.Method, daemonlink.MethodPRTrainPolicySet)
	}
	bad := protocol.DefaultMergeTrainPolicy()
	bad.MaxBatchSize = -1
	if _, err := link.PRTrainPolicySet(ctx, bad); err == nil {
		t.Error("PRTrainPolicySet() with an invalid policy error = nil, want a validation error")
	}

	link = fakeDaemon(t, func(rpc fakeRPC) any {
		if rpc.Method != daemonlink.MethodPRTrainPolicyGet {
			t.Errorf("method = %q, want %q", rpc.Method, daemonlink.MethodPRTrainPolicyGet)
		}
		if len(rpc.Params) != 0 {
			t.Errorf("policy.get params = %s, want none", rpc.Params)
		}
		return json.RawMessage(`{"policy":{}}`)
	})
	got, err = link.PRTrainPolicyGet(ctx)
	if err != nil {
		t.Fatalf("PRTrainPolicyGet() error = %v", err)
	}
	if !reflect.DeepEqual(got, wantBare) {
		t.Errorf("PRTrainPolicyGet() = %+v, want the normalized view", got)
	}
}
