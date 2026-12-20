package genui

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// recordVersion is the schema version of a persisted SessionRecord.
const recordVersion = 1

// ArtifactRecord is one persisted artifact with the runtime bookkeeping that
// must survive a restart: its expiry, its LRU stamp and the nodes already
// decided.
type ArtifactRecord struct {
	Artifact        protocol.UIArtifact `json:"artifact"`
	ExpiresAt       *time.Time          `json:"expiresAt,omitempty"`
	UseSeq          int64               `json:"useSeq,omitempty"`
	ResolvedNodeIDs []string            `json:"resolvedNodeIds,omitempty"`
}

// ProcessedRequest is the idempotency record of one handled UIActionEvent. The
// ack is stored verbatim so a duplicate delivery returns the first outcome.
//
// RequestIds are scoped to their session: the session document is the unit of
// persistence, so the idempotency key is the pair (sessionId, requestId).
//
// A record written before the ActionRouter was called carries Pending together
// with the in-flight ack (status "queued"). A retry that meets a pending record
// replays that ack instead of delivering the action a second time, and a crash
// between the two saves leaves the placeholder on disk.
type ProcessedRequest struct {
	RequestID  string               `json:"requestId"`
	Ack        protocol.UIActionAck `json:"ack"`
	RecordedAt time.Time            `json:"recordedAt,omitempty"`
	Seq        int64                `json:"seq,omitempty"`
	Pending    bool                 `json:"pending,omitempty"`
	ArtifactID string               `json:"artifactId,omitempty"`
	NodeID     string               `json:"nodeId,omitempty"`
	ActionID   string               `json:"actionId,omitempty"`
}

// PendingDecision is one queued approval decision the ActionRouter has not
// settled yet. The card stays pending and its status is not decided while the
// decision is queued; the record only locks the approvalId against a second
// decision and remembers the outcome the worker is applying.
//
// It is persisted so a restart can see that the decision never finished. A
// pending decision found on load belongs to a router worker of the boot that
// queued it, and that boot is gone, so the runtime withdraws it: the card stays
// pending and a client may decide it again.
type PendingDecision struct {
	RequestID  string                  `json:"requestId"`
	ArtifactID string                  `json:"artifactId,omitempty"`
	NodeID     string                  `json:"nodeId,omitempty"`
	ActionID   string                  `json:"actionId,omitempty"`
	ApprovalID string                  `json:"approvalId,omitempty"`
	Outcome    protocol.ApprovalStatus `json:"outcome,omitempty"`
	Actor      string                  `json:"actor,omitempty"`
	RecordedAt time.Time               `json:"recordedAt,omitempty"`
}

// SessionRecord is the unit of GenUI persistence: one session id maps to one
// document holding its artifacts, its decided approvals, its queued decisions
// and its processed requestIds. The runtime never mixes artifacts of two
// sessions in one record.
type SessionRecord struct {
	Version            int                `json:"version"`
	SessionID          string             `json:"sessionId"`
	Artifacts          []ArtifactRecord   `json:"artifacts,omitempty"`
	Processed          []ProcessedRequest `json:"processed,omitempty"`
	DecidedApprovalIDs []string           `json:"decidedApprovalIds,omitempty"`
	PendingDecisions   []PendingDecision  `json:"pendingDecisions,omitempty"`
}

// ClosedArtifact is one entry of the closed half of the ownership index: an
// artifact id that is no longer open and the session that used to hold it.
type ClosedArtifact struct {
	ArtifactID string `json:"artifactId"`
	SessionID  string `json:"sessionId"`
}

// ArtifactIndex is the ownership index the runtime keeps next to the session
// documents. It answers the one question a request that names only an artifact
// id has to ask - which session owns it - without opening a single other
// session document.
//
// Owners holds the artifacts that are still open. Closed holds the artifacts
// that were retired recently in least-recently-closed-first order, so a late
// duplicate of an already handled action still reaches the session that
// recorded its outcome.
type ArtifactIndex struct {
	Version int               `json:"version"`
	Owners  map[string]string `json:"owners,omitempty"`
	Closed  []ClosedArtifact  `json:"closed,omitempty"`
}

// ArtifactStore persists one SessionRecord per session id plus the ownership
// index. LoadSession returns a zero record and a nil error when the session has
// never been saved. The store is deliberately session-keyed so no GenUI state
// ever has to enter the hivework SQLite schema.
type ArtifactStore interface {
	// ListSessions returns every known session id in any order.
	ListSessions(ctx context.Context) ([]string, error)
	// LoadSession returns the stored record of one session, or an empty record
	// when the session is unknown.
	LoadSession(ctx context.Context, sessionID string) (SessionRecord, error)
	// SaveSession atomically replaces the stored record of record.SessionID.
	SaveSession(ctx context.Context, record SessionRecord) error
	// LoadArtifactIndex returns the artifactId to sessionId ownership index, or
	// an empty index when nothing was stored yet.
	LoadArtifactIndex(ctx context.Context) (ArtifactIndex, error)
	// SaveArtifactIndex atomically replaces the ownership index.
	SaveArtifactIndex(ctx context.Context, index ArtifactIndex) error
}

// FileStore is the default ArtifactStore: one JSON document per session in a
// directory, written with a temp file plus rename so a crash never leaves a
// half-written session behind.
type FileStore struct {
	dir string
	mu  sync.Mutex
}

// NewFileStore opens (and creates) the session directory. The directory is
// created with owner-only permissions because artifacts carry agent and work
// context that is not meant to be world readable.
func NewFileStore(dir string) (*FileStore, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, errors.New("genui: the artifact store directory is required")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("genui: creating artifact store directory: %w", err)
	}
	return &FileStore{dir: dir}, nil
}

// Dir returns the directory the store writes into.
func (s *FileStore) Dir() string { return s.dir }

// sessionFilePrefix and sessionFileSuffix frame the encoded session id.
const (
	sessionFilePrefix = "session-"
	sessionFileSuffix = ".json"
)

// MaxSessionIDLength caps the session id accepted by the runtime and the
// store. The id is base64url encoded into a single file name, so the limit
// keeps every session document well below the platform name limit instead of
// failing with ENAMETOOLONG.
const MaxSessionIDLength = 128

// validateSessionID rejects an empty or oversized session id.
func validateSessionID(sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return fmt.Errorf("%w: the session id is required", ErrSessionIDInvalid)
	}
	if len(sessionID) > MaxSessionIDLength {
		return fmt.Errorf("%w: the session id is %d bytes, the limit is %d",
			ErrSessionIDInvalid, len(sessionID), MaxSessionIDLength)
	}
	return nil
}

// encodeSessionID maps a session id onto one filesystem-safe name. The id is
// base64url encoded without padding, so separators, dots and whitespace can
// never reach the path and the mapping is reversible.
func encodeSessionID(sessionID string) (string, error) {
	if err := validateSessionID(sessionID); err != nil {
		return "", err
	}
	name := sessionFilePrefix + base64.RawURLEncoding.EncodeToString([]byte(sessionID)) + sessionFileSuffix
	if name != filepath.Base(name) || strings.ContainsAny(name, "/\\:") {
		return "", fmt.Errorf("genui: unsafe session file name %q", name)
	}
	return name, nil
}

// decodeSessionID reverses encodeSessionID and reports whether name belonged to
// the store format.
func decodeSessionID(name string) (string, bool) {
	if !strings.HasPrefix(name, sessionFilePrefix) || !strings.HasSuffix(name, sessionFileSuffix) {
		return "", false
	}
	raw := strings.TrimSuffix(strings.TrimPrefix(name, sessionFilePrefix), sessionFileSuffix)
	if raw == "" {
		return "", false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || len(decoded) == 0 {
		return "", false
	}
	return string(decoded), true
}

// sessionPath is the file path of one session document.
func (s *FileStore) sessionPath(sessionID string) (string, error) {
	name, err := encodeSessionID(sessionID)
	if err != nil {
		return "", err
	}
	return filepath.Join(s.dir, name), nil
}

// ListSessions implements ArtifactStore.
func (s *FileStore) ListSessions(_ context.Context) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("genui: listing artifact store: %w", err)
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if id, ok := decodeSessionID(entry.Name()); ok {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids, nil
}

// LoadSession implements ArtifactStore. A missing session is not an error: the
// caller receives a zero record carrying only SessionID.
func (s *FileStore) LoadSession(_ context.Context, sessionID string) (SessionRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	empty := SessionRecord{Version: recordVersion, SessionID: sessionID}
	path, err := s.sessionPath(sessionID)
	if err != nil {
		return empty, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return empty, nil
		}
		return empty, fmt.Errorf("genui: reading session record: %w", err)
	}
	var record SessionRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return empty, fmt.Errorf("genui: session record is not valid JSON: %w", err)
	}
	if record.Version > recordVersion {
		return empty, fmt.Errorf("genui: session record version %d is newer than %d", record.Version, recordVersion)
	}
	if record.SessionID != sessionID {
		return empty, fmt.Errorf("genui: session record names %q, want %q", record.SessionID, sessionID)
	}
	record.Version = recordVersion
	return record, nil
}

// SaveSession implements ArtifactStore. The record is validated, marshalled
// and written to a temp file in the same directory, fsynced and renamed over
// the previous document, so readers only ever observe a whole session.
func (s *FileStore) SaveSession(_ context.Context, record SessionRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	path, err := s.sessionPath(record.SessionID)
	if err != nil {
		return err
	}
	for _, artifact := range record.Artifacts {
		if err := artifact.Artifact.Validate(); err != nil {
			return fmt.Errorf("%w: refusing to persist artifact %q: %w", ErrInvalidArtifact, artifact.Artifact.ID, err)
		}
	}
	record.Version = recordVersion
	data, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("genui: encoding session record: %w", err)
	}
	return s.writeDocument(path, data)
}

// writeDocument writes data to path through a temp file in the store directory
// plus an atomic rename, so a reader never observes a half-written document.
// The caller holds s.mu.
func (s *FileStore) writeDocument(path string, data []byte) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("genui: creating artifact store directory: %w", err)
	}
	tmp, err := os.CreateTemp(s.dir, sessionFilePrefix+"*.tmp")
	if err != nil {
		return fmt.Errorf("genui: creating session temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("genui: writing session temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("genui: syncing session temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("genui: closing session temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("genui: replacing session record: %w", err)
	}
	if dirHandle, err := os.Open(s.dir); err == nil {
		_ = dirHandle.Sync()
		_ = dirHandle.Close()
	}
	return nil
}

// artifactIndexFile is the name of the ownership index inside the store
// directory. It does not match the session file pattern, so ListSessions never
// reports it as a session.
const artifactIndexFile = "index.json"

// LoadArtifactIndex implements ArtifactStore.
func (s *FileStore) LoadArtifactIndex(_ context.Context) (ArtifactIndex, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	empty := ArtifactIndex{Version: recordVersion}
	data, err := os.ReadFile(filepath.Join(s.dir, artifactIndexFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return empty, nil
		}
		return empty, fmt.Errorf("genui: reading artifact index: %w", err)
	}
	var index ArtifactIndex
	if err := json.Unmarshal(data, &index); err != nil {
		return empty, fmt.Errorf("genui: artifact index is not valid JSON: %w", err)
	}
	if index.Version > recordVersion {
		return empty, fmt.Errorf("genui: artifact index version %d is newer than %d", index.Version, recordVersion)
	}
	index.Version = recordVersion
	return index, nil
}

// SaveArtifactIndex implements ArtifactStore.
func (s *FileStore) SaveArtifactIndex(_ context.Context, index ArtifactIndex) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	index.Version = recordVersion
	data, err := json.Marshal(index)
	if err != nil {
		return fmt.Errorf("genui: encoding artifact index: %w", err)
	}
	return s.writeDocument(filepath.Join(s.dir, artifactIndexFile), data)
}

// MemoryStore is an in-memory ArtifactStore. It behaves exactly like the file
// store (session-keyed, value-copied on every call) and is meant for tests and
// embedders that do not need durability.
type MemoryStore struct {
	mu      sync.Mutex
	records map[string]SessionRecord
	index   ArtifactIndex
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{records: make(map[string]SessionRecord), index: ArtifactIndex{Version: recordVersion}}
}

// ListSessions implements ArtifactStore.
func (s *MemoryStore) ListSessions(_ context.Context) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.records))
	for id := range s.records {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

// LoadSession implements ArtifactStore.
func (s *MemoryStore) LoadSession(_ context.Context, sessionID string) (SessionRecord, error) {
	if strings.TrimSpace(sessionID) == "" {
		return SessionRecord{}, errors.New("genui: the session id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[sessionID]
	if !ok {
		return SessionRecord{Version: recordVersion, SessionID: sessionID}, nil
	}
	return cloneSessionRecord(record), nil
}

// SaveSession implements ArtifactStore.
func (s *MemoryStore) SaveSession(_ context.Context, record SessionRecord) error {
	if strings.TrimSpace(record.SessionID) == "" {
		return errors.New("genui: the session id is required")
	}
	for _, artifact := range record.Artifacts {
		if err := artifact.Artifact.Validate(); err != nil {
			return fmt.Errorf("%w: refusing to persist artifact %q: %w", ErrInvalidArtifact, artifact.Artifact.ID, err)
		}
	}
	record.Version = recordVersion
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[record.SessionID] = cloneSessionRecord(record)
	return nil
}

// LoadArtifactIndex implements ArtifactStore.
func (s *MemoryStore) LoadArtifactIndex(_ context.Context) (ArtifactIndex, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneArtifactIndex(s.index), nil
}

// SaveArtifactIndex implements ArtifactStore.
func (s *MemoryStore) SaveArtifactIndex(_ context.Context, index ArtifactIndex) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.index = cloneArtifactIndex(index)
	s.index.Version = recordVersion
	return nil
}

// cloneArtifactIndex deep-copies the index so a caller never aliases store
// state.
func cloneArtifactIndex(index ArtifactIndex) ArtifactIndex {
	out := ArtifactIndex{Version: index.Version}
	if len(index.Owners) > 0 {
		out.Owners = make(map[string]string, len(index.Owners))
		for id, sessionID := range index.Owners {
			out.Owners[id] = sessionID
		}
	}
	if len(index.Closed) > 0 {
		out.Closed = append([]ClosedArtifact(nil), index.Closed...)
	}
	return out
}

// cloneSessionRecord deep-copies a record through its JSON shape, which is the
// same shape the file store persists.
func cloneSessionRecord(record SessionRecord) SessionRecord {
	data, err := json.Marshal(record)
	if err != nil {
		return record
	}
	var out SessionRecord
	if err := json.Unmarshal(data, &out); err != nil {
		return record
	}
	return out
}
