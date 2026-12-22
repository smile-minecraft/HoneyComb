// Package remote connects the mobile companion to honeycombd: endpoint policy,
// the pairing exchange, and the device credential store.
//
// The transport itself is honeycomb/pkg/client: the companion is an ordinary
// remote client of the daemon gateway (POST /rpc, GET /ws, GET /healthz), so
// the phone and the desktop speak the same protocol. This package keeps the two
// things a phone needs on top of it: a strict endpoint policy that accepts TLS
// unless the operator opted into a loopback test endpoint, and a credential
// store that never writes the device token anywhere the platform does not
// protect.
package remote

import "errors"

// LastSeqParam is the query parameter that asks the gateway event stream to
// replay every event the client has not applied yet.
const LastSeqParam = "last_seq"

// Sentinel errors returned by this package.
var (
	ErrInvalidEndpoint        = errors.New("remote: invalid endpoint")
	ErrInsecureEndpoint       = errors.New("remote: plaintext endpoint rejected")
	ErrMissingToken           = errors.New("remote: pairing credential missing")
	ErrSecretStoreUnavailable = errors.New("remote: platform secure storage is unavailable")
	ErrTooManyAttempts        = errors.New("remote: too many wrong pairing codes")
)
