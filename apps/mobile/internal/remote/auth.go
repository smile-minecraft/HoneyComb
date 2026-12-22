package remote

import (
	"errors"
	"fmt"
	"strings"
	"sync"
)

// AuthToken is the device credential honeycombd issued during pairing. Every
// textual rendering redacts it, so it never reaches a log, a notice or an error
// message by accident.
type AuthToken struct {
	secret string
}

// NewAuthToken validates a device token.
func NewAuthToken(secret string) (AuthToken, error) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return AuthToken{}, fmt.Errorf("%w: device token is empty", ErrMissingToken)
	}
	return AuthToken{secret: secret}, nil
}

// IsZero reports whether the token carries no credential.
func (t AuthToken) IsZero() bool { return t.secret == "" }

// String renders the token without its secret so it never reaches a log.
func (t AuthToken) String() string {
	if t.IsZero() {
		return "AuthToken(empty)"
	}
	return "AuthToken(<redacted>)"
}

// GoString renders the token for %#v without its secret.
func (t AuthToken) GoString() string { return t.String() }

// AuthorizationHeader returns the Authorization header value for the token.
func (t AuthToken) AuthorizationHeader() (string, error) {
	if t.IsZero() {
		return "", fmt.Errorf("%w: cannot build an authorization header", ErrMissingToken)
	}
	return "Bearer " + t.secret, nil
}

// secrete returns the raw token for a platform credential store. It never
// travels through a string rendering.
func (t AuthToken) secrete() []byte { return []byte(t.secret) }

// TokenStorage keeps the device credential between launches. Load reports
// ErrMissingToken when no credential is stored, which is what asks the operator
// to pair again.
type TokenStorage interface {
	Load() (AuthToken, error)
	Save(token AuthToken) error
	Clear() error
}

// MemoryTokenStorage keeps the credential in memory only: nothing is written
// anywhere, so the phone pairs again after a restart. It is what an
// unsupported platform secure store degrades to.
type MemoryTokenStorage struct {
	mu    sync.RWMutex
	token AuthToken
}

// NewMemoryTokenStorage returns an empty in-memory credential store.
func NewMemoryTokenStorage() *MemoryTokenStorage { return &MemoryTokenStorage{} }

// Load returns the stored credential, or ErrMissingToken when none is held.
func (s *MemoryTokenStorage) Load() (AuthToken, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.token.IsZero() {
		return AuthToken{}, ErrMissingToken
	}
	return s.token, nil
}

// Save stores token in memory and rejects an empty credential.
func (s *MemoryTokenStorage) Save(token AuthToken) error {
	if token.IsZero() {
		return fmt.Errorf("%w: refusing to store an empty token", ErrMissingToken)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = token
	return nil
}

// Clear forgets the stored credential.
func (s *MemoryTokenStorage) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = AuthToken{}
	return nil
}

// SecretBackend is a platform secure store: the login Keychain on macOS and
// iOS, the Keystore backed store on Android, the Credential Manager on
// Windows, the Secret Service on Linux. MyGo provides it as mygo.Secrets.
// A backend that has no store on the running platform reports
// ErrSecretStoreUnavailable.
type SecretBackend interface {
	Set(key string, value []byte) error
	Get(key string) (value []byte, ok bool, err error)
	Delete(key string) error
}

// SecureTokenStorage keeps the device credential in the platform secure store.
// When the platform has no store the credential is held in memory only: it is
// never written to a plaintext setting or log, and the phone has to pair again
// on the next launch.
type SecureTokenStorage struct {
	backend SecretBackend
	key     string

	mu          sync.Mutex
	memory      AuthToken
	persistent  bool
	unavailable bool
}

// NewSecureTokenStorage returns a credential store over backend under key.
func NewSecureTokenStorage(backend SecretBackend, key string) *SecureTokenStorage {
	return &SecureTokenStorage{backend: backend, key: key}
}

// Load reads the credential from the platform store, falling back to the copy
// this run holds in memory.
func (s *SecureTokenStorage) Load() (AuthToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.memory.IsZero() {
		return s.memory, nil
	}
	if s.backend == nil || s.unavailable {
		return AuthToken{}, ErrMissingToken
	}
	value, ok, err := s.backend.Get(s.key)
	if err != nil {
		if errors.Is(err, ErrSecretStoreUnavailable) {
			s.unavailable = true
			return AuthToken{}, ErrMissingToken
		}
		return AuthToken{}, fmt.Errorf("remote: read the stored credential: %w", err)
	}
	if !ok {
		return AuthToken{}, ErrMissingToken
	}
	token, err := NewAuthToken(string(value))
	if err != nil {
		return AuthToken{}, err
	}
	s.memory = token
	s.persistent = true
	return token, nil
}

// Save writes the credential to the platform store. A platform without a
// secure store keeps it in memory only and reports success, so the pairing
// works for this run; Persistent reports false so the operator is told the
// pairing will not survive a restart.
func (s *SecureTokenStorage) Save(token AuthToken) error {
	if token.IsZero() {
		return fmt.Errorf("%w: refusing to store an empty token", ErrMissingToken)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.memory = token
	if s.backend == nil {
		s.persistent = false
		s.unavailable = true
		return nil
	}
	if err := s.backend.Set(s.key, token.secrete()); err != nil {
		if errors.Is(err, ErrSecretStoreUnavailable) {
			s.persistent = false
			s.unavailable = true
			return nil
		}
		// The credential stays in memory for this run, and the caller learns
		// that the platform refused to keep it.
		s.persistent = false
		return fmt.Errorf("remote: store the device credential: %w", err)
	}
	s.persistent = true
	s.unavailable = false
	return nil
}

// Clear forgets the credential in memory and in the platform store.
func (s *SecureTokenStorage) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.memory = AuthToken{}
	s.persistent = false
	if s.backend == nil || s.unavailable {
		return nil
	}
	if err := s.backend.Delete(s.key); err != nil && !errors.Is(err, ErrSecretStoreUnavailable) {
		return fmt.Errorf("remote: delete the stored credential: %w", err)
	}
	return nil
}

// Persistent reports whether the platform secure store accepted the credential,
// so it is there again after a restart. It is false when the credential lives
// in memory only.
func (s *SecureTokenStorage) Persistent() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.persistent
}

// SecureStoreAvailable reports whether the platform has a usable secure store.
func (s *SecureTokenStorage) SecureStoreAvailable() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.backend != nil && !s.unavailable
}
