package agentsession

import "strings"

// sectionSeparator divides the parts a first prompt is built from, so the agent
// reads them one after another instead of as a single run-on line.
const sectionSeparator = "\n\n"

// composeInitialPrompt builds the prompt that opens a conversation: the part
// of the launch every conversation starts with, the part this one session is
// to keep, the brief of what was said before, and the message itself. A part
// that says nothing is left out, and a message with nothing to announce in
// front of it reaches the agent exactly as it was written.
//
// What it returns is only what the agent is sent. The transcript keeps the
// message as the user wrote it.
func composeInitialPrompt(prelude, systemPrompt, handoff, userText string) string {
	sections := make([]string, 0, 4)
	for _, section := range []string{prelude, systemPrompt, handoff} {
		if trimmed := strings.TrimSpace(section); trimmed != "" {
			sections = append(sections, trimmed)
		}
	}
	if len(sections) == 0 {
		return userText
	}
	if trimmed := strings.TrimSpace(userText); trimmed != "" {
		sections = append(sections, trimmed)
	}
	return strings.Join(sections, sectionSeparator)
}

// turnPrompt returns the prompt to send the agent for the message of the turn
// that is about to start. The first message of a live conversation also
// carries the prelude and the system prompt of its launch, which the agent
// then knows for every message after it.
//
// The prelude of a conversation is handed over once: the flag is cleared here,
// and only a process that starts over and can not resume its conversation asks
// for it again. A message of the user is stored by whoever sent it, so what
// this returns never reaches the transcript.
func (s *session) turnPrompt(handoff, text string) string {
	s.mu.Lock()
	pending := s.preludePending
	s.preludePending = false
	prelude, systemPrompt := s.prelude, s.systemPrompt
	s.mu.Unlock()
	if !pending {
		// The conversation knows its prelude already; the message goes as the
		// user wrote it.
		return composeInitialPrompt("", "", handoff, text)
	}
	return composeInitialPrompt(prelude, systemPrompt, handoff, text)
}

// rememberPrelude keeps what the launch of the live process asks to be said
// before the first message, and whether that message still has to say it: a
// conversation opened by this process does, a resumed one heard it already.
func (s *session) rememberPrelude(launch Launch, pending bool) {
	s.mu.Lock()
	s.prelude, s.systemPrompt, s.preludePending = launch.Prelude, launch.SystemPrompt, pending
	s.mu.Unlock()
}
