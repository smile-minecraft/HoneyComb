package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Files and limits of the Studio stores.
const (
	sessionsFileName       = "sessions.json"
	maxMessagesPerSession  = 1000
	maxMessageBytes        = 64 << 10
	maxNotifications       = 500
	defaultNotificationTop = 100
	defaultSessionTier     = "lead"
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

// Create opens a session.
func (s *sessionStore) Create(in client.SessionCreate) (client.Session, error) {
	title := strings.TrimSpace(in.Title)
	project := strings.TrimSpace(in.ProjectID)
	if title == "" || project == "" {
		return client.Session{}, errors.New("projectId and title are required")
	}
	tier := strings.TrimSpace(in.Tier)
	if tier == "" {
		tier = defaultSessionTier
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := strings.TrimSpace(in.ID)
	if id == "" {
		s.state.NextID++
		id = fmt.Sprintf("session-%d", s.state.NextID)
	}
	if s.indexLocked(id) >= 0 {
		return client.Session{}, fmt.Errorf("session %q already exists", id)
	}
	stamp := s.now().UTC()
	session := client.Session{
		ID: id, ProjectID: project, Title: title, Tier: tier, Running: in.Running, Agent: in.Agent,
		CreatedAt: stamp, UpdatedAt: stamp,
	}
	s.state.Sessions = append(s.state.Sessions, sessionRecord{Session: session, Messages: []client.SessionMessage{}})
	if err := s.persistLocked(); err != nil {
		s.state.Sessions = s.state.Sessions[:len(s.state.Sessions)-1]
		return client.Session{}, err
	}
	return session, nil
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

// Send appends one message to a session transcript.
func (s *sessionStore) Send(in client.SessionSend) (client.SessionMessage, error) {
	text := strings.TrimRight(in.Text, " \t\r\n")
	if strings.TrimSpace(text) == "" {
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
		Role: role, Author: author, Text: text, CreatedAt: stamp,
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

// notificationFeed keeps the newest notifications in memory. The unread
// counters live in the persisted badge projection; the feed is what the
// notification drawer lists.
type notificationFeed struct {
	mu     sync.Mutex
	now    func() time.Time
	items  []client.NotificationItem
	nextID int64
}

// newNotificationFeed builds an empty feed.
func newNotificationFeed(now func() time.Time) *notificationFeed {
	return &notificationFeed{now: now}
}

// Push adds one notification.
func (f *notificationFeed) Push(in client.NotificationPush) (client.NotificationItem, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return client.NotificationItem{}, errors.New("title is required")
	}
	level := strings.TrimSpace(in.Level)
	switch level {
	case "":
		level = client.NotificationInfo
	case client.NotificationInfo, client.NotificationSuccess, client.NotificationWarning, client.NotificationError:
	default:
		return client.NotificationItem{}, fmt.Errorf("level %q is unknown", level)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	item := client.NotificationItem{
		ID: fmt.Sprintf("notification-%d", f.nextID), Title: title, Body: strings.TrimSpace(in.Body),
		Level: level, ProjectID: strings.TrimSpace(in.ProjectID), ChannelID: strings.TrimSpace(in.ChannelID),
		Domain: strings.TrimSpace(in.Domain), Alert: in.Alert || level == client.NotificationError,
		CreatedAt: f.now().UTC(),
	}
	f.items = append(f.items, item)
	if len(f.items) > maxNotifications {
		f.items = append([]client.NotificationItem(nil), f.items[len(f.items)-maxNotifications:]...)
	}
	return item, nil
}

// List returns the newest limit notifications, newest first.
func (f *notificationFeed) List(limit int) []client.NotificationItem {
	if limit <= 0 {
		limit = defaultNotificationTop
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]client.NotificationItem, 0, minInt(limit, len(f.items)))
	for i := len(f.items) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, f.items[i])
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// countUnread adds one pushed notification to the badge projection.
func countUnread(state protocol.NotificationBadgeState, item client.NotificationItem, now time.Time) protocol.NotificationBadgeState {
	next := cloneBadge(state)
	next.TotalUnread++
	bump := func(counts *map[string]int64, key string) {
		if key == "" {
			return
		}
		if *counts == nil {
			*counts = map[string]int64{}
		}
		(*counts)[key]++
	}
	bump(&next.ByProject, item.ProjectID)
	bump(&next.ByChannel, item.ChannelID)
	bump(&next.ByDomain, item.Domain)
	if item.Alert {
		next.HasAlert = true
	}
	next.UpdatedAt = now.UTC()
	return next
}

// minInt reports the smaller of a and b.
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
