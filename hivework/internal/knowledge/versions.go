package knowledge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// revisionColumns lists the knowledge_revisions columns in scanRevision order.
const revisionColumns = `entry_id, version, title, description, body, scope_paths, tags, updated_by, created_at`

// Revision is one immutable snapshot of an entry's content.
//
// Snapshots live in knowledge_revisions and are append-only: every write that
// changes an entry stores the content it is about to hold as a new version, so
// the version an entry carried before a change stays readable forever.
type Revision struct {
	EntryID     int64
	Version     int64
	Title       string
	Description string
	Body        string
	ScopePaths  []string
	Tags        []string
	UpdatedBy   string
	CreatedAt   time.Time
}

// revisionSnapshot carries the already encoded column values of one snapshot.
type revisionSnapshot struct {
	title       string
	description string
	body        string
	scopePaths  string
	tags        string
	updatedBy   string
	createdAt   string
}

// insertRevision appends one snapshot row inside tx.
func insertRevision(ctx context.Context, tx *sql.Tx, entryID, version int64, snap revisionSnapshot) error {
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO knowledge_revisions (
			entry_id, version, title, description, body, scope_paths, tags, updated_by, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		entryID, version, snap.title, snap.description, snap.body,
		snap.scopePaths, snap.tags, snap.updatedBy, snap.createdAt,
	); err != nil {
		return fmt.Errorf("knowledge: record snapshot v%d of entry %d: %w", version, entryID, err)
	}
	return nil
}

// History returns the snapshots of an entry in ascending version order.
func (s *Service) History(ctx context.Context, knowledgeID string) ([]Revision, error) {
	entryID, err := s.entryIDOf(ctx, knowledgeID)
	if err != nil {
		return nil, err
	}
	rows, err := s.store.ReadDB().QueryContext(ctx,
		`SELECT `+revisionColumns+` FROM knowledge_revisions WHERE entry_id = ? ORDER BY version ASC`, entryID)
	if err != nil {
		return nil, fmt.Errorf("knowledge: list snapshots of %q: %w", knowledgeID, err)
	}
	defer func() { _ = rows.Close() }()

	var revisions []Revision
	for rows.Next() {
		revision, err := scanRevision(rows)
		if err != nil {
			return nil, fmt.Errorf("knowledge: scan snapshot of %q: %w", knowledgeID, err)
		}
		revisions = append(revisions, revision)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("knowledge: list snapshots of %q: %w", knowledgeID, err)
	}
	return revisions, nil
}

// Snapshot returns one recorded version of an entry.
func (s *Service) Snapshot(ctx context.Context, knowledgeID string, version int64) (Revision, error) {
	if version < 1 {
		return Revision{}, fmt.Errorf("%w: version must be at least 1 (got %d)", store.ErrInvalidArgument, version)
	}
	entryID, err := s.entryIDOf(ctx, knowledgeID)
	if err != nil {
		return Revision{}, err
	}
	revision, err := s.snapshotByVersion(ctx, s.store.ReadDB(), entryID, knowledgeID, version)
	if err != nil {
		return Revision{}, err
	}
	return revision, nil
}

// snapshotByVersion loads one snapshot from db.
func (s *Service) snapshotByVersion(ctx context.Context, q queryRower, entryID int64, knowledgeID string, version int64) (Revision, error) {
	row := q.QueryRowContext(ctx,
		`SELECT `+revisionColumns+` FROM knowledge_revisions WHERE entry_id = ? AND version = ?`, entryID, version)
	revision, err := scanRevision(row)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return Revision{}, fmt.Errorf("%w: entry %q has no version %d", store.ErrNotFound, knowledgeID, version)
	case err != nil:
		return Revision{}, fmt.Errorf("knowledge: load snapshot v%d of %q: %w", version, knowledgeID, err)
	default:
		return revision, nil
	}
}

// Revert restores the content of an earlier version and records the restored
// content as a new version.
//
// The history stays append-only: reverting to version 2 of an entry whose
// current version is 4 produces version 5 with the content of version 2, so the
// intermediate versions remain readable. Reverting to the current version is
// rejected because it would only duplicate the newest snapshot.
func (s *Service) Revert(ctx context.Context, knowledgeID string, version int64, actor string) (protocol.KnowledgeEntry, error) {
	knowledgeID = strings.TrimSpace(knowledgeID)
	if knowledgeID == "" {
		return protocol.KnowledgeEntry{}, fmt.Errorf("%w: knowledge_id is required", store.ErrInvalidArgument)
	}
	if version < 1 {
		return protocol.KnowledgeEntry{}, fmt.Errorf("%w: version must be at least 1 (got %d)", store.ErrInvalidArgument, version)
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
		if version == current.CurrentVersion {
			return fmt.Errorf("%w: version %d is already the current version of entry %q",
				store.ErrInvalidArgument, version, knowledgeID)
		}
		target, err := s.snapshotByVersion(ctx, tx, current.ID, knowledgeID, version)
		if err != nil {
			return err
		}

		// The content being reverted to is validated before the write, so a
		// version that lost its content is rejected instead of being stored and
		// reported after the commit.
		if err := validateRevertTarget(target, version, knowledgeID); err != nil {
			return err
		}

		now, stamp := nowStamp()
		nextVersion := current.CurrentVersion + 1
		scopePaths, err := marshalStringList(target.ScopePaths)
		if err != nil {
			return err
		}
		tags, err := marshalStringList(target.Tags)
		if err != nil {
			return err
		}

		reverted := current
		reverted.Title = target.Title
		reverted.Description = target.Description
		reverted.Body = target.Body
		reverted.ScopePaths = target.ScopePaths
		reverted.Tags = target.Tags
		reverted.CurrentVersion = nextVersion
		reverted.UpdatedAt = now
		reverted.UpdatedBy = actor
		if err := validateCandidateEntry(reverted); err != nil {
			return err
		}

		if _, err := tx.ExecContext(ctx, `
			UPDATE knowledge_entries
			SET title = ?, description = ?, body = ?, scope_paths = ?, tags = ?,
				current_version = ?, updated_at = ?, updated_by = ?
			WHERE id = ?
		`,
			target.Title, target.Description, target.Body, scopePaths, tags,
			nextVersion, stamp, actor, current.ID,
		); err != nil {
			return fmt.Errorf("knowledge: revert entry %q to v%d: %w", knowledgeID, version, err)
		}
		if err := insertRevision(ctx, tx, current.ID, nextVersion, revisionSnapshot{
			title:       target.Title,
			description: target.Description,
			body:        target.Body,
			scopePaths:  scopePaths,
			tags:        tags,
			updatedBy:   actor,
			createdAt:   stamp,
		}); err != nil {
			return err
		}

		stored = reverted
		return s.appendEntryEvent(ctx, tx, EventKnowledgeReverted, stored, map[string]any{
			"knowledge_id":     stored.KnowledgeID,
			"layer":            string(stored.Layer),
			"reverted_to":      version,
			"version":          nextVersion,
			"previous_version": current.CurrentVersion,
		})
	})
	if err != nil {
		return protocol.KnowledgeEntry{}, err
	}
	return stored, nil
}

// validateRevertTarget rejects a version snapshot that carries no content to
// restore: an incomplete legacy import can leave an empty snapshot behind, and
// reverting to it would wipe the entry.
func validateRevertTarget(target Revision, version int64, knowledgeID string) error {
	if strings.TrimSpace(target.Title) == "" {
		return fmt.Errorf("%w: version %d of entry %q keeps no title, so it cannot be reverted to",
			store.ErrInvalidArgument, version, knowledgeID)
	}
	return nil
}

// entryIDOf resolves the row id of an entry, reporting ErrNotFound for an
// unknown knowledge id.
func (s *Service) entryIDOf(ctx context.Context, knowledgeID string) (int64, error) {
	knowledgeID = strings.TrimSpace(knowledgeID)
	if knowledgeID == "" {
		return 0, fmt.Errorf("%w: knowledge_id is required", store.ErrInvalidArgument)
	}
	return entryIDByKnowledgeID(ctx, s.store.ReadDB(), knowledgeID)
}

// scanRevision reads one knowledge_revisions row in revisionColumns order.
func scanRevision(row rowScanner) (Revision, error) {
	var (
		revision   Revision
		scopePaths string
		tags       string
		createdAt  string
	)
	if err := row.Scan(
		&revision.EntryID,
		&revision.Version,
		&revision.Title,
		&revision.Description,
		&revision.Body,
		&scopePaths,
		&tags,
		&revision.UpdatedBy,
		&createdAt,
	); err != nil {
		return Revision{}, err
	}

	var err error
	if revision.ScopePaths, err = unmarshalStringList(scopePaths); err != nil {
		return Revision{}, fmt.Errorf("knowledge: decode snapshot scope_paths: %w", err)
	}
	if revision.Tags, err = unmarshalStringList(tags); err != nil {
		return Revision{}, fmt.Errorf("knowledge: decode snapshot tags: %w", err)
	}
	if revision.CreatedAt, err = parseTime(createdAt); err != nil {
		return Revision{}, err
	}
	return revision, nil
}
