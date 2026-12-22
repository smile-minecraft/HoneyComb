package llm

// This file implements the "Sign in with ChatGPT" OAuth 2.0 authentication
// flow used by Codex: an authorization code grant protected by PKCE (S256), a
// loopback only callback listener, an exchange and refresh client, a
// single-flight token source and an atomic 0600 token file store.
//
// Only the Codex / ChatGPT subscription is authenticated here. Every other
// consumer subscription (Claude Pro/Max, Google AI Plan) goes through ACP and
// must not be added to this file.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Public defaults of the first party Sign in with ChatGPT client.
//
// The client identifier is a public PKCE client id, not a secret: a PKCE
// client proves possession of the code verifier instead of presenting a
// client secret, so no secret is stored or shipped here.
const (
	// CodexOAuthDefaultAuthorizeURL is the authorization endpoint a browser is
	// sent to.
	CodexOAuthDefaultAuthorizeURL = "https://auth.openai.com/oauth/authorize"
	// CodexOAuthDefaultTokenURL exchanges an authorization code and refreshes
	// access tokens.
	CodexOAuthDefaultTokenURL = "https://auth.openai.com/oauth/token"
	// CodexOAuthDefaultClientID is the public client id of the Codex CLI.
	CodexOAuthDefaultClientID = "app_EMoamEEZ73f0CkXaXp7hrann"
	// CodexOAuthDefaultScope is the scope set requested by the Codex flow.
	CodexOAuthDefaultScope = "openid profile email offline_access"
)

// Tuning constants of the Codex OAuth flow.
const (
	// codexOAuthLoopbackHost is the only address the callback listener binds.
	// An ephemeral port on 127.0.0.1 is unreachable from any other machine.
	codexOAuthLoopbackHost = "127.0.0.1"
	// codexOAuthDefaultRedirectHost is the default redirect URI host. Only
	// loopback hosts are accepted anywhere in this file.
	codexOAuthDefaultRedirectHost = "127.0.0.1"
	// codexOAuthDefaultCallbackPath is the default redirect URI path.
	codexOAuthDefaultCallbackPath = "/auth/callback"
	// codexOAuthDefaultRefreshSkew refreshes a token this long before expiry.
	codexOAuthDefaultRefreshSkew = 2 * time.Minute
	// codexOAuthDefaultCallbackTimeout bounds how long a login waits for the
	// browser redirect.
	codexOAuthDefaultCallbackTimeout = 5 * time.Minute
	// codexOAuthDefaultTokenTTL is used when the token endpoint omits
	// expires_in.
	codexOAuthDefaultTokenTTL = time.Hour
	// codexOAuthDefaultHTTPTimeout bounds one token request when the caller
	// supplies no HTTP client.
	codexOAuthDefaultHTTPTimeout = 60 * time.Second
	// codexOAuthRefreshTimeout bounds one background refresh request.
	codexOAuthRefreshTimeout = 60 * time.Second
	// codexOAuthShutdownGrace lets the callback handler flush its response
	// before the listener is torn down.
	codexOAuthShutdownGrace = 5 * time.Second

	// codexOAuthVerifierBytes of entropy encode to 43 base64url characters,
	// the minimum PKCE code verifier length.
	codexOAuthVerifierBytes = 32
	// codexOAuthVerifierMinLen and codexOAuthVerifierMaxLen are the PKCE code
	// verifier length bounds of RFC 7636.
	codexOAuthVerifierMinLen = 43
	codexOAuthVerifierMaxLen = 128
	// codexOAuthStateBytes of entropy encode to a 43 character CSRF state.
	codexOAuthStateBytes = 32

	// codexOAuthPKCEMethodS256 is the only accepted code challenge method.
	codexOAuthPKCEMethodS256 = "S256"

	// codexOAuthMaxResponseBytes caps how much of a token response is read.
	codexOAuthMaxResponseBytes = 1 << 20
	// codexOAuthMaxTokenFileBytes caps how much of a token file is read.
	codexOAuthMaxTokenFileBytes = 1 << 20
	// codexOAuthMaxErrorDetail caps the detail echoed into an error message.
	codexOAuthMaxErrorDetail = 160

	// codexOAuthTokenFilePerm is the only mode a token file may carry: the
	// owner reads and writes, nobody else reads.
	codexOAuthTokenFilePerm = 0o600
	// codexOAuthDirPerm is the mode of a token directory the store creates.
	codexOAuthDirPerm = 0o700
	// codexOAuthTokenFileVersion is the schema version of the token file.
	codexOAuthTokenFileVersion = 1

	// codexOAuthRedacted replaces every secret in formatted output.
	codexOAuthRedacted = "[REDACTED]"
)

// Errors reported by the Codex OAuth flow. No error ever carries an access
// token, a refresh token, an ID token, an authorization code or a code
// verifier.
var (
	// ErrCodexOAuthConfig reports an unusable configuration or input.
	ErrCodexOAuthConfig = errors.New("llm: invalid codex oauth configuration")
	// ErrCodexOAuthDenied reports an authorization error returned by the
	// service, for example access_denied.
	ErrCodexOAuthDenied = errors.New("llm: codex oauth authorization denied")
	// ErrCodexOAuthCallback reports a callback listener failure, a timeout or
	// a redirect without an authorization code.
	ErrCodexOAuthCallback = errors.New("llm: codex oauth callback failed")
	// ErrCodexOAuthExchange reports a failed authorization code exchange.
	ErrCodexOAuthExchange = errors.New("llm: codex oauth token exchange failed")
	// ErrCodexOAuthRefresh reports a failed token refresh.
	ErrCodexOAuthRefresh = errors.New("llm: codex oauth token refresh failed")
	// ErrCodexOAuthTokenFile reports an unreadable, unsafe or unwritable token
	// file.
	ErrCodexOAuthTokenFile = errors.New("llm: codex oauth token file")
	// ErrCodexOAuthNoCredential reports a token source that holds neither a
	// valid access token nor a refresh token.
	ErrCodexOAuthNoCredential = errors.New("llm: codex oauth has no usable credential")
	// ErrCodexOAuthEntropy reports that crypto/rand could not be read.
	ErrCodexOAuthEntropy = errors.New("llm: codex oauth entropy source failed")
)

// CodexOAuthConfig configures the Sign in with ChatGPT OAuth 2.0 PKCE flow.
//
// NewCodexOAuth applies the defaults documented per field and rejects any
// configuration that could weaken the flow, so the endpoints may be pointed at
// a test server while the loopback and https rules stay enforced.
type CodexOAuthConfig struct {
	// AuthorizeURL is the authorization endpoint a browser is sent to. It must
	// use https unless it points at a loopback test server.
	AuthorizeURL string
	// TokenURL exchanges an authorization code and refreshes tokens. It must
	// use https unless it points at a loopback test server.
	TokenURL string
	// ClientID identifies the public PKCE client.
	ClientID string
	// Scopes are the OAuth scopes to request. Entries are split on whitespace
	// and empty ones are dropped. Empty uses CodexOAuthDefaultScope.
	Scopes []string
	// RedirectHost is the host of the redirect URI. Only 127.0.0.1 and
	// localhost are accepted. Empty uses 127.0.0.1. The callback listener
	// always binds 127.0.0.1 on an ephemeral port whatever host is configured.
	RedirectHost string
	// CallbackPath is the path of the redirect URI. It must be absolute. Empty
	// uses /auth/callback.
	CallbackPath string
	// CallbackTimeout bounds how long Login or Wait waits for the browser
	// redirect. Zero uses five minutes.
	CallbackTimeout time.Duration
	// HTTPClient overrides the HTTP client of the token endpoint. Nil uses a
	// client with a sixty second timeout.
	HTTPClient *http.Client
	// RefreshSkew refreshes a token this long before it expires. Zero uses two
	// minutes, negative is rejected.
	RefreshSkew time.Duration
	// Now overrides the clock. Nil uses time.Now.
	Now func() time.Time
}

// DefaultCodexOAuthConfig returns the production Sign in with ChatGPT
// configuration. Tests override the two endpoints (and nothing else) with an
// httptest server.
func DefaultCodexOAuthConfig() CodexOAuthConfig {
	return CodexOAuthConfig{
		AuthorizeURL:    CodexOAuthDefaultAuthorizeURL,
		TokenURL:        CodexOAuthDefaultTokenURL,
		ClientID:        CodexOAuthDefaultClientID,
		Scopes:          strings.Fields(CodexOAuthDefaultScope),
		RedirectHost:    codexOAuthDefaultRedirectHost,
		CallbackPath:    codexOAuthDefaultCallbackPath,
		CallbackTimeout: codexOAuthDefaultCallbackTimeout,
		RefreshSkew:     codexOAuthDefaultRefreshSkew,
		HTTPClient:      &http.Client{Timeout: codexOAuthDefaultHTTPTimeout},
		Now:             time.Now,
	}
}

// normalized returns a validated deep copy of c with defaults applied.
func (c CodexOAuthConfig) normalized() (CodexOAuthConfig, error) {
	cfg := c

	cfg.AuthorizeURL = strings.TrimSpace(cfg.AuthorizeURL)
	if cfg.AuthorizeURL == "" {
		return CodexOAuthConfig{}, fmt.Errorf("%w: authorize url is required", ErrCodexOAuthConfig)
	}
	if err := validateCodexEndpoint(cfg.AuthorizeURL, "authorize"); err != nil {
		return CodexOAuthConfig{}, err
	}

	cfg.TokenURL = strings.TrimSpace(cfg.TokenURL)
	if cfg.TokenURL == "" {
		return CodexOAuthConfig{}, fmt.Errorf("%w: token url is required", ErrCodexOAuthConfig)
	}
	if err := validateCodexEndpoint(cfg.TokenURL, "token"); err != nil {
		return CodexOAuthConfig{}, err
	}

	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	if cfg.ClientID == "" {
		return CodexOAuthConfig{}, fmt.Errorf("%w: client id is required", ErrCodexOAuthConfig)
	}
	if strings.ContainsAny(cfg.ClientID, " \t\r\n") {
		return CodexOAuthConfig{}, fmt.Errorf("%w: client id must not contain whitespace", ErrCodexOAuthConfig)
	}

	scopes := make([]string, 0, len(c.Scopes))
	for _, entry := range c.Scopes {
		scopes = append(scopes, strings.Fields(entry)...)
	}
	if len(scopes) == 0 {
		scopes = strings.Fields(CodexOAuthDefaultScope)
	}
	cfg.Scopes = scopes

	host, err := validateCodexRedirectHost(cfg.RedirectHost)
	if err != nil {
		return CodexOAuthConfig{}, err
	}
	cfg.RedirectHost = host

	cfg.CallbackPath = strings.TrimSpace(cfg.CallbackPath)
	if cfg.CallbackPath == "" {
		cfg.CallbackPath = codexOAuthDefaultCallbackPath
	}
	if !strings.HasPrefix(cfg.CallbackPath, "/") || strings.ContainsAny(cfg.CallbackPath, "?#") {
		return CodexOAuthConfig{}, fmt.Errorf("%w: callback path must be an absolute path without query or fragment", ErrCodexOAuthConfig)
	}

	if cfg.CallbackTimeout < 0 {
		return CodexOAuthConfig{}, fmt.Errorf("%w: callback timeout must not be negative", ErrCodexOAuthConfig)
	}
	if cfg.CallbackTimeout == 0 {
		cfg.CallbackTimeout = codexOAuthDefaultCallbackTimeout
	}

	if cfg.RefreshSkew < 0 {
		return CodexOAuthConfig{}, fmt.Errorf("%w: refresh skew must not be negative", ErrCodexOAuthConfig)
	}
	if cfg.RefreshSkew == 0 {
		cfg.RefreshSkew = codexOAuthDefaultRefreshSkew
	}

	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: codexOAuthDefaultHTTPTimeout}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}

	return cfg, nil
}

// scopeString returns the space separated scope parameter.
func (c CodexOAuthConfig) scopeString() string {
	return strings.Join(c.Scopes, " ")
}

// codexIsLoopbackHostname reports whether host names this machine.
func codexIsLoopbackHostname(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// validateCodexRedirectHost accepts only the two loopback hosts the callback
// listener can serve.
func validateCodexRedirectHost(host string) (string, error) {
	h := strings.ToLower(strings.TrimSpace(host))
	switch h {
	case "":
		return codexOAuthDefaultRedirectHost, nil
	case "127.0.0.1", "localhost":
		return h, nil
	default:
		return "", fmt.Errorf("%w: redirect host %q must be loopback (127.0.0.1 or localhost)", ErrCodexOAuthConfig, host)
	}
}

// validateCodexEndpoint rejects endpoints that are not https, except for a
// loopback test server which may use plain http. The endpoint itself is never
// echoed into the error.
func validateCodexEndpoint(raw, label string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("%w: %s url is malformed", ErrCodexOAuthConfig, label)
	}
	if parsed.User != nil {
		return fmt.Errorf("%w: %s url must not embed credentials", ErrCodexOAuthConfig, label)
	}
	switch parsed.Scheme {
	case "https":
		return nil
	case "http":
		if codexIsLoopbackHostname(parsed.Hostname()) {
			return nil
		}
		return fmt.Errorf("%w: %s url must use https", ErrCodexOAuthConfig, label)
	default:
		return fmt.Errorf("%w: %s url must use https", ErrCodexOAuthConfig, label)
	}
}

// CodexOAuth runs the Sign in with ChatGPT authorization code + PKCE flow and
// performs token exchanges and refreshes. It is safe for concurrent use.
type CodexOAuth struct {
	cfg CodexOAuthConfig
}

// NewCodexOAuth validates cfg and applies defaults. The returned client keeps
// its own normalized copy of the configuration.
func NewCodexOAuth(cfg CodexOAuthConfig) (*CodexOAuth, error) {
	normalized, err := cfg.normalized()
	if err != nil {
		return nil, err
	}
	return &CodexOAuth{cfg: normalized}, nil
}

// Config returns a copy of the normalized configuration.
func (o *CodexOAuth) Config() CodexOAuthConfig {
	cfg := o.cfg
	cfg.Scopes = append([]string(nil), o.cfg.Scopes...)
	return cfg
}

// now returns the current time of the configured clock.
func (o *CodexOAuth) now() time.Time {
	return o.cfg.Now()
}

// CodexPKCE is a PKCE (RFC 7636) code verifier with its S256 challenge.
type CodexPKCE struct {
	// Verifier is the base64url encoded code verifier. It is a secret: it
	// never appears in an error message or a log line.
	Verifier string
	// Challenge is BASE64URL(SHA256(Verifier)).
	Challenge string
}

// Method returns the code challenge method, always S256.
func (CodexPKCE) Method() string {
	return codexOAuthPKCEMethodS256
}

// String masks the verifier so a formatted CodexPKCE cannot leak it.
func (p CodexPKCE) String() string {
	return fmt.Sprintf("CodexPKCE{Verifier:%s Challenge:%s Method:%s}", codexMaskValue(p.Verifier), p.Challenge, codexOAuthPKCEMethodS256)
}

// GoString masks the verifier for %#v formatting.
func (p CodexPKCE) GoString() string {
	return p.String()
}

// NewCodexPKCE generates a high entropy code verifier from crypto/rand and
// derives its S256 challenge.
func NewCodexPKCE() (CodexPKCE, error) {
	verifier, err := codexRandomURLSafeString(codexOAuthVerifierBytes)
	if err != nil {
		return CodexPKCE{}, err
	}
	challenge, err := CodexPKCEChallenge(verifier)
	if err != nil {
		return CodexPKCE{}, err
	}
	return CodexPKCE{Verifier: verifier, Challenge: challenge}, nil
}

// CodexPKCEChallenge returns BASE64URL(SHA256(verifier)), the S256 PKCE
// challenge of an RFC 7636 code verifier.
func CodexPKCEChallenge(verifier string) (string, error) {
	if err := validateCodexCodeVerifier(verifier); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// validateCodexCodeVerifier enforces the RFC 7636 length and character rules.
// The verifier itself is never echoed into an error message.
func validateCodexCodeVerifier(verifier string) error {
	if len(verifier) < codexOAuthVerifierMinLen || len(verifier) > codexOAuthVerifierMaxLen {
		return fmt.Errorf("%w: code verifier length %d is outside %d-%d", ErrCodexOAuthConfig, len(verifier), codexOAuthVerifierMinLen, codexOAuthVerifierMaxLen)
	}
	for i := 0; i < len(verifier); i++ {
		c := verifier[i]
		allowed := c >= 'A' && c <= 'Z' ||
			c >= 'a' && c <= 'z' ||
			c >= '0' && c <= '9' ||
			c == '-' || c == '.' || c == '_' || c == '~'
		if !allowed {
			return fmt.Errorf("%w: code verifier contains a character outside the unreserved set", ErrCodexOAuthConfig)
		}
	}
	return nil
}

// codexRandomURLSafeString returns nBytes of crypto/rand entropy encoded as
// unpadded base64url.
func codexRandomURLSafeString(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("%w: %v", ErrCodexOAuthEntropy, err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// AuthURL builds the authorization URL for state and codeChallenge. Every
// parameter is percent encoded exactly once by url.Values.Encode.
func (o *CodexOAuth) AuthURL(state, codeChallenge, redirectURI string) (string, error) {
	if strings.TrimSpace(state) == "" {
		return "", fmt.Errorf("%w: state is required", ErrCodexOAuthConfig)
	}
	if strings.TrimSpace(codeChallenge) == "" {
		return "", fmt.Errorf("%w: code challenge is required", ErrCodexOAuthConfig)
	}
	if err := o.validateRedirectURI(redirectURI); err != nil {
		return "", err
	}
	base, err := url.Parse(o.cfg.AuthorizeURL)
	if err != nil {
		return "", fmt.Errorf("%w: authorize url is malformed", ErrCodexOAuthConfig)
	}
	query := base.Query()
	query.Set("response_type", "code")
	query.Set("client_id", o.cfg.ClientID)
	query.Set("redirect_uri", redirectURI)
	query.Set("scope", o.cfg.scopeString())
	query.Set("state", state)
	query.Set("code_challenge", codeChallenge)
	query.Set("code_challenge_method", codexOAuthPKCEMethodS256)
	base.RawQuery = query.Encode()
	return base.String(), nil
}

// VerifyState compares the state returned by the authorization server with
// the state generated for the request in constant time. An empty value never
// verifies.
func (o *CodexOAuth) VerifyState(want, got string) bool {
	return codexVerifyState(want, got)
}

// codexVerifyState is the constant time state comparison shared by VerifyState
// and the callback handler.
func codexVerifyState(want, got string) bool {
	if want == "" || got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(want), []byte(got)) == 1
}

// validateRedirectURI enforces that the redirect URI points at the configured
// loopback callback listener and nowhere else.
func (o *CodexOAuth) validateRedirectURI(raw string) error {
	uri, err := url.Parse(raw)
	if err != nil || !uri.IsAbs() || uri.Host == "" {
		return fmt.Errorf("%w: redirect uri is malformed", ErrCodexOAuthConfig)
	}
	if uri.Scheme != "http" {
		return fmt.Errorf("%w: redirect uri must use http on loopback", ErrCodexOAuthConfig)
	}
	if uri.User != nil {
		return fmt.Errorf("%w: redirect uri must not embed credentials", ErrCodexOAuthConfig)
	}
	if !strings.EqualFold(uri.Hostname(), o.cfg.RedirectHost) {
		return fmt.Errorf("%w: redirect uri host %q must be the configured loopback host %q", ErrCodexOAuthConfig, uri.Hostname(), o.cfg.RedirectHost)
	}
	if uri.Port() == "" {
		return fmt.Errorf("%w: redirect uri must carry the callback listener port", ErrCodexOAuthConfig)
	}
	if uri.Path != o.cfg.CallbackPath {
		return fmt.Errorf("%w: redirect uri path %q must be the configured callback path %q", ErrCodexOAuthConfig, uri.Path, o.cfg.CallbackPath)
	}
	if uri.RawQuery != "" || uri.Fragment != "" {
		return fmt.Errorf("%w: redirect uri must not carry a query or fragment", ErrCodexOAuthConfig)
	}
	return nil
}

// codexMaskValue replaces a secret with a fixed marker and reports an empty
// value without revealing its length.
func codexMaskValue(value string) string {
	if value == "" {
		return "<empty>"
	}
	return codexOAuthRedacted
}

// codexTruncate cuts text to limit bytes on a valid UTF-8 boundary.
func codexTruncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.TrimSpace(strings.ToValidUTF8(text[:limit], "")) + "..."
}

// codexScrub replaces every secret occurrence in text with the redaction
// marker so an error message cannot echo credentials.
func codexScrub(text string, secrets ...string) string {
	out := text
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		out = strings.ReplaceAll(out, secret, codexOAuthRedacted)
	}
	return out
}

// CodexCallbackResult is the outcome of one browser redirect captured by a
// CodexCallbackServer.
type CodexCallbackResult struct {
	// Code is the authorization code to exchange for tokens.
	Code string
	// State is the state parameter the authorization server echoed back. It
	// has already been verified against the request.
	State string
}

// String masks the authorization code so a formatted result cannot leak it.
func (r CodexCallbackResult) String() string {
	return fmt.Sprintf("CodexCallbackResult{Code:%s State:%s}", codexMaskValue(r.Code), codexMaskValue(r.State))
}

// GoString masks the authorization code for %#v formatting.
func (r CodexCallbackResult) GoString() string {
	return r.String()
}

// codexCallbackOutcome is what the callback handler delivers exactly once.
type codexCallbackOutcome struct {
	result CodexCallbackResult
	err    error
}

// CodexCallbackServer is a single use loopback HTTP listener that captures the
// authorization redirect of the Sign in with ChatGPT flow. It binds
// 127.0.0.1:0 only, verifies the state parameter and stops listening after
// the first valid redirect.
type CodexCallbackServer struct {
	cfg         CodexOAuthConfig
	state       string
	ln          net.Listener
	srv         *http.Server
	redirectURI string

	outcome codexCallbackOutcome
	done    chan struct{}
	once    sync.Once
}

// StartCallback binds an ephemeral listener on 127.0.0.1 and returns the
// single use server that captures the redirect of the given state.
func (o *CodexOAuth) StartCallback(state string) (*CodexCallbackServer, error) {
	if strings.TrimSpace(state) == "" {
		return nil, fmt.Errorf("%w: state is required", ErrCodexOAuthConfig)
	}
	// Bind the loopback interface on an ephemeral port: the listener is
	// unreachable from another host and never occupies a fixed port.
	listener, err := net.Listen("tcp", net.JoinHostPort(codexOAuthLoopbackHost, "0"))
	if err != nil {
		return nil, fmt.Errorf("%w: listen on loopback: %v", ErrCodexOAuthCallback, err)
	}
	tcpAddr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		_ = listener.Close()
		return nil, fmt.Errorf("%w: loopback listener has no tcp address", ErrCodexOAuthCallback)
	}

	server := &CodexCallbackServer{
		cfg:   o.cfg,
		state: state,
		ln:    listener,
		done:  make(chan struct{}),
	}
	server.redirectURI = "http://" + o.cfg.RedirectHost + ":" + strconv.Itoa(tcpAddr.Port) + o.cfg.CallbackPath

	mux := http.NewServeMux()
	mux.HandleFunc(o.cfg.CallbackPath, server.handle)
	server.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	// A kept connection would outlive the listener and could still bring a
	// second redirect in.
	server.srv.SetKeepAlivesEnabled(false)
	go func() {
		if err := server.srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			server.deliver(codexCallbackOutcome{err: fmt.Errorf("%w: callback listener stopped: %v", ErrCodexOAuthCallback, err)})
		}
	}()
	return server, nil
}

// RedirectURI returns the loopback redirect URI the authorization server must
// send the browser back to.
func (s *CodexCallbackServer) RedirectURI() string {
	return s.redirectURI
}

// Wait blocks until the redirect for this listener arrives, the context ends,
// the configured CallbackTimeout elapses or Close is called.
func (s *CodexCallbackServer) Wait(ctx context.Context) (CodexCallbackResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if s.cfg.CallbackTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.cfg.CallbackTimeout)
		defer cancel()
	}
	select {
	case <-s.done:
		// done is closed after outcome was written, so every waiter observes
		// the same single outcome: the first valid redirect wins.
		if s.outcome.err != nil {
			return CodexCallbackResult{}, s.outcome.err
		}
		return s.outcome.result, nil
	case <-ctx.Done():
		_ = s.Close()
		return CodexCallbackResult{}, fmt.Errorf("%w: %w", ErrCodexOAuthCallback, ctx.Err())
	}
}

// Close stops the listener and releases any waiter. It is safe to call more
// than once and after a redirect has already been captured.
func (s *CodexCallbackServer) Close() error {
	s.deliver(codexCallbackOutcome{err: fmt.Errorf("%w: callback listener closed", ErrCodexOAuthCallback)})
	return nil
}

// deliver hands the single outcome to Wait and stops accepting connections.
// Later calls are no-ops, so the first valid redirect wins.
func (s *CodexCallbackServer) deliver(outcome codexCallbackOutcome) {
	s.once.Do(func() {
		s.outcome = outcome
		// Close the listener before anyone hears about the outcome, so the
		// ephemeral port cannot serve a second redirect.
		_ = s.ln.Close()
		close(s.done)
		// Let the active handler flush its response, then release the server.
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), codexOAuthShutdownGrace)
			defer cancel()
			_ = s.srv.Shutdown(ctx)
		}()
	})
}

// handle serves the redirect path. The response body is a fixed plain text
// message: no query parameter is ever reflected, so a crafted redirect cannot
// inject markup.
func (s *CodexCallbackServer) handle(w http.ResponseWriter, r *http.Request) {
	header := w.Header()
	header.Set("Content-Type", "text/plain; charset=utf-8")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Cache-Control", "no-store")
	header.Set("Referrer-Policy", "no-referrer")

	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		_, _ = io.WriteString(w, "The sign in callback only accepts GET.\n")
		return
	}

	query := r.URL.Query()
	// Exactly one state parameter is allowed: a repeated parameter could let a
	// crafted redirect smuggle a value the comparison would accept.
	states := query["state"]
	if len(states) != 1 || !codexVerifyState(s.state, states[0]) {
		// A redirect that does not carry this request's state is forged or
		// stale: refuse it and keep waiting for the real one.
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "The sign in callback state does not match this request.\n")
		return
	}

	if errCode := strings.TrimSpace(query.Get("error")); errCode != "" {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "Sign in was not completed. You can close this window.\n")
		s.deliver(codexCallbackOutcome{err: codexDeniedError(errCode, query.Get("error_description"))})
		return
	}

	code := strings.TrimSpace(query.Get("code"))
	if code == "" {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "The sign in callback carried no authorization code.\n")
		s.deliver(codexCallbackOutcome{err: fmt.Errorf("%w: callback carried neither code nor error", ErrCodexOAuthCallback)})
		return
	}

	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "Sign in received. You can close this window and return to the terminal.\n")
	s.deliver(codexCallbackOutcome{result: CodexCallbackResult{Code: code, State: states[0]}})
}

// codexDeniedError builds the error of an authorization error redirect. The
// description comes from a query parameter, so it is truncated before use and
// never echoed back to the browser.
func codexDeniedError(code, description string) error {
	code = codexTruncate(strings.TrimSpace(code), codexOAuthMaxErrorDetail)
	if code == "" {
		code = "authorization_failed"
	}
	description = codexTruncate(strings.TrimSpace(description), codexOAuthMaxErrorDetail)
	if description == "" {
		return fmt.Errorf("%w: %s", ErrCodexOAuthDenied, code)
	}
	return fmt.Errorf("%w: %s: %s", ErrCodexOAuthDenied, code, description)
}

// Login runs the complete Sign in with ChatGPT flow: it binds the loopback
// callback listener, hands the authorization URL to open so a browser can
// visit it, waits for the redirect and exchanges the authorization code for
// tokens. A nil open function only starts the listener; callers that print the
// URL themselves normally use StartCallback directly.
func (o *CodexOAuth) Login(ctx context.Context, open func(authURL string) error) (CodexToken, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	pkce, err := NewCodexPKCE()
	if err != nil {
		return CodexToken{}, err
	}
	state, err := codexRandomURLSafeString(codexOAuthStateBytes)
	if err != nil {
		return CodexToken{}, err
	}
	server, err := o.StartCallback(state)
	if err != nil {
		return CodexToken{}, err
	}
	defer func() { _ = server.Close() }()

	authURL, err := o.AuthURL(state, pkce.Challenge, server.RedirectURI())
	if err != nil {
		return CodexToken{}, err
	}
	if open != nil {
		if openErr := open(authURL); openErr != nil {
			return CodexToken{}, fmt.Errorf("%w: open authorization url: %v", ErrCodexOAuthCallback, openErr)
		}
	}
	result, err := server.Wait(ctx)
	if err != nil {
		return CodexToken{}, err
	}
	return o.ExchangeCode(ctx, result.Code, pkce.Verifier, server.RedirectURI())
}

// CodexToken is the token set returned by the Sign in with ChatGPT flow. The
// token fields are secrets: String and GoString mask them so no log line or
// formatted value can leak them.
type CodexToken struct {
	// AccessToken is the bearer credential sent to the Codex API.
	AccessToken string
	// RefreshToken renews the access token. The token endpoint may rotate it.
	RefreshToken string
	// IDToken is the OpenID Connect identity token of the account.
	IDToken string
	// AccountID is the ChatGPT account the token belongs to, read from the ID
	// token claims when the token endpoint did not return it explicitly.
	AccountID string
	// ExpiresAt is the instant the access token stops being usable.
	ExpiresAt time.Time
	// TokenType is the authorization scheme, normally Bearer.
	TokenType string
	// Scope is the scope set the token was granted for.
	Scope string
}

// String masks every secret field.
func (t CodexToken) String() string {
	return fmt.Sprintf(
		"CodexToken{AccessToken:%s RefreshToken:%s IDToken:%s AccountID:%s ExpiresAt:%s TokenType:%q Scope:%q}",
		codexMaskValue(t.AccessToken),
		codexMaskValue(t.RefreshToken),
		codexMaskValue(t.IDToken),
		codexMaskValue(t.AccountID),
		codexFormatExpiry(t.ExpiresAt),
		t.TokenType,
		t.Scope,
	)
}

// GoString masks every secret field for %#v formatting.
func (t CodexToken) GoString() string {
	return t.String()
}

// codexFormatExpiry renders an expiry without a monotonic clock reading.
func codexFormatExpiry(expiresAt time.Time) string {
	if expiresAt.IsZero() {
		return "<unset>"
	}
	return expiresAt.UTC().Format(time.RFC3339)
}

// Expired reports whether the access token is missing or stops being usable
// within skew of now. A token with no recorded expiry is treated as usable.
func (t CodexToken) Expired(now time.Time, skew time.Duration) bool {
	if t.AccessToken == "" {
		return true
	}
	if t.ExpiresAt.IsZero() {
		return false
	}
	return !now.Add(skew).Before(t.ExpiresAt)
}

// codexTokenResponse is the token endpoint payload. It is never formatted into
// an error message.
type codexTokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	TokenType    string `json:"token_type"`
	Scope        string `json:"scope"`
	ExpiresIn    int64  `json:"expires_in"`
	AccountID    string `json:"account_id"`
}

// ExchangeCode exchanges an authorization code for tokens. The form is
// application/x-www-form-urlencoded and the response is read with a 1 MiB
// limit. Neither the code verifier nor the returned tokens can appear in an
// error message.
func (o *CodexOAuth) ExchangeCode(ctx context.Context, code, codeVerifier, redirectURI string) (CodexToken, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return CodexToken{}, fmt.Errorf("%w: authorization code is required", ErrCodexOAuthConfig)
	}
	if err := validateCodexCodeVerifier(codeVerifier); err != nil {
		return CodexToken{}, err
	}
	if err := o.validateRedirectURI(redirectURI); err != nil {
		return CodexToken{}, err
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("client_id", o.cfg.ClientID)
	form.Set("code_verifier", codeVerifier)

	parsed, err := o.postTokenForm(ctx, form, ErrCodexOAuthExchange, code, codeVerifier)
	if err != nil {
		return CodexToken{}, err
	}
	return o.tokenFromResponse(parsed, CodexToken{}), nil
}

// Refresh exchanges a refresh token for a fresh token set. When the endpoint
// omits a rotated refresh token the supplied one is kept.
func (o *CodexOAuth) Refresh(ctx context.Context, refreshToken string) (CodexToken, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return CodexToken{}, fmt.Errorf("%w: refresh token is required", ErrCodexOAuthNoCredential)
	}

	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)
	form.Set("client_id", o.cfg.ClientID)

	parsed, err := o.postTokenForm(ctx, form, ErrCodexOAuthRefresh, refreshToken)
	if err != nil {
		return CodexToken{}, err
	}
	return o.tokenFromResponse(parsed, CodexToken{RefreshToken: refreshToken}), nil
}

// postTokenForm sends one form encoded token request and decodes the response.
// Every secret passed in is scrubbed from the errors it can produce.
func (o *CodexOAuth) postTokenForm(ctx context.Context, form url.Values, sentinel error, secrets ...string) (codexTokenResponse, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, o.cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return codexTokenResponse{}, fmt.Errorf("%w: build token request", sentinel)
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")

	response, err := o.cfg.HTTPClient.Do(request)
	if err != nil {
		return codexTokenResponse{}, fmt.Errorf("%w: %s", sentinel, codexScrub(err.Error(), secrets...))
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		_ = response.Body.Close()
	}()

	body, err := io.ReadAll(io.LimitReader(response.Body, codexOAuthMaxResponseBytes+1))
	if err != nil {
		return codexTokenResponse{}, fmt.Errorf("%w: read token response: %s", sentinel, codexScrub(err.Error(), secrets...))
	}
	if len(body) > codexOAuthMaxResponseBytes {
		return codexTokenResponse{}, fmt.Errorf("%w: token response exceeds %d bytes", sentinel, codexOAuthMaxResponseBytes)
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return codexTokenResponse{}, codexTokenStatusError(sentinel, response.StatusCode, body, secrets)
	}

	var parsed codexTokenResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return codexTokenResponse{}, fmt.Errorf("%w: token response is not valid json (HTTP %d)", sentinel, response.StatusCode)
	}
	if strings.TrimSpace(parsed.AccessToken) == "" {
		return codexTokenResponse{}, fmt.Errorf("%w: token endpoint returned no access token (HTTP %d)", sentinel, response.StatusCode)
	}
	return parsed, nil
}

// codexTokenStatusError reports a failed token request using only the
// structured error fields of the response. The raw body is never echoed: it
// may contain tokens.
func codexTokenStatusError(sentinel error, status int, body []byte, secrets []string) error {
	var payload struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	detail := ""
	if err := json.Unmarshal(body, &payload); err == nil {
		parts := make([]string, 0, 2)
		if code := strings.TrimSpace(payload.Error); code != "" {
			parts = append(parts, code)
		}
		if description := strings.TrimSpace(payload.ErrorDescription); description != "" {
			parts = append(parts, description)
		}
		detail = strings.Join(parts, ": ")
	}
	detail = codexTruncate(codexScrub(detail, secrets...), codexOAuthMaxErrorDetail)
	if detail == "" {
		return fmt.Errorf("%w: token endpoint returned HTTP %d", sentinel, status)
	}
	return fmt.Errorf("%w: token endpoint returned HTTP %d: %s", sentinel, status, detail)
}

// tokenFromResponse builds a CodexToken from a token endpoint payload, keeping
// the refresh token of previous when the endpoint did not rotate it.
func (o *CodexOAuth) tokenFromResponse(response codexTokenResponse, previous CodexToken) CodexToken {
	token := CodexToken{
		AccessToken:  strings.TrimSpace(response.AccessToken),
		RefreshToken: firstNonEmptyTrimmed(response.RefreshToken, previous.RefreshToken),
		IDToken:      strings.TrimSpace(response.IDToken),
		AccountID:    strings.TrimSpace(response.AccountID),
		TokenType:    strings.TrimSpace(response.TokenType),
		Scope:        strings.TrimSpace(response.Scope),
	}
	if token.AccountID == "" {
		token.AccountID = codexAccountIDFromIDToken(token.IDToken)
	}
	if token.TokenType == "" {
		token.TokenType = "Bearer"
	}
	ttl := codexOAuthDefaultTokenTTL
	if response.ExpiresIn > 0 {
		ttl = time.Duration(response.ExpiresIn) * time.Second
	}
	token.ExpiresAt = o.now().Add(ttl).UTC()
	return token
}

// firstNonEmptyTrimmed returns the first value that is not blank.
func firstNonEmptyTrimmed(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// codexAccountIDFromIDToken reads the ChatGPT account id from the claims of an
// OpenID Connect ID token. It returns an empty string when the token is absent
// or carries no account claim.
func codexAccountIDFromIDToken(idToken string) string {
	parts := strings.Split(idToken, ".")
	if len(parts) < 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return ""
	}
	var claims struct {
		Auth struct {
			AccountID string `json:"chatgpt_account_id"`
		} `json:"https://api.openai.com/auth"`
		AccountID string `json:"chatgpt_account_id"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return ""
	}
	if accountID := strings.TrimSpace(claims.Auth.AccountID); accountID != "" {
		return accountID
	}
	return strings.TrimSpace(claims.AccountID)
}

// CodexTokenProvider is the behaviour of a Codex token source.
type CodexTokenProvider interface {
	// Token returns a usable access token, refreshing it when necessary.
	Token(ctx context.Context) (CodexToken, error)
}

// CodexTokenSource hands out a valid Codex access token and refreshes it on
// demand. Concurrent callers that find the token expired or about to expire
// share a single refresh request. It is safe for concurrent use.
type CodexTokenSource struct {
	oauth *CodexOAuth
	store CodexTokenStore

	mu       sync.Mutex
	token    CodexToken
	inflight *codexRefreshCall
}

// codexRefreshCall is one in-flight refresh shared by every waiting caller.
type codexRefreshCall struct {
	done  chan struct{}
	token CodexToken
	err   error
}

// CodexTokenSource implements CodexTokenProvider.
var _ CodexTokenProvider = (*CodexTokenSource)(nil)

// NewCodexTokenSource builds a token source seeded with initial. A non-nil
// store receives every refreshed token, so a rotation of the refresh token
// survives a restart.
func NewCodexTokenSource(oauth *CodexOAuth, initial CodexToken, store CodexTokenStore) *CodexTokenSource {
	return &CodexTokenSource{oauth: oauth, token: initial, store: store}
}

// Token returns the current token, refreshing it first when it is expired or
// expires within the configured RefreshSkew. While one refresh is in flight
// every other caller waits for that same refresh instead of sending its own
// request to the token endpoint.
func (s *CodexTokenSource) Token(ctx context.Context) (CodexToken, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if s.oauth == nil {
		return CodexToken{}, fmt.Errorf("%w: token source has no oauth client", ErrCodexOAuthConfig)
	}

	s.mu.Lock()
	if !s.token.Expired(s.oauth.now(), s.oauth.cfg.RefreshSkew) {
		token := s.token
		s.mu.Unlock()
		return token, nil
	}
	if strings.TrimSpace(s.token.RefreshToken) == "" {
		s.mu.Unlock()
		return CodexToken{}, fmt.Errorf("%w: access token is expired and no refresh token is available", ErrCodexOAuthNoCredential)
	}
	call := s.inflight
	if call == nil {
		call = &codexRefreshCall{done: make(chan struct{})}
		s.inflight = call
		refreshToken := s.token.RefreshToken
		go s.refresh(call, refreshToken)
	}
	s.mu.Unlock()

	select {
	case <-call.done:
	case <-ctx.Done():
		// The shared refresh keeps running for the other waiters; only this
		// caller gives up.
		return CodexToken{}, fmt.Errorf("%w: %w", ErrCodexOAuthRefresh, ctx.Err())
	}
	if call.err != nil {
		return CodexToken{}, call.err
	}
	return call.token, nil
}

// refresh runs the single shared refresh of call. The outcome is written
// before done is closed, so every waiter observes it without locking.
func (s *CodexTokenSource) refresh(call *codexRefreshCall, refreshToken string) {
	ctx, cancel := context.WithTimeout(context.Background(), codexOAuthRefreshTimeout)
	defer cancel()

	token, err := s.oauth.Refresh(ctx, refreshToken)
	var saveErr error
	if err == nil && s.store != nil {
		saveErr = s.store.Save(token)
	}

	s.mu.Lock()
	if err == nil {
		s.token = token
	}
	s.inflight = nil
	s.mu.Unlock()

	switch {
	case err != nil:
	case saveErr != nil:
		// The fresh token stays usable in memory, but a caller that cannot
		// persist a rotated refresh token has to know: the rotation is lost
		// on restart otherwise.
		err = fmt.Errorf("%w: persist refreshed token: %w", ErrCodexOAuthRefresh, saveErr)
	}

	call.token = token
	call.err = err
	close(call.done)
}

// CodexTokenStore persists a CodexToken across process restarts.
type CodexTokenStore interface {
	// Load returns the stored token. It returns an error wrapping
	// fs.ErrNotExist when nothing was stored yet.
	Load() (CodexToken, error)
	// Save replaces the stored token.
	Save(CodexToken) error
}

// FileCodexTokenStore stores a CodexToken as a JSON document.
//
// Save writes a 0600 temporary file next to Path and renames it into place, so
// a reader never observes a partially written token and a crash cannot leave a
// truncated file behind. Load refuses a token file other users can read.
type FileCodexTokenStore struct {
	// Path is the token file. Its parent directory is created on first save.
	Path string
}

// FileCodexTokenStore implements CodexTokenStore.
var _ CodexTokenStore = (*FileCodexTokenStore)(nil)

// NewFileCodexTokenStore returns a store for the token file at path.
func NewFileCodexTokenStore(path string) *FileCodexTokenStore {
	return &FileCodexTokenStore{Path: path}
}

// codexTokenFile is the on disk schema of a stored CodexToken.
type codexTokenFile struct {
	Version      int    `json:"version"`
	AccessToken  string `json:"access_token,omitempty"`
	RefreshToken string `json:"refresh_token,omitempty"`
	IDToken      string `json:"id_token,omitempty"`
	AccountID    string `json:"account_id,omitempty"`
	ExpiresAt    string `json:"expires_at,omitempty"`
	TokenType    string `json:"token_type,omitempty"`
	Scope        string `json:"scope,omitempty"`
}

// Load reads the stored token. The file must be a regular file that only its
// owner can access.
func (s *FileCodexTokenStore) Load() (CodexToken, error) {
	path, err := s.path()
	if err != nil {
		return CodexToken{}, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return CodexToken{}, fmt.Errorf("%w: %w", ErrCodexOAuthTokenFile, err)
		}
		return CodexToken{}, fmt.Errorf("%w: stat token file: %v", ErrCodexOAuthTokenFile, err)
	}
	if !info.Mode().IsRegular() {
		return CodexToken{}, fmt.Errorf("%w: token file is not a regular file", ErrCodexOAuthTokenFile)
	}
	// Windows only models the read only bit, so the group and other permission
	// check is skipped there instead of failing every token read.
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return CodexToken{}, fmt.Errorf("%w: token file mode %04o is accessible to other users", ErrCodexOAuthTokenFile, info.Mode().Perm())
	}

	data, err := readCodexTokenFile(path)
	if err != nil {
		return CodexToken{}, err
	}

	var document codexTokenFile
	if err := json.Unmarshal(data, &document); err != nil {
		return CodexToken{}, fmt.Errorf("%w: token file is not valid json", ErrCodexOAuthTokenFile)
	}
	if document.Version != 0 && document.Version != codexOAuthTokenFileVersion {
		return CodexToken{}, fmt.Errorf("%w: token file version %d is not supported", ErrCodexOAuthTokenFile, document.Version)
	}

	token := CodexToken{
		AccessToken:  strings.TrimSpace(document.AccessToken),
		RefreshToken: strings.TrimSpace(document.RefreshToken),
		IDToken:      strings.TrimSpace(document.IDToken),
		AccountID:    strings.TrimSpace(document.AccountID),
		TokenType:    strings.TrimSpace(document.TokenType),
		Scope:        strings.TrimSpace(document.Scope),
	}
	if expires := strings.TrimSpace(document.ExpiresAt); expires != "" {
		parsed, parseErr := time.Parse(time.RFC3339, expires)
		if parseErr != nil {
			return CodexToken{}, fmt.Errorf("%w: token file has an invalid expiry", ErrCodexOAuthTokenFile)
		}
		token.ExpiresAt = parsed.UTC()
	}
	return token, nil
}

// readCodexTokenFile reads the token file with a size limit so a huge file
// cannot exhaust memory.
func readCodexTokenFile(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%w: open token file: %v", ErrCodexOAuthTokenFile, err)
	}
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(io.LimitReader(file, codexOAuthMaxTokenFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read token file: %v", ErrCodexOAuthTokenFile, err)
	}
	if len(data) > codexOAuthMaxTokenFileBytes {
		return nil, fmt.Errorf("%w: token file exceeds %d bytes", ErrCodexOAuthTokenFile, codexOAuthMaxTokenFileBytes)
	}
	return data, nil
}

// Save writes the token atomically: a 0600 temporary file in the same
// directory is written, synced and renamed over Path.
func (s *FileCodexTokenStore) Save(token CodexToken) error {
	path, err := s.path()
	if err != nil {
		return err
	}
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, codexOAuthDirPerm); err != nil {
		return fmt.Errorf("%w: create token directory: %v", ErrCodexOAuthTokenFile, err)
	}

	document := codexTokenFile{
		Version:      codexOAuthTokenFileVersion,
		AccessToken:  strings.TrimSpace(token.AccessToken),
		RefreshToken: strings.TrimSpace(token.RefreshToken),
		IDToken:      strings.TrimSpace(token.IDToken),
		AccountID:    strings.TrimSpace(token.AccountID),
		TokenType:    strings.TrimSpace(token.TokenType),
		Scope:        strings.TrimSpace(token.Scope),
	}
	if !token.ExpiresAt.IsZero() {
		document.ExpiresAt = token.ExpiresAt.UTC().Format(time.RFC3339)
	}
	payload, err := json.Marshal(document)
	if err != nil {
		return fmt.Errorf("%w: encode token: %v", ErrCodexOAuthTokenFile, err)
	}
	payload = append(payload, '\n')

	temporary, err := os.CreateTemp(directory, ".codex-token-*.tmp")
	if err != nil {
		return fmt.Errorf("%w: create temporary token file: %v", ErrCodexOAuthTokenFile, err)
	}
	temporaryPath := temporary.Name()
	cleanup := func() {
		if temporaryPath != "" {
			_ = os.Remove(temporaryPath)
		}
	}

	if err := temporary.Chmod(codexOAuthTokenFilePerm); err != nil {
		_ = temporary.Close()
		cleanup()
		return fmt.Errorf("%w: set token file mode: %v", ErrCodexOAuthTokenFile, err)
	}
	if _, err := temporary.Write(payload); err != nil {
		_ = temporary.Close()
		cleanup()
		return fmt.Errorf("%w: write token file: %v", ErrCodexOAuthTokenFile, err)
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		cleanup()
		return fmt.Errorf("%w: sync token file: %v", ErrCodexOAuthTokenFile, err)
	}
	if err := temporary.Close(); err != nil {
		cleanup()
		return fmt.Errorf("%w: close token file: %v", ErrCodexOAuthTokenFile, err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		cleanup()
		return fmt.Errorf("%w: replace token file: %v", ErrCodexOAuthTokenFile, err)
	}
	// The temporary file is now the token file: nothing is left to clean up.
	temporaryPath = ""
	return nil
}

// path validates the configured token file path.
func (s *FileCodexTokenStore) path() (string, error) {
	if s == nil || strings.TrimSpace(s.Path) == "" {
		return "", fmt.Errorf("%w: token file path is required", ErrCodexOAuthTokenFile)
	}
	return s.Path, nil
}
