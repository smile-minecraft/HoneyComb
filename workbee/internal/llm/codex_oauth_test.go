package llm

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// codexTestNow is the fixed clock every Codex OAuth test runs on.
var codexTestNow = time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

// codexTestConfig returns a Codex OAuth configuration whose token endpoint is
// serverURL. Every other rule of the production configuration stays in place.
func codexTestConfig(serverURL string, now time.Time) CodexOAuthConfig {
	return CodexOAuthConfig{
		AuthorizeURL: serverURL + "/oauth/authorize",
		TokenURL:     serverURL + "/oauth/token",
		ClientID:     "test-client-id",
		Scopes:       []string{"openid", "profile", "email", "offline_access"},
		RedirectHost: codexOAuthDefaultRedirectHost,
		CallbackPath: codexOAuthDefaultCallbackPath,
		RefreshSkew:  2 * time.Minute,
		Now:          func() time.Time { return now },
		HTTPClient:   &http.Client{Timeout: 5 * time.Second},
	}
}

// codexTestOAuth builds a client for serverURL on the fixed test clock.
func codexTestOAuth(t *testing.T, serverURL string) *CodexOAuth {
	t.Helper()
	oauth, err := NewCodexOAuth(codexTestConfig(serverURL, codexTestNow))
	if err != nil {
		t.Fatalf("NewCodexOAuth() error = %v", err)
	}
	return oauth
}

// codexTestOAuthWithoutServer builds a client that talks to an unroutable but
// well formed https endpoint. Callback tests never reach it.
func codexTestOAuthWithoutServer(t *testing.T, now time.Time) *CodexOAuth {
	t.Helper()
	oauth, err := NewCodexOAuth(CodexOAuthConfig{
		AuthorizeURL: "https://auth.example.com/oauth/authorize",
		TokenURL:     "https://auth.example.com/oauth/token",
		ClientID:     "test-client-id",
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewCodexOAuth() error = %v", err)
	}
	return oauth
}

// codexTestIDToken builds an unsigned ID token that carries accountID in the
// ChatGPT auth claim.
func codexTestIDToken(t *testing.T, accountID string) string {
	t.Helper()
	claims, err := json.Marshal(map[string]any{
		"https://api.openai.com/auth": map[string]string{"chatgpt_account_id": accountID},
	})
	if err != nil {
		t.Fatalf("marshal id token claims error = %v", err)
	}
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	return header + "." + base64.RawURLEncoding.EncodeToString(claims) + ".signature"
}

// codexTestTokenJSON renders a token endpoint payload.
func codexTestTokenJSON(accessToken, refreshToken, idToken string, expiresIn int) string {
	payload, err := json.Marshal(map[string]any{
		"access_token":  accessToken,
		"refresh_token": refreshToken,
		"id_token":      idToken,
		"expires_in":    expiresIn,
	})
	if err != nil {
		panic(err)
	}
	return string(payload)
}

// codexTestWriteJSON writes one JSON payload with the given status.
func codexTestWriteJSON(w http.ResponseWriter, status int, payload string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, payload)
}

// codexTestGet performs a GET against rawURL and returns the response with its
// fully read body.
func codexTestGet(t *testing.T, rawURL string) (*http.Response, string) {
	t.Helper()
	response, err := http.Get(rawURL)
	if err != nil {
		t.Fatalf("GET %s error = %v", rawURL, err)
	}
	body, readErr := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if readErr != nil {
		t.Fatalf("read GET %s body error = %v", rawURL, readErr)
	}
	return response, string(body)
}

func TestCodexOAuthDefaultConfig(t *testing.T) {
	t.Parallel()

	oauth, err := NewCodexOAuth(DefaultCodexOAuthConfig())
	if err != nil {
		t.Fatalf("NewCodexOAuth(DefaultCodexOAuthConfig()) error = %v", err)
	}
	cfg := oauth.Config()
	if cfg.AuthorizeURL != CodexOAuthDefaultAuthorizeURL {
		t.Errorf("AuthorizeURL = %q, want %q", cfg.AuthorizeURL, CodexOAuthDefaultAuthorizeURL)
	}
	if cfg.TokenURL != CodexOAuthDefaultTokenURL {
		t.Errorf("TokenURL = %q, want %q", cfg.TokenURL, CodexOAuthDefaultTokenURL)
	}
	if cfg.ClientID != CodexOAuthDefaultClientID {
		t.Errorf("ClientID = %q, want %q", cfg.ClientID, CodexOAuthDefaultClientID)
	}
	if got := strings.Join(cfg.Scopes, " "); got != CodexOAuthDefaultScope {
		t.Errorf("Scopes = %q, want %q", got, CodexOAuthDefaultScope)
	}
	if cfg.RedirectHost != "127.0.0.1" {
		t.Errorf("RedirectHost = %q, want 127.0.0.1", cfg.RedirectHost)
	}
	if cfg.CallbackPath != "/auth/callback" {
		t.Errorf("CallbackPath = %q, want /auth/callback", cfg.CallbackPath)
	}
	if cfg.RefreshSkew != 2*time.Minute {
		t.Errorf("RefreshSkew = %v, want 2m", cfg.RefreshSkew)
	}
	if cfg.CallbackTimeout != 5*time.Minute {
		t.Errorf("CallbackTimeout = %v, want 5m", cfg.CallbackTimeout)
	}
	if cfg.HTTPClient == nil || cfg.HTTPClient.Timeout <= 0 {
		t.Errorf("HTTPClient = %v, want a client with a timeout", cfg.HTTPClient)
	}
	if cfg.Now == nil {
		t.Error("Now = nil, want a clock")
	}

	// A minimal configuration only has to carry the endpoints and the client.
	minimal, err := NewCodexOAuth(CodexOAuthConfig{
		AuthorizeURL: "https://auth.example.com/oauth/authorize",
		TokenURL:     "https://auth.example.com/oauth/token",
		ClientID:     "client",
	})
	if err != nil {
		t.Fatalf("NewCodexOAuth(minimal) error = %v", err)
	}
	got := minimal.Config()
	if strings.Join(got.Scopes, " ") != CodexOAuthDefaultScope {
		t.Errorf("default Scopes = %q, want %q", got.Scopes, CodexOAuthDefaultScope)
	}
	if got.RedirectHost != "127.0.0.1" {
		t.Errorf("default RedirectHost = %q, want 127.0.0.1", got.RedirectHost)
	}
	if got.CallbackPath != "/auth/callback" {
		t.Errorf("default CallbackPath = %q, want /auth/callback", got.CallbackPath)
	}
	if got.RefreshSkew != 2*time.Minute {
		t.Errorf("default RefreshSkew = %v, want 2m", got.RefreshSkew)
	}
	if got.HTTPClient == nil || got.Now == nil {
		t.Error("defaults must fill HTTPClient and Now")
	}

	// Config returns a copy: mutating it cannot change the client.
	got.Scopes[0] = "mutated"
	if again := oauth.Config(); again.Scopes[0] == "mutated" {
		t.Error("Config() exposed the internal scope slice")
	}
}

func TestCodexOAuthConfigRedirectHost(t *testing.T) {
	t.Parallel()

	accepted := map[string]string{
		"":            "127.0.0.1",
		"127.0.0.1":   "127.0.0.1",
		"localhost":   "localhost",
		"LOCALHOST":   "localhost",
		" 127.0.0.1 ": "127.0.0.1",
	}
	for host, want := range accepted {
		cfg := codexTestConfig("https://auth.example.com", codexTestNow)
		cfg.RedirectHost = host
		oauth, err := NewCodexOAuth(cfg)
		if err != nil {
			t.Fatalf("NewCodexOAuth(RedirectHost %q) error = %v", host, err)
		}
		if got := oauth.Config().RedirectHost; got != want {
			t.Errorf("RedirectHost %q normalized to %q, want %q", host, got, want)
		}
	}

	rejected := []string{"0.0.0.0", "::", "example.com", "127.0.0.1.example.com", "localhost:1455", "127.0.0.1:1455", "10.0.0.1", "192.168.1.5"}
	for _, host := range rejected {
		cfg := codexTestConfig("https://auth.example.com", codexTestNow)
		cfg.RedirectHost = host
		if _, err := NewCodexOAuth(cfg); !errors.Is(err, ErrCodexOAuthConfig) {
			t.Errorf("NewCodexOAuth(RedirectHost %q) error = %v, want ErrCodexOAuthConfig", host, err)
		}
	}
}

func TestCodexOAuthConfigValidation(t *testing.T) {
	t.Parallel()

	valid := codexTestConfig("https://auth.example.com", codexTestNow)
	cases := []struct {
		name   string
		mutate func(*CodexOAuthConfig)
	}{
		{name: "missing authorize url", mutate: func(c *CodexOAuthConfig) { c.AuthorizeURL = "" }},
		{name: "malformed authorize url", mutate: func(c *CodexOAuthConfig) { c.AuthorizeURL = "://missing-scheme" }},
		{name: "authorize url without host", mutate: func(c *CodexOAuthConfig) { c.AuthorizeURL = "https:///oauth/authorize" }},
		{name: "plain http authorize url", mutate: func(c *CodexOAuthConfig) { c.AuthorizeURL = "http://auth.example.com/oauth/authorize" }},
		{name: "authorize url with credentials", mutate: func(c *CodexOAuthConfig) { c.AuthorizeURL = "https://user:secret@auth.example.com/oauth/authorize" }},
		{name: "javascript authorize url", mutate: func(c *CodexOAuthConfig) { c.AuthorizeURL = "javascript:alert(1)" }},
		{name: "missing token url", mutate: func(c *CodexOAuthConfig) { c.TokenURL = "" }},
		{name: "plain http token url", mutate: func(c *CodexOAuthConfig) { c.TokenURL = "http://auth.example.com/oauth/token" }},
		{name: "missing client id", mutate: func(c *CodexOAuthConfig) { c.ClientID = "" }},
		{name: "client id with whitespace", mutate: func(c *CodexOAuthConfig) { c.ClientID = "client id" }},
		{name: "relative callback path", mutate: func(c *CodexOAuthConfig) { c.CallbackPath = "auth/callback" }},
		{name: "callback path with query", mutate: func(c *CodexOAuthConfig) { c.CallbackPath = "/auth/callback?x=1" }},
		{name: "negative callback timeout", mutate: func(c *CodexOAuthConfig) { c.CallbackTimeout = -time.Second }},
		{name: "negative refresh skew", mutate: func(c *CodexOAuthConfig) { c.RefreshSkew = -time.Second }},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			cfg := valid
			testCase.mutate(&cfg)
			if _, err := NewCodexOAuth(cfg); !errors.Is(err, ErrCodexOAuthConfig) {
				t.Fatalf("NewCodexOAuth() error = %v, want ErrCodexOAuthConfig", err)
			}
		})
	}

	// A loopback http endpoint is accepted so tests can use httptest.
	loopback := valid
	loopback.AuthorizeURL = "http://127.0.0.1:8080/oauth/authorize"
	loopback.TokenURL = "http://localhost:8080/oauth/token"
	if _, err := NewCodexOAuth(loopback); err != nil {
		t.Fatalf("NewCodexOAuth(loopback http) error = %v", err)
	}
}

func TestCodexOAuthPKCE(t *testing.T) {
	t.Parallel()

	pkce, err := NewCodexPKCE()
	if err != nil {
		t.Fatalf("NewCodexPKCE() error = %v", err)
	}
	if len(pkce.Verifier) < codexOAuthVerifierMinLen || len(pkce.Verifier) > codexOAuthVerifierMaxLen {
		t.Fatalf("verifier length = %d, want %d-%d", len(pkce.Verifier), codexOAuthVerifierMinLen, codexOAuthVerifierMaxLen)
	}
	if !isBase64URL(pkce.Verifier) {
		t.Errorf("verifier %q is not unpadded base64url", pkce.Verifier)
	}
	if pkce.Method() != "S256" {
		t.Errorf("Method() = %q, want S256", pkce.Method())
	}

	sum := sha256.Sum256([]byte(pkce.Verifier))
	wantChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
	if pkce.Challenge != wantChallenge {
		t.Errorf("Challenge = %q, want BASE64URL(SHA256(verifier)) = %q", pkce.Challenge, wantChallenge)
	}
	if len(pkce.Challenge) != 43 {
		t.Errorf("challenge length = %d, want 43", len(pkce.Challenge))
	}
	derived, err := CodexPKCEChallenge(pkce.Verifier)
	if err != nil {
		t.Fatalf("CodexPKCEChallenge() error = %v", err)
	}
	if derived != pkce.Challenge {
		t.Errorf("CodexPKCEChallenge() = %q, want %q", derived, pkce.Challenge)
	}

	other, err := NewCodexPKCE()
	if err != nil {
		t.Fatalf("second NewCodexPKCE() error = %v", err)
	}
	if other.Verifier == pkce.Verifier || other.Challenge == pkce.Challenge {
		t.Error("two NewCodexPKCE() calls produced the same PKCE pair")
	}

	invalid := []string{
		strings.Repeat("a", codexOAuthVerifierMinLen-1),
		strings.Repeat("a", codexOAuthVerifierMaxLen+1),
		strings.Repeat("a", 42) + "+",
		strings.Repeat("a", 42) + " ",
		strings.Repeat("a", 42) + "/",
	}
	for _, verifier := range invalid {
		if _, err := CodexPKCEChallenge(verifier); !errors.Is(err, ErrCodexOAuthConfig) {
			t.Errorf("CodexPKCEChallenge(len %d) error = %v, want ErrCodexOAuthConfig", len(verifier), err)
		}
	}
	if _, err := CodexPKCEChallenge(strings.Repeat("a", codexOAuthVerifierMaxLen)); err != nil {
		t.Errorf("CodexPKCEChallenge(128 chars) error = %v, want nil", err)
	}

	// The verifier never shows up in formatted output.
	for _, formatted := range []string{pkce.String(), pkce.GoString(), fmt.Sprintf("%v", pkce), fmt.Sprintf("%+v", pkce), fmt.Sprintf("%#v", pkce)} {
		if strings.Contains(formatted, pkce.Verifier) {
			t.Errorf("formatted CodexPKCE %q leaked the verifier", formatted)
		}
		if !strings.Contains(formatted, codexOAuthRedacted) {
			t.Errorf("formatted CodexPKCE %q does not carry the redaction marker", formatted)
		}
	}
}

// isBase64URL reports whether value only holds unpadded base64url characters.
func isBase64URL(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		allowed := c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_'
		if !allowed {
			return false
		}
	}
	return true
}

func TestCodexOAuthAuthURL(t *testing.T) {
	t.Parallel()

	oauth, err := NewCodexOAuth(CodexOAuthConfig{
		AuthorizeURL: "https://auth.example.com/oauth/authorize?prompt=login",
		TokenURL:     "https://auth.example.com/oauth/token",
		ClientID:     "test-client-id",
		Scopes:       []string{"openid", "profile email", "offline_access"},
	})
	if err != nil {
		t.Fatalf("NewCodexOAuth() error = %v", err)
	}
	pkce, err := NewCodexPKCE()
	if err != nil {
		t.Fatalf("NewCodexPKCE() error = %v", err)
	}
	redirectURI := "http://127.0.0.1:4567/auth/callback"
	state := "state with spaces&symbols=/+?="

	authURL, err := oauth.AuthURL(state, pkce.Challenge, redirectURI)
	if err != nil {
		t.Fatalf("AuthURL() error = %v", err)
	}
	if strings.Contains(authURL, " ") || strings.Contains(authURL, "state with") {
		t.Fatalf("AuthURL() = %q, want every parameter percent encoded", authURL)
	}

	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("url.Parse(AuthURL()) error = %v", err)
	}
	if parsed.Scheme != "https" || parsed.Host != "auth.example.com" || parsed.Path != "/oauth/authorize" {
		t.Errorf("AuthURL() endpoint = %q, want the configured authorize endpoint", parsed.String())
	}

	want := url.Values{}
	want.Set("prompt", "login")
	want.Set("response_type", "code")
	want.Set("client_id", "test-client-id")
	want.Set("redirect_uri", redirectURI)
	want.Set("scope", "openid profile email offline_access")
	want.Set("state", state)
	want.Set("code_challenge", pkce.Challenge)
	want.Set("code_challenge_method", "S256")
	if parsed.RawQuery != want.Encode() {
		t.Errorf("raw query = %q, want %q", parsed.RawQuery, want.Encode())
	}

	query := parsed.Query()
	if query.Get("state") != state {
		t.Errorf("state round trip = %q, want %q", query.Get("state"), state)
	}
	if query.Get("code_challenge") != pkce.Challenge || query.Get("code_challenge_method") != "S256" {
		t.Errorf("challenge = %q / %q, want %q / S256", query.Get("code_challenge"), query.Get("code_challenge_method"), pkce.Challenge)
	}
	if query.Get("redirect_uri") != redirectURI {
		t.Errorf("redirect_uri = %q, want %q", query.Get("redirect_uri"), redirectURI)
	}
	if query.Get("scope") != "openid profile email offline_access" {
		t.Errorf("scope = %q, want the configured scope set", query.Get("scope"))
	}

	if _, err := oauth.AuthURL("", pkce.Challenge, redirectURI); !errors.Is(err, ErrCodexOAuthConfig) {
		t.Errorf("AuthURL(empty state) error = %v, want ErrCodexOAuthConfig", err)
	}
	if _, err := oauth.AuthURL(state, "", redirectURI); !errors.Is(err, ErrCodexOAuthConfig) {
		t.Errorf("AuthURL(empty challenge) error = %v, want ErrCodexOAuthConfig", err)
	}

	badRedirects := []string{
		"",
		"http://example.com/auth/callback",
		"http://0.0.0.0:4567/auth/callback",
		"http://127.0.0.1/auth/callback",
		"https://127.0.0.1:4567/auth/callback",
		"http://127.0.0.1:4567/other/callback",
		"http://127.0.0.1:4567/auth/callback?x=1",
		"http://user@127.0.0.1:4567/auth/callback",
		"http://localhost:4567/auth/callback",
	}
	for _, redirect := range badRedirects {
		if _, err := oauth.AuthURL(state, pkce.Challenge, redirect); !errors.Is(err, ErrCodexOAuthConfig) {
			t.Errorf("AuthURL(redirect %q) error = %v, want ErrCodexOAuthConfig", redirect, err)
		}
	}
}

func TestCodexOAuthVerifyState(t *testing.T) {
	t.Parallel()

	oauth := codexTestOAuthWithoutServer(t, codexTestNow)
	state := "the-request-state"
	if !oauth.VerifyState(state, state) {
		t.Error("VerifyState() = false for identical states, want true")
	}
	if oauth.VerifyState(state, state+"x") {
		t.Error("VerifyState() = true for a longer state, want false")
	}
	if oauth.VerifyState(state, "the-request-stat") {
		t.Error("VerifyState() = true for a shortened state, want false")
	}
	if oauth.VerifyState(state, "") || oauth.VerifyState("", state) || oauth.VerifyState("", "") {
		t.Error("VerifyState() = true for an empty state, want false")
	}
}

func TestCodexOAuthCallbackListenerIsLoopbackOnly(t *testing.T) {
	t.Parallel()

	oauth := codexTestOAuthWithoutServer(t, codexTestNow)
	server, err := oauth.StartCallback("state-loopback")
	if err != nil {
		t.Fatalf("StartCallback() error = %v", err)
	}
	defer func() { _ = server.Close() }()

	parsed, err := url.Parse(server.RedirectURI())
	if err != nil {
		t.Fatalf("url.Parse(RedirectURI()) error = %v", err)
	}
	if parsed.Hostname() != "127.0.0.1" {
		t.Errorf("redirect host = %q, want 127.0.0.1", parsed.Hostname())
	}
	if parsed.Port() == "" || parsed.Port() == "0" {
		t.Errorf("redirect port = %q, want an ephemeral port", parsed.Port())
	}
	if parsed.Path != codexOAuthDefaultCallbackPath {
		t.Errorf("redirect path = %q, want %q", parsed.Path, codexOAuthDefaultCallbackPath)
	}

	listenAddr := server.ln.Addr().String()
	host, _, found := strings.Cut(listenAddr, ":")
	if !found || host != "127.0.0.1" {
		t.Errorf("listener address = %q, want 127.0.0.1:<ephemeral>", listenAddr)
	}

	if _, err := oauth.StartCallback(" "); !errors.Is(err, ErrCodexOAuthConfig) {
		t.Errorf("StartCallback(blank state) error = %v, want ErrCodexOAuthConfig", err)
	}
}

func TestCodexOAuthCallbackAcceptsFirstValidRedirect(t *testing.T) {
	t.Parallel()

	oauth := codexTestOAuthWithoutServer(t, codexTestNow)
	server, err := oauth.StartCallback("state-good")
	if err != nil {
		t.Fatalf("StartCallback() error = %v", err)
	}
	defer func() { _ = server.Close() }()
	redirectURI := server.RedirectURI()

	// A forged redirect with the wrong state is refused and ignored.
	response, body := codexTestGet(t, redirectURI+"?code=forged-code&state=state-wrong")
	if response.StatusCode != http.StatusBadRequest {
		t.Errorf("forged redirect status = %d, want 400", response.StatusCode)
	}
	if strings.Contains(body, "forged-code") {
		t.Errorf("forged redirect body = %q, want no reflected query parameter", body)
	}

	// The real redirect completes the flow exactly once.
	response, body = codexTestGet(t, redirectURI+"?code=good-code&state=state-good")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("valid redirect status = %d, want 200", response.StatusCode)
	}
	if contentType := response.Header.Get("Content-Type"); contentType != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/plain", contentType)
	}
	if response.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("X-Content-Type-Options = missing, want nosniff")
	}
	if !response.Close {
		t.Error("the connection of the redirect is kept, want it closed: it would outlive the listener")
	}
	if strings.Contains(body, "good-code") {
		t.Errorf("success body = %q, want no reflected authorization code", body)
	}

	result, err := server.Wait(context.Background())
	if err != nil {
		t.Fatalf("Wait() error = %v", err)
	}
	if result.Code != "good-code" {
		t.Errorf("Wait() code = %q, want good-code", result.Code)
	}
	if result.State != "state-good" {
		t.Errorf("Wait() state = %q, want state-good", result.State)
	}

	// The listener is gone: a second redirect cannot be served.
	if _, err := http.Get(redirectURI + "?code=second-code&state=state-good"); err == nil {
		t.Error("second redirect after a completed callback connected, want the listener to be closed")
	}
	again, waitErr := server.Wait(context.Background())
	if waitErr != nil {
		t.Fatalf("second Wait() error = %v, want the first result", waitErr)
	}
	if again.Code != result.Code || again.State != result.State {
		t.Errorf("second Wait() code = %q state = %q, want code = %q state = %q", again.Code, again.State, result.Code, result.State)
	}
}

func TestCodexOAuthCallbackIgnoresForgedRedirectUntilRealOne(t *testing.T) {
	t.Parallel()

	oauth := codexTestOAuthWithoutServer(t, codexTestNow)
	server, err := oauth.StartCallback("state-real")
	if err != nil {
		t.Fatalf("StartCallback() error = %v", err)
	}
	defer func() { _ = server.Close() }()

	redirectURI := server.RedirectURI()

	for _, forged := range []string{
		redirectURI + "?code=forged&state=wrong",
		redirectURI + "?code=forged",
		redirectURI + "?state=state-real&state=wrong",
	} {
		response, _ := codexTestGet(t, forged)
		if response.StatusCode != http.StatusBadRequest {
			t.Errorf("GET %q status = %d, want 400", forged, response.StatusCode)
		}
	}

	// A POST never completes the flow.
	post, err := http.Post(redirectURI+"?code=forged&state=state-real", "text/plain", nil)
	if err != nil {
		t.Fatalf("POST error = %v", err)
	}
	_ = post.Body.Close()
	if post.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", post.StatusCode)
	}

	response, _ := codexTestGet(t, redirectURI+"?code=real-code&state=state-real")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("real redirect status = %d, want 200", response.StatusCode)
	}
	result, err := server.Wait(context.Background())
	if err != nil {
		t.Fatalf("Wait() error = %v", err)
	}
	if result.Code != "real-code" {
		t.Errorf("Wait() code = %q, want real-code", result.Code)
	}
}

func TestCodexOAuthCallbackEscapesScriptInQuery(t *testing.T) {
	t.Parallel()

	oauth := codexTestOAuthWithoutServer(t, codexTestNow)
	server, err := oauth.StartCallback("state-xss")
	if err != nil {
		t.Fatalf("StartCallback() error = %v", err)
	}
	defer func() { _ = server.Close() }()

	injected := url.QueryEscape("<script>alert('xss')</script>")
	response, body := codexTestGet(t, server.RedirectURI()+"?code="+injected+"&state=state-xss")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", response.StatusCode)
	}
	if strings.Contains(body, "<script") || strings.Contains(body, "alert(") {
		t.Errorf("callback body = %q, want no reflected markup", body)
	}
	if !strings.Contains(response.Header.Get("Content-Type"), "text/plain") {
		t.Errorf("Content-Type = %q, want text/plain", response.Header.Get("Content-Type"))
	}
	result, err := server.Wait(context.Background())
	if err != nil {
		t.Fatalf("Wait() error = %v", err)
	}
	if result.Code != "<script>alert('xss')</script>" {
		t.Errorf("Wait() code = %q, want the decoded authorization code", result.Code)
	}
	if formatted := fmt.Sprintf("%v / %#v", result, result); strings.Contains(formatted, "alert(") {
		t.Errorf("formatted CodexCallbackResult = %q, want the code masked", formatted)
	}
}

func TestCodexOAuthCallbackErrorRedirect(t *testing.T) {
	t.Parallel()

	oauth := codexTestOAuthWithoutServer(t, codexTestNow)
	server, err := oauth.StartCallback("state-denied")
	if err != nil {
		t.Fatalf("StartCallback() error = %v", err)
	}
	defer func() { _ = server.Close() }()

	description := url.QueryEscape("<script>alert('denied')</script>")
	response, body := codexTestGet(t, server.RedirectURI()+"?error=access_denied&error_description="+description+"&state=state-denied")
	if response.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", response.StatusCode)
	}
	if strings.Contains(body, "<script") || strings.Contains(body, "alert(") {
		t.Errorf("error body = %q, want no reflected error description", body)
	}

	_, err = server.Wait(context.Background())
	if !errors.Is(err, ErrCodexOAuthDenied) {
		t.Fatalf("Wait() error = %v, want ErrCodexOAuthDenied", err)
	}
	if !strings.Contains(err.Error(), "access_denied") {
		t.Errorf("Wait() error = %q, want it to name access_denied", err)
	}
}

func TestCodexOAuthCallbackMissingCode(t *testing.T) {
	t.Parallel()

	oauth := codexTestOAuthWithoutServer(t, codexTestNow)
	server, err := oauth.StartCallback("state-empty")
	if err != nil {
		t.Fatalf("StartCallback() error = %v", err)
	}
	defer func() { _ = server.Close() }()

	response, _ := codexTestGet(t, server.RedirectURI()+"?state=state-empty")
	if response.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", response.StatusCode)
	}
	if _, err := server.Wait(context.Background()); !errors.Is(err, ErrCodexOAuthCallback) {
		t.Fatalf("Wait() error = %v, want ErrCodexOAuthCallback", err)
	}
}

func TestCodexOAuthCallbackContextCancel(t *testing.T) {
	t.Parallel()

	oauth := codexTestOAuthWithoutServer(t, codexTestNow)
	server, err := oauth.StartCallback("state-cancel")
	if err != nil {
		t.Fatalf("StartCallback() error = %v", err)
	}
	defer func() { _ = server.Close() }()
	redirectURI := server.RedirectURI()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := server.Wait(ctx); !errors.Is(err, ErrCodexOAuthCallback) || !errors.Is(err, context.Canceled) {
		t.Fatalf("Wait(cancelled ctx) error = %v, want ErrCodexOAuthCallback wrapping context.Canceled", err)
	}
	if _, err := http.Get(redirectURI); err == nil {
		t.Error("listener still accepts connections after a cancelled Wait")
	}
}

func TestCodexOAuthCallbackTimeout(t *testing.T) {
	t.Parallel()

	oauth, err := NewCodexOAuth(CodexOAuthConfig{
		AuthorizeURL:    "https://auth.example.com/oauth/authorize",
		TokenURL:        "https://auth.example.com/oauth/token",
		ClientID:        "test-client-id",
		CallbackTimeout: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewCodexOAuth() error = %v", err)
	}
	server, err := oauth.StartCallback("state-timeout")
	if err != nil {
		t.Fatalf("StartCallback() error = %v", err)
	}
	defer func() { _ = server.Close() }()

	_, err = server.Wait(context.Background())
	if !errors.Is(err, ErrCodexOAuthCallback) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Wait() error = %v, want ErrCodexOAuthCallback wrapping context.DeadlineExceeded", err)
	}
}

func TestCodexOAuthLoginEndToEnd(t *testing.T) {
	t.Parallel()

	idToken := codexTestIDToken(t, "acct-login")
	var mu sync.Mutex
	var tokenForm url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("ParseForm() error = %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		tokenForm = r.PostForm
		mu.Unlock()
		codexTestWriteJSON(w, http.StatusOK, codexTestTokenJSON("access-login", "refresh-login", idToken, 3600))
	}))
	defer server.Close()

	oauth := codexTestOAuth(t, server.URL)
	var authURL, redirectURI string
	token, err := oauth.Login(context.Background(), func(raw string) error {
		authURL = raw
		parsed, parseErr := url.Parse(raw)
		if parseErr != nil {
			return parseErr
		}
		query := parsed.Query()
		redirectURI = query.Get("redirect_uri")
		callback, parseErr := url.Parse(redirectURI)
		if parseErr != nil {
			return parseErr
		}
		callbackQuery := callback.Query()
		callbackQuery.Set("code", "code-login")
		callbackQuery.Set("state", query.Get("state"))
		callback.RawQuery = callbackQuery.Encode()
		response, getErr := http.Get(callback.String())
		if getErr != nil {
			return getErr
		}
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK {
			return fmt.Errorf("callback status = %d", response.StatusCode)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}

	if token.AccessToken != "access-login" {
		t.Errorf("AccessToken = %q, want access-login", token.AccessToken)
	}
	if token.RefreshToken != "refresh-login" {
		t.Errorf("RefreshToken = %q, want refresh-login", token.RefreshToken)
	}
	if token.AccountID != "acct-login" {
		t.Errorf("AccountID = %q, want acct-login", token.AccountID)
	}
	if token.TokenType != "Bearer" {
		t.Errorf("TokenType = %q, want Bearer", token.TokenType)
	}
	if want := codexTestNow.Add(time.Hour); !token.ExpiresAt.Equal(want) {
		t.Errorf("ExpiresAt = %v, want %v", token.ExpiresAt, want)
	}

	parsedAuth, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("url.Parse(authURL) error = %v", err)
	}
	authQuery := parsedAuth.Query()
	if parsedAuth.Hostname() != "127.0.0.1" {
		t.Errorf("authorize host = %q, want 127.0.0.1", parsedAuth.Hostname())
	}
	state := authQuery.Get("state")
	challenge := authQuery.Get("code_challenge")
	if len(state) < codexOAuthStateBytes || !isBase64URL(state) {
		t.Errorf("state = %q, want a high entropy base64url value", state)
	}
	if len(challenge) != 43 || !isBase64URL(challenge) {
		t.Errorf("code_challenge = %q, want a 43 character base64url value", challenge)
	}
	if authQuery.Get("code_challenge_method") != "S256" {
		t.Errorf("code_challenge_method = %q, want S256", authQuery.Get("code_challenge_method"))
	}

	mu.Lock()
	form := tokenForm
	mu.Unlock()
	if form.Get("grant_type") != "authorization_code" {
		t.Errorf("grant_type = %q, want authorization_code", form.Get("grant_type"))
	}
	if form.Get("code") != "code-login" {
		t.Errorf("code = %q, want code-login", form.Get("code"))
	}
	if form.Get("client_id") != "test-client-id" {
		t.Errorf("client_id = %q, want test-client-id", form.Get("client_id"))
	}
	if form.Get("redirect_uri") != redirectURI {
		t.Errorf("redirect_uri = %q, want %q", form.Get("redirect_uri"), redirectURI)
	}
	verifier := form.Get("code_verifier")
	if len(verifier) < codexOAuthVerifierMinLen || !isBase64URL(verifier) {
		t.Fatalf("code_verifier = %q, want a base64url verifier", verifier)
	}
	derived, err := CodexPKCEChallenge(verifier)
	if err != nil {
		t.Fatalf("CodexPKCEChallenge(verifier) error = %v", err)
	}
	if derived != challenge {
		t.Errorf("S256(code_verifier) = %q, want the authorization code_challenge %q", derived, challenge)
	}

	if _, err := http.Get(redirectURI); err == nil {
		t.Error("callback listener still accepts connections after Login returned")
	}
}

func TestCodexOAuthLoginContextCancel(t *testing.T) {
	t.Parallel()

	oauth := codexTestOAuthWithoutServer(t, codexTestNow)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var redirectURI string
	_, err := oauth.Login(ctx, func(raw string) error {
		parsed, parseErr := url.Parse(raw)
		if parseErr != nil {
			return parseErr
		}
		redirectURI = parsed.Query().Get("redirect_uri")
		return nil
	})
	if !errors.Is(err, ErrCodexOAuthCallback) || !errors.Is(err, context.Canceled) {
		t.Fatalf("Login(cancelled ctx) error = %v, want ErrCodexOAuthCallback wrapping context.Canceled", err)
	}
	if redirectURI == "" {
		t.Fatal("open callback did not receive an authorization url")
	}
	if _, getErr := http.Get(redirectURI); getErr == nil {
		t.Error("callback listener still accepts connections after a cancelled Login")
	}
}

func TestCodexOAuthLoginOpenFailure(t *testing.T) {
	t.Parallel()

	oauth := codexTestOAuthWithoutServer(t, codexTestNow)
	openErr := errors.New("no browser available")
	var redirectURI string
	_, err := oauth.Login(context.Background(), func(raw string) error {
		parsed, parseErr := url.Parse(raw)
		if parseErr != nil {
			return parseErr
		}
		redirectURI = parsed.Query().Get("redirect_uri")
		return openErr
	})
	if !errors.Is(err, ErrCodexOAuthCallback) {
		t.Fatalf("Login() error = %v, want ErrCodexOAuthCallback", err)
	}
	if !strings.Contains(err.Error(), "no browser available") {
		t.Errorf("Login() error = %q, want the open failure to be reported", err)
	}
	if _, getErr := http.Get(redirectURI); getErr == nil {
		t.Error("callback listener still accepts connections after open failed")
	}
}

func TestCodexOAuthExchangeCode(t *testing.T) {
	t.Parallel()

	idToken := codexTestIDToken(t, "acct-exchange")
	var mu sync.Mutex
	var form url.Values
	var method, contentType, accept string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("ParseForm() error = %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		form = r.PostForm
		method = r.Method
		contentType = r.Header.Get("Content-Type")
		accept = r.Header.Get("Accept")
		mu.Unlock()
		codexTestWriteJSON(w, http.StatusOK, codexTestTokenJSON("access-exchange", "refresh-exchange", idToken, 1800))
	}))
	defer server.Close()

	oauth := codexTestOAuth(t, server.URL)
	pkce, err := NewCodexPKCE()
	if err != nil {
		t.Fatalf("NewCodexPKCE() error = %v", err)
	}
	redirectURI := "http://127.0.0.1:4567/auth/callback"

	token, err := oauth.ExchangeCode(context.Background(), "  code-exchange  ", pkce.Verifier, redirectURI)
	if err != nil {
		t.Fatalf("ExchangeCode() error = %v", err)
	}
	if token.AccessToken != "access-exchange" || token.RefreshToken != "refresh-exchange" {
		t.Errorf("token = %v, want the exchanged access and refresh token", token)
	}
	if token.IDToken != idToken {
		t.Errorf("IDToken = %q, want the returned id token", token.IDToken)
	}
	if token.AccountID != "acct-exchange" {
		t.Errorf("AccountID = %q, want the account id from the id token claim", token.AccountID)
	}
	if token.TokenType != "Bearer" {
		t.Errorf("TokenType = %q, want Bearer when the endpoint omits it", token.TokenType)
	}
	if want := codexTestNow.Add(30 * time.Minute); !token.ExpiresAt.Equal(want) {
		t.Errorf("ExpiresAt = %v, want %v", token.ExpiresAt, want)
	}

	mu.Lock()
	gotMethod, gotContentType, gotAccept, gotForm := method, contentType, accept, form
	mu.Unlock()
	if gotMethod != http.MethodPost {
		t.Errorf("method = %q, want POST", gotMethod)
	}
	if gotContentType != "application/x-www-form-urlencoded" {
		t.Errorf("Content-Type = %q, want application/x-www-form-urlencoded", gotContentType)
	}
	if gotAccept != "application/json" {
		t.Errorf("Accept = %q, want application/json", gotAccept)
	}
	if gotForm.Get("grant_type") != "authorization_code" {
		t.Errorf("grant_type = %q, want authorization_code", gotForm.Get("grant_type"))
	}
	if gotForm.Get("code") != "code-exchange" {
		t.Errorf("code = %q, want the trimmed authorization code", gotForm.Get("code"))
	}
	if gotForm.Get("code_verifier") != pkce.Verifier {
		t.Errorf("code_verifier was not the generated verifier")
	}
	if gotForm.Get("redirect_uri") != redirectURI {
		t.Errorf("redirect_uri = %q, want %q", gotForm.Get("redirect_uri"), redirectURI)
	}
	if gotForm.Get("client_id") != "test-client-id" {
		t.Errorf("client_id = %q, want test-client-id", gotForm.Get("client_id"))
	}
}

func TestCodexOAuthExchangeCodeTokenShape(t *testing.T) {
	t.Parallel()

	payloads := []struct {
		name      string
		payload   string
		wantAcct  string
		wantType  string
		wantScope string
		wantTTL   time.Duration
	}{
		{
			name:      "explicit account id and default ttl",
			payload:   `{"access_token":"at","account_id":"acct-explicit","token_type":"Bearer","scope":"openid"}`,
			wantAcct:  "acct-explicit",
			wantType:  "Bearer",
			wantScope: "openid",
			wantTTL:   time.Hour,
		},
		{
			name:     "id token account claim",
			payload:  `{"access_token":"at","id_token":"ID_TOKEN","expires_in":60}`,
			wantAcct: "acct-claim",
			wantType: "Bearer",
			wantTTL:  time.Minute,
		},
	}
	for _, testCase := range payloads {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			payload := strings.Replace(testCase.payload, "ID_TOKEN", codexTestIDToken(t, "acct-claim"), 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				codexTestWriteJSON(w, http.StatusOK, payload)
			}))
			defer server.Close()

			oauth := codexTestOAuth(t, server.URL)
			pkce, err := NewCodexPKCE()
			if err != nil {
				t.Fatalf("NewCodexPKCE() error = %v", err)
			}
			token, err := oauth.ExchangeCode(context.Background(), "code", pkce.Verifier, "http://127.0.0.1:4567/auth/callback")
			if err != nil {
				t.Fatalf("ExchangeCode() error = %v", err)
			}
			if token.AccountID != testCase.wantAcct {
				t.Errorf("AccountID = %q, want %q", token.AccountID, testCase.wantAcct)
			}
			if token.TokenType != testCase.wantType {
				t.Errorf("TokenType = %q, want %q", token.TokenType, testCase.wantType)
			}
			if token.Scope != testCase.wantScope {
				t.Errorf("Scope = %q, want %q", token.Scope, testCase.wantScope)
			}
			if want := codexTestNow.Add(testCase.wantTTL); !token.ExpiresAt.Equal(want) {
				t.Errorf("ExpiresAt = %v, want %v", token.ExpiresAt, want)
			}
		})
	}
}

func TestCodexOAuthExchangeCodeErrors(t *testing.T) {
	t.Parallel()

	redirectURI := "http://127.0.0.1:4567/auth/callback"
	pkce, err := NewCodexPKCE()
	if err != nil {
		t.Fatalf("NewCodexPKCE() error = %v", err)
	}

	t.Run("error response scrubs the code verifier", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if parseErr := r.ParseForm(); parseErr != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			payload, marshalErr := json.Marshal(map[string]string{
				"error":             "invalid_grant",
				"error_description": "code rejected for verifier " + r.PostForm.Get("code_verifier"),
			})
			if marshalErr != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			codexTestWriteJSON(w, http.StatusBadRequest, string(payload))
		}))
		defer server.Close()

		oauth := codexTestOAuth(t, server.URL)
		_, exchangeErr := oauth.ExchangeCode(context.Background(), "code", pkce.Verifier, redirectURI)
		if !errors.Is(exchangeErr, ErrCodexOAuthExchange) {
			t.Fatalf("ExchangeCode() error = %v, want ErrCodexOAuthExchange", exchangeErr)
		}
		if !strings.Contains(exchangeErr.Error(), "invalid_grant") {
			t.Errorf("ExchangeCode() error = %q, want the endpoint error code", exchangeErr)
		}
		if strings.Contains(exchangeErr.Error(), pkce.Verifier) {
			t.Errorf("ExchangeCode() error = %q, leaks the code verifier", exchangeErr)
		}
		if !strings.Contains(exchangeErr.Error(), codexOAuthRedacted) {
			t.Errorf("ExchangeCode() error = %q, want the verifier replaced by the redaction marker", exchangeErr)
		}
	})

	t.Run("raw response body never reaches the error", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			codexTestWriteJSON(w, http.StatusInternalServerError, `{"access_token":"secret-access-token","refresh_token":"secret-refresh-token"}`)
		}))
		defer server.Close()

		oauth := codexTestOAuth(t, server.URL)
		_, exchangeErr := oauth.ExchangeCode(context.Background(), "code", pkce.Verifier, redirectURI)
		if !errors.Is(exchangeErr, ErrCodexOAuthExchange) {
			t.Fatalf("ExchangeCode() error = %v, want ErrCodexOAuthExchange", exchangeErr)
		}
		message := exchangeErr.Error()
		for _, secret := range []string{"secret-access-token", "secret-refresh-token"} {
			if strings.Contains(message, secret) {
				t.Errorf("ExchangeCode() error = %q, leaks %q", message, secret)
			}
		}
		if !strings.Contains(message, "HTTP 500") {
			t.Errorf("ExchangeCode() error = %q, want the HTTP status", message)
		}
	})

	t.Run("oversized response is refused", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, strings.Repeat("a", codexOAuthMaxResponseBytes+16))
		}))
		defer server.Close()

		oauth := codexTestOAuth(t, server.URL)
		_, exchangeErr := oauth.ExchangeCode(context.Background(), "code", pkce.Verifier, redirectURI)
		if !errors.Is(exchangeErr, ErrCodexOAuthExchange) {
			t.Fatalf("ExchangeCode() error = %v, want ErrCodexOAuthExchange", exchangeErr)
		}
		if !strings.Contains(exchangeErr.Error(), "exceeds") {
			t.Errorf("ExchangeCode() error = %q, want it to mention the size limit", exchangeErr)
		}
	})

	t.Run("invalid json", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "not json")
		}))
		defer server.Close()

		oauth := codexTestOAuth(t, server.URL)
		if _, exchangeErr := oauth.ExchangeCode(context.Background(), "code", pkce.Verifier, redirectURI); !errors.Is(exchangeErr, ErrCodexOAuthExchange) {
			t.Fatalf("ExchangeCode() error = %v, want ErrCodexOAuthExchange", exchangeErr)
		}
	})

	t.Run("missing access token", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			codexTestWriteJSON(w, http.StatusOK, `{"token_type":"Bearer","expires_in":60}`)
		}))
		defer server.Close()

		oauth := codexTestOAuth(t, server.URL)
		_, exchangeErr := oauth.ExchangeCode(context.Background(), "code", pkce.Verifier, redirectURI)
		if !errors.Is(exchangeErr, ErrCodexOAuthExchange) {
			t.Fatalf("ExchangeCode() error = %v, want ErrCodexOAuthExchange", exchangeErr)
		}
		if !strings.Contains(exchangeErr.Error(), "no access token") {
			t.Errorf("ExchangeCode() error = %q, want it to name the missing access token", exchangeErr)
		}
	})

	t.Run("cancelled context", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			codexTestWriteJSON(w, http.StatusOK, codexTestTokenJSON("at", "rt", "", 60))
		}))
		defer server.Close()

		oauth := codexTestOAuth(t, server.URL)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, exchangeErr := oauth.ExchangeCode(ctx, "secret-authorization-code", pkce.Verifier, redirectURI)
		if !errors.Is(exchangeErr, ErrCodexOAuthExchange) {
			t.Fatalf("ExchangeCode(cancelled) error = %v, want ErrCodexOAuthExchange", exchangeErr)
		}
		if strings.Contains(exchangeErr.Error(), "secret-authorization-code") {
			t.Errorf("ExchangeCode() error = %q, leaks the authorization code", exchangeErr)
		}
	})

	t.Run("input validation", func(t *testing.T) {
		t.Parallel()
		oauth := codexTestOAuthWithoutServer(t, codexTestNow)
		if _, validationErr := oauth.ExchangeCode(context.Background(), "  ", pkce.Verifier, redirectURI); !errors.Is(validationErr, ErrCodexOAuthConfig) {
			t.Errorf("ExchangeCode(blank code) error = %v, want ErrCodexOAuthConfig", validationErr)
		}
		if _, validationErr := oauth.ExchangeCode(context.Background(), "code", "short", redirectURI); !errors.Is(validationErr, ErrCodexOAuthConfig) {
			t.Errorf("ExchangeCode(short verifier) error = %v, want ErrCodexOAuthConfig", validationErr)
		}
		if _, validationErr := oauth.ExchangeCode(context.Background(), "code", pkce.Verifier, "http://example.com/auth/callback"); !errors.Is(validationErr, ErrCodexOAuthConfig) {
			t.Errorf("ExchangeCode(non loopback redirect) error = %v, want ErrCodexOAuthConfig", validationErr)
		}
	})
}

func TestCodexOAuthRefresh(t *testing.T) {
	t.Parallel()

	t.Run("rotates the token set", func(t *testing.T) {
		t.Parallel()
		idToken := codexTestIDToken(t, "acct-refresh")
		var mu sync.Mutex
		var form url.Values
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if parseErr := r.ParseForm(); parseErr != nil {
				t.Errorf("ParseForm() error = %v", parseErr)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			form = r.PostForm
			mu.Unlock()
			codexTestWriteJSON(w, http.StatusOK, codexTestTokenJSON("access-refreshed", "refresh-rotated", idToken, 900))
		}))
		defer server.Close()

		oauth := codexTestOAuth(t, server.URL)
		token, err := oauth.Refresh(context.Background(), "refresh-old")
		if err != nil {
			t.Fatalf("Refresh() error = %v", err)
		}
		if token.AccessToken != "access-refreshed" {
			t.Errorf("AccessToken = %q, want access-refreshed", token.AccessToken)
		}
		if token.RefreshToken != "refresh-rotated" {
			t.Errorf("RefreshToken = %q, want the rotated refresh token", token.RefreshToken)
		}
		if token.AccountID != "acct-refresh" {
			t.Errorf("AccountID = %q, want acct-refresh", token.AccountID)
		}
		if want := codexTestNow.Add(15 * time.Minute); !token.ExpiresAt.Equal(want) {
			t.Errorf("ExpiresAt = %v, want %v", token.ExpiresAt, want)
		}

		mu.Lock()
		gotForm := form
		mu.Unlock()
		if gotForm.Get("grant_type") != "refresh_token" {
			t.Errorf("grant_type = %q, want refresh_token", gotForm.Get("grant_type"))
		}
		if gotForm.Get("refresh_token") != "refresh-old" {
			t.Errorf("refresh_token = %q, want refresh-old", gotForm.Get("refresh_token"))
		}
		if gotForm.Get("client_id") != "test-client-id" {
			t.Errorf("client_id = %q, want test-client-id", gotForm.Get("client_id"))
		}
	})

	t.Run("keeps the refresh token when the endpoint does not rotate it", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			codexTestWriteJSON(w, http.StatusOK, `{"access_token":"access-only","expires_in":600}`)
		}))
		defer server.Close()

		oauth := codexTestOAuth(t, server.URL)
		token, err := oauth.Refresh(context.Background(), "refresh-kept")
		if err != nil {
			t.Fatalf("Refresh() error = %v", err)
		}
		if token.RefreshToken != "refresh-kept" {
			t.Errorf("RefreshToken = %q, want the supplied refresh token kept", token.RefreshToken)
		}
		if token.AccessToken != "access-only" {
			t.Errorf("AccessToken = %q, want access-only", token.AccessToken)
		}
	})

	t.Run("blank refresh token is refused", func(t *testing.T) {
		t.Parallel()
		oauth := codexTestOAuthWithoutServer(t, codexTestNow)
		if _, err := oauth.Refresh(context.Background(), "   "); !errors.Is(err, ErrCodexOAuthNoCredential) {
			t.Fatalf("Refresh(blank) error = %v, want ErrCodexOAuthNoCredential", err)
		}
	})

	t.Run("failed refresh scrubs the refresh token", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if parseErr := r.ParseForm(); parseErr != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			payload, marshalErr := json.Marshal(map[string]string{
				"error":             "invalid_grant",
				"error_description": "refresh token revoked: " + r.PostForm.Get("refresh_token"),
			})
			if marshalErr != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			codexTestWriteJSON(w, http.StatusBadRequest, string(payload))
		}))
		defer server.Close()

		oauth := codexTestOAuth(t, server.URL)
		_, err := oauth.Refresh(context.Background(), "refresh-secret-value")
		if !errors.Is(err, ErrCodexOAuthRefresh) {
			t.Fatalf("Refresh() error = %v, want ErrCodexOAuthRefresh", err)
		}
		if strings.Contains(err.Error(), "refresh-secret-value") {
			t.Errorf("Refresh() error = %q, leaks the refresh token", err)
		}
		if !strings.Contains(err.Error(), codexOAuthRedacted) {
			t.Errorf("Refresh() error = %q, want the refresh token replaced by the redaction marker", err)
		}
	})
}

func TestCodexTokenMasksSecrets(t *testing.T) {
	t.Parallel()

	token := CodexToken{
		AccessToken:  "secret-access-token",
		RefreshToken: "secret-refresh-token",
		IDToken:      "secret-id-token",
		AccountID:    "acct-secret",
		ExpiresAt:    codexTestNow.Add(time.Hour),
		TokenType:    "Bearer",
		Scope:        "openid profile",
	}
	formatted := []string{
		token.String(),
		token.GoString(),
		fmt.Sprintf("%v", token),
		fmt.Sprintf("%+v", token),
		fmt.Sprintf("%#v", token),
		fmt.Sprintf("%s", token),
	}
	for _, rendered := range formatted {
		for _, secret := range []string{"secret-access-token", "secret-refresh-token", "secret-id-token", "acct-secret"} {
			if strings.Contains(rendered, secret) {
				t.Errorf("formatted CodexToken %q leaked %q", rendered, secret)
			}
		}
		if !strings.Contains(rendered, codexOAuthRedacted) {
			t.Errorf("formatted CodexToken %q does not carry the redaction marker", rendered)
		}
		if !strings.Contains(rendered, "Bearer") || !strings.Contains(rendered, "openid profile") {
			t.Errorf("formatted CodexToken %q, want the non secret fields preserved", rendered)
		}
	}

	empty := fmt.Sprintf("%v", CodexToken{})
	if !strings.Contains(empty, "<empty>") {
		t.Errorf("formatted empty CodexToken = %q, want empty fields marked", empty)
	}
	if !strings.Contains(empty, "<unset>") {
		t.Errorf("formatted empty CodexToken = %q, want an unset expiry marked", empty)
	}
}

func TestCodexTokenExpired(t *testing.T) {
	t.Parallel()

	const skew = 2 * time.Minute
	cases := []struct {
		name  string
		token CodexToken
		want  bool
	}{
		{name: "valid for longer than the skew", token: CodexToken{AccessToken: "at", ExpiresAt: codexTestNow.Add(30 * time.Minute)}, want: false},
		{name: "expires inside the skew", token: CodexToken{AccessToken: "at", ExpiresAt: codexTestNow.Add(time.Minute)}, want: true},
		{name: "expires exactly at the skew boundary", token: CodexToken{AccessToken: "at", ExpiresAt: codexTestNow.Add(skew)}, want: true},
		{name: "expires one second after the skew", token: CodexToken{AccessToken: "at", ExpiresAt: codexTestNow.Add(skew + time.Second)}, want: false},
		{name: "already expired", token: CodexToken{AccessToken: "at", ExpiresAt: codexTestNow.Add(-time.Minute)}, want: true},
		{name: "unknown expiry", token: CodexToken{AccessToken: "at"}, want: false},
		{name: "missing access token", token: CodexToken{ExpiresAt: codexTestNow.Add(time.Hour)}, want: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			if got := testCase.token.Expired(codexTestNow, skew); got != testCase.want {
				t.Fatalf("Expired() = %v, want %v", got, testCase.want)
			}
		})
	}
}

func TestCodexTokenSourceSingleFlight(t *testing.T) {
	t.Parallel()

	var calls int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&calls, 1)
		// Widen the window so every caller observes the refresh in flight.
		time.Sleep(25 * time.Millisecond)
		codexTestWriteJSON(w, http.StatusOK, codexTestTokenJSON("fresh-access", "fresh-refresh", "", 3600))
	}))
	defer server.Close()

	oauth := codexTestOAuth(t, server.URL)
	source := NewCodexTokenSource(oauth, CodexToken{
		AccessToken:  "stale-access",
		RefreshToken: "stale-refresh",
		ExpiresAt:    codexTestNow.Add(30 * time.Second),
	}, nil)

	const callers = 20
	tokens := make([]CodexToken, callers)
	errs := make([]error, callers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			tokens[index], errs[index] = source.Token(context.Background())
		}(i)
	}
	close(start)
	wg.Wait()

	if got := atomic.LoadInt64(&calls); got != 1 {
		t.Errorf("refresh endpoint calls = %d, want exactly 1 for %d concurrent callers", got, callers)
	}
	for i := 0; i < callers; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d Token() error = %v", i, errs[i])
		}
		if tokens[i].AccessToken != "fresh-access" {
			t.Errorf("caller %d AccessToken = %q, want fresh-access", i, tokens[i].AccessToken)
		}
		if tokens[i].RefreshToken != "fresh-refresh" {
			t.Errorf("caller %d RefreshToken = %q, want fresh-refresh", i, tokens[i].RefreshToken)
		}
	}

	// The refreshed token is cached, so a later caller does not refresh again.
	if _, err := source.Token(context.Background()); err != nil {
		t.Fatalf("Token() after the refresh error = %v", err)
	}
	if got := atomic.LoadInt64(&calls); got != 1 {
		t.Errorf("refresh endpoint calls after a cache hit = %d, want 1", got)
	}
}

func TestCodexTokenSourceCachesValidToken(t *testing.T) {
	t.Parallel()

	var calls int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&calls, 1)
		codexTestWriteJSON(w, http.StatusOK, codexTestTokenJSON("unexpected", "unexpected", "", 3600))
	}))
	defer server.Close()

	oauth := codexTestOAuth(t, server.URL)
	valid := CodexToken{
		AccessToken:  "still-valid",
		RefreshToken: "refresh-valid",
		ExpiresAt:    codexTestNow.Add(time.Hour),
	}
	source := NewCodexTokenSource(oauth, valid, nil)

	const callers = 20
	errs := make([]error, callers)
	tokens := make([]CodexToken, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			tokens[index], errs[index] = source.Token(context.Background())
		}(i)
	}
	wg.Wait()

	if got := atomic.LoadInt64(&calls); got != 0 {
		t.Errorf("refresh endpoint calls = %d, want 0 while the token is valid", got)
	}
	for i := 0; i < callers; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d Token() error = %v", i, errs[i])
		}
		if tokens[i].AccessToken != "still-valid" {
			t.Errorf("caller %d AccessToken = %q, want still-valid", i, tokens[i].AccessToken)
		}
	}
}

func TestCodexTokenSourceWithoutRefreshToken(t *testing.T) {
	t.Parallel()

	var calls int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&calls, 1)
		codexTestWriteJSON(w, http.StatusOK, codexTestTokenJSON("unexpected", "unexpected", "", 3600))
	}))
	defer server.Close()

	oauth := codexTestOAuth(t, server.URL)
	source := NewCodexTokenSource(oauth, CodexToken{
		AccessToken: "stale-access",
		ExpiresAt:   codexTestNow.Add(-time.Minute),
	}, nil)

	if _, err := source.Token(context.Background()); !errors.Is(err, ErrCodexOAuthNoCredential) {
		t.Fatalf("Token() error = %v, want ErrCodexOAuthNoCredential", err)
	}
	if got := atomic.LoadInt64(&calls); got != 0 {
		t.Errorf("refresh endpoint calls = %d, want 0 without a refresh token", got)
	}
}

func TestCodexTokenSourceRequiresOAuthClient(t *testing.T) {
	t.Parallel()

	source := NewCodexTokenSource(nil, CodexToken{AccessToken: "at"}, nil)
	if _, err := source.Token(context.Background()); !errors.Is(err, ErrCodexOAuthConfig) {
		t.Fatalf("Token() error = %v, want ErrCodexOAuthConfig", err)
	}
}

func TestCodexTokenSourceCancelledCallerKeepsSharedRefresh(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	var calls int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&calls, 1)
		<-release
		codexTestWriteJSON(w, http.StatusOK, codexTestTokenJSON("fresh-access", "fresh-refresh", "", 3600))
	}))
	defer server.Close()

	oauth := codexTestOAuth(t, server.URL)
	source := NewCodexTokenSource(oauth, CodexToken{
		AccessToken:  "stale-access",
		RefreshToken: "stale-refresh",
		ExpiresAt:    codexTestNow.Add(30 * time.Second),
	}, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if _, err := source.Token(ctx); !errors.Is(err, ErrCodexOAuthRefresh) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Token(timed out ctx) error = %v, want ErrCodexOAuthRefresh wrapping context.DeadlineExceeded", err)
	}

	// The shared refresh was not cancelled by the caller that gave up.
	close(release)
	token, err := source.Token(context.Background())
	if err != nil {
		t.Fatalf("Token() after the refresh completed error = %v", err)
	}
	if token.AccessToken != "fresh-access" {
		t.Errorf("AccessToken = %q, want fresh-access", token.AccessToken)
	}
	if got := atomic.LoadInt64(&calls); got != 1 {
		t.Errorf("refresh endpoint calls = %d, want 1", got)
	}
}

func TestCodexTokenSourceRefreshFailureIsRetryable(t *testing.T) {
	t.Parallel()

	var calls int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt64(&calls, 1) == 1 {
			codexTestWriteJSON(w, http.StatusInternalServerError, `{"error":"server_error"}`)
			return
		}
		codexTestWriteJSON(w, http.StatusOK, codexTestTokenJSON("fresh-access", "fresh-refresh", "", 3600))
	}))
	defer server.Close()

	oauth := codexTestOAuth(t, server.URL)
	source := NewCodexTokenSource(oauth, CodexToken{
		AccessToken:  "stale-access",
		RefreshToken: "stale-refresh",
		ExpiresAt:    codexTestNow.Add(30 * time.Second),
	}, nil)

	if _, err := source.Token(context.Background()); !errors.Is(err, ErrCodexOAuthRefresh) {
		t.Fatalf("first Token() error = %v, want ErrCodexOAuthRefresh", err)
	}
	token, err := source.Token(context.Background())
	if err != nil {
		t.Fatalf("second Token() error = %v, want a retried refresh", err)
	}
	if token.AccessToken != "fresh-access" {
		t.Errorf("AccessToken = %q, want fresh-access", token.AccessToken)
	}
	if got := atomic.LoadInt64(&calls); got != 2 {
		t.Errorf("refresh endpoint calls = %d, want 2", got)
	}
}

func TestCodexTokenSourcePersistsRefreshedToken(t *testing.T) {
	t.Parallel()

	store := NewFileCodexTokenStore(filepath.Join(t.TempDir(), "codex-token.json"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		codexTestWriteJSON(w, http.StatusOK, codexTestTokenJSON("fresh-access", "fresh-refresh", codexTestIDToken(t, "acct-store"), 3600))
	}))
	defer server.Close()

	oauth := codexTestOAuth(t, server.URL)
	source := NewCodexTokenSource(oauth, CodexToken{
		AccessToken:  "stale-access",
		RefreshToken: "stale-refresh",
		ExpiresAt:    codexTestNow.Add(30 * time.Second),
	}, store)

	token, err := source.Token(context.Background())
	if err != nil {
		t.Fatalf("Token() error = %v", err)
	}
	stored, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if stored.AccessToken != token.AccessToken || stored.RefreshToken != token.RefreshToken {
		t.Errorf("stored token = %v, want the refreshed token %v", stored, token)
	}
	if stored.AccountID != "acct-store" {
		t.Errorf("stored AccountID = %q, want acct-store", stored.AccountID)
	}
	if !stored.ExpiresAt.Equal(token.ExpiresAt) {
		t.Errorf("stored ExpiresAt = %v, want %v", stored.ExpiresAt, token.ExpiresAt)
	}
	if runtime.GOOS != "windows" {
		info, statErr := os.Stat(store.Path)
		if statErr != nil {
			t.Fatalf("stat token file error = %v", statErr)
		}
		if perm := info.Mode().Perm(); perm != codexOAuthTokenFilePerm {
			t.Errorf("token file mode = %04o, want %04o", perm, codexOAuthTokenFilePerm)
		}
	}
}

func TestCodexTokenSourceReportsStoreFailure(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	blocker := filepath.Join(directory, "blocker")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("WriteFile(blocker) error = %v", err)
	}
	store := NewFileCodexTokenStore(filepath.Join(blocker, "codex-token.json"))

	var calls int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&calls, 1)
		codexTestWriteJSON(w, http.StatusOK, codexTestTokenJSON("fresh-access", "fresh-refresh", "", 3600))
	}))
	defer server.Close()

	oauth := codexTestOAuth(t, server.URL)
	source := NewCodexTokenSource(oauth, CodexToken{
		AccessToken:  "stale-access",
		RefreshToken: "stale-refresh",
		ExpiresAt:    codexTestNow.Add(30 * time.Second),
	}, store)

	_, err := source.Token(context.Background())
	if !errors.Is(err, ErrCodexOAuthRefresh) {
		t.Fatalf("Token() error = %v, want ErrCodexOAuthRefresh", err)
	}
	if !strings.Contains(err.Error(), "persist") {
		t.Errorf("Token() error = %q, want it to name the persistence failure", err)
	}

	// The refreshed token stays usable in memory even though it was not saved.
	token, err := source.Token(context.Background())
	if err != nil {
		t.Fatalf("second Token() error = %v, want the in memory token", err)
	}
	if token.AccessToken != "fresh-access" {
		t.Errorf("AccessToken = %q, want fresh-access", token.AccessToken)
	}
	if got := atomic.LoadInt64(&calls); got != 1 {
		t.Errorf("refresh endpoint calls = %d, want 1", got)
	}
}

func TestFileCodexTokenStoreRoundTrip(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "nested", "codex-token.json")
	store := NewFileCodexTokenStore(path)

	if _, err := store.Load(); !errors.Is(err, ErrCodexOAuthTokenFile) || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Load() on a missing file error = %v, want ErrCodexOAuthTokenFile wrapping fs.ErrNotExist", err)
	}

	first := CodexToken{
		AccessToken:  "access-first",
		RefreshToken: "refresh-first",
		IDToken:      "id-first",
		AccountID:    "acct-first",
		ExpiresAt:    codexTestNow.Add(time.Hour),
		TokenType:    "Bearer",
		Scope:        "openid profile email",
	}
	if err := store.Save(first); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	if runtime.GOOS != "windows" {
		dirInfo, err := os.Stat(filepath.Dir(path))
		if err != nil {
			t.Fatalf("stat token directory error = %v", err)
		}
		if perm := dirInfo.Mode().Perm(); perm != codexOAuthDirPerm {
			t.Errorf("token directory mode = %04o, want %04o", perm, codexOAuthDirPerm)
		}
		fileInfo, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat token file error = %v", err)
		}
		if perm := fileInfo.Mode().Perm(); perm != codexOAuthTokenFilePerm {
			t.Errorf("token file mode = %04o, want %04o", perm, codexOAuthTokenFilePerm)
		}
	}

	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("ReadDir() error = %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Errorf("token directory entries = %v, want only the token file", names)
	}

	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded.AccessToken != first.AccessToken || loaded.RefreshToken != first.RefreshToken {
		t.Errorf("loaded token = %v, want the saved token %v", loaded, first)
	}
	if loaded.IDToken != first.IDToken || loaded.AccountID != first.AccountID {
		t.Errorf("loaded identity fields = %v, want the saved ones", loaded)
	}
	if loaded.TokenType != first.TokenType || loaded.Scope != first.Scope {
		t.Errorf("loaded metadata = %v, want the saved ones", loaded)
	}
	if !loaded.ExpiresAt.Equal(first.ExpiresAt) {
		t.Errorf("loaded ExpiresAt = %v, want %v", loaded.ExpiresAt, first.ExpiresAt)
	}

	// A second save replaces the document atomically.
	second := CodexToken{
		AccessToken:  "access-second",
		RefreshToken: "refresh-second",
		ExpiresAt:    codexTestNow.Add(2 * time.Hour),
	}
	if err := store.Save(second); err != nil {
		t.Fatalf("second Save() error = %v", err)
	}
	loaded, err = store.Load()
	if err != nil {
		t.Fatalf("Load() after replace error = %v", err)
	}
	if loaded.AccessToken != "access-second" || loaded.RefreshToken != "refresh-second" {
		t.Errorf("loaded token = %v, want the replaced token", loaded)
	}
	if loaded.IDToken != "" || loaded.AccountID != "" {
		t.Errorf("loaded identity fields = %v, want them cleared by the replace", loaded)
	}
	if !loaded.ExpiresAt.Equal(second.ExpiresAt) {
		t.Errorf("loaded ExpiresAt = %v, want %v", loaded.ExpiresAt, second.ExpiresAt)
	}
	entries, err = os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("ReadDir() after replace error = %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("token directory holds %d entries, want only the token file", len(entries))
	}
}

func TestFileCodexTokenStoreTokenWithoutExpiry(t *testing.T) {
	t.Parallel()

	store := NewFileCodexTokenStore(filepath.Join(t.TempDir(), "codex-token.json"))
	if err := store.Save(CodexToken{AccessToken: "access-no-expiry"}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded.AccessToken != "access-no-expiry" {
		t.Errorf("AccessToken = %q, want access-no-expiry", loaded.AccessToken)
	}
	if !loaded.ExpiresAt.IsZero() {
		t.Errorf("ExpiresAt = %v, want the zero time when no expiry was saved", loaded.ExpiresAt)
	}
}

func TestFileCodexTokenStoreRejectsLoosePermissions(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		// Windows only models the read only bit, so a 0644 file cannot be told
		// apart from 0600 and the store skips the permission check there.
		t.Skip("Windows only models the read-only bit, so the store skips the POSIX permission check")
	}

	path := filepath.Join(t.TempDir(), "codex-token.json")
	store := NewFileCodexTokenStore(path)
	if err := store.Save(CodexToken{AccessToken: "access-loose"}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("Chmod() error = %v", err)
	}
	_, err := store.Load()
	if !errors.Is(err, ErrCodexOAuthTokenFile) {
		t.Fatalf("Load() error = %v, want ErrCodexOAuthTokenFile", err)
	}
	if !strings.Contains(err.Error(), "0644") {
		t.Errorf("Load() error = %q, want it to name the offending mode", err)
	}
	if strings.Contains(err.Error(), "access-loose") {
		t.Errorf("Load() error = %q, leaks the stored token", err)
	}
}

func TestFileCodexTokenStoreRejectsBrokenFiles(t *testing.T) {
	t.Parallel()

	writeFile := func(t *testing.T, content string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "codex-token.json")
		if err := os.WriteFile(path, []byte(content), codexOAuthTokenFilePerm); err != nil {
			t.Fatalf("WriteFile() error = %v", err)
		}
		return path
	}

	cases := []struct {
		name    string
		prepare func(t *testing.T) string
		want    string
	}{
		{
			name:    "not json",
			prepare: func(t *testing.T) string { return writeFile(t, "not json at all") },
			want:    "not valid json",
		},
		{
			name: "invalid expiry",
			prepare: func(t *testing.T) string {
				return writeFile(t, `{"version":1,"access_token":"at","expires_at":"yesterday"}`)
			},
			want: "invalid expiry",
		},
		{
			name:    "unsupported version",
			prepare: func(t *testing.T) string { return writeFile(t, `{"version":9,"access_token":"at"}`) },
			want:    "not supported",
		},
		{
			name:    "oversized file",
			prepare: func(t *testing.T) string { return writeFile(t, strings.Repeat("a", codexOAuthMaxTokenFileBytes+16)) },
			want:    "exceeds",
		},
		{
			name: "directory",
			prepare: func(t *testing.T) string {
				t.Helper()
				return t.TempDir()
			},
			want: "not a regular file",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			store := NewFileCodexTokenStore(testCase.prepare(t))
			_, err := store.Load()
			if !errors.Is(err, ErrCodexOAuthTokenFile) {
				t.Fatalf("Load() error = %v, want ErrCodexOAuthTokenFile", err)
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Errorf("Load() error = %q, want it to mention %q", err, testCase.want)
			}
		})
	}

	t.Run("blank path", func(t *testing.T) {
		t.Parallel()
		store := NewFileCodexTokenStore("   ")
		if _, err := store.Load(); !errors.Is(err, ErrCodexOAuthTokenFile) {
			t.Errorf("Load() error = %v, want ErrCodexOAuthTokenFile", err)
		}
		if err := store.Save(CodexToken{AccessToken: "at"}); !errors.Is(err, ErrCodexOAuthTokenFile) {
			t.Errorf("Save() error = %v, want ErrCodexOAuthTokenFile", err)
		}
	})
}
