package studio

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// companionFake is a honeycombd stand-in for the Mobile Companion section: it
// answers the registry methods the Integrations page asks for as well as the
// remote gateway and pairing methods, and records every call it took.
type companionFake struct {
	mu      sync.Mutex
	status  daemonlink.RemoteGatewayStatus
	devices []daemonlink.PairedDevice
	code    daemonlink.PairingCode
	calls   []companionCall
	server  *httptest.Server
	link    *daemonlink.Link
}

// companionCall is one JSON-RPC call the fake took and the params it carried.
type companionCall struct {
	Method string
	Params map[string]any
}

// newCompanionFake starts a fake honeycombd whose remote gateway is off and
// whose device list is empty, and dials it.
func newCompanionFake(t *testing.T) *companionFake {
	t.Helper()
	fake := &companionFake{
		status: daemonlink.RemoteGatewayStatus{
			Enabled: false, Address: daemonlink.DefaultRemoteGatewayAddress,
		},
		code: daemonlink.PairingCode{
			Code: "48213057", DeviceName: "Work Phone", ExpiresAt: fixedNow().Add(5 * time.Minute),
		},
	}
	fake.server = httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	t.Cleanup(fake.server.Close)
	parsed, err := url.Parse(fake.server.URL)
	if err != nil {
		t.Fatalf("parse %s: %v", fake.server.URL, err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatalf("fake port: %v", err)
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: net.ParseIP("127.0.0.1").String(), Port: port}, 5*time.Second)
	if err != nil {
		t.Fatalf("Dial fake: %v", err)
	}
	t.Cleanup(func() { _ = link.Close() })
	fake.link = link
	return fake
}

// serveHTTP answers one JSON-RPC request of the fake daemon.
func (f *companionFake) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/rpc" {
		http.NotFound(w, r)
		return
	}
	var request struct {
		ID     json.RawMessage
		Method string
		Params map[string]any
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	result, rpcErr := f.answer(request.Method, request.Params)
	w.Header().Set("Content-Type", "application/json")
	if rpcErr != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0", "id": request.ID,
			"error": map[string]any{"code": -32000, "message": rpcErr.Error()},
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
}

// answer is the method table of the fake daemon.
func (f *companionFake) answer(method string, params map[string]any) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, companionCall{Method: method, Params: params})
	switch method {
	case "credentials.status":
		return map[string]any{"backend": "keychain", "available": true}, nil
	case "subscriptions.list":
		return map[string]any{"plans": []any{}}, nil
	case "subscriptions.models":
		return map[string]any{"models": []any{}}, nil
	case "workbee.model.get":
		return map[string]any{"model": ""}, nil
	case "acp.list":
		return map[string]any{"agents": []any{}}, nil
	case "plugins.magpie.status", "plugins.magpie.quotas":
		return map[string]any{}, nil
	case daemonlink.MethodRemoteGatewayGet:
		return f.status, nil
	case daemonlink.MethodRemoteGatewaySet:
		enabled, _ := params["enabled"].(bool)
		address, _ := params["address"].(string)
		if strings.TrimSpace(address) == "" {
			address = daemonlink.DefaultRemoteGatewayAddress
		}
		f.status.Enabled, f.status.Address = enabled, address
		f.status.Listening = enabled
		if enabled {
			f.status.ListenAddr = address
		} else {
			f.status.ListenAddr = ""
		}
		return f.status, nil
	case daemonlink.MethodPairingCreate:
		name, _ := params["name"].(string)
		code := f.code
		if strings.TrimSpace(name) != "" {
			code.DeviceName = strings.TrimSpace(name)
		}
		return code, nil
	case daemonlink.MethodPairingList:
		return map[string]any{"devices": f.devices}, nil
	case daemonlink.MethodPairingRevoke:
		id, _ := params["deviceId"].(string)
		for i := range f.devices {
			if f.devices[i].ID == id {
				f.devices[i].Revoked = true
			}
		}
		return map[string]any{"ok": true, "deviceId": id}, nil
	default:
		return nil, errors.New("method not found")
	}
}

// took reports whether the fake took method, and the params of the last call.
func (f *companionFake) took(method string) (int, map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	count, last := 0, map[string]any(nil)
	for _, call := range f.calls {
		if call.Method == method {
			count++
			last = call.Params
		}
	}
	return count, last
}

// setDevices seeds the paired devices the fake lists.
func (f *companionFake) setDevices(devices ...daemonlink.PairedDevice) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.devices = devices
}

// companionWindow mounts a Studio window on the fake daemon with a Tailscale
// probe that finds nothing, so no test ever runs the tailscale of the machine
// it runs on.
func companionWindow(t *testing.T, fake *companionFake) (*Model, *ui.Tester) {
	t.Helper()
	model, tt := newTestWindow(t)
	model.mode = ModeLive
	model.live.link = fake.link
	model.companion.probe = func(context.Context) ([]tailscaleServeTarget, error) { return nil, nil }
	return model, tt
}

// openCompanionSettings opens Settings on the Integrations page, which is what
// loads the Mobile Companion section.
func openCompanionSettings(t *testing.T, tt *ui.Tester) {
	t.Helper()
	press(t, tt, "Settings")
	press(t, tt, "Open the Integrations settings page")
}

// TestMobileCompanionSectionRendersInTheIntegrationsPage proves the section is
// on the Integrations page and that the switch turns the remote listener on.
func TestMobileCompanionSectionRendersInTheIntegrationsPage(t *testing.T) {
	fake := newCompanionFake(t)
	model, tt := companionWindow(t, fake)
	openCompanionSettings(t, tt)
	if !hasUpperText(tt.Texts(), "MOBILE COMPANION") {
		t.Fatalf("the Integrations page has no Mobile Companion heading: %q", tt.Texts())
	}
	reveal(t, tt, "Settings body", "Toggle the remote gateway")
	if got := model.companion.gateway.Peek(); got.Enabled || got.Listening {
		t.Fatalf("gateway = %+v, want the fake daemon listener off", got)
	}
	if theSwitch(t, tt, "Toggle the remote gateway").Checked {
		t.Error("the remote gateway switch reads on while the listener is off")
	}

	press(t, tt, "Toggle the remote gateway")
	status := model.companion.gateway.Peek()
	if !status.Enabled || !status.Listening || status.ServeAddress() != daemonlink.DefaultRemoteGatewayAddress {
		t.Fatalf("gateway = %+v, want the listener on the loopback address", status)
	}
	if !theSwitch(t, tt, "Toggle the remote gateway").Checked {
		t.Error("the remote gateway switch reads off after it was turned on")
	}
	if got := model.registry.notice.Peek(); !strings.Contains(got, "listening on 127.0.0.1:7727") {
		t.Errorf("notice = %q, want it to name the listening address", got)
	}
	count, params := fake.took(daemonlink.MethodRemoteGatewaySet)
	if count != 1 {
		t.Fatalf("remoteGateway.set calls = %d, want one", count)
	}
	if enabled, ok := params["enabled"].(bool); !ok || !enabled {
		t.Errorf("remoteGateway.set params = %v, want enabled true", params)
	}

	press(t, tt, "Toggle the remote gateway")
	if got := model.companion.gateway.Peek(); got.Enabled || got.Listening {
		t.Errorf("gateway = %+v, want the listener off again", got)
	}
	if got := model.registry.notice.Peek(); got != "The remote gateway is off." {
		t.Errorf("notice = %q, want the off confirmation", got)
	}
}

// TestRemoteGatewayLoopbackAddressIsSaved proves the address field stores a
// loopback address and refuses anything the network could reach.
func TestRemoteGatewayLoopbackAddressIsSaved(t *testing.T) {
	fake := newCompanionFake(t)
	model, _ := companionWindow(t, fake)
	model.refreshCompanion(fake.link, context.Background())
	if got := model.companion.address.Peek(); got != daemonlink.DefaultRemoteGatewayAddress {
		t.Fatalf("address field = %q, want the daemon default", got)
	}

	model.companion.address.Set("0.0.0.0:7727")
	model.saveRemoteGatewayAddress()
	if got := model.registry.notice.Peek(); !strings.Contains(got, "loopback address") {
		t.Errorf("notice = %q, want the loopback address refusal", got)
	}
	if count, _ := fake.took(daemonlink.MethodRemoteGatewaySet); count != 0 {
		t.Errorf("remoteGateway.set calls = %d, want none for a non-loopback address", count)
	}

	model.companion.address.Set("127.0.0.1:7730")
	model.saveRemoteGatewayAddress()
	if got := model.companion.gateway.Peek().ServeAddress(); got != "127.0.0.1:7730" {
		t.Errorf("served address = %q, want the saved loopback address", got)
	}
	count, params := fake.took(daemonlink.MethodRemoteGatewaySet)
	if count != 1 || params["address"] != "127.0.0.1:7730" {
		t.Errorf("remoteGateway.set calls = %d params = %v, want the loopback address sent", count, params)
	}
}

// TestRemoteGatewayStaysWithTheAddrFlag proves a daemon whose listener comes
// from the -addr flag keeps its switch and its address field shut.
func TestRemoteGatewayStaysWithTheAddrFlag(t *testing.T) {
	fake := newCompanionFake(t)
	fake.status = daemonlink.RemoteGatewayStatus{
		Enabled: true, Address: "127.0.0.1:7731", Listening: true, ListenAddr: "127.0.0.1:7731", ManagedByFlag: true,
	}
	model, tt := companionWindow(t, fake)
	openCompanionSettings(t, tt)
	reveal(t, tt, "Settings body", "Toggle the remote gateway")
	if !theSwitch(t, tt, "Toggle the remote gateway").Disabled {
		t.Error("the remote gateway switch is live while the -addr flag owns the listener")
	}
	if !tt.HasText("the -addr flag of the background service") {
		t.Errorf("the section does not explain the flag: %q", tt.Texts())
	}

	model.setRemoteGateway(false)
	if got := model.registry.notice.Peek(); !strings.Contains(got, "-addr flag") {
		t.Errorf("notice = %q, want the flag explanation", got)
	}
	if count, _ := fake.took(daemonlink.MethodRemoteGatewaySet); count != 0 {
		t.Errorf("remoteGateway.set calls = %d, want none while the flag owns the listener", count)
	}
	if !model.companion.gateway.Peek().Enabled {
		t.Error("the gateway reads off though the flag owns it")
	}
}

// TestPairingCodeIsMintedAndCopied proves one click mints a code with its
// expiry and the copy button puts that code on the clipboard.
func TestPairingCodeIsMintedAndCopied(t *testing.T) {
	fake := newCompanionFake(t)
	model, tt := companionWindow(t, fake)
	openCompanionSettings(t, tt)
	reveal(t, tt, "Settings body", "Create a pairing code")
	if !tt.HasText("No pairing code has been minted yet.") {
		t.Errorf("the section has no empty pairing state: %q", tt.Texts())
	}

	press(t, tt, "Create a pairing code")
	code := model.companion.code.Peek()
	if code.Code != "48213057" {
		t.Fatalf("pairing code = %+v, want the minted code", code)
	}
	if got, want := model.pairingCodeExpiry(code, fixedNow()), "expires in 5 min"; got != want {
		t.Errorf("expiry = %q, want %q", got, want)
	}
	if got := model.registry.notice.Peek(); !strings.Contains(got, "expires in 5 min") {
		t.Errorf("notice = %q, want the code lifetime", got)
	}
	if !tt.HasText("48213057") || !tt.HasText("expires in 5 min") {
		t.Errorf("the section does not show the code and its expiry: %q", tt.Texts())
	}

	reveal(t, tt, "Settings body", "Copy the pairing code")
	press(t, tt, "Copy the pairing code")
	if got := model.companion.copied.Peek(); got != "48213057" {
		t.Errorf("copied text = %q, want the pairing code", got)
	}
}

// TestPairedDeviceIsRevoked proves the device list revokes one device and that
// the revoked device stays listed as revoked.
func TestPairedDeviceIsRevoked(t *testing.T) {
	fake := newCompanionFake(t)
	fake.setDevices(
		daemonlink.PairedDevice{ID: "device-1", Name: "Work Phone", CreatedAt: fixedNow()},
		daemonlink.PairedDevice{ID: "device-2", Name: "Old Tablet", CreatedAt: fixedNow(), Revoked: true},
	)
	model, tt := companionWindow(t, fake)
	openCompanionSettings(t, tt)
	reveal(t, tt, "Settings body", "Revoke Work Phone")
	if !tt.HasText("paired 2026-12-19") {
		t.Errorf("the device row does not name the day it was paired: %q", tt.Texts())
	}
	if _, ok := tt.Find("Revoke Old Tablet"); ok {
		t.Error("a revoked device still offers a revoke button")
	}

	press(t, tt, "Revoke Work Phone")
	count, params := fake.took(daemonlink.MethodPairingRevoke)
	if count != 1 || params["deviceId"] != "device-1" {
		t.Fatalf("pairing.revoke calls = %d params = %v, want device-1", count, params)
	}
	if got := model.registry.notice.Peek(); !strings.Contains(got, "Revoked Work Phone") {
		t.Errorf("notice = %q, want the revocation confirmation", got)
	}
	devices := model.companion.devices.Get()
	if len(devices) != 2 || !devices[0].Revoked {
		t.Fatalf("devices = %+v, want the work phone revoked", devices)
	}
	if _, ok := tt.Find("Revoke Work Phone"); ok {
		t.Error("the revoked device still offers a revoke button")
	}
}

// TestTailscaleServeAddressIsShownWhenDetected proves a published address that
// forwards to the remote gateway is shown and copied instead of the command.
func TestTailscaleServeAddressIsShownWhenDetected(t *testing.T) {
	const serveURL = "https://honeycomb.tailnet.ts.net:7727"
	fake := newCompanionFake(t)
	model, tt := companionWindow(t, fake)
	model.companion.probe = func(context.Context) ([]tailscaleServeTarget, error) {
		return []tailscaleServeTarget{{URL: serveURL, Target: "http://127.0.0.1:7727"}}, nil
	}
	openCompanionSettings(t, tt)
	waitUntil(t, tt, 5*time.Second, func() bool { return model.companion.serve.Peek() == serveURL }, "the detected serve address shows")
	if got := model.companion.serve.Peek(); got != serveURL {
		t.Fatalf("serve address = %q, want %q", got, serveURL)
	}
	reveal(t, tt, "Settings body", "Copy the Tailscale Serve address")
	if !tt.HasText(serveURL) {
		t.Errorf("the section does not show the serve address: %q", tt.Texts())
	}
	if _, ok := tt.Find("Copy the Tailscale Serve command"); ok {
		t.Error("the section offers the serve command though the address is published")
	}
	press(t, tt, "Copy the Tailscale Serve address")
	if got := model.companion.copied.Peek(); got != serveURL {
		t.Errorf("copied text = %q, want the serve address", got)
	}
}

// TestTailscaleServeCommandIsShownWhenNotDetected proves the section offers the
// command for the port of the remote gateway when nothing is published for it.
func TestTailscaleServeCommandIsShownWhenNotDetected(t *testing.T) {
	const want = "tailscale serve --bg --https=7727 http://127.0.0.1:7727"
	fake := newCompanionFake(t)
	model, tt := companionWindow(t, fake)
	// The machine publishes a serve for another port: it is not this gateway.
	model.companion.probe = func(context.Context) ([]tailscaleServeTarget, error) {
		return []tailscaleServeTarget{{URL: "https://honeycomb.tailnet.ts.net:8443", Target: "http://127.0.0.1:8443"}}, nil
	}
	openCompanionSettings(t, tt)
	if got := model.companion.serve.Peek(); got != "" {
		t.Fatalf("serve address = %q, want none for another port", got)
	}
	reveal(t, tt, "Settings body", "Copy the Tailscale Serve command")
	if !tt.HasText(want) {
		t.Errorf("the section does not show %q: %q", want, tt.Texts())
	}
	press(t, tt, "Copy the Tailscale Serve command")
	if got := model.companion.copied.Peek(); got != want {
		t.Errorf("copied text = %q, want %q", got, want)
	}
}

// TestTailscaleProbeFailureLeavesTheCommand proves a machine without tailscale
// reports no address instead of failing the section.
func TestTailscaleProbeFailureLeavesTheCommand(t *testing.T) {
	fake := newCompanionFake(t)
	model, tt := companionWindow(t, fake)
	model.companion.probe = func(context.Context) ([]tailscaleServeTarget, error) {
		return nil, errors.New("exec: \"tailscale\": executable file not found in $PATH")
	}
	model.companion.serve.Set("https://stale.tailnet.ts.net:7727")
	openCompanionSettings(t, tt)
	waitUntil(t, tt, 5*time.Second, func() bool { return model.companion.serve.Peek() == "" }, "the failed probe clears the serve address")
	if got := model.companion.serve.Peek(); got != "" {
		t.Errorf("serve address = %q, want it cleared when the probe fails", got)
	}
	reveal(t, tt, "Settings body", "Copy the Tailscale Serve command")
	if !tt.HasText(companionServeCommand(daemonlink.DefaultRemoteGatewayAddress)) {
		t.Errorf("the section does not fall back to the serve command: %q", tt.Texts())
	}
}

// TestParseTailscaleServeReadsTheStatusJSON covers the status answer of the
// tailscale command: the published host, the proxy target and the text form.
func TestParseTailscaleServeReadsTheStatusJSON(t *testing.T) {
	status := []byte(`{"TCP":{"7727":{"HTTPS":true}},"Web":{"honeycomb.tailnet.ts.net:7727":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:7727"}}}}}`)
	targets := parseTailscaleServe(status)
	if len(targets) != 1 || targets[0].URL != "https://honeycomb.tailnet.ts.net:7727" || targets[0].Target != "http://127.0.0.1:7727" {
		t.Fatalf("targets = %+v, want the published host and its proxy", targets)
	}
	if got := matchTailscaleServe(targets, "127.0.0.1:7727"); got != "https://honeycomb.tailnet.ts.net:7727" {
		t.Errorf("matched address = %q, want the published host", got)
	}
	if got := matchTailscaleServe(targets, "127.0.0.1:9999"); got != "" {
		t.Errorf("matched address = %q, want none for another port", got)
	}

	text := []byte("https://honeycomb.tailnet.ts.net (tailnet only)\n|-- / proxy http://127.0.0.1:7727\n")
	fromText := parseTailscaleServe(text)
	if len(fromText) != 1 || fromText[0].URL != "https://honeycomb.tailnet.ts.net" {
		t.Fatalf("text targets = %+v, want the published host", fromText)
	}
	if got := matchTailscaleServe(fromText, "127.0.0.1:7727"); got != "" {
		t.Errorf("text match = %q, want none for a host serving 443", got)
	}
	if got := matchTailscaleServe([]tailscaleServeTarget{{URL: "https://honeycomb.tailnet.ts.net:7727"}}, "127.0.0.1:7727"); got != "https://honeycomb.tailnet.ts.net:7727" {
		t.Errorf("port match = %q, want the host serving the gateway port", got)
	}
}

// TestCompanionServeCommandUsesTheGatewayPort proves the command publishes the
// port of the loopback address it proxies to.
func TestCompanionServeCommandUsesTheGatewayPort(t *testing.T) {
	cases := []struct {
		addr string
		want string
	}{
		{"127.0.0.1:7727", "tailscale serve --bg --https=7727 http://127.0.0.1:7727"},
		{"127.0.0.1:7730", "tailscale serve --bg --https=7730 http://127.0.0.1:7730"},
		{"", "tailscale serve --bg --https=7727 http://127.0.0.1:7727"},
	}
	for _, tc := range cases {
		if got := companionServeCommand(tc.addr); got != tc.want {
			t.Errorf("companionServeCommand(%q) = %q, want %q", tc.addr, got, tc.want)
		}
	}
}

// TestLoopbackAddressHoldsTheListenerToThisComputer covers the address check
// the section makes before it sends an address to the daemon.
func TestLoopbackAddressHoldsTheListenerToThisComputer(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1:7727":   true,
		"localhost:7727":   true,
		"[::1]:7727":       true,
		"0.0.0.0:7727":     false,
		"192.168.1.5:7727": false,
		"127.0.0.1":        false,
		"127.0.0.1:http":   false,
		"":                 false,
	}
	for addr, want := range cases {
		if got := loopbackAddress(addr); got != want {
			t.Errorf("loopbackAddress(%q) = %v, want %v", addr, got, want)
		}
	}
}

// TestTailscaleProbeWaitsForTheIntegrationsPage proves the probe runs the
// tailscale command of the machine only while the page that shows its answer is
// open, so a window that never opens Settings never runs it.
func TestTailscaleProbeWaitsForTheIntegrationsPage(t *testing.T) {
	const serveURL = "https://honeycomb.tailnet.ts.net:7727"
	fake := newCompanionFake(t)
	model, tt := companionWindow(t, fake)
	var probes atomic.Int32
	model.companion.probe = func(context.Context) ([]tailscaleServeTarget, error) {
		probes.Add(1)
		return []tailscaleServeTarget{{URL: serveURL, Target: "http://127.0.0.1:7727"}}, nil
	}
	model.refreshRegistry()
	if got := probes.Load(); got != 0 {
		t.Fatalf("probes = %d, want none while the Integrations page is closed", got)
	}
	if got := model.companion.serve.Peek(); got != "" {
		t.Errorf("serve address = %q, want none before the page opened", got)
	}
	if got := model.companion.gateway.Peek(); got.ServeAddress() != daemonlink.DefaultRemoteGatewayAddress {
		t.Errorf("gateway address = %q, want the listener read even while the page is closed", got.ServeAddress())
	}

	model.settingsTab.Set(settingsTabIntegrations)
	model.refreshRegistry()
	waitUntil(t, tt, 5*time.Second, func() bool { return model.companion.serve.Peek() == serveURL }, "the probe publishes the serve address")
	if got := probes.Load(); got != 1 {
		t.Fatalf("probes = %d, want one for the opened Integrations page", got)
	}
}

// TestCompanionSectionReportsAMissingDaemon proves the section stays readable
// without a background service: the switch explains why it can not reach one.
func TestCompanionSectionReportsAMissingDaemon(t *testing.T) {
	model, tt := newTestWindow(t)
	press(t, tt, "Settings")
	press(t, tt, "Open the Integrations settings page")
	reveal(t, tt, "Settings body", "Toggle the remote gateway")
	press(t, tt, "Toggle the remote gateway")
	if got := model.registry.notice.Peek(); !strings.Contains(got, "Background service is not connected") {
		t.Fatalf("notice = %q, want the not connected explanation", got)
	}
	if got := model.companion.gateway.Peek(); got.Enabled || got.Listening {
		t.Errorf("gateway = %+v, want it off while no daemon answers", got)
	}
}
