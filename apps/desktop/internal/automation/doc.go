// Package automation is the dev-only automation surface of HoneyComb Studio:
// the socket the real-window end-to-end tests drive the running window through,
// and the read-only node dump of the two canvases Studio paints.
//
// Studio links MyGo's automation plugin (github.com/egoist/mygo/plugins/automation)
// from a file built for tests alone, so a release build carries neither the
// plugin nor a socket: the plugin is only there under the e2e build tag (see
// cmd/honeycomb-studio/automation_e2e.go). The plugin listens on the Unix domain
// socket named by EnvVar, which only the user can open: the socket is 0600 in a
// 0700 directory of the app's data directory (SocketPath, PrepareSocketDir), and
// the protocol it answers is MyGo's, so Studio adds no request of its own and no
// screenshot call of its own.
//
// A canvas has no elements for the accessibility tree to read, so the tree of a
// window paints neither the Hex Map nor the Task Board. ReadOnlyNode and Dump are
// what Studio hands a driver instead: the tiles of the hex map and the columns,
// cards and actions of the task board, described as the read-only nodes they are.
// They are the nodes the dev build also puts in the window's element tree, so
// MyGo's own tree request reads them like any other element.
package automation
