// Package remote implements the HoneyComb mobile companion transport: endpoint
// validation, in-memory pairing credentials, and a reconnecting event stream
// that resumes from the last sequence number the client applied.
//
// The companion client never spawns local workers. It talks only to a
// honeycombd broker inside the operator network, so every endpoint must be TLS
// protected unless the operator explicitly enables a loopback test endpoint.
package remote

import "errors"

// LastSeqParam is the query parameter that asks the broker to replay every
// event the client has not applied yet.
const LastSeqParam = "last_seq"

// Sentinel errors returned by this package.
var (
	ErrInvalidEndpoint  = errors.New("remote: invalid endpoint")
	ErrInsecureEndpoint = errors.New("remote: plaintext endpoint rejected")
	ErrMissingToken     = errors.New("remote: pairing credential missing")
	ErrNoTransport      = errors.New("remote: transport is required")
	ErrStreamClosed     = errors.New("remote: stream closed")
	ErrHandlerFailed    = errors.New("remote: event handler failed")
)
