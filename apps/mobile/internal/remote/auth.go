package remote

import (
	"fmt"
	"strings"
	"sync"
)

// AuthToken is the pairing credential the companion client presents to the
// broker. It lives in memory only: nothing in this package writes a token to
// disk and every textual rendering redacts the secret.
type AuthToken struct {
	sessionID string
	secret    string
}

// NewAuthToken validates the pairing session id and secret.
func NewAuthToken(sessionID, secret string) (AuthToken, error) {
	sessionID = strings.TrimSpace(sessionID)
	secret = strings.TrimSpace(secret)
	if sessionID == "" {
		return AuthToken{}, fmt.Errorf("%w: session id is required", ErrMissingToken)
	}
	if secret == "" {
		return AuthToken{}, fmt.Errorf("%w: secret is required", ErrMissingToken)
	}
	return AuthToken{sessionID: sessionID, secret: secret}, nil
}

// SessionID returns the pairing session identifier, which is not a secret.
func (t AuthToken) SessionID() string { return t.sessionID }

// IsZero reports whether the token carries no credential.
func (t AuthToken) IsZero() bool { return t.sessionID == "" || t.secret == "" }

// String renders the token without its secret so it never reaches a log.
func (t AuthToken) String() string {
	if t.IsZero() {
		return "AuthToken(empty)"
	}
	return "AuthToken(session=" + t.sessionID + ", secret=<redacted>)"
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

// TokenStore holds the single active pairing credential in memory.
type TokenStore struct {
	mu    sync.RWMutex
	token AuthToken
}

// NewTokenStore returns an empty in-memory token store.
func NewTokenStore() *TokenStore { return &TokenStore{} }

// Set stores token and rejects an empty credential.
func (s *TokenStore) Set(token AuthToken) error {
	if token.IsZero() {
		return fmt.Errorf("%w: refusing to store an empty token", ErrMissingToken)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = token
	return nil
}

// Get returns the stored token.
func (s *TokenStore) Get() (AuthToken, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.token.IsZero() {
		return AuthToken{}, ErrMissingToken
	}
	return s.token, nil
}

// Clear forgets the stored credential.
func (s *TokenStore) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = AuthToken{}
}
