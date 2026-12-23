package main

import (
	"encoding/json"
	"errors"
	"fmt"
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
	return s.state.Sessions[index].Session, nil
}

// Delete removes one session and its transcript, returning the session that
// was removed.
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
		out = append(out, record.Session)
	}
	return out
}

// Create adds one session.
func (s *sessionStore) Create(in client.SessionCreate) (client.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, err := s.newSessionLocked(in)
	if err != nil {
		return client.Session{}, err
	}
	if err := s.addLocked(session); err != nil {
		return client.Session{}, err
	}
	return session, nil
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

// Add adds a session that Reserve prepared, whole and in one write.
func (s *sessionStore) Add(session client.Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addLocked(session)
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
		ID: id, ProjectID: project, Title: title, Tier: tier, Running: in.Running, Agent: in.Agent, Account: in.Account, Options: in.Options,
		CreatedAt: stamp, UpdatedAt: stamp,
	}, nil
}

// addLocked adds one session and stores it; the caller holds the lock.
func (s *sessionStore) addLocked(session client.Session) error {
	s.state.Sessions = append(s.state.Sessions, sessionRecord{Session: session, Messages: []client.SessionMessage{}})
	if err := s.persistLocked(); err != nil {
		s.state.Sessions = s.state.Sessions[:len(s.state.Sessions)-1]
		return err
	}
	return nil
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
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(strings.TrimSpace(in.SessionID))
	if index < 0 {
		return client.SessionMessage{}, fmt.Errorf("%w: %s", errSessionNotFound, in.SessionID)
	}
	record := &s.state.Sessions[index]
	s.state.NextID++
	stamp := s.now().UTC()
	message := client.SessionMessage{
		ID: fmt.Sprintf("msg-%d", s.state.NextID), SessionID: record.Session.ID,
		Role: role, Author: author, Text: text, Attachments: append([]client.SessionAttachment(nil), attachments...), CreatedAt: stamp,
	}
	previous := record.Messages
	previousSession := record.Session
	record.Messages = append(record.Messages, message)
	if len(record.Messages) > maxMessagesPerSession {
		record.Messages = append([]client.SessionMessage(nil), record.Messages[len(record.Messages)-maxMessagesPerSession:]...)
	}
	record.Session.MessageCount = len(record.Messages)
	record.Session.UpdatedAt = stamp
	if err := s.persistLocked(); err != nil {
		record.Messages = previous
		record.Session = previousSession
		return client.SessionMessage{}, err
	}
	return message, nil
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
