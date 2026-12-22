// Package daemontest builds and runs a real honeycombd for the end-to-end tests
// of the mobile companion: a fresh data directory, a short unix socket path, an
// optional loopback remote listener and the daemon binary built from the
// workspace.
//
// The mobile module never imports the daemon; like the desktop link tests it
// only runs the binary, the way a phone reaches a real broker over the network.
// This is the lean copy of the desktop helper: the phone tests need the daemon
// binary, a socket and a listener, nothing else.
package daemontest

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// outputBuffer collects what one daemon prints. The daemon writes from the
// goroutines of os/exec while the test reads the same buffer to learn the
// listener address, so every access takes the lock.
type outputBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write appends one chunk of daemon output.
func (b *outputBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// String returns what the daemon printed so far.
func (b *outputBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// daemonPackage is the import path of the daemon command.
const daemonPackage = "github.com/smile-minecraft/HoneyComb/honeycomb/cmd/honeycombd"

// sharedDir is the single directory under the system temp dir that holds the
// test binaries, so the suite does not leak one directory per process.
const sharedDir = "hc-mobile-bin"

var (
	buildOnce sync.Once
	buildPath string
	buildErr  error
)

// Binary builds honeycombd once per test process and returns its path. The
// build goes to the shared temp directory under the hash of the workspace, so
// two worktrees never run the daemon of each other, and it is renamed into
// place atomically so a parallel suite never sees a half-written binary.
func Binary(t testing.TB) string {
	t.Helper()
	buildOnce.Do(func() {
		buildPath, buildErr = buildBinary()
	})
	if buildErr != nil {
		t.Skipf("honeycombd is not buildable here: %v", buildErr)
	}
	return buildPath
}

// buildBinary builds honeycombd into the shared directory.
func buildBinary() (string, error) {
	goTool, err := exec.LookPath("go")
	if err != nil {
		return "", fmt.Errorf("go tool not found: %w", err)
	}
	directory, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if out, err := exec.Command(goTool, "env", "GOWORK").Output(); err == nil && len(bytes.TrimSpace(out)) > 0 {
		directory = string(bytes.TrimSpace(out))
	}
	dir := filepath.Join(os.TempDir(), sharedDir, fmt.Sprintf("%x", sha256.Sum256([]byte(directory)))[:12])
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, "honeycombd-*.tmp")
	if err != nil {
		return "", err
	}
	path := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	final := filepath.Join(dir, "honeycombd")
	if runtime.GOOS == "windows" {
		final += ".exe"
	}
	cmd := exec.Command(goTool, "build", "-o", path, daemonPackage)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("build honeycombd: %v\n%s", err, out.String())
	}
	// The placeholder was created with the private mode of os.CreateTemp and the
	// go tool keeps the mode of an existing output file, so restore the execute
	// bits before the binary becomes visible under its final name.
	if err := os.Chmod(path, 0o755); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	if err := os.Rename(path, final); err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("install honeycombd: %w", err)
	}
	return final, nil
}

// Config describes one daemon the test starts.
type Config struct {
	// DataDir is the data directory of the daemon. Empty selects a fresh one.
	DataDir string
	// Socket is the unix socket to serve. Empty selects a short path in a fresh
	// directory, because a macOS socket path is limited to 104 bytes.
	Socket string
	// Addr is the authenticated loopback listener, for example 127.0.0.1:0 to
	// let the system pick a free port. Empty serves the local socket only.
	Addr string
}

// Daemon is one running honeycombd.
type Daemon struct {
	DataDir string
	Socket  string
	// Addr is the address the authenticated listener serves on, empty when the
	// daemon was started without one.
	Addr string

	cmd  *exec.Cmd
	out  *outputBuffer
	done chan struct{}
}

// Start runs a honeycombd in a fresh data directory and waits until its unix
// socket accepts connections. The daemon stops when the test ends.
func Start(t testing.TB, cfg Config) *Daemon {
	t.Helper()
	binary := Binary(t)
	if cfg.DataDir == "" {
		cfg.DataDir = t.TempDir()
	}
	if cfg.Socket == "" {
		socketDir, err := os.MkdirTemp("", "hcm-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
		cfg.Socket = filepath.Join(socketDir, "hc.sock")
	}
	return StartIn(t, binary, cfg)
}

// StartIn runs a honeycombd over an existing data directory, socket path and
// listener configuration, which is what a restart test needs.
func StartIn(t testing.TB, binary string, cfg Config) *Daemon {
	t.Helper()
	dataDir, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	socket, err := filepath.Abs(cfg.Socket)
	if err != nil {
		t.Fatal(err)
	}
	// Without an agent, a test never starts a coding agent that happens to be
	// installed on the machine, and never spends anyone's model allowance. The
	// keychain of whoever runs the tests is not touched either.
	args := []string{"-data-dir", dataDir, "-socket", socket, "-agent", "none", "-credential-key", "file"}
	if cfg.Addr != "" {
		args = append(args, "-addr", cfg.Addr)
	}
	cmd := exec.Command(binary, args...)
	cmd.Env = append(os.Environ(), "HONEYCOMB_DATA_DIR="+dataDir, "HONEYCOMB_SOCKET="+socket)
	out := &outputBuffer{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatalf("start honeycombd: %v", err)
	}
	d := &Daemon{DataDir: dataDir, Socket: socket, cmd: cmd, out: out, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(d.done)
	}()
	t.Cleanup(d.Stop)
	deadline := time.Now().Add(30 * time.Second)
	for {
		conn, dialErr := net.DialTimeout("unix", socket, 200*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			break
		}
		select {
		case <-d.done:
			t.Fatalf("honeycombd exited before serving: %s", out.String())
		default:
		}
		if time.Now().After(deadline) {
			d.Stop()
			t.Fatalf("honeycombd socket %s never became ready: %s", socket, out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if cfg.Addr != "" {
		d.Addr = d.listenAddress(t)
	}
	return d
}

// listenAddress reads the address the authenticated listener bound from the
// line honeycombd prints once it serves, which is how a test that asked for
// port zero learns the port the system picked.
func (d *Daemon) listenAddress(t testing.TB) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		for _, line := range strings.Split(d.out.String(), "\n") {
			const marker = "authenticated listener on "
			if at := strings.Index(line, marker); at >= 0 {
				return strings.TrimSpace(line[at+len(marker):])
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("honeycombd printed no listener address: %s", d.out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Stop asks the daemon to shut down and waits for it. It is safe to call twice,
// so a test can restart the daemon in the same data directory.
func (d *Daemon) Stop() {
	select {
	case <-d.done:
		return
	default:
	}
	if runtime.GOOS == "windows" {
		// Windows cannot deliver os.Interrupt to another process; Kill ends the
		// daemon at once and the next start takes over its stale socket file.
		_ = d.cmd.Process.Kill()
	} else {
		_ = d.cmd.Process.Signal(os.Interrupt)
	}
	select {
	case <-d.done:
	case <-time.After(10 * time.Second):
		_ = d.cmd.Process.Kill()
		<-d.done
	}
}

// Output reports what the daemon printed.
func (d *Daemon) Output() string { return d.out.String() }
