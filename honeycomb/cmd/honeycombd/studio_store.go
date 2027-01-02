package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/sessionstore"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Files and limits of the Studio stores.
const (
	// sessionsFileName is the sessions file an older daemon kept its sessions
	// in. It is imported once and retired; the store itself is the index and the
	// transcripts named below.
	sessionsFileName      = "sessions.json"
	sessionsIndexFileName = "sessions.db"
	sessionsTranscriptDir = "sessions"
	maxMessagesPerSession = 1000
	maxMessageBytes       = 64 << 10
	defaultSessionTier    = "lead"
	interruptedTurnNotice = "The previous turn was interrupted because honeycombd restarted."
)

// errSessionNotFound reports a session id the store does not hold.
var errSessionNotFound = errors.New("honeycombd: session not found")

// sessionRecord is one session with its transcript and persisted turn work groups.
type sessionRecord struct {
	Session client.Session
	// ResumeID is the agent's own id of the conversation.
	ResumeID   string
	Messages   []client.SessionMessage
	WorkGroups []protocol.TurnWorkGroup
	// Shared is the working copy of another session this one works in. A
	// session that was handed out without a copy of its own works where the
	// session that asked for it works, and stays there when that one is deleted.
	Shared *sharedCopy
}

// sharedCopy is a working copy a session works in without owning it.
type sharedCopy = sessionstore.SharedCopy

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

// sessionFile is what the store holds of every session: the sessions themselves
// and the counter that names the next one.
type sessionFile struct {
	Sessions []sessionRecord
	NextID   int64
}

// sessionStore owns the agent sessions of the Studio and their transcripts. The
// metadata of every session lives in the index of the session store and every
// session has its own append-only transcript, so recording a message appends one
// line instead of rewriting every session.
type sessionStore struct {
	mu    sync.Mutex
	path  string
	now   func() time.Time
	state sessionFile
	// storage is where the metadata and the transcripts live.
	storage *sessionstore.Store
	// flushed holds, per session, the id of the last message its transcript
	// already carries, so a write only appends what is new.
	flushed map[string]string
	// reserved holds the ids of the sessions that are being made and that nobody
	// can find yet.
	reserved map[string]struct{}
}

// loadSessions opens the session store of a data directory: the index beside the
// sessions file and one transcript per session. A data directory an older daemon
// left still holds sessions.json, which is imported once and kept as
// sessions.json.bak; a corrupt one is reported instead of silently replaced.
func loadSessions(path string, now func() time.Time) (*sessionStore, error) {
	dir := filepath.Dir(path)
	storage, err := sessionstore.Open(context.Background(), sessionstore.Options{
		IndexPath:     filepath.Join(dir, sessionsIndexFileName),
		TranscriptDir: filepath.Join(dir, sessionsTranscriptDir),
		LegacyPath:    path,
		Now:           now,
	})
	if err != nil {
		return nil, fmt.Errorf("honeycombd: open sessions: %w", err)
	}
	snapshots, err := storage.Sessions(context.Background())
	if err != nil {
		_ = storage.Close()
		return nil, fmt.Errorf("honeycombd: read sessions: %w", err)
	}
	next, err := storage.NextID(context.Background())
	if err != nil {
		_ = storage.Close()
		return nil, fmt.Errorf("honeycombd: read session id: %w", err)
	}

	if now == nil {
		now = time.Now
	}
	store := &sessionStore{path: path, now: now, storage: storage, flushed: map[string]string{}}
	store.state.NextID = next
	var interrupted []int
	for _, snapshot := range snapshots {
		record := recordFromSession(snapshot.Record, snapshot.Messages, snapshot.WorkGroups)
		for _, msg := range record.Messages {
			if n, ok := parseMessageIDSeq(msg.ID); ok && n > store.state.NextID {
				store.state.NextID = n
			}
		}
		wasRunning := record.Session.Running
		// No agent survives its daemon, so a session that was working when an
		// earlier one died is not working now.
		record.Session.Running = false
		store.state.Sessions = append(store.state.Sessions, record)
		store.flushed[record.Session.ID] = lastMessageID(record.Messages)
		if wasRunning {
			interrupted = append(interrupted, len(store.state.Sessions)-1)
		}
	}
	for _, index := range interrupted {
		record := &store.state.Sessions[index]
		if !hasTrailingInterruptionNotice(record.Messages) {
			notice := store.stampLocked(client.SessionMessage{
				Role:   client.SessionRoleSystem,
				Author: "HoneyComb",
				Text:   interruptedTurnNotice,
			}, record.Session.ID)
			record.Messages = append(record.Messages, notice)
			if len(record.Messages) > maxMessagesPerSession {
				record.Messages = append([]client.SessionMessage(nil), record.Messages[len(record.Messages)-maxMessagesPerSession:]...)
			}
			record.Session.UpdatedAt = notice.CreatedAt
		}
		record.Session.MessageCount = len(record.Messages)
		if err := store.persistLocked(record.Session.ID); err != nil {
			_ = storage.Close()
			return nil, fmt.Errorf("honeycombd: record interrupted session %s: %w", record.Session.ID, err)
		}
	}
	return store, nil
}

func parseMessageIDSeq(id string) (int64, bool) {
	raw, ok := strings.CutPrefix(id, "msg-")
	if !ok || raw == "" {
		return 0, false
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func hasTrailingInterruptionNotice(messages []client.SessionMessage) bool {
	if len(messages) == 0 {
		return false
	}
	last := messages[len(messages)-1]
	return last.Role == client.SessionRoleSystem && last.Text == interruptedTurnNotice
}

// Close flushes what was appended and stops the session store. The daemon calls
// it when it stops, so a message whose transcript was appended but not synced
// reaches the disk.
func (s *sessionStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.storage == nil {
		return nil
	}
	err := s.storage.Close()
	s.storage = nil
	return err
}

// storeRecordOf is a session as the session store keeps it: everything but the
// messages, which live in the transcript of the session.
func storeRecordOf(record sessionRecord) sessionstore.Record {
	return sessionstore.Record{Session: record.Session, ResumeID: record.ResumeID, Shared: record.Shared}
}

// recordFromSession is the in-memory record of what the session store holds.
func recordFromSession(stored sessionstore.Record, messages []client.SessionMessage, workGroups []protocol.TurnWorkGroup) sessionRecord {
	if messages == nil {
		messages = []client.SessionMessage{}
	}
	return sessionRecord{
		Session:    stored.Session,
		ResumeID:   stored.ResumeID,
		Messages:   messages,
		WorkGroups: cloneTurnWorkGroups(workGroups),
		Shared:     stored.Shared,
	}
}

// lastMessageID is the id of the last message of a transcript, empty for a
// transcript without messages.
func lastMessageID(messages []client.SessionMessage) string {
	if len(messages) == 0 {
		return ""
	}
	return messages[len(messages)-1].ID
}

// messageIndex finds where a message sits in a transcript, so the messages after
// it are the ones that still have to be appended. The search runs backwards: the
// message a transcript ends with is almost always one of the last ones.
func messageIndex(messages []client.SessionMessage, id string) int {
	if id == "" {
		return -1
	}
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].ID == id {
			return i
		}
	}
	return -1
}

// Find returns one session without its messages or work groups.
func (s *sessionStore) Find(id string) (sessionRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return sessionRecord{}, false
	}
	record := s.state.Sessions[index]
	record.Messages = nil
	record.WorkGroups = nil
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
	if err := s.persistLocked(id); err != nil {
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
	if err := s.persistLocked(id); err != nil {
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
	var handedOut []string
	for i := range next {
		if next[i].Session.ParentID == id {
			next[i].Session.ParentID = ""
			handedOut = append(handedOut, next[i].Session.ID)
		}
	}
	s.state.Sessions = next
	// The sessions it handed out are saved first: whatever happens to the
	// transcript below, no session is left pointing at a session that is gone.
	if err := s.persistLocked(handedOut...); err != nil {
		s.state.Sessions = previous
		return client.Session{}, err
	}
	if err := s.storage.Delete(context.Background(), id); err != nil {
		s.state.Sessions = previous
		return client.Session{}, fmt.Errorf("honeycombd: delete session %s: %w", id, err)
	}
	delete(s.flushed, id)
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
	if err := s.persistLocked(id); err != nil {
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
	record.WorkGroups = nil
	record.ResumeID = ""
	record.Session.MessageCount = 0
	record.Session.Running = false
	record.Session.UpdatedAt = s.now().UTC()
	if err := s.storage.ReplaceWorkGroups(context.Background(), id, nil); err != nil {
		s.state.Sessions[index] = previous
		return client.Session{}, fmt.Errorf("honeycombd: clear work groups of %s: %w", id, err)
	}
	if err := s.persistLocked(id); err != nil {
		s.state.Sessions[index] = previous
		_ = s.storage.ReplaceWorkGroups(context.Background(), id, previous.WorkGroups)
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
	if err := s.persistLocked(session.ID); err != nil {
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
	if err := s.persistLocked(record.Session.ID); err != nil {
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

// persistLocked writes what changed: the messages that are not in a transcript
// yet, the metadata of the given sessions and the id counter. The caller holds
// the lock.
func (s *sessionStore) persistLocked(ids ...string) error {
	if s.storage == nil {
		return errors.New("honeycombd: session storage is closed")
	}
	// The sessions live in the directory of the sessions file: a data directory
	// that was removed, or that has something else in the way, is reported here
	// instead of the writes landing where nothing reads them.
	if err := os.MkdirAll(filepath.Dir(s.path), 0o750); err != nil {
		return fmt.Errorf("honeycombd: create sessions directory: %w", err)
	}
	records := make([]sessionstore.Record, 0, len(ids))
	for _, id := range ids {
		index := s.indexLocked(id)
		if index < 0 {
			continue
		}
		record := s.state.Sessions[index]
		if err := s.persistTranscriptLocked(record); err != nil {
			return err
		}
		records = append(records, storeRecordOf(record))
	}
	if err := s.storage.Save(context.Background(), s.state.NextID, records...); err != nil {
		return fmt.Errorf("honeycombd: write sessions: %w", err)
	}
	return nil
}

// persistTranscriptLocked writes the messages of one session to its transcript.
// Only the messages that are not there yet are appended; the transcript is
// rewritten only when what the store holds in memory no longer follows on from
// it, which is what a cleared conversation or a replaced transcript leaves. The
// caller holds the lock.
func (s *sessionStore) persistTranscriptLocked(record sessionRecord) error {
	id := record.Session.ID
	messages := record.Messages
	persisted, known := s.flushed[id]
	last := lastMessageID(messages)
	if known && persisted == last {
		return nil
	}
	if !known && len(messages) == 0 {
		s.flushed[id] = ""
		return nil
	}
	if index := messageIndex(messages, persisted); known && index >= 0 {
		if delta := messages[index+1:]; len(delta) > 0 {
			if err := s.storage.AppendMessages(context.Background(), id, delta...); err != nil {
				return fmt.Errorf("honeycombd: append transcript of %s: %w", id, err)
			}
		}
		s.flushed[id] = last
		return nil
	}
	if err := s.storage.ReplaceMessages(context.Background(), id, messages); err != nil {
		return fmt.Errorf("honeycombd: write transcript of %s: %w", id, err)
	}
	s.flushed[id] = last
	return nil
}

// RecordWorkGroup persists one finished turn work group for sessionID and keeps
// the in-memory history in sync.
func (s *sessionStore) RecordWorkGroup(sessionID string, group protocol.TurnWorkGroup) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return errors.New("sessionId is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.storage == nil {
		return errors.New("honeycombd: session storage is closed")
	}
	index := s.indexLocked(sessionID)
	if index < 0 {
		return fmt.Errorf("%w: %s", errSessionNotFound, sessionID)
	}
	if group.SessionID == "" {
		group.SessionID = sessionID
	}
	if err := s.storage.AppendWorkGroup(context.Background(), sessionID, group); err != nil {
		return fmt.Errorf("honeycombd: record work group of %s: %w", sessionID, err)
	}
	stored, err := s.storage.WorkGroups(context.Background(), sessionID)
	if err != nil {
		return fmt.Errorf("honeycombd: reload work groups of %s: %w", sessionID, err)
	}
	s.state.Sessions[index].WorkGroups = cloneTurnWorkGroups(stored)
	return nil
}

// WorkGroups returns the newest limit persisted turn work groups of sessionID,
// oldest first. A limit of 0 or less returns all persisted groups.
func (s *sessionStore) WorkGroups(sessionID string, limit int) ([]protocol.TurnWorkGroup, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, errors.New("sessionId is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(sessionID)
	if index < 0 {
		return nil, fmt.Errorf("%w: %s", errSessionNotFound, sessionID)
	}
	groups := s.state.Sessions[index].WorkGroups
	if limit > 0 && len(groups) > limit {
		groups = groups[len(groups)-limit:]
	}
	return cloneTurnWorkGroups(groups), nil
}

// RecordWorkGroup implements agentsession.WorkGroupStore.
func (s agentStore) RecordWorkGroup(id string, group protocol.TurnWorkGroup) error {
	return s.d.sessions.RecordWorkGroup(id, group)
}

// WorkGroups implements agentsession.WorkGroupStore.
func (s agentStore) WorkGroups(id string, limit int) []protocol.TurnWorkGroup {
	groups, err := s.d.sessions.WorkGroups(id, limit)
	if err != nil {
		return nil
	}
	return groups
}

func cloneTurnWorkGroup(group protocol.TurnWorkGroup) protocol.TurnWorkGroup {
	out := group
	if group.EndedAt != nil {
		ended := *group.EndedAt
		out.EndedAt = &ended
	}
	if len(group.Steps) > 0 {
		out.Steps = append([]protocol.TurnWorkStep(nil), group.Steps...)
	}
	if len(group.SubagentResults) > 0 {
		out.SubagentResults = append([]protocol.SubagentResultCard(nil), group.SubagentResults...)
	}
	return out
}

func cloneTurnWorkGroups(groups []protocol.TurnWorkGroup) []protocol.TurnWorkGroup {
	if len(groups) == 0 {
		return nil
	}
	out := make([]protocol.TurnWorkGroup, len(groups))
	for i, group := range groups {
		out[i] = cloneTurnWorkGroup(group)
	}
	return out
}

// minInt reports the smaller of a and b.
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
