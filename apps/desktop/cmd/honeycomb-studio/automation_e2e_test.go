//go:build e2e

package main

import "testing"

// TestTheEndToEndBuildCarriesTheAutomation holds the other side of the dev-only
// promise: the window the real-window tests drive is the same app, built again
// with the e2e tag, and that build carries the plugin the tests drive it through.
func TestTheEndToEndBuildCarriesTheAutomation(t *testing.T) {
	if !automationLinked {
		t.Fatal("the build with the e2e tag carried no automation plugin")
	}
}
