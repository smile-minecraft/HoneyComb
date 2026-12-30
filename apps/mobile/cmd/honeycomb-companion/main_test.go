package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/mobileui"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/remote"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testTime is the fixed clock of the companion tests.
var testTime = time.Date(2026, time.May, 6, 7, 8, 9, 0, time.UTC)

// testTimeout bounds one wait of the companion tests.
const testTimeout = 10 * time.Second

func TestVersion(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"-version"}, "", &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !strings.HasPrefix(out.String(), "honeycomb-companion "+Version) {
		t.Fatalf("version output %q", out.String())
	}
}

// TestParseFlagsRejectsBadInput covers the command line refusals that never
// reach the platform secure store.
func TestParseFlagsRejectsBadInput(t *testing.T) {
	cases := [][]string{
		{"-tab", "settings"},
		{"-theme", "solarized"},
		{"-width", "100"},
		{"-height", "100"},
		{"-scale", "0"},
		{"-scale", "9"},
		{"extra"},
	}
	for _, args := range cases {
		if code := run(args, "", io.Discard, io.Discard); code != 2 {
			t.Errorf("run(%q) exit %d, want 2", args, code)
		}
	}
	if code := run([]string{"-help"}, "", io.Discard, io.Discard); code != 0 {
		t.Errorf("run(-help) exit %d, want 0", code)
	}
}

// TestParseFlagsNamesThePhone covers the device name the broker shows: the
// default when no name is given, and the trimmed name when one is.
func TestParseFlagsNamesThePhone(t *testing.T) {
	opts, err := parseFlags(nil, io.Discard)
	if err != nil {
		t.Fatalf("parseFlags() error = %v", err)
	}
	if opts.deviceName != defaultDeviceName {
		t.Fatalf("device name = %q, want %q", opts.deviceName, defaultDeviceName)
	}
	opts, err = parseFlags([]string{"-device", "  Smile's phone  "}, io.Discard)
	if err != nil {
		t.Fatalf("parseFlags(-device) error = %v", err)
	}
	if opts.deviceName != "Smile's phone" {
		t.Fatalf("device name = %q, want the trimmed name", opts.deviceName)
	}
	opts, err = parseFlags([]string{"-device", "   "}, io.Discard)
	if err != nil {
		t.Fatalf("parseFlags(-device blank) error = %v", err)
	}
	if opts.deviceName != defaultDeviceName {
		t.Fatalf("blank device name = %q, want the default", opts.deviceName)
	}
}

func TestRenderEveryTabAndTheme(t *testing.T) {
	dir := t.TempDir()
	for _, theme := range builtinThemeIDs() {
		for _, tab := range app.TabValues() {
			path := filepath.Join(dir, theme+"-"+string(tab)+".png")
			var out, errOut bytes.Buffer
			args := []string{"-render", path, "-tab", string(tab), "-theme", theme, "-scale", "1"}
			if code := run(args, "", &out, &errOut); code != 0 {
				t.Fatalf("render %s %s: exit %d: %s", theme, tab, code, errOut.String())
			}
			file, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			img, err := png.Decode(file)
			_ = file.Close()
			if err != nil {
				t.Fatalf("decode %s: %v", path, err)
			}
			if b := img.Bounds(); b.Dx() != defaultWidth || b.Dy() != defaultHeight {
				t.Fatalf("%s is %dx%d", path, b.Dx(), b.Dy())
			}
		}
	}
}

// TestCommandLinePairingIsValidated covers the two refusals of the pairing
// flags: an endpoint outside the transport policy, and no code to pair with
// when the store holds no credential either.
func TestCommandLinePairingIsValidated(t *testing.T) {
	var errOut bytes.Buffer
	secrets := newFakeSecrets()
	if code := runWithSecrets([]string{"-endpoint", "http://broker.example:7727", "-render", filepath.Join(t.TempDir(), "x.png")}, "123456", io.Discard, &errOut, secrets); code != 1 {
		t.Fatalf("plaintext endpoint exit %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "plaintext endpoint rejected") {
		t.Fatalf("stderr %q, want the transport policy refusal", errOut.String())
	}
	if got := secrets.gets(); got != 0 {
		t.Fatalf("the store was read %d times for a refused endpoint", got)
	}

	errOut.Reset()
	broker := newFakeBroker(t)
	if code := runWithSecrets([]string{"-endpoint", broker.URL(), "-allow-insecure-loopback", "-render", filepath.Join(t.TempDir(), "x.png")}, "", io.Discard, &errOut, secrets); code != 1 {
		t.Fatalf("missing secret exit %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "pairing credential missing") {
		t.Fatalf("stderr %q, want the missing credential refusal", errOut.String())
	}
}

// TestSecretBackendMapsThePlatformErrors pins the translation between the
// platform secure store and the credential store: a missing secret is not an
// error, a platform without a secure store is unavailable, and anything else is
// passed on unchanged.
func TestSecretBackendMapsThePlatformErrors(t *testing.T) {
	missing := &fakeSecrets{getErr: mygo.ErrSecretNotFound}
	backend := secretBackend{store: missing}
	value, ok, err := backend.Get(credentialKey)
	if err != nil || ok || value != nil {
		t.Fatalf("Get() of a missing secret = (%q, %t, %v), want empty and not found", value, ok, err)
	}
	if err := backend.Delete(credentialKey); err != nil {
		t.Fatalf("Delete() of a missing secret = %v, want nil", err)
	}

	unsupported := &fakeSecrets{getErr: errors.ErrUnsupported, setErr: errors.ErrUnsupported, deleteErr: errors.ErrUnsupported}
	backend = secretBackend{store: unsupported}
	if _, _, err := backend.Get(credentialKey); !errors.Is(err, remote.ErrSecretStoreUnavailable) {
		t.Fatalf("Get() on a platform without a secure store = %v, want %v", err, remote.ErrSecretStoreUnavailable)
	}
	if err := backend.Set(credentialKey, []byte("token")); !errors.Is(err, remote.ErrSecretStoreUnavailable) {
		t.Fatalf("Set() on a platform without a secure store = %v, want %v", err, remote.ErrSecretStoreUnavailable)
	}
	if err := backend.Delete(credentialKey); !errors.Is(err, remote.ErrSecretStoreUnavailable) {
		t.Fatalf("Delete() on a platform without a secure store = %v, want %v", err, remote.ErrSecretStoreUnavailable)
	}

	broken := &fakeSecrets{getErr: errors.New("keychain locked"), setErr: errors.New("keychain locked"), deleteErr: errors.New("keychain locked")}
	backend = secretBackend{store: broken}
	if _, _, err := backend.Get(credentialKey); err == nil || errors.Is(err, remote.ErrSecretStoreUnavailable) {
		t.Fatalf("Get() of a broken store = %v, want the platform error", err)
	}
	if err := backend.Set(credentialKey, []byte("token")); err == nil || errors.Is(err, remote.ErrSecretStoreUnavailable) {
		t.Fatalf("Set() of a broken store = %v, want the platform error", err)
	}
	if err := backend.Delete(credentialKey); err == nil || errors.Is(err, remote.ErrSecretStoreUnavailable) {
		t.Fatalf("Delete() of a broken store = %v, want the platform error", err)
	}
}

// TestConnectKeepsAPairingThatCannotBeStoredCoveredByAMemoryOnlyCredential covers
// the platform without a secure store: the pairing works for this run, the
// credential is never written anywhere, and the operator is told the phone has
// to pair again after a restart.
func TestConnectKeepsAPairingThatCannotBeStoredCoveredByAMemoryOnlyCredential(t *testing.T) {
	broker := newFakeBroker(t)
	secrets := newFakeSecrets()
	secrets.setErr = errors.ErrUnsupported
	c := newTestCompanion(t, secrets)

	if err := c.connect(mobileui.PairRequest{
		Endpoint:   broker.URL(),
		Code:       broker.code,
		DeviceName: "Smile's phone",
	}); err != nil {
		t.Fatalf("connect() error = %v", err)
	}
	t.Cleanup(c.stop)
	if got := c.model.Notice(); got != secureStoreUnavailableNotice {
		t.Fatalf("notice = %q, want %q", got, secureStoreUnavailableNotice)
	}
	if !c.storage.Persistent() {
		return
	}
	t.Fatal("a pairing on a platform without a secure store is reported as persistent")
}

// TestConnectStreamsIntoController is the mainline of the app: a one-time code
// pairs the phone, the read models are filled, and the broker's events reach the
// controller until the phone is closed.
func TestConnectStreamsIntoController(t *testing.T) {
	broker := newFakeBroker(t)
	broker.setSessions(testSession("session-a", "Roses"))
	broker.setMessages("session-a", testMessage("message-1", "session-a", "first line"))
	broker.setState(testState("session-a", client.SessionStatusAwaitingPermission, testQuestion("ask-1")))
	secrets := newFakeSecrets()
	c := newTestCompanion(t, secrets)
	t.Cleanup(c.stop)

	if err := c.connect(mobileui.PairRequest{
		Endpoint:   broker.URL(),
		Code:       broker.code,
		DeviceName: "Smile's phone",
	}); err != nil {
		t.Fatalf("connect() error = %v", err)
	}

	waitFor(t, "the session list of the broker", func() bool {
		return len(c.ctl.Agent().Sessions()) == 1
	})
	if got := secrets.stored(credentialKey); got != broker.token {
		t.Fatalf("the stored credential = %q, want the device token the broker issued", got)
	}
	if !c.storage.Persistent() {
		t.Fatal("a pairing the platform store accepted is not reported as persistent")
	}
	if got := broker.authorization(); got != "Bearer "+broker.token {
		t.Fatalf("the broker saw Authorization %q, want the device token", got)
	}
	waitFor(t, "the connection status of the header", func() bool {
		return c.model.Link().Online && c.model.Link().Label == "Connected"
	})

	// Opening a conversation reads its transcript and the question its agent is
	// waiting on, which reaches the badge of the Agent tab.
	if err := c.selectSession(context.Background(), "session-a"); err != nil {
		t.Fatalf("selectSession() error = %v", err)
	}
	if got := c.ctl.Agent().Messages(); len(got) != 1 || got[0].Text != "first line" {
		t.Fatalf("the transcript = %+v, want the line of the broker", got)
	}
	if got := c.ctl.Agent().PendingQuestions(); got != 1 {
		t.Fatalf("PendingQuestions = %d, want the question the agent asked", got)
	}

	// The answer the agent offered is the one that reaches the broker.
	if err := c.answer(context.Background(), app.AnswerRequest{
		SessionID: "session-a", PermissionID: "ask-1", ChoiceID: "once",
	}); err != nil {
		t.Fatalf("answer() error = %v", err)
	}
	if got := broker.recordedAnswers(); len(got) != 1 || got[0] != (recordedAnswer{SessionID: "session-a", PermissionID: "ask-1", ChoiceID: "once"}) {
		t.Fatalf("the broker was sent %+v, want the answer of the operator", got)
	}

	// A stopped turn reaches the broker too, and the event stream keeps
	// delivering what the agent does afterwards.
	broker.setState(testState("session-a", client.SessionStatusRunning))
	broker.publish(app.KindSessionState, map[string]string{"sessionId": "session-a"})
	waitFor(t, "the running agent", func() bool {
		state, ok := c.ctl.Agent().State()
		return ok && state.Busy()
	})
	if err := c.stopSession(context.Background(), app.StopRequest{SessionID: "session-a"}); err != nil {
		t.Fatalf("stopSession() error = %v", err)
	}
	if got := broker.recordedCancels(); len(got) != 1 || got[0] != "session-a" {
		t.Fatalf("the broker was asked to stop %+v, want the one session", got)
	}

	broker.publish(app.KindSessionMessage, testMessage("message-2", "session-a", "second line"))
	waitFor(t, "the event of the live stream", func() bool {
		return len(c.ctl.Agent().Messages()) == 2
	})
}

// TestStoredSettingsReconnectAndPrefillTheSheet proves the launch after a
// pairing keeps the broker address and device name beside the credential in
// the platform secure store: the app reconnects without a code and the pairing
// sheet opens with both fields already filled.
func TestStoredSettingsReconnectAndPrefillTheSheet(t *testing.T) {
	broker := newFakeBroker(t)
	broker.setSessions(testSession("session-a", "Roses"))
	secrets := newFakeSecrets()
	_ = secrets.Set(credentialKey, []byte(broker.token))
	raw, err := json.Marshal(storedSettings{Endpoint: broker.URL(), DeviceName: "Smile's phone"})
	if err != nil {
		t.Fatal(err)
	}
	_ = secrets.Set(settingsKey, raw)

	c := newTestCompanion(t, secrets)
	t.Cleanup(c.stop)
	c.restoreStored()
	waitFor(t, "the session list of the saved broker", func() bool {
		return len(c.ctl.Agent().Sessions()) == 1
	})
	waitFor(t, "the connected status of the saved broker", func() bool {
		return c.model.Link().Online && c.model.Link().Label == "Connected"
	})
	if got := broker.authorization(); got != "Bearer "+broker.token {
		t.Fatalf("the broker saw Authorization %q, want the stored credential", got)
	}
	if endpoint, device := c.model.PairingDefaults(); endpoint != broker.URL() || device != "Smile's phone" {
		t.Fatalf("the pairing sheet defaults = %q / %q", endpoint, device)
	}
}

// TestRestoreStoredPrefillsWithoutACredential proves a saved address and
// device name are offered again even after the credential is gone, without
// connecting on its own.
func TestRestoreStoredPrefillsWithoutACredential(t *testing.T) {
	broker := newFakeBroker(t)
	secrets := newFakeSecrets()
	raw, err := json.Marshal(storedSettings{Endpoint: broker.URL(), DeviceName: "Smile's phone"})
	if err != nil {
		t.Fatal(err)
	}
	_ = secrets.Set(settingsKey, raw)

	c := newTestCompanion(t, secrets)
	t.Cleanup(c.stop)
	c.restoreStored()
	if c.currentSession() != nil {
		t.Fatal("restoreStored connected without a stored credential")
	}
	if got := broker.authorization(); got != "" {
		t.Fatalf("the broker saw Authorization %q before pairing", got)
	}
	if endpoint, device := c.model.PairingDefaults(); endpoint != broker.URL() || device != "Smile's phone" {
		t.Fatalf("the pairing sheet defaults = %q / %q", endpoint, device)
	}
}

// TestRefusedCredentialClearsOnlyTheCredential proves a revoked credential
// leaves the saved broker address and device name in place and puts the screen
// in its Needs pairing state instead of Offline.
func TestRefusedCredentialClearsOnlyTheCredential(t *testing.T) {
	broker := newFakeBroker(t)
	broker.refuse = true
	secrets := newFakeSecrets()
	_ = secrets.Set(credentialKey, []byte(broker.token))
	raw, err := json.Marshal(storedSettings{Endpoint: broker.URL(), DeviceName: "Smile's phone"})
	if err != nil {
		t.Fatal(err)
	}
	_ = secrets.Set(settingsKey, raw)

	c := newTestCompanion(t, secrets)
	t.Cleanup(c.stop)
	c.restoreStored()
	waitFor(t, "the Needs pairing status after a refused credential", func() bool {
		return c.model.Link().Label == "Needs pairing" && !c.model.Link().Online
	})
	if got := secrets.stored(credentialKey); got != "" {
		t.Fatalf("the refused credential stayed in the store as %q", got)
	}
	if got := secrets.stored(settingsKey); got == "" {
		t.Fatal("the refused credential cleared the saved broker address too")
	}
	var settings storedSettings
	if err := json.Unmarshal([]byte(secrets.stored(settingsKey)), &settings); err != nil {
		t.Fatalf("saved settings = %v", err)
	}
	if settings.Endpoint != broker.URL() || settings.DeviceName != "Smile's phone" {
		t.Fatalf("saved settings after refusal = %+v", settings)
	}
}

// TestRenderTouchesNothingButItsFrame proves -render without -endpoint neither
// reads saved settings nor connects, even when the store holds a credential.
func TestRenderTouchesNothingButItsFrame(t *testing.T) {
	secrets := newFakeSecrets()
	_ = secrets.Set(credentialKey, []byte("stored-token"))
	raw, err := json.Marshal(storedSettings{Endpoint: "https://broker.example", DeviceName: "Smile's phone"})
	if err != nil {
		t.Fatal(err)
	}
	_ = secrets.Set(settingsKey, raw)
	path := filepath.Join(t.TempDir(), "frame.png")
	var stdout, stderr bytes.Buffer
	if code := runWithSecrets([]string{"-render", path}, "", &stdout, &stderr, secrets); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("render produced no frame: %v", err)
	}
	if got := secrets.gets(); got != 0 {
		t.Fatalf("the store was read %d times during -render", got)
	}
}

// TestConnectSavesSettingsBesideTheCredential proves a successful pairing
// stores the broker address and device name under their own key in the same
// secure store, without repeating the credential there.
func TestConnectSavesSettingsBesideTheCredential(t *testing.T) {
	broker := newFakeBroker(t)
	secrets := newFakeSecrets()
	c := newTestCompanion(t, secrets)
	t.Cleanup(c.stop)
	if err := c.connect(mobileui.PairRequest{
		Endpoint:   broker.URL(),
		Code:       broker.code,
		DeviceName: "Smile's phone",
	}); err != nil {
		t.Fatalf("connect() error = %v", err)
	}
	waitFor(t, "the connected status", func() bool {
		return c.model.Link().Online
	})
	var settings storedSettings
	if err := json.Unmarshal([]byte(secrets.stored(settingsKey)), &settings); err != nil {
		t.Fatalf("saved settings = %q (%v)", secrets.stored(settingsKey), err)
	}
	if settings.Endpoint != broker.URL() || settings.DeviceName != "Smile's phone" {
		t.Fatalf("saved settings = %+v", settings)
	}
	if strings.Contains(secrets.stored(settingsKey), broker.token) {
		t.Fatal("the saved settings repeat the device credential")
	}
}

// TestConnectUsesTheStoredCredentialWithoutACode is the launch after a pairing:
// the credential the platform store kept is used, no code travels to the
// broker, and the phone is connected straight away.
func TestConnectUsesTheStoredCredentialWithoutACode(t *testing.T) {
	broker := newFakeBroker(t)
	broker.setSessions(testSession("session-a", "Roses"))
	secrets := newFakeSecrets()
	if err := secrets.Set(credentialKey, []byte(broker.token)); err != nil {
		t.Fatalf("seed the store: %v", err)
	}
	c := newTestCompanion(t, secrets)
	t.Cleanup(c.stop)

	if err := c.connect(mobileui.PairRequest{
		Endpoint:   broker.URL(),
		DeviceName: "Smile's phone",
	}); err != nil {
		t.Fatalf("connect() without a code error = %v", err)
	}
	waitFor(t, "the session list of the broker", func() bool {
		return len(c.ctl.Agent().Sessions()) == 1
	})
	if got := broker.authorization(); got != "Bearer "+broker.token {
		t.Fatalf("the broker saw Authorization %q, want the stored device token", got)
	}
	if got := c.model.Notice(); got != "" {
		t.Fatalf("notice = %q after a launch with a stored credential, want none", got)
	}
}

// TestBeforePairingTheAgentActionsAreRefused covers the host methods the view
// calls before a pairing: nothing is sent anywhere, and the tab explains it.
func TestBeforePairingTheAgentActionsAreRefused(t *testing.T) {
	c := newTestCompanion(t, newFakeSecrets())
	t.Cleanup(c.stop)
	ctx := context.Background()
	if err := c.selectSession(ctx, "session-a"); !errors.Is(err, errNotPaired) {
		t.Fatalf("selectSession() before a pairing = %v, want %v", err, errNotPaired)
	}
	if err := c.answer(ctx, app.AnswerRequest{SessionID: "session-a", PermissionID: "ask-1", ChoiceID: "once"}); !errors.Is(err, errNotPaired) {
		t.Fatalf("answer() before a pairing = %v, want %v", err, errNotPaired)
	}
	if err := c.stopSession(ctx, app.StopRequest{SessionID: "session-a"}); !errors.Is(err, errNotPaired) {
		t.Fatalf("stopSession() before a pairing = %v, want %v", err, errNotPaired)
	}
}

// TestSessionHooksKeepTheBrokerErrorOffTheScreen checks the session hooks of the
// companion: the notice is a line the operator can act on, and the error text of
// the broker only reaches the log.
func TestSessionHooksKeepTheBrokerErrorOffTheScreen(t *testing.T) {
	var logOut bytes.Buffer
	c, err := newCompanionWithSecrets(testOptions(t), log.New(&logOut, "", 0), newFakeSecrets())
	if err != nil {
		t.Fatalf("newCompanionWithSecrets() error = %v", err)
	}
	t.Cleanup(c.stop)
	raw := errors.New("rpc: POST http://127.0.0.1:7727/rpc: dial tcp 127.0.0.1:7727: connect: connection refused")
	hooks := c.sessionHooks()

	hooks.OnSnapshotError(raw)
	if got := c.model.Notice(); got != genuiSnapshotFailedNotice {
		t.Fatalf("notice after the snapshot failure = %q, want %q", got, genuiSnapshotFailedNotice)
	}
	if strings.Contains(c.model.Notice(), "dial tcp") {
		t.Fatalf("notice %q leaks the error text of the broker", c.model.Notice())
	}
	hooks.OnApplyError(client.Event{Type: "genui.artifact.upserted"}, raw)
	if got := c.model.Notice(); got != streamUpdateSkippedNotice {
		t.Fatalf("notice after the skipped update = %q, want %q", got, streamUpdateSkippedNotice)
	}
	hooks.OnUnauthorized(raw)
	if got := c.model.Notice(); got != needsPairingNotice {
		t.Fatalf("notice after the refused credential = %q, want %q", got, needsPairingNotice)
	}
	if got := c.model.Link(); got.Label != "Needs pairing" || got.Online {
		t.Fatalf("link after the refused credential = %+v, want an offline pairing hint", got)
	}
	hooks.OnDisconnected(raw)
	if got := c.model.Link(); got.Label != "Offline" || got.Online {
		t.Fatalf("link after the dropped stream = %+v, want offline", got)
	}
	if strings.Contains(c.model.Notice(), "dial tcp") {
		t.Fatalf("notice %q leaks the error text of the broker", c.model.Notice())
	}
	if !strings.Contains(logOut.String(), "dial tcp") {
		t.Fatalf("the log %q does not hold the error of the broker", logOut.String())
	}
	if strings.Contains(logOut.String(), "authorization") || strings.Contains(logOut.String(), "bearer") {
		t.Fatalf("the log %q carries the device credential", logOut.String())
	}
}

// TestDispatchGenUIActionIsRefusedForAPairedPhone pins the boundary of the
// mobile surface: a phone reads the decision cards, and the broker refuses an
// action from a device, so the companion refuses it before it asks.
func TestDispatchGenUIActionIsRefusedForAPairedPhone(t *testing.T) {
	c := newTestCompanion(t, newFakeSecrets())
	t.Cleanup(c.stop)
	_, err := c.DispatchGenUIAction(context.Background(), protocol.UIActionEvent{
		RequestID: "req-1", ArtifactID: "art-1", NodeID: "node-1", ActionID: "accept",
	})
	if !errors.Is(err, genui.ErrNotAuthorised) {
		t.Fatalf("DispatchGenUIAction() = %v, want %v", err, genui.ErrNotAuthorised)
	}
}

// TestThePairingCodeStaysOutOfTheLog covers a broker that refuses the code: the
// operator gets the exit code and one line, the code appears in neither the
// output nor the log, and nothing is stored.
func TestThePairingCodeStaysOutOfTheLog(t *testing.T) {
	broker := newFakeBroker(t)
	secrets := newFakeSecrets()
	var stdout, stderr bytes.Buffer
	path := filepath.Join(t.TempDir(), "x.png")
	code := runWithSecrets([]string{
		"-endpoint", broker.URL(),
		"-allow-insecure-loopback",
		"-device", "Smile's phone",
		"-render", path,
	}, "000000", &stdout, &stderr, secrets)
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if strings.Contains(stderr.String(), "000000") {
		t.Fatalf("stderr %q repeats the pairing code", stderr.String())
	}
	if got := secrets.gets(); got != 0 {
		t.Fatalf("the store was read %d times after a refused pairing", got)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("a refused pairing rendered a frame")
	}
}

func TestMygoProjectMatchesBuild(t *testing.T) {
	raw, err := os.ReadFile("mygo.json")
	if err != nil {
		t.Fatal(err)
	}
	var project struct {
		Name       string `json:"name"`
		Slug       string `json:"slug"`
		Identifier string `json:"identifier"`
		Version    string `json:"version"`
		IOS        struct {
			MinimumSystemVersion string `json:"minimumSystemVersion"`
		} `json:"ios"`
		Android struct {
			MinSdk int `json:"minSdk"`
		} `json:"android"`
	}
	if err := json.Unmarshal(raw, &project); err != nil {
		t.Fatalf("mygo.json: %v", err)
	}
	if project.Version == "" || (Version != "dev" && project.Version != Version) {
		t.Errorf("mygo.json version %q, binary version %q", project.Version, Version)
	}
	if project.Identifier != "tw.smile-lab.honeycomb.companion" || project.Slug != "honeycomb-companion" || project.Name == "" {
		t.Errorf("mygo.json app identity = %+v", project)
	}
	if project.IOS.MinimumSystemVersion == "" || project.Android.MinSdk < 26 {
		t.Errorf("mygo.json phone targets = %+v %+v", project.IOS, project.Android)
	}
}

// --- test fixtures ---

// testOptions parses the flags of a companion that may dial a loopback broker.
func testOptions(t *testing.T) options {
	t.Helper()
	opts, err := parseFlags([]string{"-allow-insecure-loopback"}, io.Discard)
	if err != nil {
		t.Fatalf("parseFlags() error = %v", err)
	}
	return opts
}

// newTestCompanion builds the app over an injected secret store, so a test never
// reads or writes the platform keychain.
func newTestCompanion(t *testing.T, store secretStore) *companion {
	t.Helper()
	c, err := newCompanionWithSecrets(testOptions(t), log.New(io.Discard, "", 0), store)
	if err != nil {
		t.Fatalf("newCompanionWithSecrets() error = %v", err)
	}
	return c
}

// fakeSecrets is a secret store the tests own. It records what it holds and
// reports the errors a platform store can report.
type fakeSecrets struct {
	mu        sync.Mutex
	values    map[string][]byte
	setErr    error
	getErr    error
	deleteErr error
	getCount  int
}

// newFakeSecrets returns an empty store that behaves like a working keychain.
func newFakeSecrets() *fakeSecrets {
	return &fakeSecrets{values: make(map[string][]byte)}
}

// Set stores value under key.
func (s *fakeSecrets) Set(key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.setErr != nil {
		return s.setErr
	}
	stored := make([]byte, len(value))
	copy(stored, value)
	s.values[key] = stored
	return nil
}

// Get reads the value under key.
func (s *fakeSecrets) Get(key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getCount++
	if s.getErr != nil {
		return nil, s.getErr
	}
	value, ok := s.values[key]
	if !ok {
		return nil, mygo.ErrSecretNotFound
	}
	return value, nil
}

// Delete removes the value under key.
func (s *fakeSecrets) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deleteErr != nil {
		return s.deleteErr
	}
	delete(s.values, key)
	return nil
}

// stored returns the value held under key, empty when the store holds none.
func (s *fakeSecrets) stored(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.values[key])
}

// gets reports how often the store was read.
func (s *fakeSecrets) gets() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getCount
}

// testSession returns one stored coding session of the fake broker.
func testSession(id, title string) client.Session {
	return client.Session{
		ID:        id,
		ProjectID: "project-core",
		Title:     title,
		Tier:      "standard",
		Agent:     "opencode",
		CreatedAt: testTime,
		UpdatedAt: testTime,
	}
}

// testMessage returns one transcript entry of the fake broker.
func testMessage(id, sessionID, text string) client.SessionMessage {
	return client.SessionMessage{
		ID:        id,
		SessionID: sessionID,
		Role:      client.SessionRoleAgent,
		Author:    "opencode",
		Text:      text,
		CreatedAt: testTime,
	}
}

// testQuestion returns one permission question with the two answers an agent
// offers for it.
func testQuestion(id string) client.SessionPermission {
	return client.SessionPermission{
		ID:     id,
		Title:  "Run the test suite",
		Detail: "opencode wants to run go test ./...",
		Choices: []client.SessionPermissionChoice{
			{ID: "once", Name: "Allow once", Kind: "allow"},
			{ID: "never", Name: "Never allow", Kind: "deny"},
		},
	}
}

// testState returns the live state of one session.
func testState(sessionID, status string, permissions ...client.SessionPermission) client.SessionState {
	return client.SessionState{
		SessionID:   sessionID,
		Agent:       "opencode",
		AgentName:   "OpenCode",
		Status:      status,
		Permissions: permissions,
	}
}

// recordedAnswer is one session.permission.respond the fake broker served.
type recordedAnswer struct {
	SessionID    string
	PermissionID string
	ChoiceID     string
}

// fakeBroker is a honeycombd stand-in for the companion tests: it answers the
// JSON-RPC methods a paired phone may call on POST /rpc, and streams its event
// log over the websocket the companion dials on GET /ws.
type fakeBroker struct {
	t      *testing.T
	server *httptest.Server
	token  string
	code   string

	mu       sync.Mutex
	bootID   string
	seq      int64
	events   []client.Event
	sessions []client.Session
	bots     []client.BotInfo
	messages map[string][]client.SessionMessage
	states   map[string]client.SessionState
	badge    protocol.NotificationBadgeState
	snapshot protocol.GenUISnapshot
	auth     []string
	answers  []recordedAnswer
	cancels  []string
	subs     map[chan client.Event]struct{}
	conns    map[*websocket.Conn]struct{}
	closed   bool
	// refuse makes every RPC answer 401, as a revoked device credential does.
	refuse bool
}

// newFakeBroker starts one fake honeycombd that accepts its code and issues its
// token.
func newFakeBroker(t *testing.T) *fakeBroker {
	t.Helper()
	b := &fakeBroker{
		t:        t,
		token:    "device-token-of-the-phone",
		code:     "123456",
		bootID:   "boot-1",
		messages: make(map[string][]client.SessionMessage),
		states:   make(map[string]client.SessionState),
		badge:    protocol.NotificationBadgeState{TotalUnread: 0, UpdatedAt: testTime},
		snapshot: protocol.GenUISnapshot{BootID: "boot-1"},
		subs:     make(map[chan client.Event]struct{}),
		conns:    make(map[*websocket.Conn]struct{}),
	}
	mux := http.NewServeMux()
	mux.HandleFunc(remote.RPCPath, b.serveRPC)
	mux.HandleFunc(remote.SocketPath, b.serveSocket)
	b.server = httptest.NewServer(mux)
	t.Cleanup(b.close)
	return b
}

// URL returns the broker origin the companion dials.
func (b *fakeBroker) URL() string { return b.server.URL }

// close stops the fake broker.
func (b *fakeBroker) close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	b.mu.Unlock()
	b.server.Close()
}

// serveRPC answers one JSON-RPC request of the broker.
func (b *fakeBroker) serveRPC(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "malformed request", http.StatusBadRequest)
		return
	}
	b.mu.Lock()
	b.auth = append(b.auth, r.Header.Get("Authorization"))
	refuse := b.refuse
	b.mu.Unlock()
	if refuse {
		http.Error(w, "the device credential was revoked", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	result, rpcErr := b.answer(request.Method, request.Params)
	if rpcErr != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": client.JSONRPCVersion, "id": request.ID, "error": rpcErr,
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": client.JSONRPCVersion, "id": request.ID, "result": result,
	})
}

// answer serves one method the paired-device allow-list covers.
func (b *fakeBroker) answer(method string, params json.RawMessage) (any, *client.RPCError) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch method {
	case client.MethodPairingExchange:
		var in struct {
			Code       string `json:"code"`
			DeviceName string `json:"deviceName"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, rpcError(client.CodeInvalidParams, err.Error())
		}
		if in.Code != b.code {
			return nil, rpcError(client.CodeUnauthorized, "the pairing code is not valid")
		}
		return client.PairingResult{Token: b.token, DeviceID: "device-phone", DeviceName: in.DeviceName}, nil
	case client.MethodPing:
		return map[string]string{"bootId": b.bootID}, nil
	case client.MethodSessionList:
		if b.sessions == nil {
			return []client.Session{}, nil
		}
		return b.sessions, nil
	case client.MethodBotList:
		if b.bots == nil {
			return []client.BotInfo{}, nil
		}
		return b.bots, nil
	case client.MethodProjectList:
		return []client.Project{}, nil
	case client.MethodACPList:
		return []client.ACPAgentInfo{}, nil
	case client.MethodSessionMessages:
		var in struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, rpcError(client.CodeInvalidParams, err.Error())
		}
		messages := b.messages[in.SessionID]
		if messages == nil {
			return []client.SessionMessage{}, nil
		}
		return messages, nil
	case client.MethodSessionState:
		var in struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, rpcError(client.CodeInvalidParams, err.Error())
		}
		state, ok := b.states[in.SessionID]
		if !ok {
			return nil, rpcError(client.CodeNotFound, "no session "+in.SessionID)
		}
		return state, nil
	case client.MethodNotificationBadgeState:
		return b.badge, nil
	case client.MethodGenUISnapshot:
		return b.snapshot, nil
	case client.MethodSessionPermissionRespond:
		var in struct {
			SessionID    string `json:"sessionId"`
			PermissionID string `json:"permissionId"`
			ChoiceID     string `json:"choiceId"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, rpcError(client.CodeInvalidParams, err.Error())
		}
		state, ok := b.states[in.SessionID]
		if !ok {
			return nil, rpcError(client.CodeNotFound, "no session "+in.SessionID)
		}
		if _, ok := state.Permission(in.PermissionID); !ok {
			return nil, rpcError(client.CodeInvalidParams, "the agent is not waiting on that question")
		}
		b.answers = append(b.answers, recordedAnswer{SessionID: in.SessionID, PermissionID: in.PermissionID, ChoiceID: in.ChoiceID})
		remaining := make([]client.SessionPermission, 0, len(state.Permissions))
		for _, question := range state.Permissions {
			if question.ID != in.PermissionID {
				remaining = append(remaining, question)
			}
		}
		state.Permissions = remaining
		if state.Status == client.SessionStatusAwaitingPermission {
			state.Status = client.SessionStatusRunning
		}
		b.states[state.SessionID] = state
		return map[string]bool{"ok": true}, nil
	case client.MethodSessionCancel:
		var in struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, rpcError(client.CodeInvalidParams, err.Error())
		}
		b.cancels = append(b.cancels, in.SessionID)
		state, ok := b.states[in.SessionID]
		if !ok {
			return nil, rpcError(client.CodeNotFound, "no session "+in.SessionID)
		}
		state.Status = client.SessionStatusIdle
		state.Permissions = nil
		b.states[state.SessionID] = state
		return map[string]bool{"ok": true}, nil
	default:
		return nil, rpcError(client.CodeMethodNotFound, method+" is not served to a paired device")
	}
}

// serveSocket streams the event log the way the gateway does: the backlog after
// last_seq, then every live event until the connection ends.
func (b *fakeBroker) serveSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	var lastSeq int64
	if raw := r.URL.Query().Get(remote.LastSeqParam); raw != "" {
		lastSeq, _ = strconv.ParseInt(raw, 10, 64)
	}
	live := make(chan client.Event, 64)
	b.mu.Lock()
	b.auth = append(b.auth, r.Header.Get("Authorization"))
	b.subs[live] = struct{}{}
	b.conns[conn] = struct{}{}
	backlog := make([]client.Event, 0, len(b.events))
	for _, event := range b.events {
		if event.Seq > lastSeq {
			backlog = append(backlog, event)
		}
	}
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.subs, live)
		delete(b.conns, conn)
		b.mu.Unlock()
	}()

	ctx := r.Context()
	write := func(event client.Event) bool {
		raw, marshalErr := json.Marshal(event)
		if marshalErr != nil {
			return false
		}
		return conn.Write(ctx, websocket.MessageText, raw) == nil
	}
	for _, event := range backlog {
		if !write(event) {
			return
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case event := <-live:
			if !write(event) {
				return
			}
		}
	}
}

// publish appends one event to the log and hands it to every live stream.
func (b *fakeBroker) publish(eventType string, payload any) client.Event {
	b.t.Helper()
	var raw json.RawMessage
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			b.t.Fatalf("marshal %s payload: %v", eventType, err)
		}
		raw = encoded
	}
	b.mu.Lock()
	b.seq++
	event := client.Event{Seq: b.seq, BootID: b.bootID, Type: eventType, Payload: raw, Timestamp: testTime}
	b.events = append(b.events, event)
	if eventType == app.KindSessionMessage {
		var message client.SessionMessage
		if err := json.Unmarshal(raw, &message); err == nil && message.SessionID != "" {
			b.messages[message.SessionID] = append(b.messages[message.SessionID], message)
		}
	}
	subs := make([]chan client.Event, 0, len(b.subs))
	for sub := range b.subs {
		subs = append(subs, sub)
	}
	b.mu.Unlock()
	for _, sub := range subs {
		select {
		case sub <- event:
		default:
		}
	}
	return event
}

// setSessions replaces the session list the broker serves.
func (b *fakeBroker) setSessions(sessions ...client.Session) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sessions = sessions
}

// setMessages replaces the transcript the broker serves for one session.
func (b *fakeBroker) setMessages(sessionID string, messages ...client.SessionMessage) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.messages[sessionID] = messages
}

// setState replaces the live state the broker serves for one session.
func (b *fakeBroker) setState(state client.SessionState) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.states[state.SessionID] = state
}

// recordedAnswers returns every permission answer the broker accepted.
func (b *fakeBroker) recordedAnswers() []recordedAnswer {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]recordedAnswer, len(b.answers))
	copy(out, b.answers)
	return out
}

// recordedCancels returns the session id of every stop the broker accepted.
func (b *fakeBroker) recordedCancels() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, len(b.cancels))
	copy(out, b.cancels)
	return out
}

// authorization returns the last Authorization header the broker saw.
func (b *fakeBroker) authorization() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.auth) == 0 {
		return ""
	}
	return b.auth[len(b.auth)-1]
}

// rpcError builds one JSON-RPC error answer.
func rpcError(code int, message string) *client.RPCError {
	return &client.RPCError{Code: code, Message: message}
}

// waitFor waits until cond holds and fails the test when it never does.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}
