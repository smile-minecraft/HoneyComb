// Package secretstore keeps daemon credentials in one encrypted file whose
// master key lives in the operating system keyring. When the keyring is not
// available it falls back to a 0600 key file inside the data directory and
// reports that mode through Status.
package secretstore

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zalando/go-keyring"
)

const (
	// FileName is the encrypted credential file inside the data directory.
	FileName = "credentials.enc"
	// KeyFileName is the fallback master key file inside the data directory.
	KeyFileName = "credentials.key"
	// FormatVersion is the version stored in the encrypted file header.
	FormatVersion = 1
	// DefaultKeyringService is the keyring service name for the master key.
	DefaultKeyringService = "HoneyComb"
	// DefaultKeyringTimeout bounds a single keyring operation during startup.
	DefaultKeyringTimeout = 2 * time.Second
	// DefaultRetryInterval bounds how often a missing master key is retried.
	DefaultRetryInterval = 2 * time.Second
)

// Backend reports where the master key is stored.
type Backend string

const (
	BackendKeychain Backend = "keychain"
	BackendKeyFile  Backend = "key_file"
)

// State reports whether the encrypted file can be read.
type State string

const (
	StateReady      State = "ready"
	StateKeyMissing State = "key_missing"
	StateCorrupt    State = "corrupt"
)

// Status describes the credential store for clients and diagnostics.
type Status struct {
	Backend      Backend `json:"backend"`
	Fallback     bool    `json:"fallback"`
	State        State   `json:"state"`
	Ready        bool    `json:"ready"`
	NeedsReentry bool    `json:"needsReentry"`
	Message      string  `json:"message,omitempty"`
	// PendingKeyringOps counts the keyring calls that outlived their timeout
	// and have not come back yet. Each one still holds a goroutine waiting on
	// the platform keyring, so a count that only grows says the keyring is
	// wedged. A store that waits for the keyring again adds another one.
	PendingKeyringOps int `json:"pendingKeyringOps,omitempty"`
}

var (
	// ErrKeyMissing reports that an encrypted file exists but no usable
	// master key is available. The encrypted file is left untouched.
	ErrKeyMissing = errors.New("secretstore: master key is missing")
	// ErrCorrupt reports that the encrypted file could not be decoded or
	// failed authentication. The encrypted file is left untouched.
	ErrCorrupt = errors.New("secretstore: encrypted credential file is corrupt")
	// ErrNotFound reports that a secret id is not stored.
	ErrNotFound = errors.New("secretstore: secret not found")
	// ErrKeyringTimeout reports that a keyring operation exceeded its timeout.
	ErrKeyringTimeout = errors.New("secretstore: keyring operation timed out")
)

// Keyring is the subset of platform keyring operations the store needs.
type Keyring interface {
	Get(service, user string) (string, error)
	Set(service, user, secret string) error
	Delete(service, user string) error
}

// Options configures Open. Zero values use the OS keyring and default timeout.
type Options struct {
	// Keyring overrides the platform keyring. Tests inject a fake here.
	Keyring Keyring
	// KeyringTimeout bounds each keyring call. Zero selects DefaultKeyringTimeout.
	KeyringTimeout time.Duration
	// RetryInterval throttles reloading after the master key was missing. Zero
	// selects DefaultRetryInterval.
	RetryInterval time.Duration
	// Service overrides the keyring service name.
	Service string
}

// NoKeyring is for a host without a keyring, or one that must not be touched:
// the master key lives in the key file.
type NoKeyring struct{}

var errNoKeyring = errors.New("secretstore: no keyring in use")

// Get implements Keyring.
func (NoKeyring) Get(string, string) (string, error) { return "", errNoKeyring }

// Set implements Keyring.
func (NoKeyring) Set(string, string, string) error { return errNoKeyring }

// Delete implements Keyring.
func (NoKeyring) Delete(string, string) error { return errNoKeyring }

type osKeyring struct{}

func (osKeyring) Get(service, user string) (string, error) {
	return keyring.Get(service, user)
}

func (osKeyring) Set(service, user, secret string) error {
	return keyring.Set(service, user, secret)
}

func (osKeyring) Delete(service, user string) error {
	return keyring.Delete(service, user)
}

type entry struct {
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

type filePayload struct {
	Version int              `json:"version"`
	Entries map[string]entry `json:"entries"`
}

// Store owns the master key and the encrypted credential file of one data
// directory.
type Store struct {
	mu            sync.Mutex
	filePath      string
	keyFilePath   string
	service       string
	account       string
	keyring       Keyring
	timeout       time.Duration
	retryInterval time.Duration
	now           func() time.Time
	lastLoad      time.Time

	key    []byte
	status Status
	dead   error

	// pending counts keyring calls still running after their timeout, so a
	// keyring that never answers can not grow goroutines unseen.
	pending atomic.Int64
}

// Open loads the master key and validates the encrypted file for dataDir.
// A missing master key or a corrupt file does not fail Open: the store reports
// it through Status and Get/Set refuse to overwrite the existing file.
func Open(dataDir string, opts Options) (*Store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("secretstore: data directory is required")
	}
	abs, err := canonicalDataDir(dataDir)
	if err != nil {
		return nil, fmt.Errorf("secretstore: resolve data directory: %w", err)
	}
	if err := os.MkdirAll(abs, 0o750); err != nil {
		return nil, fmt.Errorf("secretstore: create data directory: %w", err)
	}
	kr := opts.Keyring
	if kr == nil {
		kr = osKeyring{}
	}
	timeout := opts.KeyringTimeout
	if timeout <= 0 {
		timeout = DefaultKeyringTimeout
	}
	retryInterval := opts.RetryInterval
	if retryInterval <= 0 {
		retryInterval = DefaultRetryInterval
	}
	service := opts.Service
	if service == "" {
		service = DefaultKeyringService
	}
	store := &Store{
		filePath:      filepath.Join(abs, FileName),
		keyFilePath:   filepath.Join(abs, KeyFileName),
		service:       service,
		account:       keyringAccount(abs),
		keyring:       kr,
		timeout:       timeout,
		retryInterval: retryInterval,
		now:           time.Now,
	}
	store.lastLoad = store.now()
	if err := store.loadLocked(false); err != nil {
		return nil, err
	}
	return store, nil
}

// canonicalDataDir resolves a data directory to its absolute path with symlinks
// resolved. When the directory itself does not exist yet, the deepest existing
// ancestor is resolved and the missing tail is reattached.
func canonicalDataDir(dataDir string) (string, error) {
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	var missing []string
	current := abs
	for {
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		missing = append([]string{filepath.Base(current)}, missing...)
		current = parent
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			parts := append([]string{resolved}, missing...)
			return filepath.Clean(filepath.Join(parts...)), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return abs, nil
}

// keyringAccount scopes the keyring entry to one canonical data directory.
func keyringAccount(dataDir string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(dataDir)))
	return "master-key-" + hex.EncodeToString(sum[:])
}

// loadLocked finds the master key of the credential file. Without a file there
// is nothing to read, and unless create is set the keyring is left alone: a
// user who never stores a credential gets no entry in it.
func (s *Store) loadLocked(create bool) error {
	encExists, err := fileExists(s.filePath)
	if err != nil {
		return fmt.Errorf("secretstore: stat credential file: %w", err)
	}
	if !encExists && !create {
		s.key = nil
		s.dead = nil
		s.status = Status{Backend: BackendKeychain, State: StateReady, Ready: true}
		return nil
	}
	keyFileExists, err := fileExists(s.keyFilePath)
	if err != nil {
		return fmt.Errorf("secretstore: stat master key file: %w", err)
	}

	encodedKey, krErr := s.getFromKeyring()
	keyringUnavailable := false
	if krErr != nil {
		if errors.Is(krErr, keyring.ErrNotFound) || errors.Is(krErr, ErrNotFound) {
			encodedKey = ""
		} else {
			keyringUnavailable = true
		}
	}
	var keyringKey []byte
	keyringKeyValid := false
	if !keyringUnavailable && encodedKey != "" {
		if decoded, decodeErr := decodeKey(encodedKey); decodeErr == nil {
			keyringKey = decoded
			keyringKeyValid = true
		}
	}
	var keyFileKey []byte
	keyFileKeyValid := false
	if keyFileExists {
		raw, readErr := os.ReadFile(s.keyFilePath)
		if readErr != nil {
			return fmt.Errorf("secretstore: read master key file: %w", readErr)
		}
		if decoded, decodeErr := decodeKey(string(raw)); decodeErr == nil {
			keyFileKey = decoded
			keyFileKeyValid = true
		}
	}
	if keyringUnavailable && !keyFileKeyValid && encExists {
		s.failLocked(BackendKeyFile, true, StateKeyMissing,
			"an encrypted credential file exists but the system keyring is unavailable and no usable master key file exists", ErrKeyMissing)
		return nil
	}
	var payload filePayload
	if encExists {
		payload, err = readFile(s.filePath)
		if err != nil {
			backend := BackendKeychain
			fallback := false
			if keyringUnavailable {
				backend = BackendKeyFile
				fallback = true
			}
			s.failLocked(backend, fallback, StateCorrupt,
				"the encrypted credential file cannot be decoded", fmt.Errorf("%w: %v", ErrCorrupt, err))
			return nil
		}
	}

	var key []byte
	backend := BackendKeychain
	fallback := false
	switch {
	case encExists && keyringKeyValid && decryptAll(payload, keyringKey) == nil:
		key = keyringKey
		backend = BackendKeychain
	case encExists && keyFileKeyValid && decryptAll(payload, keyFileKey) == nil:
		key = keyFileKey
		backend = BackendKeyFile
	case !encExists && keyringKeyValid:
		key = keyringKey
		backend = BackendKeychain
	case !encExists && keyFileKeyValid:
		key = keyFileKey
		backend = BackendKeyFile
	case encExists:
		if keyringKeyValid || keyFileKeyValid {
			if keyringUnavailable {
				backend, fallback = BackendKeyFile, true
			} else if !keyringKeyValid && keyFileKeyValid {
				backend, fallback = BackendKeyFile, true
			}
			s.failLocked(backend, fallback, StateCorrupt,
				"the encrypted credential file failed authentication", ErrCorrupt)
			return nil
		}
		if keyringUnavailable || keyFileExists {
			backend, fallback = BackendKeyFile, true
		}
		message := "an encrypted credential file exists but its master key is unavailable"
		if keyringUnavailable {
			message = "an encrypted credential file exists but the system keyring is unavailable and no usable master key file exists"
		}
		s.failLocked(backend, fallback, StateKeyMissing, message, ErrKeyMissing)
		return nil
	default:
		// No encrypted file and no usable key: create a fresh master key.
		newKey, genErr := randomKey()
		if genErr != nil {
			return fmt.Errorf("secretstore: generate master key: %w", genErr)
		}
		if !keyringUnavailable {
			if setErr := s.setInKeyring(encodeKey(newKey)); setErr == nil {
				key = newKey
				backend = BackendKeychain
			} else {
				keyringUnavailable = true
			}
		}
		if key == nil {
			if writeErr := writeKeyFile(s.keyFilePath, newKey); writeErr != nil {
				return writeErr
			}
			key = newKey
			backend = BackendKeyFile
			fallback = true
		}
	}

	if backend == BackendKeyFile {
		if keyringUnavailable {
			fallback = true
		} else {
			// The keyring is reachable again; migrate the fallback key so the
			// stale key file can be removed. A key it replaces may still open
			// an archived credential file.
			if keyringKeyValid {
				if err := s.archiveKeyLocked(keyringKey, ".lost-"+keyFingerprint(keyringKey)); err != nil {
					return err
				}
			}
			if setErr := s.setInKeyring(encodeKey(key)); setErr != nil {
				fallback = true
			} else if removeKeyFile(s.keyFilePath) != nil {
				// The credentials are readable. The status goes on saying that
				// the key is in a file, and the next start tries again.
				fallback = true
			} else {
				backend = BackendKeychain
				fallback = false
			}
		}
	} else if keyFileExists {
		// The keyring key decrypts the file; a leftover fallback file is stale.
		// One that can not be removed does no harm to the credentials.
		_ = removeKeyFile(s.keyFilePath)
	}

	s.key = key
	s.dead = nil
	s.status = Status{
		Backend:  backend,
		Fallback: fallback,
		State:    StateReady,
		Ready:    true,
	}
	return nil
}

func (s *Store) failLocked(backend Backend, fallback bool, state State, message string, err error) {
	s.status = Status{
		Backend:      backend,
		Fallback:     fallback,
		State:        state,
		NeedsReentry: true,
		Message:      message,
	}
	s.dead = err
}

// Status reports the current storage backend and health.
func (s *Store) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := s.status
	status.PendingKeyringOps = int(s.pending.Load())
	return status
}

// Get decrypts and returns one secret. The entry id is authenticated as
// additional data, so moving ciphertext between ids fails.
func (s *Store) Get(id string) (string, error) {
	if strings.TrimSpace(id) == "" {
		return "", errors.New("secretstore: secret id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.readyErrLocked(); err != nil {
		return "", err
	}
	payload, err := readFile(s.filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrNotFound
		}
		s.markCorruptLocked(err)
		return "", fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if s.key == nil {
		// The file came after the store was opened, so its key was never read.
		if err := s.loadLocked(false); err != nil {
			return "", err
		}
		if err := s.readyErrLocked(); err != nil {
			return "", err
		}
	}
	item, ok := payload.Entries[id]
	if !ok {
		return "", ErrNotFound
	}
	value, err := decryptEntry(id, item, s.key)
	if err != nil {
		s.markCorruptLocked(err)
		return "", fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	return value, nil
}

// Set encrypts one secret and writes the file atomically with fresh nonces for
// every entry.
func (s *Store) Set(id, value string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("secretstore: secret id is required")
	}
	return s.PutMany(map[string]string{id: value})
}

// PutMany merges secrets into the encrypted file in one atomic write and reads
// them back to verify the round trip.
func (s *Store) PutMany(values map[string]string) error {
	return s.Replace(values, nil)
}

// Replace drops the entries remove names and writes values, in one atomic write,
// and reads the values back. It touches neither the file nor the keyring
// when there is nothing to change.
func (s *Store) Replace(values map[string]string, remove func(id string) bool) error {
	for id := range values {
		if strings.TrimSpace(id) == "" {
			return errors.New("secretstore: secret id is required")
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.readyErrLocked(); err != nil {
		return err
	}
	if s.key == nil && len(values) > 0 {
		if err := s.loadLocked(true); err != nil {
			return err
		}
		if err := s.readyErrLocked(); err != nil {
			return err
		}
	}
	entries := map[string]entry{}
	payload, err := readFile(s.filePath)
	if err == nil {
		entries = payload.Entries
	} else if !errors.Is(err, os.ErrNotExist) {
		s.markCorruptLocked(err)
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	dropped := false
	for id := range entries {
		if remove != nil && remove(id) {
			delete(entries, id)
			dropped = true
		}
	}
	if len(values) == 0 && !dropped {
		return nil
	}
	for id, value := range values {
		item, encErr := encryptEntry(id, value, s.key)
		if encErr != nil {
			return fmt.Errorf("secretstore: encrypt secret: %w", encErr)
		}
		entries[id] = item
	}
	if err := s.writeEntriesLocked(entries); err != nil {
		return err
	}
	readBack, err := readFile(s.filePath)
	if err != nil {
		return fmt.Errorf("secretstore: verify credential file: %w", err)
	}
	for id, want := range values {
		item, ok := readBack.Entries[id]
		if !ok {
			return fmt.Errorf("secretstore: verify secret %q: missing after write", id)
		}
		got, decErr := decryptEntry(id, item, s.key)
		if decErr != nil {
			return fmt.Errorf("secretstore: verify secret %q: %v", id, decErr)
		}
		if got != want {
			return fmt.Errorf("secretstore: verify secret %q: value mismatch", id)
		}
	}
	return nil
}

// Delete removes one secret. Deleting an unknown id succeeds.
func (s *Store) Delete(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("secretstore: secret id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.readyErrLocked(); err != nil {
		return err
	}
	payload, err := readFile(s.filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		s.markCorruptLocked(err)
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if _, ok := payload.Entries[id]; !ok {
		return nil
	}
	delete(payload.Entries, id)
	return s.writeEntriesLocked(payload.Entries)
}

// IDs lists the stored secret ids.
func (s *Store) IDs() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.readyErrLocked(); err != nil {
		return nil, err
	}
	payload, err := readFile(s.filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		s.markCorruptLocked(err)
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	ids := make([]string, 0, len(payload.Entries))
	for id := range payload.Entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

// Refresh retries loading the master key after a key_missing failure. Attempts
// are throttled by RetryInterval; it reports whether the store is ready.
func (s *Store) Refresh() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.isReadyLocked() {
		return true
	}
	if s.status.State != StateKeyMissing {
		return false
	}
	s.retryLoadLocked()
	return s.isReadyLocked()
}

// Recover reloads once before replacing anything: a master key that became
// readable again must never be overwritten. When the store is still unreadable
// it archives the encrypted file together with the old master key, then starts
// a fresh store with a new master key. Callers use this only after the user
// explicitly supplies a new credential, so an old file is never silently
// discarded. It reports whether the store starts afresh.
func (s *Store) Recover() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastLoad = s.now()
	if err := s.loadLocked(false); err != nil {
		return false, err
	}
	if s.isReadyLocked() {
		return false, nil
	}
	exists, err := fileExists(s.filePath)
	if err != nil {
		return false, err
	}
	keyringReadable := true
	if exists {
		suffix := ".lost"
		for i := 1; ; i++ {
			archiveTaken, statErr := fileExists(s.filePath + suffix)
			if statErr != nil {
				return false, statErr
			}
			keyArchiveTaken, statErr := fileExists(s.keyFilePath + suffix)
			if statErr != nil {
				return false, statErr
			}
			if !archiveTaken && !keyArchiveTaken {
				break
			}
			suffix = fmt.Sprintf(".lost-%d", i)
		}
		if keyringReadable, err = s.archiveMasterKeyLocked(suffix); err != nil {
			return false, err
		}
		if err := os.Rename(s.filePath, s.filePath+suffix); err != nil {
			return false, fmt.Errorf("secretstore: archive unrecoverable credential file: %w", err)
		}
	}
	newKey, err := randomKey()
	if err != nil {
		return false, fmt.Errorf("secretstore: generate master key: %w", err)
	}
	backend := BackendKeychain
	fallback := false
	// A keyring that can not be read may still hold the key of the archived
	// file, so nothing is written over it.
	if !keyringReadable || s.setInKeyring(encodeKey(newKey)) != nil {
		if keyErr := writeKeyFile(s.keyFilePath, newKey); keyErr != nil {
			return false, keyErr
		}
		backend = BackendKeyFile
		fallback = true
	} else {
		// The old key is archived. A key file that can not be removed does no
		// harm: the key in the keyring opens the new store.
		_ = removeKeyFile(s.keyFilePath)
	}
	s.key = newKey
	s.dead = nil
	s.status = Status{
		Backend:  backend,
		Fallback: fallback,
		State:    StateReady,
		Ready:    true,
	}
	return true, nil
}

// archiveMasterKeyLocked preserves every old master key that is still
// available under a name paired with the archived credential file suffix. It
// reports whether the keyring could be read.
func (s *Store) archiveMasterKeyLocked(suffix string) (bool, error) {
	encoded, err := s.getFromKeyring()
	readable := err == nil || errors.Is(err, keyring.ErrNotFound) || errors.Is(err, ErrNotFound)
	if err == nil {
		if old, decodeErr := decodeKey(encoded); decodeErr == nil {
			if err := s.archiveKeyLocked(old, suffix); err != nil {
				return readable, err
			}
		}
	}
	raw, err := os.ReadFile(s.keyFilePath)
	if errors.Is(err, os.ErrNotExist) {
		return readable, nil
	}
	if err != nil {
		return readable, fmt.Errorf("secretstore: read master key file for archive: %w", err)
	}
	if err := atomicWriteFile(s.keyFilePath+suffix, raw, 0o600); err != nil {
		return readable, fmt.Errorf("secretstore: archive master key file: %w", err)
	}
	return readable, nil
}

// archiveKeyLocked keeps an old keyring key under another account.
func (s *Store) archiveKeyLocked(key []byte, suffix string) error {
	if err := s.setInKeyringFor(s.account+suffix, encodeKey(key)); err != nil {
		return fmt.Errorf("secretstore: archive master key in keyring: %w", err)
	}
	return nil
}

// keyFingerprint names a key without giving it away.
func keyFingerprint(key []byte) string {
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:4])
}

func (s *Store) isReadyLocked() bool {
	return s.dead == nil && s.status.Ready
}

func (s *Store) retryLoadLocked() bool {
	if s.isReadyLocked() {
		return true
	}
	now := s.now()
	if !s.lastLoad.IsZero() && now.Sub(s.lastLoad) < s.retryInterval {
		return false
	}
	s.lastLoad = now
	if err := s.loadLocked(false); err != nil {
		return false
	}
	return s.isReadyLocked()
}

func (s *Store) readyErrLocked() error {
	if s.isReadyLocked() {
		return nil
	}
	if s.status.State == StateKeyMissing {
		s.retryLoadLocked()
		if s.isReadyLocked() {
			return nil
		}
	}
	if errors.Is(s.dead, ErrCorrupt) {
		return s.dead
	}
	if s.dead != nil {
		return s.dead
	}
	return ErrKeyMissing
}

func (s *Store) markCorruptLocked(err error) {
	if err == nil {
		return
	}
	s.dead = fmt.Errorf("%w: %v", ErrCorrupt, err)
	s.status = Status{
		Backend:      s.status.Backend,
		Fallback:     s.status.Fallback,
		State:        StateCorrupt,
		NeedsReentry: true,
		Message:      "the encrypted credential file failed authentication",
	}
}

func (s *Store) writeEntriesLocked(entries map[string]entry) error {
	if entries == nil {
		entries = map[string]entry{}
	}
	raw, err := json.MarshalIndent(filePayload{Version: FormatVersion, Entries: entries}, "", "  ")
	if err != nil {
		return fmt.Errorf("secretstore: encode credential file: %w", err)
	}
	raw = append(raw, '\n')
	if err := atomicWriteFile(s.filePath, raw, 0o600); err != nil {
		return fmt.Errorf("secretstore: write credential file: %w", err)
	}
	return nil
}

func (s *Store) getFromKeyring() (string, error) {
	type result struct {
		value string
		err   error
	}
	ch := make(chan result, 1)
	s.pending.Add(1)
	go func() {
		defer s.pending.Add(-1)
		value, err := s.keyring.Get(s.service, s.account)
		ch <- result{value: value, err: err}
	}()
	timer := time.NewTimer(s.timeout)
	defer timer.Stop()
	select {
	case res := <-ch:
		return res.value, res.err
	case <-timer.C:
		return "", ErrKeyringTimeout
	}
}

func (s *Store) setInKeyring(value string) error {
	return s.setInKeyringFor(s.account, value)
}

func (s *Store) setInKeyringFor(account, value string) error {
	type result struct{ err error }
	ch := make(chan result, 1)
	s.pending.Add(1)
	go func() {
		defer s.pending.Add(-1)
		ch <- result{err: s.keyring.Set(s.service, account, value)}
	}()
	timer := time.NewTimer(s.timeout)
	defer timer.Stop()
	select {
	case res := <-ch:
		return res.err
	case <-timer.C:
		return ErrKeyringTimeout
	}
}

func readFile(path string) (filePayload, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return filePayload{}, err
	}
	var payload filePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return filePayload{}, err
	}
	if payload.Version != FormatVersion {
		return filePayload{}, fmt.Errorf("unsupported credential file version %d", payload.Version)
	}
	if payload.Entries == nil {
		payload.Entries = map[string]entry{}
	}
	return payload, nil
}

func encryptEntry(id, value string, key []byte) (entry, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return entry{}, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return entry{}, err
	}
	ciphertext := gcm.Seal(nil, nonce, []byte(value), []byte(id))
	return entry{
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(ciphertext),
	}, nil
}

func decryptEntry(id string, item entry, key []byte) (string, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	nonce, err := base64.StdEncoding.DecodeString(item.Nonce)
	if err != nil {
		return "", fmt.Errorf("decode nonce: %w", err)
	}
	if len(nonce) != gcm.NonceSize() {
		return "", fmt.Errorf("unexpected nonce length %d", len(nonce))
	}
	ciphertext, err := base64.StdEncoding.DecodeString(item.Ciphertext)
	if err != nil {
		return "", fmt.Errorf("decode ciphertext: %w", err)
	}
	plaintext, err := gcm.Open(nil, nonce, ciphertext, []byte(id))
	if err != nil {
		return "", fmt.Errorf("decrypt %q: %w", id, err)
	}
	return string(plaintext), nil
}

func decryptAll(payload filePayload, key []byte) error {
	for id, item := range payload.Entries {
		if _, err := decryptEntry(id, item, key); err != nil {
			return err
		}
	}
	return nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("master key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func randomKey() ([]byte, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	return key, nil
}

func encodeKey(key []byte) string {
	return base64.StdEncoding.EncodeToString(key)
}

func decodeKey(raw string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("master key must be 32 bytes, got %d", len(key))
	}
	return key, nil
}

func writeKeyFile(path string, key []byte) error {
	data := []byte(encodeKey(key) + "\n")
	if err := atomicWriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("secretstore: write master key file: %w", err)
	}
	return nil
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	if err := os.Chmod(path, perm); err != nil {
		return err
	}
	if handle, err := os.Open(dir); err == nil {
		_ = handle.Sync()
		_ = handle.Close()
	}
	return nil
}

func removeKeyFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("secretstore: remove stale master key file: %w", err)
	}
	return nil
}

func fileExists(path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return !info.IsDir(), nil
}
