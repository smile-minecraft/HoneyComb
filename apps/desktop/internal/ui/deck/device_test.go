package deck

import (
	"errors"
	"testing"
)

// mockDeviceHost is an in-memory DeviceHost. It records every call the device
// surface makes, so a test drives the real state flow of the surface without a
// simulator, and it fails on demand to check that a failing host is reported
// instead of reaching a phase nothing booted.
type mockDeviceHost struct {
	devices     []DeviceInfo
	listErr     error
	bootErr     error
	shutdownErr error
	launchErr   error
	boots       []string
	shutdowns   []string
	launches    []string
}

func (h *mockDeviceHost) List() ([]DeviceInfo, error) {
	if h.listErr != nil {
		return nil, h.listErr
	}
	return append([]DeviceInfo(nil), h.devices...), nil
}

func (h *mockDeviceHost) Boot(deviceID string) error {
	if h.bootErr != nil {
		return h.bootErr
	}
	h.boots = append(h.boots, deviceID)
	return nil
}

func (h *mockDeviceHost) Shutdown(deviceID string) error {
	if h.shutdownErr != nil {
		return h.shutdownErr
	}
	h.shutdowns = append(h.shutdowns, deviceID)
	return nil
}

func (h *mockDeviceHost) Launch(deviceID, appID string) error {
	if h.launchErr != nil {
		return h.launchErr
	}
	h.launches = append(h.launches, deviceID+" "+appID)
	return nil
}

// connectedDeviceState is a device surface bound to host and ready to drive.
func connectedDeviceState(t *testing.T, host DeviceHost) *DeviceState {
	t.Helper()
	state := NewDeviceState(DefaultDevicePlatform, DefaultDeviceName)
	if err := state.SetHost(host); err != nil {
		t.Fatalf("SetHost error = %v", err)
	}
	return state
}

// TestDeviceSurfaceWithoutHostStaysOffline checks the surface is honest when
// no simulator host is connected: no phase it never reached and every control
// disabled with a reason.
func TestDeviceSurfaceWithoutHostStaysOffline(t *testing.T) {
	state := NewDeviceState(DevicePlatformIOS, "iPhone 17 Pro")
	if state.Connected() {
		t.Fatal("a device surface without a host reported itself connected")
	}
	if state.Host() != nil || state.DeviceID() != "" {
		t.Fatalf("host state = (%v, %q), want no host and no device id", state.Host(), state.DeviceID())
	}
	if state.Reason() != DeviceReasonNoHost {
		t.Fatalf("reason = %q, want %q", state.Reason(), DeviceReasonNoHost)
	}
	if state.CanBoot() || state.CanShutdown() || state.CanLaunch() {
		t.Fatal("a control of a surface without a host is enabled")
	}
	if state.Phase() != DevicePhaseOffline || state.AppID() != "" {
		t.Fatalf("state = (%q, %q), want offline and no app", state.Phase(), state.AppID())
	}
	for name, call := range map[string]func() error{
		"Boot":     state.Boot,
		"Shutdown": state.Shutdown,
		"Launch":   func() error { return state.Launch("com.example.app") },
	} {
		if err := call(); !errors.Is(err, ErrDeviceHostUnavailable) {
			t.Fatalf("%s without a host error = %v, want %v", name, err, ErrDeviceHostUnavailable)
		}
	}
	if state.Phase() != DevicePhaseOffline {
		t.Fatalf("phase after refused controls = %q, want %q", state.Phase(), DevicePhaseOffline)
	}
}

// TestDeviceSurfaceWithoutDeviceStaysOffline checks a host that lists no device
// leaves the surface offline with the reason that says so.
func TestDeviceSurfaceWithoutDeviceStaysOffline(t *testing.T) {
	state := NewDeviceState(DevicePlatformIOS, "iPhone")
	err := state.SetHost(&mockDeviceHost{})
	if !errors.Is(err, ErrDeviceHostUnavailable) {
		t.Fatalf("SetHost error = %v, want %v", err, ErrDeviceHostUnavailable)
	}
	if state.Connected() {
		t.Fatal("a host without a device reported itself connected")
	}
	if state.Reason() != DeviceReasonNoDevice {
		t.Fatalf("reason = %q, want %q", state.Reason(), DeviceReasonNoDevice)
	}
	if state.CanBoot() || state.CanShutdown() || state.CanLaunch() {
		t.Fatal("a control is enabled without a host device")
	}
	if err := state.Boot(); !errors.Is(err, ErrDeviceHostUnavailable) {
		t.Fatalf("Boot error = %v, want %v", err, ErrDeviceHostUnavailable)
	}
}

// TestDeviceSurfaceReportsHostFailure checks a host that cannot list its
// devices is reported and leaves the surface offline.
func TestDeviceSurfaceReportsHostFailure(t *testing.T) {
	failure := errors.New("simulator service is not running")
	host := &mockDeviceHost{listErr: failure}
	state := NewDeviceState(DevicePlatformIOS, "iPhone")
	err := state.SetHost(host)
	if !errors.Is(err, ErrDeviceHostFailed) || !errors.Is(err, failure) {
		t.Fatalf("SetHost error = %v, want %v wrapping %v", err, ErrDeviceHostFailed, failure)
	}
	if state.Connected() {
		t.Fatal("a host that failed to list reported itself connected")
	}
	if state.Reason() != DeviceReasonNoHost {
		t.Fatalf("reason = %q, want %q", state.Reason(), DeviceReasonNoHost)
	}
}

// TestDeviceSurfaceDrivesHostDevice checks the surface mirrors the device of
// its host and that Boot, Launch and Shutdown reach the host for real.
func TestDeviceSurfaceDrivesHostDevice(t *testing.T) {
	host := &mockDeviceHost{devices: []DeviceInfo{
		{ID: "sdk-1", Name: "Pixel 9", Platform: DevicePlatformAndroid},
	}}
	state := connectedDeviceState(t, host)
	if !state.Connected() || state.DeviceID() != "sdk-1" {
		t.Fatalf("host device = (%v, %q), want connected to sdk-1", state.Connected(), state.DeviceID())
	}
	if state.Name() != "Pixel 9" || state.Platform() != DevicePlatformAndroid {
		t.Fatalf("device = (%q, %q), want the device of the host", state.Name(), state.Platform())
	}
	if state.Reason() != "" {
		t.Fatalf("reason = %q, want empty while connected", state.Reason())
	}
	if !state.CanBoot() || state.CanShutdown() || state.CanLaunch() {
		t.Fatal("the controls of an offline host device are wrong")
	}

	if err := state.Launch("com.example.app"); !errors.Is(err, ErrDeviceNotBooted) {
		t.Fatalf("Launch before boot error = %v, want %v", err, ErrDeviceNotBooted)
	}
	if len(host.launches) != 0 {
		t.Fatalf("launches = %q, want none before boot", host.launches)
	}

	if err := state.Boot(); err != nil {
		t.Fatalf("Boot error = %v", err)
	}
	if state.Phase() != DevicePhaseBooted {
		t.Fatalf("phase after Boot = %q, want %q", state.Phase(), DevicePhaseBooted)
	}
	if len(host.boots) != 1 || host.boots[0] != "sdk-1" {
		t.Fatalf("boots = %q, want one boot of sdk-1", host.boots)
	}
	if err := state.Boot(); err != nil {
		t.Fatalf("second Boot error = %v", err)
	}
	if len(host.boots) != 1 {
		t.Fatalf("boots = %q, want the second Boot to be a no-op", host.boots)
	}

	if err := state.Launch("   "); !errors.Is(err, ErrInvalidDeviceApp) {
		t.Fatalf("Launch with blank app error = %v, want %v", err, ErrInvalidDeviceApp)
	}
	if state.Phase() != DevicePhaseBooted || state.AppID() != "" {
		t.Fatalf("state after rejected launch = (%q, %q)", state.Phase(), state.AppID())
	}

	if err := state.Launch(" com.example.app "); err != nil {
		t.Fatalf("Launch error = %v", err)
	}
	if state.Phase() != DevicePhaseRunning || state.AppID() != "com.example.app" {
		t.Fatalf("state after launch = (%q, %q)", state.Phase(), state.AppID())
	}
	if len(host.launches) != 1 || host.launches[0] != "sdk-1 com.example.app" {
		t.Fatalf("launches = %q, want one launch of com.example.app on sdk-1", host.launches)
	}

	if err := state.Shutdown(); err != nil {
		t.Fatalf("Shutdown error = %v", err)
	}
	if state.Phase() != DevicePhaseOffline || state.AppID() != "" {
		t.Fatalf("state after shutdown = (%q, %q)", state.Phase(), state.AppID())
	}
	if len(host.shutdowns) != 1 || host.shutdowns[0] != "sdk-1" {
		t.Fatalf("shutdowns = %q, want one shutdown of sdk-1", host.shutdowns)
	}
	if err := state.Launch("com.example.app"); !errors.Is(err, ErrDeviceNotBooted) {
		t.Fatalf("Launch after shutdown error = %v, want %v", err, ErrDeviceNotBooted)
	}
}

// TestDeviceSurfaceKeepsStateOnHostFailure checks a host that fails leaves the
// surface where it was and returns the failure.
func TestDeviceSurfaceKeepsStateOnHostFailure(t *testing.T) {
	t.Run("boot", func(t *testing.T) {
		failure := errors.New("device is locked")
		host := &mockDeviceHost{
			devices: []DeviceInfo{{ID: "sdk-1", Platform: DevicePlatformIOS}},
			bootErr: failure,
		}
		state := connectedDeviceState(t, host)
		err := state.Boot()
		if !errors.Is(err, ErrDeviceHostFailed) || !errors.Is(err, failure) {
			t.Fatalf("Boot error = %v, want %v wrapping %v", err, ErrDeviceHostFailed, failure)
		}
		if state.Phase() != DevicePhaseOffline {
			t.Fatalf("phase after failed Boot = %q, want %q", state.Phase(), DevicePhaseOffline)
		}
	})

	t.Run("launch", func(t *testing.T) {
		failure := errors.New("app is not installed")
		host := &mockDeviceHost{
			devices:   []DeviceInfo{{ID: "sdk-1", Platform: DevicePlatformIOS}},
			launchErr: failure,
		}
		state := connectedDeviceState(t, host)
		if err := state.Boot(); err != nil {
			t.Fatalf("Boot error = %v", err)
		}
		err := state.Launch("com.example.missing")
		if !errors.Is(err, ErrDeviceHostFailed) || !errors.Is(err, failure) {
			t.Fatalf("Launch error = %v, want %v wrapping %v", err, ErrDeviceHostFailed, failure)
		}
		if state.Phase() != DevicePhaseBooted || state.AppID() != "" {
			t.Fatalf("state after failed Launch = (%q, %q)", state.Phase(), state.AppID())
		}
	})

	t.Run("shutdown", func(t *testing.T) {
		failure := errors.New("device did not answer")
		host := &mockDeviceHost{
			devices:     []DeviceInfo{{ID: "sdk-1", Platform: DevicePlatformIOS}},
			shutdownErr: failure,
		}
		state := connectedDeviceState(t, host)
		if err := state.Boot(); err != nil {
			t.Fatalf("Boot error = %v", err)
		}
		if err := state.Launch("com.example.app"); err != nil {
			t.Fatalf("Launch error = %v", err)
		}
		err := state.Shutdown()
		if !errors.Is(err, ErrDeviceHostFailed) || !errors.Is(err, failure) {
			t.Fatalf("Shutdown error = %v, want %v wrapping %v", err, ErrDeviceHostFailed, failure)
		}
		if state.Phase() != DevicePhaseRunning || state.AppID() != "com.example.app" {
			t.Fatalf("state after failed Shutdown = (%q, %q)", state.Phase(), state.AppID())
		}
	})
}

// TestDeviceSurfaceMirrorsBootedHostDevice checks a device the host already
// booted shows as booted, and that a surface prefers it to a stopped one.
func TestDeviceSurfaceMirrorsBootedHostDevice(t *testing.T) {
	host := &mockDeviceHost{devices: []DeviceInfo{
		{ID: "sdk-stopped", Name: "iPhone 16", Platform: DevicePlatformIOS},
		{ID: "sdk-running", Name: "Pixel 9", Platform: DevicePlatformAndroid, Booted: true},
	}}
	state := connectedDeviceState(t, host)
	if state.DeviceID() != "sdk-running" {
		t.Fatalf("device id = %q, want sdk-running", state.DeviceID())
	}
	if state.Phase() != DevicePhaseBooted {
		t.Fatalf("phase = %q, want %q", state.Phase(), DevicePhaseBooted)
	}
	if state.CanBoot() || !state.CanShutdown() || !state.CanLaunch() {
		t.Fatal("the controls of a booted host device are wrong")
	}
	if len(host.boots) != 0 {
		t.Fatalf("boots = %q, want none for a device the host already booted", host.boots)
	}
}

// TestDeckSetDeviceHost checks the deck hands its device surface the host.
func TestDeckSetDeviceHost(t *testing.T) {
	deck := NewDeck()
	if deck.Device().Connected() {
		t.Fatal("a new deck reported a connected device host")
	}
	if err := deck.SetDeviceHost(nil); !errors.Is(err, ErrDeviceHostUnavailable) {
		t.Fatalf("SetDeviceHost(nil) error = %v, want %v", err, ErrDeviceHostUnavailable)
	}
	host := &mockDeviceHost{devices: []DeviceInfo{{ID: "sdk-1", Platform: DevicePlatformIOS}}}
	if err := deck.SetDeviceHost(host); err != nil {
		t.Fatalf("SetDeviceHost error = %v", err)
	}
	if !deck.Device().Connected() {
		t.Fatal("the deck device surface did not take the host")
	}
	if err := deck.Device().Boot(); err != nil {
		t.Fatalf("Boot error = %v", err)
	}
	if deck.Device().Phase() != DevicePhaseBooted {
		t.Fatalf("phase = %q, want %q", deck.Device().Phase(), DevicePhaseBooted)
	}
}
