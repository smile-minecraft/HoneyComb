package gateway

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newSourceManager returns a manager that accepts two wrong codes per source and
// three over every source together inside one minute.
func newSourceManager(t *testing.T, clock *testClock, perSource, global int) *PairingManager {
	t.Helper()
	manager, err := NewPairingManagerWithOptions(PairingOptions{
		TTL:               10 * time.Minute,
		Now:               clock.now,
		MaxAttempts:       perSource,
		MaxGlobalAttempts: global,
		AttemptWindow:     time.Minute,
	})
	if err != nil {
		t.Fatalf("new pairing manager: %v", err)
	}
	return manager
}

func TestPairingLockoutBelongsToOneSource(t *testing.T) {
	clock := &testClock{at: time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)}
	manager := newSourceManager(t, clock, 2, DefaultMaxGlobalAttempts)
	code, _, err := manager.CreatePairingCode("phone")
	if err != nil {
		t.Fatalf("create code: %v", err)
	}

	// One caller walks the code space from one address.
	for i := 0; i < 2; i++ {
		if _, _, err := manager.ExchangeFrom("203.0.113.9", "00000000", ""); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("wrong code %d err = %v, want ErrInvalidCode", i, err)
		}
	}
	// That address is locked out, even with the code the operator minted.
	if _, _, err := manager.ExchangeFrom("203.0.113.9", code, ""); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("exchange from the locked source err = %v, want ErrTooManyAttempts", err)
	}

	// A phone on another address is untouched: the guesses spent the count of
	// the guesser, not of everybody.
	token, device, err := manager.ExchangeFrom("198.51.100.7", code, "")
	if err != nil {
		t.Fatalf("exchange from another source: %v", err)
	}
	if device.Name != "phone" {
		t.Fatalf("device name = %q, want phone", device.Name)
	}
	if got, err := manager.Authenticate(token); err != nil || got.ID != device.ID {
		t.Fatalf("authenticate = %+v, %v", got, err)
	}
}

func TestPairingGlobalCeilingStopsEverySource(t *testing.T) {
	clock := &testClock{at: time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)}
	manager := newSourceManager(t, clock, 4, 3)
	code, _, err := manager.CreatePairingCode("phone")
	if err != nil {
		t.Fatalf("create code: %v", err)
	}

	// Three sources spend one wrong code each: no source is near its own bound,
	// but the ceiling of every source together is reached.
	for _, source := range []string{"203.0.113.1", "203.0.113.2", "203.0.113.3"} {
		if _, _, err := manager.ExchangeFrom(source, "00000000", ""); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("wrong code from %s err = %v, want ErrInvalidCode", source, err)
		}
	}
	if _, _, err := manager.ExchangeFrom("198.51.100.7", code, ""); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("exchange after the global ceiling err = %v, want ErrTooManyAttempts", err)
	}

	// The ceiling belongs to its window: once that passed, pairing is open again.
	clock.advance(2 * time.Minute)
	if _, _, err := manager.ExchangeFrom("198.51.100.7", code, ""); err != nil {
		t.Fatalf("exchange after the window: %v", err)
	}
}

// TestPairingCountsTheRemoteAddressOfTheCall pins the source of an exchange to
// the address the request arrived from: the port of the connection is not part
// of it, so a caller cannot ask for a fresh count by reconnecting.
func TestPairingCountsTheRemoteAddressOfTheCall(t *testing.T) {
	clock := &testClock{at: time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)}
	manager := newSourceManager(t, clock, 2, DefaultMaxGlobalAttempts)
	srv, err := NewServer(ServerConfig{Events: NewMemoryEventSource(), Pairing: manager, RequireAuth: true})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	handler := srv.Handler()
	code, _, err := manager.CreatePairingCode("phone")
	if err != nil {
		t.Fatalf("create code: %v", err)
	}

	exchange := func(remote, code string) (int, rpcEnvelope) {
		t.Helper()
		body := `{"jsonrpc":"2.0","id":1,"method":"pairing.exchange","params":{"code":"` + code + `"}}`
		req := httptest.NewRequest(http.MethodPost, "/rpc", strings.NewReader(body))
		req.RemoteAddr = remote
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var env rpcEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode the answer %q: %v", rec.Body.String(), err)
		}
		return rec.Code, env
	}

	for i := 0; i < 2; i++ {
		if status, env := exchange("203.0.113.9:41000", "00000000"); status != http.StatusUnauthorized || env.Error == nil {
			t.Fatalf("wrong code %d = %d %+v, want 401 of an error", i, status, env)
		}
	}
	// The same address from a new port is the same source.
	if status, _ := exchange("203.0.113.9:41001", code); status != http.StatusUnauthorized {
		t.Fatalf("exchange from the locked source = %d, want 401", status)
	}
	// Another address is not.
	status, env := exchange("198.51.100.7:52000", code)
	if status != http.StatusOK || env.Error != nil {
		t.Fatalf("exchange from another source = %d %+v, want 200", status, env)
	}
}

func TestPairingMintDropsTheExpiredCodes(t *testing.T) {
	clock := &testClock{at: time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)}
	manager, err := NewPairingManagerWithOptions(PairingOptions{
		TTL: time.Minute,
		Now: clock.now,
	})
	if err != nil {
		t.Fatalf("new pairing manager: %v", err)
	}
	stale, _, err := manager.CreatePairingCode("old phone")
	if err != nil {
		t.Fatalf("create the first code: %v", err)
	}
	fresh, _, err := manager.CreatePairingCode("second old phone")
	if err != nil {
		t.Fatalf("create the second code: %v", err)
	}

	// Both codes live out their lifetime and nobody redeems them.
	clock.advance(2 * time.Minute)
	current, _, err := manager.CreatePairingCode("phone")
	if err != nil {
		t.Fatalf("create code: %v", err)
	}

	manager.mu.Lock()
	pending := len(manager.codes)
	manager.mu.Unlock()
	if pending != 1 {
		t.Fatalf("pending codes after minting one = %d, want the one live code", pending)
	}
	for _, expired := range []string{stale, fresh} {
		if _, _, err := manager.Exchange(expired, ""); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("exchange of an expired code err = %v, want ErrInvalidCode", err)
		}
	}
	if _, _, err := manager.Exchange(current, ""); err != nil {
		t.Fatalf("exchange of the live code: %v", err)
	}
}
