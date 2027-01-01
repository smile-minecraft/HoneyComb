package sessionstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

const (
	// transcriptSuffix is the extension of a session transcript.
	transcriptSuffix = ".jsonl"
)

// ErrClosed reports a write to a store that was closed.
var ErrClosed = errors.New("sessionstore: store is closed")

// transcriptPath is the file one session's transcript lives in.
func (s *Store) transcriptPath(sessionID string) string {
	return filepath.Join(s.opts.TranscriptDir, transcriptFileName(sessionID))
}

// transcriptFileName names the transcript file of one session. Everything
// outside a conservative character set is replaced, so a session id that
// carries a path separator cannot name a file outside the transcript directory,
// and a short hash of the id keeps two sanitized names apart.
func transcriptFileName(sessionID string) string {
	var safe strings.Builder
	for _, r := range sessionID {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			safe.WriteRune(r)
		default:
			safe.WriteByte('_')
		}
	}
	name := safe.String()
	if name == "" {
		name = "session"
	}
	if len(name) > maxFileNameRunes {
		name = name[:maxFileNameRunes]
	}
	sum := sha256.Sum256([]byte(sessionID))
	return name + "-" + hex.EncodeToString(sum[:4]) + transcriptSuffix
}

// Messages returns the messages of one transcript, oldest first. A session
// without a transcript has no messages.
func (s *Store) Messages(ctx context.Context, sessionID string) ([]client.SessionMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sessionID) == "" {
		return nil, errors.New("sessionstore: session id is required")
	}
	return s.readTranscript(sessionID)
}

// AppendMessages adds messages to the end of one transcript and to the message
// index. The lines are appended, so recording a message costs one write of that
// message instead of a rewrite of the whole transcript, and the flush of the
// file is batched: a burst of appends reaches the disk with one fsync at the
// end of the burst.
func (s *Store) AppendMessages(ctx context.Context, sessionID string, messages ...client.SessionMessage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(sessionID) == "" {
		return errors.New("sessionstore: session id is required")
	}
	if len(messages) == 0 {
		return nil
	}
	lines, err := encodeTranscriptLines(sessionID, messages)
	if err != nil {
		return err
	}

	path := s.transcriptPath(sessionID)
	s.fileMu.Lock()
	s.mu.Lock()
	if s.closed.Load() {
		s.mu.Unlock()
		s.fileMu.Unlock()
		return ErrClosed
	}
	appendErr := appendTranscript(path, lines)
	if appendErr == nil {
		s.dirty[path] = struct{}{}
		s.armFlushLocked()
	}
	s.mu.Unlock()
	s.fileMu.Unlock()
	if appendErr != nil {
		return appendErr
	}

	return s.indexTranscriptFile(ctx, sessionID, path, messages)
}

// ReplaceMessages rewrites one transcript from scratch: the file is replaced
// through a temporary file and a rename, and the message index of the session
// is rebuilt. It is what a cleared conversation or a transcript whose messages
// no longer start where the file does needs.
func (s *Store) ReplaceMessages(ctx context.Context, sessionID string, messages []client.SessionMessage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(sessionID) == "" {
		return errors.New("sessionstore: session id is required")
	}
	lines, err := encodeTranscriptLines(sessionID, messages)
	if err != nil {
		return err
	}

	path := s.transcriptPath(sessionID)
	s.fileMu.Lock()
	s.mu.Lock()
	if s.closed.Load() {
		s.mu.Unlock()
		s.fileMu.Unlock()
		return ErrClosed
	}
	replaceErr := replaceTranscript(path, lines)
	if replaceErr == nil {
		s.dirty[path] = struct{}{}
		s.armFlushLocked()
	}
	s.mu.Unlock()
	s.fileMu.Unlock()
	if replaceErr != nil {
		return replaceErr
	}

	return s.replaceIndex(ctx, sessionID, messages, int64(len(lines)))
}

// indexTranscriptFile indexes the messages that were just appended and moves
// the counters of the session to what its transcript now holds.
func (s *Store) indexTranscriptFile(ctx context.Context, sessionID, path string, appended []client.SessionMessage) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("sessionstore: stat transcript %s: %w", path, err)
	}
	return s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		for _, message := range appended {
			if err := indexMessage(ctx, tx, sessionID, message); err != nil {
				return err
			}
		}
		var indexed int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE session_id = ?`, sessionID).Scan(&indexed); err != nil {
			return fmt.Errorf("sessionstore: count transcript of %q: %w", sessionID, err)
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE sessions SET transcript_bytes = ?, transcript_messages = ? WHERE session_id = ?
		`, info.Size(), indexed, sessionID); err != nil {
			return fmt.Errorf("sessionstore: count transcript of %q: %w", sessionID, err)
		}
		return nil
	})
}

// replaceIndex rebuilds the message index of one session from its messages.
func (s *Store) replaceIndex(ctx context.Context, sessionID string, messages []client.SessionMessage, size int64) error {
	return s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if err := deleteIndexedMessages(ctx, tx, sessionID); err != nil {
			return err
		}
		for _, message := range messages {
			if err := indexMessage(ctx, tx, sessionID, message); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE sessions SET transcript_bytes = ?, transcript_messages = ? WHERE session_id = ?
		`, size, len(messages), sessionID); err != nil {
			return fmt.Errorf("sessionstore: count transcript of %q: %w", sessionID, err)
		}
		return nil
	})
}

// indexMessage adds one message to the index. A message that is indexed already
// is left alone, so indexing a transcript twice keeps one entry per message.
func indexMessage(ctx context.Context, tx *sql.Tx, sessionID string, message client.SessionMessage) error {
	var rowid int64
	err := tx.QueryRowContext(ctx, `
		INSERT INTO messages (session_id, message_id, role, author, created_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(session_id, message_id) DO NOTHING
		RETURNING rowid
	`, sessionID, message.ID, message.Role, message.Author, formatStamp(message.CreatedAt)).Scan(&rowid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("sessionstore: index message %q: %w", message.ID, err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO messages_fts (rowid, author, text, session_id, message_id, role, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, rowid, message.Author, message.Text, sessionID, message.ID, message.Role, formatStamp(message.CreatedAt)); err != nil {
		return fmt.Errorf("sessionstore: index message %q: %w", message.ID, err)
	}
	return nil
}

// deleteIndexedMessages drops every index entry of one session. The row ids are
// read first, because a statement cannot run while another statement's rows are
// still open on the same connection.
func deleteIndexedMessages(ctx context.Context, tx *sql.Tx, sessionID string) error {
	rows, err := tx.QueryContext(ctx, `SELECT rowid FROM messages WHERE session_id = ?`, sessionID)
	if err != nil {
		return fmt.Errorf("sessionstore: read message index of %q: %w", sessionID, err)
	}
	var rowids []int64
	for rows.Next() {
		var rowid int64
		if err := rows.Scan(&rowid); err != nil {
			_ = rows.Close()
			return fmt.Errorf("sessionstore: read message index of %q: %w", sessionID, err)
		}
		rowids = append(rowids, rowid)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("sessionstore: read message index of %q: %w", sessionID, err)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("sessionstore: read message index of %q: %w", sessionID, err)
	}
	for _, rowid := range rowids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM messages_fts WHERE rowid = ?`, rowid); err != nil {
			return fmt.Errorf("sessionstore: delete message index of %q: %w", sessionID, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM messages WHERE session_id = ?`, sessionID); err != nil {
		return fmt.Errorf("sessionstore: delete message index of %q: %w", sessionID, err)
	}
	return nil
}

// encodeTranscriptLines renders messages as transcript lines: one JSON object
// followed by a newline each.
func encodeTranscriptLines(sessionID string, messages []client.SessionMessage) ([]byte, error) {
	var buf bytes.Buffer
	for _, message := range messages {
		if message.SessionID == "" {
			message.SessionID = sessionID
		}
		raw, err := json.Marshal(message)
		if err != nil {
			return nil, fmt.Errorf("sessionstore: encode message %q: %w", message.ID, err)
		}
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// readTranscript reads the complete lines of one transcript.
func (s *Store) readTranscript(sessionID string) ([]client.SessionMessage, error) {
	path := s.transcriptPath(sessionID)
	s.fileMu.RLock()
	messages, _, err := readTranscriptFile(path)
	s.fileMu.RUnlock()
	if err != nil {
		return nil, err
	}
	return messages, nil
}

// readTranscriptFile reads one transcript file and reports how many bytes of it
// are complete lines. A missing file is an empty transcript.
func readTranscriptFile(path string) ([]client.SessionMessage, int64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, nil
		}
		return nil, 0, fmt.Errorf("sessionstore: read transcript %s: %w", path, err)
	}

	var (
		messages []client.SessionMessage
		consumed int64
	)
	for offset := 0; offset < len(data); {
		end := len(data)
		lineEnd := len(data)
		if next := bytes.IndexByte(data[offset:], '\n'); next >= 0 {
			lineEnd = offset + next
			end = lineEnd + 1
		}
		line := bytes.TrimSpace(data[offset:lineEnd])
		if len(line) > 0 {
			var message client.SessionMessage
			if err := json.Unmarshal(line, &message); err != nil {
				return nil, consumed, fmt.Errorf("sessionstore: decode transcript %s: %w", path, err)
			}
			messages = append(messages, message)
		}
		consumed = int64(end)
		offset = end
	}
	return messages, consumed, nil
}

// appendTranscript adds lines to the end of a transcript, creating it when it
// is missing.
func appendTranscript(path string, lines []byte) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("sessionstore: open transcript %s: %w", path, err)
	}
	if _, err := file.Write(lines); err != nil {
		_ = file.Close()
		return fmt.Errorf("sessionstore: append transcript %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("sessionstore: close transcript %s: %w", path, err)
	}
	return nil
}

// replaceTranscript writes a transcript through a temporary file and a rename,
// so a reader sees the transcript before or after the change and never half of
// it.
func replaceTranscript(path string, lines []byte) error {
	tmp := path + ".tmp"
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("sessionstore: write transcript %s: %w", path, err)
	}
	if _, err := file.Write(lines); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("sessionstore: write transcript %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("sessionstore: write transcript %s: %w", path, err)
	}
	if err := replaceFile(tmp, path); err != nil {
		_ = removeFile(tmp)
		return fmt.Errorf("sessionstore: replace transcript %s: %w", path, err)
	}
	return nil
}

// repairTranscripts truncates the incomplete tail line a crash in the middle of
// an append can leave in every transcript of the directory.
func (s *Store) repairTranscripts() error {
	entries, err := os.ReadDir(s.opts.TranscriptDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("sessionstore: read transcript directory: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), transcriptSuffix) {
			continue
		}
		if _, err := repairTranscriptFile(filepath.Join(s.opts.TranscriptDir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

// repairTranscriptFile drops everything after the last line that parses as a
// message and reports how many bytes it dropped. A transcript that ends in the
// middle of a line is the shape a crash during an append leaves; the complete
// lines before it are untouched, so a repaired transcript is exactly the
// messages that were fully written.
func repairTranscriptFile(path string) (int64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, fmt.Errorf("sessionstore: read transcript %s: %w", path, err)
	}
	if len(data) == 0 {
		return 0, nil
	}

	good := 0
	for offset := 0; offset < len(data); {
		end := len(data)
		lineEnd := len(data)
		if next := bytes.IndexByte(data[offset:], '\n'); next >= 0 {
			lineEnd = offset + next
			end = lineEnd + 1
		}
		line := bytes.TrimSpace(data[offset:lineEnd])
		if len(line) > 0 && !json.Valid(line) {
			break
		}
		good = end
		offset = end
	}
	if good == len(data) {
		return 0, nil
	}
	if err := os.Truncate(path, int64(good)); err != nil {
		return 0, fmt.Errorf("sessionstore: repair transcript %s: %w", path, err)
	}
	return int64(len(data) - good), nil
}

// reindex rebuilds the message index of every session whose transcript no
// longer matches the counters the index holds: a crash between an append and
// the index write, or a repaired tail, is what makes the two disagree.
func (s *Store) reindex(ctx context.Context) error {
	type summary struct {
		id       string
		size     int64
		messages int
	}
	var sessions []summary
	err := s.withDB(ctx, func(ctx context.Context, db *sql.DB) error {
		rows, err := db.QueryContext(ctx, `SELECT session_id, transcript_bytes, transcript_messages FROM sessions ORDER BY ord`)
		if err != nil {
			return fmt.Errorf("sessionstore: read sessions: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var session summary
			if err := rows.Scan(&session.id, &session.size, &session.messages); err != nil {
				return fmt.Errorf("sessionstore: read sessions: %w", err)
			}
			sessions = append(sessions, session)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}

	for _, session := range sessions {
		path := s.transcriptPath(session.id)
		var size int64
		info, err := os.Stat(path)
		switch {
		case err == nil:
			size = info.Size()
		case errors.Is(err, os.ErrNotExist):
		default:
			return fmt.Errorf("sessionstore: stat transcript %s: %w", path, err)
		}
		if size == session.size {
			continue
		}
		messages, err := s.readTranscript(session.id)
		if err != nil {
			return err
		}
		if err := s.replaceIndex(ctx, session.id, messages, size); err != nil {
			return err
		}
	}
	return nil
}

// takeDirtyLocked hands out the transcripts that still have to be synced. The
// caller holds s.mu.
func (s *Store) takeDirtyLocked() []string {
	if len(s.dirty) == 0 {
		return nil
	}
	paths := make([]string, 0, len(s.dirty))
	for path := range s.dirty {
		paths = append(paths, path)
	}
	s.dirty = make(map[string]struct{})
	return paths
}

// armFlushLocked schedules the batch flush. The caller holds s.mu.
func (s *Store) armFlushLocked() {
	if s.timer != nil {
		return
	}
	s.timer = time.AfterFunc(s.opts.FlushDelay, s.flushBatch)
}

// flushBatch is the timer callback of the batch flush.
func (s *Store) flushBatch() {
	s.mu.Lock()
	s.timer = nil
	if s.closed.Load() {
		s.mu.Unlock()
		return
	}
	paths := s.takeDirtyLocked()
	s.mu.Unlock()
	if err := s.flush(paths); err != nil {
		// A transcript that could not be synced is put back, so the next append
		// or Close tries again instead of the message sitting unsynced forever.
		s.mu.Lock()
		for _, path := range paths {
			s.dirty[path] = struct{}{}
		}
		s.armFlushLocked()
		s.mu.Unlock()
	}
}

// flush syncs the given transcripts and counts the batch. One batch covers every
// line appended since the last one, which is what keeps a turn that streams
// hundreds of messages down to one fsync of its transcript.
func (s *Store) flush(paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	// The sync opens each file, so it holds the file lock while it reads: a
	// rename or a remove of the same transcript waits for it to let go instead
	// of failing on Windows with a sharing violation.
	s.fileMu.RLock()
	defer s.fileMu.RUnlock()
	var firstErr error
	for _, path := range paths {
		file, err := os.OpenFile(path, os.O_WRONLY, 0o600)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("sessionstore: open transcript %s: %w", path, err)
			}
			continue
		}
		syncErr := file.Sync()
		closeErr := file.Close()
		if syncErr != nil && firstErr == nil {
			firstErr = fmt.Errorf("sessionstore: sync transcript %s: %w", path, syncErr)
		}
		if closeErr != nil && firstErr == nil {
			firstErr = fmt.Errorf("sessionstore: close transcript %s: %w", path, closeErr)
		}
	}
	s.batches.Add(1)
	return firstErr
}
