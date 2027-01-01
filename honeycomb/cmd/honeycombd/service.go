package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/serviceinstall"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// serviceCommand is the subcommand that installs, removes and reports the
// per-user service of this daemon: the launchd LaunchAgent on macOS and the
// systemd user unit on Linux. It runs beside the daemon rather than through it,
// because a service is installed before the daemon it starts exists and removed
// after it is gone.
const serviceCommand = "service"

// serviceTimeout bounds one service manager call, so a manager that hangs is
// reported instead of keeping the command waiting forever.
const serviceTimeout = 30 * time.Second

// pairingAddressHint is the external address this boot was started with, as
// given by -pairing-address.
//
// It is a hint for the screen that shows a pairing code and nothing else: the
// listener stays on the loopback address gateway.ListenLocal validated, the
// origin whitelist stays what it was, and no request is accepted because of
// this value. It lives at package level because the flag is one value per
// boot.
var pairingAddressHint struct {
	mu      sync.RWMutex
	address string
}

// setPairingAddressHint records the external address hint of this boot. It
// validates the hint first, so a daemon given a wildcard or a URL fails at
// startup instead of showing a phone an address that names no host.
func setPairingAddressHint(addr string) error {
	trimmed := strings.TrimSpace(addr)
	if err := gateway.ValidatePairingAddress(trimmed); err != nil {
		return err
	}
	pairingAddressHint.mu.Lock()
	pairingAddressHint.address = trimmed
	pairingAddressHint.mu.Unlock()
	return nil
}

// pairingAddress reports the external address hint of this boot.
func pairingAddress() string {
	pairingAddressHint.mu.RLock()
	defer pairingAddressHint.mu.RUnlock()
	return pairingAddressHint.address
}

// handlePairingHint answers pairing.hint: the external address a device dials,
// the loopback address this daemon really serves and whether that listener is
// bound. It is served on the trusted local socket alone, so a paired device
// never learns how it is addressed from outside.
func (d *Daemon) handlePairingHint(_ context.Context, _ json.RawMessage) (any, error) {
	status := d.remoteGatewayStatus()
	hint := client.PairingHint{
		ListenAddress: status.ListenAddr,
		Listening:     status.Listening,
		Note:          gateway.PairingAddressHint(),
	}
	if addr, err := gateway.NormalizePairingAddress(pairingAddress(), portOfListenAddr(status.ListenAddr)); err != nil {
		return nil, invalidParams("%v", err)
	} else {
		hint.PairingAddress = addr
	}
	return hint, nil
}

// portOfListenAddr reports the port the authenticated listener is bound to,
// which is the port a pairing address names when it names none.
func portOfListenAddr(addr string) string {
	_, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return ""
	}
	return port
}

// runServiceCommand installs, removes or reports the per-user service of this
// daemon. It returns the process exit code: 0 when the service reached the
// state the caller asked for, 1 when the service manager refused and 2 on a
// usage error.
func runServiceCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("honeycombd service", flag.ContinueOnError)
	fs.SetOutput(stderr)
	home := fs.String("home", "", "home directory of the user the service belongs to (default: this user's)")
	dataDir := fs.String("data-dir", "", "data directory the service serves (default <home>/"+serviceinstall.DefaultDataDirName+")")
	binary := fs.String("binary", "", "daemon binary the service runs (default: this executable)")
	label := fs.String("label", "", "service label (default "+serviceinstall.DefaultLabel+")")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	// The verb comes first and the flags follow it, which is how a person writes
	// the command; a flag placed before the verb is read by the flag set itself.
	verb := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		verb = strings.TrimSpace(args[0])
		args = args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if verb == "" && fs.NArg() == 1 {
		verb = strings.TrimSpace(fs.Arg(0))
	} else if fs.NArg() > 0 {
		verb = ""
	}
	if verb == "" {
		fmt.Fprintln(stderr, "usage: honeycombd service install|uninstall|status [flags]")
		return 2
	}
	resolvedBinary := strings.TrimSpace(*binary)
	if resolvedBinary == "" {
		executable, err := os.Executable()
		if err != nil {
			fmt.Fprintf(stderr, "honeycombd: find this executable: %v\n", err)
			return 1
		}
		resolvedBinary = executable
	}
	opts := serviceinstall.Options{
		HomeDir: strings.TrimSpace(*home),
		Spec: serviceinstall.Spec{
			BinaryPath: resolvedBinary,
			DataDir:    strings.TrimSpace(*dataDir),
			Label:      strings.TrimSpace(*label),
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), serviceTimeout)
	defer cancel()

	var (
		status serviceinstall.Status
		err    error
	)
	switch verb {
	case "install":
		status, err = serviceinstall.Install(ctx, opts)
	case "uninstall":
		status, err = serviceinstall.Uninstall(ctx, opts)
	case "status":
		status, err = serviceinstall.Query(ctx, opts)
	default:
		fmt.Fprintf(stderr, "honeycombd: service %s is not install, uninstall or status\n", verb)
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "honeycombd: service %s: %v\n", verb, err)
		return 1
	}
	if *asJSON {
		raw, merr := json.Marshal(status)
		if merr != nil {
			fmt.Fprintf(stderr, "honeycombd: %v\n", merr)
			return 1
		}
		fmt.Fprintln(stdout, string(raw))
		return 0
	}
	fmt.Fprintf(stdout, "service   %s\n", serviceState(status))
	fmt.Fprintf(stdout, "manager   %s\n", status.Kind)
	fmt.Fprintf(stdout, "label     %s\n", status.Label)
	fmt.Fprintf(stdout, "file      %s\n", status.UnitPath)
	if status.BinaryPath != "" {
		fmt.Fprintf(stdout, "daemon    %s\n", status.BinaryPath)
	}
	if status.DataDir != "" {
		fmt.Fprintf(stdout, "data dir  %s\n", status.DataDir)
	}
	if status.Detail != "" {
		fmt.Fprintf(stdout, "detail    %s\n", firstLine(status.Detail))
	}
	return 0
}

// serviceState is the one phrase that says where the service stands.
func serviceState(status serviceinstall.Status) string {
	switch {
	case status.Installed && status.Loaded:
		return "installed and loaded"
	case status.Installed:
		return "installed, not loaded"
	default:
		return "not installed"
	}
}

// firstLine returns what the service manager answered on one line, so a status
// summary stays readable when a manager prints a paragraph.
func firstLine(text string) string {
	trimmed := strings.TrimSpace(text)
	if idx := strings.IndexAny(trimmed, "\r\n"); idx >= 0 {
		return strings.TrimSpace(trimmed[:idx])
	}
	return trimmed
}
