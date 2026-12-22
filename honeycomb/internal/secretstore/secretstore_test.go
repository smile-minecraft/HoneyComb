package secretstore

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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
	if perm := info.Mode().Perm(); perm != 0o600 {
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
	status := store.Status()
	if !status.Ready || status.Backend != BackendKeyFile || !status.Fallback {
		t.Fatalf("fallback status = %+v, want ready key_file with fallback", status)
	}
	info, err := os.Stat(filepath.Join(dir, KeyFileName))
	if err != nil {
		t.Fatalf("Stat(credentials.key) error = %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("credentials.key mode = %o, want 600", perm)
	}
	if err := store.Set("plan/a", "fallback-secret"); err != nil {
		t.Fatalf("Set() error = %v", err)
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

func TestStoreKeyringTimeoutFallsBackWithoutBlockingOpen(t *testing.T) {
	dir := t.TempDir()
	block := make(chan struct{})
	started := make(chan struct{}, 1)
	kr := newFakeKeyring()
	kr.blockGet = block
	kr.getStarted = started
	start := time.Now()
	store, err := Open(dir, Options{Keyring: kr, KeyringTimeout: 40 * time.Millisecond})
	elapsed := time.Since(start)
	close(block)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("Open() took %s, want a bounded keyring timeout", elapsed)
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
	if err := store.Set("plan/a", "timeout-secret"); err != nil {
		t.Fatalf("Set() error = %v", err)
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
	elapsed = time.Since(start)
	close(blockSet)
	if err != nil {
		t.Fatalf("Open(second) error = %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("Open(second) took %s, want a bounded keyring set timeout", elapsed)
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

	if err := reopened.Recover(); err != nil {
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

func TestStoreCorruptKeyringKeyOnFreshStoreIsReplaced(t *testing.T) {
	dir := t.TempDir()
	kr := newFakeKeyring()
	store := openTestStore(t, dir, kr, time.Second)
	account := keyringAccount(dir)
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
