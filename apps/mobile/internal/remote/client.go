package remote

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// PairOptions configure one pairing exchange with a broker.
type PairOptions struct {
	// Endpoint is the validated broker endpoint.
	Endpoint Endpoint
	// Code is the one-time pairing code honeycombd shows. It is sent once and
	// is never stored.
	Code string
	// DeviceName names this phone in the device list honeycombd shows.
	DeviceName string
	// HTTPClient overrides the built client. Nil uses a client that requires
	// TLS 1.2 or newer.
	HTTPClient *http.Client
	// Timeout bounds the exchange. Zero uses the client default.
	Timeout time.Duration
}

// Pair trades a one-time pairing code for the device credential. Only the
// validated endpoint origin is contacted, and only the code is sent.
func Pair(ctx context.Context, opts PairOptions) (AuthToken, client.PairingResult, error) {
	if opts.Endpoint.IsZero() {
		return AuthToken{}, client.PairingResult{}, fmt.Errorf("%w: endpoint is required", ErrInvalidEndpoint)
	}
	if !opts.Endpoint.Secure && !opts.Endpoint.Loopback {
		return AuthToken{}, client.PairingResult{}, fmt.Errorf("%w: %q", ErrInsecureEndpoint, opts.Endpoint.String())
	}
	code := strings.TrimSpace(opts.Code)
	if code == "" {
		return AuthToken{}, client.PairingResult{}, fmt.Errorf("%w: pairing code is required", ErrMissingToken)
	}
	result, err := client.Pair(ctx, client.PairConfig{
		BaseURL:               opts.Endpoint.HTTPBase(),
		Code:                  code,
		DeviceName:            opts.DeviceName,
		AllowInsecureLoopback: insecureLoopbackAllowed(opts.Endpoint),
		HTTPClient:            opts.HTTPClient,
		Timeout:               opts.Timeout,
	})
	if err != nil {
		if isTooManyAttempts(err) {
			return AuthToken{}, client.PairingResult{}, fmt.Errorf("%w: %w", ErrTooManyAttempts, err)
		}
		return AuthToken{}, client.PairingResult{}, err
	}
	token, err := NewAuthToken(result.Token)
	if err != nil {
		return AuthToken{}, client.PairingResult{}, fmt.Errorf("remote: the broker answered no device token: %w", err)
	}
	return token, result, nil
}

// DialOptions configure the honeycombd client of one paired device.
type DialOptions struct {
	// Endpoint is the validated broker endpoint.
	Endpoint Endpoint
	// Token is the device credential pairing issued.
	Token AuthToken
	// HTTPClient overrides the built client. Nil uses a client that requires
	// TLS 1.2 or newer.
	HTTPClient *http.Client
	// Reconnect controls how the event stream retries a dropped connection.
	Reconnect client.ReconnectPolicy
}

// NewClient returns the honeycombd client of a paired device. Every request
// and the event stream travel to the validated endpoint origin with the device
// token, so the instance hands out no path that bypasses the endpoint policy.
func NewClient(opts DialOptions) (*client.RemoteClient, error) {
	if opts.Endpoint.IsZero() {
		return nil, fmt.Errorf("%w: endpoint is required", ErrInvalidEndpoint)
	}
	if !opts.Endpoint.Secure && !opts.Endpoint.Loopback {
		return nil, fmt.Errorf("%w: %q", ErrInsecureEndpoint, opts.Endpoint.String())
	}
	if opts.Token.IsZero() {
		return nil, fmt.Errorf("%w: pair with a pairing code first", ErrMissingToken)
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = newHTTPClient()
	}
	return client.NewRemoteClient(client.RemoteConfig{
		BaseURL:               opts.Endpoint.HTTPBase(),
		Token:                 opts.Token.secret,
		AllowInsecureLoopback: insecureLoopbackAllowed(opts.Endpoint),
		HTTPClient:            httpClient,
		Reconnect:             opts.Reconnect,
	})
}

// gatewayTooManyAttempts is the message honeycombd answers when a device has
// guessed too many wrong pairing codes inside one attempt window. The gateway
// reports it as an unauthorized RPC error, so the text is what tells the
// lockout apart from a wrong code.
const gatewayTooManyAttempts = "too many wrong pairing codes"

// isTooManyAttempts reports whether err is the gateway lockout of a device
// that tried too many wrong pairing codes.
func isTooManyAttempts(err error) bool {
	return errors.Is(err, client.ErrUnauthorized) && strings.Contains(err.Error(), gatewayTooManyAttempts)
}

// insecureLoopbackAllowed reports whether the client may dial the plaintext
// loopback endpoint. A TLS endpoint never needs the exemption.
func insecureLoopbackAllowed(endpoint Endpoint) bool {
	return endpoint.Loopback && !endpoint.Secure
}

// newHTTPClient returns the client the companion dials with: TLS 1.2 or newer,
// and no other relaxation.
func newHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}},
	}
}
