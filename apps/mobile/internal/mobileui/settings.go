package mobileui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
)

// Copy of the settings sheet.
const (
	SettingsTitle             = "Settings"
	SettingsDoneLabel         = "Done"
	SettingsCloseLabel        = "Close settings"
	SettingsKillSwitchHeading = "Kill switch"
	SettingsPairingHeading    = "Pairing"
	SettingsPairingHelp       = "Pair this device with your computer to connect to a broker."
)

// OpenSettings opens the settings sheet.
func (m *Model) OpenSettings() {
	m.settingsOpen.Set(true)
}

// settingsSheet holds the operator's settings: the kill switch, the accent
// colour and the pairing entry. The Usage tab keeps only the quota meters.
func (m *Model) settingsSheet() {
	mobile.Sheet(m.settingsOpen, mobile.SheetOptions{Detents: []float32{0.85}, Label: SettingsTitle}, func() {
		ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Justify(s.Center)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MaxWidth(pairFormMaxWidth), s.MinHeight(0)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(8, 16, 4, 16), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(SettingsTitle).Style(s.FontSize(20), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0))
					m.textButton(SettingsDoneLabel, func() { m.settingsOpen.Set(false) }).Label(SettingsCloseLabel)
				})
				ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, 20, 0)).Children(func() {
						ui.Dynamic(func() {
							m.rev.Get()
							if m.killState() == app.KillSwitchIdle {
								m.sectionLabel(SettingsKillSwitchHeading)
								m.killSwitch(app.KillSwitchIdle)
							}
						})
						m.accentPicker()
						if m.opts.Connect != nil {
							m.sectionLabel(SettingsPairingHeading)
							ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 8, 16)).Children(func() {
								ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(10), m.mobileJellySurface()).Children(func() {
									ui.Text(SettingsPairingHelp).Style(s.FontSize(12), s.LineHeight(1.4), s.TextColor(m.tok(app.TokenTextSecondary)))
									ui.Row().Role(ui.RoleButton).Label("Pair with broker").Style(
										s.MinHeight(44), s.Padding(0, 18), s.Radius(mobileCornerControl), s.NoShrink(true),
										s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), mobileJellyTap(),
										s.Background(m.tok(app.TokenBgElevated)),
										s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
									).OnClick(func() {
										m.settingsOpen.Set(false)
										m.OpenPairing()
									}).Children(func() {
										ui.Text("Pair with broker").Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(m.tok(app.TokenTextPrimary)))
									})
								})
							})
						}
					})
				})
			})
		})
	})
}
