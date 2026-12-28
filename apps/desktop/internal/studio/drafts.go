package studio

// The text the composer holds is the window's, not the composer field's, so a
// turn streaming in or a trip to another stage view never empties it. What a
// person wrote in a conversation and did not send belongs to that conversation
// alone: leaving it half written keeps the words for the way back, and another
// conversation never shows them.

// draftKey names the conversation the composer writes to: the session that is
// on screen, or the new conversation that has no session yet. Every unsent
// draft is kept under the key of the conversation it was written in.
func (m *Model) draftKey() string {
	return m.composerSession()
}

// keepDraft stores the unsent text of one conversation. A conversation with
// nothing written in it holds no entry, so the drafts never keep the text of a
// message that went out.
func (m *Model) keepDraft(key, text string) {
	if key == "" {
		return
	}
	if text == "" {
		delete(m.sessionDrafts, key)
		return
	}
	if m.sessionDrafts == nil {
		m.sessionDrafts = map[string]string{}
	}
	m.sessionDrafts[key] = text
}

// rememberDraftSessions records the sessions the sidebar holds while a new
// conversation has the composer, so the session that conversation turns into is
// told apart from the ones that were already there.
func (m *Model) rememberDraftSessions() {
	known := make(map[string]bool, len(m.shell.Sessions()))
	for _, session := range m.shell.Sessions() {
		known[session.ID] = true
	}
	m.draftKnownSessions = known
}

// draftTravels reports whether the unsent text of the conversation that leaves
// goes along into the one that comes on screen: a new conversation writes the
// first message of its session while that session is still being made, so the
// words wait in it until it opens. A session that was already there never takes
// the words of another conversation.
func (m *Model) draftTravels(from, to string) bool {
	if from == "" || m.isSession(from) || !m.isSession(to) {
		return false
	}
	return !m.draftKnownSessions[to]
}

// syncDraft keeps the unsent text of every conversation with it when the
// composer moves to another one: the text the field held stays with the
// conversation that leaves, and the conversation that comes on screen gets back
// the draft it was left with.
//
// Text written for the conversation that came on screen, as when a message that
// could not be sent is put back into its composer, stays where it is: a draft
// the window itself just restored is never taken for the one of the
// conversation that left. It is called wherever the conversation on screen can
// change, which is a session being opened and any update of the window.
func (m *Model) syncDraft() {
	if m.composerDraft == nil {
		return
	}
	text := m.composerDraft.Peek()
	key := m.draftKey()
	if key == m.activeDraftKey {
		m.activeDraftText = text
		return
	}
	from := m.activeDraftKey
	m.activeDraftKey = key
	if !m.isSession(key) {
		m.rememberDraftSessions()
	}
	switch {
	case m.draftTravels(from, key):
		// The new conversation became the session on screen: the message it
		// was to begin with is the draft of that session now.
		m.activeDraftText = text
		m.keepDraft(from, "")
		m.keepDraft(key, text)
	case text != m.activeDraftText:
		// The field already holds the words of the conversation that came on
		// screen, so they stay and are kept with it.
		m.keepDraft(from, m.activeDraftText)
		m.activeDraftText = text
		m.keepDraft(key, text)
	default:
		m.keepDraft(from, m.activeDraftText)
		restored := m.sessionDrafts[key]
		m.activeDraftText = restored
		m.setComposerDraft(restored)
	}
}
