package daemonlink_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// TestCompanionClientMethods pins the remote gateway and pairing client
// wrappers: the method names, the payloads sent and the results decoded.
func TestCompanionClientMethods(t *testing.T) {
	seen := map[string]map[string]any{}
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		params := map[string]any{}
		if len(rpc.Params) > 0 {
			_ = json.Unmarshal(rpc.Params, &params)
		}
		seen[rpc.Method] = params
		switch rpc.Method {
		case daemonlink.MethodRemoteGatewayGet:
			return map[string]any{
				"enabled": true, "address": "127.0.0.1:7727", "listening": true, "listenAddr": "127.0.0.1:7727",
			}
		case daemonlink.MethodRemoteGatewaySet:
			enabled, _ := params["enabled"].(bool)
			address, _ := params["address"].(string)
			if address == "" {
				address = daemonlink.DefaultRemoteGatewayAddress
			}
			return map[string]any{
				"enabled": enabled, "address": address, "listening": enabled, "listenAddr": address,
			}
		case daemonlink.MethodPairingCreate:
			return map[string]any{
				"code": "48213057", "deviceName": params["name"], "expiresAt": "2026-12-19T10:35:00Z",
			}
		case daemonlink.MethodPairingList:
			return map[string]any{"devices": []map[string]any{
				{"id": "device-1", "name": "Work Phone", "createdAt": "2026-12-19T10:00:00Z"},
				{"id": "device-2", "createdAt": "2026-12-19T10:10:00Z", "revoked": true},
			}}
		case daemonlink.MethodPairingRevoke:
			return map[string]any{"ok": true, "deviceId": params["deviceId"]}
		default:
			return &daemonlink.RPCError{Code: daemonlink.CodeMethodNotFound, Message: "method not found"}
		}
	})
	ctx := daemontestContext(t)

	status, err := link.RemoteGatewayGet(ctx)
	if err != nil {
		t.Fatalf("RemoteGatewayGet() error = %v", err)
	}
	if !status.Enabled || !status.Listening || status.ServeAddress() != "127.0.0.1:7727" || status.ManagedByFlag {
		t.Errorf("gateway status = %+v, want an enabled listener on the loopback address", status)
	}

	updated, err := link.RemoteGatewaySet(ctx, daemonlink.RemoteGatewayUpdate{Enabled: true, Address: "127.0.0.1:7728"})
	if err != nil {
		t.Fatalf("RemoteGatewaySet() error = %v", err)
	}
	if updated.ServeAddress() != "127.0.0.1:7728" || !updated.Listening {
		t.Errorf("updated gateway = %+v, want the moved listener", updated)
	}
	if seen[daemonlink.MethodRemoteGatewaySet]["address"] != "127.0.0.1:7728" {
		t.Errorf("gateway set params = %v, want the loopback address", seen[daemonlink.MethodRemoteGatewaySet])
	}
	if enabled, ok := seen[daemonlink.MethodRemoteGatewaySet]["enabled"].(bool); !ok || !enabled {
		t.Errorf("gateway set params = %v, want enabled true", seen[daemonlink.MethodRemoteGatewaySet])
	}

	code, err := link.PairingCreate(ctx, "  Work Phone  ")
	if err != nil {
		t.Fatalf("PairingCreate() error = %v", err)
	}
	if code.Code != "48213057" || code.DeviceName != "Work Phone" {
		t.Errorf("pairing code = %+v, want the minted code and device name", code)
	}
	if got, want := code.ExpiresAt.UTC(), time.Date(2026, 12, 19, 10, 35, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("pairing code expiry = %v, want %v", got, want)
	}
	if seen[daemonlink.MethodPairingCreate]["name"] != "Work Phone" {
		t.Errorf("pairing create params = %v, want the trimmed device name", seen[daemonlink.MethodPairingCreate])
	}

	devices, err := link.PairingList(ctx)
	if err != nil {
		t.Fatalf("PairingList() error = %v", err)
	}
	if len(devices) != 2 || devices[0].Title() != "Work Phone" || !devices[1].Revoked {
		t.Errorf("devices = %+v, want the named device and the revoked one", devices)
	}
	if devices[1].Title() != "device-2" {
		t.Errorf("unnamed device title = %q, want its identifier", devices[1].Title())
	}

	if err := link.PairingRevoke(ctx, " device-1 "); err != nil {
		t.Fatalf("PairingRevoke() error = %v", err)
	}
	if seen[daemonlink.MethodPairingRevoke]["deviceId"] != "device-1" {
		t.Errorf("revoke params = %v, want the trimmed device id", seen[daemonlink.MethodPairingRevoke])
	}
}

// TestRemoteGatewayStatusServeAddress covers the address the listener serves
// on: the bound address wins over the stored one, and the daemon default fills
// in when neither is set.
func TestRemoteGatewayStatusServeAddress(t *testing.T) {
	cases := []struct {
		name   string
		status daemonlink.RemoteGatewayStatus
		want   string
	}{
		{"bound address wins", daemonlink.RemoteGatewayStatus{Address: "127.0.0.1:0", ListenAddr: "127.0.0.1:41234"}, "127.0.0.1:41234"},
		{"stored address", daemonlink.RemoteGatewayStatus{Address: "127.0.0.1:7728"}, "127.0.0.1:7728"},
		{"daemon default", daemonlink.RemoteGatewayStatus{}, daemonlink.DefaultRemoteGatewayAddress},
	}
	for _, tc := range cases {
		if got := tc.status.ServeAddress(); got != tc.want {
			t.Errorf("%s: ServeAddress() = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestPairingCodeUsableAt covers the one-time code lifetime the section shows:
// a minted code is usable until its expiry and never before it was minted.
func TestPairingCodeUsableAt(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 30, 0, 0, time.UTC)
	code := daemonlink.PairingCode{Code: "48213057", ExpiresAt: now.Add(5 * time.Minute)}
	if !code.UsableAt(now) {
		t.Error("a fresh code reads as unusable")
	}
	if code.UsableAt(now.Add(5 * time.Minute)) {
		t.Error("an expired code reads as usable")
	}
	if (daemonlink.PairingCode{ExpiresAt: now.Add(time.Minute)}).UsableAt(now) {
		t.Error("an empty code reads as usable")
	}
}

// TestPairingListAcceptsABareArray checks the list decoding of a daemon that
// answers the devices as a plain array.
func TestPairingListAcceptsABareArray(t *testing.T) {
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		if rpc.Method == daemonlink.MethodPairingList {
			return []map[string]any{{"id": "device-9", "name": "Tablet", "createdAt": "2026-12-19T09:00:00Z"}}
		}
		return &daemonlink.RPCError{Code: daemonlink.CodeMethodNotFound, Message: "method not found"}
	})
	devices, err := link.PairingList(daemontestContext(t))
	if err != nil {
		t.Fatalf("PairingList() error = %v", err)
	}
	if len(devices) != 1 || devices[0].Title() != "Tablet" {
		t.Fatalf("devices = %+v, want the tablet", devices)
	}
}

// TestPairingRevokeReportsAMissingDevice checks that a refused revocation
// surfaces the daemon error instead of reading as a revocation that happened.
func TestPairingRevokeReportsAMissingDevice(t *testing.T) {
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		if rpc.Method == daemonlink.MethodPairingRevoke {
			return &daemonlink.RPCError{Code: -32004, Message: "gateway: device not found"}
		}
		return &daemonlink.RPCError{Code: daemonlink.CodeMethodNotFound, Message: "method not found"}
	})
	err := link.PairingRevoke(daemontestContext(t), "device-gone")
	if err == nil {
		t.Fatal("PairingRevoke() error = nil, want the daemon refusal")
	}
	if !strings.Contains(err.Error(), "device not found") {
		t.Errorf("PairingRevoke() error = %v, want the device-not-found refusal", err)
	}
	if daemonlink.IsMethodNotFound(err) {
		t.Error("a device-not-found refusal reads as a method-not-found answer")
	}
}
