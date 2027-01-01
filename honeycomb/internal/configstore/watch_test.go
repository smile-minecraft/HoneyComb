package configstore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func fastWatch() WatchOptions {
	return WatchOptions{Debounce: 30 * time.Millisecond, Poll: 5 * time.Millisecond}
}

func waitWatcherReady(t *testing.T, watcher *FileWatcher) {
	t.Helper()
	select {
	case <-watcher.waitReady():
	case <-time.After(3 * time.Second):
		t.Fatal("file watcher did not become ready")
	}
}

// atomicReplaceForTest writes temp and renames it over target, retrying brief
// Windows sharing/access errors when fsnotify or antivirus briefly holds target.
func atomicReplaceForTest(t *testing.T, temp, target string, data []byte) {
	t.Helper()
	if err := os.WriteFile(temp, data, 0o600); err != nil {
		t.Fatalf("write temp: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := os.Rename(temp, target)
		if err == nil {
			return
		}
		msg := strings.ToLower(err.Error())
		transient := errors.Is(err, os.ErrPermission) ||
			strings.Contains(msg, "access is denied") ||
			strings.Contains(msg, "being used by another process")
		if !transient || time.Now().After(deadline) {
			t.Fatalf("rename: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestFileWatcherWatchesTheParentDirectory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ConfigFileName)
	if err := os.WriteFile(path, []byte("first"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	watcher, err := NewFileWatcher(path, nil, fastWatch())
	if err != nil {
		t.Fatalf("NewFileWatcher: %v", err)
	}
	if watcher.Dir() != dir {
		t.Fatalf("watched directory = %q, want the parent directory %q", watcher.Dir(), dir)
	}
	if watcher.Digest() == "" {
		t.Fatal("the digest of the file as it is was not remembered")
	}
}

func TestFileWatcherDeliversAnAtomicReplace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ConfigFileName)
	if err := os.WriteFile(path, []byte("first"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	changes := make(chan FileChange, 4)
	watcher, err := NewFileWatcher(path, func(change FileChange) error {
		changes <- change
		return nil
	}, fastWatch())
	if err != nil {
		t.Fatalf("NewFileWatcher: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = watcher.Run(ctx) }()
	waitWatcherReady(t, watcher)

	// An editor saves by writing a temporary file and renaming it over the
	// config: the inode changes, and a watcher that held a handle to the old one
	// would never see anything again.
	temp := filepath.Join(dir, ConfigFileName+".tmp")
	atomicReplaceForTest(t, temp, path, []byte("second"))
	select {
	case change := <-changes:
		if string(change.Data) != "second" {
			t.Fatalf("change data = %q, want second", string(change.Data))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the atomic replace was never delivered")
	}

	// A second save after the rename proves the watch survived it.
	atomicReplaceForTest(t, temp, path, []byte("third"))
	select {
	case change := <-changes:
		if string(change.Data) != "third" {
			t.Fatalf("change data = %q, want third", string(change.Data))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the watcher stopped working after an atomic replace")
	}
}

// A save between the first read of the file and the watch being added has no
// notification left to wake it; the watcher reads once when it starts, so the
// change is delivered all the same.
func TestFileWatcherDeliversAChangeMadeBeforeTheWatchStarts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ConfigFileName)
	if err := os.WriteFile(path, []byte("first"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	changes := make(chan FileChange, 2)
	watcher, err := NewFileWatcher(path, func(change FileChange) error {
		changes <- change
		return nil
	}, fastWatch())
	if err != nil {
		t.Fatalf("NewFileWatcher: %v", err)
	}
	temp := filepath.Join(dir, ConfigFileName+".tmp")
	if err := os.WriteFile(temp, []byte("second"), 0o600); err != nil {
		t.Fatalf("write temp: %v", err)
	}
	if err := os.Rename(temp, path); err != nil {
		t.Fatalf("rename: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = watcher.Run(ctx) }()
	select {
	case change := <-changes:
		if string(change.Data) != "second" {
			t.Fatalf("change data = %q, want second", string(change.Data))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a change made before the watch started was never delivered")
	}
}

func TestFileWatcherCollapsesABurstIntoOneTrailingDelivery(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ConfigFileName)
	if err := os.WriteFile(path, []byte("start"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	var mu sync.Mutex
	var delivered []string
	watcher, err := NewFileWatcher(path, func(change FileChange) error {
		mu.Lock()
		delivered = append(delivered, string(change.Data))
		mu.Unlock()
		return nil
	}, WatchOptions{Debounce: 120 * time.Millisecond, Poll: 5 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewFileWatcher: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = watcher.Run(ctx) }()

	for i := 0; i < 4; i++ {
		if err := os.WriteFile(path, []byte("burst-"+string(rune('a'+i))), 0o600); err != nil {
			t.Fatalf("write burst %d: %v", i, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		count := len(delivered)
		mu.Unlock()
		if count > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(delivered) != 1 {
		t.Fatalf("delivered = %v, want one trailing delivery", delivered)
	}
	if delivered[0] != "burst-d" {
		t.Fatalf("delivered = %q, want the last write of the burst", delivered[0])
	}
}

func TestFileWatcherIgnoresASaveOfTheSameBytes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ConfigFileName)
	if err := os.WriteFile(path, []byte("same"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	delivered := make(chan FileChange, 4)
	watcher, err := NewFileWatcher(path, func(change FileChange) error {
		delivered <- change
		return nil
	}, fastWatch())
	if err != nil {
		t.Fatalf("NewFileWatcher: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = watcher.Run(ctx) }()

	// A touch moves the modification time without changing one byte. The
	// fingerprint changes, so the watcher looks again, and the SHA-256 is what
	// keeps it from reporting a reload that changes nothing.
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	select {
	case change := <-delivered:
		t.Fatalf("a save of the same bytes was delivered: %+v", change)
	case <-time.After(400 * time.Millisecond):
	}
}

func TestStoreWatchConfigFoldsInAHandEditedFile(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	events := make(chan int64, 4)
	cancelSub := store.Subscribe(func(event protocol.ConfigChangedEvent) { events <- event.Revision })
	defer cancelSub()
	watcher, err := store.WatchConfig(fastWatch())
	if err != nil {
		t.Fatalf("WatchConfig: %v", err)
	}
	ctx, ctxCancel := context.WithCancel(context.Background())
	defer ctxCancel()
	go func() { _ = watcher.Run(ctx) }()
	waitWatcherReady(t, watcher)

	raw, err := os.ReadFile(store.Path())
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var file persisted
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	file.Values["appearance"] = map[string]any{"theme": "light", "uiScale": 1.5, "fontSize": 16, "colors": map[string]any{}}
	edited, err := json.Marshal(file)
	if err != nil {
		t.Fatalf("encode config: %v", err)
	}
	temp := store.Path() + ".tmp"
	atomicReplaceForTest(t, temp, store.Path(), edited)
	select {
	case revision := <-events:
		if revision != 2 {
			t.Fatalf("event revision = %d, want 2", revision)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the hand edited config was never folded in")
	}
	if store.Settings().Appearance.Theme != "light" {
		t.Fatalf("theme = %q, want light", store.Settings().Appearance.Theme)
	}
}

func TestFileWatcherRunStopsWithItsContext(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ConfigFileName)
	if err := os.WriteFile(path, []byte("first"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	watcher, err := NewFileWatcher(path, nil, fastWatch())
	if err != nil {
		t.Fatalf("NewFileWatcher: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- watcher.Run(ctx) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Run did not stop when its context was cancelled")
	}
}
