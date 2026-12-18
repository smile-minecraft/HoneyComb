//go:build mygo

package main

import (
	"github.com/egoist/mygo"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/spike"
)

func init() {
	windowProbe = runMyGoWindowProbe
}

// runMyGoWindowProbe opens the native probe window and blocks until it closes.
func runMyGoWindowProbe(report spike.SpikeReport) error {
	mygo.NewWindow(spike.MyGoWindowOptions(spike.DefaultMyGoProbeWindow(), report))
	return mygo.App.Run()
}
