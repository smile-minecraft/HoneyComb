package remote

import (
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestNewAuthTokenValidation(t *testing.T) {
	cases := []struct {
		name      string
		sessionID string
		secret    string
		wantErr   bool
	}{
		{name: "valid", sessionID: "pairing-session", secret: "credential-token"},
		{name: "empty session", secret: "credential-token", wantErr: true},
		{name: "empty secret", sessionID: "pairing-session", wantErr: true},
		{name: "blank fields", sessionID: "  ", secret: "  ", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			token, err := NewAuthToken(tc.sessionID, tc.secret)
			if tc.wantErr {
				if !errors.Is(err, ErrMissingToken) {
					t.Fatalf("NewAuthToken error = %v, want %v", err, ErrMissingToken)
				}
				if !token.IsZero() {
					t.Fatal("rejected credential must not be usable")
				}
				return
			}
			if err != nil {
				t.Fatalf("NewAuthToken unexpected error: %v", err)
			}
			if token.SessionID() != tc.sessionID {
				t.Fatalf("SessionID = %q, want %q", token.SessionID(), tc.sessionID)
			}
			if token.IsZero() {
				t.Fatal("valid credential reported as empty")
			}
		})
	}
}

func TestAuthTokenRedactsSecret(t *testing.T) {
	const secret = "credential-token-value"
	token, err := NewAuthToken("pairing-session", secret)
	if err != nil {
		t.Fatalf("NewAuthToken: %v", err)
	}
	for _, rendered := range []string{token.String(), token.GoString()} {
		if strings.Contains(rendered, secret) {
			t.Fatalf("rendering %q leaked the pairing secret", rendered)
		}
		if !strings.Contains(rendered, "redacted") {
			t.Fatalf("rendering %q does not announce the redaction", rendered)
		}
	}
	if rendered := (AuthToken{}).String(); rendered != "AuthToken(empty)" {
		t.Fatalf("empty token renders as %q", rendered)
	}
}

func TestAuthTokenAuthorizationHeader(t *testing.T) {
	if _, err := (AuthToken{}).AuthorizationHeader(); !errors.Is(err, ErrMissingToken) {
		t.Fatalf("empty token header error = %v, want %v", err, ErrMissingToken)
	}
	token, err := NewAuthToken("pairing-session", "credential-token")
	if err != nil {
		t.Fatalf("NewAuthToken: %v", err)
	}
	header, err := token.AuthorizationHeader()
	if err != nil {
		t.Fatalf("AuthorizationHeader: %v", err)
	}
	if header != "Bearer credential-token" {
		t.Fatalf("AuthorizationHeader = %q", header)
	}
}

func TestTokenStoreKeepsCredentialInMemory(t *testing.T) {
	store := NewTokenStore()
	if _, err := store.Get(); !errors.Is(err, ErrMissingToken) {
		t.Fatalf("empty store Get error = %v, want %v", err, ErrMissingToken)
	}
	if err := store.Set(AuthToken{}); !errors.Is(err, ErrMissingToken) {
		t.Fatalf("Set(empty) error = %v, want %v", err, ErrMissingToken)
	}
	token, err := NewAuthToken("pairing-session", "credential-token")
	if err != nil {
		t.Fatalf("NewAuthToken: %v", err)
	}
	if err := store.Set(token); err != nil {
		t.Fatalf("Set: %v", err)
	}
	got, err := store.Get()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != token {
		t.Fatalf("Get returned %q, want %q", got, token)
	}
	store.Clear()
	if _, err := store.Get(); !errors.Is(err, ErrMissingToken) {
		t.Fatalf("Get after Clear error = %v, want %v", err, ErrMissingToken)
	}
}

func TestTokenStoreIsConcurrencySafe(t *testing.T) {
	store := NewTokenStore()
	token, err := NewAuthToken("pairing-session", "credential-token")
	if err != nil {
		t.Fatalf("NewAuthToken: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := store.Set(token); err != nil {
				t.Errorf("Set: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := store.Get(); err != nil && !errors.Is(err, ErrMissingToken) {
				t.Errorf("Get: %v", err)
			}
		}()
	}
	wg.Wait()
}
