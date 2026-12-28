package daemonlink

import (
	"context"
	"strings"
	"time"
)

// JSON-RPC methods of the Mobile Companion: the loopback listener a paired
// phone reaches the daemon on, and the pairing codes and devices behind it.
// The two listener methods are served on the trusted local socket alone, so a
// paired device can never move the listener it arrived on. A honeycombd that
// predates these methods answers "method not found", which callers detect with
// IsMethodNotFound instead of treating it as a failure.
const (
	// MethodRemoteGatewayGet reports the remote listener setting of the daemon.
	MethodRemoteGatewayGet = "remoteGateway.get"
	// MethodRemoteGatewaySet switches the remote listener on or off, or moves
	// it to another loopback address, without restarting the daemon.
	MethodRemoteGatewaySet = "remoteGateway.set"
	// MethodPairingCreate mints a one-time pairing code.
	MethodPairingCreate = "pairing.create"
	// MethodPairingList lists the paired devices.
	MethodPairingList = "pairing.list"
	// MethodPairingRevoke revokes a paired device.
	MethodPairingRevoke = "pairing.revoke"
)

// DefaultRemoteGatewayAddress is the loopback address the daemon serves the
// remote listener on when no address is stored.
const DefaultRemoteGatewayAddress = "127.0.0.1:7727"

// RemoteGatewayStatus is the answer of remoteGateway.get and remoteGateway.set:
// the stored switch, the address the listener serves on and whether it is
// bound right now.
type RemoteGatewayStatus struct {
	// Enabled is the stored switch: whether the next boot serves the remote
	// listener. A daemon started with the -addr flag reports that listener
	// instead, together with ManagedByFlag.
	Enabled bool `json:"enabled"`
	// Address is the stored loopback address the listener serves on.
	Address string `json:"address"`
	// Listening tells whether the listener is bound right now.
	Listening bool `json:"listening"`
	// ListenAddr is the address that is actually bound, which is the stored
	// address with its port filled in when that one asked for any free port.
	ListenAddr string `json:"listenAddr,omitempty"`
	// ManagedByFlag tells that this boot took the address from the -addr flag,
	// so the switch can not be moved while the daemon runs.
	ManagedByFlag bool `json:"managedByFlag,omitempty"`
}

// ServeAddress is the loopback address the listener serves on: the address it
// bound when it is listening, else the stored one, else the daemon default.
func (s RemoteGatewayStatus) ServeAddress() string {
	if addr := strings.TrimSpace(s.ListenAddr); addr != "" {
		return addr
	}
	if addr := strings.TrimSpace(s.Address); addr != "" {
		return addr
	}
	return DefaultRemoteGatewayAddress
}

// RemoteGatewayUpdate is the payload of remoteGateway.set. An empty Address
// selects the address the daemon defaults to.
type RemoteGatewayUpdate struct {
	Enabled bool   `json:"enabled"`
	Address string `json:"address,omitempty"`
}

// PairingCode is the one-time code pairing.create minted, the device name it
// was minted for and when it stops being usable. Only the hash of the code is
// kept by the daemon: this answer is the one time it is ever readable.
type PairingCode struct {
	Code       string    `json:"code"`
	DeviceName string    `json:"deviceName,omitempty"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

// UsableAt reports whether the code is still a code the daemon accepts.
func (c PairingCode) UsableAt(now time.Time) bool {
	return c.Code != "" && c.ExpiresAt.After(now)
}

// PairedDevice is one device pairing.list reports. The credential itself is
// never part of the answer: the daemon keeps only its hash, so a leaked device
// list can not be replayed as a token.
type PairedDevice struct {
	ID        string    `json:"id"`
	Name      string    `json:"name,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	Revoked   bool      `json:"revoked,omitempty"`
}

// Title names the device for a list row, falling back to its identifier.
func (d PairedDevice) Title() string {
	if name := strings.TrimSpace(d.Name); name != "" {
		return name
	}
	return d.ID
}

// RemoteGatewayGet reports the remote listener of the daemon.
func (l *Link) RemoteGatewayGet(ctx context.Context) (RemoteGatewayStatus, error) {
	raw, err := l.roundTrip(ctx, MethodRemoteGatewayGet, nil)
	if err != nil {
		return RemoteGatewayStatus{}, err
	}
	return decodeObject[RemoteGatewayStatus](raw, "gateway", "status", "result")
}

// RemoteGatewaySet switches the remote listener on or off, or moves it to
// another loopback address, and returns what the daemon serves from then on.
func (l *Link) RemoteGatewaySet(ctx context.Context, update RemoteGatewayUpdate) (RemoteGatewayStatus, error) {
	raw, err := l.roundTrip(ctx, MethodRemoteGatewaySet, update)
	if err != nil {
		return RemoteGatewayStatus{}, err
	}
	return decodeObject[RemoteGatewayStatus](raw, "gateway", "status", "result")
}

// PairingCreate mints a one-time pairing code for a device name. An empty name
// lets the daemon name the device itself.
func (l *Link) PairingCreate(ctx context.Context, name string) (PairingCode, error) {
	params := struct {
		Name string `json:"name,omitempty"`
	}{Name: strings.TrimSpace(name)}
	raw, err := l.roundTrip(ctx, MethodPairingCreate, params)
	if err != nil {
		return PairingCode{}, err
	}
	return decodeObject[PairingCode](raw, "pairing", "result")
}

// PairingList lists every paired device the daemon knows, revoked ones
// included: a revoked device stays in the list with its Revoked flag set.
func (l *Link) PairingList(ctx context.Context) ([]PairedDevice, error) {
	raw, err := l.roundTrip(ctx, MethodPairingList, nil)
	if err != nil {
		return nil, err
	}
	return decodeList[PairedDevice](raw, "devices", "items", "result")
}

// PairingRevoke revokes a paired device: every credential of it stops
// authenticating immediately.
func (l *Link) PairingRevoke(ctx context.Context, deviceID string) error {
	_, err := l.roundTrip(ctx, MethodPairingRevoke, map[string]string{"deviceId": strings.TrimSpace(deviceID)})
	return err
}
