// Auto-approve: the switch of a conversation that has the permission requests
// of its agent answered for the person. A turn that waits for an answer is what
// holds an agent up, so the switch answers the request with the choice that
// lets the agent go on the moment the request arrives, and a request that was
// already waiting when the switch was turned on is answered at once. Off is
// what a conversation starts with, and off leaves every request to the person,
// as it was before there was a switch at all.

package studio

import (
	"context"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
)

// autoApproveState is the Auto-approve switch of every conversation the window
// shows, and the answers it sent for them.
type autoApproveState struct {
	// sessions is the switch of each conversation that has a session of its
	// own. One conversation turning it on says nothing about another.
	sessions map[string]bool
	// fresh is the switch of a conversation that has no session yet: the
	// session made from it inherits it, and the next new conversation starts
	// with it off again.
	fresh bool
	// before are the sessions the daemon already had when the switch of a new
	// conversation went on. The session made from that conversation is the one
	// the daemon did not have, so a conversation opened from the sidebar never
	// takes a switch that was set for another one.
	before map[string]bool
	// sent holds the permission requests an answer already went out for, so a
	// request is answered once and an answer that failed is not tried again
	// and again under the person's feet.
	sent map[autoApproveRef]bool
	// notices is why Auto-approve answered nothing, by conversation: a switch
	// that could not be turned on and a request it could not answer. Nothing
	// fails silently.
	notices map[string]string
}

// autoApproveRef names one permission request of one conversation.
type autoApproveRef struct {
	Session    string
	Permission string
}

// autoApproveConversation is the conversation the composer writes into: the
// session it has, or the empty string while the conversation is new. ok is
// false where the window shows no conversation of a project to switch for.
func (m *Model) autoApproveConversation() (string, bool) {
	if m.mode != ModeLive || m.shell.Rail().Mode() != rail.ModeProject {
		return "", false
	}
	return m.shell.Sidebar().SelectedID(), true
}

// autoApproveOn reports whether Auto-approve is on for a conversation.
func (m *Model) autoApproveOn(session string) bool {
	if session == "" {
		return m.autoApprove.fresh
	}
	return m.autoApprove.sessions[session]
}

// setAutoApprove turns Auto-approve on or off for a conversation.
func (m *Model) setAutoApprove(session string, on bool) {
	m.clearAutoApproveNotice(session)
	if session == "" {
		m.autoApprove.fresh = on
		if on {
			m.markKnownSessions()
		}
		return
	}
	if m.autoApprove.sessions == nil {
		m.autoApprove.sessions = map[string]bool{}
	}
	if !on {
		delete(m.autoApprove.sessions, session)
		return
	}
	m.autoApprove.sessions[session] = true
	// A conversation that is just switched on answers again what it already
	// asked: an answer that failed before the switch was turned on is not what
	// holds it back now.
	m.forgetAutoApproveAnswers(session)
}

// markKnownSessions remembers the sessions that exist now, which are not the
// one a new conversation turns into.
func (m *Model) markKnownSessions() {
	before := map[string]bool{}
	for _, session := range m.Snapshot().Sessions {
		before[session.ID] = true
	}
	m.autoApprove.before = before
}

// inheritAutoApprove hands the switch of a conversation that had no session yet
// to the session made from it. A session the daemon already had keeps what it
// had, and the next new conversation starts with the switch off.
func (m *Model) inheritAutoApprove(session string) {
	if session == "" || !m.autoApprove.fresh || m.autoApprove.before[session] {
		return
	}
	if _, set := m.autoApprove.sessions[session]; set {
		return
	}
	m.autoApprove.fresh = false
	m.autoApprove.before = nil
	m.setAutoApprove(session, true)
}

// toggleAutoApprove turns Auto-approve on or off for the conversation the
// composer writes into. A window whose background service is not running says
// why the switch stays off instead of moving and answering nothing.
func (m *Model) toggleAutoApprove() {
	session, ok := m.autoApproveConversation()
	if !ok {
		return
	}
	on := !m.autoApproveOn(session)
	if on && m.live.link == nil {
		m.noteAutoApprove(session, m.tf("Auto-approve could not be turned on: %s", errNoDaemon.Error()))
		m.refresh()
		return
	}
	m.setAutoApprove(session, on)
	// A refresh answers what the conversation already waits on, so switching
	// Auto-approve on takes the request that is stuck off the screen at once.
	m.refresh()
}

// syncAutoApprove answers the permission requests the conversation the window
// reads is waiting on, while its switch is on. It runs on every update of the
// window, so a request that arrives while the switch is on is answered as it
// lands, and a request that was already waiting goes through the moment the
// switch is turned on.
func (m *Model) syncAutoApprove() {
	if m.mode != ModeLive || m.live.link == nil {
		return
	}
	session := m.run.session
	if session == "" || !m.autoApproveOn(session) {
		return
	}
	for _, prompt := range m.run.run.Permissions {
		m.autoApprovePermission(session, prompt)
	}
}

// autoApprovePermission answers one permission request of a conversation by
// itself, with the choice that lets the agent go on. A request is answered
// once: an answer that fails leaves the question and its buttons on screen and
// says why Auto-approve did not answer it.
func (m *Model) autoApprovePermission(session string, prompt daemonlink.PermissionPrompt) {
	ref := autoApproveRef{Session: session, Permission: prompt.ID}
	if m.autoApprove.sent[ref] || m.run.locked() {
		return
	}
	choice, ok := autoApproveChoice(prompt.Choices)
	if !ok {
		// Nothing this request offers lets the agent go on: it stays the
		// person's, and the window says why it was left to them.
		m.markAutoApproveSent(ref)
		m.noteAutoApprove(session, "Auto-approve found no allow option for this request: answer it yourself.")
		m.refresh()
		return
	}
	link := m.live.link
	if link == nil {
		m.noteAutoApprove(session, m.tf("Auto-approve could not answer this request: %s", errNoDaemon.Error()))
		m.refresh()
		return
	}
	m.markAutoApproveSent(ref)
	permissionID, choiceID := prompt.ID, choice.ID
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		err := link.RespondPermission(ctx, session, permissionID, choiceID)
		return func() {
			switch {
			case err != nil:
				// The questions and their buttons stay on screen: the person
				// answers this one, and the window says what went wrong.
				m.noteAutoApprove(session, "Auto-approve could not answer this request: "+sentence(err))
			default:
				m.clearAutoApproveNotice(session)
			}
			m.refresh()
			if err == nil {
				m.loadSessionRun()
			}
		}
	})
}

// autoApproveChoice picks the choice of a request that lets the agent go on:
// the one that allows the request, once before always when the agent offers
// both, and the first choice that refuses nothing otherwise. A request that
// offers nothing but refusals has no such choice, and is left to the person
// rather than answered with a refusal of the window's own.
func autoApproveChoice(choices []daemonlink.PermissionChoice) (daemonlink.PermissionChoice, bool) {
	for _, kind := range []string{"allow_once", "allow_always"} {
		for _, choice := range choices {
			if choice.Kind == kind {
				return choice, true
			}
		}
	}
	for _, choice := range choices {
		if !choice.Rejects() {
			return choice, true
		}
	}
	return daemonlink.PermissionChoice{}, false
}

// markAutoApproveSent remembers the request an answer went out for.
func (m *Model) markAutoApproveSent(ref autoApproveRef) {
	if m.autoApprove.sent == nil {
		m.autoApprove.sent = map[autoApproveRef]bool{}
	}
	m.autoApprove.sent[ref] = true
}

// forgetAutoApproveAnswers makes a conversation answer its waiting requests
// again, as a switch that has just been turned on is to do.
func (m *Model) forgetAutoApproveAnswers(session string) {
	for ref := range m.autoApprove.sent {
		if ref.Session == session {
			delete(m.autoApprove.sent, ref)
		}
	}
}

// noteAutoApprove says why Auto-approve answered nothing, for the conversation
// it was about. It is a line of its own, never nothing at all.
func (m *Model) noteAutoApprove(session, text string) {
	if m.autoApprove.notices == nil {
		m.autoApprove.notices = map[string]string{}
	}
	m.autoApprove.notices[session] = text
}

// clearAutoApproveNotice takes the line away, once something went right or the
// switch was used again.
func (m *Model) clearAutoApproveNotice(session string) {
	delete(m.autoApprove.notices, session)
}

// autoApproveNotice is what Auto-approve has to say about a conversation.
func (m *Model) autoApproveNotice(session string) string {
	return m.autoApprove.notices[session]
}
