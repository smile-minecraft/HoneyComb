package sessionstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// openTestStore opens a store over a fresh data directory.
func openTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := Open(context.Background(), Options{
		IndexPath:     filepath.Join(dir, "sessions.db"),
		TranscriptDir: filepath.Join(dir, "sessions"),
		LegacyPath:    filepath.Join(dir, "sessions.json"),
	})
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, dir
}

// reopenTestStore opens a second store over the same data directory, which is
// what a daemon does when it starts again.
func reopenTestStore(t *testing.T, dir string, mutate func(*Options)) *Store {
	t.Helper()
	opts := Options{
		IndexPath:     filepath.Join(dir, "sessions.db"),
		TranscriptDir: filepath.Join(dir, "sessions"),
		LegacyPath:    filepath.Join(dir, "sessions.json"),
	}
	if mutate != nil {
		mutate(&opts)
	}
	store, err := Open(context.Background(), opts)
	if err != nil {
		t.Fatalf("Open() over an existing data directory: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func testRecord(id string) Record {
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return Record{Session: client.Session{
		ID:           id,
		ProjectID:    "proj-1",
		Title:        "title of " + id,
		Tier:         "lead",
		Kind:         "project",
		Agent:        "codex",
		Account:      "work",
		Options:      map[string]string{"model": "fast"},
		CreatedAt:    created,
		UpdatedAt:    created,
		MessageCount: 0,
	}}
}

func testMessage(sessionID, id, text string) client.SessionMessage {
	return client.SessionMessage{
		ID:        id,
		SessionID: sessionID,
		Role:      "user",
		Author:    "Ada",
		Text:      text,
		CreatedAt: time.Date(2026, 1, 2, 3, 5, 6, 0, time.UTC),
	}
}

func TestOpenCreatesAnEmptyStore(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)

	sessions, err := store.Sessions(ctx)
	if err != nil {
		t.Fatalf("Sessions(): %v", err)
	}
	if len(sessions) != 0 {
		t.Fatalf("Sessions() returned %d sessions, want an empty store", len(sessions))
	}
	next, err := store.NextID(ctx)
	if err != nil {
		t.Fatalf("NextID(): %v", err)
	}
	if next != 0 {
		t.Fatalf("NextID() = %d, want 0", next)
	}
}

func TestSaveAndLoadKeepTheMetadataOfEverySession(t *testing.T) {
	ctx := context.Background()
	store, dir := openTestStore(t)

	first := testRecord("session-1")
	second := testRecord("session-2")
	second.ResumeID = "resume-2"
	shared := client.SessionWorktree{Path: "/tmp/shared", Branch: "feat/shared"}
	second.Shared = &SharedCopy{Owner: "session-1", Copy: shared}

	if err := store.Save(ctx, 7, first, second); err != nil {
		t.Fatalf("Save(): %v", err)
	}

	reopened := reopenTestStore(t, dir, nil)
	sessions, err := reopened.Sessions(ctx)
	if err != nil {
		t.Fatalf("Sessions(): %v", err)
	}
	if len(sessions) != 2 {
		t.Fatalf("Sessions() returned %d sessions, want 2", len(sessions))
	}
	if sessions[0].Session.ID != "session-1" || sessions[1].Session.ID != "session-2" {
		t.Fatalf("Sessions() = [%s %s], want the sessions in the order they were made",
			sessions[0].Session.ID, sessions[1].Session.ID)
	}
	if sessions[1].ResumeID != "resume-2" {
		t.Fatalf("resume id = %q, want %q", sessions[1].ResumeID, "resume-2")
	}
	if sessions[1].Shared == nil || sessions[1].Shared.Owner != "session-1" || sessions[1].Shared.Copy.Path != "/tmp/shared" {
		t.Fatalf("shared copy = %+v, want the copy of session-1", sessions[1].Shared)
	}
	if got := sessions[0].Session.Options["model"]; got != "fast" {
		t.Fatalf("options = %v, want the picked options kept", sessions[0].Session.Options)
	}
	next, err := reopened.NextID(ctx)
	if err != nil {
		t.Fatalf("NextID(): %v", err)
	}
	if next != 7 {
		t.Fatalf("NextID() = %d, want 7", next)
	}
}

func TestSaveKeepsThePlaceOfAnExistingSession(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)

	if err := store.Save(ctx, 2, testRecord("session-1"), testRecord("session-2")); err != nil {
		t.Fatalf("Save(): %v", err)
	}
	renamed := testRecord("session-1")
	renamed.Session.Title = "renamed"
	if err := store.Save(ctx, 2, renamed); err != nil {
		t.Fatalf("second Save(): %v", err)
	}

	sessions, err := store.Sessions(ctx)
	if err != nil {
		t.Fatalf("Sessions(): %v", err)
	}
	if len(sessions) != 2 {
		t.Fatalf("Sessions() returned %d sessions, want 2", len(sessions))
	}
	if sessions[0].Session.ID != "session-1" || sessions[0].Session.Title != "renamed" {
		t.Fatalf("first session = %+v, want the renamed session-1", sessions[0].Session)
	}
}

func TestAppendMessagesAddsLinesWithoutRewritingTheTranscript(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.Save(ctx, 1, testRecord("session-1")); err != nil {
		t.Fatalf("Save(): %v", err)
	}

	if err := store.AppendMessages(ctx, "session-1", testMessage("session-1", "msg-1", "first")); err != nil {
		t.Fatalf("AppendMessages(): %v", err)
	}
	path := filepath.Join(store.opts.TranscriptDir, transcriptFileName("session-1"))
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read transcript: %v", err)
	}
	if lines := strings.Count(string(before), "\n"); lines != 1 {
		t.Fatalf("transcript holds %d lines, want 1", lines)
	}

	if err := store.AppendMessages(ctx, "session-1", testMessage("session-1", "msg-2", "second")); err != nil {
		t.Fatalf("second AppendMessages(): %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read transcript: %v", err)
	}
	if !strings.HasPrefix(string(after), string(before)) {
		t.Fatal("the second append rewrote the first line, want it appended")
	}
	if len(after) <= len(before) {
		t.Fatalf("transcript is %d bytes after a second message, want it longer than %d", len(after), len(before))
	}

	messages, err := store.Messages(ctx, "session-1")
	if err != nil {
		t.Fatalf("Messages(): %v", err)
	}
	if len(messages) != 2 {
		t.Fatalf("Messages() returned %d messages, want 2", len(messages))
	}
	if messages[0].Text != "first" || messages[1].Text != "second" {
		t.Fatalf("Messages() = [%q %q], want the appended order", messages[0].Text, messages[1].Text)
	}
}

func TestMessagesOfASessionWithoutATranscriptAreEmpty(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	messages, err := store.Messages(ctx, "session-absent")
	if err != nil {
		t.Fatalf("Messages(): %v", err)
	}
	if len(messages) != 0 {
		t.Fatalf("Messages() returned %d messages, want none", len(messages))
	}
	if _, err := store.Messages(ctx, " "); err == nil {
		t.Fatal("Messages() without a session id succeeded, want an error")
	}
}

func TestReplaceMessagesRewritesTheTranscript(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.Save(ctx, 1, testRecord("session-1")); err != nil {
		t.Fatalf("Save(): %v", err)
	}
	if err := store.AppendMessages(ctx,
		"session-1",
		testMessage("session-1", "msg-1", "alpha"),
		testMessage("session-1", "msg-2", "beta"),
	); err != nil {
		t.Fatalf("AppendMessages(): %v", err)
	}

	kept := []client.SessionMessage{testMessage("session-1", "msg-2", "beta")}
	if err := store.ReplaceMessages(ctx, "session-1", kept); err != nil {
		t.Fatalf("ReplaceMessages(): %v", err)
	}

	messages, err := store.Messages(ctx, "session-1")
	if err != nil {
		t.Fatalf("Messages(): %v", err)
	}
	if len(messages) != 1 || messages[0].ID != "msg-2" {
		t.Fatalf("Messages() = %+v, want the single replaced message", messages)
	}
	hits, err := store.Search(ctx, "alpha", 0)
	if err != nil {
		t.Fatalf("Search(): %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("Search() found %d hits for a message that was replaced, want none", len(hits))
	}
	if _, err := os.Stat(filepath.Join(store.opts.TranscriptDir, transcriptFileName("session-1")+".tmp")); !os.IsNotExist(err) {
		t.Fatalf("the temporary transcript file survived the replace: %v", err)
	}
}

func TestOpenRepairsATruncatedTailLine(t *testing.T) {
	ctx := context.Background()
	store, dir := openTestStore(t)
	if err := store.Save(ctx, 1, testRecord("session-1")); err != nil {
		t.Fatalf("Save(): %v", err)
	}
	if err := store.AppendMessages(ctx,
		"session-1",
		testMessage("session-1", "msg-1", "complete line"),
	); err != nil {
		t.Fatalf("AppendMessages(): %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close(): %v", err)
	}

	// A crash in the middle of an append leaves half a line behind.
	path := filepath.Join(dir, "sessions", transcriptFileName("session-1"))
	complete, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read transcript: %v", err)
	}
	half := []byte(`{"id":"msg-2","sessionId":"session-1","role":"user","text":"cut off in the mid`)
	if err := os.WriteFile(path, append(append([]byte{}, complete...), half...), 0o600); err != nil {
		t.Fatalf("write half a line: %v", err)
	}

	reopened := reopenTestStore(t, dir, nil)
	messages, err := reopened.Messages(ctx, "session-1")
	if err != nil {
		t.Fatalf("Messages(): %v", err)
	}
	if len(messages) != 1 || messages[0].ID != "msg-1" {
		t.Fatalf("Messages() = %+v, want the single complete message", messages)
	}
	repaired, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read repaired transcript: %v", err)
	}
	if string(repaired) != string(complete) {
		t.Fatalf("repaired transcript holds %d bytes, want the %d complete bytes", len(repaired), len(complete))
	}
}

func TestOpenRebuildsAnIndexThatFellBehindItsTranscript(t *testing.T) {
	ctx := context.Background()
	store, dir := openTestStore(t)
	if err := store.Save(ctx, 1, testRecord("session-1")); err != nil {
		t.Fatalf("Save(): %v", err)
	}
	if err := store.AppendMessages(ctx,
		"session-1",
		testMessage("session-1", "msg-1", "indexed message"),
	); err != nil {
		t.Fatalf("AppendMessages(): %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close(): %v", err)
	}

	// A crash between the append and the index write leaves a line the index
	// never saw.
	path := filepath.Join(dir, "sessions", transcriptFileName("session-1"))
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open transcript: %v", err)
	}
	line, err := json.Marshal(testMessage("session-1", "msg-2", "unindexed message"))
	if err != nil {
		t.Fatalf("encode message: %v", err)
	}
	if _, err := file.Write(append(line, '\n')); err != nil {
		t.Fatalf("write line: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close transcript: %v", err)
	}

	reopened := reopenTestStore(t, dir, nil)
	hits, err := reopened.Search(ctx, "unindexed", 0)
	if err != nil {
		t.Fatalf("Search(): %v", err)
	}
	if len(hits) != 1 || hits[0].MessageID != "msg-2" {
		t.Fatalf("Search() = %+v, want the message the rebuild indexed", hits)
	}
}

func TestFlushBatchesABurstOfAppends(t *testing.T) {
	ctx := context.Background()
	store, dir := openTestStore(t)
	_ = store.Close()

	// A flush delay long enough that the timer cannot fire during the burst:
	// the only flush of the burst is the one Sync asks for.
	reopened := reopenTestStore(t, dir, func(o *Options) { o.FlushDelay = time.Hour })
	if err := reopened.Save(ctx, 1, testRecord("session-1")); err != nil {
		t.Fatalf("Save(): %v", err)
	}
	for i := 0; i < 50; i++ {
		message := testMessage("session-1", fmt.Sprintf("msg-%d", i), "streamed token")
		if err := reopened.AppendMessages(ctx, "session-1", message); err != nil {
			t.Fatalf("AppendMessages(%d): %v", i, err)
		}
	}
	if got := reopened.SyncBatches(); got != 0 {
		t.Fatalf("SyncBatches() = %d before the flush, want 0", got)
	}
	if err := reopened.Sync(ctx); err != nil {
		t.Fatalf("Sync(): %v", err)
	}
	if got := reopened.SyncBatches(); got != 1 {
		t.Fatalf("SyncBatches() = %d after one flush of 50 appends, want 1", got)
	}
}

// TestFlushTimerFlushesABurstWithoutSync pins the timer path: appends that
// arrive in one write are synced by the batch timer when no more follow, and
// the messages are all readable afterwards.
func TestFlushTimerFlushesABurstWithoutSync(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	_ = store.Close()

	dir := t.TempDir()
	burst := Options{
		IndexPath:     filepath.Join(dir, "sessions.db"),
		TranscriptDir: filepath.Join(dir, "sessions"),
		LegacyPath:    filepath.Join(dir, "sessions.json"),
		FlushDelay:    40 * time.Millisecond,
	}
	burstStore, err := Open(ctx, burst)
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	t.Cleanup(func() { _ = burstStore.Close() })
	if err := burstStore.Save(ctx, 1, testRecord("session-1")); err != nil {
		t.Fatalf("Save(): %v", err)
	}
	streamed := make([]client.SessionMessage, 0, 25)
	for i := 0; i < 25; i++ {
		streamed = append(streamed, testMessage("session-1", fmt.Sprintf("msg-%d", i), "streamed"))
	}
	if err := burstStore.AppendMessages(ctx, "session-1", streamed...); err != nil {
		t.Fatalf("AppendMessages(): %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if burstStore.SyncBatches() > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := burstStore.SyncBatches(); got != 1 {
		t.Fatalf("SyncBatches() = %d for one burst of 25 messages, want the burst flushed once", got)
	}
	messages, err := burstStore.Messages(ctx, "session-1")
	if err != nil {
		t.Fatalf("Messages(): %v", err)
	}
	if len(messages) != 25 {
		t.Fatalf("Messages() returned %d messages after the flush, want 25", len(messages))
	}
}

func TestDeleteRemovesTheSessionItsTranscriptAndItsIndex(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.Save(ctx, 2, testRecord("session-1"), testRecord("session-2")); err != nil {
		t.Fatalf("Save(): %v", err)
	}
	if err := store.AppendMessages(ctx, "session-1", testMessage("session-1", "msg-1", "delete me")); err != nil {
		t.Fatalf("AppendMessages(): %v", err)
	}
	path := filepath.Join(store.opts.TranscriptDir, transcriptFileName("session-1"))

	if err := store.Delete(ctx, "session-1"); err != nil {
		t.Fatalf("Delete(): %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("transcript of the deleted session is still there: %v", err)
	}
	sessions, err := store.Sessions(ctx)
	if err != nil {
		t.Fatalf("Sessions(): %v", err)
	}
	if len(sessions) != 1 || sessions[0].Session.ID != "session-2" {
		t.Fatalf("Sessions() = %+v, want the other session kept", sessions)
	}
	hits, err := store.Search(ctx, "delete", 0)
	if err != nil {
		t.Fatalf("Search(): %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("Search() found %d hits in a deleted session, want none", len(hits))
	}
	// A second delete of the same session stays harmless.
	if err := store.Delete(ctx, "session-1"); err != nil {
		t.Fatalf("second Delete(): %v", err)
	}
}

func TestConcurrentAppendsKeepEveryLineWhole(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.Save(ctx, 1, testRecord("session-1")); err != nil {
		t.Fatalf("Save(): %v", err)
	}

	const workers = 8
	const each = 10
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < each; i++ {
				id := fmt.Sprintf("msg-%d-%d", worker, i)
				if err := store.AppendMessages(ctx, "session-1", testMessage("session-1", id, fmt.Sprintf("message %s", id))); err != nil {
					errs <- err
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("AppendMessages(): %v", err)
	}

	messages, err := store.Messages(ctx, "session-1")
	if err != nil {
		t.Fatalf("Messages(): %v", err)
	}
	if len(messages) != workers*each {
		t.Fatalf("Messages() returned %d messages, want %d", len(messages), workers*each)
	}
	seen := map[string]bool{}
	for _, message := range messages {
		if seen[message.ID] {
			t.Fatalf("message %q was written twice", message.ID)
		}
		seen[message.ID] = true
		if message.Text != "message "+message.ID {
			t.Fatalf("message %q carries text %q, want its own text", message.ID, message.Text)
		}
	}
}

// TestConcurrentReadsRewritesAndDeletesDoNotCollide interleaves the operations
// a daemon runs on a busy data directory: a reader listing a transcript while
// another goroutine rewrites it and a third deletes another one. On Windows an
// open handle blocks a rename or a remove, so a missing lock shows up here as a
// sharing violation.
func TestConcurrentReadsRewritesAndDeletesDoNotCollide(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.Save(ctx, 3, testRecord("session-1"), testRecord("session-2")); err != nil {
		t.Fatalf("Save(): %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	report := func(err error) {
		select {
		case errs <- err:
		default:
		}
	}
	for reader := 0; reader < 4; reader++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				if _, err := store.Messages(ctx, "session-1"); err != nil {
					report(fmt.Errorf("Messages(session-1): %w", err))
					return
				}
				if _, err := store.Messages(ctx, "session-2"); err != nil {
					report(fmt.Errorf("Messages(session-2): %w", err))
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			messages := []client.SessionMessage{
				testMessage("session-1", fmt.Sprintf("msg-%d-a", i), "first"),
				testMessage("session-1", fmt.Sprintf("msg-%d-b", i), "second"),
			}
			if err := store.ReplaceMessages(ctx, "session-1", messages); err != nil {
				report(fmt.Errorf("ReplaceMessages(): %w", err))
				return
			}
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			if err := store.AppendMessages(ctx, "session-2", testMessage("session-2", fmt.Sprintf("msg-%d", i), "message")); err != nil {
				report(fmt.Errorf("AppendMessages(): %w", err))
				return
			}
			if err := store.Delete(ctx, "session-2"); err != nil {
				report(fmt.Errorf("Delete(): %w", err))
				return
			}
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("%v", err)
	}
}

func TestSearchFindsMessagesAndSessions(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	record := testRecord("session-1")
	record.Session.Title = "zebra migration plan"
	if err := store.Save(ctx, 1, record); err != nil {
		t.Fatalf("Save(): %v", err)
	}
	if err := store.AppendMessages(ctx,
		"session-1",
		testMessage("session-1", "msg-1", "the governor spilled the big evidence output"),
		testMessage("session-1", "msg-2", "nothing to see here"),
	); err != nil {
		t.Fatalf("AppendMessages(): %v", err)
	}

	hits, err := store.Search(ctx, "governor", 0)
	if err != nil {
		t.Fatalf("Search(): %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("Search() returned %d hits, want 1", len(hits))
	}
	if hits[0].SessionID != "session-1" || hits[0].MessageID != "msg-1" {
		t.Fatalf("hit = %+v, want msg-1 of session-1", hits[0])
	}
	if !strings.Contains(hits[0].Snippet, "governor") {
		t.Fatalf("snippet = %q, want it to hold the word that matched", hits[0].Snippet)
	}
	if hits[0].Author != "Ada" {
		t.Fatalf("hit author = %q, want Ada", hits[0].Author)
	}

	ids, err := store.SearchSessions(ctx, "zebra", 0)
	if err != nil {
		t.Fatalf("SearchSessions(): %v", err)
	}
	if len(ids) != 1 || ids[0] != "session-1" {
		t.Fatalf("SearchSessions() = %v, want session-1", ids)
	}

	if empty, err := store.Search(ctx, "   ", 0); err != nil {
		t.Fatalf("Search() of an empty query: %v", err)
	} else if len(empty) != 0 {
		t.Fatalf("Search() of an empty query returned %d hits, want none", len(empty))
	}
}

// TestSearchQuotesQueryOperators pins that what a user typed is searched for as
// text: the operators and the punctuation of the FTS5 query language must not
// turn into a syntax error.
func TestSearchQuotesQueryOperators(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.Save(ctx, 1, testRecord("session-1")); err != nil {
		t.Fatalf("Save(): %v", err)
	}
	if err := store.AppendMessages(ctx,
		"session-1",
		testMessage("session-1", "msg-1", "NOT a single quote \" was reported in the log"),
	); err != nil {
		t.Fatalf("AppendMessages(): %v", err)
	}

	for _, query := range []string{"NOT", `quote "`, "a OR b", "log*"} {
		if _, err := store.Search(ctx, query, 0); err != nil {
			t.Fatalf("Search(%q): %v", query, err)
		}
	}
	hits, err := store.Search(ctx, "reported", 0)
	if err != nil {
		t.Fatalf("Search(): %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("Search() returned %d hits, want 1", len(hits))
	}
}

func TestSearchHonoursTheLimit(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.Save(ctx, 1, testRecord("session-1")); err != nil {
		t.Fatalf("Save(): %v", err)
	}
	messages := make([]client.SessionMessage, 0, 10)
	for i := 0; i < 10; i++ {
		messages = append(messages, testMessage("session-1", fmt.Sprintf("msg-%d", i), "shared word here"))
	}
	if err := store.AppendMessages(ctx, "session-1", messages...); err != nil {
		t.Fatalf("AppendMessages(): %v", err)
	}
	hits, err := store.Search(ctx, "shared", 3)
	if err != nil {
		t.Fatalf("Search(): %v", err)
	}
	if len(hits) != 3 {
		t.Fatalf("Search() with a limit of 3 returned %d hits, want 3", len(hits))
	}
}

func TestCloseStopsTheStoreAndReleasesTheIndex(t *testing.T) {
	ctx := context.Background()
	store, dir := openTestStore(t)
	if err := store.Save(ctx, 1, testRecord("session-1")); err != nil {
		t.Fatalf("Save(): %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close(): %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("second Close(): %v", err)
	}
	if err := store.Save(ctx, 2, testRecord("session-2")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Save() after Close() = %v, want ErrClosed", err)
	}
	if err := store.AppendMessages(ctx, "session-1", testMessage("session-1", "msg-1", "late")); !errors.Is(err, ErrClosed) {
		t.Fatalf("AppendMessages() after Close() = %v, want ErrClosed", err)
	}
	if _, err := store.Sessions(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("Sessions() after Close() = %v, want ErrClosed", err)
	}
	// A store opened over the same directory after the first one closed has the
	// index to itself: close released the handle instead of leaving it pinned.
	reopened := reopenTestStore(t, dir, nil)
	if err := reopened.Save(ctx, 2, testRecord("session-2")); err != nil {
		t.Fatalf("Save() after reopening: %v", err)
	}
}
