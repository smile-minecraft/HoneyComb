package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/debugprof"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// shortProfileDir returns a directory whose path is short enough to hold a unix
// socket, which macOS caps at 104 bytes.
func shortProfileDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "hcdp-")
	if err != nil {
		t.Fatalf("create a short directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// profileRequest asks a profiling socket for one path.
func profileRequest(t *testing.T, socketPath, path string) (int, []byte) {
	t.Helper()
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socketPath)
		},
	}
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport, Timeout: 30 * time.Second}).Get("http://unix" + path)
	if err != nil {
		t.Fatalf("GET %s error = %v", path, err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return response.StatusCode, body
}

// TestDebugProfileIsOffByDefault pins the default of the profiler: a daemon
// started without the flag serves no profiling socket, creates no socket file
// and leaves the default path of a data directory untouched.
func TestDebugProfileIsOffByDefault(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions are not a Windows concept")
	}
	running := startTestDaemon(t, nil)
	if path := running.daemon.DebugProfileSocketPath(); path != "" {
		t.Fatalf("DebugProfileSocketPath() = %q, want the profiler off", path)
	}
	if _, err := os.Lstat(debugprof.DefaultSocketPath(running.dir)); !os.IsNotExist(err) {
		t.Errorf("a profiling socket exists without the flag: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(running.dir, debugprof.DirName)); !os.IsNotExist(err) {
		t.Errorf("the profiling directory exists without the flag: %v", err)
	}
}

// TestDebugProfileServesOnAUnixSocketWhenAsked pins the opt-in: with the flag
// the daemon serves the pprof endpoints on a 0600 unix socket of its own, never
// on the gateway listener, and removes the file when it stops.
func TestDebugProfileServesOnAUnixSocketWhenAsked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions are not a Windows concept")
	}
	path := filepath.Join(shortProfileDir(t), debugprof.DefaultFileName)
	running := startTestDaemon(t, func(cfg *Config) { cfg.DebugProfileSocket = path })
	if got := running.daemon.DebugProfileSocketPath(); got != path {
		t.Fatalf("DebugProfileSocketPath() = %q, want %q", got, path)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("stat the profiling socket: %v", err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		t.Errorf("the profiling file is %v, want a socket", info.Mode())
	}
	if perm := info.Mode().Perm(); perm != debugprof.SocketPerm {
		t.Errorf("profiling socket mode = %#o, want %#o", perm, debugprof.SocketPerm)
	}
	status, body := profileRequest(t, path, "/debug/pprof/heap")
	if status != http.StatusOK {
		t.Fatalf("heap status = %d, want 200", status)
	}
	reader, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("the heap profile is not a compressed profile: %v", err)
	}
	defer func() { _ = reader.Close() }()
	if raw, err := io.ReadAll(reader); err != nil || len(raw) == 0 {
		t.Errorf("the heap profile is empty: %v", err)
	}
	// The gateway socket serves the daemon API and never a profile, so the two
	// listeners stay apart.
	if status, _ := profileRequest(t, running.socket, "/debug/pprof/heap"); status == http.StatusOK {
		t.Errorf("the gateway socket answered a profile request with %d", status)
	}

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if err := running.daemon.Close(ctx); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("the profiling socket survived the shutdown: %v", err)
	}
}

// TestDaemonRefusesADebugProfileTCPAddress pins that the profiler never
// listens on TCP: a TCP address handed to the config is refused before the
// daemon exists.
func TestDaemonRefusesADebugProfileTCPAddress(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:6060", "localhost:6060", ":6060", "tcp://127.0.0.1:6060", "pprof.sock"} {
		_, err := New(Config{DataDir: t.TempDir(), Version: "test", DebugProfileSocket: addr})
		if err == nil {
			t.Errorf("New(DebugProfileSocket: %q) error = nil, want a refusal", addr)
			continue
		}
		if !strings.Contains(err.Error(), "debug-profile-socket") {
			t.Errorf("New(DebugProfileSocket: %q) error = %v, want it to name the flag", addr, err)
		}
	}
}

// TestRunRejectsABadDebugProfileSocketFlag pins the usage exit code: a
// mistyped profiling address never starts a daemon.
func TestRunRejectsABadDebugProfileSocketFlag(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:6060", "tcp://127.0.0.1:6060", "pprof.sock"} {
		dir := filepath.Join(t.TempDir(), "data")
		var stdout, stderr bytes.Buffer
		code := run([]string{"-data-dir", dir, "-debug-profile-socket", addr}, &stdout, &stderr)
		if code != 2 {
			t.Fatalf("run(-debug-profile-socket %s) = %d, want 2", addr, code)
		}
		if !strings.Contains(stderr.String(), "-debug-profile-socket") {
			t.Errorf("stderr = %q, want it to name the flag", stderr.String())
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("the data directory was created: %v", err)
		}
	}
}

// TestRunServesTheDefaultDebugProfilePath pins the -debug-profile flag: it
// serves the profiler on <data-dir>/debug/pprof.sock, which is the path hc
// debug profile reads without a flag.
func TestRunServesTheDefaultDebugProfilePath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions are not a Windows concept")
	}
	// The data directory is short, so the default profiling socket inside it
	// stays inside the 104 byte limit macOS puts on the path of a socket.
	dir := shortProfileDir(t)
	socket := filepath.Join(shortSocketDir(t), testSocketName)
	exit := make(chan int, 1)
	var logs bytes.Buffer
	go func() {
		exit <- run([]string{
			"-data-dir", dir, "-socket", socket, "-agent", "none", "-managed",
			"-debug-profile",
		}, io.Discard, &logs)
	}()
	local, err := client.NewLocalClient(client.LocalConfig{SocketPath: socket})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = local.Close() }()
	ctx := testContext(t)
	health, err := local.Health(ctx)
	for err != nil && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
		health, err = local.Health(ctx)
	}
	if err != nil {
		t.Fatalf("the daemon never answered: %v (logs: %s)", err, logs.String())
	}
	_ = health
	profilePath := debugprof.DefaultSocketPath(dir)
	if _, err := os.Lstat(profilePath); err != nil {
		t.Fatalf("the default profiling socket is missing: %v", err)
	}
	if status, _ := profileRequest(t, profilePath, "/debug/pprof/goroutine"); status != http.StatusOK {
		t.Fatalf("goroutine status = %d, want 200", status)
	}
	if _, err := local.Call(ctx, client.MethodSystemShutdown, nil); err != nil {
		t.Fatalf("system.shutdown: %v", err)
	}
	select {
	case code := <-exit:
		if code != 0 {
			t.Errorf("exit code = %d", code)
		}
	case <-ctx.Done():
		t.Fatal("the daemon goes on")
	}
	if _, err := os.Lstat(profilePath); !os.IsNotExist(err) {
		t.Errorf("the profiling socket survived the shutdown: %v", err)
	}
}
