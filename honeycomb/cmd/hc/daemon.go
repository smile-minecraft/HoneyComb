package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// probeTimeout bounds the check that asks whether a daemon already serves a
// socket.
const probeTimeout = time.Second

// startConfig is the configuration hc start validates and hands to honeycombd.
type startConfig struct {
	DataDir  string
	Socket   string
	Database string
	Address  string
}

// cmdStart implements hc start. Without --check it spawns honeycombd and waits
// for it, reporting the exit code of the child.
func (c *cli) cmdStart(args []string) int {
	fs := flag.NewFlagSet("hc start", flag.ContinueOnError)
	dataDir := fs.String("data-dir", c.dataDir(), "data directory of the daemon")
	socket := fs.String("socket", "", "unix socket to serve")
	db := fs.String("db", "", "HiveWork database file")
	addr := fs.String("addr", "", "optional authenticated loopback TCP listener")
	check := fs.Bool("check", false, "validate the configuration and exit without serving")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("start takes no positional argument")
	}

	socketPath := *socket
	if strings.TrimSpace(socketPath) == "" {
		socketPath = c.lookupEnv(socketEnv)
	}
	cfg, err := resolveStartConfig(*dataDir, socketPath, *db, *addr)
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	if err := c.checkStartConfig(cfg); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	if *check {
		c.printStartPlan(cfg, "", true)
		return exitOK
	}

	binary, err := c.resolveDaemonBinary()
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	c.printStartPlan(cfg, binary, false)
	code, err := c.startDaemon(context.Background(), binary, buildDaemonArgs(cfg))
	if err != nil {
		c.errorf("start %s: %v", binary, err)
		return exitError
	}
	if code != exitOK {
		c.errorf("%s exited with code %d", binary, code)
		return exitError
	}
	return exitOK
}

// resolveStartConfig fills the defaults of the daemon paths.
func resolveStartConfig(dataDir, socket, db, addr string) (startConfig, error) {
	trimmedDir := strings.TrimSpace(dataDir)
	if trimmedDir == "" {
		return startConfig{}, errors.New("a data directory is required")
	}
	absDir, err := filepath.Abs(trimmedDir)
	if err != nil {
		return startConfig{}, fmt.Errorf("resolve the data directory: %w", err)
	}
	cfg := startConfig{DataDir: absDir, Address: strings.TrimSpace(addr)}
	cfg.Socket = filepath.Join(absDir, socketFileName)
	if trimmedSocket := strings.TrimSpace(socket); trimmedSocket != "" {
		absSocket, err := filepath.Abs(trimmedSocket)
		if err != nil {
			return startConfig{}, fmt.Errorf("resolve the socket path: %w", err)
		}
		cfg.Socket = absSocket
	}
	cfg.Database = filepath.Join(absDir, databaseFileName)
	if trimmedDB := strings.TrimSpace(db); trimmedDB != "" {
		absDB, err := filepath.Abs(trimmedDB)
		if err != nil {
			return startConfig{}, fmt.Errorf("resolve the database path: %w", err)
		}
		cfg.Database = absDB
	}
	return cfg, nil
}

// checkStartConfig refuses a configuration that cannot serve. It creates the
// data directory, which is what the daemon does anyway, so the remaining checks
// run against real paths.
func (c *cli) checkStartConfig(cfg startConfig) error {
	if err := client.MakeDataDir(cfg.DataDir); err != nil {
		return fmt.Errorf("prepare the data directory %s: %w", cfg.DataDir, err)
	}
	if err := client.CheckSocketPathLength(cfg.Socket); err != nil {
		return err
	}
	info, err := os.Stat(cfg.DataDir)
	if err != nil {
		return fmt.Errorf("inspect %s: %w", cfg.DataDir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", cfg.DataDir)
	}
	if dbDir := filepath.Dir(cfg.Database); dbDir != "" {
		if _, err := os.Stat(dbDir); err != nil {
			return fmt.Errorf("the database directory %s is not usable: %w", dbDir, err)
		}
	}
	if socketDir := filepath.Dir(cfg.Socket); socketDir != "" {
		if _, err := os.Stat(socketDir); err != nil {
			return fmt.Errorf("the socket directory %s is not usable: %w", socketDir, err)
		}
	}
	if cfg.Address != "" {
		// The daemon refuses a non-loopback address; refusing it here keeps the
		// failure on the command the human typed.
		if err := gateway.ValidateListenAddr(gateway.ListenConfig{Addr: cfg.Address}); err != nil {
			return fmt.Errorf("refusing %s: %w", cfg.Address, err)
		}
	}
	if c.probeSocket(cfg.Socket) {
		return fmt.Errorf("a daemon is already serving on %s", cfg.Socket)
	}
	return nil
}

// printStartPlan reports the resolved configuration.
func (c *cli) printStartPlan(cfg startConfig, binary string, checkOnly bool) {
	if checkOnly {
		fmt.Fprintln(c.stdout, "configuration ok, not started")
	} else {
		fmt.Fprintf(c.stdout, "starting honeycombd on unix://%s\n", cfg.Socket)
	}
	fmt.Fprintf(c.stdout, "  data dir  %s\n", cfg.DataDir)
	fmt.Fprintf(c.stdout, "  socket    unix://%s\n", cfg.Socket)
	fmt.Fprintf(c.stdout, "  database  %s\n", cfg.Database)
	if cfg.Address == "" {
		fmt.Fprintln(c.stdout, "  address   not enabled")
	} else {
		fmt.Fprintf(c.stdout, "  address   %s (device tokens required)\n", cfg.Address)
	}
	if binary != "" {
		fmt.Fprintf(c.stdout, "  daemon    %s\n", binary)
	}
}

// buildDaemonArgs renders the configuration as honeycombd flags.
func buildDaemonArgs(cfg startConfig) []string {
	args := []string{
		"--data-dir", cfg.DataDir,
		"--socket", cfg.Socket,
		"--db", cfg.Database,
	}
	if cfg.Address != "" {
		args = append(args, "--addr", cfg.Address)
	}
	return args
}

// resolveDaemonBinary finds the honeycombd executable.
func (c *cli) resolveDaemonBinary() (string, error) {
	if c.findDaemon != nil {
		return c.findDaemon()
	}
	return findDaemonBinary()
}

// probeSocket reports whether a daemon answers on the socket.
func (c *cli) probeSocket(socketPath string) bool {
	if c.probe != nil {
		return c.probe(socketPath)
	}
	return daemonAnswers(socketPath)
}

// startDaemon runs honeycombd with the given arguments and reports its exit
// code.
func (c *cli) startDaemon(ctx context.Context, binary string, args []string) (int, error) {
	if c.runDaemon != nil {
		return c.runDaemon(ctx, binary, args)
	}
	return runDaemonProcess(ctx, binary, args)
}

// findDaemonBinary looks for honeycombd in HONEYCOMBD_BIN, next to hc, and on
// PATH, in that order.
func findDaemonBinary() (string, error) {
	if fromEnv := strings.TrimSpace(os.Getenv(daemonEnv)); fromEnv != "" {
		return fromEnv, nil
	}
	name := daemonBinaryName
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if self, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(self), name)
		if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	if found, err := exec.LookPath(daemonBinaryName); err == nil {
		return found, nil
	}
	return "", fmt.Errorf("%s was not found next to hc or on PATH; set %s", daemonBinaryName, daemonEnv)
}

// runDaemonProcess runs honeycombd with the inherited standard streams and
// waits for it, so a Ctrl-C in the terminal reaches the daemon as well.
func runDaemonProcess(_ context.Context, binary string, args []string) (int, error) {
	cmd := exec.Command(binary, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	err := cmd.Run()
	if err == nil {
		return exitOK, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return exitError, err
}
