package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// StoredDevice is one paired device as it is persisted. The credential itself
// never reaches the file: only the SHA-256 hash of the token is kept, exactly
// like the in-memory Device, so a leaked file cannot be replayed as a token.
type StoredDevice struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
	Revoked   bool      `json:"revoked"`
	TokenHash string    `json:"tokenHash"`
}

// DeviceStore is the durable side of the pairing manager. A manager without a
// store keeps its devices in memory only, which is what tests and embedded
// servers that pair nothing use.
type DeviceStore interface {
	// Load returns every persisted device. A missing store reports an empty
	// list and a nil error.
	Load() ([]StoredDevice, error)
	// Save replaces the persisted device list with devices.
	Save(devices []StoredDevice) error
}

// deviceFileVersion is the schema version of the device file. A file of another
// version is refused rather than misread.
const deviceFileVersion = 1

// deviceFileMode is the permission bits of the device file: readable and
// writable by the owner only.
const deviceFileMode = 0o600

// deviceFile is the on-disk document of paired devices.
type deviceFile struct {
	Version int            `json:"version"`
	Devices []StoredDevice `json:"devices"`
}

// ErrDeviceStore reports a device store that could not be read or written.
var ErrDeviceStore = errors.New("gateway: device store failed")

// FileDeviceStore keeps the paired devices in one JSON file. Every write goes
// to a temporary file created with mode 0600 and is renamed over the target,
// so a crash or a power loss leaves either the old file or the new one, never
// a half written list of devices.
type FileDeviceStore struct {
	path string
}

// NewFileDeviceStore returns a store backed by the JSON file at path.
func NewFileDeviceStore(path string) *FileDeviceStore {
	return &FileDeviceStore{path: path}
}

// Path returns the file the store reads and writes.
func (s *FileDeviceStore) Path() string { return s.path }

// Load reads every persisted device. A file that does not exist yet is an
// empty store, not an error: a daemon that never paired a device starts clean.
func (s *FileDeviceStore) Load() ([]StoredDevice, error) {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: read %s: %v", ErrDeviceStore, s.path, err)
	}
	var doc deviceFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%w: parse %s: %v", ErrDeviceStore, s.path, err)
	}
	if doc.Version != deviceFileVersion {
		return nil, fmt.Errorf("%w: %s has version %d, want %d", ErrDeviceStore, s.path, doc.Version, deviceFileVersion)
	}
	devices := make([]StoredDevice, 0, len(doc.Devices))
	for _, stored := range doc.Devices {
		if !validStoredDevice(stored) {
			// A record that could not authenticate anything is dropped instead of
			// ending the whole boot: the rest of the paired devices keep working,
			// and the dropped one has to pair again.
			continue
		}
		stored.ID = strings.TrimSpace(stored.ID)
		stored.Name = strings.TrimSpace(stored.Name)
		stored.TokenHash = strings.ToLower(strings.TrimSpace(stored.TokenHash))
		devices = append(devices, stored)
	}
	return devices, nil
}

// validStoredDevice reports whether a persisted record carries the identifiers
// and the hash a device needs to authenticate. A token hash that is not a
// SHA-256 digest could never match a token, so such a record is refused.
func validStoredDevice(stored StoredDevice) bool {
	if strings.TrimSpace(stored.ID) == "" || strings.TrimSpace(stored.Name) == "" {
		return false
	}
	raw, err := hex.DecodeString(strings.TrimSpace(stored.TokenHash))
	if err != nil || len(raw) != sha256.Size {
		return false
	}
	return true
}

// Save atomically replaces the persisted device list. The temporary file lives
// in the same directory as the target, so the rename never crosses a file
// system boundary.
func (s *FileDeviceStore) Save(devices []StoredDevice) error {
	if s.path == "" {
		return fmt.Errorf("%w: the store has no path", ErrDeviceStore)
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("%w: create %s: %v", ErrDeviceStore, dir, err)
	}
	payload, err := json.MarshalIndent(deviceFile{Version: deviceFileVersion, Devices: devices}, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: encode devices: %v", ErrDeviceStore, err)
	}
	payload = append(payload, '\n')
	file, err := os.CreateTemp(dir, ".devices-*.tmp")
	if err != nil {
		return fmt.Errorf("%w: create temporary file in %s: %v", ErrDeviceStore, dir, err)
	}
	temp := file.Name()
	// The temporary file is created 0600 by os.CreateTemp already; the chmod
	// keeps that guarantee if a umask or an earlier file said otherwise.
	if err := file.Chmod(deviceFileMode); err != nil {
		_ = file.Close()
		_ = os.Remove(temp)
		return fmt.Errorf("%w: set mode of %s: %v", ErrDeviceStore, temp, err)
	}
	if _, err := file.Write(payload); err != nil {
		_ = file.Close()
		_ = os.Remove(temp)
		return fmt.Errorf("%w: write %s: %v", ErrDeviceStore, temp, err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(temp)
		return fmt.Errorf("%w: sync %s: %v", ErrDeviceStore, temp, err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("%w: close %s: %v", ErrDeviceStore, temp, err)
	}
	if err := os.Rename(temp, s.path); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("%w: rename %s to %s: %v", ErrDeviceStore, temp, s.path, err)
	}
	// Persisting the directory entry survives a power loss between the rename
	// and the next write. A directory that cannot be synced (the platform keeps
	// no handle) does not undo the rename that already succeeded.
	if handle, err := os.Open(dir); err == nil {
		_ = handle.Sync()
		_ = handle.Close()
	}
	return nil
}
