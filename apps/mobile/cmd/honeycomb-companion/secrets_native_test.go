//go:build !js

package main

import "testing"

// TestNativeCompanionKeepsThePlatformSecretStore proves the build-tag split of
// the companion keeps a native app on the platform secure store and leaves the
// pairing address to the operator: only a browser companion, which was served
// by the daemon it talks to, prefills an address and keeps its credential in
// the storage of the page.
func TestNativeCompanionKeepsThePlatformSecretStore(t *testing.T) {
	if _, ok := defaultSecretStore().(mygoSecretStore); !ok {
		t.Fatalf("defaultSecretStore() = %T, want the platform secure store", defaultSecretStore())
	}
	if got := defaultEndpoint(); got != "" {
		t.Fatalf("defaultEndpoint() = %q, want no prefilled address", got)
	}
}
