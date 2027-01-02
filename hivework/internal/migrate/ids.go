package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// sourceSystem is the source system name recorded in id_mappings for every row
// this migrator writes. It identifies which legacy database a mapping came
// from, so two imports into one target stay distinguishable.
const sourceSystem = "smilework"

// idMappingsDDL creates the mapping table. The migrator owns this table: it is
// created here rather than in the store schema, so a HiveWork database that was
// never migrated from a legacy database does not carry it.
const idMappingsDDL = `
CREATE TABLE IF NOT EXISTS id_mappings (
	source_system TEXT NOT NULL,
	source_table  TEXT NOT NULL,
	source_id     TEXT NOT NULL,
	target_table  TEXT NOT NULL,
	target_id     TEXT NOT NULL,
	migrated_at   TEXT NOT NULL,
	PRIMARY KEY (source_system, source_table, source_id)
) STRICT
`

// idMappingsIndexDDL indexes the target side, which is what a replay uses to
// look a migrated row up from the destination.
const idMappingsIndexDDL = `
CREATE INDEX IF NOT EXISTS idx_id_mappings_target ON id_mappings (target_table, target_id)
`

// ensureIDMappings creates the mapping table when it is missing. Running it on
// every migration keeps the operation idempotent.
func ensureIDMappings(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return errors.New("migrate: nil database handle")
	}
	if _, err := db.ExecContext(ctx, idMappingsDDL); err != nil {
		return fmt.Errorf("migrate: create id_mappings: %w", err)
	}
	if _, err := db.ExecContext(ctx, idMappingsIndexDDL); err != nil {
		return fmt.Errorf("migrate: index id_mappings: %w", err)
	}
	return nil
}

// notePlanned records that a dry run would create a row with the given id, so a
// later probe in the same run sees it as present.
func (s *session) notePlanned(table, id string) {
	if s.planned == nil {
		s.planned = map[string]map[string]bool{}
	}
	if s.planned[table] == nil {
		s.planned[table] = map[string]bool{}
	}
	s.planned[table][id] = true
}

// plannedExists reports whether a dry run would have created the row already.
func (s *session) plannedExists(table string, value any) bool {
	id, ok := value.(string)
	if !ok {
		return false
	}
	return s.planned[table][id]
}

// missingTable reports whether err is SQLite's complaint about an unknown table.
func missingTable(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no such table")
}

// mappingKey identifies one source row.
type mappingKey struct {
	table string
	id    string
}

// mapping is one recorded source to target id pair.
type mapping struct {
	targetTable string
	targetID    string
}

// mappingCache memoises the mapping lookups of one migration run.
type mappingCache struct {
	entries map[mappingKey]mapping
}

// newMappingCache builds an empty cache.
func newMappingCache() *mappingCache {
	return &mappingCache{entries: map[mappingKey]mapping{}}
}

// cached returns a mapping already read during this run.
func (c *mappingCache) cached(table, sourceID string) (mapping, bool) {
	found, ok := c.entries[mappingKey{table: table, id: sourceID}]
	return found, ok
}

// remember stores a mapping for the rest of the run.
func (c *mappingCache) remember(table, sourceID string, found mapping) {
	c.entries[mappingKey{table: table, id: sourceID}] = found
}

// lookupMapping reads the target id recorded for a source row.
func (s *session) lookupMapping(ctx context.Context, sourceTable, sourceID string) (mapping, bool, error) {
	if found, ok := s.mappings.cached(sourceTable, sourceID); ok {
		return found, true, nil
	}
	var found mapping
	err := s.queryRow(ctx,
		`SELECT target_table, target_id FROM id_mappings
		 WHERE source_system = ? AND source_table = ? AND source_id = ?`,
		sourceSystem, sourceTable, sourceID,
	).Scan(&found.targetTable, &found.targetID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return mapping{}, false, nil
	case s.dryRun && missingTable(err):
		// A dry run may probe a target that was never imported from a legacy
		// database, so the mapping table does not exist yet.
		return mapping{}, false, nil
	case err != nil:
		return mapping{}, false, fmt.Errorf("migrate: read id mapping for %s/%s: %w", sourceTable, sourceID, err)
	}
	s.mappings.remember(sourceTable, sourceID, found)
	return found, true, nil
}

// recordMapping stores a source to target id pair. It is a no-op in a dry run,
// and the cached entry makes later lookups in the same run see the new row.
func (s *session) recordMapping(ctx context.Context, sourceTable, sourceID, targetTable, targetID string) error {
	recorded := mapping{targetTable: targetTable, targetID: targetID}
	s.mappings.remember(sourceTable, sourceID, recorded)
	if s.dryRun {
		s.notePlanned(targetTable, targetID)
		return nil
	}
	_, err := s.exec(ctx,
		`INSERT INTO id_mappings (source_system, source_table, source_id, target_table, target_id, migrated_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT (source_system, source_table, source_id) DO UPDATE SET
			target_table = excluded.target_table,
			target_id = excluded.target_id`,
		sourceSystem, sourceTable, sourceID, targetTable, targetID, s.stamp(s.now()),
	)
	if err != nil {
		return fmt.Errorf("migrate: record id mapping for %s/%s: %w", sourceTable, sourceID, err)
	}
	return nil
}

// mappedID resolves a source identifier through id_mappings, falling back to the
// identifier itself so that an unmapped reference keeps its original value.
func (s *session) mappedID(ctx context.Context, sourceTable, sourceID string) string {
	trimmed := strings.TrimSpace(sourceID)
	if trimmed == "" {
		return ""
	}
	found, ok, err := s.lookupMapping(ctx, sourceTable, trimmed)
	if err != nil || !ok {
		return trimmed
	}
	return found.targetID
}

// stamp renders a time in the fixed-width layout the store uses.
func (s *session) stamp(moment time.Time) string {
	return moment.UTC().Format(storeTimeLayout)
}

// storeTimeLayout is the timestamp layout the store writes.
const storeTimeLayout = "2006-01-02T15:04:05.000000Z"

// parseSourceTime reads a legacy timestamp, accepting the storage layout, RFC
// 3339 and a handful of common SQLite spellings. A value that cannot be parsed
// yields the zero time so the caller can fall back to the current time.
func parseSourceTime(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	layouts := []string{
		storeTimeLayout,
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999Z",
		"2006-01-02 15:04:05Z",
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, trimmed); err == nil {
			return parsed.UTC(), true
		}
	}
	// SQLite stores some timestamps as unix seconds.
	if seconds, err := parseInt64(trimmed); err == nil && seconds > 0 {
		return time.Unix(seconds, 0).UTC(), true
	}
	return time.Time{}, false
}

// parseInt64 parses a base ten integer requiring the entire string to match.
func parseInt64(raw string) (int64, error) {
	return strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
}
