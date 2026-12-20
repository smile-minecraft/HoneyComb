// Package session connects the companion controller to a honeycombd broker:
// it validates the pairing endpoint and credential through internal/remote,
// feeds the reconnecting event stream into the internal/app controller, and
// downloads approval diffs under the same transport policy.
package session

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/remote"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// MaxDiffBytes bounds one downloaded diff.
const MaxDiffBytes = 4 << 20

// Errors of this package.
var (
	ErrNoController = errors.New("session: controller is required")
	ErrDiffTooLarge = errors.New("session: diff is larger than the download limit")
	ErrDiffURL      = errors.New("session: invalid diff link")
)

// Config is one pairing with a broker.
type Config struct {
	// Endpoint is the broker event stream address, https:// or wss://.
	Endpoint string
	// Policy decides which endpoints are accepted. The zero value rejects
	// every plaintext endpoint.
	Policy remote.Policy
	// SessionID and Secret are the pairing credential. They stay in memory.
	SessionID string
	Secret    string
	// HTTPClient carries the stream and the diff downloads. Nil uses a client
	// that requires TLS 1.2 or newer.
	HTTPClient *http.Client
	// Backoff is the reconnect schedule. The zero value uses the defaults.
	Backoff remote.Backoff
}

// Hooks observe the session. They run on the stream goroutine; a nil hook is
// skipped.
type Hooks struct {
	// OnApplied is called after an event changed the controller.
	OnApplied func(protocol.Event)
	// OnState is called on every connection state transition.
	OnState func(remote.ConnectionState)
	// OnApplyError is called when an event could not be applied. The stream
	// keeps running: one malformed card must not hide every later update.
	OnApplyError func(protocol.Event, error)
	// OnSnapshot is called after a GenUI snapshot replaced the surfaces the
	// controller holds, as on the first pairing and after a broker boot change.
	OnSnapshot func(protocol.GenUISnapshot)
	// OnSnapshotError is called when a GenUI snapshot could not be refetched,
	// after an event the phone could not place or after a broker boot change.
	OnSnapshotError func(error)
}

// Session is one live pairing with a broker.
type Session struct {
	ctl      *app.Controller
	endpoint remote.Endpoint
	policy   remote.Policy
	tokens   *remote.TokenStore
	client   *http.Client
	rpc      *remote.RPCClient
	rec      *remote.Reconnector
	hooks    Hooks
	failed   atomic.Int64

	mu     sync.Mutex
	stream context.Context
}

// New validates the endpoint and the pairing credential and prepares the
// reconnecting stream. It does not connect until Run.
func New(ctl *app.Controller, cfg Config, hooks Hooks) (*Session, error) {
	if ctl == nil {
		return nil, ErrNoController
	}
	endpoint, err := remote.ValidateEndpoint(cfg.Endpoint, cfg.Policy)
	if err != nil {
		return nil, err
	}
	token, err := remote.NewAuthToken(cfg.SessionID, cfg.Secret)
	if err != nil {
		return nil, err
	}
	tokens := remote.NewTokenStore()
	if err := tokens.Set(token); err != nil {
		return nil, err
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}}
	}
	rpc, err := remote.NewRPCClient(endpoint, token, client)
	if err != nil {
		return nil, err
	}
	s := &Session{ctl: ctl, endpoint: endpoint, policy: cfg.Policy, tokens: tokens, client: client, rpc: rpc, hooks: hooks}
	opts := []remote.Option{
		remote.WithBackoff(cfg.Backoff),
		remote.WithHandler(s.apply),
		remote.WithBootProbe(s.probeBoot),
		remote.WithBootReset(s.onBootReset),
	}
	if hooks.OnState != nil {
		opts = append(opts, remote.WithStateObserver(hooks.OnState))
	}
	s.rec, err = remote.NewReconnector(remote.NewHTTPTransport(client), endpoint, token, opts...)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// Endpoint returns the validated broker endpoint.
func (s *Session) Endpoint() remote.Endpoint { return s.endpoint }

// Run keeps the event stream alive until ctx ends. It returns nil when ctx
// ends and an error when the reconnect schedule gave up.
func (s *Session) Run(ctx context.Context) error {
	s.mu.Lock()
	s.stream = ctx
	s.mu.Unlock()
	s.primeGenUI(ctx)
	return s.rec.Run(ctx)
}

// streamContext returns the context Run was called with, so a snapshot refetch
// started by the event handler ends with the stream.
func (s *Session) streamContext() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stream
}

// Stats returns the stream counters.
func (s *Session) Stats() remote.Stats { return s.rec.Stats() }

// ApplyErrors returns how many events could not be applied.
func (s *Session) ApplyErrors() int64 { return s.failed.Load() }

// apply hands one stream event to the controller.
func (s *Session) apply(event protocol.Event) error {
	if err := s.ctl.ApplyEvent(event); err != nil {
		s.failed.Add(1)
		if s.hooks.OnApplyError != nil {
			s.hooks.OnApplyError(event, err)
		}
		if genui.IsResync(err) {
			// A patch the phone can not place on the revision it holds: only a
			// fresh snapshot says which side of the surface drifted.
			s.resync()
		}
		return nil
	}
	if s.hooks.OnApplied != nil {
		s.hooks.OnApplied(event)
	}
	return nil
}

// FetchDiff downloads the unified diff behind an approval card's link. A
// relative link resolves against the broker endpoint. The link must pass the
// same transport policy as the endpoint, and the pairing credential is sent
// only to the broker's own origin.
func (s *Session) FetchDiff(ctx context.Context, rawURL string) (string, error) {
	target, sameOrigin, err := s.resolveDiffURL(rawURL)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return "", fmt.Errorf("session: build diff request: %w", err)
	}
	req.Header.Set("Accept", "text/x-diff, text/plain")
	if sameOrigin {
		token, err := s.tokens.Get()
		if err != nil {
			return "", err
		}
		header, err := token.AuthorizationHeader()
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", header)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("session: download diff: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("session: download diff: unexpected status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxDiffBytes+1))
	if err != nil {
		return "", fmt.Errorf("session: read diff: %w", err)
	}
	if len(body) > MaxDiffBytes {
		return "", ErrDiffTooLarge
	}
	return string(body), nil
}

// resolveDiffURL resolves a diff link against the endpoint and checks it
// against the transport policy.
func (s *Session) resolveDiffURL(rawURL string) (url.URL, bool, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return url.URL{}, false, fmt.Errorf("%w: empty", ErrDiffURL)
	}
	ref, err := url.Parse(trimmed)
	if err != nil {
		return url.URL{}, false, fmt.Errorf("%w: %v", ErrDiffURL, err)
	}
	base := s.endpoint.StreamURL(0)
	resolved := base.ResolveReference(ref)
	resolved.Fragment = ""
	validated, err := remote.ValidateEndpoint(resolved.String(), s.policy)
	if err != nil {
		return url.URL{}, false, err
	}
	target := validated.StreamURL(0)
	same := strings.EqualFold(target.Scheme, base.Scheme) && strings.EqualFold(target.Host, base.Host)
	return target, same, nil
}
