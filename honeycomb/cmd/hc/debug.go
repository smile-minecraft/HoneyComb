package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/debugprof"
)

// profileTimeout bounds one profiling request. It is added to the seconds a CPU
// profile records, because a recording that runs longer than the request
// timeout would be cut off before it answers.
const profileTimeout = 10 * time.Second

// cmdDebug implements hc debug. The only subcommand is profile, which reads one
// Go runtime profile out of the daemon through the local profiling socket the
// daemon serves when it was started with -debug-profile or
// -debug-profile-socket.
func (c *cli) cmdDebug(args []string) int {
	if len(args) == 0 {
		c.errorf("debug needs a subcommand: profile")
		return exitUsage
	}
	switch args[0] {
	case "profile":
		return c.cmdDebugProfile(args[1:])
	default:
		c.errorf("unknown debug subcommand %q", args[0])
		return exitUsage
	}
}

// cmdDebugProfile implements hc debug profile. It fetches one profile from the
// daemon over the profiling unix socket and writes it to stdout or to --out.
func (c *cli) cmdDebugProfile(args []string) int {
	fs := flag.NewFlagSet("hc debug profile", flag.ContinueOnError)
	socket := fs.String("socket", "", "profiling unix socket of the daemon (default <data-dir>/debug/pprof.sock)")
	seconds := fs.Int("seconds", 0, "how long a cpu profile records, in seconds")
	out := fs.String("out", "", "write the profile to this file instead of stdout")
	help := fs.Bool("help", false, "show this help")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if *help {
		fs.SetOutput(c.stdout)
		fs.Usage()
		return exitOK
	}
	if fs.NArg() != 1 {
		return c.usagef("debug profile needs exactly one profile: cpu, heap, goroutine or mutex")
	}
	kind := strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	path, err := debugprof.ProfilePath(kind, *seconds)
	if err != nil {
		return c.usagef("%v", err)
	}
	// The recording time of a CPU profile is part of the wait, so the request
	// timeout of this command is the recording plus one ordinary round trip.
	timeout := c.timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	if kind == debugprof.KindCPU {
		recorded := *seconds
		if recorded <= 0 {
			recorded = debugprof.DefaultCPUSeconds
		}
		timeout += time.Duration(recorded) * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	socketPath := c.resolveProfileSocket(*socket)
	profile, err := fetchProfile(ctx, socketPath, path)
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	if target := strings.TrimSpace(*out); target != "" {
		// A profile names functions, files and addresses of a running process,
		// so the file is readable by its owner alone.
		if err := os.WriteFile(target, profile, 0o600); err != nil {
			c.errorf("write the %s profile to %s: %v", kind, target, err)
			return exitError
		}
		fmt.Fprintf(c.stdout, "wrote %d bytes of the %s profile to %s\n", len(profile), kind, target)
		return exitOK
	}
	if _, err := c.stdout.Write(profile); err != nil {
		c.errorf("write the %s profile: %v", kind, err)
		return exitError
	}
	return exitOK
}

// resolveProfileSocket reports the profiling socket to read from: the flag,
// then the socket inside the data directory, which is where a daemon started
// with -debug-profile serves it.
func (c *cli) resolveProfileSocket(flagValue string) string {
	if fromFlag := strings.TrimSpace(flagValue); fromFlag != "" {
		return fromFlag
	}
	return debugprof.DefaultSocketPath(c.dataDir())
}

// fetchProfile reads one profile out of the profiling socket. It dials the
// unix domain socket and never a TCP address, so a profile never leaves the
// machine. A socket that is not there means the daemon runs without the
// profiler, which is reported as such instead of as a connection error.
func fetchProfile(ctx context.Context, socketPath, path string) ([]byte, error) {
	if _, err := os.Stat(socketPath); err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("no profiling socket at %s: start honeycombd with -debug-profile or -debug-profile-socket to serve one", socketPath)
		}
		return nil, fmt.Errorf("stat the profiling socket %s: %w", socketPath, err)
	}
	dialer := &net.Dialer{Timeout: profileTimeout}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socketPath)
		},
	}
	defer transport.CloseIdleConnections()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://unix"+path, nil)
	if err != nil {
		return nil, fmt.Errorf("build the profile request: %w", err)
	}
	client := &http.Client{Transport: transport}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("read %s from the profiling socket %s: %w", path, socketPath, err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("read the answer of %s: %w", path, err)
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the profiling socket %s answered %s for %s: %s",
			socketPath, response.Status, path, strings.TrimSpace(string(body)))
	}
	return body, nil
}
