package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeWebBundleFixture writes the files a companion web bundle is made of.
func writeWebBundleFixture(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create the web directory: %v", err)
	}
	files := map[string]string{
		"index.html":                        "<!doctype html><title>HoneyComb</title>",
		"wasm_exec.js":                      "// Go's loader of WebAssembly\n",
		"honeycomb-companion.ab12cd34.wasm": "\x00asm\x01\x00\x00\x00",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
}

// fetchWeb requests one path of the authenticated listener and reports the
// response and its body.
func fetchWeb(t *testing.T, target string) (*http.Response, string) {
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

// TestRemoteGatewayServesTheCompanionWebBundle proves a phone opens the
// authenticated listener and gets the page, the loader and the module on the
// origin the API is on, so the page needs no CORS and no second host.
func TestRemoteGatewayServesTheCompanionWebBundle(t *testing.T) {
	dir := t.TempDir()
	webDir := filepath.Join(dir, webDirName)
	writeWebBundleFixture(t, webDir)

	daemon, err := New(Config{DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	cleanupDaemon(t, daemon)

	ts := httptest.NewServer(daemon.RemoteHandler())
	defer ts.Close()

	resp, body := fetchWeb(t, ts.URL+"/")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status of / = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(body, "HoneyComb") {
		t.Fatalf("body of / = %q, want the companion page", body)
	}

	resp, body = fetchWeb(t, ts.URL+"/wasm_exec.js")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "loader of WebAssembly") {
		t.Fatalf("wasm_exec.js = %d %q", resp.StatusCode, body)
	}

	resp, _ = fetchWeb(t, ts.URL+"/honeycomb-companion.ab12cd34.wasm")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status of the module = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "application/wasm" {
		t.Fatalf("content type of the module = %q, want application/wasm", got)
	}

	// The API on the same origin keeps demanding its credential: the page is
	// public, the work is not.
	rpc, err := http.Post(ts.URL+"/rpc", "application/json", strings.NewReader(`{"method":"gateway.ping"}`))
	if err != nil {
		t.Fatalf("post /rpc: %v", err)
	}
	defer func() { _ = rpc.Body.Close() }()
	if rpc.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status of an unauthenticated /rpc = %d, want 401", rpc.StatusCode)
	}
}

// TestWebDirFlagOverridesTheDataDirectoryBundle proves an explicit -web-dir is
// the bundle that is served, wherever it lives.
func TestWebDirFlagOverridesTheDataDirectoryBundle(t *testing.T) {
	dir := t.TempDir()
	writeWebBundleFixture(t, filepath.Join(dir, webDirName))
	explicit := filepath.Join(t.TempDir(), "bundle")
	writeWebBundleFixture(t, explicit)
	if err := os.WriteFile(filepath.Join(explicit, "index.html"), []byte("the explicit bundle"), 0o600); err != nil {
		t.Fatalf("write the explicit index.html: %v", err)
	}

	daemon, err := New(Config{DataDir: dir, WebDir: explicit, Version: "test"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	cleanupDaemon(t, daemon)

	ts := httptest.NewServer(daemon.RemoteHandler())
	defer ts.Close()
	resp, body := fetchWeb(t, ts.URL+"/")
	if resp.StatusCode != http.StatusOK || body != "the explicit bundle" {
		t.Fatalf("body of / = %d %q, want the bundle of -web-dir", resp.StatusCode, body)
	}
}

// TestDataDirectoryWithoutABundleServesNoPage proves a daemon that was never
// given a bundle keeps serving its API and answers the page as not found.
func TestDataDirectoryWithoutABundleServesNoPage(t *testing.T) {
	dir := t.TempDir()
	daemon, err := New(Config{DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	cleanupDaemon(t, daemon)

	ts := httptest.NewServer(daemon.RemoteHandler())
	defer ts.Close()
	resp, _ := fetchWeb(t, ts.URL+"/")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status of / = %d, want 404", resp.StatusCode)
	}
	resp, _ = fetchWeb(t, ts.URL+"/healthz")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status of /healthz = %d, want 200", resp.StatusCode)
	}
}

// TestConfigResolvesTheCompanionWebDirectory proves the bundle directory is
// found in the data directory without a flag and is made absolute when named.
func TestConfigResolvesTheCompanionWebDirectory(t *testing.T) {
	dir := t.TempDir()
	if got := resolvedWebDir(t, Config{DataDir: dir}); got != "" {
		t.Fatalf("WebDir of a data directory without a bundle = %q, want empty", got)
	}

	writeWebBundleFixture(t, filepath.Join(dir, webDirName))
	want := filepath.Join(dir, webDirName)
	if got := resolvedWebDir(t, Config{DataDir: dir}); got != want {
		t.Fatalf("WebDir = %q, want %q", got, want)
	}

	named := filepath.Join(t.TempDir(), "elsewhere")
	if got := resolvedWebDir(t, Config{DataDir: t.TempDir(), WebDir: named}); got != named {
		t.Fatalf("WebDir of -web-dir = %q, want %q", got, named)
	}
}

// resolvedWebDir reports the web directory one configuration resolves to.
func resolvedWebDir(t *testing.T, cfg Config) string {
	t.Helper()
	normalized, err := cfg.normalized()
	if err != nil {
		t.Fatalf("normalized() error = %v", err)
	}
	return normalized.WebDir
}
