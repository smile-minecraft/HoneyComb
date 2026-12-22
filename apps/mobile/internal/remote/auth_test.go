package remote

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestNewAuthTokenValidation(t *testing.T) {
	for _, raw := range []string{"", "   ", "\n\t"} {
		if _, err := NewAuthToken(raw); !errors.Is(err, ErrMissingToken) {
			t.Errorf("NewAuthToken(%q) error = %v, want %v", raw, err, ErrMissingToken)
		}
	}
	token, err := NewAuthToken("  device-token  ")
	if err != nil {
		t.Fatalf("NewAuthToken() error = %v", err)
	}
	if token.IsZero() {
		t.Fatal("NewAuthToken() returned the zero token")
	}
	header, err := token.AuthorizationHeader()
	if err != nil {
		t.Fatalf("AuthorizationHeader() error = %v", err)
	}
	if header != "Bearer device-token" {
		t.Errorf("AuthorizationHeader() = %q, want the trimmed bearer token", header)
	}
	var zero AuthToken
	if _, err := zero.AuthorizationHeader(); !errors.Is(err, ErrMissingToken) {
		t.Errorf("zero AuthorizationHeader() error = %v, want %v", err, ErrMissingToken)
	}
	if !zero.IsZero() || zero.String() != "AuthToken(empty)" {
		t.Errorf("zero token rendering = %q", zero.String())
	}
}

func TestAuthTokenRedactsSecret(t *testing.T) {
	token, err := NewAuthToken("device-token-secret")
	if err != nil {
		t.Fatalf("NewAuthToken() error = %v", err)
	}
	renderings := []string{
		token.String(),
		token.GoString(),
		fmt.Sprint(token),
		fmt.Sprintf("%v", token),
		fmt.Sprintf("%+v", token),
		fmt.Sprintf("%s", token),
		fmt.Sprintf("%#v", token),
	}
	for _, rendered := range renderings {
		if strings.Contains(rendered, "device-token-secret") {
			t.Errorf("rendering %q leaked the device token", rendered)
		}
	}
}

func TestMemoryTokenStorageKeepsCredentialInMemory(t *testing.T) {
	storage := NewMemoryTokenStorage()
	if _, err := storage.Load(); !errors.Is(err, ErrMissingToken) {
		t.Fatalf("Load() on empty storage error = %v, want %v", err, ErrMissingToken)
	}
	token, err := NewAuthToken("device-token-secret")
	if err != nil {
		t.Fatalf("NewAuthToken() error = %v", err)
	}
	if err := storage.Save(AuthToken{}); !errors.Is(err, ErrMissingToken) {
		t.Fatalf("Save(zero) error = %v, want %v", err, ErrMissingToken)
	}
	if err := storage.Save(token); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	loaded, err := storage.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded.String() == "" || loaded.IsZero() {
		t.Fatal("Load() returned the zero token after Save")
	}
	if err := storage.Clear(); err != nil {
		t.Fatalf("Clear() error = %v", err)
	}
	if _, err := storage.Load(); !errors.Is(err, ErrMissingToken) {
		t.Fatalf("Load() after Clear error = %v, want %v", err, ErrMissingToken)
	}
}

func TestMemoryTokenStorageIsConcurrencySafe(t *testing.T) {
	storage := NewMemoryTokenStorage()
	token, err := NewAuthToken("device-token-secret")
	if err != nil {
		t.Fatalf("NewAuthToken() error = %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			switch i % 3 {
			case 0:
				_ = storage.Save(token)
			case 1:
				_, _ = storage.Load()
			default:
				_ = storage.Clear()
			}
		}(i)
	}
	wg.Wait()
}

// fakeSecretBackend is an in-memory platform secure store for the tests.
type fakeSecretBackend struct {
	mu      sync.Mutex
	values  map[string][]byte
	err     error
	calls   int
	lastKey string
}

func newFakeSecretBackend() *fakeSecretBackend {
	return &fakeSecretBackend{values: map[string][]byte{}}
}

func (b *fakeSecretBackend) Set(key string, value []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	b.lastKey = key
	if b.err != nil {
		return b.err
	}
	b.values[key] = append([]byte(nil), value...)
	return nil
}

func (b *fakeSecretBackend) Get(key string) ([]byte, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	b.lastKey = key
	if b.err != nil {
		return nil, false, b.err
	}
	value, ok := b.values[key]
	if !ok {
		return nil, false, nil
	}
	return append([]byte(nil), value...), true, nil
}

func (b *fakeSecretBackend) Delete(key string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	b.lastKey = key
	if b.err != nil {
		return b.err
	}
	delete(b.values, key)
	return nil
}

func TestSecureTokenStorageRoundTripsThroughTheBackend(t *testing.T) {
	backend := newFakeSecretBackend()
	storage := NewSecureTokenStorage(backend, "device-token")
	if !storage.SecureStoreAvailable() {
		t.Fatal("SecureStoreAvailable() = false with a backend")
	}
	if storage.Persistent() {
		t.Fatal("Persistent() = true before any credential was saved")
	}
	token, err := NewAuthToken("device-token-secret")
	if err != nil {
		t.Fatalf("NewAuthToken() error = %v", err)
	}
	if err := storage.Save(token); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if !storage.Persistent() {
		t.Fatal("Persistent() = false after the backend accepted the credential")
	}
	if got := string(backend.values["device-token"]); got != "device-token-secret" {
		t.Errorf("stored backend value = %q, want the device token", got)
	}
	if err := storage.Clear(); err != nil {
		t.Fatalf("Clear() error = %v", err)
	}
	if _, ok := backend.values["device-token"]; ok {
		t.Error("Clear() left the credential in the backend")
	}

	other := NewSecureTokenStorage(backend, "device-token")
	if _, err := other.Load(); !errors.Is(err, ErrMissingToken) {
		t.Fatalf("Load() after Clear error = %v, want %v", err, ErrMissingToken)
	}
	_ = backend.Set("device-token", []byte("device-token-secret"))
	if _, err := other.Load(); err != nil {
		t.Fatalf("Load() from the backend error = %v", err)
	}
	if !other.Persistent() {
		t.Error("Persistent() = false after Load() read the backend")
	}
}

func TestSecureTokenStorageFallsBackToMemoryWhenUnavailable(t *testing.T) {
	backend := newFakeSecretBackend()
	backend.err = fmt.Errorf("no store here: %w", ErrSecretStoreUnavailable)
	storage := NewSecureTokenStorage(backend, "device-token")
	token, err := NewAuthToken("device-token-secret")
	if err != nil {
		t.Fatalf("NewAuthToken() error = %v", err)
	}
	if err := storage.Save(token); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if storage.Persistent() {
		t.Fatal("Persistent() = true on a platform without a secure store")
	}
	if len(backend.values) != 0 {
		t.Fatal("an unavailable backend kept a credential")
	}
	loaded, err := storage.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded.IsZero() {
		t.Fatal("Load() lost the in-memory credential of this run")
	}
	if storage.SecureStoreAvailable() {
		t.Fatal("SecureStoreAvailable() = true after the backend was unavailable")
	}
	if err := storage.Clear(); err != nil {
		t.Fatalf("Clear() error = %v", err)
	}
	if _, err := storage.Load(); !errors.Is(err, ErrMissingToken) {
		t.Fatalf("Load() after Clear error = %v, want %v", err, ErrMissingToken)
	}
}

func TestSecureTokenStorageReportsABackendFailure(t *testing.T) {
	backend := newFakeSecretBackend()
	backend.err = errors.New("keychain is locked")
	storage := NewSecureTokenStorage(backend, "device-token")
	token, err := NewAuthToken("device-token-secret")
	if err != nil {
		t.Fatalf("NewAuthToken() error = %v", err)
	}
	err = storage.Save(token)
	if err == nil {
		t.Fatal("Save() error = nil, want the backend failure")
	}
	if strings.Contains(err.Error(), "device-token-secret") {
		t.Errorf("Save() error leaked the token: %v", err)
	}
	if storage.Persistent() {
		t.Fatal("Persistent() = true after a failed backend write")
	}
	loaded, loadErr := storage.Load()
	if loadErr != nil || loaded.IsZero() {
		t.Fatalf("Load() after failed Save = %v, %v; want the in-memory credential", loaded, loadErr)
	}
}

func TestSecureTokenStorageWithoutABackendStaysInMemory(t *testing.T) {
	storage := NewSecureTokenStorage(nil, "device-token")
	if storage.SecureStoreAvailable() {
		t.Fatal("SecureStoreAvailable() = true without a backend")
	}
	token, err := NewAuthToken("device-token-secret")
	if err != nil {
		t.Fatalf("NewAuthToken() error = %v", err)
	}
	if err := storage.Save(token); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if storage.Persistent() {
		t.Fatal("Persistent() = true without a backend")
	}
	if _, err := storage.Load(); err != nil {
		t.Fatalf("Load() error = %v", err)
	}
}
