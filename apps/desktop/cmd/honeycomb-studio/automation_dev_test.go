//go:build !e2e

package main

import "testing"

// TestTheAppAnyoneRunsLinksNoAutomation holds the dev-only promise: a build
// without the e2e tag is the app anyone runs, and it links no automation plugin,
// so it opens no socket for another process to drive the window through, whatever
// its environment says.
func TestTheAppAnyoneRunsLinksNoAutomation(t *testing.T) {
	if automationLinked {
		t.Fatal("a build without the e2e tag carried the automation plugin")
	}
}
