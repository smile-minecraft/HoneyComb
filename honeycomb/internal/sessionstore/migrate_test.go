package sessionstore

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// writeLegacySessions writes a sessions.json the way an older daemon left it.
func writeLegacySessions(t *testing.T, dir string, file legacyFile) string {
	t.Helper()
	path := filepath.Join(dir, "sessions.json")
	raw, err := json.Marshal(file)
	if err != nil {
		t.Fatalf("encode legacy sessions: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write legacy sessions: %v", err)
	}
	return path
}

// legacyFixture is a sessions.json with two sessions: one with a transcript and
// one whose transcript is still empty.
func legacyFixture() legacyFile {
	first := legacySession{Record: testRecord("session-1")}
	first.Session.MessageCount = 2
	first.ResumeID = "resume-1"
	first.Messages = []client.SessionMessage{
		testMessage("session-1", "msg-1", "the first thing that was said"),
		testMessage("session-1", "msg-2", "and the answer to it"),
	}
	second := legacySession{Record: testRecord("session-2")}
	second.Session.Title = "a quiet session"
	return legacyFile{Sessions: []legacySession{first, second}, NextID: 5}
}

func TestOpenImportsALegacySessionsFile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	file := legacyFixture()
	legacyPath := writeLegacySessions(t, dir, file)
	original, err := os.ReadFile(legacyPath)
	if err != nil {
		t.Fatalf("read legacy sessions: %v", err)
	}

	store, err := Open(ctx, Options{
		IndexPath:     filepath.Join(dir, "sessions.db"),
		TranscriptDir: filepath.Join(dir, "sessions"),
		LegacyPath:    legacyPath,
	})
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	sessions, err := store.Sessions(ctx)
	if err != nil {
		t.Fatalf("Sessions(): %v", err)
	}
	if len(sessions) != 2 {
		t.Fatalf("Sessions() returned %d sessions, want both legacy sessions", len(sessions))
	}
	if sessions[0].Session.ID != "session-1" || sessions[1].Session.ID != "session-2" {
		t.Fatalf("Sessions() = [%s %s], want the legacy order", sessions[0].Session.ID, sessions[1].Session.ID)
	}
	if len(sessions[0].Messages) != 2 {
		t.Fatalf("session-1 holds %d messages, want its 2 legacy messages", len(sessions[0].Messages))
	}
	if sessions[0].Messages[0].Text != "the first thing that was said" {
		t.Fatalf("first message = %q, want the legacy text", sessions[0].Messages[0].Text)
	}
	if sessions[0].ResumeID != "resume-1" {
		t.Fatalf("resume id = %q, want resume-1", sessions[0].ResumeID)
	}
	if len(sessions[1].Messages) != 0 {
		t.Fatalf("session-2 holds %d messages, want none", len(sessions[1].Messages))
	}
	next, err := store.NextID(ctx)
	if err != nil {
		t.Fatalf("NextID(): %v", err)
	}
	if next != 5 {
		t.Fatalf("NextID() = %d, want the 5 of the legacy file", next)
	}

	hits, err := store.Search(ctx, "answer", 0)
	if err != nil {
		t.Fatalf("Search(): %v", err)
	}
	if len(hits) != 1 || hits[0].MessageID != "msg-2" {
		t.Fatalf("Search() = %+v, want the imported message indexed", hits)
	}

	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("sessions.json is still there after the import: %v", err)
	}
	backup, err := os.ReadFile(legacyPath + legacyBackupSuffix)
	if err != nil {
		t.Fatalf("read the legacy backup: %v", err)
	}
	if string(backup) != string(original) {
		t.Fatalf("the backup holds %d bytes, want the %d bytes that were imported", len(backup), len(original))
	}
}

func TestLegacyImportIsIdempotent(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	legacyPath := writeLegacySessions(t, dir, legacyFixture())
	opts := Options{
		IndexPath:     filepath.Join(dir, "sessions.db"),
		TranscriptDir: filepath.Join(dir, "sessions"),
		LegacyPath:    legacyPath,
	}

	first, err := Open(ctx, opts)
	if err != nil {
		t.Fatalf("first Open(): %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close(): %v", err)
	}
	backupBefore, err := os.ReadFile(legacyPath + legacyBackupSuffix)
	if err != nil {
		t.Fatalf("read the legacy backup: %v", err)
	}

	// Starting again over the same directory changes nothing.
	second, err := Open(ctx, opts)
	if err != nil {
		t.Fatalf("second Open(): %v", err)
	}
	t.Cleanup(func() { _ = second.Close() })
	sessions, err := second.Sessions(ctx)
	if err != nil {
		t.Fatalf("Sessions(): %v", err)
	}
	if len(sessions) != 2 {
		t.Fatalf("Sessions() returned %d sessions after a second open, want 2", len(sessions))
	}
	if len(sessions[0].Messages) != 2 {
		t.Fatalf("session-1 holds %d messages after a second open, want 2", len(sessions[0].Messages))
	}
	backupAfter, err := os.ReadFile(legacyPath + legacyBackupSuffix)
	if err != nil {
		t.Fatalf("read the legacy backup: %v", err)
	}
	if string(backupAfter) != string(backupBefore) {
		t.Fatal("the second open changed the legacy backup, want the first one kept")
	}

	// A run that crashed after the import but before the file was retired finds
	// the same file again: it recognizes it and only retires it.
	if err := os.WriteFile(legacyPath, backupBefore, 0o600); err != nil {
		t.Fatalf("put sessions.json back: %v", err)
	}
	third, err := Open(ctx, opts)
	if err != nil {
		t.Fatalf("third Open(): %v", err)
	}
	t.Cleanup(func() { _ = third.Close() })
	sessions, err = third.Sessions(ctx)
	if err != nil {
		t.Fatalf("Sessions(): %v", err)
	}
	if len(sessions) != 2 {
		t.Fatalf("Sessions() returned %d sessions after re-reading the imported file, want 2", len(sessions))
	}
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("sessions.json is still there after it was recognized: %v", err)
	}
}

func TestLegacyImportKeepsTheBackupOfTheFirstFile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	legacyPath := writeLegacySessions(t, dir, legacyFixture())
	opts := Options{
		IndexPath:     filepath.Join(dir, "sessions.db"),
		TranscriptDir: filepath.Join(dir, "sessions"),
		LegacyPath:    legacyPath,
	}

	first, err := Open(ctx, opts)
	if err != nil {
		t.Fatalf("first Open(): %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close(): %v", err)
	}

	// A later file holds one more session. The import takes it, but the backup
	// keeps the file the rollback needs.
	later := legacyFixture()
	extra := legacySession{Record: testRecord("session-3")}
	extra.Messages = []client.SessionMessage{testMessage("session-3", "msg-1", "a newer session")}
	later.Sessions = append(later.Sessions, extra)
	later.NextID = 6
	writeLegacySessions(t, dir, later)

	second, err := Open(ctx, opts)
	if err != nil {
		t.Fatalf("second Open(): %v", err)
	}
	t.Cleanup(func() { _ = second.Close() })
	sessions, err := second.Sessions(ctx)
	if err != nil {
		t.Fatalf("Sessions(): %v", err)
	}
	if len(sessions) != 3 {
		t.Fatalf("Sessions() returned %d sessions, want the 3 the newer file holds", len(sessions))
	}

	backup, err := os.ReadFile(legacyPath + legacyBackupSuffix)
	if err != nil {
		t.Fatalf("read the legacy backup: %v", err)
	}
	var backed legacyFile
	if err := json.Unmarshal(backup, &backed); err != nil {
		t.Fatalf("decode the legacy backup: %v", err)
	}
	if len(backed.Sessions) != 2 {
		t.Fatalf("the backup holds %d sessions, want the 2 of the first file", len(backed.Sessions))
	}
}

func TestLegacyImportReportsACorruptFile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	legacyPath := filepath.Join(dir, "sessions.json")
	if err := os.WriteFile(legacyPath, []byte("{ this is not sessions"), 0o600); err != nil {
		t.Fatalf("write corrupt sessions.json: %v", err)
	}
	opts := Options{
		IndexPath:     filepath.Join(dir, "sessions.db"),
		TranscriptDir: filepath.Join(dir, "sessions"),
		LegacyPath:    legacyPath,
	}

	if _, err := Open(ctx, opts); err == nil {
		t.Fatal("Open() accepted a corrupt sessions.json, want an error instead of silently replacing it")
	}
	if _, err := os.Stat(legacyPath); err != nil {
		t.Fatalf("the corrupt sessions.json was removed: %v", err)
	}
	if _, err := os.Stat(legacyPath + legacyBackupSuffix); !os.IsNotExist(err) {
		t.Fatalf("a backup was kept of a file that was never imported: %v", err)
	}

	// Once the file is repaired the store opens and imports it.
	writeLegacySessions(t, dir, legacyFixture())
	store, err := Open(ctx, opts)
	if err != nil {
		t.Fatalf("Open() after repairing the file: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	sessions, err := store.Sessions(ctx)
	if err != nil {
		t.Fatalf("Sessions(): %v", err)
	}
	if len(sessions) != 2 {
		t.Fatalf("Sessions() returned %d sessions, want the repaired file imported", len(sessions))
	}
}

func TestLegacyImportReadsAnEmptyFile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	legacyPath := filepath.Join(dir, "sessions.json")
	if err := os.WriteFile(legacyPath, nil, 0o600); err != nil {
		t.Fatalf("write empty sessions.json: %v", err)
	}
	store, err := Open(ctx, Options{
		IndexPath:     filepath.Join(dir, "sessions.db"),
		TranscriptDir: filepath.Join(dir, "sessions"),
		LegacyPath:    legacyPath,
	})
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("the empty sessions.json is still there: %v", err)
	}
	sessions, err := store.Sessions(ctx)
	if err != nil {
		t.Fatalf("Sessions(): %v", err)
	}
	if len(sessions) != 0 {
		t.Fatalf("Sessions() returned %d sessions, want none", len(sessions))
	}
}

func TestOpenNeedsTheIndexAndTheTranscriptDirectory(t *testing.T) {
	ctx := context.Background()
	if _, err := Open(ctx, Options{TranscriptDir: t.TempDir()}); err == nil {
		t.Fatal("Open() without an index path succeeded, want an error")
	}
	if _, err := Open(ctx, Options{IndexPath: filepath.Join(t.TempDir(), "sessions.db")}); err == nil {
		t.Fatal("Open() without a transcript directory succeeded, want an error")
	}
}

// TestTranscriptRecordsCarryTheSessionAndTheMutatingFields pins the line format
// the repair logic depends on: one JSON object per line, each with the message
// fields a client reads.
func TestTranscriptRecordsCarryTheSessionAndTheMutatingFields(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.Save(ctx, 1, testRecord("session-1")); err != nil {
		t.Fatalf("Save(): %v", err)
	}
	message := testMessage("session-1", "msg-1", "line one\nand a newline inside")
	message.Attachments = []client.SessionAttachment{{ID: "att-1", MIMEType: "image/png", Bytes: 12}}
	if err := store.AppendMessages(ctx, "session-1", message); err != nil {
		t.Fatalf("AppendMessages(): %v", err)
	}

	path := filepath.Join(store.opts.TranscriptDir, transcriptFileName("session-1"))
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read transcript: %v", err)
	}
	if lines := strings.Count(string(raw), "\n"); lines != 1 {
		t.Fatalf("transcript holds %d newlines, want the one that ends the line", lines)
	}
	var decoded client.SessionMessage
	if err := json.Unmarshal(raw[:len(raw)-1], &decoded); err != nil {
		t.Fatalf("decode transcript line: %v", err)
	}
	if decoded.Text != message.Text {
		t.Fatalf("decoded text = %q, want %q", decoded.Text, message.Text)
	}
	if len(decoded.Attachments) != 1 || decoded.Attachments[0].ID != "att-1" {
		t.Fatalf("decoded attachments = %+v, want the attachment kept", decoded.Attachments)
	}
	if !decoded.CreatedAt.Equal(message.CreatedAt) {
		t.Fatalf("decoded created time = %s, want %s", decoded.CreatedAt, message.CreatedAt)
	}
}
