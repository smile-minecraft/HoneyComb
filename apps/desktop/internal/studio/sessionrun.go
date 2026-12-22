package studio

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// sessionRunState is what the window knows about the live agent of the open
// session: what it is doing, and the changes that wait for a decision.
type sessionRunState struct {
	session string
	run     daemonlink.SessionRun
	changes daemonlink.SessionChanges
	diffs   []fileDiffText

	// loading and stale coalesce reads: an event that arrives while a read is
	// under way asks for exactly one more read after it.
	loading bool
	stale   bool

	// deciding is set while an answer is on its way to the daemon, so a double
	// click never sends two.
	deciding bool
	// notice is the last refusal of an answer, shown in the panel it is about.
	// It outlives the read that follows it, so the user learns why the changes
	// on screen are not the ones they decided on. readError is the last failed
	// read, gone with the next one that works.
	notice    string
	readError string
	// reviewing shows the diff, file names the open file, and confirmDiscard
	// asks for the second click discarding needs.
	reviewing      bool
	file           int
	confirmDiscard bool
}

// draftMessageID names the transcript entry a streaming reply lives in until
// the stored message replaces it.
func draftMessageID(sessionID string) string { return "draft:" + sessionID }

// resetSessionRun points the run panel at another session.
func (m *Model) resetSessionRun(sessionID string) {
	m.run = sessionRunState{session: sessionID}
}

// loadSessionRun reads the run and, once the agent rests, its changes.
func (m *Model) loadSessionRun() {
	if m.mode != ModeLive || m.live.link == nil || !m.isSession(m.run.session) {
		return
	}
	if m.run.loading {
		m.run.stale = true
		return
	}
	m.run.loading = true
	id, link := m.run.session, m.live.link
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		run, err := link.SessionRun(ctx, id)
		var changes daemonlink.SessionChanges
		if err == nil && !run.Status.Busy() {
			changes, err = link.SessionChanges(ctx, id)
		}
		return func() {
			if m.run.session != id {
				return
			}
			m.run.loading = false
			stale := m.run.stale
			m.run.stale = false
			switch {
			case daemonlink.IsMethodNotFound(err):
				// An older daemon stores messages and runs no agent.
				return
			case err != nil:
				m.run.readError = err.Error()
			default:
				m.run.readError = ""
				m.applySessionRun(run, changes)
			}
			m.refresh()
			if stale {
				m.loadSessionRun()
			}
		}
	})
}

// applySessionRun shows one reading of the run: the work group and the reply
// that streams in go into the transcript, the rest into the run panel.
func (m *Model) applySessionRun(run daemonlink.SessionRun, changes daemonlink.SessionChanges) {
	m.run.run = run
	if run.Status.Busy() {
		m.run.notice = ""
	}
	if changes.Digest != m.run.changes.Digest {
		m.run.diffs = splitUnifiedDiff(changes.Diff)
		m.run.file = 0
		m.run.confirmDiscard = false
		if changes.Digest == "" {
			m.run.reviewing = false
		}
	}
	m.run.changes = changes

	conversation := m.shell.Stage().Conversation()
	if run.Turn != nil {
		group := *run.Turn
		for _, shown := range conversation.Groups() {
			// A group the user opened or closed stays that way while the turn
			// it belongs to goes on.
			if shown.ID == group.ID && shown.Status == group.Status {
				group.Collapsed = shown.Collapsed
			}
		}
		conversation.UpsertWorkGroup(group)
	}
	if strings.TrimSpace(run.Draft) == "" {
		conversation.RemoveMessage(draftMessageID(run.SessionID))
		return
	}
	conversation.UpsertMessage(stage.BotMessage{
		ID: draftMessageID(run.SessionID), SessionID: run.SessionID, Author: m.agentName(),
		Badge: stage.BadgeApp, Timestamp: m.now(), Text: run.Draft, Streaming: true,
	})
}

// agentName names the agent of the open session.
func (m *Model) agentName() string {
	if name := strings.TrimSpace(m.run.run.AgentName); name != "" {
		return name
	}
	return "Agent"
}

// needsSnapshot reports whether a batch of events changes anything besides the
// live run of a session. A streaming turn publishes several state events a
// second, and re-reading every read model for each would be wasted work.
func needsSnapshot(batch []daemonlink.Event) bool {
	for _, ev := range batch {
		if ev.Type != daemonlink.EventSessionState && ev.Type != daemonlink.EventSessionChanges {
			return true
		}
	}
	return false
}

// noteRunEvents re-reads the run of the open session when a batch names it.
func (m *Model) noteRunEvents(batch []daemonlink.Event) {
	for _, ev := range batch {
		switch ev.Type {
		case daemonlink.EventSessionState, daemonlink.EventSessionUpdated, daemonlink.EventSessionChanges:
		default:
			continue
		}
		var about struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(ev.Payload, &about) == nil && about.SessionID == m.run.session {
			m.loadSessionRun()
			return
		}
	}
}

// decide sends one answer to the daemon and re-reads the run afterwards.
func (m *Model) decide(send func(ctx context.Context, link *daemonlink.Link, sessionID string) error) {
	if m.run.deciding || m.live.link == nil {
		return
	}
	m.run.deciding = true
	m.run.notice = ""
	id, link := m.run.session, m.live.link
	m.refresh()
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		err := send(ctx, link, id)
		return func() {
			if m.run.session != id {
				return
			}
			m.run.deciding = false
			m.run.confirmDiscard = false
			if err != nil {
				m.run.notice = err.Error()
			}
			m.invalidateWorkspace()
			m.refresh()
			m.loadSessionRun()
		}
	})
}

// stopSession stops the running turn.
func (m *Model) stopSession() {
	m.decide(func(ctx context.Context, link *daemonlink.Link, id string) error {
		return link.CancelSession(ctx, id)
	})
}

// answerPermission answers one question of the agent.
func (m *Model) answerPermission(permissionID, choiceID string) {
	m.decide(func(ctx context.Context, link *daemonlink.Link, id string) error {
		return link.RespondPermission(ctx, id, permissionID, choiceID)
	})
}

// approveChanges writes the changes on screen into the project.
func (m *Model) approveChanges() {
	digest := m.run.changes.Digest
	m.decide(func(ctx context.Context, link *daemonlink.Link, id string) error {
		return link.ApplySessionChanges(ctx, id, digest)
	})
}

// discardChanges drops the changes on screen. The first click asks, because
// the agent's work is gone afterwards.
func (m *Model) discardChanges() {
	if !m.run.confirmDiscard {
		m.run.confirmDiscard = true
		m.refresh()
		return
	}
	digest := m.run.changes.Digest
	m.decide(func(ctx context.Context, link *daemonlink.Link, id string) error {
		return link.DiscardSessionChanges(ctx, id, digest)
	})
}
