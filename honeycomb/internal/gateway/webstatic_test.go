package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// webFixture is one companion web bundle on disk, with a file outside it that
// no request may reach.
type webFixture struct {
	dir       string
	secretDir string
}

// newWebFixture writes a bundle of the files a phone opens: the page, Go's
// loader, the module and one nested asset.
func newWebFixture(t *testing.T) webFixture {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "web")
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatalf("create the bundle: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "empty"), 0o755); err != nil {
		t.Fatalf("create an empty directory of the bundle: %v", err)
	}
	files := map[string]string{
		filepath.Join(dir, "index.html"):                        "<!doctype html><title>HoneyComb</title>",
		filepath.Join(dir, "wasm_exec.js"):                      "// Go's loader of WebAssembly\n",
		filepath.Join(dir, "honeycomb-companion.ab12cd34.wasm"): "\x00asm\x01\x00\x00\x00",
		filepath.Join(dir, "assets", "page.txt"):                "a nested asset",
		filepath.Join(dir, "rpc"):                               "a file that must not shadow the RPC route",
		filepath.Join(root, "secret.txt"):                       "the secret beside the bundle",
	}
	for name, body := range files {
		if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return webFixture{dir: dir, secretDir: root}
}

// newWebGateway builds an authenticated gateway that serves bundle.
func newWebGateway(t *testing.T, webDir string) *httptest.Server {
	t.Helper()
	pm := NewPairingManager()
	srv, err := NewServer(ServerConfig{
		Events:      NewMemoryEventSource(),
		Pairing:     pm,
		RequireAuth: true,
		WebDir:      webDir,
	})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts
}

// getWeb requests one path and reports the response and its body.
func getWeb(t *testing.T, target string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(target)
	if err != nil {
		t.Fatalf("get %s: %v", target, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", target, err)
	}
	return resp, string(body)
}

func TestWebBundleServesTheCompanionPage(t *testing.T) {
	fixture := newWebFixture(t)
	ts := newWebGateway(t, fixture.dir)

	for _, path := range []string{"/", "/index.html"} {
		resp, body := getWeb(t, ts.URL+path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status of %s = %d, want 200", path, resp.StatusCode)
		}
		if !strings.Contains(body, "HoneyComb") {
			t.Fatalf("body of %s = %q, want the companion page", path, body)
		}
		if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
			t.Fatalf("content type of %s = %q, want text/html", path, got)
		}
	}

	resp, body := getWeb(t, ts.URL+"/wasm_exec.js")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "loader of WebAssembly") {
		t.Fatalf("wasm_exec.js = %d %q", resp.StatusCode, body)
	}

	// Safari refuses to instantiate a module that is not served as
	// application/wasm, so the type is part of the contract.
	resp, body = getWeb(t, ts.URL+"/honeycomb-companion.ab12cd34.wasm")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status of the module = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != webWasmType {
		t.Fatalf("content type of the module = %q, want %q", got, webWasmType)
	}
	if body != "\x00asm\x01\x00\x00\x00" {
		t.Fatalf("module body = %q, want the module bytes", body)
	}

	resp, body = getWeb(t, ts.URL+"/assets/page.txt")
	if resp.StatusCode != http.StatusOK || body != "a nested asset" {
		t.Fatalf("nested asset = %d %q", resp.StatusCode, body)
	}
}

// TestWebBundleCarriesTheSecurityHeaders pins the answer of the bundle: the
// page is never cached, every answer of the bundle names the policy it is
// served under, and nothing of it may frame this origin or leak its address.
func TestWebBundleCarriesTheSecurityHeaders(t *testing.T) {
	fixture := newWebFixture(t)
	ts := newWebGateway(t, fixture.dir)

	for _, path := range []string{"/", "/index.html"} {
		resp, _ := getWeb(t, ts.URL+path)
		if got := resp.Header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control of %s = %q, want no-store", path, got)
		}
		if got := resp.Header.Get("Referrer-Policy"); got != webReferrerPolicy {
			t.Fatalf("Referrer-Policy of %s = %q, want %q", path, got, webReferrerPolicy)
		}
		if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("X-Content-Type-Options of %s = %q, want nosniff", path, got)
		}
		policy := resp.Header.Get("Content-Security-Policy")
		if policy == "" {
			t.Fatalf("%s answers with no Content-Security-Policy", path)
		}
		for _, want := range []string{
			"default-src 'self'",
			"script-src 'self' 'wasm-unsafe-eval'",
			"object-src 'none'",
			"base-uri 'none'",
			"frame-ancestors 'none'",
		} {
			if !strings.Contains(policy, want) {
				t.Fatalf("Content-Security-Policy of %s = %q, want it to hold %q", path, policy, want)
			}
		}
		if strings.Contains(policy, " 'unsafe-eval'") {
			t.Fatalf("Content-Security-Policy of %s grants unsafe-eval: %q", path, policy)
		}
	}

	// The module is named by the hash of its content, so it stays cacheable,
	// and it is served under the same policy as the page that loads it.
	resp, _ := getWeb(t, ts.URL+"/honeycomb-companion.ab12cd34.wasm")
	if got := resp.Header.Get("Content-Security-Policy"); got != webContentSecurityPolicy {
		t.Fatalf("the module's Content-Security-Policy = %q, want %q", got, webContentSecurityPolicy)
	}
	if got := resp.Header.Get("Cache-Control"); got == "no-store" {
		t.Fatal("the content hashed module is served no-store, though its name already tells the builds apart")
	}
}

func TestWebBundleNeverListsADirectory(t *testing.T) {
	fixture := newWebFixture(t)
	ts := newWebGateway(t, fixture.dir)

	// A directory of the bundle that holds no index.html is not found: the
	// bundle is a page, never an index of what it was built from.
	for _, path := range []string{"/assets/", "/assets", "/empty/", "/empty"} {
		resp, body := getWeb(t, ts.URL+path)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("status of %s = %d, want 404", path, resp.StatusCode)
		}
		if strings.Contains(body, "page.txt") || strings.Contains(body, "index.html") {
			t.Fatalf("the answer to %s lists the bundle: %q", path, body)
		}
	}
}

func TestWebBundleNeverServesAFileOutsideItsDirectory(t *testing.T) {
	fixture := newWebFixture(t)
	bundle, err := newWebBundle(fixture.dir)
	if err != nil {
		t.Fatalf("open the bundle: %v", err)
	}

	targets := []string{
		"/../secret.txt",
		"/..%2fsecret.txt",
		"/assets/../../secret.txt",
		"/%2e%2e/secret.txt",
		"/....//secret.txt",
		"/..\\secret.txt",
	}
	for _, target := range targets {
		decoded, uerr := url.PathUnescape(target)
		if uerr != nil {
			t.Fatalf("unescape %q: %v", target, uerr)
		}
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.URL.Path = decoded
		rec := httptest.NewRecorder()
		bundle.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status of %s = %d, want 404", target, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "the secret beside the bundle") {
			t.Fatalf("%s served a file outside the bundle", target)
		}
	}

	// The same attempts through the whole gateway never reach the file either.
	ts := newWebGateway(t, fixture.dir)
	for _, target := range targets {
		resp, body := getWeb(t, ts.URL+target)
		if resp.StatusCode == http.StatusOK || strings.Contains(body, "the secret beside the bundle") {
			t.Fatalf("%s was served by the gateway: %d %q", target, resp.StatusCode, body)
		}
	}
}

func TestWebBundleLeavesTheGatewayRoutesAlone(t *testing.T) {
	fixture := newWebFixture(t)
	ts := newWebGateway(t, fixture.dir)

	// The bundle holds a file named rpc, and the RPC route still answers: the
	// API is not shadowed by a file of the bundle.
	status, env := postRPC(t, ts.URL+"/rpc", "gateway.ping", map[string]any{}, nil)
	if status != http.StatusUnauthorized || env.Error == nil || env.Error.Code != -32001 {
		t.Fatalf("unauthenticated ping = %d %+v, want 401 of -32001", status, env)
	}

	resp, body := getWeb(t, ts.URL+"/ws")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status of an unauthenticated /ws = %d, want 401", resp.StatusCode)
	}
	if strings.Contains(body, "HoneyComb") {
		t.Fatalf("the page answered for /ws: %q", body)
	}

	resp, body = getWeb(t, ts.URL+"/healthz")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status of /healthz = %d, want 200", resp.StatusCode)
	}
	var ping pingResult
	if err := json.Unmarshal([]byte(body), &ping); err != nil || !ping.OK {
		t.Fatalf("/healthz = %q, want an ok liveness answer", body)
	}
}

func TestWebBundleIsServedOnlyWhenItHoldsAPage(t *testing.T) {
	// A directory without an index.html is no bundle: the gateway keeps
	// serving its API and answers the page as not found.
	empty := t.TempDir()
	if err := os.WriteFile(filepath.Join(empty, "wasm_exec.js"), []byte("loader"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	ts := newWebGateway(t, empty)
	resp, _ := getWeb(t, ts.URL+"/")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status of / without a bundle = %d, want 404", resp.StatusCode)
	}
	status, env := postRPC(t, ts.URL+"/rpc", "gateway.ping", map[string]any{}, nil)
	if status != http.StatusUnauthorized || env.Error == nil {
		t.Fatalf("unauthenticated ping without a bundle = %d %+v, want 401", status, env)
	}

	// No web directory at all serves no page either.
	bare := newWebGateway(t, "")
	resp, _ = getWeb(t, bare.URL+"/")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status of / of a gateway without a bundle = %d, want 404", resp.StatusCode)
	}
}

func TestWebBundleAnswersOnlyGetAndHead(t *testing.T) {
	fixture := newWebFixture(t)
	ts := newWebGateway(t, fixture.dir)

	resp, err := http.Post(ts.URL+"/index.html", "text/plain", strings.NewReader("x"))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("status of a POST to the page = %d, want 405", resp.StatusCode)
	}

	req, err := http.NewRequest(http.MethodHead, ts.URL+"/", nil)
	if err != nil {
		t.Fatalf("build the HEAD request: %v", err)
	}
	head, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("head: %v", err)
	}
	defer func() { _ = head.Body.Close() }()
	if head.StatusCode != http.StatusOK {
		t.Fatalf("status of HEAD / = %d, want 200", head.StatusCode)
	}
}
