package app

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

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
	// ErrUnknownProject reports a new session for a project the broker does not
	// list, or for none at all.
	ErrUnknownProject = errors.New("app: unknown project")
	// ErrUnknownAgent reports a new session for a coding agent the broker does
	// not offer.
	ErrUnknownAgent = errors.New("app: unknown agent")
	// ErrMissingTitle reports a new session with nothing to name it.
	ErrMissingTitle = errors.New("app: a session needs a title")
	// ErrEmptyMessage reports a message with nothing to send.
	ErrEmptyMessage = errors.New("app: a message needs some text")
	// ErrAgentOptionsUnsupported reports a broker that serves no agent.options
	// at all, so it offers no model and no effort to pick.
	ErrAgentOptionsUnsupported = errors.New("app: the broker offers no agent options")
	// ErrUnknownOption reports a pick for an option the agent does not offer,
	// or for a value it does not take.
	ErrUnknownOption = errors.New("app: the agent does not offer that option")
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

// ProjectOption is one registered project the phone may open a session in. The
// folder of the project on the computer is not part of it: a paired device
// opens a session in a project the operator registered and never reads a path
// of the machine.
type ProjectOption struct {
	// ID names the project on the broker.
	ID string
	// Name is the name the operator gave the project.
	Name string
}

// AgentOption is one coding agent the broker can drive.
type AgentOption struct {
	// ID is the provider id a session names, for example "opencode".
	ID string
	// Name is the readable name of the agent.
	Name string
	// Installed reports whether the agent is installed on the computer the
	// broker runs on. A phone can not install one, so only an installed agent
	// is offered.
	Installed bool
}

// Categories of a session option the new session page has a picker for.
const (
	// SessionOptionModel is the model the agent runs with.
	SessionOptionModel = "model"
	// SessionOptionThoughtLevel is the effort the agent thinks at.
	SessionOptionThoughtLevel = "thought_level"
)

// SessionOptionChoice is one value a session option takes, as the broker words
// it. A phone shows the name and sends the value.
type SessionOptionChoice struct {
	// Value is what session.create takes for the option.
	Value string
	// Name is the readable name of the value.
	Name string
	// Description explains the value, when the agent has a sentence for it.
	Description string
	// Group is the section the value belongs to, when the agent has them.
	Group string
}

// SessionOption is one thing an agent lets a session pick: the models it runs
// with, the effort it thinks at. The phone offers nothing an agent did not
// list, and sends nothing it was not offered.
type SessionOption struct {
	// ID names the option, for example "model" or "thought_level".
	ID string
	// Name is the readable name of the option.
	Name string
	// Category groups the option: "model" and "thought_level" are the two the
	// new session page has a picker for.
	Category string
	// Current is the value the agent uses now, when it says.
	Current string
	// Choices are the values the option takes, in the order the agent gave
	// them.
	Choices []SessionOptionChoice
}

// SessionOptionsRequest asks what an agent lets a session pick in one project.
// What an agent offers can follow the values picked before it, so the picks
// already made are part of the question.
type SessionOptionsRequest struct {
	// Agent names the coding agent to ask about.
	Agent string
	// ProjectID names the project the session would run in.
	ProjectID string
	// Options are the values picked so far, by option id.
	Options map[string]string
}

// PickedOptions keeps the picks an agent offered: a value the agent no longer
// lists is dropped, and so is an option it does not have, so the phone never
// sends a value nobody offered. An empty answer means nothing is picked.
func PickedOptions(offered []SessionOption, picks map[string]string) map[string]string {
	if len(offered) == 0 || len(picks) == 0 {
		return nil
	}
	kept := map[string]string{}
	for _, option := range offered {
		value := strings.TrimSpace(picks[option.ID])
		if value == "" {
			continue
		}
		if _, ok := option.Choice(value); ok {
			kept[option.ID] = value
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

// Choice returns the choice an option takes for one value, and whether the
// option offers it at all.
func (o SessionOption) Choice(value string) (SessionOptionChoice, bool) {
	for _, choice := range o.Choices {
		if choice.Value == value {
			return choice, true
		}
	}
	return SessionOptionChoice{}, false
}

// CreateRequest asks the broker for a new session of a registered project. It
// is a session of the project folder itself: a working copy is made on the
// computer, never from a phone.
type CreateRequest struct {
	// ProjectID names the project the conversation works in.
	ProjectID string
	// Title names the conversation.
	Title string
	// Agent is the coding agent of the session. Empty takes the default agent
	// of the broker.
	Agent string
	// Options are the values the operator picked on the new session page, by
	// option id. They go with session.create, so the agent runs with them from
	// its first message on.
	Options map[string]string
}

// SendRequest is one plain text message of the operator to a session.
type SendRequest struct {
	// SessionID names the conversation the message goes to.
	SessionID string
	// Text is what the operator wrote.
	Text string
}

// pendingMessage is a message the phone is sending: the line the operator sees
// until the broker answers with the message it stored.
type pendingMessage struct {
	// id names the line on the phone alone; the broker never sees it.
	id        string
	text      string
	createdAt time.Time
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
	// projects are the registered projects the new session sheet offers and
	// agents the coding agents the broker can drive. Both are catalogs of the
	// broker: the phone opens a session only in what it was told about.
	projects []ProjectOption
	agents   []AgentOption
	// pending holds the lines the phone is sending, per session, until the
	// broker answers with the message it stored.
	pending map[string][]pendingMessage
	// pendingSeq names each pending line on the phone alone.
	pendingSeq int
}

// NewAgentState returns an empty Agent tab state.
func NewAgentState() *AgentState {
	return &AgentState{
		messages: make(map[string][]client.SessionMessage),
		states:   make(map[string]client.SessionState),
		pending:  make(map[string][]pendingMessage),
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

// SetProjects replaces the registered projects the new session sheet offers.
func (s *AgentState) SetProjects(projects []ProjectOption) {
	list := make([]ProjectOption, len(projects))
	copy(list, projects)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.projects = list
}

// Projects returns the registered projects in the order the broker sent them.
func (s *AgentState) Projects() []ProjectOption {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]ProjectOption, len(s.projects))
	copy(out, s.projects)
	return out
}

// SetAgents replaces the coding agents the broker can drive.
func (s *AgentState) SetAgents(agents []AgentOption) {
	list := make([]AgentOption, len(agents))
	copy(list, agents)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agents = list
}

// Agents returns the coding agents the broker can drive, in the order the
// broker sent them.
func (s *AgentState) Agents() []AgentOption {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]AgentOption, len(s.agents))
	copy(out, s.agents)
	return out
}

// InstalledAgents returns the agents installed on the computer the broker runs
// on, which are the ones a session can be opened with. A phone can not install
// one, so an agent the computer does not have is not offered.
func (s *AgentState) InstalledAgents() []AgentOption {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]AgentOption, 0, len(s.agents))
	for _, agent := range s.agents {
		if agent.Installed {
			out = append(out, agent)
		}
	}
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

// SetMessages replaces the transcript the companion holds for one session. A
// line the phone was still sending that the broker now stores is answered by
// that stored message, so it stops being a line of its own.
func (s *AgentState) SetMessages(sessionID string, messages []client.SessionMessage) {
	if sessionID == "" {
		return
	}
	list := make([]client.SessionMessage, len(messages))
	copy(list, messages)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages[sessionID] = list
	s.settlePendingLocked(sessionID, list)
}

// ApplyMessage appends one message from the event stream. A message the
// transcript already holds is ignored, so a replay after a reconnect never
// doubles a line, and a message that answers a line the phone is still sending
// replaces that line instead of following it.
func (s *AgentState) ApplyMessage(message client.SessionMessage) {
	if message.SessionID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.holdsMessageLocked(message) {
		return
	}
	s.answerPendingLocked(message)
	s.appendMessageLocked(message)
}

// holdsMessageLocked reports whether the transcript already holds a message.
// The caller holds the lock.
func (s *AgentState) holdsMessageLocked(message client.SessionMessage) bool {
	if message.ID == "" {
		return false
	}
	for _, existing := range s.messages[message.SessionID] {
		if existing.ID == message.ID {
			return true
		}
	}
	return false
}

// appendMessageLocked adds one message to its transcript. The caller holds the
// lock and has already refused a message the transcript holds.
func (s *AgentState) appendMessageLocked(message client.SessionMessage) {
	s.messages[message.SessionID] = append(s.messages[message.SessionID], message)
}

// answerPendingLocked drops the pending line a message of the user answers: the
// words the operator wrote, echoed back by the broker. The caller holds the
// lock.
func (s *AgentState) answerPendingLocked(message client.SessionMessage) {
	if message.Role != client.SessionRoleUser {
		return
	}
	lines := s.pending[message.SessionID]
	text := strings.TrimSpace(message.Text)
	for i, line := range lines {
		if strings.TrimSpace(line.text) != text {
			continue
		}
		s.pending[message.SessionID] = append(lines[:i], lines[i+1:]...)
		return
	}
}

// settlePendingLocked drops the pending lines a transcript the broker sent
// already holds. The caller holds the lock.
func (s *AgentState) settlePendingLocked(sessionID string, messages []client.SessionMessage) {
	lines := s.pending[sessionID]
	if len(lines) == 0 {
		return
	}
	kept := make([]pendingMessage, 0, len(lines))
	for _, line := range lines {
		stored := false
		for _, message := range messages {
			if message.Role == client.SessionRoleUser && strings.TrimSpace(message.Text) == strings.TrimSpace(line.text) {
				stored = true
				break
			}
		}
		if !stored {
			kept = append(kept, line)
		}
	}
	if len(kept) == 0 {
		delete(s.pending, sessionID)
		return
	}
	s.pending[sessionID] = kept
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
	delete(s.pending, sessionID)
	if s.selected == sessionID {
		s.selected = ""
	}
}

// Messages returns the transcript of the selected session, the lines the phone
// is still sending last.
func (s *AgentState) Messages() []client.SessionMessage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.transcriptLocked(s.selected)
}

// MessagesOf returns the transcript of one session, the lines the phone is
// still sending last.
func (s *AgentState) MessagesOf(sessionID string) []client.SessionMessage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.transcriptLocked(sessionID)
}

// transcriptLocked copies the transcript of one session and the lines the phone
// is still sending after it. The caller holds the lock.
func (s *AgentState) transcriptLocked(sessionID string) []client.SessionMessage {
	held := s.messages[sessionID]
	lines := s.pending[sessionID]
	out := make([]client.SessionMessage, 0, len(held)+len(lines))
	out = append(out, held...)
	for _, line := range lines {
		out = append(out, client.SessionMessage{
			ID:        line.id,
			SessionID: sessionID,
			Role:      client.SessionRoleUser,
			Text:      line.text,
			CreatedAt: line.createdAt,
		})
	}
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

// CreateSession checks a new session request against the projects and agents
// the broker lists and returns the request to send. A project the broker does
// not list is refused here as well as by the broker, so the phone never asks
// for a folder nobody gave the daemon, and an agent the phone does not hold is
// refused the same way: the phone never names an agent the operator could not
// pick.
func (s *AgentState) CreateSession(projectID, title, agent string) (CreateRequest, error) {
	projectID = strings.TrimSpace(projectID)
	title = strings.TrimSpace(title)
	agent = strings.TrimSpace(agent)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !hasProject(s.projects, projectID) {
		return CreateRequest{}, fmt.Errorf("%w: %s", ErrUnknownProject, projectID)
	}
	if title == "" {
		return CreateRequest{}, ErrMissingTitle
	}
	if agent != "" && !hasAgent(s.agents, agent) {
		return CreateRequest{}, fmt.Errorf("%w: %s", ErrUnknownAgent, agent)
	}
	return CreateRequest{ProjectID: projectID, Title: title, Agent: agent}, nil
}

// Send checks a message the operator wrote against the session it goes to and
// returns the request to send. A message with no words, or one for a session
// the phone does not hold, is refused here instead of asked of the broker.
func (s *AgentState) Send(sessionID, text string) (SendRequest, error) {
	sessionID = strings.TrimSpace(sessionID)
	text = strings.TrimSpace(text)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !hasSession(s.sessions, sessionID) {
		return SendRequest{}, fmt.Errorf("%w: %s", ErrUnknownSession, sessionID)
	}
	if text == "" {
		return SendRequest{}, ErrEmptyMessage
	}
	return SendRequest{SessionID: sessionID, Text: text}, nil
}

// BeginSend shows a message the phone is about to send as a line of the
// transcript and returns the id that names it on the phone alone. The operator
// sees what they wrote at once, and the line is replaced by the message the
// broker stored, so the transcript never shows the message twice.
func (s *AgentState) BeginSend(request SendRequest) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pendingSeq++
	id := fmt.Sprintf("sending-%d", s.pendingSeq)
	s.pending[request.SessionID] = append(s.pending[request.SessionID], pendingMessage{
		id:        id,
		text:      request.Text,
		createdAt: time.Now().UTC(),
	})
	return id
}

// ConfirmSend replaces the pending line of a send with the message the broker
// stored. The message may already have reached the transcript on the event
// stream, which is why a line that is no longer pending leaves the transcript
// as it is: the message the broker echoed is there already.
func (s *AgentState) ConfirmSend(sessionID, pendingID string, message client.SessionMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.dropPendingLocked(sessionID, pendingID) {
		return
	}
	if message.SessionID == "" {
		message.SessionID = sessionID
	}
	if s.holdsMessageLocked(message) {
		return
	}
	s.appendMessageLocked(message)
}

// AbortSend drops the pending line of a send the broker refused, so the
// transcript never shows a message that never left the phone.
func (s *AgentState) AbortSend(sessionID, pendingID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropPendingLocked(sessionID, pendingID)
}

// Sending reports whether the phone is still waiting for the broker to take a
// message of one session.
func (s *AgentState) Sending(sessionID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.pending[sessionID]) > 0
}

// dropPendingLocked removes one pending line and reports whether it was there.
// The caller holds the lock.
func (s *AgentState) dropPendingLocked(sessionID, pendingID string) bool {
	lines := s.pending[sessionID]
	for i, line := range lines {
		if line.id != pendingID {
			continue
		}
		rest := append(lines[:i], lines[i+1:]...)
		if len(rest) == 0 {
			delete(s.pending, sessionID)
		} else {
			s.pending[sessionID] = rest
		}
		return true
	}
	return false
}

// hasProject reports whether id names one of projects.
func hasProject(projects []ProjectOption, id string) bool {
	if id == "" {
		return false
	}
	for _, project := range projects {
		if project.ID == id {
			return true
		}
	}
	return false
}

// hasAgent reports whether id names one of agents.
func hasAgent(agents []AgentOption, id string) bool {
	for _, agent := range agents {
		if agent.ID == id {
			return true
		}
	}
	return false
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
