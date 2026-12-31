package main

import (
	"context"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/mergetrain"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// watchForge answers the pull request lookups of the watcher without a network.
type watchForge struct {
	pr     mergetrain.ForgePR
	checks []mergetrain.Check
}

func (f watchForge) PullRequest(_ context.Context, _ string, _ int) (mergetrain.ForgePR, error) {
	return f.pr, nil
}

func (f watchForge) ChangedFiles(_ context.Context, _ string, _ int) ([]string, error) {
	return nil, nil
}

func (f watchForge) Checks(_ context.Context, _ string, _ string) ([]mergetrain.Check, error) {
	return f.checks, nil
}

func (f watchForge) Merge(_ context.Context, _ string, _ int, _ string, _ string) (mergetrain.ForgeMergeResult, error) {
	return mergetrain.ForgeMergeResult{}, nil
}

func startWatchArgs(session string, number int) client.PRWatchStartParams {
	return client.PRWatchStartParams{
		SessionID:   session,
		Repo:        "honeycomb/honeycomb",
		Number:      number,
		HeadSHA:     mergeTrainHead,
		OptIn:       true,
		PollSeconds: 3600,
		MaxPolls:    5,
		MaxTokens:   5000,
	}
}

func TestPRWatchOptsInOncePerSessionAndStopsOnRequest(t *testing.T) {
	d := startAgentDaemon(t)
	mergeTrainOver(t, d.daemon, d.project.ID)

	var view client.PRWatchView
	d.call(client.MethodPRWatchStart, startWatchArgs("session-1", 12), &view)
	if view.State != "watching" || view.Number != 12 || view.MaxPolls != 5 {
		t.Fatalf("watch view = %+v, want a watching pull request", view)
	}
	if err := d.try(client.MethodPRWatchStart, startWatchArgs("session-2", 12), nil); err == nil {
		t.Fatal("a second session watching the same pull request must be refused")
	}
	child := startWatchArgs("session-1", 13)
	child.ParentSessionID = "session-parent"
	if err := d.try(client.MethodPRWatchStart, child, nil); err == nil {
		t.Fatal("a child session must never watch")
	}
	notOpted := startWatchArgs("session-1", 14)
	notOpted.OptIn = false
	if err := d.try(client.MethodPRWatchStart, notOpted, nil); err == nil {
		t.Fatal("watching without an opt-in must be refused")
	}

	var list client.PRWatchList
	d.call(client.MethodPRWatchStatus, map[string]any{}, &list)
	if len(list.Watches) != 1 || list.Watches[0].ID != view.ID {
		t.Fatalf("watches = %+v, want the one watch", list.Watches)
	}

	if err := d.try(client.MethodPRWatchStop, client.PRWatchStopParams{WatchID: view.ID, SessionID: "session-2"}, nil); err == nil {
		t.Fatal("another session must not stop the watch")
	}
	var stopped client.PRWatchView
	d.call(client.MethodPRWatchStop, client.PRWatchStopParams{WatchID: view.ID, SessionID: "session-1"}, &stopped)
	if stopped.State != "stopped" || stopped.StopReason != "requested" {
		t.Fatalf("stopped watch = %+v, want stopped on request", stopped)
	}
}

func TestPRWatchNeverBabysitsAPullRequestTheMergeTrainOwns(t *testing.T) {
	d := startAgentDaemon(t)
	mergeTrainOver(t, d.daemon, d.project.ID)
	ctx := testContext(t)
	if _, err := d.daemon.firewall.CallTool(ctx, mergeTrainLead(d.project.ID, "lead-1"), capbroker.MergeTrainToolEnqueue, mergeTrainEnqueueArgs(11)); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	var view client.PRWatchView
	d.call(client.MethodPRWatchStart, startWatchArgs("session-1", 11), &view)
	if view.State != "stopped" || view.StopReason != "merge-train-takeover" {
		t.Fatalf("watch view = %+v, want the merge train takeover to stop the watch", view)
	}
}

func TestPRWatchPollWakesTheSessionAndPublishesTheEvent(t *testing.T) {
	d := startAgentDaemon(t)
	mergeTrainOver(t, d.daemon, d.project.ID)
	d.daemon.mergeTrain.forge = watchForge{
		pr:     mergetrain.ForgePR{Number: 21, HeadSHA: mergeTrainHead, State: mergetrain.PRStateOpen, Mergeable: true},
		checks: []mergetrain.Check{{Name: "test", Status: "completed", Conclusion: mergetrain.CheckSuccess}},
	}
	var view client.PRWatchView
	d.call(client.MethodPRWatchStart, startWatchArgs("session-1", 21), &view)
	before := d.daemon.events.LastSeq()

	if !d.daemon.mergeTrain.watcher.pollOnce(testContext(t), view.ID) {
		t.Fatal("the watch must keep running after one green poll")
	}
	watch, ok := d.daemon.mergeTrain.watcher.board.Watch(view.ID)
	if !ok {
		t.Fatal("the watch must be known to the board")
	}
	if watch.Polls != 1 || watch.TokensUsed <= 0 {
		t.Fatalf("watch after one poll = %+v, want one poll that cost tokens", watch)
	}
	if len(watch.Events) != 1 || watch.Events[0].Kind != "checks-passed" {
		t.Fatalf("watch events = %+v, want checks-passed", watch.Events)
	}
	events, err := d.daemon.events.ListAfter(context.Background(), before)
	if err != nil {
		t.Fatalf("ListAfter() error = %v", err)
	}
	published := 0
	for _, event := range events {
		if strings.Contains(event.Type, "pr.watch") {
			published++
		}
	}
	if published == 0 {
		t.Fatalf("event types = %+v, want the watch event published", events)
	}

	d.daemon.mergeTrain.forge = watchForge{
		pr: mergetrain.ForgePR{Number: 21, HeadSHA: mergeTrainHead, State: mergetrain.PRStateMerged, Mergeable: true},
	}
	if d.daemon.mergeTrain.watcher.pollOnce(testContext(t), view.ID) {
		t.Fatal("a merged pull request must stop the watch")
	}
	stopped, _ := d.daemon.mergeTrain.watcher.board.Watch(view.ID)
	if stopped.State != "stopped" || stopped.StopReason != "merged" {
		t.Fatalf("watch after merge = %+v, want stopped by merged", stopped)
	}
}
