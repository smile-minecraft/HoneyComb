package secretstore

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

type fakeKeyring struct {
	mu         sync.Mutex
	values     map[string]string
	getErr     error
	setErr     error
	deleteErr  error
	blockGet   <-chan struct{}
	getStarted chan<- struct{}
	blockSet   <-chan struct{}
	setStarted chan<- struct{}
}

func newFakeKeyring() *fakeKeyring {
	return &fakeKeyring{values: map[string]string{}}
}

func (f *fakeKeyring) key(service, user string) string {
	return service + "\x00" + user
}

func (f *fakeKeyring) Get(service, user string) (string, error) {
	if f.blockGet != nil {
		if f.getStarted != nil {
			select {
			case f.getStarted <- struct{}{}:
			default:
			}
		}
		<-f.blockGet
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return "", f.getErr
	}
	value, ok := f.values[f.key(service, user)]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return value, nil
}

func (f *fakeKeyring) Set(service, user, secret string) error {
	if f.blockSet != nil {
		if f.setStarted != nil {
			select {
			case f.setStarted <- struct{}{}:
			default:
			}
		}
		<-f.blockSet
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.setErr != nil {
		return f.setErr
	}
	f.values[f.key(service, user)] = secret
	return nil
}

func (f *fakeKeyring) Delete(service, user string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleteErr != nil {
		return f.deleteErr
	}
	delete(f.values, f.key(service, user))
	return nil
}

func (f *fakeKeyring) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.values)
}

func (f *fakeKeyring) removeAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.values = map[string]string{}
}

func openTestStore(t *testing.T, dir string, kr Keyring, timeout time.Duration) *Store {
	t.Helper()
	store, err := Open(dir, Options{Keyring: kr, KeyringTimeout: timeout})
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	return store
}

func TestStoreEncryptsEntriesWithBoundAssociatedData(t *testing.T) {
	dir := t.TempDir()
	kr := newFakeKeyring()
	store := openTestStore(t, dir, kr, time.Second)
	if status := store.Status(); !status.Ready || status.State != StateReady || status.Backend != BackendKeychain || status.Fallback {
		t.Fatalf("fresh status = %+v, want ready keychain without fallback", status)
	}
	const secret = "not-a-real-secret-value-123456"
	if err := store.Set("plan/a", secret); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if err := store.Set("plan/b", "second-value"); err != nil {
		t.Fatalf("Set() second error = %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatalf("ReadFile(credentials.enc) error = %v", err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatal("credentials.enc contains the plaintext secret")
	}
	info, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatalf("Stat(credentials.enc) error = %v", err)
	}
	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o600 {
		t.Errorf("credentials.enc mode = %o, want 600", perm)
	}
	payload, err := readFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatalf("readFile() error = %v", err)
	}
	firstNonce := payload.Entries["plan/a"].Nonce
	if err := store.Set("plan/a", secret); err != nil {
		t.Fatalf("Set() rewrite error = %v", err)
	}
	payload, err = readFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatalf("readFile() second error = %v", err)
	}
	if payload.Entries["plan/a"].Nonce == firstNonce {
		t.Fatal("rewriting the same secret reused the AES-GCM nonce")
	}
	// Moving a ciphertext to another id must fail because the id is AAD.
	payload.Entries["plan/b"] = payload.Entries["plan/a"]
	raw, err = jsonMarshalPayload(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, FileName), raw, 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	reopened := openTestStore(t, dir, kr, time.Second)
	if _, err := reopened.Get("plan/b"); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Get(plan/b) after moving ciphertext error = %v, want ErrCorrupt", err)
	}
}

func TestStoreDeletesSecret(t *testing.T) {
	dir := t.TempDir()
	store := openTestStore(t, dir, newFakeKeyring(), time.Second)
	if err := store.Set("plan/a", "secret-a"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if err := store.Set("plan/b", "secret-b"); err != nil {
		t.Fatalf("Set() second error = %v", err)
	}
	if err := store.Delete("plan/a"); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, err := store.Get("plan/a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get(deleted) error = %v, want ErrNotFound", err)
	}
	if got, err := store.Get("plan/b"); err != nil || got != "secret-b" {
		t.Fatalf("Get(plan/b) = %q, %v, want secret-b", got, err)
	}
	ids, err := store.IDs()
	if err != nil {
		t.Fatalf("IDs() error = %v", err)
	}
	if len(ids) != 1 || ids[0] != "plan/b" {
		t.Fatalf("IDs() = %v, want [plan/b]", ids)
	}
}

func TestStoreFallsBackToKeyFileAndCleansUpStaleKeyFile(t *testing.T) {
	dir := t.TempDir()
	kr := newFakeKeyring()
	kr.getErr = errors.New("keyring unavailable")
	kr.setErr = errors.New("keyring unavailable")
	store := openTestStore(t, dir, kr, time.Second)
	if err := store.Set("plan/a", "fallback-secret"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	status := store.Status()
	if !status.Ready || status.Backend != BackendKeyFile || !status.Fallback {
		t.Fatalf("fallback status = %+v, want ready key_file with fallback", status)
	}
	info, err := os.Stat(filepath.Join(dir, KeyFileName))
	if err != nil {
		t.Fatalf("Stat(credentials.key) error = %v", err)
	}
	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o600 {
		t.Errorf("credentials.key mode = %o, want 600", perm)
	}
	reloaded := openTestStore(t, dir, kr, time.Second)
	if got, err := reloaded.Get("plan/a"); err != nil || got != "fallback-secret" {
		t.Fatalf("Get() with fallback key = %q, %v", got, err)
	}

	// Once the keyring is healthy the fallback key moves there and the stale
	// key file is removed.
	kr.mu.Lock()
	kr.getErr = nil
	kr.setErr = nil
	kr.mu.Unlock()
	migrated := openTestStore(t, dir, kr, time.Second)
	status = migrated.Status()
	if !status.Ready || status.Backend != BackendKeychain || status.Fallback {
		t.Fatalf("migrated status = %+v, want ready keychain", status)
	}
	if _, err := os.Stat(filepath.Join(dir, KeyFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat(credentials.key) after migration error = %v, want ErrNotExist", err)
	}
	if got, err := migrated.Get("plan/a"); err != nil || got != "fallback-secret" {
		t.Fatalf("Get() after migration = %q, %v", got, err)
	}
	if kr.count() != 1 {
		t.Fatalf("keyring entries = %d, want 1", kr.count())
	}
}

func TestStoreRemovesStaleKeyFileWhenKeyringKeyDecrypts(t *testing.T) {
	dir := t.TempDir()
	kr := newFakeKeyring()
	store := openTestStore(t, dir, kr, time.Second)
	if err := store.Set("plan/a", "keychain-secret"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, KeyFileName), []byte("stale-fallback-material"), 0o600); err != nil {
		t.Fatalf("WriteFile(credentials.key) error = %v", err)
	}
	reloaded := openTestStore(t, dir, kr, time.Second)
	if status := reloaded.Status(); !status.Ready || status.Backend != BackendKeychain || status.Fallback {
		t.Fatalf("status = %+v, want ready keychain", status)
	}
	if _, err := os.Stat(filepath.Join(dir, KeyFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat(credentials.key) error = %v, want ErrNotExist", err)
	}
	if got, err := reloaded.Get("plan/a"); err != nil || got != "keychain-secret" {
		t.Fatalf("Get() = %q, %v", got, err)
	}
}

func TestStoreKeyringTimeoutFallsBackWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	block := make(chan struct{})
	started := make(chan struct{}, 1)
	kr := newFakeKeyring()
	kr.blockGet = block
	kr.getStarted = started
	start := time.Now()
	store, err := Open(dir, Options{Keyring: kr, KeyringTimeout: 40 * time.Millisecond})
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	err = store.Set("plan/a", "timeout-secret")
	elapsed := time.Since(start)
	close(block)
	if err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("the first secret took %s, want a bounded keyring timeout", elapsed)
	}
	select {
	case <-started:
	default:
		t.Fatal("keyring Get was never attempted")
	}
	status := store.Status()
	if !status.Ready || status.Backend != BackendKeyFile || !status.Fallback {
		t.Fatalf("status after get timeout = %+v, want ready key_file fallback", status)
	}
	if got, err := store.Get("plan/a"); err != nil || got != "timeout-secret" {
		t.Fatalf("Get() = %q, %v", got, err)
	}

	// A hanging Set must also fall back to the key file within the timeout.
	dir2 := t.TempDir()
	blockSet := make(chan struct{})
	setStarted := make(chan struct{}, 1)
	kr2 := newFakeKeyring()
	kr2.blockSet = blockSet
	kr2.setStarted = setStarted
	start = time.Now()
	store2, err := Open(dir2, Options{Keyring: kr2, KeyringTimeout: 40 * time.Millisecond})
	if err != nil {
		t.Fatalf("Open(second) error = %v", err)
	}
	err = store2.Set("plan/a", "timeout-secret")
	elapsed = time.Since(start)
	close(blockSet)
	if err != nil {
		t.Fatalf("Set(second) error = %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("the first secret took %s, want a bounded keyring set timeout", elapsed)
	}
	select {
	case <-setStarted:
	default:
		t.Fatal("keyring Set was never attempted")
	}
	if status := store2.Status(); !status.Ready || status.Backend != BackendKeyFile || !status.Fallback {
		t.Fatalf("status after set timeout = %+v, want ready key_file fallback", status)
	}
}

func TestStoreCountsKeyringCallsThatOutlivedTheirTimeout(t *testing.T) {
	dir := t.TempDir()
	block := make(chan struct{})
	started := make(chan struct{}, 1)
	kr := newFakeKeyring()
	kr.blockGet = block
	kr.getStarted = started
	store, err := Open(dir, Options{Keyring: kr, KeyringTimeout: 40 * time.Millisecond})
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if got := store.Status().PendingKeyringOps; got != 0 {
		t.Fatalf("a store that has not reached the keyring reports %d pending calls", got)
	}
	if err := store.Set("plan/a", "pending-secret"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	select {
	case <-started:
	default:
		t.Fatal("keyring Get was never attempted")
	}
	status := store.Status()
	if status.PendingKeyringOps != 1 {
		t.Fatalf("pending keyring calls = %d, want the one left behind by the timeout", status.PendingKeyringOps)
	}
	if !status.Ready || status.Backend != BackendKeyFile {
		t.Fatalf("status after a get timeout = %+v, want a ready key_file fallback that reports the count", status)
	}
	close(block)
	waitPendingKeyringOps(t, store, 0)

	// A keyring Set that hangs is counted the same way.
	blockSet := make(chan struct{})
	setStarted := make(chan struct{}, 1)
	kr2 := newFakeKeyring()
	kr2.blockSet = blockSet
	kr2.setStarted = setStarted
	store2, err := Open(t.TempDir(), Options{Keyring: kr2, KeyringTimeout: 40 * time.Millisecond})
	if err != nil {
		t.Fatalf("Open(second) error = %v", err)
	}
	if err := store2.Set("plan/b", "pending-secret"); err != nil {
		t.Fatalf("Set(second) error = %v", err)
	}
	select {
	case <-setStarted:
	default:
		t.Fatal("keyring Set was never attempted")
	}
	if got := store2.Status().PendingKeyringOps; got != 1 {
		t.Fatalf("pending keyring calls = %d, want the one left behind by the set timeout", got)
	}
	close(blockSet)
	waitPendingKeyringOps(t, store2, 0)
}

// waitPendingKeyringOps waits for the counted keyring goroutines to come back.
func waitPendingKeyringOps(t *testing.T, store *Store, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		got := store.Status().PendingKeyringOps
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("pending keyring calls = %d, want %d once the keyring answered", got, want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestStoreMissingKeyPreservesFileAndRecoversOnExplicitReset(t *testing.T) {
	dir := t.TempDir()
	kr := newFakeKeyring()
	store := openTestStore(t, dir, kr, time.Second)
	if err := store.Set("plan/a", "lost-secret"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	before, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatalf("ReadFile(credentials.enc) error = %v", err)
	}
	kr.removeAll()

	reopened := openTestStore(t, dir, kr, time.Second)
	status := reopened.Status()
	if status.Ready || status.State != StateKeyMissing || !status.NeedsReentry {
		t.Fatalf("status = %+v, want key_missing needing re-entry", status)
	}
	if _, err := reopened.Get("plan/a"); !errors.Is(err, ErrKeyMissing) {
		t.Fatalf("Get() with missing key error = %v, want ErrKeyMissing", err)
	}
	if err := reopened.Set("plan/a", "overwrite"); !errors.Is(err, ErrKeyMissing) {
		t.Fatalf("Set() with missing key error = %v, want ErrKeyMissing", err)
	}
	after, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatalf("ReadFile(credentials.enc) second error = %v", err)
	}
	if string(before) != string(after) {
		t.Fatal("missing master key must not overwrite the encrypted file")
	}
	if _, err := os.Stat(filepath.Join(dir, KeyFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing key created a fallback key file: %v", err)
	}
	if kr.count() != 0 {
		t.Fatalf("missing key created a new keyring entry: count = %d", kr.count())
	}

	if fresh, err := reopened.Recover(); err != nil || !fresh {
		t.Fatalf("Recover() error = %v", err)
	}
	if status := reopened.Status(); !status.Ready || status.State != StateReady {
		t.Fatalf("status after Recover = %+v, want ready", status)
	}
	archived, err := os.ReadFile(filepath.Join(dir, FileName+".lost"))
	if err != nil {
		t.Fatalf("ReadFile(archived) error = %v", err)
	}
	if string(archived) != string(before) {
		t.Fatal("Recover() did not preserve the original encrypted file")
	}
	if _, err := reopened.Get("plan/a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get() after Recover error = %v, want ErrNotFound", err)
	}
	if err := reopened.Set("plan/a", "reentered-secret"); err != nil {
		t.Fatalf("Set() after Recover error = %v", err)
	}
	if got, err := reopened.Get("plan/a"); err != nil || got != "reentered-secret" {
		t.Fatalf("Get() after Recover = %q, %v", got, err)
	}
}

func TestStoreCorruptFileIsPreservedAndReported(t *testing.T) {
	dir := t.TempDir()
	kr := newFakeKeyring()
	store := openTestStore(t, dir, kr, time.Second)
	if err := store.Set("plan/a", "tamper-me"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	path := filepath.Join(dir, FileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	payload, err := readFile(path)
	if err != nil {
		t.Fatalf("readFile() error = %v", err)
	}
	item := payload.Entries["plan/a"]
	if strings.HasSuffix(item.Ciphertext, "A") {
		item.Ciphertext = strings.TrimSuffix(item.Ciphertext, "A") + "B"
	} else {
		item.Ciphertext = strings.TrimSuffix(item.Ciphertext, "B") + "A"
	}
	payload.Entries["plan/a"] = item
	tampered, err := jsonMarshalPayload(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	if string(tampered) == string(raw) {
		t.Fatal("tampering did not change the credential file")
	}
	if err := os.WriteFile(path, tampered, 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	reopened := openTestStore(t, dir, kr, time.Second)
	status := reopened.Status()
	if status.Ready || status.State != StateCorrupt || !status.NeedsReentry {
		t.Fatalf("status = %+v, want corrupt needing re-entry", status)
	}
	if _, err := reopened.Get("plan/a"); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Get() error = %v, want ErrCorrupt", err)
	}
	if err := reopened.Set("plan/a", "new"); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Set() error = %v, want ErrCorrupt", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() second error = %v", err)
	}
	if string(after) != string(tampered) {
		t.Fatal("corrupt file was overwritten without Recover()")
	}
}

func TestStoreCorruptJSONReportsCorrupt(t *testing.T) {
	dir := t.TempDir()
	kr := newFakeKeyring()
	store := openTestStore(t, dir, kr, time.Second)
	if err := store.Set("plan/a", "value"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	reopened := openTestStore(t, dir, kr, time.Second)
	if status := reopened.Status(); status.Ready || status.State != StateCorrupt || !status.NeedsReentry {
		t.Fatalf("status = %+v, want corrupt", status)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if string(raw) != "{not-json" {
		t.Fatal("corrupt JSON file was modified")
	}
}

func TestStoreAccountsAreScopedPerDataDir(t *testing.T) {
	kr := newFakeKeyring()
	dirA := t.TempDir()
	dirB := t.TempDir()
	storeA := openTestStore(t, dirA, kr, time.Second)
	storeB := openTestStore(t, dirB, kr, time.Second)
	if err := storeA.Set("plan/a", "secret-a"); err != nil {
		t.Fatalf("storeA.Set() error = %v", err)
	}
	if err := storeB.Set("plan/a", "secret-b"); err != nil {
		t.Fatalf("storeB.Set() error = %v", err)
	}
	if kr.count() != 2 {
		t.Fatalf("keyring entries = %d, want 2 accounts for 2 data dirs", kr.count())
	}
	reopenedA := openTestStore(t, dirA, kr, time.Second)
	reopenedB := openTestStore(t, dirB, kr, time.Second)
	if got, err := reopenedA.Get("plan/a"); err != nil || got != "secret-a" {
		t.Fatalf("reopenedA.Get() = %q, %v", got, err)
	}
	if got, err := reopenedB.Get("plan/a"); err != nil || got != "secret-b" {
		t.Fatalf("reopenedB.Get() = %q, %v", got, err)
	}
}

// openTestStoreOptions opens a store with explicit options for retry tests.
func openTestStoreOptions(t *testing.T, dir string, opts Options) *Store {
	t.Helper()
	store, err := Open(dir, opts)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	return store
}

func TestStoreCanonicalizesSymlinkedDataDirForMasterKeyAccount(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.MkdirAll(realDir, 0o750); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	linkDir := filepath.Join(base, "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatalf("Symlink() error = %v", err)
	}
	kr := newFakeKeyring()
	store := openTestStore(t, linkDir, kr, time.Second)
	if err := store.Set("plan/a", "linked-secret"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if kr.count() != 1 {
		t.Fatalf("keyring entries = %d, want 1", kr.count())
	}
	reopened := openTestStore(t, realDir, kr, time.Second)
	if got, err := reopened.Get("plan/a"); err != nil || got != "linked-secret" {
		t.Fatalf("Get() through real path = %q, %v, want linked-secret", got, err)
	}
	if kr.count() != 1 {
		t.Fatalf("keyring entries through real path = %d, want the symlinked account", kr.count())
	}

	// A directory that does not exist yet below the symlink resolves to the
	// same account as the real path once it is created.
	missingReal := filepath.Join(realDir, "nested", "data")
	created := openTestStore(t, filepath.Join(linkDir, "nested", "data"), kr, time.Second)
	if err := created.Set("plan/b", "nested-secret"); err != nil {
		t.Fatalf("Set(nested) error = %v", err)
	}
	viaReal := openTestStore(t, missingReal, kr, time.Second)
	if got, err := viaReal.Get("plan/b"); err != nil || got != "nested-secret" {
		t.Fatalf("Get(nested) through real path = %q, %v, want nested-secret", got, err)
	}
	if kr.count() != 2 {
		t.Fatalf("keyring entries = %d, want 2 data dir accounts", kr.count())
	}
}

func TestStoreRefreshThrottlesAndRecoversKeyMissing(t *testing.T) {
	dir := t.TempDir()
	kr := newFakeKeyring()
	seeded := openTestStore(t, dir, kr, time.Second)
	if err := seeded.Set("plan/a", "kept-secret"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	before, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatalf("ReadFile(credentials.enc) error = %v", err)
	}
	kr.mu.Lock()
	kr.getErr = errors.New("keyring locked")
	kr.mu.Unlock()

	store := openTestStoreOptions(t, dir, Options{Keyring: kr, KeyringTimeout: time.Second, RetryInterval: time.Hour})
	if status := store.Status(); status.Ready || status.State != StateKeyMissing {
		t.Fatalf("status = %+v, want key_missing", status)
	}
	kr.mu.Lock()
	kr.getErr = nil
	kr.mu.Unlock()

	if store.Refresh() {
		t.Fatal("Refresh() within the retry interval succeeded, want throttled failure")
	}
	store.mu.Lock()
	store.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	store.mu.Unlock()
	if !store.Refresh() {
		t.Fatal("Refresh() after the retry interval = false, want true")
	}
	if status := store.Status(); !status.Ready || status.Backend != BackendKeychain {
		t.Fatalf("status after refresh = %+v, want ready keychain", status)
	}
	if got, err := store.Get("plan/a"); err != nil || got != "kept-secret" {
		t.Fatalf("Get() after refresh = %q, %v, want kept-secret", got, err)
	}
	after, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatalf("ReadFile(credentials.enc) second error = %v", err)
	}
	if string(before) != string(after) {
		t.Fatal("refresh rewrote the encrypted credential file")
	}
	if _, err := os.Stat(filepath.Join(dir, FileName+".lost")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat(credentials.enc.lost) error = %v, want ErrNotExist", err)
	}
}

func TestStoreGetRetriesKeyMissingAfterRetryInterval(t *testing.T) {
	dir := t.TempDir()
	kr := newFakeKeyring()
	seeded := openTestStore(t, dir, kr, time.Second)
	if err := seeded.Set("plan/a", "demanded-secret"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	kr.mu.Lock()
	kr.getErr = errors.New("keyring locked")
	kr.mu.Unlock()
	store := openTestStoreOptions(t, dir, Options{Keyring: kr, KeyringTimeout: time.Second, RetryInterval: time.Hour})
	kr.mu.Lock()
	kr.getErr = nil
	kr.mu.Unlock()
	if _, err := store.Get("plan/a"); !errors.Is(err, ErrKeyMissing) {
		t.Fatalf("Get() within retry interval error = %v, want ErrKeyMissing", err)
	}
	store.mu.Lock()
	store.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	store.mu.Unlock()
	if got, err := store.Get("plan/a"); err != nil || got != "demanded-secret" {
		t.Fatalf("Get() after retry interval = %q, %v, want demanded-secret", got, err)
	}
}

func TestStoreRecoverReloadsBeforeReplacing(t *testing.T) {
	dir := t.TempDir()
	kr := newFakeKeyring()
	seeded := openTestStore(t, dir, kr, time.Second)
	if err := seeded.Set("plan/a", "keep-me"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	before, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatalf("ReadFile(credentials.enc) error = %v", err)
	}
	kr.mu.Lock()
	kr.getErr = errors.New("keyring locked")
	kr.mu.Unlock()
	store := openTestStoreOptions(t, dir, Options{Keyring: kr, KeyringTimeout: time.Second, RetryInterval: time.Hour})
	if status := store.Status(); status.Ready || status.State != StateKeyMissing {
		t.Fatalf("status = %+v, want key_missing", status)
	}
	kr.mu.Lock()
	kr.getErr = nil
	kr.mu.Unlock()
	if fresh, err := store.Recover(); err != nil || fresh {
		t.Fatalf("Recover() error = %v", err)
	}
	if status := store.Status(); !status.Ready || status.State != StateReady {
		t.Fatalf("status after Recover = %+v, want ready", status)
	}
	if got, err := store.Get("plan/a"); err != nil || got != "keep-me" {
		t.Fatalf("Get() after Recover = %q, %v, want keep-me", got, err)
	}
	after, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatalf("ReadFile(credentials.enc) second error = %v", err)
	}
	if string(before) != string(after) {
		t.Fatal("Recover() replaced a readable credential file")
	}
	if _, err := os.Stat(filepath.Join(dir, FileName+".lost")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat(credentials.enc.lost) error = %v, want ErrNotExist", err)
	}
	if kr.count() != 1 {
		t.Fatalf("keyring entries = %d, want 1", kr.count())
	}
}

func TestStoreRecoverArchivesOldKeyringKeyWithLostFile(t *testing.T) {
	dir := t.TempDir()
	kr := newFakeKeyring()
	store := openTestStore(t, dir, kr, time.Second)
	if err := store.Set("plan/a", "old-secret"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	canonical, err := canonicalDataDir(dir)
	if err != nil {
		t.Fatalf("canonicalDataDir() error = %v", err)
	}
	account := keyringAccount(canonical)
	kr.mu.Lock()
	oldKey := kr.values[kr.key(DefaultKeyringService, account)]
	kr.mu.Unlock()
	if oldKey == "" {
		t.Fatal("keyring has no master key")
	}
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	reopened := openTestStore(t, dir, kr, time.Second)
	if status := reopened.Status(); status.State != StateCorrupt {
		t.Fatalf("status = %+v, want corrupt", status)
	}
	if fresh, err := reopened.Recover(); err != nil || !fresh {
		t.Fatalf("Recover() error = %v", err)
	}
	archivedFile, err := os.ReadFile(path + ".lost")
	if err != nil {
		t.Fatalf("ReadFile(credentials.enc.lost) error = %v", err)
	}
	if string(archivedFile) != "{not-json" {
		t.Fatalf("archived file = %q, want original corrupt contents", archivedFile)
	}
	kr.mu.Lock()
	archivedKey := kr.values[kr.key(DefaultKeyringService, account+".lost")]
	newKey := kr.values[kr.key(DefaultKeyringService, account)]
	kr.mu.Unlock()
	if archivedKey != oldKey {
		t.Fatalf("archived keyring key = %q, want old master key", archivedKey)
	}
	if newKey == oldKey || newKey == "" {
		t.Fatal("Recover() did not store a new master key under the primary account")
	}
	if err := reopened.Set("plan/a", "new-secret"); err != nil {
		t.Fatalf("Set() after Recover error = %v", err)
	}
	if got, err := reopened.Get("plan/a"); err != nil || got != "new-secret" {
		t.Fatalf("Get() after Recover = %q, %v, want new-secret", got, err)
	}
}

func TestStoreRecoverArchivesOldKeyFileWithLostFile(t *testing.T) {
	dir := t.TempDir()
	kr := newFakeKeyring()
	kr.getErr = errors.New("keyring unavailable")
	kr.setErr = errors.New("keyring unavailable")
	store := openTestStore(t, dir, kr, time.Second)
	if err := store.Set("plan/a", "fallback-secret"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	keyPath := filepath.Join(dir, KeyFileName)
	oldKeyBytes, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("ReadFile(credentials.key) error = %v", err)
	}
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	reopened := openTestStore(t, dir, kr, time.Second)
	if status := reopened.Status(); status.State != StateCorrupt {
		t.Fatalf("status = %+v, want corrupt", status)
	}
	if fresh, err := reopened.Recover(); err != nil || !fresh {
		t.Fatalf("Recover() error = %v", err)
	}
	archivedKeyPath := keyPath + ".lost"
	archivedKeyBytes, err := os.ReadFile(archivedKeyPath)
	if err != nil {
		t.Fatalf("ReadFile(credentials.key.lost) error = %v", err)
	}
	if string(archivedKeyBytes) != string(oldKeyBytes) {
		t.Fatal("archived key file does not preserve the old master key")
	}
	info, err := os.Stat(archivedKeyPath)
	if err != nil {
		t.Fatalf("Stat(credentials.key.lost) error = %v", err)
	}
	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o600 {
		t.Fatalf("credentials.key.lost mode = %o, want 600", perm)
	}
	archivedFile, err := os.ReadFile(path + ".lost")
	if err != nil {
		t.Fatalf("ReadFile(credentials.enc.lost) error = %v", err)
	}
	if string(archivedFile) != "{not-json" {
		t.Fatalf("archived file = %q, want original corrupt contents", archivedFile)
	}
	newKeyBytes, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("ReadFile(credentials.key) error = %v", err)
	}
	if string(newKeyBytes) == string(oldKeyBytes) {
		t.Fatal("Recover() reused the old master key file")
	}
	if err := reopened.Set("plan/a", "new-fallback-secret"); err != nil {
		t.Fatalf("Set() after Recover error = %v", err)
	}
	if got, err := reopened.Get("plan/a"); err != nil || got != "new-fallback-secret" {
		t.Fatalf("Get() after Recover = %q, %v, want new-fallback-secret", got, err)
	}
}

func TestStoreCorruptKeyringKeyOnFreshStoreIsReplaced(t *testing.T) {
	dir := t.TempDir()
	kr := newFakeKeyring()
	store := openTestStore(t, dir, kr, time.Second)
	canonical, err := canonicalDataDir(dir)
	if err != nil {
		t.Fatalf("canonicalDataDir() error = %v", err)
	}
	account := keyringAccount(canonical)
	kr.mu.Lock()
	kr.values[kr.key(DefaultKeyringService, account)] = "not-a-valid-key"
	kr.mu.Unlock()
	reopened := openTestStore(t, dir, kr, time.Second)
	if status := reopened.Status(); !status.Ready || status.State != StateReady {
		t.Fatalf("status = %+v, want ready fresh store", status)
	}
	if err := reopened.Set("plan/a", "value"); err != nil {
		t.Fatalf("Set() after replacing invalid key error = %v", err)
	}
	if got, err := reopened.Get("plan/a"); err != nil || got != "value" {
		t.Fatalf("Get() = %q, %v", got, err)
	}
	_ = store
}

func jsonMarshalPayload(payload filePayload) ([]byte, error) {
	return json.Marshal(payload)
}

// TestStoreRecoverLeavesAnUnreadableKeyringAlone enters a new credential while
// the keyring only takes writes. The key in it still opens the archived file
// once the keyring answers again.
func TestStoreRecoverLeavesAnUnreadableKeyringAlone(t *testing.T) {
	dir := t.TempDir()
	kr := newFakeKeyring()
	store := openTestStore(t, dir, kr, time.Second)
	if err := store.Set("plan/a", "old-secret"); err != nil {
		t.Fatal(err)
	}
	account := kr.key(DefaultKeyringService, store.account)
	oldKey := kr.values[account]

	kr.getErr = errors.New("keyring locked")
	locked := openTestStore(t, dir, kr, time.Second)
	if fresh, err := locked.Recover(); err != nil || !fresh {
		t.Fatalf("Recover() = %v, %v, want a fresh store", fresh, err)
	}
	if err := locked.Set("plan/a", "new-secret"); err != nil {
		t.Fatal(err)
	}
	if status := locked.Status(); status.Backend != BackendKeyFile || !status.Fallback {
		t.Errorf("status = %+v, want the key file", status)
	}
	if kr.values[account] != oldKey {
		t.Fatal("the key in the locked keyring was replaced")
	}

	kr.getErr = nil
	reopened := openTestStore(t, dir, kr, time.Second)
	if got, err := reopened.Get("plan/a"); err != nil || got != "new-secret" {
		t.Errorf("Get() = %q, %v, want new-secret", got, err)
	}
	old, err := decodeKey(oldKey)
	if err != nil {
		t.Fatal(err)
	}
	if kr.values[account+".lost-"+keyFingerprint(old)] != oldKey {
		t.Error("the old key is gone after the new one moved into the keyring")
	}
	archived, err := readFile(filepath.Join(dir, FileName+".lost"))
	if err != nil {
		t.Fatal(err)
	}
	if err := decryptAll(archived, old); err != nil {
		t.Errorf("the kept key does not open the archived file: %v", err)
	}
}

// TestStoreWithoutSecretsLeavesTheKeyringAlone proves that HoneyComb puts
// nothing into the keyring of a user who stores no credential.
func TestStoreWithoutSecretsLeavesTheKeyringAlone(t *testing.T) {
	dir := t.TempDir()
	kr := newFakeKeyring()
	store := openTestStore(t, dir, kr, time.Second)
	if _, err := store.Get("plan/a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get() error = %v, want ErrNotFound", err)
	}
	if err := store.Delete("plan/a"); err != nil {
		t.Errorf("Delete() error = %v", err)
	}
	if status := store.Status(); !status.Ready || status.Backend != BackendKeychain {
		t.Errorf("status = %+v, want ready", status)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if kr.count() != 0 || len(files) != 0 {
		t.Errorf("keyring entries = %d, files = %v, want none", kr.count(), files)
	}
}

func TestStoreWithoutAKeyringUsesTheKeyFile(t *testing.T) {
	dir := t.TempDir()
	for _, want := range []string{"first", "second"} {
		store := openTestStoreOptions(t, dir, Options{Keyring: NoKeyring{}})
		if err := store.Set("plan/a", want); err != nil {
			t.Fatal(err)
		}
		if got, err := store.Get("plan/a"); err != nil || got != want {
			t.Errorf("Get() = %q, %v, want %q", got, err, want)
		}
		if status := store.Status(); status.Backend != BackendKeyFile {
			t.Errorf("status = %+v, want the key file", status)
		}
	}
}

// TestStoreOpensNextToAKeyFileThatStays covers a key file that can not be
// removed: the credentials are readable, so the store must be too.
func TestStoreOpensNextToAKeyFileThatStays(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder that refuses changes")
	}
	dir := t.TempDir()
	if err := openTestStore(t, dir, NoKeyring{}, time.Second).Set("plan/one", "value"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	ring := newFakeKeyring()
	// The first start moves the key to the keyring, the second finds it there.
	for _, want := range []Backend{BackendKeyFile, BackendKeychain} {
		store := openTestStore(t, dir, ring, time.Second)
		if got, err := store.Get("plan/one"); err != nil || got != "value" {
			t.Fatalf("Get() = %q, %v", got, err)
		}
		if status := store.Status(); !status.Ready || status.Backend != want {
			t.Errorf("status = %+v, want a ready store on %s", status, want)
		}
	}
}

// TestStoreReadsAFileThatCameLater covers a credential file somebody restored
// while the store was open.
func TestStoreReadsAFileThatCameLater(t *testing.T) {
	dir := t.TempDir()
	kr := newFakeKeyring()
	opened, err := Open(dir, Options{Keyring: kr})
	if err != nil {
		t.Fatal(err)
	}
	other, err := Open(dir, Options{Keyring: kr})
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Set("plan/a", "value"); err != nil {
		t.Fatal(err)
	}
	if got, err := opened.Get("plan/a"); err != nil || got != "value" {
		t.Errorf("Get() = %q, %v, want the restored value", got, err)
	}
}

func TestStoreReplaceDropsAndWritesInOneStep(t *testing.T) {
	dir := t.TempDir()
	kr := newFakeKeyring()
	store := openTestStore(t, dir, kr, time.Second)
	never := func(string) bool { return false }
	if err := store.Replace(nil, never); err != nil {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(dir); err != nil || kr.count() != 0 || len(files) != 0 {
		t.Fatalf("nothing to store left %d keyring entries and %v (%v)", kr.count(), files, err)
	}
	if err := store.PutMany(map[string]string{"a": "1", "b": "2", "c": "3"}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Replace(nil, never); err != nil {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(filepath.Join(dir, FileName)); err != nil || !bytes.Equal(before, after) {
		t.Errorf("a Replace that changes nothing rewrote the file (%v)", err)
	}
	// A value wins over the request to remove its entry.
	if err := store.Replace(map[string]string{"a": "new"}, func(id string) bool { return id != "c" }); err != nil {
		t.Fatal(err)
	}
	reopened := openTestStore(t, dir, kr, time.Second)
	if ids, err := reopened.IDs(); err != nil || !slices.Equal(ids, []string{"a", "c"}) {
		t.Errorf("IDs() = %v, %v, want a and c", ids, err)
	}
	if got, err := reopened.Get("a"); err != nil || got != "new" {
		t.Errorf("Get(a) = %q, %v", got, err)
	}
}
