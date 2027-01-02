package debugprof

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// shortSocketDir returns a directory whose path is short enough to hold a unix
// socket. macOS caps the path of a socket at 104 bytes, which a temporary
// directory under the default temporary root can exceed.
func shortSocketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "dprof-")
	if err != nil {
		t.Fatalf("create a short directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// socketClient returns an HTTP client that dials one unix socket and never a
// TCP address.
func socketClient(t *testing.T, path string) *http.Client {
	t.Helper()
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", path)
		},
	}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 30 * time.Second}
}

// startServer starts a profiling server on a fresh short socket path.
func startServer(t *testing.T, mutate func(*Options)) *Server {
	t.Helper()
	opts := Options{Path: filepath.Join(shortSocketDir(t), DefaultFileName)}
	if mutate != nil {
		mutate(&opts)
	}
	server, err := New(opts)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := server.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	return server
}

// fetch asks the profiling socket for one path and returns the response.
func fetch(t *testing.T, path, request string) (*http.Response, []byte) {
	t.Helper()
	resp, err := socketClient(t, path).Get("http://unix" + request)
	if err != nil {
		t.Fatalf("GET %s error = %v", request, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", request, err)
	}
	return resp, body
}

// TestNewValidatesTheSocketPath pins that a TCP address never reaches a
// listener: the constructor refuses it before anything binds.
func TestNewValidatesTheSocketPath(t *testing.T) {
	tooLong := filepath.Join(shortSocketDir(t), strings.Repeat("x", 110), "pprof.sock")
	for _, path := range []string{"", "   ", "tcp://127.0.0.1:6060", "127.0.0.1:6060", "localhost:6060", ":6060", "pprof.sock", "unix:///tmp/pprof.sock", tooLong} {
		if _, err := New(Options{Path: path}); err == nil {
			t.Errorf("New(%q) error = nil, want a refusal", path)
		}
	}
	if _, err := New(Options{Path: filepath.Join(shortSocketDir(t), "pprof.sock")}); err != nil {
		t.Errorf("New(absolute path) error = %v, want it accepted", err)
	}
}

func TestCheckSocketPathLength(t *testing.T) {
	cases := []struct {
		goos    string
		length  int
		wantErr bool
	}{
		{goos: "darwin", length: 103, wantErr: false},
		{goos: "darwin", length: 104, wantErr: true},
		{goos: "linux", length: 107, wantErr: false},
		{goos: "linux", length: 108, wantErr: true},
		{goos: "windows", length: 107, wantErr: false},
		{goos: "windows", length: 108, wantErr: true},
		{goos: "freebsd", length: 200, wantErr: false},
	}
	for _, tc := range cases {
		path := "/" + strings.Repeat("a", tc.length-1)
		err := checkSocketPathLength(path, tc.goos)
		if (err != nil) != tc.wantErr {
			t.Errorf("checkSocketPathLength(len=%d, %q) err = %v, wantErr = %v", tc.length, tc.goos, err, tc.wantErr)
		}
	}
}

// TestNewCreatesNothing pins that the constructor alone opens no socket: the
// profiler is off until Start runs, and a daemon that never starts one leaves
// no file behind.
func TestNewCreatesNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions are not a Windows concept")
	}
	path := filepath.Join(shortSocketDir(t), DirName, DefaultFileName)
	server, err := New(Options{Path: path})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("the socket file exists before Start: %v", err)
	}
	if server.Addr() != nil {
		t.Errorf("Addr() = %v before Start, want nil", server.Addr())
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Errorf("the socket directory exists before Start: %v", err)
	}
}

// TestServerListensOnAUnixSocketOnly pins the transport and the permissions of
// the socket: a unix domain socket, never TCP, readable by its owner alone.
func TestServerListensOnAUnixSocketOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions are not a Windows concept")
	}
	server := startServer(t, nil)
	addr := server.Addr()
	if addr == nil {
		t.Fatal("Addr() = nil, want the listening address")
	}
	if got := addr.Network(); got != "unix" {
		t.Fatalf("Addr().Network() = %q, want unix", got)
	}
	info, err := os.Lstat(server.SocketPath())
	if err != nil {
		t.Fatalf("stat the socket: %v", err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		t.Errorf("the socket file is %v, want a socket", info.Mode())
	}
	if perm := info.Mode().Perm(); perm != SocketPerm {
		t.Errorf("socket mode = %#o, want %#o", perm, SocketPerm)
	}
	if info, err := os.Stat(filepath.Dir(server.SocketPath())); err != nil {
		t.Fatalf("stat the socket directory: %v", err)
	} else if perm := info.Mode().Perm(); perm&0o077 != 0 {
		t.Errorf("socket directory mode = %#o, want it reachable by its owner alone", perm)
	}
}

// TestServerServesTheProfiles pins the end-to-end round trip of the socket:
// the heap and goroutine profiles come back as real pprof payloads, the
// goroutine text profile names the goroutines of this process, and a CPU
// profile records for the seconds the request asks for.
func TestServerServesTheProfiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions are not a Windows concept")
	}
	server := startServer(t, nil)

	resp, body := fetch(t, server.SocketPath(), "/debug/pprof/heap")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("heap status = %d, want 200", resp.StatusCode)
	}
	gunzipped := gunzip(t, body)
	if len(gunzipped) == 0 {
		t.Fatal("the heap profile is empty")
	}

	resp, body = fetch(t, server.SocketPath(), "/debug/pprof/goroutine?debug=1")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("goroutine status = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(string(body), "goroutine profile: total") {
		t.Errorf("goroutine profile = %q, want the goroutine text profile", firstBytes(body))
	}

	start := time.Now()
	resp, body = fetch(t, server.SocketPath(), "/debug/pprof/profile?seconds=1")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cpu profile status = %d, want 200", resp.StatusCode)
	}
	if len(gunzip(t, body)) == 0 {
		t.Fatal("the cpu profile is empty")
	}
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Errorf("the cpu profile took %v, want about the second it was asked for", elapsed)
	}

	resp, body = fetch(t, server.SocketPath(), "/debug/pprof/mutex")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mutex profile status = %d, want 200", resp.StatusCode)
	}
	if len(gunzip(t, body)) == 0 {
		t.Fatal("the mutex profile is empty")
	}
}

// TestServerTurnsTheMutexProfileOnAndOff pins that the mutex profile is off
// while nothing serves and is turned back off when the socket closes, so a
// daemon that never asked for a socket never pays for the sampling.
func TestServerTurnsTheMutexProfileOnAndOff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions are not a Windows concept")
	}
	before := runtime.SetMutexProfileFraction(-1)
	if before != 0 {
		t.Skipf("the mutex profile is already sampled at %d in this process", before)
	}
	server, err := New(Options{Path: filepath.Join(shortSocketDir(t), DefaultFileName)})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if got := runtime.SetMutexProfileFraction(-1); got != 0 {
		t.Fatalf("the mutex fraction is %d before Start, want it untouched", got)
	}
	if err := server.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if got := runtime.SetMutexProfileFraction(-1); got != DefaultMutexFraction {
		t.Errorf("the mutex fraction is %d while serving, want %d", got, DefaultMutexFraction)
	}
	if err := server.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if got := runtime.SetMutexProfileFraction(-1); got != 0 {
		t.Errorf("the mutex fraction is %d after Close, want it restored", got)
	}
}

// TestServerServesPprofEndpointsOnly pins that the private mux exposes the
// pprof paths and nothing else, and that the DefaultServeMux of the process is
// never served on the profiling socket.
func TestServerServesPprofEndpointsOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions are not a Windows concept")
	}
	server := startServer(t, nil)
	for _, request := range []string{"/", "/healthz", "/system/health", "/debug/pprof/not-a-profile"} {
		resp, _ := fetch(t, server.SocketPath(), request)
		if resp.StatusCode == http.StatusOK {
			t.Errorf("GET %s status = 200, want it refused", request)
		}
	}
	resp, body := fetch(t, server.SocketPath(), "/debug/pprof/")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("index status = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(string(body), "Types of profiles available") {
		t.Errorf("index = %q, want the pprof index", firstBytes(body))
	}
}

// TestServerRemovesItsSocketOnClose pins the cleanup: the socket file is gone
// after Close and a second server takes the same path over.
func TestServerRemovesItsSocketOnClose(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions are not a Windows concept")
	}
	path := filepath.Join(shortSocketDir(t), DefaultFileName)
	first, err := New(Options{Path: path})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := first.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("the socket file is still there after Close: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Errorf("the second Close() error = %v, want it idempotent", err)
	}
	second, err := New(Options{Path: path})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := second.Start(); err != nil {
		t.Fatalf("the path was not released: %v", err)
	}
	defer func() { _ = second.Close() }()
}

// TestServerRefusesALiveSocket pins that a second profiler never takes over a
// socket another process is serving.
func TestServerRefusesALiveSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions are not a Windows concept")
	}
	path := filepath.Join(shortSocketDir(t), DefaultFileName)
	first, err := New(Options{Path: path})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := first.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer func() { _ = first.Close() }()
	second, err := New(Options{Path: path})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	err = second.Start()
	if err == nil {
		t.Fatal("Start() error = nil, want a refusal while the socket is served")
	}
	if !errors.Is(err, ErrSocketInUse) {
		t.Errorf("Start() error = %v, want ErrSocketInUse", err)
	}
}

// TestServerRefusesADirectoryOthersReach pins the directory rule: a socket in
// a directory group or others may enter is refused, so another user of the
// computer cannot replace the socket with a listener of their own.
func TestServerRefusesADirectoryOthersReach(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions are not a Windows concept")
	}
	open := shortSocketDir(t)
	if err := os.Chmod(open, 0o755); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	server, err := New(Options{Path: filepath.Join(open, DefaultFileName)})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	err = server.Start()
	if err == nil {
		_ = server.Close()
		t.Fatal("Start() error = nil, want a refusal for a world-readable directory")
	}
	if !strings.Contains(err.Error(), "0755") {
		t.Errorf("Start() error = %v, want it to name the directory mode", err)
	}
	if _, err := os.Lstat(filepath.Join(open, DefaultFileName)); !os.IsNotExist(err) {
		t.Errorf("a socket was created anyway: %v", err)
	}
	// A sticky shared directory such as /tmp is accepted: it keeps another user
	// from replacing the socket file, and the file itself is 0600.
	sticky := shortSocketDir(t)
	if err := os.Chmod(sticky, 0o755|os.ModeSticky); err != nil {
		t.Fatalf("chmod the sticky directory: %v", err)
	}
	shared, err := New(Options{Path: filepath.Join(sticky, DefaultFileName)})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := shared.Start(); err != nil {
		t.Fatalf("Start() error = %v, want a sticky directory accepted", err)
	}
	if err := shared.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

// TestServerRefusesAFileItWouldReplace pins that a regular file at the socket
// path is never deleted to make room for the socket.
func TestServerRefusesAFileItWouldReplace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions are not a Windows concept")
	}
	dir := shortSocketDir(t)
	path := filepath.Join(dir, DefaultFileName)
	if err := os.WriteFile(path, []byte("not a socket"), 0o600); err != nil {
		t.Fatalf("write the blocking file: %v", err)
	}
	server, err := New(Options{Path: path})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := server.Start(); err == nil {
		_ = server.Close()
		t.Fatal("Start() error = nil, want a refusal to replace a regular file")
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the file was removed: %v", err)
	}
}

// TestProfilePath pins the request path of every kind and the refusal of the
// kinds this package does not serve.
func TestProfilePath(t *testing.T) {
	cases := []struct {
		kind    string
		seconds int
		want    string
	}{
		{KindCPU, 5, "/debug/pprof/profile?seconds=5"},
		{KindCPU, 0, "/debug/pprof/profile?seconds=30"},
		{"CPU", 2, "/debug/pprof/profile?seconds=2"},
		{KindHeap, 0, "/debug/pprof/heap"},
		{KindGoroutine, 0, "/debug/pprof/goroutine"},
		{KindMutex, 0, "/debug/pprof/mutex"},
	}
	for _, tc := range cases {
		got, err := ProfilePath(tc.kind, tc.seconds)
		if err != nil {
			t.Errorf("ProfilePath(%q, %d) error = %v", tc.kind, tc.seconds, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ProfilePath(%q, %d) = %q, want %q", tc.kind, tc.seconds, got, tc.want)
		}
	}
	if _, err := ProfilePath("trace", 0); err == nil {
		t.Error("ProfilePath(trace) error = nil, want a refusal")
	}
}

// TestDefaultSocketPath pins the path a data directory holds, which the hc CLI
// derives the same way.
func TestDefaultSocketPath(t *testing.T) {
	got := DefaultSocketPath("/data/honeycomb")
	want := filepath.Join("/data/honeycomb", DirName, DefaultFileName)
	if got != want {
		t.Errorf("DefaultSocketPath() = %q, want %q", got, want)
	}
}

// gunzip decompresses a pprof payload, which the runtime writes compressed,
// and fails the test when the payload is not a profile at all.
func gunzip(t *testing.T, body []byte) []byte {
	t.Helper()
	reader, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("the payload is not a compressed profile: %v", err)
	}
	defer func() { _ = reader.Close() }()
	raw, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("decompress the profile: %v", err)
	}
	return raw
}

// firstBytes trims a payload for a failure message.
func firstBytes(body []byte) string {
	if len(body) > 200 {
		return string(body[:200])
	}
	return string(body)
}
