package main

import (
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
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

// menuLabel translates one menu item label into the language the app is set
// to. The menu bar is built once, when the window is made.
func menuLabel(desk *studioWindow, key string) string {
	if desk == nil || desk.model == nil {
		return i18n.T(i18n.LocaleEN, key)
	}
	return i18n.T(i18n.Normalize(desk.model.Shell().Locale()), key)
}

// buildViewMenuItems returns the macOS View menu items. Custom zoom items bind
// directly to the Studio model so zoom accelerators keep working even when a
// text input owns keyboard focus (unlike mygo's built-in RoleViewMenu zoom
// roles, which route through SurfaceCommand and are swallowed by text editors).
func buildViewMenuItems(desk *studioWindow) []*mygo.MenuItem {
	return []*mygo.MenuItem{
		{Label: menuLabel(desk, "Zoom In"), Accelerator: "CmdOrCtrl+=", Click: func(*mygo.MenuItem, *mygo.Window) {
			if desk != nil && desk.model != nil {
				desk.model.ZoomIn()
			}
		}},
		{Label: menuLabel(desk, "Zoom Out"), Accelerator: "CmdOrCtrl+-", Click: func(*mygo.MenuItem, *mygo.Window) {
			if desk != nil && desk.model != nil {
				desk.model.ZoomOut()
			}
		}},
		{Label: menuLabel(desk, "Actual Size"), Accelerator: "CmdOrCtrl+0", Click: func(*mygo.MenuItem, *mygo.Window) {
			if desk != nil && desk.model != nil {
				desk.model.ZoomReset()
			}
		}},
		mygo.Separator(),
		{Role: mygo.RoleToggleFullScreen},
	}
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
			{Label: menuLabel(desk, "Settings..."), Accelerator: "CmdOrCtrl+,", Click: func(*mygo.MenuItem, *mygo.Window) {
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
		{Label: menuLabel(desk, "View"), Submenu: buildViewMenuItems(desk)},
		{Role: mygo.RoleWindowMenu},
	}))
}
