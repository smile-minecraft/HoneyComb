// Package daemontest builds and runs a real honeycombd for end-to-end tests
// of the Studio: a fresh data directory, a short unix socket path and the
// daemon binary built from the workspace. The desktop module never imports
// the daemon; it only runs the binary, the same way a user does.
package daemontest

import (
	"bytes"
	"context"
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

// daemonPackage is the import path of the daemon command.
const daemonPackage = "github.com/smile-minecraft/HoneyComb/honeycomb/cmd/honeycombd"

const (
	// sharedDir is the single directory under the system temp dir that holds
	// the test binaries, so the suites no longer leak one directory per process.
	sharedDir = "hcd-bin"
	// binaryName is the file name of the built daemon, without the extension.
	binaryName = "honeycombd"
	// staleTempAge is how old a leftover build file must be before it is
	// swept, so a sweep never removes the output of a running build.
	staleTempAge = time.Hour
	// unusedAge is how long a checkout may go without building or running its
	// binary before a later build sweeps its directory. Every build and every use
	// dates the directory, so only checkouts nobody tests any more are swept.
	unusedAge = 6 * time.Hour
)

var (
	buildOnce sync.Once
	buildPath string
	buildErr  error
)

// Binary builds honeycombd once per test process and returns its path. It
// skips the test when the go tool or the workspace is not available.
//
// Every test process still rebuilds the daemon, which the go build cache makes
// cheap and which keeps a stale binary from outliving an edit. The result goes
// to <temp dir>/hcd-bin/<workspace>/honeycombd, one directory per checkout so
// two worktrees never run the daemon of each other, built into a unique
// temporary file in that directory and renamed over the final path once the
// build succeeds, so parallel suites never observe a half-written binary and
// never pile up directories behind them.
func Binary(t testing.TB) string {
	t.Helper()
	buildOnce.Do(func() {
		buildPath, buildErr = buildSharedBinary()
	})
	if buildErr != nil {
		t.Skipf("honeycombd is not buildable here: %v", buildErr)
	}
	touchBinary(buildPath)
	return buildPath
}

// buildSharedBinary builds honeycombd into the shared directory and returns
// the path of the installed binary. The build sweeps the directories nobody
// used for unusedAge and dates its own, so the shared directory only ever holds
// the binaries of the checkouts that are still in use.
func buildSharedBinary() (string, error) {
	goTool, err := exec.LookPath("go")
	if err != nil {
		return "", fmt.Errorf("go tool not found: %w", err)
	}
	shared := filepath.Join(os.TempDir(), sharedDir)
	workspace, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if out, err := exec.Command(goTool, "env", "GOWORK").Output(); err == nil && len(bytes.TrimSpace(out)) > 0 {
		workspace = string(bytes.TrimSpace(out))
	}
	dir := workspaceDir(shared, workspace)
	removeUnusedWorkspaces(shared)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	touchDir(dir)
	removeStaleTemps(dir)
	name := binaryName
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	final := filepath.Join(dir, name)
	tmp, err := reserveBuildPath(dir)
	if err != nil {
		return "", err
	}
	cmd := exec.Command(goTool, "build", "-o", tmp, daemonPackage)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		removeTemp(tmp)
		return "", fmt.Errorf("build honeycombd: %v\n%s", err, out.String())
	}
	// The placeholder was created with the private mode of os.CreateTemp and
	// the go tool keeps the mode of an existing output file, so restore the
	// execute bits before the binary becomes visible under its final name.
	if err := os.Chmod(tmp, 0o755); err != nil {
		removeTemp(tmp)
		return "", err
	}
	// Renaming over the final path swaps the inode atomically: suites that are
	// already running the previous binary keep their open file.
	if err := os.Rename(tmp, final); err != nil {
		removeTemp(tmp)
		return "", fmt.Errorf("install honeycombd: %w", err)
	}
	return final, nil
}

// workspaceDir is where the binary of one checkout lives under shared.
func workspaceDir(shared, workspace string) string {
	return filepath.Join(shared, fmt.Sprintf("%x", sha256.Sum256([]byte(workspace)))[:12])
}

// removeUnusedWorkspaces drops the directories of checkouts that built nothing
// and ran nothing for unusedAge, then dates the shared directory itself so it
// carries the time of the last use. A directory another process is running a
// binary from cannot be removed on Windows: that failure is ignored and the
// directory stays until a later sweep. It is housekeeping only, so failures are
// ignored.
func removeUnusedWorkspaces(shared string) {
	entries, err := os.ReadDir(shared)
	if err != nil {
		return
	}
	now := time.Now()
	cutoff := now.Add(-unusedAge)
	for _, entry := range entries {
		// Every build renames a file into its directory and every use dates it,
		// so the time of a directory is the time it was last used.
		if info, err := entry.Info(); err == nil && entry.IsDir() && info.ModTime().Before(cutoff) {
			_ = os.RemoveAll(filepath.Join(shared, entry.Name()))
		}
	}
	_ = os.Chtimes(shared, now, now)
}

// touchBinary dates the directory of the installed binary and the shared
// directory above it, so another test process sweeping the shared directory
// sees this checkout in use. It is housekeeping only, so failures are ignored.
func touchBinary(path string) {
	dir := filepath.Dir(path)
	touchDir(dir)
	touchDir(filepath.Dir(dir))
}

// touchDir dates dir. It is housekeeping only, so failures are ignored.
func touchDir(dir string) {
	now := time.Now()
	_ = os.Chtimes(dir, now, now)
}

// reserveBuildPath creates a unique, unused name in dir for one build output
// and returns its path. The file exists so two processes cannot pick the same
// name; the go tool truncates and rewrites it.
func reserveBuildPath(dir string) (string, error) {
	file, err := os.CreateTemp(dir, binaryName+"-*.tmp")
	if err != nil {
		return "", err
	}
	path := file.Name()
	if err := file.Close(); err != nil {
		removeTemp(path)
		return "", err
	}
	return path, nil
}

// removeStaleTemps deletes leftover build files in dir that are older than
// staleTempAge. It is housekeeping only, so failures are ignored.
func removeStaleTemps(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-staleTempAge)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, binaryName+"-") || !strings.HasSuffix(name, ".tmp") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		removeTemp(filepath.Join(dir, name))
	}
}

// removeTemp drops a build file that never became the installed binary.
func removeTemp(path string) {
	if path == "" {
		return
	}
	_ = os.Remove(path)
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
	binary := Binary(t)
	dataDir := t.TempDir()
	socketDir, err := os.MkdirTemp("", "hcs-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	return StartIn(t, binary, dataDir, filepath.Join(socketDir, "hc.sock"))
}

// StartIn runs a honeycombd over an existing data directory and socket path,
// with extra flags after the usual ones.
func StartIn(t testing.TB, binary, dataDir, socket string, flags ...string) *Daemon {
	t.Helper()
	// Without an agent, a test never starts a coding agent that happens to be
	// installed on the machine, and never spends anyone's model allowance. The
	// short PATH keeps those agents out of the list the daemon reports, and TERM
	// keeps the daemon from asking the login shell for a longer one. The keychain
	// of whoever runs the tests is not touched either.
	cmd := exec.Command(binary, append([]string{"-data-dir", dataDir, "-socket", socket, "-agent", "none", "-credential-key", "file"}, flags...)...)
	cmd.Env = append(os.Environ(), "HONEYCOMB_DATA_DIR="+dataDir, "HONEYCOMB_SOCKET="+socket,
		"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "TERM=dumb")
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

// Kill ends the daemon without giving it a chance to clean up, as a crash does.
func (d *Daemon) Kill() {
	_ = d.cmd.Process.Kill()
	<-d.done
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
