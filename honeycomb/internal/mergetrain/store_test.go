package mergetrain

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestStoreRoundTripsTheQueue(t *testing.T) {
	dataDir := t.TempDir()
	store := NewStore(dataDir)
	if want := filepath.Join(dataDir, queueFileName); store.Path() != want {
		t.Fatalf("Path = %q, want %q", store.Path(), want)
	}

	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	doc := Document{
		Version:   queueFileVersion,
		NextSeq:   3,
		UpdatedAt: now,
		Entries: []Entry{
			{Number: 1, Repo: "honeycomb/test", ExpectedHeadSHA: "abc1234", BaseBranch: "main", Seq: 1, State: StateQueued, EnqueuedAt: now, UpdatedAt: now},
			{Number: 2, Repo: "honeycomb/test", ExpectedHeadSHA: "def5678", BaseBranch: "main", Seq: 2, State: StateMerged, EnqueuedAt: now, UpdatedAt: now, MergeCommit: "0123456789abcdef0123456789abcdef01234567"},
		},
		LastStep: &StepReport{StartedAt: now, FinishedAt: now, Pending: 1},
	}
	if err := store.Save(doc); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Version != queueFileVersion {
		t.Errorf("version = %d, want %d", loaded.Version, queueFileVersion)
	}
	if len(loaded.Entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(loaded.Entries))
	}
	if loaded.Entries[1].State != StateMerged || loaded.Entries[1].MergeCommit != "0123456789abcdef0123456789abcdef01234567" {
		t.Errorf("entry = %+v, want the merged entry back as it was written", loaded.Entries[1])
	}
	if loaded.LastStep == nil || loaded.LastStep.Pending != 1 {
		t.Errorf("last step = %+v, want the last step report back", loaded.LastStep)
	}
	if loaded.NextSeq != 3 {
		t.Errorf("nextSeq = %d, want 3", loaded.NextSeq)
	}
}

func TestStoreCreatesTheFileOwnerOnly(t *testing.T) {
	dataDir := t.TempDir()
	store := NewStore(dataDir)
	if err := store.Save(Document{Version: queueFileVersion, NextSeq: 1}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, err := os.Stat(store.Path())
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("mode = %o, want 600", perm)
		}
	}
	// The temporary files the store writes through must not be left behind.
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, entry := range entries {
		if entry.Name() != queueFileName {
			t.Errorf("unexpected file %q in the data directory", entry.Name())
		}
	}
}

func TestStoreTreatsAMissingFileAsAnEmptyQueue(t *testing.T) {
	store := NewStore(t.TempDir())
	doc, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(doc.Entries) != 0 {
		t.Errorf("entries = %v, want none", doc.Entries)
	}
	if doc.NextSeq != 1 {
		t.Errorf("nextSeq = %d, want 1", doc.NextSeq)
	}
}

func TestStoreRefusesAForeignVersion(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := os.WriteFile(store.Path(), []byte("{\"version\": 99, \"entries\": []}\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := store.Load(); !errors.Is(err, ErrStore) {
		t.Fatalf("Load = %v, want an ErrStore", err)
	}
}

func TestStoreDropsRecordsItCannotActOn(t *testing.T) {
	store := NewStore(t.TempDir())
	raw := `{"version":1,"nextSeq":5,"entries":[` +
		`{"number":1,"repo":"honeycomb/test","state":"queued","seq":1},` +
		`{"number":0,"repo":"honeycomb/test","state":"queued","seq":2},` +
		`{"number":3,"repo":"","state":"queued","seq":3},` +
		`{"number":4,"repo":"honeycomb/test","state":"nonsense","seq":4}]}`
	if err := os.WriteFile(store.Path(), []byte(raw), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	doc, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(doc.Entries) != 1 {
		t.Fatalf("entries = %+v, want only the record the train can act on", doc.Entries)
	}
	if doc.Entries[0].Number != 1 {
		t.Errorf("kept entry = %+v, want pull request #1", doc.Entries[0])
	}
}

func TestStoreBumpsNextSeqPastTheEntriesItLoads(t *testing.T) {
	store := NewStore(t.TempDir())
	raw := `{"version":1,"nextSeq":1,"entries":[{"number":1,"repo":"honeycomb/test","state":"queued","seq":7}]}`
	if err := os.WriteFile(store.Path(), []byte(raw), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	doc, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if doc.NextSeq != 8 {
		t.Errorf("nextSeq = %d, want 8 so a new entry cannot reuse seq 7", doc.NextSeq)
	}
}
