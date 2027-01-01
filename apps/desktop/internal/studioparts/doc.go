// Package studioparts holds the leaf parts of the Studio window: the pure
// functions, types and constants that draw on the standard library and the
// lower packages of the desktop app only.
//
// Nothing here imports the studio package. Studio calls a part without closing
// an import cycle, and a part is tested on its own, so a change to the window
// state cannot break the arithmetic of a part and a change to a part cannot
// pull the whole window into a test.
package studioparts
