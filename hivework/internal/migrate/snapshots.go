package migrate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
)

// legacySnapshot names the file a legacy version row keeps its content in. The
// newer legacy export stores no body in the version table at all: every version
// points at a snapshot file and records the checksum of that file.
type legacySnapshot struct {
	path   string
	sha256 string
}

// legacyRevision is the content of one legacy version row, resolved either from
// the text columns of the version table or from the snapshot file the row names.
type legacyRevision struct {
	title       string
	description string
	body        string
	scopePaths  string
	tags        string
	updatedBy   string
	createdAt   string
}

// legacyEntryMeta is the entry level content a legacy version row inherits when
// the version table itself kept no title, description or lists.
type legacyEntryMeta struct {
	title       string
	description string
	scopePaths  string
	tags        string
	updatedBy   string
}

// legacySnapshotTable returns the legacy version table when it keeps the content
// of a version outside the database.
func (s *session) legacySnapshotTable() (string, bool) {
	table, ok := s.src.table(revisionsTableName, "knowledge_versions")
	if !ok {
		return "", false
	}
	if _, hasPath := s.src.columns[strings.ToLower(table)]["snapshot_path"]; !hasPath {
		return "", false
	}
	return table, true
}

// loadLegacySnapshots records the snapshot file of every legacy version row, so
// the entry body and each version snapshot can be restored from the file the
// legacy row names instead of being imported empty.
func (s *session) loadLegacySnapshots(ctx context.Context) error {
	table, ok := s.legacySnapshotTable()
	if !ok {
		return nil
	}
	rows, err := s.src.readRows(ctx, table)
	if err != nil {
		return err
	}
	snapshots := map[string]map[int64]legacySnapshot{}
	for _, record := range rows {
		entryRowID := strings.TrimSpace(record.text("entry_id", "entryId"))
		path := strings.TrimSpace(record.text("snapshot_path", "snapshotPath"))
		if entryRowID == "" || path == "" {
			continue
		}
		version := record.integerOr(1, "version", "revision")
		if version < 1 {
			version = 1
		}
		if snapshots[entryRowID] == nil {
			snapshots[entryRowID] = map[int64]legacySnapshot{}
		}
		snapshots[entryRowID][version] = legacySnapshot{
			path:   path,
			sha256: record.text("sha256", "checksum"),
		}
	}
	s.legacySnapshots = snapshots
	return nil
}

// entrySnapshotBody restores the body of one legacy entry from the snapshot file
// of the version the entry currently points at.
func (s *session) entrySnapshotBody(record row, version int64) (string, error) {
	sourceRowID := strings.TrimSpace(record.text("id"))
	if sourceRowID == "" {
		return "", errors.New("the legacy row has no row id to look its snapshot up")
	}
	versions := s.legacySnapshots[sourceRowID]
	if len(versions) == 0 {
		return "", fmt.Errorf("the legacy entry row %s names no snapshot file", sourceRowID)
	}
	snapshot, ok := versions[version]
	if !ok {
		return "", fmt.Errorf("the legacy entry row %s has no snapshot for version %d", sourceRowID, version)
	}
	return readSnapshot(snapshot)
}

// revisionSnapshotOf returns the snapshot file of one legacy version row. The
// row itself names it when the legacy table kept the column, and the loaded
// snapshot index answers otherwise.
func (s *session) revisionSnapshotOf(record row, version int64) (legacySnapshot, bool) {
	if path := strings.TrimSpace(record.text("snapshot_path", "snapshotPath")); path != "" {
		return legacySnapshot{path: path, sha256: record.text("sha256", "checksum")}, true
	}
	entryRowID := strings.TrimSpace(record.text("entry_id", "entryId"))
	if entryRowID == "" {
		return legacySnapshot{}, false
	}
	snapshot, ok := s.legacySnapshots[entryRowID][version]
	return snapshot, ok
}

// readSnapshot loads one legacy snapshot file and verifies the checksum the
// legacy row recorded, so a truncated or replaced file is reported instead of
// being imported as content.
func readSnapshot(snapshot legacySnapshot) (string, error) {
	path := strings.TrimSpace(snapshot.path)
	if path == "" {
		return "", errors.New("the legacy row names no snapshot file")
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read snapshot %s: %w", path, err)
	}
	if want := strings.ToLower(strings.TrimSpace(snapshot.sha256)); want != "" {
		sum := sha256.Sum256(content)
		if got := hex.EncodeToString(sum[:]); got != want {
			return "", fmt.Errorf("snapshot %s does not match its recorded sha256 (want %s, got %s)", path, want, got)
		}
	}
	return string(content), nil
}

// rememberEntryRowKnowledgeID records which knowledge id a legacy entry row
// belongs to, so a dry run can tell that two legacy rows name the same entry.
func (s *session) rememberEntryRowKnowledgeID(sourceRowID, knowledgeID string) {
	if strings.TrimSpace(sourceRowID) == "" || strings.TrimSpace(knowledgeID) == "" {
		return
	}
	if s.entryRowKnowledgeIDs == nil {
		s.entryRowKnowledgeIDs = map[string]string{}
	}
	s.entryRowKnowledgeIDs[sourceRowID] = knowledgeID
}

// rememberLegacyEntryMeta records the entry level content of one legacy memory
// entry under its legacy row id and its knowledge id, so a version row that only
// names its entry by one of them inherits the content the version table did not
// keep.
func (s *session) rememberLegacyEntryMeta(record row, knowledgeID string) {
	meta := legacyEntryMeta{
		title:       strings.TrimSpace(record.text("title", "name")),
		description: record.text("description", "summary"),
		scopePaths:  "[]",
		tags:        "[]",
		updatedBy:   record.text("updated_by", "updatedBy", "actor"),
	}
	// A malformed list is reported when the entry itself is imported, so the
	// inherited value falls back to the empty list here.
	if value, err := record.jsonList("scope_paths", "scopePaths"); err == nil {
		meta.scopePaths = value
	}
	if value, err := record.jsonList("tags"); err == nil {
		meta.tags = value
	}
	if s.legacyEntryMeta == nil {
		s.legacyEntryMeta = map[string]legacyEntryMeta{}
	}
	if sourceRowID := strings.TrimSpace(record.text("id")); sourceRowID != "" {
		s.legacyEntryMeta["row:"+sourceRowID] = meta
	}
	if trimmed := strings.TrimSpace(knowledgeID); trimmed != "" {
		s.legacyEntryMeta["kn:"+trimmed] = meta
	}
}

// legacyEntryMetaOf reads the entry level content one legacy version row
// inherits, looked up by the legacy row id first and the knowledge id second.
func (s *session) legacyEntryMetaOf(record row) (legacyEntryMeta, bool) {
	for _, key := range []string{
		"row:" + strings.TrimSpace(record.text("entry_id", "entryId")),
		"kn:" + strings.TrimSpace(record.text("knowledge_id", "knowledgeId")),
	} {
		if meta, ok := s.legacyEntryMeta[key]; ok {
			return meta, true
		}
	}
	return legacyEntryMeta{}, false
}
