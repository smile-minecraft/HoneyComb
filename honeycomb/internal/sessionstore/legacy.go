package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// legacyBackupSuffix is appended to sessions.json to keep the file an import
// consumed, so a data directory can always go back to the shape the previous
// daemon read.
const legacyBackupSuffix = ".bak"

// legacySession is one entry of a sessions.json: the record together with the
// messages that move into the transcript file.
type legacySession struct {
	Record
	Messages []client.SessionMessage `json:"messages"`
}

// legacyFile is the on-disk shape of sessions.json.
type legacyFile struct {
	Sessions []legacySession `json:"sessions"`
	NextID   int64           `json:"nextId"`
}

// importLegacy moves a sessions.json written by an older daemon into the index
// and the transcripts. The file is imported once: the SHA-256 of what was
// imported is recorded with the rest of the migration, so a second run of Open,
// or a run that crashed after the import but before the file was retired, ends
// with the same store and no second copy of any session. The original file is
// kept as sessions.json.bak before anything is written.
func (s *Store) importLegacy(ctx context.Context) error {
	path := strings.TrimSpace(s.opts.LegacyPath)
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("sessionstore: read legacy sessions %s: %w", path, err)
	}

	imported, err := s.setting(ctx, legacyDigestKey)
	if err != nil {
		return err
	}
	if imported != "" && imported == digest(data) {
		// This exact file was imported already; only the retirement of the file
		// is left.
		if err := ensureLegacyBackup(path, data); err != nil {
			return err
		}
		return retireLegacyFile(path)
	}

	var file legacyFile
	if len(bytesTrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &file); err != nil {
			return fmt.Errorf("sessionstore: decode legacy sessions %s: %w", path, err)
		}
	}

	if err := ensureLegacyBackup(path, data); err != nil {
		return err
	}

	records := make([]Record, 0, len(file.Sessions))
	for _, entry := range file.Sessions {
		records = append(records, entry.Record)
	}
	if err := s.Save(ctx, file.NextID, records...); err != nil {
		return err
	}
	for _, entry := range file.Sessions {
		if len(entry.Messages) == 0 {
			continue
		}
		lines, err := encodeTranscriptLines(entry.Session.ID, entry.Messages)
		if err != nil {
			return err
		}
		if err := replaceTranscript(s.transcriptPath(entry.Session.ID), lines); err != nil {
			return err
		}
	}
	for _, entry := range file.Sessions {
		lines, err := encodeTranscriptLines(entry.Session.ID, entry.Messages)
		if err != nil {
			return err
		}
		if err := s.replaceIndex(ctx, entry.Session.ID, entry.Messages, int64(len(lines))); err != nil {
			return err
		}
	}

	if err := s.setSetting(ctx, legacyDigestKey, digest(data)); err != nil {
		return err
	}
	return retireLegacyFile(path)
}

// ensureLegacyBackup keeps the sessions.json an import consumed. The first
// backup is kept: a later import never overwrites the file that holds the data
// a rollback needs.
func ensureLegacyBackup(path string, data []byte) error {
	backup := path + legacyBackupSuffix
	if _, err := os.Stat(backup); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("sessionstore: stat legacy backup %s: %w", backup, err)
	}
	tmp := backup + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("sessionstore: write legacy backup %s: %w", backup, err)
	}
	if err := replaceFile(tmp, backup); err != nil {
		_ = removeFile(tmp)
		return fmt.Errorf("sessionstore: keep legacy backup %s: %w", backup, err)
	}
	return nil
}

// retireLegacyFile removes the sessions.json that was imported, so a later run
// reads the store instead of the file it replaced.
func retireLegacyFile(path string) error {
	if err := removeFile(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("sessionstore: retire legacy sessions %s: %w", path, err)
	}
	return nil
}

// setting reads one value of the settings table. A missing key is an empty
// value.
func (s *Store) setting(ctx context.Context, key string) (string, error) {
	var value string
	err := s.withDB(ctx, func(ctx context.Context, db *sql.DB) error {
		err := db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&value)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("sessionstore: read setting %q: %w", key, err)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return value, nil
}

// setSetting records one value of the settings table.
func (s *Store) setSetting(ctx context.Context, key, value string) error {
	return s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO settings (key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value
		`, key, value); err != nil {
			return fmt.Errorf("sessionstore: write setting %q: %w", key, err)
		}
		return nil
	})
}

// bytesTrimSpace trims the whitespace a JSON document may be wrapped in.
func bytesTrimSpace(data []byte) []byte { return bytes.TrimSpace(data) }

// parseCounter reads a counter the settings table holds as text.
func parseCounter(raw string) (int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	value, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("sessionstore: decode counter %q: %w", raw, err)
	}
	return value, nil
}
