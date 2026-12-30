package mergetrain

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// queueFileName is the file the queue is persisted in, inside the data
// directory the daemon hands to the train.
const queueFileName = "mergetrain.json"

// queueFileVersion is the schema version of the queue file. A file of another
// version is refused rather than misread: a merge train that guesses at a
// foreign queue could land the wrong commits.
const queueFileVersion = 1

// queueFileMode is the permission bits of the queue file: the owner reads and
// writes it, nobody else touches it.
const queueFileMode = 0o600

// queueDirMode is the permission bits of the data directory the queue file
// lives in.
const queueDirMode = 0o700

// Document is the whole persisted state of the train.
type Document struct {
	Version   int         `json:"version"`
	NextSeq   int         `json:"nextSeq"`
	Entries   []Entry     `json:"entries"`
	LastStep  *StepReport `json:"lastStep,omitempty"`
	UpdatedAt time.Time   `json:"updatedAt"`
}

// Store reads and writes the queue file. Every write goes to a temporary file
// created with mode 0600 and is renamed over the target, so a crash or a power
// loss leaves either the old queue or the new one, never half of each.
type Store struct {
	path string
}

// NewStore returns a store backed by <dataDir>/mergetrain.json.
func NewStore(dataDir string) *Store {
	return &Store{path: filepath.Join(dataDir, queueFileName)}
}

// Path returns the file the store reads and writes.
func (s *Store) Path() string { return s.path }

// Load returns the persisted document. A file that does not exist yet is an
// empty train, not an error: a daemon that never merged anything starts clean.
func (s *Store) Load() (Document, error) {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Document{Version: queueFileVersion, NextSeq: 1}, nil
		}
		return Document{}, fmt.Errorf("%w: read %s: %v", ErrStore, s.path, err)
	}
	var doc Document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return Document{}, fmt.Errorf("%w: parse %s: %v", ErrStore, s.path, err)
	}
	if doc.Version != queueFileVersion {
		return Document{}, fmt.Errorf("%w: %s has version %d, want %d", ErrStore, s.path, doc.Version, queueFileVersion)
	}
	entries := make([]Entry, 0, len(doc.Entries))
	for _, entry := range doc.Entries {
		// A record that could not be merged safely is dropped instead of ending
		// the whole boot: the rest of the queue keeps working.
		if !validEntry(entry) {
			continue
		}
		entries = append(entries, entry)
	}
	doc.Entries = entries
	if doc.NextSeq < 1 {
		doc.NextSeq = 1
	}
	for _, entry := range entries {
		if entry.Seq >= doc.NextSeq {
			doc.NextSeq = entry.Seq + 1
		}
	}
	return doc, nil
}

// validEntry reports whether a persisted record carries what the train needs to
// act on it: a repository, a pull request number and a known state.
func validEntry(entry Entry) bool {
	if entry.Number <= 0 || entry.Repo == "" {
		return false
	}
	switch entry.State {
	case StateQueued, StateMerged, StateRejected, StateCancelled:
		return true
	default:
		return false
	}
}

// Save atomically replaces the persisted document. The temporary file lives in
// the same directory as the target, so the rename never crosses a file system
// boundary.
func (s *Store) Save(doc Document) error {
	if s.path == "" {
		return fmt.Errorf("%w: the store has no path", ErrStore)
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, queueDirMode); err != nil {
		return fmt.Errorf("%w: create %s: %v", ErrStore, dir, err)
	}
	doc.Version = queueFileVersion
	payload, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: encode queue: %v", ErrStore, err)
	}
	payload = append(payload, '\n')
	file, err := os.CreateTemp(dir, ".mergetrain-*.tmp")
	if err != nil {
		return fmt.Errorf("%w: create temporary file in %s: %v", ErrStore, dir, err)
	}
	temp := file.Name()
	// os.CreateTemp already creates the file 0600; the chmod keeps that promise
	// if a umask or an earlier file said otherwise.
	if err := file.Chmod(queueFileMode); err != nil {
		_ = file.Close()
		_ = os.Remove(temp)
		return fmt.Errorf("%w: set mode of %s: %v", ErrStore, temp, err)
	}
	if _, err := file.Write(payload); err != nil {
		_ = file.Close()
		_ = os.Remove(temp)
		return fmt.Errorf("%w: write %s: %v", ErrStore, temp, err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(temp)
		return fmt.Errorf("%w: sync %s: %v", ErrStore, temp, err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("%w: close %s: %v", ErrStore, temp, err)
	}
	if err := os.Rename(temp, s.path); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("%w: rename %s to %s: %v", ErrStore, temp, s.path, err)
	}
	// Persisting the directory entry survives a power loss between the rename and
	// the next write. A directory that cannot be synced (the platform keeps no
	// handle) does not undo the rename that already succeeded.
	if handle, err := os.Open(dir); err == nil {
		_ = handle.Sync()
		_ = handle.Close()
	}
	return nil
}
