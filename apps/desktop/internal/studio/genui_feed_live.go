package studio

import (
	"context"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Snapshot retry policy.
const (
	// genuiSnapshotRetryBase is the wait after the first failed snapshot pull.
	// It doubles per failure up to the cap, so a host that is restarting is not
	// hammered and a window that lost it notices it is back quickly.
	genuiSnapshotRetryBase = 250 * time.Millisecond
	// genuiSnapshotRetryCap is the longest wait between two pulls.
	genuiSnapshotRetryCap = 8 * time.Second
	// genuiSnapshotRetryLimit is how many pulls in a row may fail before the
	// window stops asking. A cursor reset starts the budget over, because the
	// host talking again is what a retry was waiting for.
	genuiSnapshotRetryLimit = 5
)

// genuiSnapshotResult is one answered genui.snapshot, tagged with the
// generation of the request that asked for it.
type genuiSnapshotResult struct {
	generation int64
	snapshot   protocol.GenUISnapshot
	err        error
}

// genuiSync orders the GenUI event stream against the snapshots it pulls.
//
// The stream keeps delivering while a pull is in flight, and a snapshot the
// host took before it emitted an event disagrees with that event: applying the
// snapshot blindly would drop the card the event just added, or rewind the
// content of one the stream already patched. So everything that touches the
// feed runs on this one goroutine with the events buffered while a pull is in
// flight, and it replays them on top of the snapshot the moment it lands, which
// is the order the host produced them in.
//
// Only one pull is ever in flight. A request that arrives while one is running
// takes a newer generation, and the answer of the pull it overtook is dropped:
// the newest request names the state the window wants.
type genuiSync struct {
	m *Model
	// pull asks the host for one snapshot. It runs off the sync goroutine, one
	// call at a time.
	pull func(ctx context.Context) (protocol.GenUISnapshot, error)
	// results carries the answers of the pulls in flight.
	results chan genuiSnapshotResult
	// retryBase, retryCap and retryLimit are the snapshot retry policy.
	retryBase  time.Duration
	retryCap   time.Duration
	retryLimit int

	// generation names the snapshot the window wants. Every request bumps it.
	generation int64
	// pullInFlight reports whether a pull waits for its answer, wantPull
	// whether a fresh snapshot was asked for since.
	pullInFlight bool
	wantPull     bool
	// pending holds the stream events that arrived while a pull was in flight.
	pending []daemonlink.Event
	// retries counts the pulls that failed since the last applied snapshot.
	retries int
}

// newGenUISync makes a sync that pulls snapshots through pull.
func newGenUISync(m *Model, pull func(context.Context) (protocol.GenUISnapshot, error)) *genuiSync {
	return &genuiSync{
		m:          m,
		pull:       pull,
		results:    make(chan genuiSnapshotResult, 1),
		retryBase:  genuiSnapshotRetryBase,
		retryCap:   genuiSnapshotRetryCap,
		retryLimit: genuiSnapshotRetryLimit,
	}
}

// startGenUIFeed follows the GenUI transport events of a live window and keeps
// the artifact feed in step with the daemon.
//
// Nothing else in the desktop subscribes to GenUI, so this is the window's only
// source of artifacts. The feed is aligned with a snapshot before the stream is
// read, and again whenever the stream reports that the host restarted or that a
// patch no longer lines up with a revision: the snapshot is the only state the
// window and the host are guaranteed to agree on.
func (m *Model) startGenUIFeed(ctx context.Context, link *daemonlink.Link) {
	if m.genui == nil || link == nil || m.live.genuiStarted {
		return
	}
	m.live.genuiStarted = true
	streamCtx, cancel := context.WithCancel(ctx)
	m.live.genuiCancel = cancel
	_, afterSeq := m.genui.Cursor()
	// One pending resync at a time: a burst of cursor resets collapses into a
	// single pull, and the stream never blocks on the pull.
	resync := make(chan struct{}, 1)
	requestResync := func() {
		select {
		case resync <- struct{}{}:
		default:
		}
	}
	events := link.SubscribeStream(streamCtx, daemonlink.StreamOptions{
		AfterSeq: afterSeq,
		OnCursorReset: func(reset daemonlink.EventCursorReset) {
			// The host restarted, so everything the window holds came from a
			// boot that is gone: the feed marks it dead at once, and nothing
			// the new boot streams is compared with a revision of the old one
			// until the snapshot lands.
			m.genui.InvalidateBoot(reset.BootID)
			requestResync()
		},
	})
	sync := newGenUISync(m, func(ctx context.Context) (protocol.GenUISnapshot, error) {
		requestCtx, cancel := context.WithTimeout(ctx, daemonlink.DefaultTimeout)
		defer cancel()
		return link.GenUISnapshot(requestCtx, protocol.GenUISnapshotRequest{})
	})
	go sync.run(streamCtx, events, resync)
}

// run is the sync's only goroutine: it folds the stream's events into the feed
// and pulls the snapshots the stream asks for, in the order the host produced
// them. It returns when the window closes or the stream ends.
func (s *genuiSync) run(ctx context.Context, events <-chan daemonlink.Event, resync <-chan struct{}) {
	var (
		timer  *time.Timer
		retryC <-chan time.Time
	)
	stopRetry := func() {
		if timer != nil {
			timer.Stop()
		}
		retryC = nil
	}
	armRetry := func() {
		delay, ok := s.nextRetryDelay()
		if !ok {
			// The budget is spent: the window stops asking and keeps the line
			// the failed pull put in the stage footer, until the host speaks
			// again or a cursor reset starts a new budget.
			stopRetry()
			return
		}
		if timer == nil {
			timer = time.NewTimer(delay)
		} else {
			timer.Reset(delay)
		}
		retryC = timer.C
	}
	defer stopRetry()
	s.requestPull()
	s.drain(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-resync:
			s.requestPull()
		case <-retryC:
			retryC = nil
			s.requestPull()
		case ev, ok := <-events:
			if !ok {
				return
			}
			if s.pullInFlight {
				// A snapshot is on its way: the event waits for it and is
				// replayed on top of it, so the two can never land backwards.
				s.pending = append(s.pending, ev)
				break
			}
			if s.m.applyGenUIEvent(ev) {
				s.requestPull()
			}
		case res := <-s.results:
			s.pullInFlight = false
			if res.generation != s.generation {
				// A newer pull was asked for while this one was running: its
				// answer is the one the window wants, so this one is dropped.
				break
			}
			if failure := s.install(res); failure.key != "" {
				s.m.statusOnUI(failure.key, failure.args...)
				armRetry()
			} else {
				s.retries = 0
				stopRetry()
			}
			// Whatever the stream delivered while the pull was in flight is the
			// newest thing the host said: it goes on top of the snapshot.
			s.replay()
		}
		s.drain(ctx)
	}
}

// requestPull asks the host for a fresh snapshot and takes the generation the
// answer has to carry to still be wanted.
func (s *genuiSync) requestPull() {
	s.generation++
	s.wantPull = true
}

// drain starts the pull the window waits for, when the next one is due: only
// one is ever in flight.
func (s *genuiSync) drain(ctx context.Context) {
	if s.pullInFlight || !s.wantPull {
		return
	}
	s.wantPull = false
	s.pullInFlight = true
	generation := s.generation
	go func() {
		snapshot, err := s.pull(ctx)
		select {
		case s.results <- genuiSnapshotResult{generation: generation, snapshot: snapshot, err: err}:
		case <-ctx.Done():
		}
	}()
}

// install applies one answered snapshot and mirrors the open session's cards
// into the transcript. It returns the line to show the user when the snapshot
// could not be used, and "" when it was applied.
type statusLine struct {
	key  string
	args []any
}

func (s *genuiSync) install(res genuiSnapshotResult) statusLine {
	if res.err != nil {
		return statusLine{"GenUI snapshot failed: %s", []any{res.err.Error()}}
	}
	if err := res.snapshot.Validate(); err != nil {
		return statusLine{"GenUI snapshot rejected: %s", []any{err.Error()}}
	}
	applied, stale, dropped := s.m.genui.ApplySnapshot(res.snapshot)
	if !applied {
		if stale {
			// The stream is ahead of this snapshot: the window asks for a
			// fresher one rather than rewinding the cards it already painted.
			return statusLine{key: "GenUI snapshot was behind the stream"}
		}
		return statusLine{key: "GenUI snapshot was not applied"}
	}
	s.m.postToUI(func() {
		for _, artifactID := range dropped {
			// The host no longer serves it, so nothing of it may survive to a
			// card that takes the same id later.
			s.m.forgetArtifact(artifactID)
		}
		s.m.syncConversationArtifacts()
		// A snapshot can add and drop surfaces at once, so the deck is
		// reconciled against the whole feed rather than one event at a time.
		s.m.syncFeedDeckArtifacts()
		s.m.refresh()
	})
	return statusLine{}
}

// replay applies the events that waited for the pull that just landed. An event
// that no longer lines up with the snapshot asks for a fresh one in its turn.
func (s *genuiSync) replay() {
	pending := s.pending
	s.pending = nil
	for _, ev := range pending {
		if s.m.applyGenUIEvent(ev) {
			s.requestPull()
		}
	}
}

// nextRetryDelay is the backoff after one failed snapshot: it doubles from the
// base up to the cap, and the limit ends the budget.
func (s *genuiSync) nextRetryDelay() (time.Duration, bool) {
	if s.retries >= s.retryLimit {
		return 0, false
	}
	delay := s.retryBase << s.retries
	if delay > s.retryCap || delay <= 0 {
		delay = s.retryCap
	}
	s.retries++
	return delay, true
}

// statusOnUI shows a line in the stage footer from the thread that owns it: the
// sync goroutine never writes a signal the view is bound to. The feed fails and
// tries again by itself, so its line replaces no other one: that may say what
// became of something the user just did.
func (m *Model) statusOnUI(key string, args ...any) {
	m.postToUI(func() {
		message := m.tf(key, args...)
		if shown := m.status.Peek(); shown == "" || shown == m.live.genuiStatus {
			m.live.genuiStatus = message
			m.status.Set(message)
		}
	})
}

// applyGenUIEvent folds one transport event into the feed and reports whether
// the feed needs a fresh snapshot because it lost a revision.
//
// It runs on the sync goroutine: the feed is safe to mutate there, and the
// transcript and the render follow on the UI thread.
func (m *Model) applyGenUIEvent(ev daemonlink.Event) bool {
	if ev.Type == protocol.EventLogTruncatedType {
		return true
	}
	switch protocol.GenUIEventType(ev.Type) {
	case protocol.GenUIEventArtifactUpserted:
		var artifact protocol.UIArtifact
		if err := decodeJSON(ev.Payload, &artifact); err != nil {
			m.statusOnUI("GenUI artifact event rejected: %s", err.Error())
			return false
		}
		m.genui.AdvanceCursor(ev.BootID, ev.Seq)
		if !m.genui.Upsert(ev.BootID, artifact) {
			return false
		}
		m.postToUI(func() {
			m.syncConversationArtifacts()
			// A surface the host published reaches the deck on the same frame,
			// so a patch that follows lands on the revision it was cut from.
			m.adoptFeedDeckArtifact(artifact)
			m.refresh()
		})
		return false
	case protocol.GenUIEventArtifactPatched:
		var patched protocol.UIArtifactPatched
		if err := decodeJSON(ev.Payload, &patched); err != nil {
			m.statusOnUI("GenUI patch event rejected: %s", err.Error())
			return false
		}
		m.genui.AdvanceCursor(ev.BootID, ev.Seq)
		applied, needSnapshot := m.genui.ApplyPatch(ev.BootID, patched)
		if needSnapshot {
			m.genui.NoteResync()
			return true
		}
		if applied {
			m.postToUI(func() {
				m.syncConversationArtifacts()
				m.applyFeedDeckPatch(patched)
				m.refresh()
			})
		}
		return false
	case protocol.GenUIEventArtifactClosed:
		var closed protocol.UIArtifactClosed
		if err := decodeJSON(ev.Payload, &closed); err != nil {
			m.statusOnUI("GenUI close event rejected: %s", err.Error())
			return false
		}
		m.genui.AdvanceCursor(ev.BootID, ev.Seq)
		if !m.genui.Close(ev.BootID, closed.ArtifactID) {
			return false
		}
		m.postToUI(func() {
			// The host retired the card, whichever session it belonged to:
			// nothing it held may survive to a later card that reuses its id.
			m.retireFeedDeckArtifact(closed.ArtifactID)
			m.forgetArtifact(closed.ArtifactID)
			m.syncConversationArtifacts()
			m.refresh()
		})
		return false
	case protocol.GenUIEventActionResolved:
		var resolved protocol.UIActionResolved
		if err := decodeJSON(ev.Payload, &resolved); err != nil {
			m.statusOnUI("GenUI action event rejected: %s", err.Error())
			return false
		}
		m.genui.AdvanceCursor(ev.BootID, ev.Seq)
		m.genui.Resolve(resolved)
		if genuiResolvedFreesDecision(resolved.Status) {
			// The host refused the action the user took on an approval, so the
			// decision the card previewed is not real: the request id names the
			// card and the approval it has to be cleared from.
			if artifactID, approvalID, ok := m.genui.DispatchedAction(resolved.RequestID); ok && approvalID != "" {
				m.postToUI(func() {
					m.genuiState.Artifact(artifactID).ClearDecision(approvalID)
					// The card painted that decision, so it has to rebuild to
					// stop painting it.
					m.stream.bumpDecisions()
					m.refresh()
				})
			}
		}
		return false
	case protocol.GenUIEventIntellectDirective:
		// An Intellect finding rides the same stream as the cards. The daemon
		// graded it; the controller decides what the window may do with that
		// grade, so the directive is handed over on the UI goroutine and
		// nothing about it is decided here.
		var directive protocol.IntellectDirective
		if err := decodeJSON(ev.Payload, &directive); err != nil {
			m.statusOnUI("Intellect directive rejected: %s", err.Error())
			return false
		}
		m.genui.AdvanceCursor(ev.BootID, ev.Seq)
		m.postToUI(func() { m.applyIntellectDirective(directive) })
		return false
	default:
		// The remaining GenUI events address the deck, not the transcript.
		return false
	}
}

// genuiResolvedFreesDecision reports whether an action outcome frees the local
// approval decision that was waiting for it. A denial, an error or a session
// that was not active all mean nothing the user asked for was applied, so the
// card reads the host's status again and accepts a retry.
func genuiResolvedFreesDecision(status protocol.UIActionAckStatus) bool {
	switch status {
	case protocol.UIActionAckDenied, protocol.UIActionAckError, protocol.UIActionAckSessionInactive:
		return true
	default:
		return false
	}
}

// postToUI hands work to the main thread, running it inline when no window is
// mounted, as in a headless render.
func (m *Model) postToUI(fn func()) {
	if post := m.post; post != nil {
		post(fn)
		return
	}
	fn()
}

// forgetArtifact releases every piece of window state that belongs to one
// artifact: its component state, its rendered view and its transcript entry.
// The host stopped serving it, so a card that takes the same id later starts
// from nothing instead of inheriting a draft or a decision of the old one.
func (m *Model) forgetArtifact(artifactID string) {
	if artifactID == "" {
		return
	}
	if m.genuiState != nil {
		m.genuiState.Forget(artifactID)
	}
	if m.stream != nil {
		m.stream.forgetCard(artifactID)
	}
	if m.shell != nil {
		m.shell.Stage().Conversation().CloseUIArtifact(artifactID)
	}
}

// syncConversationArtifacts mirrors the inline GenUI artifacts of the open
// session into the conversation transcript: every artifact the feed serves for
// this session is installed or refreshed at the revision it reached, and every
// card the feed no longer serves leaves the stream.
func (m *Model) syncConversationArtifacts() {
	if m.genui == nil {
		return
	}
	conversation := m.shell.Stage().Conversation()
	var inline []protocol.UIArtifact
	if session := m.openSessionID(); session != "" {
		// An empty session means the stream is showing no conversation at all,
		// which is not the same as showing every session's cards.
		inline = m.genui.Inline(session)
	}
	served := make(map[string]bool, len(inline))
	for _, artifact := range inline {
		served[artifact.ID] = true
		conversation.UpsertUIArtifact(artifact.ID, artifact.Title, artifact.Revision)
	}
	for _, entry := range conversation.Artifacts() {
		if served[entry.ArtifactID] {
			continue
		}
		if _, held := m.genui.Artifact(entry.ArtifactID); held {
			// Another session's card: it leaves this transcript but keeps its
			// component state for when that session is opened again.
			conversation.CloseUIArtifact(entry.ArtifactID)
			continue
		}
		m.forgetArtifact(entry.ArtifactID)
	}
}

// openSessionID names the session whose transcript the window shows, and an
// empty id when it shows none. A live window follows the selected session; a
// demo window shows the first demo session for its project channels and no
// session while the rail is on bot direct messages.
func (m *Model) openSessionID() string {
	if m.mode == ModeLive {
		return m.live.session
	}
	if m.shell.Rail().Mode() == rail.ModeBotDM {
		return ""
	}
	if m.isSession(m.live.session) {
		return m.live.session
	}
	if len(m.demo.Sessions) > 0 {
		return m.demo.Sessions[0].ID
	}
	return ""
}
