package client

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// MethodPairingHint reports the address a device should dial to reach this
// daemon, so a pairing code and the address it is used with come from one
// place. It is served on the trusted local socket alone: a device that arrived
// through the listener never learns how it is addressed from outside.
const MethodPairingHint = "pairing.hint"

// PairingHint is the answer of pairing.hint: the external address a device
// dials and the loopback address the daemon actually serves.
//
// PairingAddress is a hint and nothing else. The daemon keeps listening on
// loopback and keeps refusing every origin but its own, so telling a phone
// which address to dial never widens what the daemon accepts.
type PairingHint struct {
	// PairingAddress is the external address a device dials, in host:port form.
	// Empty when this daemon was not told one.
	PairingAddress string `json:"pairingAddress,omitempty"`
	// ListenAddress is the loopback address the authenticated listener serves,
	// and is empty when the listener is not bound right now.
	ListenAddress string `json:"listenAddress,omitempty"`
	// Listening reports whether the authenticated listener is bound right now.
	Listening bool `json:"listening"`
	// Note explains what the pairing address is, in the words a screen shows.
	Note string `json:"note,omitempty"`
}

// PairConfig configures the unauthenticated pairing exchange with honeycombd.
type PairConfig struct {
	// BaseURL is the daemon origin, for example https://hive.example:7788.
	BaseURL string
	// Code is the one-time pairing code the daemon showed. It is sent once
	// and never stored by the client.
	Code string
	// DeviceName names this device in the paired device list the daemon shows.
	DeviceName string
	// AllowInsecureLoopback accepts a plaintext http://127.0.0.1 or ::1
	// origin for loopback tests. Shipping callers leave it false.
	AllowInsecureLoopback bool
	// HTTPClient overrides the built client. Nil builds one that requires TLS
	// 1.2 or newer.
	HTTPClient *http.Client
	// Timeout bounds the exchange. Zero uses DefaultTimeout.
	Timeout time.Duration
}

// Pair trades a one-time pairing code for a device credential.
//
// It is the only request a device makes before it holds a token: it sends
// nothing but the code and the device name to the validated daemon origin, and
// the answer carries the token exactly once. A plaintext origin is refused
// unless it is an explicit loopback address and the caller opted in.
func Pair(ctx context.Context, cfg PairConfig) (PairingResult, error) {
	base, err := remoteBaseFromURL(cfg.BaseURL, cfg.AllowInsecureLoopback)
	if err != nil {
		return PairingResult{}, err
	}
	code := strings.TrimSpace(cfg.Code)
	if code == "" {
		return PairingResult{}, fmt.Errorf("%w: pairing code is required", ErrInvalidConfig)
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = httpClientFor(nil, cfg.Timeout)
	}
	transport := newRPCTransport(httpClient, base+"/rpc", "")
	baseRPC := &rpcBase{call: transport.call}
	result, err := baseRPC.PairingExchange(ctx, code, cfg.DeviceName)
	if err != nil {
		return PairingResult{}, err
	}
	if strings.TrimSpace(result.Token) == "" {
		return PairingResult{}, fmt.Errorf("%w: the daemon answered no device token", ErrRPC)
	}
	return result, nil
}
