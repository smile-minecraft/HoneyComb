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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/mobileui"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/remote"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestVersion(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"-version"}, "", &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !strings.HasPrefix(out.String(), "honeycomb-companion "+Version) {
		t.Fatalf("version output %q", out.String())
	}
}

func TestParseFlagsRejectsBadInput(t *testing.T) {
	cases := [][]string{
		{"-tab", "settings"},
		{"-theme", "solarized"},
		{"-width", "100"},
		{"-scale", "0"},
		{"extra"},
	}
	for _, args := range cases {
		if code := run(args, "", io.Discard, io.Discard); code != 2 {
			t.Errorf("run(%q) exit %d, want 2", args, code)
		}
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

func TestCommandLinePairingIsValidated(t *testing.T) {
	var errOut bytes.Buffer
	if code := run([]string{"-endpoint", "http://broker.example/events", "-session", "pair-1", "-render", filepath.Join(t.TempDir(), "x.png")}, "secret", io.Discard, &errOut); code != 1 {
		t.Fatalf("plaintext endpoint exit %d", code)
	}
	if !strings.Contains(errOut.String(), "plaintext endpoint rejected") {
		t.Fatalf("stderr %q", errOut.String())
	}
	errOut.Reset()
	if code := run([]string{"-endpoint", "wss://broker.example/events", "-session", "pair-1", "-render", filepath.Join(t.TempDir(), "x.png")}, "", io.Discard, &errOut); code != 1 {
		t.Fatalf("missing secret exit %d", code)
	}
	if !strings.Contains(errOut.String(), "pairing credential missing") {
		t.Fatalf("stderr %q", errOut.String())
	}
}

func TestConnectStreamsIntoController(t *testing.T) {
	var mu sync.Mutex
	var auth string
	broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"seq":1,"eventId":"e1","kind":"notification.badge.updated","payload":{"totalUnread":4,"updatedAt":"2026-04-05T06:07:08Z"},"createdAt":"2026-04-05T06:07:08Z"}`+"\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	t.Cleanup(broker.Close)

	opts, err := parseFlags([]string{"-allow-insecure-loopback"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	c, err := newCompanion(opts, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.stop)
	if _, err := c.FetchDiff(context.Background(), "/diff/1"); !errors.Is(err, errNotPaired) {
		t.Fatalf("FetchDiff before pairing = %v", err)
	}
	if err := c.connect(mobileui.PairRequest{Endpoint: "ws://localhost/events", SessionID: "s", Secret: "x"}); !errors.Is(err, remote.ErrInsecureEndpoint) {
		t.Fatalf("connect to a non-loopback plaintext host = %v", err)
	}
	if err := c.connect(mobileui.PairRequest{Endpoint: broker.URL + "/events", SessionID: "pair-1", Secret: "code-1"}); err != nil {
		t.Fatalf("connect: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for c.ctl.Bots().TotalUnread() != 4 {
		if time.Now().After(deadline) {
			t.Fatal("the badge event never reached the controller")
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	got := auth
	mu.Unlock()
	if got != "Bearer code-1" {
		t.Fatalf("broker saw Authorization %q", got)
	}
	c.stop()
}

// TestGenUIStreamHooksKeepTheBrokerErrorOffTheScreen checks the GenUI stream
// hooks of the companion: the notice is a line the operator can act on, and the
// error text of the broker only reaches the log.
func TestGenUIStreamHooksKeepTheBrokerErrorOffTheScreen(t *testing.T) {
	opts, err := parseFlags([]string{"-allow-insecure-loopback"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	c, err := newCompanion(opts, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.stop)
	raw := errors.New("rpc: POST http://127.0.0.1:7727/rpc: dial tcp 127.0.0.1:7727: connect: connection refused")
	hooks := c.genuiHooks()

	hooks.OnSnapshotError(raw)
	if got := c.model.Notice(); got != genuiSnapshotFailedNotice {
		t.Fatalf("notice after the snapshot failure = %q, want %q", got, genuiSnapshotFailedNotice)
	}
	if strings.Contains(c.model.Notice(), "dial tcp") {
		t.Fatalf("notice %q leaks the error text of the broker", c.model.Notice())
	}

	hooks.OnApplyError(protocol.Event{Kind: "genui.artifact.upserted"}, raw)
	if got := c.model.Notice(); got != genuiUpdateSkippedNotice {
		t.Fatalf("notice after the skipped update = %q, want %q", got, genuiUpdateSkippedNotice)
	}
}

func TestLinkStateLabels(t *testing.T) {
	if got := linkState(remote.StateConnected); !got.Online || got.Label != "Connected" {
		t.Fatalf("connected = %+v", got)
	}
	for _, state := range []remote.ConnectionState{remote.StateConnecting, remote.StateBackoff, remote.StateIdle} {
		if linkState(state).Online {
			t.Fatalf("%s reported online", state)
		}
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
	if project.Version != Version {
		t.Errorf("mygo.json version %q, binary version %q", project.Version, Version)
	}
	if project.Identifier != "tw.smile-lab.honeycomb.companion" || project.Slug != "honeycomb-companion" || project.Name == "" {
		t.Errorf("mygo.json app identity = %+v", project)
	}
	if project.IOS.MinimumSystemVersion == "" || project.Android.MinSdk < 26 {
		t.Errorf("mygo.json phone targets = %+v %+v", project.IOS, project.Android)
	}
}
