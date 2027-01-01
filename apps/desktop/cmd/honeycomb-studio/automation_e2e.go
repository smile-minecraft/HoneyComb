//go:build e2e

package main

// Studio's real-window end-to-end tests drive the window through MyGo's
// automation plugin, which only a build carrying the e2e tag links. The plugin
// is a file of the plugin alone: the app anyone runs, and every release build,
// leaves it out (automation_dev.go), so there is no socket another process could
// reach and nothing of the protocol is compiled in.
//
// The socket is the one the plugin's package reads at its start:
// MYGO_AUTOMATION, which the runner of an end-to-end test sets to
// automation.SocketPath of the app's data directory after keeping that directory
// to the user (automation.PrepareSocketDir). The plugin makes the socket 0600 in
// a 0700 directory, so only the user who runs the app can drive it; a build with
// this tag and no MYGO_AUTOMATION in its environment opens no socket at all.
//
// Studio adds no request of its own to the protocol, and no screenshot call of
// its own: a driver lists the windows, reads the accessibility tree, acts, sends
// input and captures the window with the protocol MyGo's client speaks. What the
// tree leaves out is what the two canvases paint, and that is the read-only node
// dump this build puts in the window's element tree (canvas_readonly_e2e.go).

import (
	_ "github.com/egoist/mygo/plugins/automation"
)

// automationLinked reports whether this build carries the automation plugin. The
// e2e tag is what turns it on; a build without the tag links neither the plugin
// nor its socket.
const automationLinked = true
