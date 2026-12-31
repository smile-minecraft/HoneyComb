// Package knowledge implements HiveWork's hybrid three-layer knowledge base,
// its version snapshots, and the signal triage log.
//
// An entry belongs to exactly one layer (global, domain, project) and inherits
// downwards: a search scoped to a project can include the entries of the
// project's domain and of the global layer. Retrieval is hybrid - SQLite FTS5
// BM25 keyword ranking is fused with an in-memory float32 cosine index through
// Reciprocal Rank Fusion - so no external vector database and no CGO
// dependency is required.
//
// Every write in this package runs inside one store transaction and records its
// event_log row there, so subscribers never observe state without an event.
//
// The store schema owns every table this package touches:
//
//   - knowledge_entries holds the entries,
//   - knowledge_fts is the FTS5 index of knowledge_entries and is maintained by
//     the store triggers, so this package never writes to it directly,
//   - knowledge_revisions is the append-only snapshot log written before each
//     change of an entry, which History and Revert read,
//   - knowledge_vectors stores the embeddings that the in-memory index mirrors,
//   - signals holds the signal triage log,
//   - event_log records the committed events.
//
// EnsureSchema re-creates the snapshot table when a database carries no
// snapshot table and is otherwise a no-op.
package knowledge

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// DefaultActor is recorded as created_by, updated_by and event actor when a
// caller supplies no identity of its own.
const DefaultActor = "knowledge"

// defaultListLimit is the page size of List when the caller passes no limit.
const defaultListLimit = 100

// Event kinds emitted by the knowledge base.
const (
	EventKnowledgeCreated   = "knowledge.created"
	EventKnowledgeUpdated   = "knowledge.updated"
	EventKnowledgeRetired   = "knowledge.retired"
	EventKnowledgeActivated = "knowledge.activated"
	EventKnowledgeReverted  = "knowledge.reverted"
	EventKnowledgePinned    = "knowledge.pinned"
	EventKnowledgeUnpinned  = "knowledge.unpinned"
)

// Event kinds emitted by the signal log.
const (
	EventSignalRecorded      = "signal.recorded"
	EventSignalStatusChanged = "signal.status_changed"
)

// timeLayout matches the fixed-width UTC timestamp layout the store writes, so
// timestamps written here sort lexicographically exactly like the store's own
// and parse back to the same instant.
const timeLayout = "2006-01-02T15:04:05.000000Z"

// entryColumns lists the knowledge_entries columns in scanEntry order.
const entryColumns = `id, knowledge_id, layer, domain_id, project_id, kind, type,
	title, description, body, scope_paths, tags, pinned, status, current_version,
	created_at, updated_at, created_by, updated_by`

// requiredTables are the schema objects this package reads or writes. They all
// belong to the store migrations; checking them up front turns a missing
// migration into a clear error instead of a failed transaction later.
var requiredTables = []string{
	"knowledge_entries",
	"knowledge_fts",
	"knowledge_vectors",
	"knowledge_revisions",
	"signals",
	"event_log",
}

// snapshotTableDDL is the version snapshot table. The store migration creates
// the same table, so this statement is a no-op on a migrated database and only
// takes effect when the snapshot table is missing.
const snapshotTableDDL = `
CREATE TABLE IF NOT EXISTS knowledge_revisions (
	entry_id    INTEGER NOT NULL REFERENCES knowledge_entries (id) ON DELETE CASCADE,
	version     INTEGER NOT NULL CHECK (version >= 1),
	title       TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	body        TEXT NOT NULL DEFAULT '',
	scope_paths TEXT NOT NULL DEFAULT '[]',
	tags        TEXT NOT NULL DEFAULT '[]',
	updated_by  TEXT NOT NULL DEFAULT '',
	created_at  TEXT NOT NULL,
	PRIMARY KEY (entry_id, version)
) STRICT
`

// Service is the hybrid knowledge base and signal log bound to one store.
type Service struct {
	store *store.Store

	// vectors holds the in-memory embedding index. It is swapped wholesale by
	// LoadVectors and mutated through the index' own lock otherwise, so
	// concurrent readers never observe a half-built index.
	vectors atomic.Pointer[VectorIndex]
}

// New returns a Service for st after ensuring the tables it depends on exist.
//
// The store offers no exported time or identifier helpers, so the service keeps
// its own copies that produce byte-identical values; see timeLayout.
func New(ctx context.Context, st *store.Store) (*Service, error) {
	if st == nil {
		return nil, fmt.Errorf("%w: store is required", store.ErrInvalidArgument)
	}
	if err := EnsureSchema(ctx, st.DB()); err != nil {
		return nil, err
	}
	svc := &Service{store: st}
	svc.vectors.Store(NewVectorIndex(0, ""))
	return svc, nil
}

// EnsureSchema prepares the tables this package needs and is safe to call on
// every start.
//
// The store schema already creates the version snapshot table as
// knowledge_revisions, so on a migrated database EnsureSchema re-creates
// nothing and only verifies that every required table is present. db must be
// the store's write handle.
func EnsureSchema(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return fmt.Errorf("%w: database handle is required", store.ErrInvalidArgument)
	}
	if _, err := db.ExecContext(ctx, snapshotTableDDL); err != nil {
		return fmt.Errorf("knowledge: ensure snapshot table: %w", err)
	}
	for _, table := range requiredTables {
		found, err := tableExists(ctx, db, table)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("knowledge: table %q is missing; run the store migrations first", table)
		}
	}
	return nil
}

// tableExists reports whether name is a table or view of the database.
func tableExists(ctx context.Context, db *sql.DB, name string) (bool, error) {
	var found string
	err := db.QueryRowContext(ctx,
		`SELECT name FROM sqlite_master WHERE type IN ('table', 'view') AND name = ?`, name,
	).Scan(&found)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("knowledge: inspect schema for %q: %w", name, err)
	default:
		return true, nil
	}
}

// Create stores a new entry and its first version snapshot.
//
// Layer coherence is enforced inside the transaction: a global entry must not
// carry a domain or project id, a domain entry must carry an existing domain and
// no project, and a project entry must carry an existing project. The domain id
// of a project entry is filled from the project itself. knowledge_id is
// generated when the caller leaves it empty.
func (s *Service) Create(ctx context.Context, in protocol.KnowledgeEntry) (protocol.KnowledgeEntry, error) {
	in, err := prepareCreateInput(in)
	if err != nil {
		return protocol.KnowledgeEntry{}, err
	}

	var stored protocol.KnowledgeEntry
	err = s.store.WithTx(ctx, func(tx *sql.Tx) error {
		domainID, projectID, err := resolveWriteScope(ctx, tx, in.Layer, in.DomainID, in.ProjectID, "entry")
		if err != nil {
			return err
		}

		knowledgeID := strings.TrimSpace(in.KnowledgeID)
		if knowledgeID == "" {
			generated, err := newID("kn")
			if err != nil {
				return err
			}
			knowledgeID = generated
		} else {
			existing, err := entryIDByKnowledgeID(ctx, tx, knowledgeID)
			switch {
			case err == nil:
				return fmt.Errorf("%w: knowledge_id %q already exists (entry %d)", store.ErrConflict, knowledgeID, existing)
			case !errors.Is(err, store.ErrNotFound):
				return err
			}
		}

		now, stamp := nowStamp()
		actor := in.CreatedBy
		scopePaths, err := marshalStringList(in.ScopePaths)
		if err != nil {
			return err
		}
		tags, err := marshalStringList(in.Tags)
		if err != nil {
			return err
		}

		res, err := tx.ExecContext(ctx, `
			INSERT INTO knowledge_entries (
				knowledge_id, layer, domain_id, project_id, kind, type, title,
				description, body, scope_paths, tags, pinned, status,
				current_version, created_at, updated_at, created_by, updated_by
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			knowledgeID, string(in.Layer), nullable(domainID), nullable(projectID),
			string(in.Kind), string(in.Type), in.Title, in.Description, in.Body,
			scopePaths, tags, boolToInt(in.Pinned), string(in.Status), 1,
			stamp, stamp, actor, actor,
		)
		if err != nil {
			return fmt.Errorf("knowledge: insert entry %q: %w", knowledgeID, err)
		}
		entryID, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("knowledge: read new entry id for %q: %w", knowledgeID, err)
		}
		if err := insertRevision(ctx, tx, entryID, 1, revisionSnapshot{
			title:       in.Title,
			description: in.Description,
			body:        in.Body,
			scopePaths:  scopePaths,
			tags:        tags,
			updatedBy:   actor,
			createdAt:   stamp,
		}); err != nil {
			return err
		}

		stored = protocol.KnowledgeEntry{
			ID:             entryID,
			KnowledgeID:    knowledgeID,
			Layer:          in.Layer,
			DomainID:       domainID,
			ProjectID:      projectID,
			Kind:           in.Kind,
			Type:           in.Type,
			Title:          in.Title,
			Description:    in.Description,
			Body:           in.Body,
			ScopePaths:     in.ScopePaths,
			Tags:           in.Tags,
			Pinned:         in.Pinned,
			Status:         in.Status,
			CurrentVersion: 1,
			CreatedAt:      now,
			UpdatedAt:      now,
			CreatedBy:      actor,
			UpdatedBy:      actor,
		}
		if err := validateCandidateEntry(stored); err != nil {
			return err
		}
		return s.appendEntryEvent(ctx, tx, EventKnowledgeCreated, stored, map[string]any{
			"knowledge_id": knowledgeID,
			"layer":        string(stored.Layer),
			"version":      1,
		})
	})
	if err != nil {
		return protocol.KnowledgeEntry{}, err
	}
	return stored, nil
}

// Get loads one entry by its knowledge id.
func (s *Service) Get(ctx context.Context, knowledgeID string) (protocol.KnowledgeEntry, error) {
	knowledgeID = strings.TrimSpace(knowledgeID)
	if knowledgeID == "" {
		return protocol.KnowledgeEntry{}, fmt.Errorf("%w: knowledge_id is required", store.ErrInvalidArgument)
	}
	row := s.store.ReadDB().QueryRowContext(ctx,
		`SELECT `+entryColumns+` FROM knowledge_entries WHERE knowledge_id = ?`, knowledgeID)
	entry, err := scanEntry(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.KnowledgeEntry{}, fmt.Errorf("%w: knowledge entry %q", store.ErrNotFound, knowledgeID)
		}
		return protocol.KnowledgeEntry{}, fmt.Errorf("knowledge: get entry %q: %w", knowledgeID, err)
	}
	return entry, nil
}

// Update replaces every editable field of an existing entry and appends a new
// version snapshot.
//
// The caller reads the entry, changes what it needs and writes it back: empty
// strings clear description and body, and Pinned is written as given. Scope
// (layer, domain, project) is immutable, and status changes go through
// SetStatus so that each transition keeps its own event kind.
func (s *Service) Update(ctx context.Context, in protocol.KnowledgeEntry) (protocol.KnowledgeEntry, error) {
	in, err := prepareUpdateInput(in)
	if err != nil {
		return protocol.KnowledgeEntry{}, err
	}

	var stored protocol.KnowledgeEntry
	err = s.store.WithTx(ctx, func(tx *sql.Tx) error {
		current, err := scanEntry(tx.QueryRowContext(ctx,
			`SELECT `+entryColumns+` FROM knowledge_entries WHERE knowledge_id = ?`, in.KnowledgeID))
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: knowledge entry %q", store.ErrNotFound, in.KnowledgeID)
			}
			return fmt.Errorf("knowledge: load entry %q: %w", in.KnowledgeID, err)
		}
		if err := checkEditableScope(in, current); err != nil {
			return err
		}
		if in.Status != "" && in.Status != current.Status {
			return fmt.Errorf("%w: status of entry %q changes through SetStatus, not Update",
				store.ErrInvalidArgument, current.KnowledgeID)
		}

		now, stamp := nowStamp()
		actor := in.UpdatedBy
		nextVersion := current.CurrentVersion + 1
		scopePaths, err := marshalStringList(in.ScopePaths)
		if err != nil {
			return err
		}
		tags, err := marshalStringList(in.Tags)
		if err != nil {
			return err
		}

		if _, err := tx.ExecContext(ctx, `
			UPDATE knowledge_entries
			SET kind = ?, type = ?, title = ?, description = ?, body = ?,
				scope_paths = ?, tags = ?, pinned = ?, current_version = ?,
				updated_at = ?, updated_by = ?
			WHERE id = ?
		`,
			string(in.Kind), string(in.Type), in.Title, in.Description, in.Body,
			scopePaths, tags, boolToInt(in.Pinned), nextVersion, stamp, actor, current.ID,
		); err != nil {
			return fmt.Errorf("knowledge: update entry %q: %w", current.KnowledgeID, err)
		}
		if err := insertRevision(ctx, tx, current.ID, nextVersion, revisionSnapshot{
			title:       in.Title,
			description: in.Description,
			body:        in.Body,
			scopePaths:  scopePaths,
			tags:        tags,
			updatedBy:   actor,
			createdAt:   stamp,
		}); err != nil {
			return err
		}

		stored = current
		stored.Kind = in.Kind
		stored.Type = in.Type
		stored.Title = in.Title
		stored.Description = in.Description
		stored.Body = in.Body
		stored.ScopePaths = in.ScopePaths
		stored.Tags = in.Tags
		stored.Pinned = in.Pinned
		stored.CurrentVersion = nextVersion
		stored.UpdatedAt = now
		stored.UpdatedBy = actor
		if err := validateCandidateEntry(stored); err != nil {
			return err
		}
		return s.appendEntryEvent(ctx, tx, EventKnowledgeUpdated, stored, map[string]any{
			"knowledge_id": stored.KnowledgeID,
			"layer":        string(stored.Layer),
			"version":      nextVersion,
		})
	})
	if err != nil {
		return protocol.KnowledgeEntry{}, err
	}
	return stored, nil
}

// Retire soft-retires an entry: the row, its snapshots and its embedding stay,
// but searches skip it unless they explicitly ask for retired entries.
//
// Retiring an already retired entry is a no-op that emits no event.
func (s *Service) Retire(ctx context.Context, knowledgeID, actor, reason string) (protocol.KnowledgeEntry, error) {
	return s.SetStatus(ctx, knowledgeID, protocol.KnowledgeStatusRetired, actor, reason)
}

// SetStatus moves an entry to another lifecycle status and records the
// transition. Setting the status the entry already has is a no-op that emits no
// event.
func (s *Service) SetStatus(ctx context.Context, knowledgeID string, status protocol.KnowledgeStatus, actor, reason string) (protocol.KnowledgeEntry, error) {
	knowledgeID = strings.TrimSpace(knowledgeID)
	if knowledgeID == "" {
		return protocol.KnowledgeEntry{}, fmt.Errorf("%w: knowledge_id is required", store.ErrInvalidArgument)
	}
	if err := status.Validate(); err != nil {
		return protocol.KnowledgeEntry{}, fmt.Errorf("%w: status: %v", store.ErrInvalidArgument, err)
	}
	actor = actorOrDefault(actor)

	var stored protocol.KnowledgeEntry
	err := s.store.WithTx(ctx, func(tx *sql.Tx) error {
		current, err := scanEntry(tx.QueryRowContext(ctx,
			`SELECT `+entryColumns+` FROM knowledge_entries WHERE knowledge_id = ?`, knowledgeID))
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: knowledge entry %q", store.ErrNotFound, knowledgeID)
			}
			return fmt.Errorf("knowledge: load entry %q: %w", knowledgeID, err)
		}
		if current.Status == status {
			stored = current
			return nil
		}

		now, stamp := nowStamp()
		if _, err := tx.ExecContext(ctx,
			`UPDATE knowledge_entries SET status = ?, updated_at = ?, updated_by = ? WHERE id = ?`,
			string(status), stamp, actor, current.ID,
		); err != nil {
			return fmt.Errorf("knowledge: set status of entry %q: %w", knowledgeID, err)
		}

		stored = current
		stored.Status = status
		stored.UpdatedAt = now
		stored.UpdatedBy = actor

		if err := validateCandidateEntry(stored); err != nil {
			return err
		}

		kind := EventKnowledgeActivated
		if status == protocol.KnowledgeStatusRetired {
			kind = EventKnowledgeRetired
		}
		return s.appendEntryEvent(ctx, tx, kind, stored, map[string]any{
			"knowledge_id":    stored.KnowledgeID,
			"layer":           string(stored.Layer),
			"status":          string(status),
			"previous_status": string(current.Status),
			"reason":          reason,
			"version":         stored.CurrentVersion,
		})
	})
	if err != nil {
		return protocol.KnowledgeEntry{}, err
	}
	return stored, nil
}

// Pin marks an entry as pinned, which ranks it ahead of every unpinned match in
// search results. Setting the flag an entry already has is a no-op that emits
// no event.
func (s *Service) Pin(ctx context.Context, knowledgeID string, pinned bool, actor string) (protocol.KnowledgeEntry, error) {
	knowledgeID = strings.TrimSpace(knowledgeID)
	if knowledgeID == "" {
		return protocol.KnowledgeEntry{}, fmt.Errorf("%w: knowledge_id is required", store.ErrInvalidArgument)
	}
	actor = actorOrDefault(actor)

	var stored protocol.KnowledgeEntry
	err := s.store.WithTx(ctx, func(tx *sql.Tx) error {
		current, err := scanEntry(tx.QueryRowContext(ctx,
			`SELECT `+entryColumns+` FROM knowledge_entries WHERE knowledge_id = ?`, knowledgeID))
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: knowledge entry %q", store.ErrNotFound, knowledgeID)
			}
			return fmt.Errorf("knowledge: load entry %q: %w", knowledgeID, err)
		}
		if current.Pinned == pinned {
			stored = current
			return nil
		}

		now, stamp := nowStamp()
		if _, err := tx.ExecContext(ctx,
			`UPDATE knowledge_entries SET pinned = ?, updated_at = ?, updated_by = ? WHERE id = ?`,
			boolToInt(pinned), stamp, actor, current.ID,
		); err != nil {
			return fmt.Errorf("knowledge: pin entry %q: %w", knowledgeID, err)
		}

		stored = current
		stored.Pinned = pinned
		stored.UpdatedAt = now
		stored.UpdatedBy = actor

		if err := validateCandidateEntry(stored); err != nil {
			return err
		}

		kind := EventKnowledgeUnpinned
		if pinned {
			kind = EventKnowledgePinned
		}
		return s.appendEntryEvent(ctx, tx, kind, stored, map[string]any{
			"knowledge_id": stored.KnowledgeID,
			"layer":        string(stored.Layer),
			"pinned":       pinned,
		})
	})
	if err != nil {
		return protocol.KnowledgeEntry{}, err
	}
	return stored, nil
}

// Filter narrows a list or a search to a layer scope and a set of entry facets.
type Filter struct {
	// Scope selects the layers that participate.
	Scope Scope
	// Kinds, Types and Tags narrow the candidates further. Every requested tag
	// must be present on the entry; a nil slice means no constraint.
	Kinds []protocol.KnowledgeKind
	Types []protocol.KnowledgeType
	Tags  []string
	// IncludeRetired keeps retired entries in the candidate set instead of
	// excluding them.
	IncludeRetired bool
}

// ListQuery selects entries for List.
type ListQuery struct {
	Filter
	// Pinned, when set, keeps only pinned (true) or unpinned (false) entries.
	Pinned *bool
	Limit  int
	Offset int
}

// List returns the entries matching q ordered by pinned first, then by most
// recent update, then by knowledge id.
func (s *Service) List(ctx context.Context, q ListQuery) ([]protocol.KnowledgeEntry, error) {
	clauses, args, err := buildEntryClauses(ctx, s.store.ReadDB(), q.Filter)
	if err != nil {
		return nil, err
	}
	if q.Pinned != nil {
		clauses = append(clauses, "ke.pinned = ?")
		args = append(args, boolToInt(*q.Pinned))
	}

	limit := normalizeLimit(q.Limit, defaultListLimit)
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}

	query := `SELECT ` + qualifiedColumns(entryColumns, "ke") + ` FROM knowledge_entries AS ke` + whereFromClauses(clauses)
	query += " ORDER BY ke.pinned DESC, ke.updated_at DESC, ke.knowledge_id ASC"
	// Tags are stored as a JSON text column, so a tag filter is applied here.
	// The page is then cut in Go, which keeps LIMIT and OFFSET exact instead of
	// paging over rows that the tag filter is about to drop.
	tagFiltered := len(q.Filter.Tags) > 0
	if !tagFiltered {
		query += " LIMIT ? OFFSET ?"
		args = append(args, limit, offset)
	}

	rows, err := s.store.ReadDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("knowledge: list entries: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var entries []protocol.KnowledgeEntry
	matched := 0
	for rows.Next() {
		entry, err := scanEntry(rows)
		if err != nil {
			return nil, fmt.Errorf("knowledge: scan entry: %w", err)
		}
		if tagFiltered && !hasAllTags(entry.Tags, q.Filter.Tags) {
			continue
		}
		if tagFiltered {
			if matched < offset {
				matched++
				continue
			}
			matched++
		}
		entries = append(entries, entry)
		if len(entries) == limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("knowledge: list entries: %w", err)
	}
	return entries, nil
}

// appendEntryEvent records an event_log row for an entry write in the same
// transaction and attaches the entry's scope to it.
func (s *Service) appendEntryEvent(ctx context.Context, tx *sql.Tx, kind string, entry protocol.KnowledgeEntry, payload map[string]any) error {
	return s.appendEvent(ctx, tx, kind, entry.UpdatedBy, entry.DomainID, entry.ProjectID, payload)
}

// appendEvent writes one event row inside tx. The payload is always valid JSON.
func (s *Service) appendEvent(ctx context.Context, tx *sql.Tx, kind, actor, domainID, projectID string, payload map[string]any) error {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("knowledge: encode %s payload: %w", kind, err)
	}
	return s.store.AppendEventTx(ctx, tx, &store.EventRecord{
		DomainID:  domainID,
		ProjectID: projectID,
		Kind:      kind,
		Actor:     actorOrDefault(actor),
		Payload:   string(encoded),
	})
}

// prepareCreateInput applies defaults and validates the caller input of Create.
func prepareCreateInput(in protocol.KnowledgeEntry) (protocol.KnowledgeEntry, error) {
	in.KnowledgeID = strings.TrimSpace(in.KnowledgeID)
	in.Title = strings.TrimSpace(in.Title)
	in.CreatedBy = actorOrDefault(in.CreatedBy)
	in.UpdatedBy = in.CreatedBy
	in.Status = defaultStatus(in.Status)
	in.ScopePaths = normalizeStringList(in.ScopePaths)
	in.Tags = normalizeStringList(in.Tags)
	if err := validateEntryFields(in, in.Status); err != nil {
		return protocol.KnowledgeEntry{}, err
	}
	return in, nil
}

// prepareUpdateInput applies defaults and validates the caller input of Update.
// Status stays untouched when the caller leaves it empty.
func prepareUpdateInput(in protocol.KnowledgeEntry) (protocol.KnowledgeEntry, error) {
	in.KnowledgeID = strings.TrimSpace(in.KnowledgeID)
	if in.KnowledgeID == "" {
		return protocol.KnowledgeEntry{}, fmt.Errorf("%w: knowledge_id is required", store.ErrInvalidArgument)
	}
	in.Title = strings.TrimSpace(in.Title)
	in.UpdatedBy = actorOrDefault(in.UpdatedBy)
	in.ScopePaths = normalizeStringList(in.ScopePaths)
	in.Tags = normalizeStringList(in.Tags)
	if in.Status != "" {
		if err := in.Status.Validate(); err != nil {
			return protocol.KnowledgeEntry{}, fmt.Errorf("%w: status: %v", store.ErrInvalidArgument, err)
		}
	}
	if err := validateEntryFields(in, ""); err != nil {
		return protocol.KnowledgeEntry{}, err
	}
	return in, nil
}

// validateEntryFields checks the enum, title and list fields of an entry.
func validateEntryFields(in protocol.KnowledgeEntry, status protocol.KnowledgeStatus) error {
	// Update leaves the layer empty to keep the stored one; Create always sets
	// it, and the write scope check rejects an empty layer either way.
	if in.Layer != "" {
		if err := in.Layer.Validate(); err != nil {
			return fmt.Errorf("%w: layer: %v", store.ErrInvalidArgument, err)
		}
	}
	if err := in.Kind.Validate(); err != nil {
		return fmt.Errorf("%w: kind: %v", store.ErrInvalidArgument, err)
	}
	if err := in.Type.Validate(); err != nil {
		return fmt.Errorf("%w: type: %v", store.ErrInvalidArgument, err)
	}
	if status != "" {
		if err := status.Validate(); err != nil {
			return fmt.Errorf("%w: status: %v", store.ErrInvalidArgument, err)
		}
	}
	if in.Title == "" {
		return fmt.Errorf("%w: title is required", store.ErrInvalidArgument)
	}
	for _, field := range []struct {
		name   string
		values []string
	}{
		{name: "scope_paths", values: in.ScopePaths},
		{name: "tags", values: in.Tags},
	} {
		for i, value := range field.values {
			if strings.TrimSpace(value) == "" {
				return fmt.Errorf("%w: %s[%d] must not be empty", store.ErrInvalidArgument, field.name, i)
			}
		}
	}
	return nil
}

// checkEditableScope rejects an update that tries to move an entry to another
// layer or another owner. Empty scope fields mean "keep what is stored".
func checkEditableScope(in, current protocol.KnowledgeEntry) error {
	if in.Layer != "" && in.Layer != current.Layer {
		return fmt.Errorf("%w: layer of entry %q is immutable (stored %q, got %q)",
			store.ErrInvalidArgument, current.KnowledgeID, current.Layer, in.Layer)
	}
	if in.DomainID != "" && in.DomainID != current.DomainID {
		return fmt.Errorf("%w: domain_id of entry %q is immutable (stored %q, got %q)",
			store.ErrInvalidArgument, current.KnowledgeID, current.DomainID, in.DomainID)
	}
	if in.ProjectID != "" && in.ProjectID != current.ProjectID {
		return fmt.Errorf("%w: project_id of entry %q is immutable (stored %q, got %q)",
			store.ErrInvalidArgument, current.KnowledgeID, current.ProjectID, in.ProjectID)
	}
	return nil
}

// validateCandidateEntry rejects an entry that is not valid before it is
// written. Every write path calls it inside its transaction, so a rejected write
// rolls back instead of committing an invalid row and reporting the failure
// afterwards.
func validateCandidateEntry(entry protocol.KnowledgeEntry) error {
	if err := entry.Validate(); err != nil {
		return fmt.Errorf("knowledge: entry %q is invalid: %w", entry.KnowledgeID, err)
	}
	return nil
}

// Scope selects the layers a read may see. Optional scopes are resolved from
// the store when the caller leaves them empty.
type Scope struct {
	Layer     protocol.KnowledgeLayer
	DomainID  string
	ProjectID string
	// Inherit includes the layers above the selected one: a domain scope also
	// sees global entries and a project scope also sees its domain and the
	// global layer.
	Inherit bool
}

// resolveWriteScope enforces layer coherence for a write and returns the
// domain and project ids that are actually stored.
//
// A global entry must not carry a domain or project id: a later project delete
// cascades through the registry tables, so an id left on a global row could
// silently tie global knowledge to a single project. A domain entry must belong
// to an existing domain without a project, and a project entry must belong to an
// existing project, whose domain id is then filled in.
func resolveWriteScope(ctx context.Context, q queryRower, layer protocol.KnowledgeLayer, domainID, projectID, noun string) (string, string, error) {
	domainID = strings.TrimSpace(domainID)
	projectID = strings.TrimSpace(projectID)

	if err := layer.Validate(); err != nil {
		return "", "", fmt.Errorf("%w: layer: %v", store.ErrInvalidArgument, err)
	}

	switch layer {
	case protocol.KnowledgeLayerGlobal:
		if domainID != "" || projectID != "" {
			return "", "", fmt.Errorf(
				"%w: global %s must not carry domain_id %q or project_id %q",
				store.ErrInvalidArgument, noun, domainID, projectID,
			)
		}
		return "", "", nil

	case protocol.KnowledgeLayerDomain:
		if domainID == "" {
			return "", "", fmt.Errorf("%w: domain %s requires domain_id", store.ErrInvalidArgument, noun)
		}
		if projectID != "" {
			return "", "", fmt.Errorf("%w: domain %s must not carry project_id %q", store.ErrInvalidArgument, noun, projectID)
		}
		if err := ensureDomainExists(ctx, q, domainID); err != nil {
			return "", "", err
		}
		return domainID, "", nil

	default: // protocol.KnowledgeLayerProject
		if projectID == "" {
			return "", "", fmt.Errorf("%w: project %s requires project_id", store.ErrInvalidArgument, noun)
		}
		owner, err := projectDomain(ctx, q, projectID)
		if err != nil {
			return "", "", err
		}
		if domainID != "" && domainID != owner {
			return "", "", fmt.Errorf("%w: project %q belongs to domain %q, not %q",
				store.ErrInvalidArgument, projectID, owner, domainID)
		}
		return owner, projectID, nil
	}
}

// ensureDomainExists reports ErrNotFound when the domain is not registered.
func ensureDomainExists(ctx context.Context, q queryRower, domainID string) error {
	var found string
	err := q.QueryRowContext(ctx, `SELECT domain_id FROM domains WHERE domain_id = ?`, domainID).Scan(&found)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("%w: domain %q", store.ErrNotFound, domainID)
	case err != nil:
		return fmt.Errorf("knowledge: look up domain %q: %w", domainID, err)
	default:
		return nil
	}
}

// projectDomain returns the domain a project belongs to, or ErrNotFound.
func projectDomain(ctx context.Context, q queryRower, projectID string) (string, error) {
	var domainID string
	err := q.QueryRowContext(ctx, `SELECT domain_id FROM projects WHERE project_id = ?`, projectID).Scan(&domainID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", fmt.Errorf("%w: project %q", store.ErrNotFound, projectID)
	case err != nil:
		return "", fmt.Errorf("knowledge: look up project %q: %w", projectID, err)
	default:
		return domainID, nil
	}
}

// layerColumns names the columns that carry the layer predicate of a table which
// follows the three layer rules.
type layerColumns struct {
	layer   string
	domain  string
	project string
}

// entryLayerColumns returns the knowledge_entries layer columns of the ke alias.
func entryLayerColumns() layerColumns {
	return layerColumns{layer: "ke.layer", domain: "ke.domain_id", project: "ke.project_id"}
}

// buildEntryClauses renders the WHERE clauses of a Filter, qualified with the ke
// alias so the same clauses work for plain reads and for the FTS join. The
// returned clauses are meant to be joined with AND.
func buildEntryClauses(ctx context.Context, q queryRower, f Filter) ([]string, []any, error) {
	layer := f.Scope.Layer
	if layer == "" {
		layer = protocol.KnowledgeLayerProject
	}
	clauses, args, err := buildLayerClauses(ctx, q, entryLayerColumns(), layer,
		f.Scope.DomainID, f.Scope.ProjectID, f.Scope.Inherit)
	if err != nil {
		return nil, nil, err
	}

	if len(f.Kinds) > 0 {
		values := make([]string, 0, len(f.Kinds))
		for _, kind := range f.Kinds {
			if err := kind.Validate(); err != nil {
				return nil, nil, fmt.Errorf("%w: kind filter: %v", store.ErrInvalidArgument, err)
			}
			values = append(values, string(kind))
		}
		clause, clauseArgs := inClause("ke.kind", values)
		clauses = append(clauses, clause)
		args = append(args, clauseArgs...)
	}
	if len(f.Types) > 0 {
		values := make([]string, 0, len(f.Types))
		for _, typ := range f.Types {
			if err := typ.Validate(); err != nil {
				return nil, nil, fmt.Errorf("%w: type filter: %v", store.ErrInvalidArgument, err)
			}
			values = append(values, string(typ))
		}
		clause, clauseArgs := inClause("ke.type", values)
		clauses = append(clauses, clause)
		args = append(args, clauseArgs...)
	}
	if !f.IncludeRetired {
		clauses = append(clauses, "ke.status = ?")
		args = append(args, string(protocol.KnowledgeStatusActive))
	}
	return clauses, args, nil
}

// buildLayerClauses renders the layer predicate shared by the knowledge and
// signal tables, whose three level names follow the same rules.
//
// A read scope that names a project which is no longer registered inherits
// nothing from a domain, so a stale project id does not fail the read.
func buildLayerClauses(ctx context.Context, q queryRower, cols layerColumns, layer protocol.KnowledgeLayer, domainID, projectID string, inherit bool) ([]string, []any, error) {
	domainID = strings.TrimSpace(domainID)
	projectID = strings.TrimSpace(projectID)

	if err := layer.Validate(); err != nil {
		return nil, nil, fmt.Errorf("%w: scope layer: %v", store.ErrInvalidArgument, err)
	}

	switch layer {
	case protocol.KnowledgeLayerGlobal:
		if domainID != "" || projectID != "" {
			return nil, nil, fmt.Errorf(
				"%w: global scope must not carry domain_id %q or project_id %q",
				store.ErrInvalidArgument, domainID, projectID,
			)
		}
		return []string{cols.layer + " = ?"}, []any{string(protocol.KnowledgeLayerGlobal)}, nil

	case protocol.KnowledgeLayerDomain:
		if domainID == "" {
			return nil, nil, fmt.Errorf("%w: domain scope requires domain_id", store.ErrInvalidArgument)
		}
		clause := "(" + cols.layer + " = ? AND " + cols.domain + " = ?)"
		args := []any{string(protocol.KnowledgeLayerDomain), domainID}
		if !inherit {
			return []string{clause}, args, nil
		}
		return []string{"(" + clause + " OR " + cols.layer + " = ?)"},
			append(args, string(protocol.KnowledgeLayerGlobal)), nil

	default: // protocol.KnowledgeLayerProject
		if projectID == "" {
			return nil, nil, fmt.Errorf("%w: project scope requires project_id", store.ErrInvalidArgument)
		}
		clause := "(" + cols.layer + " = ? AND " + cols.project + " = ?)"
		args := []any{string(protocol.KnowledgeLayerProject), projectID}
		if !inherit {
			return []string{clause}, args, nil
		}
		// Every inherited layer stays inside one group, because the caller joins
		// the scope clause with the other filters using AND.
		if domainID == "" {
			owner, err := projectDomain(ctx, q, projectID)
			switch {
			case err == nil:
				domainID = owner
			case errors.Is(err, store.ErrNotFound):
				// Without a registered project there is no domain to inherit.
			default:
				return nil, nil, err
			}
		}
		if domainID != "" {
			clause += " OR (" + cols.layer + " = ? AND " + cols.domain + " = ?)"
			args = append(args, string(protocol.KnowledgeLayerDomain), domainID)
		}
		clause += " OR " + cols.layer + " = ?)"
		args = append(args, string(protocol.KnowledgeLayerGlobal))
		return []string{"(" + clause}, args, nil
	}
}

// inClause renders "column IN (?, ?)" together with its arguments.
func inClause(column string, values []string) (string, []any) {
	placeholders := make([]string, 0, len(values))
	args := make([]any, 0, len(values))
	for _, value := range values {
		placeholders = append(placeholders, "?")
		args = append(args, value)
	}
	return column + " IN (" + strings.Join(placeholders, ", ") + ")", args
}

// whereFromClauses renders the clause list as a WHERE fragment.
func whereFromClauses(clauses []string) string {
	if len(clauses) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(clauses, " AND ")
}

// qualifiedColumns renders a column list with a table alias prefix.
func qualifiedColumns(columns, alias string) string {
	fields := strings.Split(columns, ",")
	for i, field := range fields {
		fields[i] = alias + "." + strings.TrimSpace(field)
	}
	return strings.Join(fields, ", ")
}

// entryIDByKnowledgeID returns the row id of an entry, or ErrNotFound.
func entryIDByKnowledgeID(ctx context.Context, q queryRower, knowledgeID string) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT id FROM knowledge_entries WHERE knowledge_id = ?`, knowledgeID).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return 0, fmt.Errorf("%w: knowledge entry %q", store.ErrNotFound, knowledgeID)
	case err != nil:
		return 0, fmt.Errorf("knowledge: look up entry %q: %w", knowledgeID, err)
	default:
		return id, nil
	}
}

// rowScanner is satisfied by *sql.Row and *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

// queryRower is satisfied by *sql.DB and *sql.Tx.
type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// scanEntry reads one knowledge_entries row in entryColumns order.
func scanEntry(row rowScanner) (protocol.KnowledgeEntry, error) {
	var (
		entry      protocol.KnowledgeEntry
		layer      string
		domainID   sql.NullString
		projectID  sql.NullString
		kind       string
		typ        string
		scopePaths string
		tags       string
		pinned     int64
		status     string
		createdAt  string
		updatedAt  string
	)
	if err := row.Scan(
		&entry.ID,
		&entry.KnowledgeID,
		&layer,
		&domainID,
		&projectID,
		&kind,
		&typ,
		&entry.Title,
		&entry.Description,
		&entry.Body,
		&scopePaths,
		&tags,
		&pinned,
		&status,
		&entry.CurrentVersion,
		&createdAt,
		&updatedAt,
		&entry.CreatedBy,
		&entry.UpdatedBy,
	); err != nil {
		return protocol.KnowledgeEntry{}, err
	}

	entry.Layer = protocol.KnowledgeLayer(layer)
	entry.DomainID = domainID.String
	entry.ProjectID = projectID.String
	entry.Kind = protocol.KnowledgeKind(kind)
	entry.Type = protocol.KnowledgeType(typ)
	entry.Pinned = pinned != 0
	entry.Status = protocol.KnowledgeStatus(status)

	var err error
	if entry.ScopePaths, err = unmarshalStringList(scopePaths); err != nil {
		return protocol.KnowledgeEntry{}, fmt.Errorf("knowledge: decode scope_paths of %q: %w", entry.KnowledgeID, err)
	}
	if entry.Tags, err = unmarshalStringList(tags); err != nil {
		return protocol.KnowledgeEntry{}, fmt.Errorf("knowledge: decode tags of %q: %w", entry.KnowledgeID, err)
	}
	if entry.CreatedAt, err = parseTime(createdAt); err != nil {
		return protocol.KnowledgeEntry{}, err
	}
	if entry.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return protocol.KnowledgeEntry{}, err
	}
	return entry, nil
}

// marshalStringList encodes a string list for a JSON text column, always as an
// array so that a nil slice and an empty slice read back identically.
func marshalStringList(values []string) (string, error) {
	if values == nil {
		values = []string{}
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return "", fmt.Errorf("knowledge: encode string list: %w", err)
	}
	return string(encoded), nil
}

// unmarshalStringList decodes a JSON text column into a non-nil slice.
func unmarshalStringList(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return []string{}, nil
	}
	var values []string
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil, err
	}
	if values == nil {
		values = []string{}
	}
	return values, nil
}

// normalizeStringList returns values with blank entries trimmed and duplicates
// removed, so that tag filters and listings stay comparable.
func normalizeStringList(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			// Blank entries are kept so that validation reports them.
			out = append(out, value)
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

// hasAllTags reports whether every requested tag is present in tags.
func hasAllTags(tags, wanted []string) bool {
	if len(wanted) == 0 {
		return true
	}
	present := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		present[strings.TrimSpace(tag)] = struct{}{}
	}
	for _, want := range wanted {
		if _, ok := present[strings.TrimSpace(want)]; !ok {
			return false
		}
	}
	return true
}

// nowStamp returns the current UTC time together with its stored form.
func nowStamp() (time.Time, string) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	return now, now.Format(timeLayout)
}

// parseTime parses a stored timestamp.
func parseTime(raw string) (time.Time, error) {
	parsed, err := time.Parse(timeLayout, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("knowledge: invalid timestamp %q: %w", raw, err)
	}
	return parsed.UTC(), nil
}

// newID returns prefix joined to a random RFC 4122 version 4 identifier.
func newID(prefix string) (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("knowledge: generate %s id: %w", prefix, err)
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return fmt.Sprintf("%s-%x-%x-%x-%x-%x", prefix, buf[0:4], buf[4:6], buf[6:8], buf[8:10], buf[10:16]), nil
}

// actorOrDefault falls back to DefaultActor for an empty identity.
func actorOrDefault(actor string) string {
	if trimmed := strings.TrimSpace(actor); trimmed != "" {
		return trimmed
	}
	return DefaultActor
}

// defaultStatus picks the lifecycle status of a new entry.
func defaultStatus(status protocol.KnowledgeStatus) protocol.KnowledgeStatus {
	if status == "" {
		return protocol.KnowledgeStatusActive
	}
	return status
}

// nullable maps an empty identifier to SQL NULL, mirroring the store: absent
// scope identifiers are stored as NULL rather than an empty string.
func nullable(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// boolToInt renders a boolean for a STRICT integer column.
func boolToInt(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

// normalizeLimit applies the default limit to a non-positive value.
func normalizeLimit(limit, fallback int) int {
	if limit > 0 {
		return limit
	}
	return fallback
}
