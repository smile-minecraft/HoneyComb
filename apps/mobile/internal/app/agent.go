package app

import (
	"errors"
	"fmt"
	"sync"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// Errors of the Agent tab.
var (
	// ErrUnknownSession reports a session id the companion does not hold.
	ErrUnknownSession = errors.New("app: unknown session")
	// ErrNoQuestion reports an answer to a question the agent is not waiting
	// on: the question was answered already, expired, or never existed.
	ErrNoQuestion = errors.New("app: the agent is not waiting on that question")
	// ErrUnknownChoice reports an answer the agent never offered.
	ErrUnknownChoice = errors.New("app: the agent does not offer that answer")
	// ErrAgentNotRunning reports a stop for a turn the agent is not running.
	ErrAgentNotRunning = errors.New("app: the agent is not working on a turn")
)

// AnswerRequest is one answer to a permission question of an agent. Both ids
// are echoed from the question as the agent gave them: the companion never
// invents a question or an option.
type AnswerRequest struct {
	// SessionID names the session whose agent asked.
	SessionID string
	// PermissionID names the question the agent waits on.
	PermissionID string
	// ChoiceID names one of the options the question listed.
	ChoiceID string
}

// StopRequest asks the daemon to stop the running turn of one session.
type StopRequest struct {
	// SessionID names the working session.
	SessionID string
}

// AgentState is the state of the Agent tab: the coding sessions the broker
// holds, the transcript and live state of the selected one, and the questions
// its agent is waiting on. It holds no approval flow of its own: an answer
// goes back to the agent unchanged, and what the agent may do is decided by
// its own permission settings.
type AgentState struct {
	mu       sync.RWMutex
	sessions []client.Session
	messages map[string][]client.SessionMessage
	states   map[string]client.SessionState
	selected string
}

// NewAgentState returns an empty Agent tab state.
func NewAgentState() *AgentState {
	return &AgentState{
		messages: make(map[string][]client.SessionMessage),
		states:   make(map[string]client.SessionState),
	}
}

// SetSessions replaces the session list. A selected session that is gone from
// the list is dropped, so the tab never renders a transcript for a session the
// broker no longer holds.
func (s *AgentState) SetSessions(sessions []client.Session) {
	list := make([]client.Session, len(sessions))
	copy(list, sessions)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions = list
	if s.selected != "" && !hasSession(list, s.selected) {
		s.selected = ""
	}
}

// UpsertSession inserts or replaces one session, as a session.created event
// reports it.
func (s *AgentState) UpsertSession(session client.Session) {
	if session.ID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.sessions {
		if s.sessions[i].ID == session.ID {
			s.sessions[i] = session
			return
		}
	}
	s.sessions = append(s.sessions, session)
}

// Sessions returns the session list in the order the broker sent it.
func (s *AgentState) Sessions() []client.Session {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]client.Session, len(s.sessions))
	copy(out, s.sessions)
	return out
}

// SelectSession shows the transcript and state of one session. An empty id
// clears the selection.
func (s *AgentState) SelectSession(sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sessionID != "" && !hasSession(s.sessions, sessionID) {
		return fmt.Errorf("%w: %s", ErrUnknownSession, sessionID)
	}
	s.selected = sessionID
	return nil
}

// SelectedSessionID returns the session whose transcript is shown, empty when
// none is selected.
func (s *AgentState) SelectedSessionID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.selected
}

// SelectedSession returns the selected session, when it is still listed.
func (s *AgentState) SelectedSession() (client.Session, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, session := range s.sessions {
		if session.ID == s.selected {
			return session, true
		}
	}
	return client.Session{}, false
}

// SetMessages replaces the transcript the companion holds for one session.
func (s *AgentState) SetMessages(sessionID string, messages []client.SessionMessage) {
	if sessionID == "" {
		return
	}
	list := make([]client.SessionMessage, len(messages))
	copy(list, messages)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages[sessionID] = list
}

// ApplyMessage appends one message from the event stream. A message the
// transcript already holds is ignored, so a replay after a reconnect never
// doubles a line.
func (s *AgentState) ApplyMessage(message client.SessionMessage) {
	if message.SessionID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	held := s.messages[message.SessionID]
	if message.ID != "" {
		for _, existing := range held {
			if existing.ID == message.ID {
				return
			}
		}
	}
	s.messages[message.SessionID] = append(held, message)
}

// RemoveSession forgets a session the broker deleted: its row, its transcript
// and its live state. A conversation that was showing leaves the tab without a
// selection, so the next event of the deleted session never renders a line of a
// conversation that no longer exists.
func (s *AgentState) RemoveSession(sessionID string) {
	if sessionID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, session := range s.sessions {
		if session.ID == sessionID {
			s.sessions = append(s.sessions[:i], s.sessions[i+1:]...)
			break
		}
	}
	delete(s.messages, sessionID)
	delete(s.states, sessionID)
	if s.selected == sessionID {
		s.selected = ""
	}
}

// Messages returns the transcript of the selected session.
func (s *AgentState) Messages() []client.SessionMessage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	held := s.messages[s.selected]
	out := make([]client.SessionMessage, len(held))
	copy(out, held)
	return out
}

// MessagesOf returns the transcript of one session.
func (s *AgentState) MessagesOf(sessionID string) []client.SessionMessage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	held := s.messages[sessionID]
	out := make([]client.SessionMessage, len(held))
	copy(out, held)
	return out
}

// SetState records what the agent of one session is doing.
func (s *AgentState) SetState(state client.SessionState) error {
	if state.SessionID == "" {
		return fmt.Errorf("%w: state carries no session id", ErrUnknownSession)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.states[state.SessionID] = state
	return nil
}

// State returns the live state of the selected session.
func (s *AgentState) State() (client.SessionState, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, ok := s.states[s.selected]
	return state, ok
}

// StateOf returns the live state of one session, whether or not it is selected.
func (s *AgentState) StateOf(sessionID string) (client.SessionState, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, ok := s.states[sessionID]
	return state, ok
}

// Questions returns the questions the agent of the selected session waits on
// right now, in the order the agent asked them.
func (s *AgentState) Questions() []client.SessionPermission {
	state, ok := s.State()
	if !ok {
		return nil
	}
	out := make([]client.SessionPermission, len(state.Permissions))
	copy(out, state.Permissions)
	return out
}

// PendingQuestions reports how many questions wait for an answer across every
// session, which is the badge of the Agent tab. A question of a conversation the
// operator is not looking at still blocks that agent, so it is counted too: the
// badge is what tells them there is an answer to give somewhere.
func (s *AgentState) PendingQuestions() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	total := 0
	for _, state := range s.states {
		total += len(state.Permissions)
	}
	return total
}

// Answer checks one answer against the questions the agent waits on right now
// and returns the request to send. A question that is gone, or an answer the
// agent never offered, is refused here as well as by the daemon, so the phone
// never sends an answer the agent cannot accept.
func (s *AgentState) Answer(sessionID, permissionID, choiceID string) (AnswerRequest, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, ok := s.states[sessionID]
	if !ok {
		return AnswerRequest{}, fmt.Errorf("%w: %s", ErrUnknownSession, sessionID)
	}
	question, ok := state.Permission(permissionID)
	if !ok {
		return AnswerRequest{}, fmt.Errorf("%w: %s", ErrNoQuestion, permissionID)
	}
	if _, ok := question.Choice(choiceID); !ok {
		return AnswerRequest{}, fmt.Errorf("%w: %s", ErrUnknownChoice, choiceID)
	}
	return AnswerRequest{SessionID: sessionID, PermissionID: permissionID, ChoiceID: choiceID}, nil
}

// Stop returns the request that stops the running turn of one session. A
// session whose agent is resting has nothing to stop, which is refused here
// instead of asked of the daemon.
func (s *AgentState) Stop(sessionID string) (StopRequest, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, ok := s.states[sessionID]
	if !ok {
		return StopRequest{}, fmt.Errorf("%w: %s", ErrUnknownSession, sessionID)
	}
	if !state.Busy() {
		return StopRequest{}, fmt.Errorf("%w: %s", ErrAgentNotRunning, sessionID)
	}
	return StopRequest{SessionID: sessionID}, nil
}

// hasSession reports whether id names one of sessions.
func hasSession(sessions []client.Session, id string) bool {
	for _, session := range sessions {
		if session.ID == id {
			return true
		}
	}
	return false
}
