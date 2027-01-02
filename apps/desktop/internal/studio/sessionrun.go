package studio

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// sessionRunState is what the window knows about the live agent of the open
// session: what it is doing and what it asks.
type sessionRunState struct {
	session string
	run     daemonlink.SessionRun

	// loading and stale coalesce reads: an event that arrives while a read is
	// under way asks for exactly one more read after it.
	loading bool
	stale   bool

	// deciding is set while an answer is on its way to the daemon, so a double
	// click never sends two.
	deciding bool
	// settling is set from the moment the daemon took an answer until the run
	// was read again, because the panel shows the old question until then.
	settling bool
	// notice is the last refusal of an answer, shown until the agent works
	// again. readError is the last failed read, gone with the next one that
	// works.
	notice    string
	readError string
}

// locked reports whether the panel takes no answer right now.
func (r *sessionRunState) locked() bool { return r.deciding || r.settling }

// draftMessageID names the transcript entry a streaming reply lives in until
// the stored message replaces it.
func draftMessageID(sessionID string) string { return "draft:" + sessionID }

// resetSessionRun points the run panel at another session.
func (m *Model) resetSessionRun(sessionID string) {
	m.run = sessionRunState{session: sessionID}
}

// loadSessionRun reads the run of the open session.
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
		return func() {
			if m.run.session != id {
				return
			}
			m.run.loading = false
			stale := m.run.stale
			m.run.stale = false
			if !stale {
				// This reading is newer than the last answer.
				m.run.settling = false
			}
			switch {
			case daemonlink.IsMethodNotFound(err):
				// An older daemon stores messages and runs no agent.
				m.run.readError = ""
			case err != nil:
				m.run.readError = sentence(err)
			default:
				m.run.readError = ""
				m.applySessionRun(run)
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
func (m *Model) applySessionRun(run daemonlink.SessionRun) {
	worked, first := m.run.run.Status.Busy(), m.run.run.SessionID == ""
	m.run.run = run
	if (worked || first) && !run.Status.Busy() {
		// The agent works in the project itself, so its turn may have changed
		// any file on screen. A turn may also have ended while the window
		// showed something else, which the first reading can not tell.
		m.invalidateWorkspace()
	}
	if !worked && run.Status.Busy() {
		m.run.notice = ""
	}
	conversation := m.shell.Stage().Conversation()
	if run.Turn != nil {
		group := normalizeSessionWorkGroup(*run.Turn, conversation.Groups())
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

// normalizeSessionWorkGroup prepares a daemon work group for display in the
// transcript while preserving the user's open/closed toggle for an existing
// group in the same status.
func normalizeSessionWorkGroup(group protocol.TurnWorkGroup, existing []protocol.TurnWorkGroup) protocol.TurnWorkGroup {
	// The daemon titles a turn with its number, which the capsule that says
	// how long it worked has no use for.
	group.Title = ""
	group.DurationMs = turnWorkedMs(group)
	for _, shown := range existing {
		// A group the user opened or closed stays that way while the turn it
		// belongs to goes on.
		if shown.ID == group.ID && shown.Status == group.Status {
			group.Collapsed = shown.Collapsed
		}
	}
	return group
}

// restoreTranscriptEntries interleaves historical messages and persisted
// multi-turn work groups into the transcript in chronological order without
// duplicating work group IDs.
func restoreTranscriptEntries(conversation *stage.ConversationView, messages []stage.BotMessage, groups []protocol.TurnWorkGroup) {
	seenGroups := make(map[string]bool, len(groups))
	orderedGroups := make([]protocol.TurnWorkGroup, 0, len(groups))
	for _, group := range groups {
		if strings.TrimSpace(group.ID) == "" || seenGroups[group.ID] {
			continue
		}
		seenGroups[group.ID] = true
		normalized := normalizeSessionWorkGroup(group, nil)
		if normalized.Status != protocol.TurnStatusRunning {
			normalized.Collapsed = true
		}
		orderedGroups = append(orderedGroups, normalized)
	}
	mi, gi := 0, 0
	for mi < len(messages) || gi < len(orderedGroups) {
		switch {
		case gi >= len(orderedGroups):
			conversation.AppendMessage(messages[mi])
			mi++
		case mi >= len(messages):
			conversation.UpsertWorkGroup(orderedGroups[gi])
			gi++
		case orderedGroups[gi].StartedAt.IsZero() || !messages[mi].Timestamp.After(orderedGroups[gi].StartedAt):
			conversation.AppendMessage(messages[mi])
			mi++
		default:
			conversation.UpsertWorkGroup(orderedGroups[gi])
			gi++
		}
	}
}

// turnWorkedMs is how long a turn worked, in milliseconds. The capsule over a
// turn says "Worked for 2s" from this number, and a turn that reported no
// duration of its own while its start and end stood minutes apart said "Worked
// for 0s": the span the daemon did report answers for it instead.
func turnWorkedMs(group protocol.TurnWorkGroup) int64 {
	if group.DurationMs >= minTurnWorkedMs || group.EndedAt == nil {
		return group.DurationMs
	}
	span := group.EndedAt.Sub(group.StartedAt).Milliseconds()
	if span > group.DurationMs {
		return span
	}
	return group.DurationMs
}

// minTurnWorkedMs is the shortest stretch of work the capsule over a turn reads
// as a whole second: anything under it would show as "Worked for 0s".
const minTurnWorkedMs = 1000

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
		if ev.Type != daemonlink.EventSessionState {
			return true
		}
	}
	return false
}

// noteRunEvents re-reads the run of the open session when a batch names it. An
// agent that works in a session out of sight changes the same files, so what
// it reports has them looked at again.
func (m *Model) noteRunEvents(batch []daemonlink.Event) {
	read, scan := false, false
	for _, ev := range batch {
		switch ev.Type {
		case daemonlink.EventSessionState, daemonlink.EventSessionUpdated:
		default:
			continue
		}
		var about struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(ev.Payload, &about) != nil {
			continue
		}
		switch {
		case about.SessionID == m.run.session:
			read = true
		case ev.Type == daemonlink.EventSessionUpdated:
			scan = true
		}
	}
	if scan {
		m.invalidateWorkspace()
	}
	if read {
		m.loadSessionRun()
	}
}

// decide sends one answer to the daemon and re-reads the run afterwards.
func (m *Model) decide(send func(ctx context.Context, link *daemonlink.Link, sessionID string) error) {
	if m.run.locked() || m.live.link == nil {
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
			if err != nil {
				m.run.notice = sentence(err)
			} else {
				m.run.settling = true
			}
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
