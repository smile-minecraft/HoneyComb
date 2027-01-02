package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// The environment overrides the daemon discovery consults.
const (
	// envDataDir overrides the honeycombd data directory.
	envDataDir = "HONEYCOMB_DATA_DIR"
	// envDaemonBin points at a honeycombd executable.
	envDaemonBin = "HONEYCOMBD_BIN"
)

// helperDir is the directory of the packaged helper programs among the
// resources of the app.
const helperDir = "bin"

// daemonLogName is the file an auto-started honeycombd appends its output to.
const daemonLogName = "honeycombd.log"

const (
	// daemonHeadStart is how long the window waits for the daemon before it
	// opens, so that it usually opens with its content.
	daemonHeadStart = 1500 * time.Millisecond
	// daemonRestartPeriod is how long a daemon that ends at once is started
	// again.
	daemonRestartPeriod = 5 * time.Second
	// daemonRestartPause is the least time between two starts.
	daemonRestartPause = 500 * time.Millisecond
	// daemonPollInterval is the pause between two looks for a daemon.
	daemonPollInterval = 100 * time.Millisecond
)

// resolveDataDir returns the data directory honeycombd reads and writes: the
// -data-dir flag, then HONEYCOMB_DATA_DIR, then ~/.honeycomb.
func resolveDataDir(flagValue string) string {
	if dir := strings.TrimSpace(flagValue); dir != "" {
		return dir
	}
	if dir := strings.TrimSpace(os.Getenv(envDataDir)); dir != "" {
		return dir
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".honeycomb")
	}
	return filepath.Join(os.TempDir(), "honeycomb")
}

// daemonBinaryName is the honeycombd executable name on this system.
func daemonBinaryName() string {
	if runtime.GOOS == "windows" {
		return "honeycombd.exe"
	}
	return "honeycombd"
}

// findHoneycombd looks for the honeycombd packaged with this executable, then
// in HONEYCOMBD_BIN and finally on PATH.
func findHoneycombd() string {
	dir := ""
	if exe, err := os.Executable(); err == nil {
		dir = filepath.Dir(exe)
	}
	return findHoneycombdIn(dir, os.Getenv, exec.LookPath)
}

// packagedHoneycombd returns the honeycombd that belongs to a Studio in exeDir:
// beside it, or among the resources of the package, which are in
// Contents/Resources of a macOS app and beside the executable elsewhere.
func packagedHoneycombd(exeDir string) string {
	if strings.TrimSpace(exeDir) == "" {
		return ""
	}
	for _, dir := range []string{exeDir, filepath.Join(exeDir, "..", "Resources", helperDir), filepath.Join(exeDir, helperDir)} {
		if candidate := filepath.Join(dir, daemonBinaryName()); isExecutableFile(candidate) {
			return candidate
		}
	}
	return ""
}

// findHoneycombdIn is findHoneycombd with its environment passed in, so a test
// can point it at a temporary directory without touching the real machine.
func findHoneycombdIn(exeDir string, getenv func(string) string, lookPath func(string) (string, error)) string {
	if packaged := packagedHoneycombd(exeDir); packaged != "" {
		return packaged
	}
	if configured := strings.TrimSpace(getenv(envDaemonBin)); configured != "" && isExecutableFile(configured) {
		return configured
	}
	if lookPath != nil {
		if found, err := lookPath(daemonBinaryName()); err == nil && found != "" {
			return found
		}
	}
	return ""
}

// isExecutableFile reports whether path names a regular executable file.
// Windows has no executable bit; there the name decides.
func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Ext(path), ".exe")
	}
	return info.Mode().Perm()&0o111 != 0
}

// daemonLogPath is the log file an auto-started honeycombd appends its output
// to, so a failed start can be read back later.
func daemonLogPath(dataDir string) string {
	return filepath.Join(dataDir, daemonLogName)
}

// startDaemon launches honeycombd in its own process group, with its output
// appended to the data directory log, so the daemon keeps running after
// Studio's window is hidden to the menu bar. The returned channel closes when
// the daemon ends.
func startDaemon(binary, dataDir string) (<-chan struct{}, error) {
	if strings.TrimSpace(binary) == "" {
		return nil, errors.New("no honeycombd executable to start")
	}
	if err := client.MakeDataDir(dataDir); err != nil {
		return nil, fmt.Errorf("create the honeycomb data directory: %w", err)
	}
	socket, err := daemonSocketPath(dataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve the honeycomb socket path: %w", err)
	}
	if err := client.CheckSocketPathLength(socket); err != nil {
		return nil, err
	}
	log, err := os.OpenFile(daemonLogPath(dataDir), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open the honeycombd log: %w", err)
	}
	defer log.Close()
	cmd := exec.Command(binary, "-data-dir", dataDir, "-managed")
	cmd.Stdout = log
	cmd.Stderr = log
	detachProcess(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start honeycombd: %w", err)
	}
	// The daemon may outlive Studio, so its exit is reaped on a goroutine
	// rather than waited for.
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_ = cmd.Wait()
	}()
	return ended, nil
}

// daemonStarter brings the daemon of a data directory up. It remembers the one
// it started, so that asking again waits for that one.
type daemonStarter struct {
	dataDir string
	// version is the one the daemon has to have; empty takes any. A daemon of
	// another version that an earlier Studio left behind is replaced.
	version string
	// mu lets one attempt run at a time and guards the fields below.
	mu sync.Mutex
	// ended closes when the started daemon ends; nil before the first start.
	ended <-chan struct{}
}

// connect returns a link to the daemon, starting one when none answers, and
// waits for it until ctx is done. A daemon that gives up right away is started
// again for a while: the one before it may still hold the data directory on its
// way out. One that still answers on its way out is waited for.
func (d *daemonStarter) connect(ctx context.Context) (*daemonlink.Link, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	began, started := time.Now(), time.Time{}
	for {
		link, reason := discoverDaemon(options{dataDir: d.dataDir})
		if link != nil {
			if d.running() || !d.outdated(link) {
				return link, nil
			}
			reason = "another version is still ending"
			askToEnd(link)
			_ = link.Close()
		}
		switch {
		case daemonAnswers(d.dataDir):
			// It is ending, or starting: either way another one can not run.
			began = time.Now()
		case time.Since(started) < daemonRestartPause:
		case d.ended == nil || (isClosed(d.ended) && time.Since(began) < daemonRestartPeriod):
			binary := findHoneycombd()
			if binary == "" {
				return nil, fmt.Errorf("no honeycombd executable found beside Studio, in %s or on PATH", envDaemonBin)
			}
			ended, err := startDaemon(binary, d.dataDir)
			if err != nil {
				return nil, err
			}
			d.ended, started = ended, time.Now()
		case isClosed(d.ended):
			return nil, fmt.Errorf("honeycombd ended right after it started. Its log is %s", daemonLogPath(d.dataDir))
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("honeycombd does not answer yet: %s. Its log is %s", reason, daemonLogPath(d.dataDir))
		case <-time.After(daemonPollInterval):
		}
	}
}

// running reports whether the daemon this starter started still runs.
func (d *daemonStarter) running() bool { return d.ended != nil && !isClosed(d.ended) }

// outdated reports whether a Studio of another version started the daemon.
func (d *daemonStarter) outdated(link *daemonlink.Link) bool {
	if d.version == "" {
		return false
	}
	own, health, ok := managedDaemon(link.Address())
	if !ok {
		return false
	}
	_ = own.Close()
	return health.Version != d.version
}

// askToEnd asks a daemon to end and does not wait for it.
func askToEnd(link *daemonlink.Link) {
	ctx, cancel := context.WithTimeout(context.Background(), autoProbeTimeout)
	defer cancel()
	if err := link.Shutdown(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "honeycomb-studio: stop honeycombd: %v\n", err)
	}
}

// daemonAnswers reports whether a daemon is on the socket of the data
// directory, in whatever state.
func daemonAnswers(dataDir string) bool {
	socket, err := daemonSocketPath(dataDir)
	if err != nil || client.CheckSocketPathLength(socket) != nil {
		return false
	}
	link, err := daemonlink.Dial(app.Endpoint{SocketPath: socket}, autoProbeTimeout)
	if err != nil {
		return false
	}
	defer func() { _ = link.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), autoProbeTimeout)
	defer cancel()
	_, err = link.Health(ctx)
	return err == nil
}

func daemonSocketPath(dataDir string) (string, error) {
	socket := strings.TrimSpace(os.Getenv("HONEYCOMB_SOCKET"))
	if socket == "" {
		socket = filepath.Join(dataDir, "honeycombd.sock")
	}
	return filepath.Abs(socket)
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
