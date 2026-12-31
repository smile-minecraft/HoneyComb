package orchestrator

import (
	"errors"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

type trainStub struct {
	owned map[string]bool
}

func (s *trainStub) TrainOwns(repo string, number int) bool {
	if s == nil {
		return false
	}
	return s.owned[repo+"#"+itoa(number)]
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	return digits
}

func watchRequest(session string, number int) WatchRequest {
	return WatchRequest{
		SessionID: session,
		Repo:      "honeycomb/honeycomb",
		Number:    number,
		OptIn:     true,
		Limits:    WatchLimits{MaxPolls: 10, MaxTokens: 1000, PollInterval: time.Second, TTL: time.Hour},
	}
}

func TestPRWatchNeedsOptInAndRefusesASubagent(t *testing.T) {
	now := time.Date(2027, 5, 1, 10, 0, 0, 0, time.UTC)
	board := NewPRWatchBoard(fixedTestClock(now), nil)
	request := watchRequest("session-1", 12)
	request.OptIn = false
	if _, err := board.OptIn(request); !errors.Is(err, ErrWatchOptIn) {
		t.Fatalf("watch without opt-in = %v, want ErrWatchOptIn", err)
	}
	request = watchRequest("session-1", 12)
	request.Tier = protocol.TierSubagent
	if _, err := board.OptIn(request); !errors.Is(err, ErrWatchFromSubagent) {
		t.Fatalf("watch from a subagent = %v, want ErrWatchFromSubagent", err)
	}
	request = watchRequest("session-1", 12)
	request.ParentSessionID = "session-parent"
	if _, err := board.OptIn(request); !errors.Is(err, ErrWatchFromSubagent) {
		t.Fatalf("watch from a child session = %v, want ErrWatchFromSubagent", err)
	}
	if _, err := board.OptIn(watchRequest("session-1", 12)); err != nil {
		t.Fatalf("lead opt-in = %v", err)
	}
	if _, err := board.OptIn(watchRequest("session-2", 12)); !errors.Is(err, ErrWatchOwned) {
		t.Fatalf("second session on the same pull request = %v, want ErrWatchOwned", err)
	}
	again, err := board.OptIn(watchRequest("session-1", 12))
	if err != nil || again.State != WatchStateWatching || again.Limits.MaxPolls != 10 {
		t.Fatalf("repeat opt-in = %+v, %v; want the same watch", again, err)
	}
}

func TestPRWatchSharesTheMergeTrainStateAndNeverBabysitsTwice(t *testing.T) {
	now := time.Date(2027, 5, 1, 10, 0, 0, 0, time.UTC)
	train := &trainStub{owned: map[string]bool{"honeycomb/honeycomb#12": true}}
	board := NewPRWatchBoard(fixedTestClock(now), train)
	watch, err := board.OptIn(watchRequest("session-1", 12))
	if err != nil {
		t.Fatalf("OptIn() = %v", err)
	}
	if watch.State != WatchStateStopped || watch.StopReason != WatchStopMergeTrainTakeover {
		t.Fatalf("watch = %+v, want a stopped watch the merge train took over", watch)
	}
	if _, _, err := board.Poll(watch.ID, PRSnapshot{Number: 12, ChecksPassed: 2}, 10); !errors.Is(err, ErrWatchStopped) {
		t.Fatalf("polling a taken over watch = %v, want ErrWatchStopped", err)
	}

	free := NewPRWatchBoard(fixedTestClock(now), &trainStub{owned: map[string]bool{}})
	running, err := free.OptIn(watchRequest("session-1", 13))
	if err != nil || running.State != WatchStateWatching {
		t.Fatalf("free opt-in = %+v, %v", running, err)
	}
	train.owned["honeycomb/honeycomb#13"] = false
	free.mergeTrain = train
	train.owned["honeycomb/honeycomb#13"] = true
	stopped, events, err := free.Poll(running.ID, PRSnapshot{Number: 13, ChecksPassed: 2}, 10)
	if err != nil {
		t.Fatalf("Poll() = %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("events = %+v, want none once the train takes over", events)
	}
	if stopped.State != WatchStateStopped || stopped.StopReason != WatchStopMergeTrainTakeover {
		t.Fatalf("watch after takeover = %+v", stopped)
	}
}

func TestPRWatchWakesOnTheSixEventsAndStops(t *testing.T) {
	now := time.Date(2027, 5, 1, 10, 0, 0, 0, time.UTC)
	clockNow := now
	board := NewPRWatchBoard(func() time.Time { return clockNow }, nil)
	watch, err := board.OptIn(watchRequest("session-1", 21))
	if err != nil {
		t.Fatalf("OptIn() = %v", err)
	}
	kinds := func(events []WatchEvent) []string {
		out := make([]string, 0, len(events))
		for _, event := range events {
			out = append(out, event.Kind)
		}
		return out
	}

	_, events, err := board.Poll(watch.ID, PRSnapshot{Number: 21, HeadSHA: "aaaa", ChecksPending: 1, ReviewRequested: true, ChangesRequested: true}, 10)
	if err != nil {
		t.Fatalf("Poll(pending) = %v", err)
	}
	if got := kinds(events); len(got) != 2 || got[0] != WatchEventReviewRequired || got[1] != WatchEventChangesRequested {
		t.Fatalf("pending events = %v, want review-required then changes-requested", got)
	}
	_, events, err = board.Poll(watch.ID, PRSnapshot{Number: 21, HeadSHA: "aaaa", ChecksPassed: 3}, 10)
	if err != nil {
		t.Fatalf("Poll(passed) = %v", err)
	}
	if got := kinds(events); len(got) != 1 || got[0] != WatchEventChecksPassed {
		t.Fatalf("passed events = %v, want checks-passed", got)
	}
	_, events, err = board.Poll(watch.ID, PRSnapshot{Number: 21, HeadSHA: "aaaa", ChecksPassed: 3}, 10)
	if err != nil {
		t.Fatalf("Poll(passed again) = %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("a settled verdict must not wake the session again: %+v", events)
	}
	_, events, err = board.Poll(watch.ID, PRSnapshot{Number: 21, HeadSHA: "bbbb", ChecksFailed: 1}, 10)
	if err != nil {
		t.Fatalf("Poll(failed) = %v", err)
	}
	if got := kinds(events); len(got) != 1 || got[0] != WatchEventChecksFailed {
		t.Fatalf("failed events = %v, want checks-failed on the new head", got)
	}
	stopped, events, err := board.Poll(watch.ID, PRSnapshot{Number: 21, HeadSHA: "bbbb", Merged: true}, 10)
	if err != nil {
		t.Fatalf("Poll(merged) = %v", err)
	}
	if got := kinds(events); len(got) != 1 || got[0] != WatchEventMerged {
		t.Fatalf("merged events = %v, want merged", got)
	}
	if stopped.State != WatchStateStopped || stopped.StopReason != WatchStopMerged {
		t.Fatalf("watch after merge = %+v", stopped)
	}

	closedWatch, err := board.OptIn(watchRequest("session-1", 22))
	if err != nil {
		t.Fatalf("OptIn(closed) = %v", err)
	}
	closed, events, err := board.Poll(closedWatch.ID, PRSnapshot{Number: 22, HeadSHA: "cccc", Closed: true}, 10)
	if err != nil {
		t.Fatalf("Poll(closed) = %v", err)
	}
	if got := kinds(events); len(got) != 1 || got[0] != WatchEventClosed {
		t.Fatalf("closed events = %v, want closed", got)
	}
	if closed.StopReason != WatchStopClosed {
		t.Fatalf("closed stop reason = %q, want closed", closed.StopReason)
	}
}

func TestPRWatchStopsOnPollTokenAndTimeBudgets(t *testing.T) {
	now := time.Date(2027, 5, 1, 10, 0, 0, 0, time.UTC)
	clockNow := now
	board := NewPRWatchBoard(func() time.Time { return clockNow }, nil)

	pollRequest := watchRequest("session-1", 31)
	pollRequest.Limits.MaxPolls = 3
	polled, err := board.OptIn(pollRequest)
	if err != nil {
		t.Fatalf("OptIn() = %v", err)
	}
	for i := 0; i < 3; i++ {
		clockNow = clockNow.Add(time.Second)
		_, _, err = board.Poll(polled.ID, PRSnapshot{Number: 31, HeadSHA: "aaaa", ChecksPending: 1}, 10)
		if err != nil {
			t.Fatalf("Poll(%d) = %v", i, err)
		}
	}
	stopped, _ := board.Watch(polled.ID)
	if stopped.State != WatchStateStopped || stopped.StopReason != WatchStopMaxPolls {
		t.Fatalf("watch after three polls = %+v, want stopped by max-polls", stopped)
	}

	budget := watchRequest("session-1", 32)
	budget.Limits.MaxTokens = 25
	tokenWatch, err := board.OptIn(budget)
	if err != nil {
		t.Fatalf("OptIn(budget) = %v", err)
	}
	after, _, err := board.Poll(tokenWatch.ID, PRSnapshot{Number: 32, HeadSHA: "aaaa", ChecksPending: 1}, 25)
	if err != nil {
		t.Fatalf("Poll(token) = %v", err)
	}
	if after.State != WatchStateStopped || after.StopReason != WatchStopTokenBudget {
		t.Fatalf("watch after the token budget = %+v", after)
	}

	expiring := watchRequest("session-1", 33)
	expiring.Limits.TTL = time.Minute
	expiring.Limits.MaxPolls = 100
	expireWatch, err := board.OptIn(expiring)
	if err != nil {
		t.Fatalf("OptIn(expiring) = %v", err)
	}
	clockNow = clockNow.Add(2 * time.Minute)
	after, _, err = board.Poll(expireWatch.ID, PRSnapshot{Number: 33, HeadSHA: "aaaa", ChecksPending: 1}, 1)
	if err != nil {
		t.Fatalf("Poll(expired) = %v", err)
	}
	if after.State != WatchStateStopped || after.StopReason != WatchStopExpired {
		t.Fatalf("watch after the ttl = %+v", after)
	}
}

func TestPRWatchStopsWithItsSession(t *testing.T) {
	now := time.Date(2027, 5, 1, 10, 0, 0, 0, time.UTC)
	board := NewPRWatchBoard(fixedTestClock(now), nil)
	for _, number := range []int{41, 42} {
		if _, err := board.OptIn(watchRequest("session-1", number)); err != nil {
			t.Fatalf("OptIn(%d) = %v", number, err)
		}
	}
	if _, err := board.OptIn(watchRequest("session-2", 43)); err != nil {
		t.Fatalf("OptIn(session-2) = %v", err)
	}
	stopped := board.StopSession("session-1")
	if len(stopped) != 2 {
		t.Fatalf("stopped = %d watches, want 2", len(stopped))
	}
	for _, watch := range stopped {
		if watch.State != WatchStateStopped || watch.StopReason != WatchStopSessionEnded {
			t.Fatalf("watch = %+v, want stopped when its session ended", watch)
		}
	}
	all := board.Watches()
	if len(all) != 3 {
		t.Fatalf("watches = %d, want 3", len(all))
	}
	for _, watch := range all {
		if watch.SessionID == "session-2" && watch.State != WatchStateWatching {
			t.Fatalf("the other session's watch must keep watching: %+v", watch)
		}
	}
	if _, err := board.Stop(all[0].ID, "session-2", ""); !errors.Is(err, ErrWatchOwned) {
		t.Fatalf("stopping another session's watch = %v, want ErrWatchOwned", err)
	}
	if _, err := board.Stop(all[2].ID, "session-2", ""); err != nil {
		t.Fatalf("stopping its own watch = %v", err)
	}
	if _, err := board.Stop("watch-missing", "", ""); !errors.Is(err, ErrWatchNotFound) {
		t.Fatalf("stopping an unknown watch = %v, want ErrWatchNotFound", err)
	}
}
