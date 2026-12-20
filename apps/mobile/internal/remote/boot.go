package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Gateway routes the companion uses beside the event stream. The companion
// endpoint already names the broker origin, so the routes are resolved on that
// same origin and inherit its TLS policy: a plaintext endpoint is refused here
// exactly as it is for the stream.
const (
	// RPCPath is the JSON-RPC route of the honeycombd gateway.
	RPCPath = "/rpc"
	// BootPath is the liveness probe that names the broker boot.
	BootPath = "/healthz"
)

// GatewayURL returns the broker origin of the companion endpoint with the given
// route. The wss and ws schemes map to https and http, because the gateway
// serves HTTP on the origin the stream is reached through. Credentials, query
// and fragment of the stream address never travel to another route.
func (e Endpoint) GatewayURL(path string) url.URL {
	target := e.URL
	switch strings.ToLower(target.Scheme) {
	case "wss":
		target.Scheme = "https"
	case "ws":
		target.Scheme = "http"
	}
	target.Path = path
	target.RawQuery = ""
	target.Fragment = ""
	target.User = nil
	return target
}

// BootURL returns the health probe of the broker origin.
func (e Endpoint) BootURL() url.URL { return e.GatewayURL(BootPath) }

// RPCURL returns the gateway RPC route of the broker origin.
func (e Endpoint) RPCURL() url.URL { return e.GatewayURL(RPCPath) }

// BootReset names one observed change of the broker boot.
type BootReset struct {
	// PreviousBootID is the boot the cursor belonged to. It is empty for the
	// first boot the companion ever observed.
	PreviousBootID string
	// BootID is the boot the broker reports now.
	BootID string
}

// BootProbe asks the broker which boot its event sequence numbers belong to.
// An empty boot id means the broker can not tell, and the cursor is kept.
type BootProbe func(ctx context.Context) (string, error)

// BootResetFunc is told about a boot change, after the cursor was rewound and
// before the next stream is opened. The companion refetches genui.snapshot
// here, because the artifacts of the previous boot are gone.
type BootResetFunc func(ctx context.Context, reset BootReset) error

// WithBootProbe registers the probe that names the broker boot. Without one
// the reconnect loop keeps its cursor across reconnects, as a broker that does
// not tag its events would require.
func WithBootProbe(probe BootProbe) Option {
	return func(r *Reconnector) { r.bootProbe = probe }
}

// WithBootReset registers a callback that runs after a boot change rewound the
// cursor. An error from the callback does not stop the stream: the cursor is
// already rewound, so the next session replays from the first event of the new
// boot.
func WithBootReset(reset BootResetFunc) Option {
	return func(r *Reconnector) { r.bootReset = reset }
}

// observeBoot probes the broker boot and rewinds the cursor when the boot
// changed. It reports whether the cursor was rewound, so a caller can tell a
// fresh subscription from a rebound one.
//
// Sequence numbers restart on every broker boot, so a cursor from the previous
// boot would silently skip events. protocol.ShouldResetEventCursor is the
// single rule that decides it, and a rejected probe leaves the cursor alone:
// a flaky health probe must never replay the whole log.
func (r *Reconnector) observeBoot(ctx context.Context) bool {
	probe := r.bootProbe
	if probe == nil {
		return false
	}
	observed, err := probe(ctx)
	observed = strings.TrimSpace(observed)
	if err != nil || observed == "" {
		return false
	}
	r.mu.Lock()
	known := r.bootID
	r.bootID = observed
	reset := protocol.ShouldResetEventCursor(known, observed)
	if reset {
		r.lastSeq = 0
		r.bootResets++
	}
	r.mu.Unlock()
	if !reset {
		return false
	}
	if r.bootReset != nil {
		_ = r.bootReset(ctx, BootReset{PreviousBootID: known, BootID: observed})
	}
	return true
}

// BootID returns the broker boot the reconnect loop last observed.
func (r *Reconnector) BootID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.bootID
}

// pingResult is the health probe answer of the honeycombd gateway.
type pingResult struct {
	OK     bool   `json:"ok"`
	BootID string `json:"bootId,omitempty"`
}

// BootID reads the broker boot id from the gateway health probe. It is the
// default BootProbe of a companion session: the probe runs on the validated
// endpoint origin, carries the pairing credential, and is bounded by the client
// timeout.
func (c *RPCClient) BootID(ctx context.Context) (string, error) {
	target := c.endpoint.BootURL()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return "", fmt.Errorf("remote: build boot probe: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	if err := c.authorize(request); err != nil {
		return "", err
	}
	response, err := c.client.Do(request)
	if err != nil {
		return "", fmt.Errorf("remote: boot probe: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusUnauthorized {
		return "", ErrUnauthorized
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("remote: boot probe: unexpected status %d", response.StatusCode)
	}
	var ping pingResult
	decoder := json.NewDecoder(io.LimitReader(response.Body, maxRPCResponseBytes))
	if err := decoder.Decode(&ping); err != nil {
		return "", fmt.Errorf("remote: decode boot probe: %w", err)
	}
	return ping.BootID, nil
}
