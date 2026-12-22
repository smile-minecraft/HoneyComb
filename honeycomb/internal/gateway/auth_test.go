package gateway

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestPairingExchangeAuthenticateRevoke(t *testing.T) {
	pm := NewPairingManager()
	code, expiresAt, err := pm.CreatePairingCode("phone")
	if err != nil {
		t.Fatalf("create code: %v", err)
	}
	if len(code) != 8 {
		t.Fatalf("code = %q, want 8 digits", code)
	}
	if until := time.Until(expiresAt); until <= 0 || until > DefaultPairingTTL {
		t.Fatalf("expiry = %v, want within %v", expiresAt, DefaultPairingTTL)
	}

	token, dev, err := pm.Exchange(code, "")
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	if token == "" || dev.ID == "" || dev.Name != "phone" {
		t.Fatalf("token/device = %q %+v", token, dev)
	}

	// One-time use: replaying the same code must fail.
	if _, _, err := pm.Exchange(code, "phone"); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("replay exchange err = %v, want ErrInvalidCode", err)
	}

	got, err := pm.Authenticate(token)
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if got.ID != dev.ID {
		t.Fatalf("authenticated device = %s, want %s", got.ID, dev.ID)
	}
	if _, err := pm.Authenticate("hcb_" + strings.Repeat("0", 64)); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("bogus token err = %v, want ErrInvalidToken", err)
	}

	// No plaintext credential anywhere in the stored / listed state.
	stored := ""
	pm.mu.Lock()
	for _, d := range pm.devices {
		stored = d.tokenHash
	}
	pm.mu.Unlock()
	if stored == "" || stored == token || strings.Contains(stored, token) {
		t.Fatalf("stored credential looks like plaintext token")
	}
	listed, err := json.Marshal(pm.ListDevices())
	if err != nil {
		t.Fatalf("marshal devices: %v", err)
	}
	if strings.Contains(string(listed), token) {
		t.Fatalf("device list leaks the token")
	}
	if len(pm.ListDevices()) != 1 {
		t.Fatalf("devices = %d, want 1", len(pm.ListDevices()))
	}

	// Revocation takes effect immediately.
	if err := pm.Revoke(dev.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := pm.Authenticate(token); !errors.Is(err, ErrRevokedToken) {
		t.Fatalf("authenticate after revoke err = %v, want ErrRevokedToken", err)
	}
	if err := pm.Revoke("dev_missing"); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("revoke missing err = %v, want ErrDeviceNotFound", err)
	}
}

func TestPairingCodeExpiry(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	pm, err := NewPairingManagerWithOptions(PairingOptions{
		TTL: time.Minute,
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("new pairing manager: %v", err)
	}
	code, _, err := pm.CreatePairingCode("tablet")
	if err != nil {
		t.Fatalf("create code: %v", err)
	}
	now = now.Add(2 * time.Minute)
	if _, _, err := pm.Exchange(code, "tablet"); !errors.Is(err, ErrExpiredCode) {
		t.Fatalf("expired exchange err = %v, want ErrExpiredCode", err)
	}
	// Expired codes are destroyed too: a second attempt is simply invalid.
	if _, _, err := pm.Exchange(code, "tablet"); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("second expired exchange err = %v, want ErrInvalidCode", err)
	}
}

func TestPairingRejectsUnknownAndEmptyCodes(t *testing.T) {
	pm := NewPairingManager()
	if _, _, err := pm.Exchange("", "x"); !errors.Is(err, ErrEmptyCode) {
		t.Fatalf("empty code err = %v, want ErrEmptyCode", err)
	}
	if _, _, err := pm.Exchange("00000000", "x"); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("unknown code err = %v, want ErrInvalidCode", err)
	}
	if _, err := pm.Authenticate(""); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("empty token err = %v, want ErrInvalidToken", err)
	}
}
