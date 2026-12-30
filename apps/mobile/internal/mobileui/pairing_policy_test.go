package mobileui

import (
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/remote"
)

// loopbackPairRequest is a pairing the operator can make with a broker on the
// loopback of the same computer.
func loopbackPairRequest() PairRequest {
	return PairRequest{
		Endpoint:   "http://127.0.0.1:7788",
		Code:       "123456",
		DeviceName: "My Phone",
	}
}

// TestValidatePairRequestUsesTheHostPolicy proves the sheet checks the address
// with the policy it was handed instead of one of its own: a loopback endpoint
// the host allows passes, the same endpoint is refused while the host allows no
// plaintext, and a plaintext address off the loopback is refused either way.
func TestValidatePairRequestUsesTheHostPolicy(t *testing.T) {
	req := loopbackPairRequest()
	if got := validatePairRequest(req, remote.Policy{}); got != PairInsecureAddressNotice {
		t.Errorf("validatePairRequest(loopback, strict policy) = %q, want %q", got, PairInsecureAddressNotice)
	}
	if got := validatePairRequest(req, remote.Policy{AllowInsecureLoopback: true}); got != "" {
		t.Errorf("validatePairRequest(loopback, loopback policy) = %q, want no notice", got)
	}
	remoteReq := PairRequest{Endpoint: "http://broker.example", Code: req.Code, DeviceName: req.DeviceName}
	for _, policy := range []remote.Policy{{}, {AllowInsecureLoopback: true}} {
		if got := validatePairRequest(remoteReq, policy); got != PairInsecureAddressNotice {
			t.Errorf("validatePairRequest(plaintext, %+v) = %q, want %q", policy, got, PairInsecureAddressNotice)
		}
	}
	secure := PairRequest{Endpoint: "https://broker.example", Code: req.Code, DeviceName: req.DeviceName}
	if got := validatePairRequest(secure, remote.Policy{}); got != "" {
		t.Errorf("validatePairRequest(https) = %q, want no notice", got)
	}
}

// TestPairingSheetPairsWithTheLoopbackTheHostAllows proves the sheet does not
// refuse on its own an address the host may pair with: once the host hands over
// the policy it pairs with, the loopback endpoint reaches it instead of the
// error line under the address field.
func TestPairingSheetPairsWithTheLoopbackTheHostAllows(t *testing.T) {
	var got []PairRequest
	model, tt := pairingView(t, func(req PairRequest) error {
		got = append(got, req)
		return nil
	})
	model.SetPairingPolicy(remote.Policy{AllowInsecureLoopback: true})
	tt.Advance(time.Second)

	req := loopbackPairRequest()
	fillPairingField(t, tt, PairEndpointLabel, req.Endpoint)
	fillPairingField(t, tt, PairCodeLabel, req.Code)
	fillPairingField(t, tt, PairDeviceLabel, req.DeviceName)
	if err := tt.Click("Connect to broker"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)

	if len(got) != 1 {
		t.Fatalf("the host was asked to pair %d times, want 1; texts %q", len(got), tt.Texts())
	}
	if got[0].Endpoint != req.Endpoint || got[0].DeviceName != req.DeviceName {
		t.Errorf("the host was asked for %+v, want %+v", got[0], req)
	}
	if tt.HasText(PairInsecureAddressNotice) {
		t.Errorf("the sheet refused an address the host allows; texts %q", tt.Texts())
	}
}

// TestPairingSheetStillRefusesAPlaintextAddressTheHostDoesNotAllow keeps the
// sheet's own check: without the policy of the host a loopback endpoint is
// refused under the address field and the host is never contacted.
func TestPairingSheetStillRefusesAPlaintextAddressTheHostDoesNotAllow(t *testing.T) {
	calls := 0
	_, tt := pairingView(t, func(PairRequest) error {
		calls++
		return nil
	})
	req := loopbackPairRequest()
	fillPairingField(t, tt, PairEndpointLabel, req.Endpoint)
	fillPairingField(t, tt, PairCodeLabel, req.Code)
	fillPairingField(t, tt, PairDeviceLabel, req.DeviceName)
	if err := tt.Click("Connect to broker"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)

	if calls != 0 {
		t.Fatalf("the host was asked to pair despite a plaintext endpoint; texts %q", tt.Texts())
	}
	if !tt.HasText(PairInsecureAddressNotice) {
		t.Fatalf("notice %q not shown; texts %q", PairInsecureAddressNotice, tt.Texts())
	}
}
