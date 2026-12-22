package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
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
	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o600 {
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
	if _, _, err := conn.Read(readCtx); err == nil || readCtx.Err() != nil {
		t.Fatalf("a revoked device kept its event stream open: %v", err)
	}
}

// slowStore is a device store whose first write waits until it is let go.
type slowStore struct {
	*FileDeviceStore
	first   atomic.Bool
	started chan struct{}
	release chan struct{}
	written chan struct{}
}

func (s *slowStore) Save(devices []StoredDevice) error {
	if s.first.CompareAndSwap(false, true) {
		close(s.started)
		<-s.release
	}
	err := s.FileDeviceStore.Save(devices)
	s.written <- struct{}{}
	return err
}

// TestASlowPairingNeverRestoresARevokedDevice revokes a device while the write
// that pairs it is still under way. Whatever order the two writes land in, the
// device has to stay revoked after a restart.
func TestASlowPairingNeverRestoresARevokedDevice(t *testing.T) {
	path := storePath(t)
	store := &slowStore{
		FileDeviceStore: NewFileDeviceStore(path),
		started:         make(chan struct{}),
		release:         make(chan struct{}),
		written:         make(chan struct{}, 2),
	}
	manager, err := NewPairingManagerWithOptions(PairingOptions{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	code, _, err := manager.CreatePairingCode("phone")
	if err != nil {
		t.Fatal(err)
	}
	type paired struct {
		token string
		err   error
	}
	pairing := make(chan paired, 1)
	go func() {
		token, _, err := manager.Exchange(code, "")
		pairing <- paired{token, err}
	}()
	<-store.started

	devices := manager.ListDevices()
	if len(devices) != 1 {
		t.Fatalf("ListDevices() = %+v, want the device being paired", devices)
	}
	revoking := make(chan error, 1)
	go func() { revoking <- manager.Revoke(devices[0].ID) }()
	// Give a revocation that does not wait its turn the time to write first.
	select {
	case <-store.written:
	case <-time.After(200 * time.Millisecond):
	}
	close(store.release)
	got := <-pairing
	if got.err != nil {
		t.Fatalf("exchange: %v", got.err)
	}
	if err := <-revoking; err != nil {
		t.Fatalf("revoke: %v", err)
	}

	next, err := NewPairingManagerWithOptions(PairingOptions{Store: NewFileDeviceStore(path)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := next.Authenticate(got.token); !errors.Is(err, ErrRevokedToken) {
		t.Fatalf("authenticate after a restart error = %v, want ErrRevokedToken", err)
	}
}

// TestADeviceWithoutANameSurvivesARestart pairs a device nobody named.
func TestADeviceWithoutANameSurvivesARestart(t *testing.T) {
	path := storePath(t)
	manager, err := NewPairingManagerWithOptions(PairingOptions{Store: NewFileDeviceStore(path)})
	if err != nil {
		t.Fatal(err)
	}
	code, _, err := manager.CreatePairingCode("")
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := manager.Exchange(code, "")
	if err != nil {
		t.Fatal(err)
	}
	next, err := NewPairingManagerWithOptions(PairingOptions{Store: NewFileDeviceStore(path)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := next.Authenticate(token); err != nil {
		t.Fatalf("authenticate after a restart error = %v", err)
	}
}

// hijackHook runs a function right before the connection of a websocket is
// taken over, which is after the server checked the credential.
type hijackHook struct {
	http.ResponseWriter
	before func()
}

func (h hijackHook) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h.before()
	return http.NewResponseController(h.ResponseWriter).Hijack()
}

// TestRevokeDuringTheHandshakeEndsTheStream revokes a device after its stream
// passed the credential check and before the server keeps track of it.
func TestRevokeDuringTheHandshakeEndsTheStream(t *testing.T) {
	pm := NewPairingManager()
	srv, err := NewServer(ServerConfig{Events: NewMemoryEventSource(), Pairing: pm, RequireAuth: true})
	if err != nil {
		t.Fatal(err)
	}
	code, _, err := pm.CreatePairingCode("phone")
	if err != nil {
		t.Fatal(err)
	}
	token, device, err := pm.Exchange(code, "")
	if err != nil {
		t.Fatal(err)
	}
	handler := srv.Handler()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(hijackHook{ResponseWriter: w, before: func() {
			if err := pm.Revoke(device.ID); err != nil {
				t.Errorf("revoke: %v", err)
			}
		}}, r)
	}))
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	header := http.Header{}
	header.Set("Authorization", "Bearer "+token)
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	readCtx, readCancel := context.WithTimeout(ctx, 3*time.Second)
	defer readCancel()
	if _, _, err := conn.Read(readCtx); err == nil || readCtx.Err() != nil {
		t.Fatalf("a device revoked during the handshake kept its stream: %v", err)
	}
}
