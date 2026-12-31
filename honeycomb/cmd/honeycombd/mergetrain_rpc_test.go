package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/mergetrain"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// mergeTrainHead is the commit a caller reviewed, in the shape the protocol
// asks for.
const mergeTrainHead = "1111111111111111111111111111111111111111"

// mergeTrainForge answers the pull request lookups of the daemon without a
// network and without gh: every pull request it is asked about is open, green
// and named after its number.
type mergeTrainForge struct{}

func (mergeTrainForge) PullRequest(_ context.Context, _ string, number int) (mergetrain.ForgePR, error) {
	return mergetrain.ForgePR{
		Number:  number,
		HeadSHA: mergeTrainHead,
		Branch:  fmt.Sprintf("feat/pr-%d", number),
		Title:   fmt.Sprintf("Change the train, pull request %d", number),
		State:   mergetrain.PRStateOpen,
	}, nil
}

func (mergeTrainForge) ChangedFiles(_ context.Context, _ string, _ int) ([]string, error) {
	return nil, nil
}

func (mergeTrainForge) Checks(_ context.Context, _ string, _ string) ([]mergetrain.Check, error) {
	return nil, nil
}

func (mergeTrainForge) Merge(_ context.Context, _ string, _ int, _ string, _ string) (mergetrain.ForgeMergeResult, error) {
	return mergetrain.ForgeMergeResult{}, nil
}

// mergeTrainOver names the repository the shared train lands pull requests on
// and the forge it reads them from, so a test needs neither a network nor the
// clone of the person who runs it.
func mergeTrainOver(t *testing.T, d *Daemon, projectID string) mergeTrainRepo {
	t.Helper()
	repo := mergeTrainRepo{ProjectID: projectID, Dir: t.TempDir(), Slug: "honeycomb/honeycomb", BaseBranch: "main"}
	d.mergeTrain.repo = func(context.Context) (mergeTrainRepo, error) { return repo, nil }
	d.mergeTrain.forge = mergeTrainForge{}
	return repo
}

// mergeTrainLead is the session of one Lead agent of a project.
func mergeTrainLead(projectID, actor string) capbroker.SessionContext {
	return capbroker.SessionContext{Role: protocol.RunRoleLead, ProjectID: projectID, Actor: actor}
}

// mergeTrainEnqueueArgs is one valid enqueue call of a Lead agent.
func mergeTrainEnqueueArgs(prNumber int) map[string]any {
	return map[string]any{
		"prNumber":        float64(prNumber),
		"expectedHeadSha": mergeTrainHead,
		"workId":          "item-7",
		"scopePaths":      []any{"honeycomb/cmd/honeycombd/mergetrain_rpc.go"},
		"title":           "Add the merge train of this computer",
	}
}

// mergeTrainEventTypes is every event the daemon published after a cursor.
func mergeTrainEventTypes(t *testing.T, daemon *Daemon, after int64) []string {
	t.Helper()
	events, err := daemon.events.ListAfter(context.Background(), after)
	if err != nil {
		t.Fatalf("ListAfter() error = %v", err)
	}
	types := make([]string, 0, len(events))
	for _, event := range events {
		types = append(types, event.Type)
	}
	return types
}

// TestTwoLeadsEnqueueIntoTheOneTrainOfThisComputer is the whole point of the
// train: two Lead agents of the same project hand their reviewed pull requests
// to the same queue at the same time, both entries land in it, and the shells
// are told the queue changed.
func TestTwoLeadsEnqueueIntoTheOneTrainOfThisComputer(t *testing.T) {
	d := startAgentDaemon(t)
	mergeTrainOver(t, d.daemon, d.project.ID)
	ctx := testContext(t)
	before := d.daemon.events.LastSeq()

	leads := []string{"lead-1", "lead-2"}
	entries := make([]map[string]any, len(leads))
	failures := make([]error, len(leads))
	var wg sync.WaitGroup
	for i, actor := range leads {
		wg.Add(1)
		go func(i int, actor string) {
			defer wg.Done()
			result, err := d.daemon.firewall.CallTool(ctx, mergeTrainLead(d.project.ID, actor), capbroker.MergeTrainToolEnqueue, mergeTrainEnqueueArgs(11+i))
			if err != nil {
				failures[i] = err
				return
			}
			if len(result.Content) != 1 {
				failures[i] = fmt.Errorf("the tool answered %d content blocks", len(result.Content))
				return
			}
			if result.IsError {
				failures[i] = errors.New(result.Content[0].Text)
				return
			}
			decoded := map[string]any{}
			if err := json.Unmarshal([]byte(result.Content[0].Text), &decoded); err != nil {
				failures[i] = err
				return
			}
			entries[i] = decoded
		}(i, actor)
	}
	wg.Wait()
	for i, err := range failures {
		if err != nil {
			t.Fatalf("%s enqueue: %v", leads[i], err)
		}
	}

	var snapshot protocol.MergeTrainSnapshot
	d.call(client.MethodPRTrainStatus, client.PRTrainStatusParams{}, &snapshot)
	if len(snapshot.Items) != len(leads) {
		t.Fatalf("the train holds %d pull requests, want %d: %+v", len(snapshot.Items), len(leads), snapshot.Items)
	}
	seen := map[int]string{}
	for _, item := range snapshot.Items {
		if item.State != protocol.MergeTrainStateQueued {
			t.Errorf("item %+v, want it waiting on the train", item)
		}
		seen[item.PullRequestNumber] = item.BranchName
	}
	for i := range leads {
		if _, ok := seen[11+i]; !ok {
			t.Errorf("pull request #%d is not on the train: %v", 11+i, seen)
		}
	}
	if snapshot.TrainID != "honeycomb/honeycomb@main" {
		t.Errorf("train id = %q, want the repository and the branch it lands", snapshot.TrainID)
	}
	for _, entry := range entries {
		if entry["status"] != capbroker.MergeTrainEntryQueued {
			t.Errorf("the broker reported %v, want the entry waiting on the train", entry["status"])
		}
		if entry["requestedBy"] == "" {
			t.Errorf("the entry names no requester: %v", entry)
		}
	}
	if types := mergeTrainEventTypes(t, d.daemon, before); !slices.Contains(types, client.EventPRTrainUpdated) {
		t.Errorf("events after the enqueues = %v, want %s in them", types, client.EventPRTrainUpdated)
	}
}

// TestASubAgentReachesNoMergeTrain pins who may hand pull requests to the train:
// the broker opens the tools to the Lead agents of a project and to nobody else,
// so a WorkBee child of a lead and a bot reach no part of the queue.
func TestASubAgentReachesNoMergeTrain(t *testing.T) {
	d := startAgentDaemon(t)
	mergeTrainOver(t, d.daemon, d.project.ID)
	ctx := testContext(t)

	for _, role := range []string{protocol.RunRoleWorker, protocol.RunRoleBot, ""} {
		sess := capbroker.SessionContext{Role: role, ProjectID: d.project.ID, Actor: "child-1"}
		// A child reads the queue of its project and never changes it.
		for _, tool := range []string{capbroker.MergeTrainToolEnqueue, capbroker.MergeTrainToolCancel} {
			if _, err := d.daemon.firewall.CallTool(ctx, sess, tool, mergeTrainEnqueueArgs(21)); err == nil {
				t.Errorf("role %q reached %s, want the broker to refuse it", role, tool)
			}
		}
	}
	var snapshot protocol.MergeTrainSnapshot
	d.call(client.MethodPRTrainStatus, client.PRTrainStatusParams{}, &snapshot)
	if len(snapshot.Items) != 0 {
		t.Errorf("a refused caller left %+v on the train", snapshot.Items)
	}
}

// TestAPairedDeviceReadsTheTrainAndNeverChangesIt pins the other half of the
// control plane: a phone reads the queue and the policy of the train of this
// computer, and the authenticated listener refuses every call that would change
// it.
func TestAPairedDeviceReadsTheTrainAndNeverChangesIt(t *testing.T) {
	started := startTestDaemon(t, func(cfg *Config) { cfg.Address = "127.0.0.1:0" })
	declareTestAgent(t, started.daemon)
	mergeTrainOver(t, started.daemon, "project-1")
	paired := pairedDeviceClient(t, started, started.daemon.Address())
	ctx := testContext(t)

	raw, err := paired.Call(ctx, client.MethodPRTrainStatus, client.PRTrainStatusParams{})
	if err != nil {
		t.Fatalf("a paired device reading the train: %v", err)
	}
	var snapshot protocol.MergeTrainSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatalf("decode the snapshot: %v", err)
	}
	if snapshot.TrainID == "" || snapshot.Policy.MaxBatchSize == 0 {
		t.Errorf("the snapshot a paired device read = %+v, want the train and its policy", snapshot)
	}
	if _, err := paired.Call(ctx, client.MethodPRTrainPolicyGet, map[string]any{}); err != nil {
		t.Fatalf("a paired device reading the policy: %v", err)
	}

	changes := map[string]any{
		client.MethodPRTrainEnqueue: client.PRTrainEnqueueRequest{PullRequests: []client.PRTrainEnqueueItem{{
			PullRequestNumber: 31, HeadSHA: mergeTrainHead, BranchName: "feat/from-a-phone", Title: "Change the train from a phone",
		}}},
		client.MethodPRTrainCancel:    client.PRTrainCancelRequest{PullRequestNumber: 31},
		client.MethodPRTrainPolicySet: protocol.DefaultMergeTrainPolicy(),
	}
	for method, params := range changes {
		if _, err := paired.Call(ctx, method, params); err == nil {
			t.Errorf("a paired device reached %s, want the listener to refuse it", method)
		}
	}
}

// TestTheMergeTrainEnqueueAndCancelAreLocalOnly proves the same rule on the
// trusted socket: the person at this computer enqueues a pull request, reads it
// on the train and takes it back out.
func TestTheMergeTrainEnqueueAndCancelAreLocalOnly(t *testing.T) {
	d := startAgentDaemon(t)
	mergeTrainOver(t, d.daemon, d.project.ID)

	var snapshot protocol.MergeTrainSnapshot
	d.call(client.MethodPRTrainEnqueue, client.PRTrainEnqueueRequest{
		BaseBranch: "main",
		PullRequests: []client.PRTrainEnqueueItem{{
			PullRequestNumber: 41, HeadSHA: mergeTrainHead, BranchName: "feat/merge-train", Title: "Add the merge train",
		}},
	}, &snapshot)
	if len(snapshot.Items) != 1 || snapshot.Items[0].PullRequestNumber != 41 || snapshot.Items[0].BranchName != "feat/merge-train" {
		t.Fatalf("the train after the enqueue = %+v, want pull request #41 waiting", snapshot.Items)
	}

	d.call(client.MethodPRTrainCancel, client.PRTrainCancelRequest{PullRequestNumber: 41, Reason: "not ready"}, &snapshot)
	state := protocol.MergeTrainItemState("")
	for _, item := range snapshot.Items {
		if item.PullRequestNumber == 41 {
			state = item.State
		}
	}
	if state != protocol.MergeTrainStateCanceled {
		t.Fatalf("pull request #41 on the train = %q, want it withdrawn", state)
	}

	// A pull request that is not waiting any more is not withdrawn twice.
	if err := d.try(client.MethodPRTrainCancel, client.PRTrainCancelRequest{PullRequestNumber: 41}, nil); err == nil {
		t.Error("a second cancel of a withdrawn pull request was answered")
	}
}

// TestAWithdrawnPullRequestKeepsTheReasonTheCallerGave pins what the reason of
// pr.train.cancel is for: it is what the person who enqueued the pull request
// reads when they ask why it left the train, so it travels into the queue
// instead of a wording the train made up.
func TestAWithdrawnPullRequestKeepsTheReasonTheCallerGave(t *testing.T) {
	d := startAgentDaemon(t)
	mergeTrainOver(t, d.daemon, d.project.ID)

	d.call(client.MethodPRTrainEnqueue, client.PRTrainEnqueueRequest{
		BaseBranch:   "main",
		PullRequests: []client.PRTrainEnqueueItem{{PullRequestNumber: 44, HeadSHA: mergeTrainHead, BranchName: "feat/kept-reason"}},
	}, nil)
	var snapshot protocol.MergeTrainSnapshot
	d.call(client.MethodPRTrainCancel, client.PRTrainCancelRequest{PullRequestNumber: 44, Reason: "the branch is being rewritten"}, &snapshot)
	if len(snapshot.Items) != 1 {
		t.Fatalf("the train after the cancel = %+v, want the withdrawn pull request", snapshot.Items)
	}
	if got := snapshot.Items[0].Reason; got != "the branch is being rewritten" {
		t.Errorf("reason = %q, want the reason the caller gave", got)
	}

	// A cancel that names no reason still says what became of the entry.
	d.call(client.MethodPRTrainEnqueue, client.PRTrainEnqueueRequest{
		BaseBranch:   "main",
		PullRequests: []client.PRTrainEnqueueItem{{PullRequestNumber: 45, HeadSHA: mergeTrainHead, BranchName: "feat/no-reason"}},
	}, nil)
	d.call(client.MethodPRTrainCancel, client.PRTrainCancelRequest{PullRequestNumber: 45}, &snapshot)
	for _, item := range snapshot.Items {
		if item.PullRequestNumber == 45 && strings.TrimSpace(item.Reason) == "" {
			t.Errorf("the withdrawn pull request #45 names no reason: %+v", item)
		}
	}
}

// TestARefusalTheSnapshotHasNoNameForIsNotCalledARedCheck pins how a refusal of
// the train reaches a snapshot: a conflict, a scope violation and red checks
// keep their own name, and a refusal the protocol has no state for (a head that
// moved, a pull request that was closed, another base branch, attempts used up)
// is reported as an entry that left the queue and has to be enqueued again, with
// the reason of the train in the text. Calling it a red check sends the reader
// to the wrong place.
func TestARefusalTheSnapshotHasNoNameForIsNotCalledARedCheck(t *testing.T) {
	cases := []struct {
		reason string
		want   protocol.MergeTrainItemState
	}{
		{mergetrain.ReasonScopeViolation, protocol.MergeTrainStateScopeViolation},
		{mergetrain.ReasonMergeConflict, protocol.MergeTrainStateConflict},
		{mergetrain.ReasonChecksFailed, protocol.MergeTrainStateChecksFailed},
		{mergetrain.ReasonHeadMoved, protocol.MergeTrainStateCanceled},
		{mergetrain.ReasonPullRequestClosed, protocol.MergeTrainStateCanceled},
		{mergetrain.ReasonBaseBranchMismatch, protocol.MergeTrainStateCanceled},
		{mergetrain.ReasonAttemptsExhausted, protocol.MergeTrainStateCanceled},
	}
	for _, tc := range cases {
		entry := mergetrain.Entry{
			EntryID: "e-1", Repo: "honeycomb/test", Number: 51,
			State: mergetrain.StateRejected, Reason: tc.reason,
			Detail: "what refused it: " + tc.reason,
		}
		if got := mergeTrainItemState(entry); got != tc.want {
			t.Errorf("state of a rejection by %q = %q, want %q", tc.reason, got, tc.want)
		}
		item := mergeTrainItem(entry)
		if item.Reason == "" {
			t.Errorf("the snapshot item of a rejection by %q names no reason", tc.reason)
		}
	}
}

// TestAnEnqueuedPullRequestKeepsTheScopeTheCallerNamed pins the scope a call
// hands in: the paths the pull request may touch travel with it into the queue,
// so the train can refuse a file outside them before it merges anything.
func TestAnEnqueuedPullRequestKeepsTheScopeTheCallerNamed(t *testing.T) {
	d := startAgentDaemon(t)
	mergeTrainOver(t, d.daemon, d.project.ID)
	raw, err := json.Marshal(map[string]any{
		"baseBranch": "main",
		"pullRequests": []map[string]any{{
			"pullRequestNumber": 43, "headSha": mergeTrainHead, "branchName": "feat/scope",
			"scopePaths": []string{" honeycomb/** ", "", "  honeycomb/cmd/hc/**  "},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.daemon.handlePRTrainEnqueue(context.Background(), raw); err != nil {
		t.Fatalf("pr.train.enqueue with a scope = %v", err)
	}
	train, err := d.daemon.mergeTrain.running(context.Background())
	if err != nil {
		t.Fatalf("merge train: %v", err)
	}
	status := train.Status()
	if len(status.Queued) != 1 {
		t.Fatalf("the queue = %+v, want pull request #43 waiting", status.Queued)
	}
	want := []string{"honeycomb/**", "honeycomb/cmd/hc/**"}
	if !slices.Equal(status.Queued[0].ScopePaths, want) {
		t.Errorf("scope of the queued pull request = %v, want %v", status.Queued[0].ScopePaths, want)
	}
}

// TestTheRebaseBudgetOfThePolicyReachesTheTrain pins the one field of the policy
// the train did not read: a person who sets how long one rebase may take gets a
// train that gives up on a head after that long.
func TestTheRebaseBudgetOfThePolicyReachesTheTrain(t *testing.T) {
	d := startAgentDaemon(t)
	mergeTrainOver(t, d.daemon, d.project.ID)

	policy := protocol.DefaultMergeTrainPolicy()
	policy.RebaseTimeoutSeconds = 90
	var view client.PRTrainPolicyView
	d.call(client.MethodPRTrainPolicySet, policy, &view)
	if view.Policy.RebaseTimeoutSeconds != 90 {
		t.Fatalf("the stored policy = %+v, want a rebase budget of 90 seconds", view.Policy)
	}
	train, err := d.daemon.mergeTrain.running(context.Background())
	if err != nil {
		t.Fatalf("merge train: %v", err)
	}
	if got := train.Config().RebaseTimeout; got != 90*time.Second {
		t.Errorf("the rebase budget of the train = %s, want the 90s the policy names", got)
	}

	// The default the policy ships with is what a train opened without one runs.
	policy = protocol.DefaultMergeTrainPolicy()
	d.call(client.MethodPRTrainPolicySet, policy, &view)
	train, err = d.daemon.mergeTrain.running(context.Background())
	if err != nil {
		t.Fatalf("merge train: %v", err)
	}
	want := time.Duration(policy.RebaseTimeoutSeconds) * time.Second
	if got := train.Config().RebaseTimeout; got != want {
		t.Errorf("the rebase budget of the train = %s, want the default of %s", got, want)
	}
}

// TestThePolicyOfTheTrainIsStoredAndRead pins pr.train.policy.set and get: the
// policy is stored with the data directory, so the next boot runs with it, and
// a policy outside the bounds of the protocol is refused.
func TestThePolicyOfTheTrainIsStoredAndRead(t *testing.T) {
	d := startAgentDaemon(t)
	mergeTrainOver(t, d.daemon, d.project.ID)

	policy := protocol.DefaultMergeTrainPolicy()
	policy.MaxBatchSize = 3
	var view client.PRTrainPolicyView
	d.call(client.MethodPRTrainPolicySet, policy, &view)
	if view.Policy.MaxBatchSize != 3 {
		t.Fatalf("the policy the daemon stores = %+v, want a batch of 3", view.Policy)
	}
	if view.Limits.MaxBatchSize == 0 {
		t.Error("the policy view names no bounds, want the limits of the protocol in it")
	}
	stored, err := readMergeTrainPolicy(d.dir)
	if err != nil {
		t.Fatalf("readMergeTrainPolicy() error = %v", err)
	}
	if stored.MaxBatchSize != 3 {
		t.Errorf("the stored policy = %+v, want the batch of 3 the caller named", stored)
	}

	unknown := protocol.DefaultMergeTrainPolicy()
	unknown.MergeMethod = protocol.MergeMethod("fast-forward")
	if err := d.try(client.MethodPRTrainPolicySet, unknown, nil); err == nil {
		t.Error("a policy with a merge method the protocol does not know was stored")
	}
	stored, err = readMergeTrainPolicy(d.dir)
	if err != nil {
		t.Fatalf("readMergeTrainPolicy() error = %v", err)
	}
	if stored.MaxBatchSize != 3 {
		t.Errorf("a refused policy changed the stored one to %+v", stored)
	}
}

// TestAMergedPullRequestGivesBackTheCleanCopyOfItsTask is the cleanup of the
// train: the working copy of the task whose pull request landed is given back
// with its branch, so neither a branch nor an orphan worktree is left behind,
// and the shells are told.
func TestAMergedPullRequestGivesBackTheCleanCopyOfItsTask(t *testing.T) {
	d := startGardenDaemon(t, nil)
	own := handedOutCopy(t, d)
	ctx := testContext(t)
	before := d.daemon.events.LastSeq()

	d.daemon.releaseMergedWorktrees(ctx, []mergetrain.Entry{{Number: 12, Branch: own.Branch}})

	if _, err := os.Stat(own.Folder); !os.IsNotExist(err) {
		t.Errorf("the clean copy of the merged task is still at %s", own.Folder)
	}
	if branches := gitIn(t, d.root, "branch", "--list", own.Branch); strings.TrimSpace(branches) != "" {
		t.Errorf("the branch %s of the merged task is still there: %q", own.Branch, branches)
	}
	types := mergeTrainEventTypes(t, d.daemon, before)
	if !slices.Contains(types, eventSessionWorktreeReleased) {
		t.Errorf("events after the merge = %v, want %s in them", types, eventSessionWorktreeReleased)
	}
	record, ok := d.daemon.sessions.Find(own.TaskID)
	if !ok {
		t.Fatalf("session %s missing after worktree release", own.TaskID)
	}
	if record.Session.Worktree != nil {
		t.Errorf("session %s still advertises worktree %+v after release, want nil", own.TaskID, record.Session.Worktree)
	}
	// Follow-up messages after worktree release must still start an agent in the
	// project root (CloseSession must be paired with ForgetSession).
	var followUp client.SessionMessage
	d.call(client.MethodSessionSend, client.SessionSend{SessionID: own.TaskID, Text: "say Two."}, &followUp)
	d.rest(own.TaskID)
	history, err := d.daemon.sessions.Messages(own.TaskID, 20)
	if err != nil {
		t.Fatalf("sessions.Messages() error = %v", err)
	}
	if len(history) == 0 || !strings.Contains(history[len(history)-1].Text, "Two.") {
		t.Fatalf("follow-up answer after worktree release = %+v, want reply containing \"Two.\"", history)
	}
}

// TestAMergedPullRequestLeavesAWorkingCopyWithWorkOfItsOwn proves the cleanup
// never throws work away: a copy that holds a file no commit holds stays where
// it is, and so does the copy of a pull request that did not land.
func TestAMergedPullRequestLeavesAWorkingCopyWithWorkOfItsOwn(t *testing.T) {
	d := startGardenDaemon(t, nil)
	own := handedOutCopy(t, d)
	ctx := testContext(t)
	if err := os.WriteFile(filepath.Join(own.Folder, "notes.txt"), []byte("half a thought\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	d.daemon.releaseMergedWorktrees(ctx, []mergetrain.Entry{
		{Number: 12, Branch: own.Branch},
		{Number: 13, Branch: "feat/some-other-pull-request"},
	})

	if _, err := os.Stat(own.Folder); err != nil {
		t.Fatalf("the copy of a merged task with a file of its own was taken away: %v", err)
	}
	if branches := gitIn(t, d.root, "branch", "--list", own.Branch); strings.TrimSpace(branches) == "" {
		t.Errorf("the branch %s of a copy that was kept is gone", own.Branch)
	}
}

// handedOutCopy starts a task with a working copy of its own and waits for it to
// rest, so the copy is clean and no agent works in it.
func handedOutCopy(t *testing.T, d *agentDaemon) dispatchTask {
	t.Helper()
	owner := createCopy(t, d, "Roses", map[string]any{"agent": "tester"})
	parent := d.callerOf(owner)
	own := parent.task(methodDispatchStart, dispatchParams{Agent: "tester", Text: "say one", OwnCopy: true})
	parent.get(own.TaskID, 20)
	if own.Branch == "" || own.Folder == "" {
		t.Fatalf("the task of the test has no working copy of its own: %+v", own)
	}
	return own
}

// TestMergeTrainBrokerStatusIncludesCancelledAndEnqueueWithPolicyReturnsFreshSnapshot
// pins two invariants: broker status retains terminal entries after cancel, and
// pr.train.enqueue with an inline policy returns the post-enqueue snapshot.
func TestMergeTrainBrokerStatusIncludesCancelledAndEnqueueWithPolicyReturnsFreshSnapshot(t *testing.T) {
	d := startAgentDaemon(t)
	mergeTrainOver(t, d.daemon, d.project.ID)

	policy := protocol.DefaultMergeTrainPolicy()
	policy.MaxBatchSize = 2
	var snap protocol.MergeTrainSnapshot
	d.call(client.MethodPRTrainEnqueue, client.PRTrainEnqueueRequest{
		BaseBranch: "main",
		Policy:     &policy,
		PullRequests: []client.PRTrainEnqueueItem{{
			PullRequestNumber: 77,
			HeadSHA:           "0123456789abcdef0123456789abcdef01234567",
			BranchName:        "feat/policy-enqueue",
			Title:             "feat: enqueue with inline policy",
		}},
	}, &snap)
	if snap.Policy.MaxBatchSize != 2 {
		t.Fatalf("snapshot policy MaxBatchSize = %d, want 2", snap.Policy.MaxBatchSize)
	}
	if len(snap.Items) != 1 || snap.Items[0].PullRequestNumber != 77 {
		t.Fatalf("snapshot items = %+v, want PR #77 present after inline policy update", snap.Items)
	}

	var cancelled protocol.MergeTrainSnapshot
	d.call(client.MethodPRTrainCancel, client.PRTrainCancelRequest{
		BaseBranch:        "main",
		PullRequestNumber: 77,
	}, &cancelled)

	backend := mergeTrainBackend{d: d.daemon}
	status, err := backend.TrainStatus(testContext(t), d.project.ID)
	if err != nil {
		t.Fatalf("TrainStatus() error = %v", err)
	}
	if status.Total != 1 || len(status.Entries) != 1 {
		t.Fatalf("broker TrainStatus = %+v, want cancelled entry retained in status", status)
	}
	if status.Entries[0].PRNumber != 77 || status.Entries[0].Status != capbroker.MergeTrainEntryCancelled {
		t.Fatalf("broker entry = %+v, want PR #77 cancelled", status.Entries[0])
	}
}
