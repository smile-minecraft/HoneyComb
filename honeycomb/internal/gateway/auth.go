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
	ErrInvalidCode     = errors.New("gateway: invalid pairing code")
	ErrExpiredCode     = errors.New("gateway: pairing code expired")
	ErrTooManyAttempts = errors.New("gateway: too many wrong pairing codes")
	ErrInvalidToken    = errors.New("gateway: invalid device token")
	ErrRevokedToken    = errors.New("gateway: device token revoked")
	ErrDeviceNotFound  = errors.New("gateway: device not found")
	ErrEmptyCode       = errors.New("gateway: pairing code is empty")
)

// DefaultPairingTTL is the lifetime of a one-time pairing code.
const DefaultPairingTTL = 5 * time.Minute

// DefaultMaxAttempts is how many wrong pairing codes a manager accepts inside
// one attempt window before it refuses every exchange for the rest of the
// window. Eight digits are 100 million codes; without a bound a device on the
// same network could walk them inside one code lifetime.
const DefaultMaxAttempts = 8

// DefaultAttemptWindow is the period wrong pairing codes are counted over. It
// matches the default code lifetime, so a lockout that starts when the first
// wrong code arrives ends no later than the codes minted before it.
const DefaultAttemptWindow = DefaultPairingTTL

// DefaultMaxGlobalAttempts is how many wrong pairing codes every source
// together may spend inside one attempt window. Counting per source alone does
// not bound a caller that reaches the daemon from many addresses, so a second,
// much higher ceiling caps the work a pairing endpoint does in one window. It is
// far above DefaultMaxAttempts on purpose: reaching it takes dozens of sources,
// which no honest client does, so one source walking the space cannot lock the
// others out before the per-source bound stops it.
const DefaultMaxGlobalAttempts = DefaultMaxAttempts * 32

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
	// Store persists the paired devices. Nil keeps them in memory only, so they
	// die with the process.
	Store DeviceStore
	// MaxAttempts bounds the wrong pairing codes one network source may spend
	// inside AttemptWindow. Zero means DefaultMaxAttempts; a negative value
	// disables the bound.
	MaxAttempts int
	// MaxGlobalAttempts bounds the wrong pairing codes every source together may
	// spend inside AttemptWindow. Zero means DefaultMaxGlobalAttempts, and a
	// negative value disables the bound. It is the backstop for a caller that
	// spreads its guesses over many addresses, so it is far above MaxAttempts.
	MaxGlobalAttempts int
	// AttemptWindow is the period wrong attempts are counted over. Zero means
	// DefaultAttemptWindow.
	AttemptWindow time.Duration
	// OnRevoke is told about every revoked device id after the revocation took
	// effect. It runs without the manager lock held, so a listener may call back
	// into the manager.
	OnRevoke func(deviceID string)
}

type pendingCode struct {
	deviceName string
	expiresAt  time.Time
}

// attemptCounter counts the wrong pairing codes of one attempt window. The
// window starts with the first wrong code it counts; a counter whose window has
// passed counts nothing at all.
type attemptCounter struct {
	count int
	start time.Time
}

// expired reports whether the window the counter belongs to has passed at now.
func (c attemptCounter) expired(now time.Time, window time.Duration) bool {
	return c.count > 0 && now.Sub(c.start) >= window
}

// blocked reports whether the counter already used up limit at now.
func (c attemptCounter) blocked(now time.Time, window time.Duration, limit int) bool {
	return limit > 0 && c.count >= limit && !c.expired(now, window)
}

// countFailure adds one wrong code at now, starting a new window when none is
// running. The caller holds the manager lock.
func (c *attemptCounter) countFailure(now time.Time, window time.Duration) {
	if c.count == 0 || c.expired(now, window) {
		*c = attemptCounter{start: now}
	}
	c.count++
}

// PairingManager issues short-lived one-time pairing codes, exchanges them
// for high-entropy device credentials, and authenticates / revokes devices.
// It is safe for concurrent use.
type PairingManager struct {
	mu       sync.Mutex
	ttl      time.Duration
	now      func() time.Time
	store    DeviceStore
	onRevoke func(deviceID string)

	maxAttempts       int
	maxGlobalAttempts int
	attemptWindow     time.Duration
	// failures counts the wrong codes of each network source inside the attempt
	// window and globalAttempts counts them over every source together. A
	// source's counter is cleared by its own successful exchange, and every
	// counter restarts once its window has passed.
	failures       map[string]*attemptCounter
	globalAttempts attemptCounter

	// saveMu orders the writes of the store. It is taken before mu, so the
	// devices a write carries are never older than those of the write before it:
	// a pairing that saves late cannot bring a revoked device back.
	saveMu sync.Mutex

	codes   map[string]*pendingCode // keyed by SHA-256 of the code
	devices map[string]*Device      // keyed by device ID
	byHash  map[string]string       // token SHA-256 hex -> device ID
}

// NewPairingManager returns a manager with the default 5 minute code TTL and
// no persistence.
func NewPairingManager() *PairingManager {
	manager, _ := NewPairingManagerWithOptions(PairingOptions{})
	return manager
}

// NewPairingManagerWithOptions returns a manager customised by opts and
// restores the devices of opts.Store. A store that cannot be read is an error:
// a manager that silently forgot every paired device would look like a
// revocation to every phone.
func NewPairingManagerWithOptions(opts PairingOptions) (*PairingManager, error) {
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = DefaultPairingTTL
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	maxAttempts := opts.MaxAttempts
	switch {
	case maxAttempts == 0:
		maxAttempts = DefaultMaxAttempts
	case maxAttempts < 0:
		maxAttempts = 0
	}
	maxGlobalAttempts := opts.MaxGlobalAttempts
	switch {
	case maxGlobalAttempts == 0:
		maxGlobalAttempts = DefaultMaxGlobalAttempts
	case maxGlobalAttempts < 0:
		maxGlobalAttempts = 0
	}
	window := opts.AttemptWindow
	if window <= 0 {
		window = DefaultAttemptWindow
	}
	m := &PairingManager{
		ttl:               ttl,
		now:               now,
		store:             opts.Store,
		onRevoke:          opts.OnRevoke,
		maxAttempts:       maxAttempts,
		maxGlobalAttempts: maxGlobalAttempts,
		attemptWindow:     window,
		failures:          make(map[string]*attemptCounter),
		codes:             make(map[string]*pendingCode),
		devices:           make(map[string]*Device),
		byHash:            make(map[string]string),
	}
	if opts.Store != nil {
		stored, err := opts.Store.Load()
		if err != nil {
			return nil, err
		}
		for _, record := range stored {
			dev := &Device{
				ID:        record.ID,
				Name:      record.Name,
				CreatedAt: record.CreatedAt,
				Revoked:   record.Revoked,
				tokenHash: record.TokenHash,
			}
			m.devices[dev.ID] = dev
			m.byHash[dev.tokenHash] = dev.ID
		}
	}
	return m, nil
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

	m.mu.Lock()
	now := m.now()
	// A code nobody redeemed before its lifetime ran out is dead either way, so
	// minting one sweeps the dead ones out: an operator who pairs a phone every
	// day would otherwise leave a code behind for every attempt.
	m.pruneExpiredCodes(now)
	expiresAt := now.Add(m.ttl)
	m.codes[hashToken(code)] = &pendingCode{deviceName: name, expiresAt: expiresAt}
	m.mu.Unlock()
	return code, expiresAt, nil
}

// pruneExpiredCodes drops every pending code whose lifetime ran out. The caller
// holds the lock.
func (m *PairingManager) pruneExpiredCodes(now time.Time) {
	for key, pending := range m.codes {
		if now.After(pending.expiresAt) {
			delete(m.codes, key)
		}
	}
}

// reserveAttempt records one exchange attempt from source and reports whether it
// may go ahead. When the wrong codes of the current window reached the limit of
// that source, the source is refused until its window ends, so a valid code
// minted before the lockout cannot be redeemed by the guesser either — and,
// because the count belongs to the source, one caller walking the code space
// never closes pairing for the source of an honest phone. The global ceiling
// stops a caller that spreads its guesses over many sources.
//
// The caller holds the lock and passes source through unchanged; an exchange
// without one shares the empty source, which is how a local caller that has no
// remote address is counted.
func (m *PairingManager) reserveAttempt(source string) error {
	if m.maxAttempts <= 0 && m.maxGlobalAttempts <= 0 {
		return nil
	}
	now := m.now()
	// A source that reached its limit is refused outright, and the other
	// sources keep pairing until the global ceiling is reached.
	if counter, ok := m.failures[source]; ok && counter.blocked(now, m.attemptWindow, m.maxAttempts) {
		return ErrTooManyAttempts
	}
	if m.globalAttempts.blocked(now, m.attemptWindow, m.maxGlobalAttempts) {
		return ErrTooManyAttempts
	}
	return nil
}

// recordFailure counts one wrong code against source and against every source
// together. The window starts with the first wrong code of each counter.
func (m *PairingManager) recordFailure(source string) {
	now := m.now()
	if m.maxAttempts > 0 {
		m.pruneFailures(now)
		counter, ok := m.failures[source]
		if !ok {
			counter = &attemptCounter{}
			m.failures[source] = counter
		}
		counter.countFailure(now, m.attemptWindow)
	}
	if m.maxGlobalAttempts > 0 {
		m.globalAttempts.countFailure(now, m.attemptWindow)
	}
}

// pruneFailures forgets the sources whose attempt window has passed, so a caller
// that comes from a new address every time cannot grow the map for good. The
// caller holds the lock.
func (m *PairingManager) pruneFailures(now time.Time) {
	for source, counter := range m.failures {
		if counter.expired(now, m.attemptWindow) {
			delete(m.failures, source)
		}
	}
}

// clearFailures resets the wrong-code counter of source after it redeemed a
// code. The global counter keeps what it counted: a success proves one code,
// not that the other sources are honest.
func (m *PairingManager) clearFailures(source string) {
	delete(m.failures, source)
}

// Exchange trades a valid pairing code for a new device credential. The code
// is single-use: replaying it, or using it after expiry, is rejected and the
// device name recorded at code creation wins over deviceName when empty.
//
// Wrong codes are counted. Once the count of a source reaches MaxAttempts
// inside AttemptWindow, that source's exchanges are refused with
// ErrTooManyAttempts until its window ends; the same holds for every source
// together at MaxGlobalAttempts. A caller with no network address of its own
// shares one count (see ExchangeFrom).
func (m *PairingManager) Exchange(code, deviceName string) (string, Device, error) {
	return m.ExchangeFrom("", code, deviceName)
}

// ExchangeFrom is Exchange for one network source: the wrong codes are counted
// per source, so a caller that walks the code space from one address is locked
// out on its own without taking pairing away from every other address, while
// MaxGlobalAttempts still bounds what all of them spend together. An empty
// source counts as one shared source, which is what a local caller without a
// remote address uses.
func (m *PairingManager) ExchangeFrom(source, code, deviceName string) (string, Device, error) {
	source = strings.TrimSpace(source)
	code = strings.TrimSpace(code)
	if code == "" {
		return "", Device{}, ErrEmptyCode
	}
	key := hashToken(code)

	m.mu.Lock()
	if err := m.reserveAttempt(source); err != nil {
		m.mu.Unlock()
		return "", Device{}, err
	}
	pending, ok := m.codes[key]
	if !ok {
		m.recordFailure(source)
		m.mu.Unlock()
		return "", Device{}, ErrInvalidCode
	}
	delete(m.codes, key)
	if m.now().After(pending.expiresAt) {
		m.recordFailure(source)
		m.mu.Unlock()
		return "", Device{}, ErrExpiredCode
	}
	name := strings.TrimSpace(deviceName)
	if name == "" {
		name = pending.deviceName
	}
	m.clearFailures(source)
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
	paired := *dev
	m.mu.Unlock()

	if err := m.persist(); err != nil {
		// A credential that is not on disk would stop working on the next boot
		// without the operator knowing, so the device is forgotten again.
		m.mu.Lock()
		delete(m.devices, dev.ID)
		delete(m.byHash, dev.tokenHash)
		m.mu.Unlock()
		return "", Device{}, err
	}
	return token, paired, nil
}

// records snapshots the paired devices for the store. The caller holds the lock.
func (m *PairingManager) records() []StoredDevice {
	records := make([]StoredDevice, 0, len(m.devices))
	for _, dev := range m.devices {
		records = append(records, StoredDevice{
			ID:        dev.ID,
			Name:      dev.Name,
			CreatedAt: dev.CreatedAt,
			Revoked:   dev.Revoked,
			TokenHash: dev.tokenHash,
		})
	}
	sortStoredDevices(records)
	return records
}

// persist writes the devices as they are now when a store is configured. The
// caller does not hold the lock.
func (m *PairingManager) persist() error {
	if m.store == nil {
		return nil
	}
	m.saveMu.Lock()
	defer m.saveMu.Unlock()
	m.mu.Lock()
	records := m.records()
	m.mu.Unlock()
	return m.store.Save(records)
}

// sortStoredDevices orders the persisted devices oldest first and by id, so the
// file does not change its shape between two saves of the same devices.
func sortStoredDevices(records []StoredDevice) {
	sort.Slice(records, func(i, j int) bool {
		if records[i].CreatedAt.Equal(records[j].CreatedAt) {
			return records[i].ID < records[j].ID
		}
		return records[i].CreatedAt.Before(records[j].CreatedAt)
	})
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

// Revoke immediately invalidates every credential of the given device and
// closes what the device still has open through the OnRevoke listener. The
// token hash remains indexed so Authenticate classifies revoked tokens as
// ErrRevokedToken rather than ErrInvalidToken.
//
// Revocation takes effect in memory first. A store that cannot be written is
// reported so the operator knows the device has to be revoked again after the
// next boot.
func (m *PairingManager) Revoke(deviceID string) error {
	m.mu.Lock()
	dev, ok := m.devices[deviceID]
	if !ok {
		m.mu.Unlock()
		return ErrDeviceNotFound
	}
	dev.Revoked = true
	listener := m.onRevoke
	m.mu.Unlock()

	persistErr := m.persist()
	if listener != nil {
		listener(deviceID)
	}
	return persistErr
}

// AddRevokeListener registers another callback told about every revocation.
// It exists for the gateway servers, which close the live streams of a device
// the pairing manager already knows about, while the manager itself has no idea
// what a stream is.
func (m *PairingManager) AddRevokeListener(fn func(deviceID string)) {
	if fn == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	previous := m.onRevoke
	m.onRevoke = func(deviceID string) {
		if previous != nil {
			previous(deviceID)
		}
		fn(deviceID)
	}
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
