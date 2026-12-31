package studio

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// companionGatewayTooltip explains what the remote gateway switch does, and
// that the -addr flag of the daemon owns it while that flag is in use.
func companionGatewayTooltip(managed bool) string {
	if managed {
		return "This background service serves the remote gateway on the address its -addr flag gives, so the switch stays as the flag set it while the daemon runs."
	}
	return "The remote gateway serves paired phones on one loopback address. Switching it on keeps it on across restarts."
}

// companionServeTooltip explains where the Tailscale Serve address comes from.
const companionServeTooltip = "Tailscale Serve publishes the loopback remote gateway on your tailnet as an https address. The address is detected from the tailscale command of this computer."

// mobileCompanionSection renders the Mobile Companion rows of the Integrations
// page: the remote gateway switch and its loopback address, the Tailscale Serve
// address or the command that publishes one, the pairing code and the paired
// devices.
func (m *Model) mobileCompanionSection() {
	status := m.companion.gateway.Get()
	managed := status.ManagedByFlag
	m.tailscaleServeRow()
	m.pairingCodeRow()
	m.pairedDeviceRows()
	m.settingsHeading("Remote gateway")
	ui.Row().Tooltip(m.tDyn(companionGatewayTooltip(managed))).Style(s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Text(m.tDyn("Remote gateway")).Style(
			m.uiText(12, s.FontWeight(s.Medium), s.Grow(1), s.MinWidth(0)), s.TextColor(m.tok("textPrimary")),
		)
		on := func() bool { return m.companion.gateway.Get().Enabled }
		asSwitch(m.textButton("Remote gateway", on, func() {
			m.act(func() error {
				m.setRemoteGateway(!m.companion.gateway.Peek().Enabled)
				return nil
			})
		}), on).Label("Toggle the remote gateway").Disabled(managed).DimDisabled(false)
	})
	if managed {
		m.settingsHint("The remote gateway is set by the -addr flag of the background service, so it can not be switched here while the daemon runs.")
	}
	ui.Column().Style(s.Gap(4)).Children(func() {
		m.integrationRow("State", m.companionGatewayText(status))
		m.integrationRow(m.t("Loopback address"), status.ServeAddress())
	})
	ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
		ui.TextInput(m.companion.address).Placeholder(daemonlink.DefaultRemoteGatewayAddress).
			Tooltip(m.tDyn("The loopback address paired phones reach the daemon on. Only loopback addresses are accepted.")).
			Label("Remote gateway loopback address").Style(s.Grow(1), s.MinWidth(0))
		m.textButton("Save address", never, func() {
			m.act(func() error {
				m.saveRemoteGatewayAddress()
				return nil
			})
		}).Label("Save the remote gateway loopback address").Disabled(managed).DimDisabled(false)
	})

}

// tailscaleServeRow shows the https address tailscale serve publishes for the
// remote gateway, or the command that publishes one when none was detected.
func (m *Model) tailscaleServeRow() {
	serve := strings.TrimSpace(m.companion.serve.Get())
	ui.Row().Tooltip(m.tDyn(companionServeTooltip)).Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text("Tailscale Serve").Style(
			m.uiText(12, s.FontWeight(s.Medium)), s.NoShrink(true), s.TextColor(m.tok("textPrimary")),
		)
		if serve != "" {
			ui.Text(serve).Style(m.monoText(), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textMuted"))).TooltipTruncated()
			m.textButton("Copy address", never, func() {
				m.copyCompanionText(serve, m.tf("Copied the Tailscale Serve address %s.", serve))
			}).Label("Copy the Tailscale Serve address")
			return
		}
		command := companionServeCommand(m.companionLoopbackAddr())
		ui.Text(command).Style(m.monoText(), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textMuted"))).TooltipTruncated()
		m.textButton("Copy command", never, func() {
			m.copyCompanionText(command, m.t("Copied the Tailscale Serve command. Run it in a terminal to publish the remote gateway."))
		}).Label("Copy the Tailscale Serve command")
	})
	if serve == "" {
		m.settingsHint("No Tailscale Serve address forwards to the remote gateway yet. Run the command above once to publish it on your tailnet.")
	}
}

// pairingCodeRow mints a one-time pairing code and shows it with its expiry.
func (m *Model) pairingCodeRow() {
	ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
		ui.TextInput(m.companion.name).Placeholder(m.tDyn("Device name (optional)")).
			Tooltip(m.tDyn("The name the phone is listed under once it pairs. Leave it empty to let the daemon name it.")).
			Label("Device name of the next pairing code").Style(s.Grow(1), s.MinWidth(0))
		m.textButton("Create pairing code", never, func() {
			m.act(func() error {
				m.createPairingCode()
				return nil
			})
		}).Label("Create a pairing code")
	})
	code := m.companion.code.Get()
	if code.Code == "" {
		m.settingsHint("No pairing code has been minted yet. A code works once and expires quickly.")
		return
	}
	ui.Column().Style(s.Gap(4)).Children(func() {
		m.integrationRow(m.t("Pairing code"), code.Code)
		m.integrationRow(m.t("Expires"), m.pairingCodeExpiry(code, m.companionClock()))
		if code.DeviceName != "" {
			m.integrationRow(m.t("Device name"), code.DeviceName)
		}
	})
	m.textButton("Copy pairing code", never, func() {
		m.copyCompanionText(code.Code, m.tf("Copied the pairing code. It works once and %s.", m.pairingCodeExpiry(code, m.companionClock())))
	}).Label("Copy the pairing code")
}

// pairedDeviceRows lists the paired devices with the switch that revokes one.
func (m *Model) pairedDeviceRows() {
	devices := m.companion.devices.Get()
	if len(devices) == 0 {
		m.settingsHint("No phone has been paired yet.")
		return
	}
	ui.Text(m.tDyn("Paired devices")).Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
	for _, entry := range devices {
		device := entry
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(m.companionDeviceText(device)).Style(
				m.metaText(), s.Grow(1), s.MinWidth(0), s.SingleLine(false), s.TextColor(m.tok("textMuted")),
			)
			if device.Revoked {
				return
			}
			m.textButton("Revoke", never, func() {
				m.act(func() error {
					m.revokePairedDevice(device)
					return nil
				})
			}).Label("Revoke " + device.Title())
		})
	}
}

// companionGatewayText names the state of the remote gateway in plain words.
func (m *Model) companionGatewayText(status daemonlink.RemoteGatewayStatus) string {
	switch {
	case status.Listening:
		return m.tf("Listening on %s", status.ServeAddress())
	case status.Enabled:
		return m.t("On, not listening")
	default:
		return m.t("Off")
	}
}

// companionDeviceText renders one paired device with the day it was paired and
// whether it was revoked.
func (m *Model) companionDeviceText(device daemonlink.PairedDevice) string {
	parts := []string{device.Title()}
	if !device.CreatedAt.IsZero() {
		parts = append(parts, m.tf("paired %s", device.CreatedAt.UTC().Format("2006-01-02")))
	}
	if device.Revoked {
		parts = append(parts, m.t("revoked"))
	}
	return strings.Join(parts, "  -  ")
}
