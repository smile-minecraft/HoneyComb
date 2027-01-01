// Command honeycombd is the HoneyComb background daemon. It assembles the
// runtime, the JSON-RPC gateway, the PTY manager, the plugin host and the
// optional bot gateway, serves them over a local unix socket (plus an optional
// authenticated loopback listener), and shuts down in order on SIGINT/SIGTERM.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/debugprof"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/secretstore"
)

// version is the build version reported by system.health. It is replaced at
// build time through -ldflags "-X main.version=...".
var version = "dev"

// shutdownTimeout bounds a graceful close after a termination signal.
const shutdownTimeout = 10 * time.Second

// Environment variables that override the data directory and the unix socket.
// The socket variable is shared with the hc CLI, so a shell can point both
// binaries at the same daemon.
const (
	dataDirEnv = "HONEYCOMB_DATA_DIR"
	socketEnv  = "HONEYCOMB_SOCKET"
)

// The values of the credential-key flag.
const (
	credentialKeyKeychain = "keychain"
	credentialKeyFile     = "file"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run parses the command line and serves the daemon until a signal or a
// listener failure. It returns the process exit code: 0 on a clean shutdown, 1
// on a runtime failure and 2 on a usage error.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == dispatchCommand {
		// An agent starts this one, not a person: it hands work to other agents
		// through the daemon that started the agent.
		return runDispatchServer(args[1:], os.Stdin, stdout, stderr)
	}
	if len(args) > 0 && args[0] == serviceCommand {
		// A person runs this one, before the daemon exists and after it is
		// gone: it installs, removes and reports the per-user service.
		return runServiceCommand(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == capCommand {
		// An agent starts this one too: it reaches the MCP servers and skills
		// of HoneyComb through the daemon that started the agent, over the unix
		// socket of that daemon and with a token of its own session.
		return runCapServer(args[1:], os.Stdin, stdout, stderr)
	}
	fs := flag.NewFlagSet("honeycombd", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", defaultDataDir(), "data directory holding settings.json, the database and the unix socket")
	socketPath := fs.String("socket", socketDefault(), "unix socket to serve (default $HONEYCOMB_SOCKET or <data-dir>/honeycombd.sock)")
	dbPath := fs.String("db", "", "HiveWork database file (default <data-dir>/honeycomb.db)")
	addr := fs.String("addr", "", "optional authenticated loopback TCP listener, for example 127.0.0.1:7727")
	pairingAddr := fs.String("pairing-address", "", "external address a device dials to reach this computer, for example 192.168.1.20:7727 (a hint shown beside a pairing code; the listener stays on loopback)")
	webDir := fs.String("web-dir", "", "companion web bundle served on the authenticated listener (default <data-dir>/web when it holds an index.html)")
	agent := fs.String("agent", AgentAuto, "coding agent of a session that names none: an agent id, auto for the first installed one, or none")
	credentialKey := fs.String("credential-key", credentialKeyKeychain, "where the key of the stored credentials lives: keychain, or file for a host without one")
	managed := fs.Bool("managed", false, "the desktop shell that starts this daemon also ends it")
	debugProfile := fs.Bool("debug-profile", false, "serve the Go runtime profiles on demand on <data-dir>/debug/pprof.sock; off by default")
	debugProfileSocket := fs.String("debug-profile-socket", "", "unix domain socket the on-demand profiles are served on instead of the default; empty keeps the profiler off")
	showVersion := fs.Bool("version", false, "print the build version and exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() == 1 && fs.Arg(0) == "version" {
		*showVersion = true
	} else if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "honeycombd: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}
	if *showVersion {
		fmt.Fprintf(stdout, "honeycombd %s\n", version)
		return 0
	}
	// The profiling socket is a unix domain socket of this machine and never a
	// TCP listener, so a mistyped address is refused here with the usage exit
	// code instead of failing the boot later.
	profileSocket := strings.TrimSpace(*debugProfileSocket)
	if profileSocket != "" {
		if err := debugprof.ValidateSocketPath(profileSocket); err != nil {
			fmt.Fprintf(stderr, "honeycombd: -debug-profile-socket: %v\n", err)
			return 2
		}
	} else if *debugProfile {
		dir, err := filepath.Abs(*dataDir)
		if err != nil {
			fmt.Fprintf(stderr, "honeycombd: -data-dir: %v\n", err)
			return 2
		}
		profileSocket = debugprof.DefaultSocketPath(dir)
	}
	// The hint is checked here, at startup, so a daemon given a wildcard or a
	// URL refuses to run instead of showing a phone an address it can not dial.
	// It is never a listen address: the listener below is validated on its own.
	if err := setPairingAddressHint(*pairingAddr); err != nil {
		fmt.Fprintf(stderr, "honeycombd: -pairing-address: %v\n", err)
		return 2
	}

	var secrets *secretstore.Options
	switch *credentialKey {
	case credentialKeyKeychain:
	case credentialKeyFile:
		secrets = &secretstore.Options{Keyring: secretstore.NoKeyring{}}
	default:
		fmt.Fprintf(stderr, "honeycombd: -credential-key is %s or %s, not %q\n", credentialKeyKeychain, credentialKeyFile, *credentialKey)
		return 2
	}

	adoptUserPath()
	adoptOwnPath()
	adoptConnectors(*dataDir)
	daemon, err := New(Config{
		DataDir:    *dataDir,
		SocketPath: *socketPath,
		DBPath:     *dbPath,
		Address:    *addr,
		WebDir:     *webDir,
		Version:    version,
		Log:        stderr,

		DefaultAgent: *agent,
		SecretStore:  secrets,
		Managed:      *managed,

		DebugProfileSocket: profileSocket,
	})
	if err != nil {
		fmt.Fprintf(stderr, "honeycombd: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := daemon.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "honeycombd: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "honeycombd %s listening on unix://%s\n", version, daemon.SocketPath())
	if addr := daemon.Address(); addr != "" {
		fmt.Fprintf(stdout, "honeycombd serving an authenticated listener on %s\n", addr)
	}

	exitCode := 0
	select {
	case <-ctx.Done():
		fmt.Fprintln(stderr, "honeycombd: shutting down")
	case <-daemon.StopAsked():
		fmt.Fprintln(stderr, "honeycombd: shutting down, a client asked for it")
	case err := <-daemon.Errors():
		if err != nil {
			fmt.Fprintf(stderr, "honeycombd: %v\n", err)
			exitCode = 1
		}
	}

	closeCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := daemon.Close(closeCtx); err != nil {
		fmt.Fprintf(stderr, "honeycombd: close: %v\n", err)
		if exitCode == 0 && !errors.Is(err, context.Canceled) {
			exitCode = 1
		}
	}
	return exitCode
}

// socketDefault reports the socket flag default: the environment variable when
// it is set, so hc and honeycombd agree on the socket without a flag.
func socketDefault() string {
	return strings.TrimSpace(os.Getenv(socketEnv))
}

// defaultDataDir is the data directory used when -data-dir is not given.
func defaultDataDir() string {
	if fromEnv := os.Getenv(dataDirEnv); fromEnv != "" {
		return fromEnv
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".honeycomb"
	}
	return filepath.Join(home, ".honeycomb")
}
