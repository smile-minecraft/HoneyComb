package gateway

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"sync"
	"time"
)

// Pairing and authentication errors. Callers should match them with errors.Is.
var (
	ErrInvalidCode    = errors.New("gateway: invalid pairing code")
	ErrExpiredCode    = errors.New("gateway: pairing code expired")
	ErrInvalidToken   = errors.New("gateway: invalid device token")
	ErrRevokedToken   = errors.New("gateway: device token revoked")
	ErrDeviceNotFound = errors.New("gateway: device not found")
	ErrEmptyCode      = errors.New("gateway: pairing code is empty")
)

// DefaultPairingTTL is the lifetime of a one-time pairing code.
const DefaultPairingTTL = 5 * time.Minute

// Device is a paired remote device. The credential itself is never stored:
// only its SHA-256 hash is kept (see tokenHash), so a leaked device list
// cannot be replayed as a token.
type Device struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
	Revoked   bool      `json:"revoked"`

	tokenHash string
}

// PairingOptions customises a PairingManager.
type PairingOptions struct {
	// TTL is the pairing-code lifetime. Zero means DefaultPairingTTL.
	TTL time.Duration
	// Now supplies the current time; nil means time.Now.
	Now func() time.Time
}

type pendingCode struct {
	deviceName string
	expiresAt  time.Time
}

// PairingManager issues short-lived one-time pairing codes, exchanges them
// for high-entropy device credentials, and authenticates / revokes devices.
// It is safe for concurrent use.
type PairingManager struct {
	mu      sync.Mutex
	ttl     time.Duration
	now     func() time.Time
	codes   map[string]*pendingCode // keyed by SHA-256 of the code
	devices map[string]*Device      // keyed by device ID
	byHash  map[string]string       // token SHA-256 hex -> device ID
}

// NewPairingManager returns a manager with the default 5 minute code TTL.
func NewPairingManager() *PairingManager {
	return NewPairingManagerWithOptions(PairingOptions{})
}

// NewPairingManagerWithOptions returns a manager customised by opts.
func NewPairingManagerWithOptions(opts PairingOptions) *PairingManager {
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = DefaultPairingTTL
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &PairingManager{
		ttl:     ttl,
		now:     now,
		codes:   make(map[string]*pendingCode),
		devices: make(map[string]*Device),
		byHash:  make(map[string]string),
	}
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// CreatePairingCode generates a short-lived one-time numeric pairing code
// for deviceName. Only the SHA-256 of the code is retained, and the code is
// destroyed on first use or expiry.
func (m *PairingManager) CreatePairingCode(deviceName string) (string, time.Time, error) {
	name := strings.TrimSpace(deviceName)
	if name == "" {
		name = "unnamed device"
	}
	// Eight digits from crypto/rand.
	max := big.NewInt(100_000_000)
	n, err := rand.Int(rand.Reader, max)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("gateway: generate pairing code: %w", err)
	}
	code := fmt.Sprintf("%08d", n.Int64())
	expiresAt := m.now().Add(m.ttl)

	m.mu.Lock()
	m.codes[hashToken(code)] = &pendingCode{deviceName: name, expiresAt: expiresAt}
	m.mu.Unlock()
	return code, expiresAt, nil
}

// Exchange trades a valid pairing code for a new device credential. The code
// is single-use: replaying it, or using it after expiry, is rejected and the
// device name recorded at code creation wins over deviceName when empty.
func (m *PairingManager) Exchange(code, deviceName string) (string, Device, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return "", Device{}, ErrEmptyCode
	}
	key := hashToken(code)

	m.mu.Lock()
	pending, ok := m.codes[key]
	if !ok {
		m.mu.Unlock()
		return "", Device{}, ErrInvalidCode
	}
	delete(m.codes, key)
	if m.now().After(pending.expiresAt) {
		m.mu.Unlock()
		return "", Device{}, ErrExpiredCode
	}
	name := strings.TrimSpace(deviceName)
	if name == "" {
		name = pending.deviceName
	}
	m.mu.Unlock()

	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		return "", Device{}, fmt.Errorf("gateway: generate device id: %w", err)
	}
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return "", Device{}, fmt.Errorf("gateway: generate device token: %w", err)
	}
	token := "hcb_" + hex.EncodeToString(tokenBytes)
	dev := &Device{
		ID:        "dev_" + hex.EncodeToString(idBytes),
		Name:      name,
		CreatedAt: m.now(),
		tokenHash: hashToken(token),
	}

	m.mu.Lock()
	m.devices[dev.ID] = dev
	m.byHash[dev.tokenHash] = dev.ID
	snapshot := *dev
	m.mu.Unlock()
	return token, snapshot, nil
}

// Authenticate resolves a bearer token to its device. The comparison runs in
// constant time over the SHA-256 hashes so token bytes do not leak through
// timing.
func (m *PairingManager) Authenticate(token string) (Device, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return Device{}, ErrInvalidToken
	}
	candidate := hashToken(token)
	candidateBytes, err := hex.DecodeString(candidate)
	if err != nil {
		return Device{}, ErrInvalidToken
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.byHash[candidate]
	if !ok {
		return Device{}, ErrInvalidToken
	}
	dev, ok := m.devices[id]
	if !ok {
		return Device{}, ErrInvalidToken
	}
	storedBytes, derr := hex.DecodeString(dev.tokenHash)
	if derr != nil || subtle.ConstantTimeCompare(candidateBytes, storedBytes) != 1 {
		return Device{}, ErrInvalidToken
	}
	if dev.Revoked {
		return Device{}, ErrRevokedToken
	}
	return *dev, nil
}

// Revoke immediately invalidates every credential of the given device. The
// token hash remains indexed so Authenticate classifies revoked tokens as
// ErrRevokedToken rather than ErrInvalidToken.
func (m *PairingManager) Revoke(deviceID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	dev, ok := m.devices[deviceID]
	if !ok {
		return ErrDeviceNotFound
	}
	dev.Revoked = true
	return nil
}

// ListDevices returns a snapshot of all paired devices, oldest first.
func (m *PairingManager) ListDevices() []Device {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Device, 0, len(m.devices))
	for _, dev := range m.devices {
		out = append(out, *dev)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}
