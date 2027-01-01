package configstore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// DefaultHistoryLimit is how many earlier revisions a store keeps for
// config.rollback. History is bounded so a long lived data directory does not
// grow one full copy of the config per change forever.
const DefaultHistoryLimit = 32

// ConfigFileName is the file inside the data directory the store persists to.
const ConfigFileName = "config.json"

// RevisionConflictError reports a patch or a rollback that named a revision the
// config no longer carries. It wraps ErrRevisionConflict and carries the
// revision the caller has to rebuild against.
type RevisionConflictError struct {
	// Expected is the revision the caller named.
	Expected int64
	// Current is the revision the config carries now.
	Current int64
}

// Error implements the error interface.
func (e *RevisionConflictError) Error() string {
	return fmt.Sprintf("config revision conflict: expected %d, config is at %d", e.Expected, e.Current)
}

// Unwrap reports ErrRevisionConflict, so a caller can match the class of the
// failure without matching the message.
func (e *RevisionConflictError) Unwrap() error { return ErrRevisionConflict }

// snapshot is one revision of the config document, kept so a rollback can
// restore its values.
type snapshot struct {
	revision int64
	doc      map[string]any
	origin   protocol.ConfigOrigin
	reason   string
	at       time.Time
}

// persisted is the on-disk shape of one data directory config.
type persisted struct {
	Revision   int64                 `json:"revision"`
	Values     map[string]any        `json:"values"`
	Origin     protocol.ConfigOrigin `json:"origin"`
	Reason     string                `json:"reason,omitempty"`
	ChangedAt  time.Time             `json:"changedAt"`
	Migrations map[string]string     `json:"migrations,omitempty"`
}

// Store is the unified config document of one data directory. Every write walks
// the revision forward, so a client that read the schema at one revision can
// tell whether another window, the CLI or the lead agent wrote in between.
type Store struct {
	mu       sync.Mutex
	dir      string
	path     string
	schema   protocol.ConfigSchema
	revision int64
	doc      map[string]any
	history  []snapshot
	limit    int
	subs     map[int]func(protocol.ConfigChangedEvent)
	nextSub  int
	clock    func() time.Time
	// migrations records the digest of every legacy file already folded into the
	// config, so the same migration never runs twice.
	migrations map[string]string
	origin     protocol.ConfigOrigin
	changedAt  time.Time
	reason     string
}

// Open loads the config of one data directory, creating it at revision 1 when
// the directory has none yet. The returned store has the schema of Settings and
// the guard rails of ValidateSettings already applied.
func Open(dir string) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("configstore: a data directory is required")
	}
	schema, err := SettingsSchema()
	if err != nil {
		return nil, err
	}
	store := &Store{
		dir:        dir,
		path:       filepath.Join(dir, ConfigFileName),
		schema:     schema,
		limit:      DefaultHistoryLimit,
		subs:       make(map[int]func(protocol.ConfigChangedEvent)),
		clock:      func() time.Time { return time.Now().UTC() },
		migrations: make(map[string]string),
	}
	raw, err := os.ReadFile(store.path)
	switch {
	case err == nil:
		if err := store.load(raw); err != nil {
			return nil, err
		}
	case errors.Is(err, os.ErrNotExist):
		store.doc = documentOf(DefaultSettings())
		store.revision = 1
		store.changedAt = store.clock()
		store.origin = protocol.ConfigOrigin{
			Kind:      protocol.CallerScopeLocalStudio,
			ClientID:  "honeycombd",
			SessionID: "local",
		}
		store.history = append(store.history, snapshot{
			revision: store.revision,
			doc:      cloneDocument(store.doc),
			origin:   store.origin,
			at:       store.changedAt,
		})
		if err := store.persistLocked(); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("configstore: reading %s: %w", store.path, err)
	}
	return store, nil
}

// load folds one persisted file into the store. A stored document that no
// longer satisfies the guard rails is refused instead of being repaired
// silently: a config that is out of range is a thing a person has to see.
func (s *Store) load(raw []byte) error {
	var file persisted
	if err := json.Unmarshal(raw, &file); err != nil {
		return fmt.Errorf("configstore: %s is not a config document: %w", s.path, err)
	}
	if file.Revision <= 0 {
		return fmt.Errorf("configstore: %s carries revision %d", s.path, file.Revision)
	}
	doc := file.Values
	if doc == nil {
		doc = documentOf(DefaultSettings())
	}
	if err := validateDocument(doc); err != nil {
		return err
	}
	s.doc = doc
	s.revision = file.Revision
	s.origin = file.Origin
	s.changedAt = file.ChangedAt
	s.reason = file.Reason
	if file.Migrations != nil {
		for name, digest := range file.Migrations {
			s.migrations[name] = digest
		}
	}
	s.history = append(s.history, snapshot{
		revision: s.revision,
		doc:      cloneDocument(s.doc),
		origin:   s.origin,
		reason:   s.reason,
		at:       s.changedAt,
	})
	return nil
}

// Path reports the file the store persists to.
func (s *Store) Path() string { return s.path }

// Dir reports the data directory of the store.
func (s *Store) Dir() string { return s.dir }

// Schema reports the reflected config schema.
func (s *Store) Schema() protocol.ConfigSchema {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.schema
}

// Revision reports the revision the config carries now.
func (s *Store) Revision() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.revision
}

// Settings reports the settings the config carries now.
func (s *Store) Settings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return settingsOf(s.doc)
}

// Subscribe registers fn for every change this store applies. The returned
// function unregisters it. A subscriber is called outside the store lock, so it
// may read the store again while it runs.
func (s *Store) Subscribe(fn func(protocol.ConfigChangedEvent)) func() {
	if fn == nil {
		return func() {}
	}
	s.mu.Lock()
	id := s.nextSub
	s.nextSub++
	s.subs[id] = fn
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.subs, id)
		s.mu.Unlock()
	}
}

// Patch applies one patch: the schema validates it, the revision has to match,
// the guard rails have to hold, and either every mutation lands or none does.
func (s *Store) Patch(patch protocol.ConfigPatch) (protocol.ConfigPatchResult, error) {
	if err := guardConfigPaths(patch); err != nil {
		return protocol.ConfigPatchResult{}, err
	}
	if err := patch.ValidateAgainstSchema(s.schema); err != nil {
		return protocol.ConfigPatchResult{}, err
	}
	s.mu.Lock()
	if patch.ExpectedRevision != s.revision {
		current := s.revision
		s.mu.Unlock()
		return protocol.ConfigPatchResult{}, &RevisionConflictError{Expected: patch.ExpectedRevision, Current: current}
	}
	next := cloneDocument(s.doc)
	applied := make([]string, 0, len(patch.Mutations))
	for _, mutation := range patch.Mutations {
		if err := applyMutation(next, mutation); err != nil {
			s.mu.Unlock()
			return protocol.ConfigPatchResult{}, err
		}
		applied = append(applied, mutationPathLabel(mutation))
	}
	if err := validateDocument(next); err != nil {
		s.mu.Unlock()
		return protocol.ConfigPatchResult{}, err
	}
	now := s.clock()
	result := protocol.ConfigPatchResult{
		Revision:         s.revision + 1,
		PreviousRevision: s.revision,
		Origin:           patch.Origin,
		Applied:          applied,
		DryRun:           patch.DryRun,
		ChangedAt:        now,
	}
	if patch.DryRun {
		s.mu.Unlock()
		return result, nil
	}
	previous := s.revision
	s.doc = next
	s.revision = result.Revision
	s.origin = patch.Origin
	s.reason = patch.Reason
	s.changedAt = now
	s.recordLocked()
	if err := s.persistLocked(); err != nil {
		s.mu.Unlock()
		return protocol.ConfigPatchResult{}, err
	}
	event := protocol.ConfigChangedEvent{
		Revision:         s.revision,
		PreviousRevision: previous,
		Origin:           patch.Origin,
		Paths:            applied,
		ChangedAt:        now,
	}
	s.mu.Unlock()
	s.publish(event)
	return result, nil
}

// Rollback restores the values of an earlier revision. The config keeps a new
// revision whose values are those of the target one, so history stays append
// only and a rollback is itself reversible.
func (s *Store) Rollback(rollback protocol.ConfigRollback) (protocol.ConfigRollbackResult, error) {
	if err := rollback.Validate(); err != nil {
		return protocol.ConfigRollbackResult{}, err
	}
	s.mu.Lock()
	if rollback.ExpectedRevision != s.revision {
		current := s.revision
		s.mu.Unlock()
		return protocol.ConfigRollbackResult{}, &RevisionConflictError{Expected: rollback.ExpectedRevision, Current: current}
	}
	target, ok := s.snapshotLocked(rollback.TargetRevision)
	if !ok {
		s.mu.Unlock()
		return protocol.ConfigRollbackResult{}, fmt.Errorf("%w: revision %d is no longer kept",
			ErrUnknownRevision, rollback.TargetRevision)
	}
	restored := cloneDocument(target.doc)
	if err := validateDocument(restored); err != nil {
		s.mu.Unlock()
		return protocol.ConfigRollbackResult{}, err
	}
	now := s.clock()
	previous := s.revision
	s.doc = restored
	s.revision = previous + 1
	s.origin = rollback.Origin
	s.reason = rollback.Reason
	s.changedAt = now
	s.recordLocked()
	if err := s.persistLocked(); err != nil {
		s.mu.Unlock()
		return protocol.ConfigRollbackResult{}, err
	}
	result := protocol.ConfigRollbackResult{
		Revision:       s.revision,
		TargetRevision: rollback.TargetRevision,
		Origin:         rollback.Origin,
		RestoredAt:     now,
	}
	event := protocol.ConfigChangedEvent{
		Revision:         s.revision,
		PreviousRevision: previous,
		Origin:           rollback.Origin,
		ChangedAt:        now,
	}
	s.mu.Unlock()
	s.publish(event)
	return result, nil
}

// snapshotLocked returns the kept snapshot of one revision. Callers must hold
// the store lock.
func (s *Store) snapshotLocked(revision int64) (snapshot, bool) {
	for i := len(s.history) - 1; i >= 0; i-- {
		if s.history[i].revision == revision {
			return s.history[i], true
		}
	}
	return snapshot{}, false
}

// recordLocked appends the current document to the bounded history. Callers
// must hold the store lock.
func (s *Store) recordLocked() {
	s.history = append(s.history, snapshot{
		revision: s.revision,
		doc:      cloneDocument(s.doc),
		origin:   s.origin,
		reason:   s.reason,
		at:       s.changedAt,
	})
	for len(s.history) > s.limit && len(s.history) > 1 {
		s.history = s.history[1:]
	}
}

// persistLocked writes the config file atomically. Callers must hold the lock.
func (s *Store) persistLocked() error {
	file := persisted{
		Revision:   s.revision,
		Values:     s.doc,
		Origin:     s.origin,
		Reason:     s.reason,
		ChangedAt:  s.changedAt,
		Migrations: s.migrations,
	}
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return fmt.Errorf("configstore: encoding %s: %w", s.path, err)
	}
	raw = append(raw, '\n')
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return fmt.Errorf("configstore: preparing %s: %w", s.dir, err)
	}
	temp := s.path + ".tmp"
	if err := os.WriteFile(temp, raw, 0o600); err != nil {
		return fmt.Errorf("configstore: writing %s: %w", temp, err)
	}
	if err := os.Rename(temp, s.path); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("configstore: replacing %s: %w", s.path, err)
	}
	return nil
}

// publish hands one change event to every subscriber. It runs outside the store
// lock so a subscriber may read the store while it runs.
func (s *Store) publish(event protocol.ConfigChangedEvent) {
	s.mu.Lock()
	subs := make([]func(protocol.ConfigChangedEvent), 0, len(s.subs))
	for _, fn := range s.subs {
		subs = append(subs, fn)
	}
	s.mu.Unlock()
	for _, fn := range subs {
		fn(event)
	}
}

// Digest reports the SHA-256 of the persisted config document, so a caller can
// tell whether a file on disk already carries what the store holds.
func (s *Store) Digest() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return documentDigest(s.doc)
}

// ApplyFileChange folds a config file a person edited by hand into the store.
// The change is its own revision with the local studio as its origin, so every
// client is told that the file on disk changed and no client can mistake it for
// a change it made itself. A file whose digest the store already carries is
// ignored, which is what makes the watcher idempotent.
func (s *Store) ApplyFileChange(raw []byte) (protocol.ConfigChangedEvent, bool, error) {
	var file persisted
	if err := json.Unmarshal(raw, &file); err != nil {
		return protocol.ConfigChangedEvent{}, false, fmt.Errorf("configstore: %s is not a config document: %w", s.path, err)
	}
	doc := file.Values
	if doc == nil {
		doc = documentOf(DefaultSettings())
	}
	if err := validateDocument(doc); err != nil {
		return protocol.ConfigChangedEvent{}, false, err
	}
	digest := documentDigest(doc)
	s.mu.Lock()
	if digest == documentDigest(s.doc) {
		s.mu.Unlock()
		return protocol.ConfigChangedEvent{}, false, nil
	}
	now := s.clock()
	previous := s.revision
	origin := file.Origin
	if !origin.Kind.IsValid() || strings.TrimSpace(origin.ClientID) == "" || strings.TrimSpace(origin.SessionID) == "" {
		origin = protocol.ConfigOrigin{
			Kind:      protocol.CallerScopeLocalStudio,
			ClientID:  "config-file",
			SessionID: "local",
		}
	}
	s.doc = doc
	s.revision = previous + 1
	s.origin = origin
	s.reason = "config file changed on disk"
	s.changedAt = now
	s.recordLocked()
	if err := s.persistLocked(); err != nil {
		s.mu.Unlock()
		return protocol.ConfigChangedEvent{}, false, err
	}
	event := protocol.ConfigChangedEvent{
		Revision:         s.revision,
		PreviousRevision: previous,
		Origin:           origin,
		ChangedAt:        now,
	}
	s.mu.Unlock()
	s.publish(event)
	return event, true, nil
}

// documentDigest is the SHA-256 of the canonical JSON form of one document, so
// two documents that carry the same settings digest the same.
func documentDigest(doc map[string]any) string {
	raw, err := json.Marshal(doc)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// documentOf encodes settings into the generic document the store mutates.
func documentOf(settings Settings) map[string]any {
	raw, err := json.Marshal(settings)
	if err != nil {
		return map[string]any{}
	}
	doc := map[string]any{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return map[string]any{}
	}
	return doc
}

// settingsOf decodes the document back into the typed settings struct, filling
// every missing field with its default.
func settingsOf(doc map[string]any) Settings {
	settings := DefaultSettings()
	raw, err := json.Marshal(doc)
	if err != nil {
		return settings
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		return DefaultSettings()
	}
	if settings.Appearance.Colors == nil {
		settings.Appearance.Colors = map[string]ColorOverride{}
	}
	if settings.Plugins.Enabled == nil {
		settings.Plugins.Enabled = map[string]bool{}
	}
	return settings
}

// validateDocument decodes one document into settings and applies the guard
// rails the schema cannot express.
func validateDocument(doc map[string]any) error {
	settings := settingsOf(doc)
	// The trust boundary of the workspace is read only for every caller, so a
	// document that switches one of its fields off - a hand edited file, or the
	// values of a revision a rollback restores - is refused rather than quietly
	// repaired.
	if settings.Workspace != DefaultSettings().Workspace {
		return fmt.Errorf("%w: the workspace trust boundary is read only", ErrInvalidConfig)
	}
	return ValidateSettings(settings)
}

// cloneDocument deep copies a document, so a refused patch never leaves half of
// its mutations behind.
func cloneDocument(doc map[string]any) map[string]any {
	raw, err := json.Marshal(doc)
	if err != nil {
		return map[string]any{}
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{}
	}
	return out
}

// guardConfigPaths refuses a patch that names a read only trust boundary before
// anything else looks at it, so the L3 rail answers with its own error instead
// of a generic schema refusal.
func guardConfigPaths(patch protocol.ConfigPatch) error {
	for _, mutation := range patch.Mutations {
		if err := ValidateConfigPath(mutation.Path); err != nil {
			return err
		}
	}
	return nil
}

// mutationPathLabel is the path one mutation changed, as the change event
// reports it: a collection entry carries its key so two entries of one
// collection stay apart in the history.
func mutationPathLabel(mutation protocol.ConfigMutation) string {
	if strings.TrimSpace(mutation.Key) == "" {
		return mutation.Path
	}
	return mutation.Path + "." + mutation.Key
}

// applyMutation applies one mutation to a document. The schema already accepted
// the mutation, so the only failures left are structural.
func applyMutation(doc map[string]any, mutation protocol.ConfigMutation) error {
	field, known := schemaField(mutation.Path)
	if !known {
		return fmt.Errorf("%w: %q is not a field of the config", ErrInvalidConfig, mutation.Path)
	}
	if field.Type == protocol.ConfigFieldCollection {
		entries, err := collectionOf(doc, mutation.Path)
		if err != nil {
			return err
		}
		if mutation.Op == protocol.ConfigMutationRemove {
			delete(entries, mutation.Key)
			return nil
		}
		value, err := decodeRaw(mutation.Value)
		if err != nil {
			return err
		}
		entries[mutation.Key] = value
		return nil
	}
	if mutation.Op != protocol.ConfigMutationSet {
		return fmt.Errorf("%w: only a collection entry may be removed (got %q)", ErrInvalidConfig, mutation.Path)
	}
	value, err := decodeRaw(mutation.Value)
	if err != nil {
		return err
	}
	return setPathValue(doc, mutation.Path, value)
}

// schemaField looks one field up in the package schema. The schema is derived
// from Settings and is immutable, so it is computed once per call rather than
// kept beside every document.
func schemaField(path string) (protocol.ConfigField, bool) {
	schema, err := SettingsSchema()
	if err != nil {
		return protocol.ConfigField{}, false
	}
	return schema.Field(path)
}

// collectionOf returns the entry map of one collection field, creating it when
// the document has none yet.
func collectionOf(doc map[string]any, path string) (map[string]any, error) {
	segments := strings.Split(path, ".")
	parent := doc
	for _, segment := range segments[:len(segments)-1] {
		next, ok := parent[segment]
		if !ok || next == nil {
			child := map[string]any{}
			parent[segment] = child
			parent = child
			continue
		}
		child, ok := next.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: %q is not an object", ErrInvalidConfig, path)
		}
		parent = child
	}
	last := segments[len(segments)-1]
	existing, ok := parent[last]
	if !ok || existing == nil {
		entries := map[string]any{}
		parent[last] = entries
		return entries, nil
	}
	entries, ok := existing.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: %q is not a collection", ErrInvalidConfig, path)
	}
	return entries, nil
}

// setPathValue writes one value into a dotted path of a document.
func setPathValue(doc map[string]any, path string, value any) error {
	segments := strings.Split(path, ".")
	parent := doc
	for _, segment := range segments[:len(segments)-1] {
		next, ok := parent[segment]
		if !ok || next == nil {
			child := map[string]any{}
			parent[segment] = child
			parent = child
			continue
		}
		child, ok := next.(map[string]any)
		if !ok {
			return fmt.Errorf("%w: %q is not an object", ErrInvalidConfig, path)
		}
		parent = child
	}
	parent[segments[len(segments)-1]] = value
	return nil
}

// decodeRaw decodes one JSON value of a mutation.
func decodeRaw(raw json.RawMessage) (any, error) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil, fmt.Errorf("%w: a set mutation needs a value", ErrInvalidConfig)
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	return value, nil
}

// KeptRevisions reports the revisions the store can still roll back to, oldest
// first. It is what a history screen lists.
func (s *Store) KeptRevisions() []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]int64, 0, len(s.history))
	for _, entry := range s.history {
		out = append(out, entry.revision)
	}
	slices.Sort(out)
	return out
}

// IsRevisionConflict reports whether err is a revision conflict. It is the
// check a transport turns into a conflict answer instead of a failure.
func IsRevisionConflict(err error) bool { return errors.Is(err, ErrRevisionConflict) }
