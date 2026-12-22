package main

import (
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studio"
)

// installUpdates adds the update window. It must run before the app does.
// Builds that were not packaged with updates never look for one.
func installUpdates(model *studio.Model) {
	mygo.Use(updater.New(updater.Options{OfferRelaunch: true}))
	model.OnUpdates(studio.UpdateHost{
		Version:              studioVersion(),
		Enabled:              mygo.Updater.Enabled,
		Check:                updater.CheckForUpdates,
		AutomaticChecks:      updater.AutomaticChecks,
		SetAutomaticChecks:   updater.SetAutomaticChecks,
		AutomaticInstalls:    updater.AutomaticDownloads,
		SetAutomaticInstalls: updater.SetAutomaticDownloads,
	})
}

// installMenu sets the menu bar of macOS. The other systems have none: the
// settings hold what its app menu does.
func installMenu(desk *studioWindow) {
	if runtime.GOOS != "darwin" {
		return
	}
	mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Label: "HoneyComb Studio", Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout},
			updater.MenuItem(),
			mygo.Separator(),
			{Label: "Settings...", Accelerator: "CmdOrCtrl+,", Click: func(*mygo.MenuItem, *mygo.Window) {
				desk.show()
				desk.model.OpenSettings()
			}},
			mygo.Separator(),
			{Role: mygo.RoleServices},
			mygo.Separator(),
			{Role: mygo.RoleHide},
			{Role: mygo.RoleHideOthers},
			{Role: mygo.RoleUnhide},
			mygo.Separator(),
			{Role: mygo.RoleQuit},
		}},
		{Role: mygo.RoleFileMenu},
		{Role: mygo.RoleEditMenu},
		{Role: mygo.RoleViewMenu},
		{Role: mygo.RoleWindowMenu},
	}))
}
