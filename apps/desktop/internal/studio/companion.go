package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// tailscaleProbeTimeout bounds the tailscale serve status probe. A machine
// without tailscale answers at once with a missing binary; a slow one must not
// hold the settings panel open.
const tailscaleProbeTimeout = 1500 * time.Millisecond

// tailscaleServeTarget is one https address tailscale serve publishes and the
// loopback address it proxies to, which is empty when the status named none.
type tailscaleServeTarget struct {
	URL    string
	Target string
}

// tailscaleServeProbe reports the addresses the tailscale serve of the machine
// publishes. The window runs probeTailscaleServe; a test injects its own, so no
// test ever runs the tailscale of the machine it runs on.
type tailscaleServeProbe func(ctx context.Context) ([]tailscaleServeTarget, error)

// companionState holds the Mobile Companion section of the Integrations page:
// the remote listener, the pairing code that was minted, the paired devices and
// the Tailscale Serve address of the machine. The list signals use
// NewSignalFunc because == does not compare slices.
type companionState struct {
	gateway *ui.Signal[daemonlink.RemoteGatewayStatus]
	address *ui.Signal[string]
	name    *ui.Signal[string]
	devices *ui.Signal[[]daemonlink.PairedDevice]
	code    *ui.Signal[daemonlink.PairingCode]
	// serve is the https://*.ts.net address that forwards to the loopback port
	// of the listener, or the empty string while the probe found none.
	serve *ui.Signal[string]
	// copied is the text the section last put on the clipboard, so the buttons
	// can confirm what they copied.
	copied *ui.Signal[string]
	// probe reads the Tailscale Serve status of the machine; nil means
	// probeTailscaleServe, and a test injects its own.
	probe tailscaleServeProbe
}

// newCompanionState seeds the Mobile Companion section: the address field is
// empty until the daemon reports the loopback address it serves on.
func newCompanionState() companionState {
	return companionState{
		gateway: ui.NewSignal(daemonlink.RemoteGatewayStatus{}),
		address: ui.NewSignal(""),
		name:    ui.NewSignal(""),
		devices: ui.NewSignalFunc[[]daemonlink.PairedDevice](nil, nil),
		code:    ui.NewSignal(daemonlink.PairingCode{}),
		serve:   ui.NewSignal(""),
		copied:  ui.NewSignal(""),
	}
}

// companionClock is the window clock, which a window that was never mounted
// does not have.
func (m *Model) companionClock() time.Time {
	if m.now == nil {
		return time.Now()
	}
	return m.now()
}

// companionProbe is the Tailscale Serve probe of this window.
func (m *Model) companionProbe() tailscaleServeProbe {
	if m.companion.probe != nil {
		return m.companion.probe
	}
	return probeTailscaleServe
}

// companionLoopbackAddr is the loopback address the remote listener serves on:
// the address the form holds, else the one the daemon reported, else the
// daemon default.
func (m *Model) companionLoopbackAddr() string {
	if addr := strings.TrimSpace(m.companion.address.Peek()); addr != "" {
		return addr
	}
	return m.companion.gateway.Peek().ServeAddress()
}

// refreshCompanion reloads the remote listener and the paired devices from the
// daemon and probes the Tailscale Serve status of the machine. A daemon that
// predates these methods leaves the section at its zero state instead of
// failing the page.
func (m *Model) refreshCompanion(link *daemonlink.Link, ctx context.Context) {
	if status, err := link.RemoteGatewayGet(ctx); err == nil {
		m.companion.gateway.Set(status)
		m.companion.address.Set(status.ServeAddress())
	}
	if devices, err := link.PairingList(ctx); err == nil {
		m.companion.devices.Set(devices)
	}
	// The probe runs the tailscale command of the machine, so it only runs
	// while the Integrations page, which shows what it finds, is open.
	if normalizeSettingsTab(m.settingsTab.Peek()) == settingsTabIntegrations {
		m.refreshTailscaleServe()
	}
}

// refreshTailscaleServe probes the Tailscale Serve status of the machine off
// the main thread and keeps the address that forwards to the loopback port of
// the listener.
func (m *Model) refreshTailscaleServe() {
	probe := m.companionProbe()
	addr := m.companionLoopbackAddr()
	m.async(func() func() {
		targets, err := probe(context.Background())
		return func() {
			if err != nil {
				m.companion.serve.Set("")
				return
			}
			m.companion.serve.Set(matchTailscaleServe(targets, addr))
		}
	})
}

// setRemoteGateway switches the remote listener on or off, keeping the
// loopback address the form holds.
func (m *Model) setRemoteGateway(enabled bool) {
	status := m.companion.gateway.Peek()
	if status.ManagedByFlag {
		m.registry.notice.Set(m.t("This background service serves the remote gateway on the address its -addr flag gives, so it can not be switched while it runs."))
		return
	}
	m.applyRemoteGateway(enabled, m.companionLoopbackAddr())
}

// saveRemoteGatewayAddress moves the remote listener to the loopback address
// the form holds, keeping the switch the way it is.
func (m *Model) saveRemoteGatewayAddress() {
	addr := strings.TrimSpace(m.companion.address.Peek())
	if addr == "" {
		m.registry.notice.Set(m.t("Enter the loopback address the remote gateway should serve on."))
		return
	}
	if !loopbackAddress(addr) {
		m.registry.notice.Set(m.tf("The remote gateway serves a loopback address, such as %s.", daemonlink.DefaultRemoteGatewayAddress))
		return
	}
	m.applyRemoteGateway(m.companion.gateway.Peek().Enabled, addr)
}

// applyRemoteGateway stores one remote listener setting and reports what the
// daemon serves from then on.
func (m *Model) applyRemoteGateway(enabled bool, address string) {
	link := m.registryAvailable()
	if link == nil {
		return
	}
	ctx, cancel := linkContext()
	defer cancel()
	status, err := link.RemoteGatewaySet(ctx, daemonlink.RemoteGatewayUpdate{Enabled: enabled, Address: strings.TrimSpace(address)})
	if err != nil {
		if !m.unsupportedError(err) {
			m.registry.notice.Set(err.Error())
		}
		return
	}
	m.companion.gateway.Set(status)
	m.companion.address.Set(status.ServeAddress())
	m.registry.notice.Set(m.companionGatewayNotice(status))
	m.refreshTailscaleServe()
}

// companionGatewayNotice says in plain words what the remote listener does
// after a change.
func (m *Model) companionGatewayNotice(status daemonlink.RemoteGatewayStatus) string {
	if status.Listening {
		return m.tf("The remote gateway is on and listening on %s.", status.ServeAddress())
	}
	if status.Enabled {
		return m.tf("The remote gateway is on and serves %s as soon as it binds.", status.ServeAddress())
	}
	return m.t("The remote gateway is off.")
}

// createPairingCode mints a one-time pairing code and keeps it for the section
// to show with its expiry.
func (m *Model) createPairingCode() {
	link := m.registryAvailable()
	if link == nil {
		return
	}
	ctx, cancel := linkContext()
	defer cancel()
	code, err := link.PairingCreate(ctx, strings.TrimSpace(m.companion.name.Peek()))
	if err != nil {
		if !m.unsupportedError(err) {
			m.registry.notice.Set(err.Error())
		}
		return
	}
	m.companion.code.Set(code)
	m.registry.notice.Set(m.tf("Pairing code minted. It works once and %s.", pairingCodeExpiry(code, m.companionClock())))
}

// revokePairedDevice revokes one paired device and reloads the list, which
// keeps the device with its revoked flag set.
func (m *Model) revokePairedDevice(device daemonlink.PairedDevice) {
	link := m.registryAvailable()
	if link == nil {
		return
	}
	ctx, cancel := linkContext()
	defer cancel()
	if err := link.PairingRevoke(ctx, device.ID); err != nil {
		if !m.unsupportedError(err) {
			m.registry.notice.Set(err.Error())
		}
		return
	}
	m.registry.notice.Set(m.tf("Revoked %s. It can not reach this computer again.", device.Title()))
	if devices, err := link.PairingList(ctx); err == nil {
		m.companion.devices.Set(devices)
	}
}

// copyCompanionText puts text on the clipboard and says so, keeping what it
// copied so the button it came from can confirm it.
func (m *Model) copyCompanionText(text, notice string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	m.companion.copied.Set(text)
	if m.ctx != nil {
		m.ctx.WriteClipboard(text)
	}
	m.registry.notice.Set(notice)
}

// pairingCodeExpiry names how long a pairing code stays usable, measured by the
// window clock: the minutes and seconds left, or that it is expired.
func pairingCodeExpiry(code daemonlink.PairingCode, now time.Time) string {
	if code.Code == "" {
		return ""
	}
	left := code.ExpiresAt.Sub(now)
	if left <= 0 {
		return "expired"
	}
	seconds := int(left.Round(time.Second).Seconds())
	minutes, rest := seconds/60, seconds%60
	switch {
	case minutes > 0 && rest > 0:
		return fmt.Sprintf("expires in %d min %d s", minutes, rest)
	case minutes > 0:
		return fmt.Sprintf("expires in %d min", minutes)
	default:
		return fmt.Sprintf("expires in %d s", rest)
	}
}

// loopbackAddress reports whether addr is a loopback TCP host:port, the only
// kind of address the daemon serves the remote listener on.
func loopbackAddress(addr string) bool {
	host, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	if number, err := strconv.Atoi(port); err != nil || number < 0 || number > 65535 {
		return false
	}
	return isLoopbackHost(host)
}

// isLoopbackHost reports whether host names this computer.
func isLoopbackHost(host string) bool {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// splitAddr splits the host and the port out of an address that may carry a
// scheme and a path. Either half is empty when the address does not name one.
func splitAddr(raw string) (string, string) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", ""
	}
	if strings.Contains(value, "://") {
		parsed, err := url.Parse(value)
		if err != nil {
			return "", ""
		}
		value = parsed.Host
	}
	host, port, err := net.SplitHostPort(value)
	if err != nil {
		return strings.Trim(value, "[]"), ""
	}
	return host, port
}

// companionServeCommand is the tailscale serve command that publishes the
// remote listener on the tailnet: the https port of the address the listener
// serves on proxies to the loopback address itself.
func companionServeCommand(addr string) string {
	defaultHost, defaultPort := splitAddr(daemonlink.DefaultRemoteGatewayAddress)
	host, port := splitAddr(addr)
	if host == "" || port == "" {
		host, port = defaultHost, defaultPort
	}
	return "tailscale serve --bg --https=" + port + " http://" + net.JoinHostPort(host, port)
}

// probeTailscaleServe runs "tailscale serve status --json" and reads the
// addresses it publishes. A machine without tailscale, or one that serves
// nothing, reports an error or an empty list.
func probeTailscaleServe(ctx context.Context) ([]tailscaleServeTarget, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, tailscaleProbeTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, "tailscale", "serve", "status", "--json").Output()
	if err != nil {
		return nil, err
	}
	return parseTailscaleServe(output), nil
}

// parseTailscaleServe reads the answer of "tailscale serve status --json" into
// the addresses it publishes. The plain text form of the command reads as
// well, with the addresses matched by their port alone.
func parseTailscaleServe(output []byte) []tailscaleServeTarget {
	if targets := parseTailscaleServeJSON(output); len(targets) > 0 {
		return targets
	}
	return parseTailscaleServeText(string(output))
}

// tailscaleServeWeb is the part of the status JSON that names the published
// https hosts and what each of their handlers proxies to.
type tailscaleServeWeb map[string]struct {
	Handlers map[string]struct {
		Proxy string `json:"Proxy"`
	} `json:"Handlers"`
}

// parseTailscaleServeJSON reads the published hosts out of the status JSON.
func parseTailscaleServeJSON(output []byte) []tailscaleServeTarget {
	var status struct {
		Web tailscaleServeWeb `json:"Web"`
	}
	if err := json.Unmarshal(output, &status); err != nil || len(status.Web) == 0 {
		return nil
	}
	hosts := make([]string, 0, len(status.Web))
	for host := range status.Web {
		hosts = append(hosts, host)
	}
	sort.Strings(hosts)
	var targets []tailscaleServeTarget
	for _, host := range hosts {
		address := "https://" + host
		proxies := make([]string, 0, len(status.Web[host].Handlers))
		for _, handler := range status.Web[host].Handlers {
			if proxy := strings.TrimSpace(handler.Proxy); proxy != "" {
				proxies = append(proxies, proxy)
			}
		}
		if len(proxies) == 0 {
			targets = append(targets, tailscaleServeTarget{URL: address})
			continue
		}
		sort.Strings(proxies)
		for _, proxy := range proxies {
			targets = append(targets, tailscaleServeTarget{URL: address, Target: proxy})
		}
	}
	return targets
}

// tailscaleServeTextPattern matches the https://*.ts.net addresses of the plain
// text form of "tailscale serve status".
var tailscaleServeTextPattern = regexp.MustCompile(`https://[A-Za-z0-9][A-Za-z0-9.-]*\.ts\.net(?::[0-9]{1,5})?`)

// parseTailscaleServeText reads the published addresses out of the plain text
// status, which names no proxy target.
func parseTailscaleServeText(text string) []tailscaleServeTarget {
	var targets []tailscaleServeTarget
	seen := make(map[string]bool)
	for _, match := range tailscaleServeTextPattern.FindAllString(text, -1) {
		if seen[match] {
			continue
		}
		seen[match] = true
		targets = append(targets, tailscaleServeTarget{URL: match})
	}
	return targets
}

// matchTailscaleServe reports the https://*.ts.net address that forwards to the
// loopback address the remote listener serves on. An address that names a
// proxy wins over one that matches by port alone, and an address that forwards
// somewhere else is never reported.
func matchTailscaleServe(targets []tailscaleServeTarget, addr string) string {
	_, port := splitAddr(addr)
	if port == "" {
		return ""
	}
	for _, target := range targets {
		if target.Target == "" {
			continue
		}
		host, targetPort := splitAddr(target.Target)
		if targetPort != port || !isLoopbackHost(host) {
			continue
		}
		return target.URL
	}
	for _, target := range targets {
		if target.Target != "" {
			continue
		}
		_, targetPort := splitAddr(target.URL)
		if targetPort == "" {
			targetPort = "443"
		}
		if targetPort != port {
			continue
		}
		return target.URL
	}
	return ""
}
