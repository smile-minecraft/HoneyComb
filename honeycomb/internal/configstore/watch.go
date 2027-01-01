package configstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// DefaultDebounce is the trailing edge a file change waits for before it is
// delivered: a burst of saves and atomic renames collapses into the last one.
const DefaultDebounce = 200 * time.Millisecond

// DefaultPoll is how often the watched directory is listed. The watcher observes
// the directory entry of the file, not the file itself, so a save that replaces
// the file by an atomic rename keeps being watched.
const DefaultPoll = 50 * time.Millisecond

// WatchOptions configures one FileWatcher. A zero value uses DefaultDebounce
// and DefaultPoll.
type WatchOptions struct {
	// Debounce is the trailing edge delay.
	Debounce time.Duration
	// Poll is how often the parent directory is listed.
	Poll time.Duration
}

// WithDefaults fills in the defaults of one WatchOptions.
func (o WatchOptions) WithDefaults() WatchOptions {
	if o.Debounce <= 0 {
		o.Debounce = DefaultDebounce
	}
	if o.Poll <= 0 {
		o.Poll = DefaultPoll
	}
	return o
}

// FileChange is one change the watcher delivered: the contents of the file and
// the SHA-256 that tells it apart from the one delivered before.
type FileChange struct {
	// Path is the watched file.
	Path string
	// Digest is the SHA-256 of the new contents.
	Digest string
	// Data is the new contents.
	Data []byte
	// ObservedAt is when the change was observed.
	ObservedAt time.Time
}

// FileWatcher hot reloads one file by watching the directory that holds it.
//
// It never holds a handle to the file itself: every scan lists the parent
// directory and looks the name up, so an editor that saves by writing a
// temporary file and renaming it over the target replaces the inode without
// breaking the watch. A change is delivered only after the trailing edge of
// Debounce passed without another change, and only when the SHA-256 of the
// contents differs from the one delivered before, so a touch, a duplicate event
// or a save that writes the same bytes is not a reload.
type FileWatcher struct {
	path     string
	dir      string
	name     string
	opts     WatchOptions
	onChange func(FileChange) error

	mu          sync.Mutex
	digest      string
	fingerprint string
	lastChange  time.Time
}

// NewFileWatcher builds a watcher for one file. The digest of the file as it is
// now is remembered, so starting a watcher never delivers the contents the
// caller already loaded.
func NewFileWatcher(path string, onChange func(FileChange) error, opts WatchOptions) (*FileWatcher, error) {
	if path == "" {
		return nil, errors.New("configstore: a watched path is required")
	}
	clean := filepath.Clean(path)
	watcher := &FileWatcher{
		path:     clean,
		dir:      filepath.Dir(clean),
		name:     filepath.Base(clean),
		opts:     opts.WithDefaults(),
		onChange: onChange,
	}
	fingerprint, digest, _, err := watcher.observe()
	if err != nil {
		return nil, err
	}
	watcher.fingerprint = fingerprint
	watcher.digest = digest
	return watcher, nil
}

// Path reports the file this watcher watches.
func (w *FileWatcher) Path() string { return w.path }

// Dir reports the directory this watcher lists: the parent directory of the
// watched file, never the file itself.
func (w *FileWatcher) Dir() string { return w.dir }

// Digest reports the SHA-256 of the contents this watcher last delivered.
func (w *FileWatcher) Digest() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.digest
}

// Run watches the parent directory until ctx is done. It returns ctx.Err() when
// the context ends, so a caller closing its daemon can tell a stop from a
// failure.
func (w *FileWatcher) Run(ctx context.Context) error {
	ticker := time.NewTicker(w.opts.Poll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			change, due, err := w.step()
			if err != nil {
				return err
			}
			if !due {
				continue
			}
			if w.onChange != nil {
				if err := w.onChange(change); err != nil {
					return err
				}
			}
		}
	}
}

// step lists the parent directory once and reports the change that is due. A
// change is due only after no further change was seen for Debounce, which is the
// trailing edge that collapses a burst of saves into the last one.
func (w *FileWatcher) step() (FileChange, bool, error) {
	fingerprint, digest, data, err := w.observe()
	if err != nil {
		return FileChange{}, false, err
	}
	now := time.Now()
	w.mu.Lock()
	if fingerprint != w.fingerprint {
		w.fingerprint = fingerprint
		w.lastChange = now
		w.mu.Unlock()
		return FileChange{}, false, nil
	}
	if w.lastChange.IsZero() || now.Sub(w.lastChange) < w.opts.Debounce {
		w.mu.Unlock()
		return FileChange{}, false, nil
	}
	if digest == "" || digest == w.digest {
		w.lastChange = time.Time{}
		w.mu.Unlock()
		return FileChange{}, false, nil
	}
	w.digest = digest
	w.lastChange = time.Time{}
	w.mu.Unlock()
	return FileChange{Path: w.path, Digest: digest, Data: data, ObservedAt: now}, true, nil
}

// observe lists the parent directory and reports the fingerprint of the watched
// entry together with the SHA-256 of its contents. A file that is gone is a
// valid observation - an atomic save removes it for a moment - and reports a
// fingerprint of its own instead of an error.
func (w *FileWatcher) observe() (string, string, []byte, error) {
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "missing", "", nil, nil
		}
		return "", "", nil, fmt.Errorf("configstore: listing %s: %w", w.dir, err)
	}
	for _, entry := range entries {
		if entry.Name() != w.name {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "missing", "", nil, nil
			}
			return "", "", nil, fmt.Errorf("configstore: inspecting %s: %w", w.path, err)
		}
		data, err := os.ReadFile(w.path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "missing", "", nil, nil
			}
			return "", "", nil, fmt.Errorf("configstore: reading %s: %w", w.path, err)
		}
		sum := sha256.Sum256(data)
		fingerprint := fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
		return fingerprint, hex.EncodeToString(sum[:]), data, nil
	}
	return "missing", "", nil, nil
}

// WatchConfig wires the watcher of the store's own config file to the store: a
// change is folded in as its own revision whose origin is the local studio, and
// every subscriber of the store is told about it.
func (s *Store) WatchConfig(opts WatchOptions) (*FileWatcher, error) {
	return NewFileWatcher(s.path, func(change FileChange) error {
		_, _, err := s.ApplyFileChange(change.Data)
		return err
	}, opts)
}
