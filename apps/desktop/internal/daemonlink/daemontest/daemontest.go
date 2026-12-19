// Package daemontest builds and runs a real honeycombd for end-to-end tests
// of the Studio: a fresh data directory, a short unix socket path and the
// daemon binary built from the workspace. The desktop module never imports
// the daemon; it only runs the binary, the same way a user does.
package daemontest

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

// daemonPackage is the import path of the daemon command.
const daemonPackage = "github.com/smile-minecraft/HoneyComb/honeycomb/cmd/honeycombd"

var (
	buildOnce sync.Once
	buildPath string
	buildErr  error
)

// Binary builds honeycombd once per test process and returns its path. It
// skips the test when the go tool or the workspace is not available.
func Binary(t testing.TB) string {
	t.Helper()
	buildOnce.Do(func() {
		goTool, err := exec.LookPath("go")
		if err != nil {
			buildErr = fmt.Errorf("go tool not found: %w", err)
			return
		}
		dir, err := os.MkdirTemp("", "hcd-bin-")
		if err != nil {
			buildErr = err
			return
		}
		name := "honeycombd"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		buildPath = filepath.Join(dir, name)
		cmd := exec.Command(goTool, "build", "-o", buildPath, daemonPackage)
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Run(); err != nil {
			buildErr = fmt.Errorf("build honeycombd: %v\n%s", err, out.String())
		}
	})
	if buildErr != nil {
		t.Skipf("honeycombd is not buildable here: %v", buildErr)
	}
	return buildPath
}

// Daemon is one running honeycombd.
type Daemon struct {
	DataDir string
	Socket  string
	cmd     *exec.Cmd
	out     *bytes.Buffer
	done    chan struct{}
}

// Start runs a honeycombd in a fresh data directory and waits until its unix
// socket accepts connections. The daemon stops when the test ends.
func Start(t testing.TB) *Daemon {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the end-to-end daemon tests use a unix socket")
	}
	binary := Binary(t)
	dataDir := t.TempDir()
	socketDir, err := os.MkdirTemp("", "hcs-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	return StartIn(t, binary, dataDir, filepath.Join(socketDir, "hc.sock"))
}

// StartIn runs a honeycombd over an existing data directory and socket path.
func StartIn(t testing.TB, binary, dataDir, socket string) *Daemon {
	t.Helper()
	cmd := exec.Command(binary, "-data-dir", dataDir, "-socket", socket)
	cmd.Env = append(os.Environ(), "HONEYCOMB_DATA_DIR="+dataDir, "HONEYCOMB_SOCKET="+socket)
	out := &bytes.Buffer{}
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
	deadline := time.Now().Add(20 * time.Second)
	for {
		conn, err := net.DialTimeout("unix", socket, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return d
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
}

// Stop asks the daemon to shut down and waits for it.
func (d *Daemon) Stop() {
	select {
	case <-d.done:
		return
	default:
	}
	_ = d.cmd.Process.Signal(os.Interrupt)
	select {
	case <-d.done:
	case <-time.After(10 * time.Second):
		_ = d.cmd.Process.Kill()
		<-d.done
	}
}

// Output reports what the daemon printed.
func (d *Daemon) Output() string { return d.out.String() }

// Context is a bounded context for one test step.
func Context(t testing.TB) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	return ctx
}
