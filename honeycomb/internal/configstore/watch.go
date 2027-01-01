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

	"github.com/fsnotify/fsnotify"
)

// DefaultDebounce is the trailing edge a file change waits for before it is
// delivered: a burst of saves and atomic renames collapses into the last one.
const DefaultDebounce = 200 * time.Millisecond

// DefaultPoll is how often the watched directory is listed when the file
// notification watch of the platform is not available and the watcher falls
// back to polling. The watcher observes the directory entry of the file, not
// the file itself, so a save that replaces the file by an atomic rename keeps
// being watched either way.
const DefaultPoll = 50 * time.Millisecond

// WatchOptions configures one FileWatcher. A zero value uses DefaultDebounce
// and DefaultPoll.
type WatchOptions struct {
	// Debounce is the trailing edge delay.
	Debounce time.Duration
	// Poll is how often the parent directory is listed when the watcher runs on
	// its polling fallback.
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

// FileWatcher hot reloads one file by watching the directory that holds it
// with fsnotify.
//
// The watch is added to the parent directory, never to the file itself: an
// editor that saves by writing a temporary file and renaming it over the target
// replaces the inode, and a watch on the old inode would go silent after the
// first save. Only events of the watched file name are looked at, because the
// data directory beside it holds databases and sockets that change all the
// time. A change is delivered only after the trailing edge of Debounce passed
// without another change, and only when the SHA-256 of the contents differs
// from the one delivered before, so a touch, a duplicate event or a save that
// writes the same bytes is not a reload.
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
	ready       chan struct{}
	readyOnce   sync.Once
}

func (w *FileWatcher) markReady() {
	if w.ready == nil {
		return
	}
	w.readyOnce.Do(func() { close(w.ready) })
}

func (w *FileWatcher) waitReady() <-chan struct{} {
	return w.ready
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
		ready:    make(chan struct{}),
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
//
// The parent directory is watched with fsnotify, so a change wakes the watcher
// when it happens instead of being found by a list on a timer. A platform whose
// file notification watch cannot be opened for this directory falls back to
// listing it on the Poll interval; both paths deliver through the same step.
func (w *FileWatcher) Run(ctx context.Context) error {
	watcher, err := fsnotify.NewWatcher()
	if err == nil {
		if addErr := watcher.Add(w.dir); addErr == nil {
			defer watcher.Close()
			return w.runWatched(ctx, watcher)
		}
		_ = watcher.Close()
	}
	return w.runPolling(ctx)
}

// runPolling lists the parent directory on the Poll interval. It is the
// fallback of a platform without a usable file notification watch.
func (w *FileWatcher) runPolling(ctx context.Context) error {
	ticker := time.NewTicker(w.opts.Poll)
	defer ticker.Stop()
	w.markReady()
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

// runWatched runs the parent directory watch of fsnotify. An event about the
// watched file wakes the debounce timer; the file is read again when the timer
// fires, so the change delivered is the contents as they stand after the burst
// settled, and its SHA-256 decides whether it is one worth delivering.
func (w *FileWatcher) runWatched(ctx context.Context, watcher *fsnotify.Watcher) error {
	timer := time.NewTimer(time.Hour)
	stopTimer(timer)
	defer timer.Stop()
	check := func() error {
		change, due, err := w.step()
		if err != nil {
			return err
		}
		if !due {
			armTimer(timer, w.remaining())
			return nil
		}
		stopTimer(timer)
		if w.onChange != nil {
			return w.onChange(change)
		}
		return nil
	}
	// A file that changed between the first read and the watch being added
	// would otherwise have no notification left to wake it: look once now, so
	// the watch starts from the file as it stands.
	if err := check(); err != nil {
		w.markReady()
		return err
	}
	w.markReady()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case event, ok := <-watcher.Events:
			if !ok {
				// The watch closed while the caller still waits for changes.
				// Fall back to polling instead of going silent.
				return w.runPolling(ctx)
			}
			if !w.relevant(event) {
				continue
			}
			if err := check(); err != nil {
				return err
			}
		case _, ok := <-watcher.Errors:
			if !ok {
				return w.runPolling(ctx)
			}
			// A dropped notification may have hidden a change: read the file
			// again, which reconciles what the queue lost.
			if err := check(); err != nil {
				return err
			}
		case <-timer.C:
			if err := check(); err != nil {
				return err
			}
		}
	}
}

// relevant reports whether one notification is about the watched file. The watch
// is on the parent directory, so events of every other file in it are ignored.
func (w *FileWatcher) relevant(event fsnotify.Event) bool {
	if event.Name == "" {
		return false
	}
	name := filepath.Clean(event.Name)
	return name == w.path || filepath.Base(name) == w.name
}

// remaining is how long the debounce timer still has to wait: zero when no
// change is waiting for its trailing edge.
func (w *FileWatcher) remaining() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lastChange.IsZero() {
		return 0
	}
	if left := w.opts.Debounce - time.Since(w.lastChange); left > 0 {
		return left
	}
	return time.Millisecond
}

// stopTimer stops timer and drops a tick that is already pending.
func stopTimer(timer *time.Timer) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
}

// armTimer stops timer and starts it again for wait, if there is anything to
// wait for.
func armTimer(timer *time.Timer, wait time.Duration) {
	if wait <= 0 {
		stopTimer(timer)
		return
	}
	stopTimer(timer)
	timer.Reset(wait)
}

// step lists the parent directory once and reports the change that is due. A
// change is due only after no further change was seen for Debounce, which is the
// trailing edge that collapses a burst of saves into the last one. Both the
// fsnotify watch and the polling fallback call it, so the debounce and the
// SHA-256 dedupe are the same on either path.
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
