package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestStatusReportsTheInjectedVersion(t *testing.T) {
	previous := version
	version = "1.2.3-test"
	defer func() { version = previous }()

	var out bytes.Buffer
	if err := run([]string{"-status"}, &out); err != nil {
		t.Fatalf("run(-status) = %v", err)
	}
	if !strings.Contains(out.String(), "honeycomb-mobile 1.2.3-test (protocol=") {
		t.Fatalf("status = %q, want the injected version", out.String())
	}
}

// TestStatusListsTheFourTabsInBarOrder pins the bottom tab bar the companion
// renders: the order the tab bar shows and an operator expects to read here.
func TestStatusListsTheFourTabsInBarOrder(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"-status"}, &out); err != nil {
		t.Fatalf("run(-status) = %v", err)
	}
	if !strings.Contains(out.String(), "\ntabs: bots hive agent usage\n") {
		t.Fatalf("status = %q, want the four tabs in bar order", out.String())
	}
	if strings.Contains(out.String(), "approvals") {
		t.Fatalf("status = %q, want no approvals tab", out.String())
	}
}

// TestStatusReportsTheValidatedEndpoint covers the endpoint line: the transport
// the policy accepted, and that nothing is configured when no address is given.
func TestStatusReportsTheValidatedEndpoint(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"-status"}, &out); err != nil {
		t.Fatalf("run(-status) = %v", err)
	}
	if !strings.Contains(out.String(), "\nendpoint: not configured\n") {
		t.Fatalf("status = %q, want an unconfigured endpoint", out.String())
	}

	out.Reset()
	if err := run([]string{"-status", "-endpoint", "https://hive.example.ts.net"}, &out); err != nil {
		t.Fatalf("run(-status -endpoint https) = %v", err)
	}
	if !strings.Contains(out.String(), "\nendpoint: https://hive.example.ts.net (tls)\n") {
		t.Fatalf("status = %q, want the tls endpoint", out.String())
	}

	out.Reset()
	if err := run([]string{"-status", "-endpoint", "http://127.0.0.1:7727", "-allow-insecure-loopback"}, &out); err != nil {
		t.Fatalf("run(-status -endpoint loopback) = %v", err)
	}
	if !strings.Contains(out.String(), "\nendpoint: http://127.0.0.1:7727 (loopback-plaintext)\n") {
		t.Fatalf("status = %q, want the loopback endpoint", out.String())
	}

	out.Reset()
	if err := run([]string{"-status", "-endpoint", "http://127.0.0.1:7727"}, &out); err == nil {
		t.Fatal("a loopback endpoint was accepted without -allow-insecure-loopback")
	}
	out.Reset()
	if err := run([]string{"-status", "-endpoint", "http://hive.example.ts.net"}, &out); err == nil {
		t.Fatal("a plaintext public endpoint was accepted")
	}
}

// TestWithoutStatusTheCommandSaysWhereToPair covers the two refusals of the
// command: no endpoint at all, and a request to stream from a command that only
// reports the status.
func TestWithoutStatusTheCommandSaysWhereToPair(t *testing.T) {
	var out bytes.Buffer
	err := run(nil, &out)
	if err == nil || !strings.Contains(err.Error(), "no companion endpoint configured") {
		t.Fatalf("run() = %v, want the missing endpoint refusal", err)
	}
	err = run([]string{"-endpoint", "https://hive.example.ts.net"}, &out)
	if err == nil || !strings.Contains(err.Error(), "honeycomb-companion") {
		t.Fatalf("run(-endpoint) = %v, want the pointer at honeycomb-companion", err)
	}
	if !strings.Contains(err.Error(), "hive.example.ts.net") {
		t.Fatalf("run(-endpoint) = %v, want the endpoint it validated", err)
	}
	if err := run([]string{"extra"}, &out); err == nil {
		t.Fatal("run(extra) accepted a positional argument")
	}
}
