package main

import (
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studio"
)

// menuTranslator translates the native menu labels into the language the Studio
// window shows. A window without a model keeps the English labels.
func menuTranslator(desk *studioWindow) func(string) string {
	locale := i18n.LocaleEN
	if desk != nil && desk.model != nil {
		locale = i18n.Normalize(desk.model.Shell().Settings().Locale())
	}
	return func(text string) string { return i18n.T(locale, text) }
}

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

// buildViewMenuItems returns the macOS View menu items. Custom zoom items bind
// directly to the Studio model so zoom accelerators keep working even when a
// text input owns keyboard focus (unlike mygo's built-in RoleViewMenu zoom
// roles, which route through SurfaceCommand and are swallowed by text editors).
func buildViewMenuItems(desk *studioWindow) []*mygo.MenuItem {
	tr := menuTranslator(desk)
	return []*mygo.MenuItem{
		{Label: tr("Zoom In"), Accelerator: "CmdOrCtrl+=", Click: func(*mygo.MenuItem, *mygo.Window) {
			if desk != nil && desk.model != nil {
				desk.model.ZoomIn()
			}
		}},
		{Label: tr("Zoom Out"), Accelerator: "CmdOrCtrl+-", Click: func(*mygo.MenuItem, *mygo.Window) {
			if desk != nil && desk.model != nil {
				desk.model.ZoomOut()
			}
		}},
		{Label: tr("Actual Size"), Accelerator: "CmdOrCtrl+0", Click: func(*mygo.MenuItem, *mygo.Window) {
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
	tr := menuTranslator(desk)
	mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Label: "HoneyComb Studio", Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout},
			updater.MenuItem(),
			mygo.Separator(),
			{Label: tr("Settings..."), Accelerator: "CmdOrCtrl+,", Click: func(*mygo.MenuItem, *mygo.Window) {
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
		{Label: tr("View"), Submenu: buildViewMenuItems(desk)},
		{Role: mygo.RoleWindowMenu},
	}))
}
