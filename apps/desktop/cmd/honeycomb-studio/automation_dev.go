//go:build !e2e

package main

// A build without the e2e tag is the app anyone runs: it links no automation
// plugin, so it opens no socket and answers no request of another process,
// whatever its environment says. The end-to-end tests build the same app again
// with the tag (automation_e2e.go), and only that build carries the plugin.

// automationLinked reports whether this build carries the automation plugin.
const automationLinked = false
