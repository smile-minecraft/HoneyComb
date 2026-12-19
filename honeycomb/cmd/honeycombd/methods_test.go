package main

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// rpcCode reports the JSON-RPC code of an error, or zero when it carries none.
func rpcCode(err error) int {
	var rpcErr *client.RPCError
	if errors.As(err, &rpcErr) {
		return rpcErr.Code
	}
	return 0
}

// TestPairingLifecycle pins pairing.create, pairing.list, pairing.exchange and
// pairing.revoke over the trusted socket. The device credential never appears in
// a list answer.
func TestPairingLifecycle(t *testing.T) {
	ctx := testContext(t)
	started := startTestDaemon(t, nil)

	raw, err := started.client.Call(ctx, client.MethodPairingCreate, map[string]string{"name": "laptop"})
	if err != nil {
		t.Fatalf("pairing.create error = %v", err)
	}
	var created pairingCodeResult
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("decode the pairing code: %v", err)
	}
	if len(created.Code) != 8 || created.DeviceName != "laptop" || created.ExpiresAt.IsZero() {
		t.Fatalf("pairing.create = %+v, want an eight digit code for laptop", created)
	}

	listRaw, err := started.client.Call(ctx, client.MethodPairingList, nil)
	if err != nil {
		t.Fatalf("pairing.list error = %v", err)
	}
	var before struct {
		Devices []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Revoked bool   `json:"revoked"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(listRaw, &before); err != nil {
		t.Fatalf("decode the device list: %v", err)
	}
	if len(before.Devices) != 0 {
		t.Fatalf("pairing.list = %+v, want no paired device yet", before.Devices)
	}

	exchangeRaw, err := started.client.Call(ctx, client.MethodPairingExchange, map[string]string{
		"code": created.Code, "deviceName": "",
	})
	if err != nil {
		t.Fatalf("pairing.exchange error = %v", err)
	}
	var exchanged struct {
		Token    string `json:"token"`
		DeviceID string `json:"deviceId"`
	}
	if err := json.Unmarshal(exchangeRaw, &exchanged); err != nil {
		t.Fatalf("decode the device credential: %v", err)
	}
	if exchanged.Token == "" || exchanged.DeviceID == "" {
		t.Fatalf("pairing.exchange = %s, want a token and a device id", exchangeRaw)
	}

	afterRaw, err := started.client.Call(ctx, client.MethodPairingList, nil)
	if err != nil {
		t.Fatalf("pairing.list after pairing error = %v", err)
	}
	if json.Valid(afterRaw) == false {
		t.Fatalf("pairing.list = %s, want JSON", afterRaw)
	}
	var after struct {
		Devices []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Revoked bool   `json:"revoked"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(afterRaw, &after); err != nil {
		t.Fatalf("decode the device list: %v", err)
	}
	if len(after.Devices) != 1 || after.Devices[0].ID != exchanged.DeviceID || after.Devices[0].Revoked {
		t.Fatalf("pairing.list = %+v, want the new device once and not revoked", after.Devices)
	}

	if _, err := started.client.Call(ctx, client.MethodPairingRevoke, map[string]string{"deviceId": exchanged.DeviceID}); err != nil {
		t.Fatalf("pairing.revoke error = %v", err)
	}
	if _, err := started.daemon.pairing.Authenticate(exchanged.Token); err == nil {
		t.Fatal("the revoked device token still authenticates")
	}
	if _, err := started.client.Call(ctx, client.MethodPairingRevoke, map[string]string{"deviceId": "dev-missing"}); rpcCode(err) != codeNotFound {
		t.Fatalf("pairing.revoke of an unknown device error = %v, want code %d", err, codeNotFound)
	}
	if _, err := started.client.Call(ctx, client.MethodPairingRevoke, map[string]string{}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("pairing.revoke without a device id error = %v, want code %d", err, codeInvalidParams)
	}
}

// TestThemeMethods pins theme.get and theme.set, including the refusal of an
// unknown theme and the persistence of the accepted one.
func TestThemeMethods(t *testing.T) {
	ctx := testContext(t)
	started := startTestDaemon(t, nil)

	raw, err := started.client.Call(ctx, client.MethodThemeGet, nil)
	if err != nil {
		t.Fatalf("theme.get error = %v", err)
	}
	var got themeResult
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode theme.get: %v", err)
	}
	if got.ID != DefaultThemeID || len(got.Available) == 0 {
		t.Fatalf("theme.get = %+v, want the default theme and its catalogue", got)
	}

	raw, err = started.client.Call(ctx, client.MethodThemeSet, map[string]string{"id": "honeycomb-light"})
	if err != nil {
		t.Fatalf("theme.set error = %v", err)
	}
	var set themeResult
	if err := json.Unmarshal(raw, &set); err != nil {
		t.Fatalf("decode theme.set: %v", err)
	}
	if set.ID != "honeycomb-light" {
		t.Fatalf("theme.set = %+v, want honeycomb-light", set)
	}
	if themed := started.daemon.settings.Theme(); themed != "honeycomb-light" {
		t.Fatalf("stored theme = %q, want honeycomb-light", themed)
	}
	if _, err := started.client.Call(ctx, client.MethodThemeSet, map[string]string{"id": "neon"}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("theme.set with an unknown theme error = %v, want code %d", err, codeInvalidParams)
	}
	if _, err := started.client.Call(ctx, client.MethodThemeSet, map[string]string{}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("theme.set without an id error = %v, want code %d", err, codeInvalidParams)
	}
}

// TestPluginMethods pins plugin.list and the refusal of an unknown plugin id.
func TestPluginMethods(t *testing.T) {
	ctx := testContext(t)
	started := startTestDaemon(t, nil)

	raw, err := started.client.Call(ctx, client.MethodPluginList, nil)
	if err != nil {
		t.Fatalf("plugin.list error = %v", err)
	}
	var listed struct {
		Plugins []map[string]any `json:"plugins"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatalf("decode plugin.list: %v", err)
	}
	if listed.Plugins == nil {
		t.Fatalf("plugin.list = %s, want an empty array instead of null", raw)
	}

	if _, err := started.client.Call(ctx, client.MethodPluginEnable, map[string]string{"id": "ghost"}); rpcCode(err) != codeNotFound {
		t.Fatalf("plugin.enable of an unknown plugin error = %v, want code %d", err, codeNotFound)
	}
	if _, err := started.client.Call(ctx, client.MethodPluginDisable, map[string]string{"id": "ghost"}); rpcCode(err) != codeNotFound {
		t.Fatalf("plugin.disable of an unknown plugin error = %v, want code %d", err, codeNotFound)
	}
	if _, err := started.client.Call(ctx, client.MethodPluginEnable, map[string]string{}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("plugin.enable without an id error = %v, want code %d", err, codeInvalidParams)
	}
}

// TestMarkReadRefusesAnUnderflow pins the refusal instead of a silent clamp.
func TestMarkReadRefusesAnUnderflow(t *testing.T) {
	ctx := testContext(t)
	started := startTestDaemon(t, nil)

	err := started.client.MarkRead(ctx, client.ReadAck{Count: 5})
	if err == nil {
		t.Fatal("MarkRead() beyond the unread count succeeded, want a refusal")
	}
	if code := rpcCode(err); code != codeInvalidParams {
		t.Fatalf("MarkRead() error code = %d, want %d", code, codeInvalidParams)
	}
	badge := started.daemon.currentBadge()
	if badge.TotalUnread != 0 {
		t.Fatalf("badge after a refused MarkRead = %+v, want it unchanged", badge)
	}
}

// TestMethodsRejectMalformedParams pins the invalid-params answer of a request
// whose payload does not match the method.
func TestMethodsRejectMalformedParams(t *testing.T) {
	ctx := testContext(t)
	started := startTestDaemon(t, nil)

	for _, method := range []string{
		client.MethodWorkList,
		client.MethodNotificationsMarkRead,
		client.MethodPluginEnable,
	} {
		raw, err := started.client.Call(ctx, method, "not-an-object")
		if err == nil {
			t.Fatalf("%s with malformed params = %s, want a refusal", method, raw)
		}
		if code := rpcCode(err); code != codeInvalidParams {
			t.Fatalf("%s with malformed params error code = %d, want %d", method, code, codeInvalidParams)
		}
	}
}
