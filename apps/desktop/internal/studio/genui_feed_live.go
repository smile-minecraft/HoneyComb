package studio

import (
	"context"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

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
	// single snapshot pull, and the stream never blocks on the pull.
	resync := make(chan struct{}, 1)
	requestResync := func() {
		select {
		case resync <- struct{}{}:
		default:
		}
	}
	events := link.SubscribeStream(streamCtx, daemonlink.StreamOptions{
		AfterSeq:      afterSeq,
		OnCursorReset: func(daemonlink.EventCursorReset) { requestResync() },
	})
	go func() {
		for {
			select {
			case <-streamCtx.Done():
				return
			case <-resync:
				m.pullGenUISnapshot(streamCtx, link)
			case ev, ok := <-events:
				if !ok {
					return
				}
				if m.applyGenUIEvent(ev) {
					m.pullGenUISnapshot(streamCtx, link)
				}
			}
		}
	}()
	m.pullGenUISnapshot(streamCtx, link)
}

// pullGenUISnapshot reads the complete set of artifacts the host serves and
// installs it. The request runs off the UI thread; the result lands back on it,
// which is where the stream re-renders.
func (m *Model) pullGenUISnapshot(ctx context.Context, link *daemonlink.Link) {
	m.async(func() func() {
		requestCtx, cancel := context.WithTimeout(ctx, daemonlink.DefaultTimeout)
		snapshot, err := link.GenUISnapshot(requestCtx, protocol.GenUISnapshotRequest{})
		cancel()
		return func() {
			if err != nil {
				m.status.Set("GenUI snapshot failed: " + err.Error())
				return
			}
			m.applyGenUISnapshot(snapshot)
		}
	})
}

// applyGenUISnapshot replaces the feed with one snapshot and mirrors the inline
// artifacts of the open session into the transcript.
func (m *Model) applyGenUISnapshot(snapshot protocol.GenUISnapshot) {
	if err := snapshot.Validate(); err != nil {
		m.status.Set("GenUI snapshot rejected: " + err.Error())
		return
	}
	m.genui.ApplySnapshot(snapshot)
	m.syncConversationArtifacts()
	m.refresh()
}

// applyGenUIEvent folds one transport event into the feed and reports whether
// the feed needs a fresh snapshot because it lost a revision.
//
// It runs on the stream goroutine: the feed is safe to mutate there, and the
// transcript and the render follow on the UI thread.
func (m *Model) applyGenUIEvent(ev daemonlink.Event) bool {
	switch protocol.GenUIEventType(ev.Type) {
	case protocol.GenUIEventArtifactUpserted:
		var artifact protocol.UIArtifact
		if err := decodeJSON(ev.Payload, &artifact); err != nil {
			m.status.Set("GenUI artifact event rejected: " + err.Error())
			return false
		}
		m.genui.AdvanceCursor(ev.Seq)
		if !m.genui.Upsert(artifact) {
			return false
		}
		m.postToUI(func() {
			m.syncConversationArtifacts()
			m.refresh()
		})
		return false
	case protocol.GenUIEventArtifactPatched:
		var patched protocol.UIArtifactPatched
		if err := decodeJSON(ev.Payload, &patched); err != nil {
			m.status.Set("GenUI patch event rejected: " + err.Error())
			return false
		}
		m.genui.AdvanceCursor(ev.Seq)
		applied, needSnapshot := m.genui.ApplyPatch(patched)
		if needSnapshot {
			m.genui.NoteResync()
			return true
		}
		if applied {
			m.postToUI(func() {
				m.syncConversationArtifacts()
				m.refresh()
			})
		}
		return false
	case protocol.GenUIEventArtifactClosed:
		var closed protocol.UIArtifactClosed
		if err := decodeJSON(ev.Payload, &closed); err != nil {
			m.status.Set("GenUI close event rejected: " + err.Error())
			return false
		}
		m.genui.AdvanceCursor(ev.Seq)
		if !m.genui.Close(closed.ArtifactID) {
			return false
		}
		m.postToUI(func() {
			m.syncConversationArtifacts()
			m.refresh()
		})
		return false
	case protocol.GenUIEventActionResolved:
		var resolved protocol.UIActionResolved
		if err := decodeJSON(ev.Payload, &resolved); err != nil {
			m.status.Set("GenUI action event rejected: " + err.Error())
			return false
		}
		m.genui.AdvanceCursor(ev.Seq)
		m.genui.Resolve(resolved)
		return false
	default:
		// The remaining GenUI events address the deck, not the transcript.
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
		conversation.CloseUIArtifact(entry.ArtifactID)
		if _, held := m.genui.Artifact(entry.ArtifactID); held {
			// Another session's card: it keeps its component state for when
			// that session is opened again.
			continue
		}
		m.genuiState.Forget(entry.ArtifactID)
		m.stream.forgetCard(entry.ArtifactID)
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
