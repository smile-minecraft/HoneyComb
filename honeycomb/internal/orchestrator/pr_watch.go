package orchestrator

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The PR watch is the babysitter half of the pull request state machine the
// merge train already owns. A session opts in to watch one pull request: it is
// woken by six events and stops when a stop condition is reached, and a pull
// request the merge train took over is never babysat twice. L3 subagents never
// watch: the L2 lead that launched them watches on their behalf.
const (
	// WatchEventChecksPassed wakes the session when the checks of the head pass.
	WatchEventChecksPassed = "checks-passed"
	// WatchEventChecksFailed wakes the session when a check of the head fails.
	WatchEventChecksFailed = "checks-failed"
	// WatchEventReviewRequired wakes the session when the pull request waits on a review.
	WatchEventReviewRequired = "review-required"
	// WatchEventChangesRequested wakes the session when a reviewer asked for changes.
	WatchEventChangesRequested = "changes-requested"
	// WatchEventMerged wakes the session when the pull request landed.
	WatchEventMerged = "merged"
	// WatchEventClosed wakes the session when the pull request closed without landing.
	WatchEventClosed = "closed"
)

// WatchEventKinds lists the six events that wake a watching session.
func WatchEventKinds() []string {
	return []string{
		WatchEventChecksPassed,
		WatchEventChecksFailed,
		WatchEventReviewRequired,
		WatchEventChangesRequested,
		WatchEventMerged,
		WatchEventClosed,
	}
}

// Watch states and the reasons a watch stops.
const (
	WatchStateWatching = "watching"
	WatchStateStopped  = "stopped"

	WatchStopRequested          = "requested"
	WatchStopMerged             = "merged"
	WatchStopClosed             = "closed"
	WatchStopMaxPolls           = "max-polls"
	WatchStopTokenBudget        = "token-budget"
	WatchStopExpired            = "expired"
	WatchStopSessionEnded       = "session-ended"
	WatchStopMergeTrainTakeover = "merge-train-takeover"
)

var (
	// ErrWatchOptIn reports a watch nobody asked for. Watching costs tokens, so
	// it stays off until a session opts in.
	ErrWatchOptIn = errors.New("orchestrator: a watch needs an explicit opt-in")
	// ErrWatchFromSubagent reports a subagent that tried to watch. Its parent
	// session watches instead.
	ErrWatchFromSubagent = errors.New("orchestrator: a subagent never watches; its parent session does")
	// ErrWatchOwned reports a pull request another session already babysits.
	ErrWatchOwned = errors.New("orchestrator: the pull request is already watched by another session")
	// ErrWatchNotFound reports a watch identifier the board does not know.
	ErrWatchNotFound = errors.New("orchestrator: watch not found")
	// ErrWatchStopped reports a poll of a watch that already stopped.
	ErrWatchStopped = errors.New("orchestrator: watch already stopped")
)

// WatchLimits bounds what one watch may spend. Every field has a default, so a
// caller only names what it wants to tighten.
type WatchLimits struct {
	MaxPolls     int
	MaxTokens    int
	PollInterval time.Duration
	TTL          time.Duration
}

// DefaultWatchLimits is what a watch spends when the caller left the limits open.
func DefaultWatchLimits() WatchLimits {
	return WatchLimits{
		MaxPolls:     60,
		MaxTokens:    40000,
		PollInterval: 30 * time.Second,
		TTL:          2 * time.Hour,
	}
}

func (l WatchLimits) normalized() WatchLimits {
	defaults := DefaultWatchLimits()
	if l.MaxPolls <= 0 {
		l.MaxPolls = defaults.MaxPolls
	}
	if l.MaxTokens <= 0 {
		l.MaxTokens = defaults.MaxTokens
	}
	if l.PollInterval <= 0 {
		l.PollInterval = defaults.PollInterval
	}
	if l.TTL <= 0 {
		l.TTL = defaults.TTL
	}
	return l
}

// Watch is one session watching one pull request.
type Watch struct {
	ID         string
	SessionID  string
	Repo       string
	Number     int
	HeadSHA    string
	PRURL      string
	State      string
	StopReason string
	Polls      int
	TokensUsed int
	Limits     WatchLimits
	Events     []WatchEvent
	StartedAt  time.Time
	UpdatedAt  time.Time
	StoppedAt  *time.Time
}

// WatchEvent is one wake-up event of a watch.
type WatchEvent struct {
	Kind    string
	At      time.Time
	HeadSHA string
	Detail  string
}

// PRSnapshot is what one poll of a pull request found.
type PRSnapshot struct {
	Repo             string
	Number           int
	HeadSHA          string
	Merged           bool
	Closed           bool
	ChecksPassed     int
	ChecksFailed     int
	ChecksPending    int
	ReviewRequested  bool
	ChangesRequested bool
}

// WatchRequest asks the board to watch one pull request from one session.
type WatchRequest struct {
	WatchID         string
	SessionID       string
	ParentSessionID string
	Tier            protocol.AgentTier
	Repo            string
	Number          int
	HeadSHA         string
	PRURL           string
	OptIn           bool
	Limits          WatchLimits
}

// MergeTrainLookup reports whether the merge train of this computer took a pull
// request over. The watch board asks it before it starts watching and on every
// poll, so a pull request the train owns is never babysat twice.
type MergeTrainLookup interface {
	TrainOwns(repo string, number int) bool
}

type watchRecord struct {
	watch       Watch
	fired       map[string]bool
	lastCheck   string
	lastHead    string
	reviewOpen  bool
	changesOpen bool
	deadline    time.Time
}

// PRWatchBoard is the state machine of every watch of one computer. It shares
// the pull request identity with the merge train: the same repo and number name
// the same pull request in both.
type PRWatchBoard struct {
	mu         sync.Mutex
	clock      Clock
	mergeTrain MergeTrainLookup
	watches    map[string]*watchRecord
	order      []string
	next       int
}

// NewPRWatchBoard builds an empty watch board. A nil clock reads the wall
// clock; a nil merge train means no train can take a pull request over.
func NewPRWatchBoard(clock Clock, mergeTrain MergeTrainLookup) *PRWatchBoard {
	if clock == nil {
		clock = time.Now
	}
	return &PRWatchBoard{clock: clock, mergeTrain: mergeTrain, watches: map[string]*watchRecord{}}
}

func (b *PRWatchBoard) now() time.Time {
	if b == nil || b.clock == nil {
		return time.Now().UTC()
	}
	return b.clock().UTC()
}

func (b *PRWatchBoard) owns(repo string, number int) bool {
	if b == nil || b.mergeTrain == nil {
		return false
	}
	return b.mergeTrain.TrainOwns(strings.TrimSpace(repo), number)
}

// OptIn starts watching one pull request from one session. The session opts in
// explicitly, a subagent is refused, a pull request another session watches is
// refused, and a pull request the merge train owns is returned stopped with the
// merge-train-takeover reason instead of being watched twice.
func (b *PRWatchBoard) OptIn(req WatchRequest) (Watch, error) {
	if b == nil {
		return Watch{}, errors.New("orchestrator: nil watch board")
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		return Watch{}, fmt.Errorf("%w: sessionId is required", ErrWatchOptIn)
	}
	if !req.OptIn {
		return Watch{}, fmt.Errorf("%w: watching costs tokens, so the session has to ask for it", ErrWatchOptIn)
	}
	if req.Tier == protocol.TierSubagent || strings.TrimSpace(req.ParentSessionID) != "" {
		return Watch{}, ErrWatchFromSubagent
	}
	repo := strings.TrimSpace(req.Repo)
	if repo == "" {
		return Watch{}, fmt.Errorf("%w: repo is required", ErrWatchOptIn)
	}
	if req.Number <= 0 {
		return Watch{}, fmt.Errorf("%w: pull request number %d is not valid", ErrWatchOptIn, req.Number)
	}
	at := b.now()
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, record := range b.watches {
		if record.watch.State != WatchStateWatching {
			continue
		}
		if record.watch.Repo == repo && record.watch.Number == req.Number {
			if record.watch.SessionID == sessionID {
				return cloneWatch(record.watch), nil
			}
			return Watch{}, fmt.Errorf("%w: %s watches %s#%d", ErrWatchOwned, record.watch.SessionID, repo, req.Number)
		}
	}
	id := strings.TrimSpace(req.WatchID)
	if id == "" {
		b.next++
		id = fmt.Sprintf("watch-%d", b.next)
	}
	if _, exists := b.watches[id]; exists {
		return Watch{}, fmt.Errorf("%w: watch %q already exists", ErrWatchOwned, id)
	}
	limits := req.Limits.normalized()
	watch := Watch{
		ID:        id,
		SessionID: sessionID,
		Repo:      repo,
		Number:    req.Number,
		HeadSHA:   strings.ToLower(strings.TrimSpace(req.HeadSHA)),
		PRURL:     strings.TrimSpace(req.PRURL),
		State:     WatchStateWatching,
		Limits:    limits,
		StartedAt: at,
		UpdatedAt: at,
	}
	record := &watchRecord{
		watch:    watch,
		fired:    map[string]bool{},
		lastHead: watch.HeadSHA,
		deadline: at.Add(limits.TTL),
	}
	if b.owns(repo, req.Number) {
		stopped := at
		record.watch.State = WatchStateStopped
		record.watch.StopReason = WatchStopMergeTrainTakeover
		record.watch.StoppedAt = &stopped
	}
	b.watches[id] = record
	b.order = append(b.order, id)
	return cloneWatch(record.watch), nil
}

// Poll folds one snapshot of a pull request into its watch and returns the
// events that wake the watching session. Tokens is what the poll cost; the
// token budget and the poll budget stop the watch when they run out.
func (b *PRWatchBoard) Poll(watchID string, snapshot PRSnapshot, tokens int) (Watch, []WatchEvent, error) {
	if b == nil {
		return Watch{}, nil, errors.New("orchestrator: nil watch board")
	}
	at := b.now()
	b.mu.Lock()
	defer b.mu.Unlock()
	record, ok := b.watches[strings.TrimSpace(watchID)]
	if !ok {
		return Watch{}, nil, fmt.Errorf("%w: %s", ErrWatchNotFound, watchID)
	}
	if record.watch.State != WatchStateWatching {
		return cloneWatch(record.watch), nil, ErrWatchStopped
	}
	if tokens < 0 {
		tokens = 0
	}
	record.watch.Polls++
	record.watch.TokensUsed += tokens
	record.watch.UpdatedAt = at
	if record.watch.HeadSHA == "" && strings.TrimSpace(snapshot.HeadSHA) != "" {
		record.watch.HeadSHA = strings.ToLower(strings.TrimSpace(snapshot.HeadSHA))
	}
	if b.owns(record.watch.Repo, record.watch.Number) {
		b.stopLocked(record, WatchStopMergeTrainTakeover, at)
		return cloneWatch(record.watch), nil, nil
	}
	var events []WatchEvent
	head := strings.ToLower(strings.TrimSpace(snapshot.HeadSHA))
	if head != "" && record.lastHead != "" && head != record.lastHead {
		// A new head resets the checks: the next verdict wakes the session again.
		record.lastCheck = ""
	}
	if head != "" {
		record.lastHead = head
		record.watch.HeadSHA = head
	}
	if snapshot.ReviewRequested && !record.reviewOpen {
		record.reviewOpen = true
		events = append(events, WatchEvent{Kind: WatchEventReviewRequired, At: at, HeadSHA: head, Detail: "a review is asked for"})
	} else if !snapshot.ReviewRequested {
		record.reviewOpen = false
	}
	if snapshot.ChangesRequested && !record.changesOpen {
		record.changesOpen = true
		events = append(events, WatchEvent{Kind: WatchEventChangesRequested, At: at, HeadSHA: head, Detail: "a reviewer asked for changes"})
	} else if !snapshot.ChangesRequested {
		record.changesOpen = false
	}
	verdict := checksVerdict(snapshot)
	if verdict != "" && verdict != record.lastCheck {
		record.lastCheck = verdict
		switch verdict {
		case WatchEventChecksPassed:
			events = append(events, WatchEvent{Kind: WatchEventChecksPassed, At: at, HeadSHA: head, Detail: "the checks passed"})
		case WatchEventChecksFailed:
			events = append(events, WatchEvent{Kind: WatchEventChecksFailed, At: at, HeadSHA: head, Detail: "a check failed"})
		}
	}
	if snapshot.Merged {
		events = append(events, WatchEvent{Kind: WatchEventMerged, At: at, HeadSHA: head, Detail: "the pull request landed"})
	} else if snapshot.Closed {
		events = append(events, WatchEvent{Kind: WatchEventClosed, At: at, HeadSHA: head, Detail: "the pull request closed without landing"})
	}
	for _, event := range events {
		record.fired[event.Kind] = true
		record.watch.Events = append(record.watch.Events, event)
	}
	switch {
	case snapshot.Merged:
		b.stopLocked(record, WatchStopMerged, at)
	case snapshot.Closed:
		b.stopLocked(record, WatchStopClosed, at)
	case record.watch.TokensUsed >= record.watch.Limits.MaxTokens:
		b.stopLocked(record, WatchStopTokenBudget, at)
	case record.watch.Polls >= record.watch.Limits.MaxPolls:
		b.stopLocked(record, WatchStopMaxPolls, at)
	case !at.Before(record.deadline):
		b.stopLocked(record, WatchStopExpired, at)
	}
	return cloneWatch(record.watch), append([]WatchEvent(nil), events...), nil
}

func checksVerdict(snapshot PRSnapshot) string {
	switch {
	case snapshot.ChecksPending > 0:
		return ""
	case snapshot.ChecksFailed > 0:
		return WatchEventChecksFailed
	case snapshot.ChecksPassed > 0:
		return WatchEventChecksPassed
	default:
		return ""
	}
}

func (b *PRWatchBoard) stopLocked(record *watchRecord, reason string, at time.Time) {
	if record.watch.State == WatchStateStopped {
		return
	}
	stopped := at
	record.watch.State = WatchStateStopped
	record.watch.StopReason = reason
	record.watch.StoppedAt = &stopped
	record.watch.UpdatedAt = at
}

// Stop stops one watch at the request of its session. A session stops its own
// watches only: an empty sessionID is the daemon stopping the watch itself.
func (b *PRWatchBoard) Stop(watchID, sessionID, reason string) (Watch, error) {
	if b == nil {
		return Watch{}, errors.New("orchestrator: nil watch board")
	}
	at := b.now()
	b.mu.Lock()
	defer b.mu.Unlock()
	record, ok := b.watches[strings.TrimSpace(watchID)]
	if !ok {
		return Watch{}, fmt.Errorf("%w: %s", ErrWatchNotFound, watchID)
	}
	if owner := strings.TrimSpace(sessionID); owner != "" && owner != record.watch.SessionID {
		return Watch{}, fmt.Errorf("%w: watch %s belongs to session %s", ErrWatchOwned, record.watch.ID, record.watch.SessionID)
	}
	if strings.TrimSpace(reason) == "" {
		reason = WatchStopRequested
	}
	b.stopLocked(record, reason, at)
	return cloneWatch(record.watch), nil
}

// StopSession stops every watching session of one session; it is what the
// daemon calls when the session ends.
func (b *PRWatchBoard) StopSession(sessionID string) []Watch {
	if b == nil {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	at := b.now()
	b.mu.Lock()
	defer b.mu.Unlock()
	var stopped []Watch
	for _, id := range b.order {
		record := b.watches[id]
		if record.watch.SessionID != sessionID || record.watch.State != WatchStateWatching {
			continue
		}
		b.stopLocked(record, WatchStopSessionEnded, at)
		stopped = append(stopped, cloneWatch(record.watch))
	}
	return stopped
}

// Watch returns one watch by identifier.
func (b *PRWatchBoard) Watch(watchID string) (Watch, bool) {
	if b == nil {
		return Watch{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	record, ok := b.watches[strings.TrimSpace(watchID)]
	if !ok {
		return Watch{}, false
	}
	return cloneWatch(record.watch), true
}

// Watches returns every watch in the order they were asked for.
func (b *PRWatchBoard) Watches() []Watch {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Watch, 0, len(b.order))
	for _, id := range b.order {
		if record, ok := b.watches[id]; ok {
			out = append(out, cloneWatch(record.watch))
		}
	}
	return out
}

func cloneWatch(watch Watch) Watch {
	out := watch
	out.Events = append([]WatchEvent(nil), watch.Events...)
	if watch.StoppedAt != nil {
		stopped := *watch.StoppedAt
		out.StoppedAt = &stopped
	}
	return out
}
