package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// Files and limits of the Studio stores.
const (
	sessionsFileName      = "sessions.json"
	maxMessagesPerSession = 1000
	maxMessageBytes       = 64 << 10
	defaultSessionTier    = "lead"
)

// errSessionNotFound reports a session id the store does not hold.
var errSessionNotFound = errors.New("honeycombd: session not found")

// sessionRecord is one session with its transcript, as persisted.
type sessionRecord struct {
	Session client.Session `json:"session"`
	// ResumeID is the agent's own id of the conversation.
	ResumeID string                  `json:"resumeId,omitempty"`
	Messages []client.SessionMessage `json:"messages"`
	// Shared is the working copy of another session this one works in. A
	// session that was handed out without a copy of its own works where the
	// session that asked for it works, and stays there when that one is deleted.
	Shared *sharedCopy `json:"shared,omitempty"`
}

// sharedCopy is a working copy a session works in without owning it.
type sharedCopy struct {
	// Owner is the session the copy belongs to, which names its folder.
	Owner string                 `json:"owner"`
	Copy  client.SessionWorktree `json:"copy"`
}

// workingCopy returns the working copy a session works in and the session that
// copy belongs to, or nil for a session that works in the project folder.
func (r sessionRecord) workingCopy() (owner string, stored *client.SessionWorktree) {
	if r.Session.Worktree != nil {
		return r.Session.ID, r.Session.Worktree
	}
	if r.Shared != nil {
		return r.Shared.Owner, &r.Shared.Copy
	}
	return "", nil
}

// shown is the session as an answer or an event names it: with the working copy
// it shares, which is stored beside the session and not in it.
func (r sessionRecord) shown() client.Session {
	session := r.Session
	if r.Shared != nil {
		shared := r.Shared.Copy
		session.SharedWorktree = &shared
	}
	return session
}

// sessionFile is the on-disk shape of sessions.json.
type sessionFile struct {
	Sessions []sessionRecord `json:"sessions"`
	NextID   int64           `json:"nextId"`
}

// sessionStore owns the agent sessions of the Studio and their transcripts.
// Every write is persisted through a temporary file and a rename.
type sessionStore struct {
	mu    sync.Mutex
	path  string
	now   func() time.Time
	state sessionFile
	// reserved holds the ids of the sessions that are being made and that nobody
	// can find yet.
	reserved map[string]struct{}
}

// loadSessions reads sessions.json; a missing file is an empty store and a
// corrupt one is reported instead of silently replaced.
func loadSessions(path string, now func() time.Time) (*sessionStore, error) {
	store := &sessionStore{path: path, now: now}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return store, nil
		}
		return nil, fmt.Errorf("honeycombd: read sessions: %w", err)
	}
	if len(raw) == 0 {
		return store, nil
	}
	if err := json.Unmarshal(raw, &store.state); err != nil {
		return nil, fmt.Errorf("honeycombd: decode sessions %s: %w", path, err)
	}
	// No agent survives its daemon, so a session that was working when an
	// earlier one died is not working now.
	for i := range store.state.Sessions {
		store.state.Sessions[i].Session.Running = false
	}
	return store, nil
}

// Find returns one session without its messages.
func (s *sessionStore) Find(id string) (sessionRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return sessionRecord{}, false
	}
	record := s.state.Sessions[index]
	record.Messages = nil
	return record, true
}

// update changes one session and persists it.
func (s *sessionStore) update(id string, change func(*sessionRecord)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return fmt.Errorf("%w: %s", errSessionNotFound, id)
	}
	previous := s.state.Sessions[index]
	change(&s.state.Sessions[index])
	if err := s.persistLocked(); err != nil {
		s.state.Sessions[index] = previous
		return err
	}
	return nil
}

// Rename changes one session's title and returns the updated session.
func (s *sessionStore) Rename(id, title string) (client.Session, error) {
	id = strings.TrimSpace(id)
	title = strings.TrimSpace(title)
	if id == "" || title == "" {
		return client.Session{}, errors.New("sessionId and title are required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return client.Session{}, fmt.Errorf("%w: %s", errSessionNotFound, id)
	}
	previous := s.state.Sessions[index]
	s.state.Sessions[index].Session.Title = title
	s.state.Sessions[index].Session.UpdatedAt = s.now().UTC()
	if err := s.persistLocked(); err != nil {
		s.state.Sessions[index] = previous
		return client.Session{}, err
	}
	return s.state.Sessions[index].shown(), nil
}

// Delete removes one session and its transcript, returning the session that
// was removed. The sessions it handed out are ordinary ones from then on.
func (s *sessionStore) Delete(id string) (client.Session, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return client.Session{}, errors.New("sessionId is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return client.Session{}, fmt.Errorf("%w: %s", errSessionNotFound, id)
	}
	previous := s.state.Sessions
	next := make([]sessionRecord, 0, len(previous)-1)
	next = append(next, previous[:index]...)
	next = append(next, previous[index+1:]...)
	removed := previous[index].Session
	for i := range next {
		if next[i].Session.ParentID == id {
			next[i].Session.ParentID = ""
		}
	}
	s.state.Sessions = next
	if err := s.persistLocked(); err != nil {
		s.state.Sessions = previous
		return client.Session{}, err
	}
	return removed, nil
}

// List returns the sessions of a project, or every session, oldest first.
func (s *sessionStore) List(projectID string) []client.Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]client.Session, 0, len(s.state.Sessions))
	for _, record := range s.state.Sessions {
		if projectID != "" && record.Session.ProjectID != projectID {
			continue
		}
		out = append(out, record.shown())
	}
	return out
}

// Children returns the sessions one session handed out, oldest first.
func (s *sessionStore) Children(id string) []client.Session {
	return s.where(func(record sessionRecord) bool { return id != "" && record.Session.ParentID == id })
}

// HandedOut returns every session another session handed out, oldest first.
func (s *sessionStore) HandedOut() []client.Session {
	return s.where(func(record sessionRecord) bool { return record.Session.ParentID != "" })
}

// Sharing returns the other sessions that work in the working copy of one
// session, oldest first.
func (s *sessionStore) Sharing(id string) []client.Session {
	return s.where(func(record sessionRecord) bool { return record.Shared != nil && record.Shared.Owner == id })
}

func (s *sessionStore) where(keep func(sessionRecord) bool) []client.Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []client.Session
	for _, record := range s.state.Sessions {
		if keep(record) {
			out = append(out, record.shown())
		}
	}
	return out
}

// Reserve gives a session its id without adding it: what the session needs can
// be made while nobody can find it. Add or Release has to follow. The number of
// the id is stored at once, so an id whose daemon died before the session was
// added is not given out again.
func (s *sessionStore) Reserve(in client.SessionCreate) (client.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, err := s.newSessionLocked(in)
	if err != nil {
		return client.Session{}, err
	}
	if err := s.persistLocked(); err != nil {
		return client.Session{}, err
	}
	if s.reserved == nil {
		s.reserved = map[string]struct{}{}
	}
	s.reserved[session.ID] = struct{}{}
	return session, nil
}

// Add adds a session that Reserve prepared, whole and in one write. With a first
// message it is in the transcript before anybody can find the session. It returns
// the session as the list shows it from then on.
func (s *sessionStore) Add(session client.Session, first *client.SessionSend) (client.Session, client.SessionMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addLocked(session, first)
}

// botSession is what the session store needs to open or retune the conversation
// session of one native bot: the bot it belongs to and the settings that bot
// gives it. The id of the session is derived from the bot id, so no bot ever
// needs a second identifier stored beside it.
type botSession struct {
	// BotID is the native bot the session belongs to.
	BotID string
	// Title is the name the session is listed under.
	Title string
	// Agent and Account are the coding agent and the added account the session
	// runs in, exactly as the bot names them.
	Agent   string
	Account string
	// Options are the values the person picked for the options of the agent.
	Options map[string]string
}

// AddBot adds the one conversation session of a native bot and returns it as the
// list shows it. A bot that already holds a session is refused instead of given
// a second one: a bot answers in one conversation.
func (s *sessionStore) AddBot(in botSession) (client.Session, error) {
	if strings.TrimSpace(in.BotID) == "" {
		return client.Session{}, errors.New("a bot id is required")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = in.BotID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := botSessionID(in.BotID)
	if s.indexLocked(id) >= 0 {
		return client.Session{}, fmt.Errorf("session %q already exists", id)
	}
	stamp := s.now().UTC()
	session := client.Session{
		ID: id, Kind: client.SessionKindBot, BotID: in.BotID, Title: title, Tier: defaultSessionTier,
		Agent: strings.TrimSpace(in.Agent), Account: strings.TrimSpace(in.Account), Options: cloneSessionOptions(in.Options),
		CreatedAt: stamp, UpdatedAt: stamp,
	}
	added, _, err := s.addLocked(session, nil)
	return added, err
}

// retuneBotSession makes the session of one bot carry the settings that bot has
// now, so the next launch of its agent runs with them. The transcript stays
// where it is: clearing the conversation is what clearConversation does.
func (s *sessionStore) retuneBotSession(id string, in botSession) (client.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return client.Session{}, fmt.Errorf("%w: %s", errSessionNotFound, id)
	}
	previous := s.state.Sessions[index]
	record := &s.state.Sessions[index]
	if title := strings.TrimSpace(in.Title); title != "" {
		record.Session.Title = title
	}
	record.Session.Agent, record.Session.Account = strings.TrimSpace(in.Agent), strings.TrimSpace(in.Account)
	record.Session.Options = cloneSessionOptions(in.Options)
	record.Session.UpdatedAt = s.now().UTC()
	if err := s.persistLocked(); err != nil {
		s.state.Sessions[index] = previous
		return client.Session{}, err
	}
	return record.shown(), nil
}

// clearConversation empties the transcript of one session and forgets the
// conversation the provider held, so the next message starts a new one. The
// session keeps its id, its kind and its title: a bot whose conversation was
// cleared still answers as itself.
func (s *sessionStore) clearConversation(id string) (client.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return client.Session{}, fmt.Errorf("%w: %s", errSessionNotFound, id)
	}
	previous := s.state.Sessions[index]
	record := &s.state.Sessions[index]
	record.Messages = []client.SessionMessage{}
	record.ResumeID = ""
	record.Session.MessageCount = 0
	record.Session.Running = false
	record.Session.UpdatedAt = s.now().UTC()
	if err := s.persistLocked(); err != nil {
		s.state.Sessions[index] = previous
		return client.Session{}, err
	}
	return record.shown(), nil
}

// cloneSessionOptions copies the picked options of an agent, so a caller that
// keeps the map it handed in cannot change what the store holds.
func cloneSessionOptions(options map[string]string) map[string]string {
	if options == nil {
		return nil
	}
	out := make(map[string]string, len(options))
	maps.Copy(out, options)
	return out
}

// Release gives up what Reserve prepared. It changes nothing for a session that
// was added.
func (s *sessionStore) Release(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.reserved, id)
}

// newSessionLocked builds a session of its own id; the caller holds the lock.
func (s *sessionStore) newSessionLocked(in client.SessionCreate) (client.Session, error) {
	title := strings.TrimSpace(in.Title)
	project := strings.TrimSpace(in.ProjectID)
	if title == "" || project == "" {
		return client.Session{}, errors.New("projectId and title are required")
	}
	tier := strings.TrimSpace(in.Tier)
	if tier == "" {
		tier = defaultSessionTier
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		s.state.NextID++
		id = fmt.Sprintf("session-%d", s.state.NextID)
	}
	if _, taken := s.reserved[id]; taken || s.indexLocked(id) >= 0 {
		return client.Session{}, fmt.Errorf("session %q already exists", id)
	}
	stamp := s.now().UTC()
	return client.Session{
		ID: id, ProjectID: project, Title: title, Tier: tier, Running: in.Running, Agent: in.Agent, Account: in.Account, Options: in.Options, ParentID: in.ParentID,
		CreatedAt: stamp, UpdatedAt: stamp,
	}, nil
}

// addLocked adds one session and stores it; the caller holds the lock.
func (s *sessionStore) addLocked(session client.Session, first *client.SessionSend) (client.Session, client.SessionMessage, error) {
	var message client.SessionMessage
	record := sessionRecord{Session: session, Messages: []client.SessionMessage{}}
	if first != nil {
		draft, err := newMessage(*first, nil)
		if err != nil {
			return client.Session{}, message, err
		}
		message = s.stampLocked(draft, session.ID)
		record.Messages = append(record.Messages, message)
		record.Session.MessageCount = 1
	}
	if session.ParentID != "" {
		parent := s.indexLocked(session.ParentID)
		if parent < 0 {
			return client.Session{}, client.SessionMessage{}, fmt.Errorf("%w: %s", errSessionNotFound, session.ParentID)
		}
		if owner, stored := s.state.Sessions[parent].workingCopy(); stored != nil && session.Worktree == nil {
			record.Shared = &sharedCopy{Owner: owner, Copy: *stored}
		}
	}
	s.state.Sessions = append(s.state.Sessions, record)
	if err := s.persistLocked(); err != nil {
		s.state.Sessions = s.state.Sessions[:len(s.state.Sessions)-1]
		return client.Session{}, client.SessionMessage{}, err
	}
	return record.shown(), message, nil
}

// Messages returns the newest limit messages of one session, oldest first.
func (s *sessionStore) Messages(sessionID string, limit int) ([]client.SessionMessage, error) {
	if sessionID == "" {
		return nil, errors.New("sessionId is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(sessionID)
	if index < 0 {
		return nil, fmt.Errorf("%w: %s", errSessionNotFound, sessionID)
	}
	messages := s.state.Sessions[index].Messages
	if limit > 0 && len(messages) > limit {
		messages = messages[len(messages)-limit:]
	}
	out := make([]client.SessionMessage, len(messages))
	copy(out, messages)
	return out, nil
}

// Send appends one message to a session transcript. The attachments are the
// images the caller stored for the message; a message that carries images may
// have no text at all.
func (s *sessionStore) Send(in client.SessionSend, attachments []client.SessionAttachment) (client.SessionMessage, error) {
	draft, err := newMessage(in, attachments)
	if err != nil {
		return client.SessionMessage{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(strings.TrimSpace(in.SessionID))
	if index < 0 {
		return client.SessionMessage{}, fmt.Errorf("%w: %s", errSessionNotFound, in.SessionID)
	}
	record := &s.state.Sessions[index]
	message := s.stampLocked(draft, record.Session.ID)
	previous := record.Messages
	previousSession := record.Session
	record.Messages = append(record.Messages, message)
	if len(record.Messages) > maxMessagesPerSession {
		record.Messages = append([]client.SessionMessage(nil), record.Messages[len(record.Messages)-maxMessagesPerSession:]...)
	}
	record.Session.MessageCount = len(record.Messages)
	record.Session.UpdatedAt = message.CreatedAt
	if err := s.persistLocked(); err != nil {
		record.Messages = previous
		record.Session = previousSession
		return client.SessionMessage{}, err
	}
	return message, nil
}

// newMessage checks a message and fills in what the caller may leave out.
func newMessage(in client.SessionSend, attachments []client.SessionAttachment) (client.SessionMessage, error) {
	text := strings.TrimRight(in.Text, " \t\r\n")
	if strings.TrimSpace(text) == "" && len(attachments) == 0 {
		return client.SessionMessage{}, errors.New("text is required")
	}
	if len(text) > maxMessageBytes || !utf8.ValidString(text) {
		return client.SessionMessage{}, fmt.Errorf("text must be valid UTF-8 of at most %d bytes", maxMessageBytes)
	}
	role := strings.TrimSpace(in.Role)
	switch role {
	case "":
		role = client.SessionRoleUser
	case client.SessionRoleUser, client.SessionRoleAgent, client.SessionRoleBot, client.SessionRoleSystem:
	default:
		return client.SessionMessage{}, fmt.Errorf("role %q is unknown", role)
	}
	author := strings.TrimSpace(in.Author)
	if author == "" {
		author = "You"
	}
	return client.SessionMessage{Role: role, Author: author, Text: text, Attachments: append([]client.SessionAttachment(nil), attachments...)}, nil
}

// stampLocked gives a message its id and its time; the caller holds the lock.
func (s *sessionStore) stampLocked(message client.SessionMessage, sessionID string) client.SessionMessage {
	s.state.NextID++
	message.ID, message.SessionID = fmt.Sprintf("msg-%d", s.state.NextID), sessionID
	message.CreatedAt = s.now().UTC()
	return message
}

// indexLocked finds a session; the caller holds the lock.
func (s *sessionStore) indexLocked(id string) int {
	for i := range s.state.Sessions {
		if s.state.Sessions[i].Session.ID == id {
			return i
		}
	}
	return -1
}

// persistLocked writes sessions.json atomically; the caller holds the lock.
func (s *sessionStore) persistLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o750); err != nil {
		return fmt.Errorf("honeycombd: create sessions directory: %w", err)
	}
	raw, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return fmt.Errorf("honeycombd: encode sessions: %w", err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return fmt.Errorf("honeycombd: write sessions: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("honeycombd: replace sessions: %w", err)
	}
	return nil
}

// minInt reports the smaller of a and b.
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
