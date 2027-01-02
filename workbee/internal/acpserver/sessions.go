package acpserver

import (
	"container/list"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// Session layout under the data directory.
const (
	// SessionDirName is the directory that holds the session snapshots.
	SessionDirName = "sessions"
	// sessionFileExt is the snapshot file extension.
	sessionFileExt = ".json"
)

// Turn records one prompt of a session.
type Turn struct {
	// Prompt is the task text of the turn with the tracking comment removed.
	Prompt string `json:"prompt"`
	// RunID is the bee run that answered the turn.
	RunID string `json:"runId,omitempty"`
	// State is the terminal run state.
	State string `json:"state,omitempty"`
	// StopReason is the WorkBee stop reason of the run.
	StopReason string `json:"stopReason,omitempty"`
	// FinalMessage is the last assistant text of the run.
	FinalMessage string `json:"finalMessage,omitempty"`
	// Steps counts the model requests of the run.
	Steps int64 `json:"steps"`
	// Tracking is the attribution the prompt carried, when it carried one.
	Tracking *swarm.Tracking `json:"tracking,omitempty"`
	// StartedAt and EndedAt bound the turn.
	StartedAt time.Time  `json:"startedAt"`
	EndedAt   *time.Time `json:"endedAt,omitempty"`
}

// SessionSnapshot is the persisted state of one ACP session. A session/load of
// an existing snapshot continues the session in place, appending further turns
// without losing the earlier attribution.
type SessionSnapshot struct {
	SessionID      string                   `json:"sessionId"`
	ProjectID      string                   `json:"projectId,omitempty"`
	WorkID         string                   `json:"workId,omitempty"`
	Cwd            string                   `json:"cwd,omitempty"`
	WorktreePath   string                   `json:"worktreePath,omitempty"`
	BranchName     string                   `json:"branchName,omitempty"`
	ScopePaths     []string                 `json:"scopePaths,omitempty"`
	AllowedPresets []string                 `json:"allowedPresets,omitempty"`
	Role           string                   `json:"role,omitempty"`
	Model          string                   `json:"model,omitempty"`
	MCPServers     []protocol.MCPServerSpec `json:"mcpServers,omitempty"`
	// Careful runs the next prompt in careful mode.
	Careful  bool            `json:"careful,omitempty"`
	Tracking *swarm.Tracking `json:"tracking,omitempty"`
	Turns    []Turn          `json:"turns,omitempty"`
	// CheckpointMessages is the newest governed transcript of the session: the
	// messages of the last finished step of the last run, already compressed
	// by the context governance of the agent loop. The next prompt resumes it,
	// so a follow-up turn, a session/load restart and a retry after a failed
	// run all keep the conversation and the tool results it carries.
	CheckpointMessages []llm.Message `json:"checkpointMessages,omitempty"`
	// LastCheckpointStep counts the model requests the run that produced
	// CheckpointMessages issued.
	LastCheckpointStep int64     `json:"lastCheckpointStep,omitempty"`
	CreatedAt          time.Time `json:"createdAt"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

// clone returns a deep copy of the snapshot.
func (s SessionSnapshot) clone() SessionSnapshot {
	out := s
	out.ScopePaths = append([]string(nil), s.ScopePaths...)
	out.AllowedPresets = append([]string(nil), s.AllowedPresets...)
	out.MCPServers = cloneMCPServers(s.MCPServers)
	out.Turns = append([]Turn(nil), s.Turns...)
	out.CheckpointMessages = copyMessages(s.CheckpointMessages)
	if s.Tracking != nil {
		tracking := *s.Tracking
		tracking.ScopePaths = append([]string(nil), s.Tracking.ScopePaths...)
		out.Tracking = &tracking
	}
	return out
}

// sessionState is the live state of one session.
type sessionState struct {
	mu          sync.Mutex
	snapshot    SessionSnapshot
	activeRunID string
}

// newSessionState wraps a snapshot.
func newSessionState(snapshot SessionSnapshot) *sessionState {
	return &sessionState{snapshot: snapshot.clone()}
}

func (s *sessionState) setMCPServers(servers []protocol.MCPServerSpec, now time.Time) SessionSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshot.MCPServers = cloneMCPServers(servers)
	s.snapshot.UpdatedAt = now
	return s.snapshot.clone()
}

// cloneMCPServers deep copies MCP server specs including slices and maps.
func cloneMCPServers(servers []protocol.MCPServerSpec) []protocol.MCPServerSpec {
	if len(servers) == 0 {
		return nil
	}
	out := make([]protocol.MCPServerSpec, len(servers))
	for i, spec := range servers {
		copied := spec
		if len(spec.Args) > 0 {
			copied.Args = append([]string(nil), spec.Args...)
		} else if spec.Args != nil {
			copied.Args = []string{}
		}
		if len(spec.Scopes) > 0 {
			copied.Scopes = append([]string(nil), spec.Scopes...)
		} else if spec.Scopes != nil {
			copied.Scopes = []string{}
		}
		copied.Env = maps.Clone(spec.Env)
		copied.Headers = maps.Clone(spec.Headers)
		out[i] = copied
	}
	return out
}

// sessionID reports the identifier of the session without copying it.
func (s *sessionState) sessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshot.SessionID
}

// Snapshot returns a deep copy of the session state.
func (s *sessionState) Snapshot() SessionSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshot.clone()
}

// ActiveRun reports the run id a session is currently waiting for.
func (s *sessionState) ActiveRun() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeRunID
}

// beginRun reserves runID as the active run of the session. It returns the run
// that is already active and false when the session is busy, so looking for an
// active run and claiming it happen in one critical section.
func (s *sessionState) beginRun(runID string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeRunID != "" {
		return s.activeRunID, false
	}
	s.activeRunID = runID
	return "", true
}

// clearActiveRun drops the active run when it matches runID.
func (s *sessionState) clearActiveRun(runID string) {
	s.mu.Lock()
	if s.activeRunID == runID {
		s.activeRunID = ""
	}
	s.mu.Unlock()
}

// applyTracking merges the attribution of a tracking comment into the session.
func (s *sessionState) applyTracking(tracking swarm.Tracking) SessionSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	if tracking.ProjectID != "" {
		s.snapshot.ProjectID = tracking.ProjectID
	}
	if tracking.WorkID != "" {
		s.snapshot.WorkID = tracking.WorkID
	}
	if tracking.BranchName != "" {
		s.snapshot.BranchName = tracking.BranchName
	}
	if len(tracking.ScopePaths) > 0 {
		s.snapshot.ScopePaths = append([]string(nil), tracking.ScopePaths...)
	}
	copied := tracking
	copied.ScopePaths = append([]string(nil), tracking.ScopePaths...)
	s.snapshot.Tracking = &copied
	return s.snapshot.clone()
}

// setCareful picks careful mode for the prompts that follow.
func (s *sessionState) setCareful(careful bool, now time.Time) SessionSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshot.Careful = careful
	s.snapshot.UpdatedAt = now
	return s.snapshot.clone()
}

// applyCheckpoint stores the newest checkpoint transcript of the session and
// stamps the update time, so the next prompt of the session resumes it.
func (s *sessionState) applyCheckpoint(messages []llm.Message, step int64, now time.Time) SessionSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshot.CheckpointMessages = copyMessages(messages)
	s.snapshot.LastCheckpointStep = step
	s.snapshot.UpdatedAt = now
	return s.snapshot.clone()
}

// appendTurn stores one finished turn and stamps the update time.
func (s *sessionState) appendTurn(turn Turn, now time.Time) SessionSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshot.Turns = append(s.snapshot.Turns, turn)
	s.snapshot.UpdatedAt = now
	return s.snapshot.clone()
}

// copyMessages deep copies a transcript, so a snapshot never shares blocks
// with the session that handed them over.
func copyMessages(messages []llm.Message) []llm.Message {
	if len(messages) == 0 {
		return nil
	}
	copied := make([]llm.Message, len(messages))
	for i, message := range messages {
		blocks := make([]llm.ContentBlock, len(message.Blocks))
		for j, block := range message.Blocks {
			duplicated := block
			if block.ToolCall != nil {
				call := *block.ToolCall
				duplicated.ToolCall = &call
			}
			if block.ToolResult != nil {
				result := *block.ToolResult
				duplicated.ToolResult = &result
			}
			blocks[j] = duplicated
		}
		copied[i] = llm.Message{Role: message.Role, Blocks: blocks}
	}
	return copied
}

// defaultMaxSessions bounds how many sessions a store keeps in memory. A cold
// session that falls out of the bound is dropped from memory and read back
// from its snapshot by the next session/load, so the bound costs one file read
// instead of unbounded growth in a long-lived server.
const defaultMaxSessions = 50

// sessionStore keeps the live sessions and their snapshots on disk.
//
// At most limit sessions stay in memory, ordered by recency: every add and
// every hit moves a session to the front of the order, and a session that
// would grow the store past the limit is dropped from the back. A session with
// a run in flight is never dropped, so the store may hold the limit plus the
// sessions that are busy right now. Dropping a session releases memory only:
// the snapshot on disk stays, so session/load resumes the session.
type sessionStore struct {
	mu       sync.Mutex
	saveMu   sync.Mutex
	sessions map[string]*sessionState
	// recency orders the live sessions from most to least recently used and
	// index maps a session id to its place in that order.
	recency *list.List
	index   map[string]*list.Element
	// limit is the in-memory session cap. Zero or less keeps every session.
	limit int
	dir   string
	now   func() time.Time
}

// newSessionStore builds a store. An empty dataDir disables persistence.
func newSessionStore(dataDir string, now func() time.Time) (*sessionStore, error) {
	store := &sessionStore{
		sessions: make(map[string]*sessionState),
		recency:  list.New(),
		index:    make(map[string]*list.Element),
		limit:    defaultMaxSessions,
		now:      now,
	}
	trimmed := strings.TrimSpace(dataDir)
	if trimmed == "" {
		return store, nil
	}
	absolute, err := filepath.Abs(trimmed)
	if err != nil {
		return nil, fmt.Errorf("acpserver: resolve data directory: %w", err)
	}
	dir := filepath.Join(absolute, SessionDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("acpserver: create session directory: %w", err)
	}
	store.dir = dir
	return store, nil
}

// Dir reports the snapshot directory, empty when persistence is disabled.
func (st *sessionStore) Dir() string { return st.dir }

// add registers one session in memory and releases the coldest idle sessions
// when the store grew past its limit.
func (st *sessionStore) add(session *sessionState) {
	id := session.sessionID()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.sessions[id] = session
	st.touchLocked(id)
	st.evictLocked(id)
}

// lookup resolves a live session and counts the hit as a use, so a session the
// client keeps addressing stays in memory over the colder ones.
func (st *sessionStore) lookup(sessionID string) (*sessionState, bool) {
	trimmed := strings.TrimSpace(sessionID)
	st.mu.Lock()
	defer st.mu.Unlock()
	session, ok := st.sessions[trimmed]
	if !ok {
		return nil, false
	}
	st.touchLocked(trimmed)
	return session, true
}

// evict drops one session from memory, provided no run is in flight in it. The
// snapshot on disk stays, so a later session/load resumes the session. It
// reports whether the entry was released.
func (st *sessionStore) evict(sessionID string) bool {
	trimmed := strings.TrimSpace(sessionID)
	st.mu.Lock()
	defer st.mu.Unlock()
	element, ok := st.index[trimmed]
	if !ok {
		return false
	}
	if session, live := st.sessions[trimmed]; live && session.ActiveRun() != "" {
		return false
	}
	st.dropLocked(element)
	return true
}

// remove releases the in-memory state of a session that was closed. Unlike an
// eviction it does not look at the active run: the caller drives the lifecycle
// and already knows the session is done. The snapshot on disk stays untouched.
func (st *sessionStore) remove(sessionID string) bool {
	trimmed := strings.TrimSpace(sessionID)
	st.mu.Lock()
	defer st.mu.Unlock()
	element, ok := st.index[trimmed]
	if !ok {
		return false
	}
	st.dropLocked(element)
	return true
}

// setLimit bounds how many sessions stay in memory. Zero or less keeps every
// session, which is how the store behaved before eviction existed. Lowering the
// limit releases the coldest idle sessions right away.
func (st *sessionStore) setLimit(limit int) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.limit = limit
	st.evictLocked("")
}

// size reports how many sessions the store keeps in memory.
func (st *sessionStore) size() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	return len(st.sessions)
}

// trim releases the coldest idle sessions so the store fits its limit again.
func (st *sessionStore) trim(used string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.evictLocked(used)
}

// touchLocked marks a session as the most recently used one. The caller holds
// st.mu.
func (st *sessionStore) touchLocked(id string) {
	if element, ok := st.index[id]; ok {
		st.recency.MoveToFront(element)
		return
	}
	st.index[id] = st.recency.PushFront(id)
}

// evictLocked releases the coldest idle sessions until the store fits its limit
// again. The session that was just used is kept, so registering or saving a
// session can never drop that very session, and a store whose live sessions are
// all busy waits for a run to settle instead of dropping one of them. The
// caller holds st.mu.
func (st *sessionStore) evictLocked(used string) {
	if st.limit <= 0 {
		return
	}
	for st.recency.Len() > st.limit {
		victim := st.coldestIdleLocked(used)
		if victim == nil {
			return
		}
		st.dropLocked(victim)
	}
}

// coldestIdleLocked walks the recency order from the back and returns the first
// session that is neither the one just used nor busy with a run. The caller
// holds st.mu.
func (st *sessionStore) coldestIdleLocked(used string) *list.Element {
	for element := st.recency.Back(); element != nil; element = element.Prev() {
		id, _ := element.Value.(string)
		if id == used {
			continue
		}
		if session, ok := st.sessions[id]; ok && session.ActiveRun() == "" {
			return element
		}
	}
	return nil
}

// dropLocked removes one session from memory without touching its snapshot on
// disk. The caller holds st.mu.
func (st *sessionStore) dropLocked(element *list.Element) {
	id, _ := element.Value.(string)
	st.recency.Remove(element)
	delete(st.index, id)
	delete(st.sessions, id)
}

// load resolves a session from memory, then from its snapshot on disk. The
// returned session is registered in memory, so a later prompt continues it in
// place.
func (st *sessionStore) load(sessionID string) (*sessionState, error) {
	trimmed := strings.TrimSpace(sessionID)
	if !validSessionID(trimmed) {
		return nil, ErrSessionNotFound
	}
	if session, ok := st.lookup(trimmed); ok {
		return session, nil
	}
	if st.dir == "" {
		return nil, ErrSessionNotFound
	}
	path := st.snapshotPath(trimmed)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrSessionNotFound
		}
		return nil, fmt.Errorf("acpserver: read session snapshot: %w", err)
	}
	var snapshot SessionSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return nil, fmt.Errorf("acpserver: decode session snapshot %s: %w", filepath.Base(path), err)
	}
	if snapshot.SessionID == "" {
		snapshot.SessionID = trimmed
	}
	if !validSessionID(snapshot.SessionID) || snapshot.SessionID != trimmed {
		return nil, ErrSessionNotFound
	}
	session := newSessionState(snapshot)
	st.add(session)
	return session, nil
}

// save writes the session snapshot atomically. It is a no-op when persistence
// is disabled. Saving is also where the store catches up with its limit: the
// caller saves a session when its turn settled, which is the moment sessions
// stop being pinned by a run.
func (st *sessionStore) save(session *sessionState) error {
	defer st.trim(session.sessionID())
	if st.dir == "" {
		return nil
	}
	st.saveMu.Lock()
	defer st.saveMu.Unlock()
	snapshot := session.Snapshot()
	if !validSessionID(snapshot.SessionID) {
		return fmt.Errorf("acpserver: refusing to persist an invalid session id %q", snapshot.SessionID)
	}
	encoded, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return fmt.Errorf("acpserver: encode session snapshot: %w", err)
	}
	encoded = append(encoded, '\n')
	path := st.snapshotPath(snapshot.SessionID)
	temp, err := os.CreateTemp(st.dir, ".session-*.tmp")
	if err != nil {
		return fmt.Errorf("acpserver: stage session snapshot: %w", err)
	}
	tempPath := temp.Name()
	if _, err := temp.Write(encoded); err != nil {
		_ = temp.Close()
		_ = os.Remove(tempPath)
		return fmt.Errorf("acpserver: write session snapshot: %w", err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("acpserver: close session snapshot: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("acpserver: replace session snapshot: %w", err)
	}
	return nil
}

// snapshotPath resolves the snapshot file of one session id.
func (st *sessionStore) snapshotPath(sessionID string) string {
	return filepath.Join(st.dir, sessionID+sessionFileExt)
}

// newSessionID generates a session identifier.
func newSessionID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("session-%d", time.Now().UnixNano())
	}
	return "session-" + hex.EncodeToString(buf[:])
}

// validSessionID reports whether id is safe to use as a snapshot file name.
func validSessionID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return id != "." && id != ".."
}
