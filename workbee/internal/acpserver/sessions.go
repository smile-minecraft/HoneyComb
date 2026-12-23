package acpserver

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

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
	Careful   bool            `json:"careful,omitempty"`
	Tracking  *swarm.Tracking `json:"tracking,omitempty"`
	Turns     []Turn          `json:"turns,omitempty"`
	CreatedAt time.Time       `json:"createdAt"`
	UpdatedAt time.Time       `json:"updatedAt"`
}

// clone returns a deep copy of the snapshot.
func (s SessionSnapshot) clone() SessionSnapshot {
	out := s
	out.ScopePaths = append([]string(nil), s.ScopePaths...)
	out.AllowedPresets = append([]string(nil), s.AllowedPresets...)
	out.MCPServers = append([]protocol.MCPServerSpec(nil), s.MCPServers...)
	out.Turns = append([]Turn(nil), s.Turns...)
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
	return &sessionState{snapshot: snapshot}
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

// appendTurn stores one finished turn and stamps the update time.
func (s *sessionState) appendTurn(turn Turn, now time.Time) SessionSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshot.Turns = append(s.snapshot.Turns, turn)
	s.snapshot.UpdatedAt = now
	return s.snapshot.clone()
}

// sessionStore keeps the live sessions and their snapshots on disk.
type sessionStore struct {
	mu       sync.Mutex
	sessions map[string]*sessionState
	dir      string
	now      func() time.Time
}

// newSessionStore builds a store. An empty dataDir disables persistence.
func newSessionStore(dataDir string, now func() time.Time) (*sessionStore, error) {
	store := &sessionStore{sessions: make(map[string]*sessionState), now: now}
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

// add registers one session in memory.
func (st *sessionStore) add(session *sessionState) {
	st.mu.Lock()
	st.sessions[session.Snapshot().SessionID] = session
	st.mu.Unlock()
}

// lookup resolves a live session.
func (st *sessionStore) lookup(sessionID string) (*sessionState, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	session, ok := st.sessions[strings.TrimSpace(sessionID)]
	return session, ok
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
// is disabled.
func (st *sessionStore) save(session *sessionState) error {
	if st.dir == "" {
		return nil
	}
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
