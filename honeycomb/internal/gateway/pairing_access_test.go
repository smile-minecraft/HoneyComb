package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// testClock is a settable clock for the pairing tests.
type testClock struct{ at time.Time }

func (c *testClock) now() time.Time { return c.at }

func (c *testClock) advance(d time.Duration) { c.at = c.at.Add(d) }

// storePath returns a device store path inside a fresh temporary directory.
func storePath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "devices.json")
}

func TestPairedDevicesSurviveARestart(t *testing.T) {
	path := storePath(t)
	clock := &testClock{at: time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)}
	open := func() *PairingManager {
		t.Helper()
		manager, err := NewPairingManagerWithOptions(PairingOptions{
			Now:   clock.now,
			Store: NewFileDeviceStore(path),
		})
		if err != nil {
			t.Fatalf("open pairing manager: %v", err)
		}
		return manager
	}

	first := open()
	code, _, err := first.CreatePairingCode("phone")
	if err != nil {
		t.Fatalf("create code: %v", err)
	}
	token, device, err := first.Exchange(code, "")
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}

	// The file on disk is owner-only, holds no credential in clear and can be
	// read by the next boot.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat device file: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("device file mode = %o, want 600", perm)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read device file: %v", err)
	}
	if strings.Contains(string(raw), token) {
		t.Fatal("the device file contains the token in clear")
	}
	if strings.Contains(string(raw), hashToken(token)) == false {
		t.Fatal("the device file does not hold the token hash")
	}
	leftovers, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".devices-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("temporary files left behind: %v", leftovers)
	}

	second := open()
	got, err := second.Authenticate(token)
	if err != nil {
		t.Fatalf("authenticate after restart: %v", err)
	}
	if got.ID != device.ID || got.Name != "phone" {
		t.Fatalf("restored device = %+v, want %+v", got, device)
	}

	// A revocation is persisted too: the device stays refused after a restart.
	if err := second.Revoke(device.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	third := open()
	if _, err := third.Authenticate(token); !errors.Is(err, ErrRevokedToken) {
		t.Fatalf("authenticate revoked device after restart err = %v, want ErrRevokedToken", err)
	}
}

func TestPairingCodesAreAttemptLimited(t *testing.T) {
	clock := &testClock{at: time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)}
	manager, err := NewPairingManagerWithOptions(PairingOptions{
		TTL:           10 * time.Minute,
		Now:           clock.now,
		MaxAttempts:   3,
		AttemptWindow: time.Minute,
	})
	if err != nil {
		t.Fatalf("new pairing manager: %v", err)
	}
	code, _, err := manager.CreatePairingCode("phone")
	if err != nil {
		t.Fatalf("create code: %v", err)
	}
	for i := 0; i < 3; i++ {
		if _, _, err := manager.Exchange("00000000", ""); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("wrong code %d err = %v, want ErrInvalidCode", i, err)
		}
	}
	// Even the real code is refused until the window ends.
	if _, _, err := manager.Exchange(code, ""); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("exchange after the limit err = %v, want ErrTooManyAttempts", err)
	}
	clock.advance(2 * time.Minute)
	token, _, err := manager.Exchange(code, "")
	if err != nil {
		t.Fatalf("exchange after the window: %v", err)
	}
	if got, err := manager.Authenticate(token); err != nil || got.Name != "phone" {
		t.Fatalf("authenticate = %+v, %v", got, err)
	}
}

func TestPairingExchangeResetsFailuresOnSuccess(t *testing.T) {
	manager, err := NewPairingManagerWithOptions(PairingOptions{MaxAttempts: 2, AttemptWindow: time.Minute})
	if err != nil {
		t.Fatalf("new pairing manager: %v", err)
	}
	first, _, err := manager.CreatePairingCode("phone")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.Exchange("99999999", ""); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("first wrong code err = %v", err)
	}
	if _, _, err := manager.Exchange(first, ""); err != nil {
		t.Fatalf("exchange before the limit: %v", err)
	}
	second, _, err := manager.CreatePairingCode("tablet")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.Exchange(second, ""); err != nil {
		t.Fatalf("exchange after a success: %v", err)
	}
}

func TestPairingRevokeListenerRuns(t *testing.T) {
	var revoked []string
	manager, err := NewPairingManagerWithOptions(PairingOptions{
		OnRevoke: func(id string) { revoked = append(revoked, id) },
	})
	if err != nil {
		t.Fatalf("new pairing manager: %v", err)
	}
	code, _, err := manager.CreatePairingCode("phone")
	if err != nil {
		t.Fatal(err)
	}
	_, device, err := manager.Exchange(code, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Revoke(device.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if len(revoked) != 1 || revoked[0] != device.ID {
		t.Fatalf("revoked listeners = %v, want [%s]", revoked, device.ID)
	}
}

func TestFileDeviceStoreSkipsUnusableRecords(t *testing.T) {
	path := storePath(t)
	store := NewFileDeviceStore(path)
	good := StoredDevice{
		ID: "dev_good", Name: "phone", CreatedAt: time.Unix(10, 0).UTC(),
		TokenHash: hashToken("hcb_good"),
	}
	raw, err := json.Marshal(deviceFile{Version: deviceFileVersion, Devices: []StoredDevice{
		{ID: "", Name: "empty", TokenHash: good.TokenHash},
		{ID: "dev_shape", Name: "short", TokenHash: "abc"},
		good,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(loaded) != 1 || loaded[0].ID != good.ID {
		t.Fatalf("loaded = %+v, want only %s", loaded, good.ID)
	}
	if _, err := store.Load(); err != nil {
		t.Fatalf("missing file load: %v", err)
	}
	if loaded, err := NewFileDeviceStore(filepath.Join(t.TempDir(), "none.json")).Load(); err != nil || len(loaded) != 0 {
		t.Fatalf("absent store load = %v, %v", loaded, err)
	}
	// A store written by another schema is refused rather than misread.
	if err := os.WriteFile(path, []byte(`{"version":99,"devices":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(); !errors.Is(err, ErrDeviceStore) {
		t.Fatalf("foreign version err = %v, want ErrDeviceStore", err)
	}
}

func TestRemoteAllowedMethodsRefuseTheRest(t *testing.T) {
	pm := NewPairingManager()
	srv, err := NewServer(ServerConfig{
		Pairing:        pm,
		RequireAuth:    true,
		AllowedMethods: []string{"pairing.exchange", "gateway.ping"},
	})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	code, _, err := pm.CreatePairingCode("phone")
	if err != nil {
		t.Fatal(err)
	}
	_, env := postRPC(t, ts.URL+"/rpc", "pairing.exchange", map[string]any{"code": code}, nil)
	if env.Error != nil {
		t.Fatalf("exchange: %+v", env.Error)
	}
	var exchanged struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(env.Result, &exchanged); err != nil {
		t.Fatal(err)
	}
	auth := map[string]string{"Authorization": "Bearer " + exchanged.Token}
	if _, env := postRPC(t, ts.URL+"/rpc", "gateway.ping", map[string]any{}, auth); env.Error != nil {
		t.Fatalf("ping listed in the allow-list: %+v", env.Error)
	}
	// gateway.listEvents is registered but outside the allow-list, so it is
	// answered like an unknown method.
	_, env = postRPC(t, ts.URL+"/rpc", "gateway.listEvents", map[string]any{}, auth)
	if env.Error == nil || env.Error.Code != -32601 {
		t.Fatalf("unlisted method = %+v, want -32601", env.Error)
	}
}

func TestRevokeClosesTheDeviceStream(t *testing.T) {
	pm := NewPairingManager()
	src := NewMemoryEventSource()
	srv, err := NewServer(ServerConfig{Events: src, Pairing: pm, RequireAuth: true})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	code, _, err := pm.CreatePairingCode("phone")
	if err != nil {
		t.Fatal(err)
	}
	token, device, err := pm.Exchange(code, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	header := http.Header{}
	header.Set("Authorization", "Bearer "+token)
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.CloseNow()

	src.Append(GatewayEvent{Type: "test.event"})
	if _, _, err := conn.Read(ctx); err != nil {
		t.Fatalf("read before revoke: %v", err)
	}
	if err := pm.Revoke(device.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	// The server closes the socket, so the read fails instead of hanging until
	// the next event.
	readCtx, readCancel := context.WithTimeout(ctx, 3*time.Second)
	defer readCancel()
	if _, _, err := conn.Read(readCtx); err == nil {
		t.Fatal("a revoked device kept its event stream open")
	}
}
