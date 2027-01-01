//go:build !e2e

package studio

import "github.com/egoist/mygo/ui"

// canvasReadOnlyNodes leaves the window's element tree as it is: the read-only
// dump of the two canvases is put in it by a build carrying the e2e tag alone
// (canvas_readonly_e2e.go), so the app anyone runs carries no element per tile
// and per card, and nothing of a driver's window. Model.CanvasNodes is the dump
// itself, in every build.
func (m *Model) canvasReadOnlyNodes(canvas ui.Element) {}
