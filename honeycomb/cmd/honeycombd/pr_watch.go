package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/mergetrain"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// A pull request watch is background babysitting one session opted in to: the
// daemon polls the forge while the session stays asleep, wakes it with one of
// the six events and stops on a stop condition. It shares the pull request
// state machine of the merge train, so a pull request the train queued is never
// babysat twice.
const (
	// watchBaseTokens is what one poll costs before the size of the answer counts.
	watchBaseTokens = 250
	// watchLookupTimeout bounds one question to the merge train of this boot.
	watchLookupTimeout = 2 * time.Second
)

// prWatchService is the PR babysitter of this boot: the watch board and the
// polling loops of the watches that run.
type prWatchService struct {
	s     *mergeTrainService
	d     *Daemon
	board *orchestrator.PRWatchBoard

	mu     sync.Mutex
	loops  map[string]context.CancelFunc
	wg     sync.WaitGroup
	closed bool
}

// newPRWatchService builds the watch board of a merge train service.
func newPRWatchService(s *mergeTrainService) *prWatchService {
	service := &prWatchService{s: s, loops: map[string]context.CancelFunc{}}
	if s != nil {
		service.d = s.d
	}
	var clock orchestrator.Clock
	if service.d != nil {
		clock = service.d.now
	}
	service.board = orchestrator.NewPRWatchBoard(clock, service)
	return service
}

// TrainOwns reports whether the merge train of this computer took a pull
// request over, which is the one state the watch and the train share.
func (w *prWatchService) TrainOwns(repo string, number int) bool {
	if w == nil || w.s == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), watchLookupTimeout)
	defer cancel()
	return w.s.trainOwns(ctx, repo, number)
}

// start opts a session in to watch one pull request and starts its polling loop.
func (w *prWatchService) start(ctx context.Context, in client.PRWatchStartParams) (orchestrator.Watch, error) {
	if w == nil || w.board == nil {
		return orchestrator.Watch{}, refused(errors.New("this daemon has no pull request watcher"))
	}
	watch, err := w.board.OptIn(orchestrator.WatchRequest{
		WatchID:         in.WatchID,
		SessionID:       in.SessionID,
		ParentSessionID: in.ParentSessionID,
		Tier:            protocol.AgentTier(strings.TrimSpace(in.Tier)),
		Repo:            in.Repo,
		Number:          in.Number,
		HeadSHA:         in.HeadSHA,
		PRURL:           in.PRURL,
		OptIn:           in.OptIn,
		Limits: orchestrator.WatchLimits{
			MaxPolls:     in.MaxPolls,
			MaxTokens:    in.MaxTokens,
			PollInterval: time.Duration(in.PollSeconds) * time.Second,
		},
	})
	if err != nil {
		switch {
		case errors.Is(err, orchestrator.ErrWatchOptIn), errors.Is(err, orchestrator.ErrWatchFromSubagent), errors.Is(err, orchestrator.ErrWatchOwned):
			return orchestrator.Watch{}, invalidParams("%v", err)
		default:
			return orchestrator.Watch{}, internalError(err)
		}
	}
	if watch.State == orchestrator.WatchStateWatching {
		w.beginLoop(ctx, watch)
	}
	return watch, nil
}

// stop ends one watch at the request of its session and stops its polling loop.
func (w *prWatchService) stop(watchID, sessionID string) (orchestrator.Watch, error) {
	if w == nil || w.board == nil {
		return orchestrator.Watch{}, refused(errors.New("this daemon has no pull request watcher"))
	}
	watch, err := w.board.Stop(watchID, sessionID, orchestrator.WatchStopRequested)
	if err != nil {
		if errors.Is(err, orchestrator.ErrWatchNotFound) {
			return orchestrator.Watch{}, notFound("no watch %q is running", watchID)
		}
		return orchestrator.Watch{}, invalidParams("%v", err)
	}
	w.stopLoop(watch.ID)
	return watch, nil
}

// close stops every polling loop and waits for the ones in flight.
func (w *prWatchService) close() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.closed = true
	for id, cancel := range w.loops {
		cancel()
		delete(w.loops, id)
	}
	w.mu.Unlock()
	w.wg.Wait()
}

func (w *prWatchService) beginLoop(parent context.Context, watch orchestrator.Watch) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if _, running := w.loops[watch.ID]; running {
		w.mu.Unlock()
		return
	}
	if parent == nil || parent.Err() != nil {
		parent = context.Background()
	}
	loop, cancel := context.WithCancel(parent)
	w.loops[watch.ID] = cancel
	w.wg.Add(1)
	w.mu.Unlock()
	go func() {
		defer w.wg.Done()
		defer func() {
			w.mu.Lock()
			delete(w.loops, watch.ID)
			w.mu.Unlock()
		}()
		w.run(loop, watch)
	}()
}

func (w *prWatchService) stopLoop(id string) {
	w.mu.Lock()
	cancel := w.loops[id]
	delete(w.loops, id)
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// run polls one watch until it stops, its loop is cancelled or its context ends.
func (w *prWatchService) run(ctx context.Context, watch orchestrator.Watch) {
	interval := watch.Limits.PollInterval
	if interval <= 0 {
		interval = orchestrator.DefaultWatchLimits().PollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !w.pollOnce(ctx, watch.ID) {
				return
			}
		}
	}
}

// pollOnce reads the pull request once, folds the snapshot into the watch and
// wakes the watching session with every event of the poll.
func (w *prWatchService) pollOnce(ctx context.Context, watchID string) bool {
	current, ok := w.board.Watch(watchID)
	if !ok || current.State != orchestrator.WatchStateWatching {
		return false
	}
	snapshot, tokens, err := w.snapshot(ctx, current)
	if err != nil {
		if w.d != nil {
			w.d.logger.Warn("a pull request watch could not read the pull request", "watch", watchID, "error", err)
		}
		// A forge that cannot be reached still spends one poll, so a broken
		// forge stops a watch at its poll budget instead of looping forever.
		_, _, pollErr := w.board.Poll(watchID, orchestrator.PRSnapshot{
			Repo: current.Repo, Number: current.Number, HeadSHA: current.HeadSHA,
		}, watchBaseTokens)
		return pollErr == nil
	}
	next, events, err := w.board.Poll(watchID, snapshot, tokens)
	if errors.Is(err, orchestrator.ErrWatchStopped) {
		return false
	}
	if err != nil {
		if w.d != nil {
			w.d.logger.Warn("a pull request watch could not fold a poll", "watch", watchID, "error", err)
		}
		return false
	}
	for _, event := range events {
		w.publish(next, event)
	}
	return next.State == orchestrator.WatchStateWatching
}

func (w *prWatchService) publish(watch orchestrator.Watch, event orchestrator.WatchEvent) {
	if w == nil || w.d == nil {
		return
	}
	w.d.publish(client.EventPRWatchEvent, client.PRWatchEvent{
		WatchID:   watch.ID,
		Kind:      event.Kind,
		At:        event.At,
		HeadSHA:   event.HeadSHA,
		Detail:    event.Detail,
		SessionID: watch.SessionID,
		Repo:      watch.Repo,
		Number:    watch.Number,
	})
}

// snapshot reads the pull request and its checks through the forge driver the
// merge train asks, and counts the tokens the answer costs.
func (w *prWatchService) snapshot(ctx context.Context, watch orchestrator.Watch) (orchestrator.PRSnapshot, int, error) {
	if w == nil || w.s == nil || w.s.forge == nil {
		return orchestrator.PRSnapshot{}, 0, errors.New("no forge driver is available")
	}
	pr, err := w.s.forge.PullRequest(ctx, watch.Repo, watch.Number)
	if err != nil {
		return orchestrator.PRSnapshot{}, 0, err
	}
	snapshot := orchestrator.PRSnapshot{
		Repo:    watch.Repo,
		Number:  watch.Number,
		HeadSHA: strings.ToLower(strings.TrimSpace(pr.HeadSHA)),
	}
	switch strings.ToLower(strings.TrimSpace(pr.State)) {
	case mergetrain.PRStateMerged:
		snapshot.Merged = true
	case mergetrain.PRStateClosed:
		snapshot.Closed = true
	}
	tokens := watchBaseTokens
	if snapshot.Merged || snapshot.Closed {
		return snapshot, tokens, nil
	}
	checks, err := w.s.forge.Checks(ctx, watch.Repo, snapshot.HeadSHA)
	if err != nil {
		return orchestrator.PRSnapshot{}, 0, err
	}
	for _, check := range checks {
		tokens += (len(check.Name) + len(check.Conclusion)) / 4
		switch strings.ToLower(strings.TrimSpace(check.Conclusion)) {
		case mergetrain.CheckSuccess, mergetrain.CheckNeutral, mergetrain.CheckSkipped:
			snapshot.ChecksPassed++
		case "":
			snapshot.ChecksPending++
		default:
			if strings.EqualFold(strings.TrimSpace(check.Status), "completed") {
				snapshot.ChecksFailed++
			} else {
				snapshot.ChecksPending++
			}
		}
	}
	// A pull request the forge reports as blocked while its checks are green is
	// waiting on a review, which is the one review state the forge driver shows.
	if !snapshot.Merged && !snapshot.Closed && snapshot.ChecksPassed > 0 && snapshot.ChecksFailed == 0 && snapshot.ChecksPending == 0 && !pr.Mergeable {
		if strings.EqualFold(strings.TrimSpace(pr.MergeState), "blocked") {
			snapshot.ReviewRequested = true
		}
	}
	return snapshot, tokens, nil
}

// prWatchView renders one watch as the control plane surface shows it.
func prWatchView(watch orchestrator.Watch) client.PRWatchView {
	view := client.PRWatchView{
		ID:         watch.ID,
		SessionID:  watch.SessionID,
		Repo:       watch.Repo,
		Number:     watch.Number,
		HeadSHA:    watch.HeadSHA,
		PRURL:      watch.PRURL,
		State:      watch.State,
		StopReason: watch.StopReason,
		Polls:      watch.Polls,
		TokensUsed: watch.TokensUsed,
		MaxPolls:   watch.Limits.MaxPolls,
		MaxTokens:  watch.Limits.MaxTokens,
		StartedAt:  watch.StartedAt,
		UpdatedAt:  watch.UpdatedAt,
		StoppedAt:  watch.StoppedAt,
	}
	for _, event := range watch.Events {
		view.Events = append(view.Events, client.PRWatchEvent{
			WatchID:   watch.ID,
			Kind:      event.Kind,
			At:        event.At,
			HeadSHA:   event.HeadSHA,
			Detail:    event.Detail,
			SessionID: watch.SessionID,
			Repo:      watch.Repo,
			Number:    watch.Number,
		})
	}
	return view
}

// handlePRWatchStart answers pr.watch.start: one session opts in to watch one
// pull request and gets the watch back as it stands.
func (d *Daemon) handlePRWatchStart(ctx context.Context, params json.RawMessage) (any, error) {
	var in client.PRWatchStartParams
	if err := decodeParams(params, &in); err != nil {
		return nil, err
	}
	watch, err := d.mergeTrain.watcher.start(ctx, in)
	if err != nil {
		return nil, err
	}
	return prWatchView(watch), nil
}

// handlePRWatchStatus answers pr.watch.status with every watch of this boot.
func (d *Daemon) handlePRWatchStatus(_ context.Context, _ json.RawMessage) (any, error) {
	watches := d.mergeTrain.watcher.board.Watches()
	out := client.PRWatchList{Watches: make([]client.PRWatchView, 0, len(watches))}
	for _, watch := range watches {
		out.Watches = append(out.Watches, prWatchView(watch))
	}
	return out, nil
}

// handlePRWatchStop answers pr.watch.stop: the session that opted in ends its
// watch, and the watch reports why it stopped.
func (d *Daemon) handlePRWatchStop(_ context.Context, params json.RawMessage) (any, error) {
	var in client.PRWatchStopParams
	if err := decodeParams(params, &in); err != nil {
		return nil, err
	}
	watch, err := d.mergeTrain.watcher.stop(in.WatchID, in.SessionID)
	if err != nil {
		return nil, err
	}
	return prWatchView(watch), nil
}
