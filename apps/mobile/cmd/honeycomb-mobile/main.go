// Command honeycomb-mobile reports the headless state of the HoneyComb mobile
// companion: the protocol version, the four bottom tabs of the tab bar and the
// broker endpoint after the transport policy validated it. Pairing and the
// event stream live in honeycomb-companion, which is the app the iOS and
// Android shells link.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/remote"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// version is the CLI release version, replaced at build time through
// -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "honeycomb-mobile: %v\n", err)
		os.Exit(1)
	}
}

// run executes the command line and writes its report to out.
func run(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("honeycomb-mobile", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	status := flags.Bool("status", false, "print the headless companion status and exit")
	endpoint := flags.String("endpoint", "", "companion broker endpoint (https:// or wss://)")
	allowLoopback := flags.Bool("allow-insecure-loopback", false, "accept a plaintext loopback test endpoint")
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}

	var validated *remote.Endpoint
	if strings.TrimSpace(*endpoint) != "" {
		parsed, err := remote.ValidateEndpoint(*endpoint, remote.Policy{AllowInsecureLoopback: *allowLoopback})
		if err != nil {
			return err
		}
		validated = &parsed
	}

	if !*status {
		if validated == nil {
			return errors.New("no companion endpoint configured")
		}
		return fmt.Errorf("honeycomb-mobile only reports the companion status: run honeycomb-companion to pair with %s and stream its events", validated.String())
	}
	return writeStatus(out, validated)
}

// writeStatus prints the headless companion report: the protocol version, the
// bottom tab bar, and the validated endpoint.
func writeStatus(out io.Writer, endpoint *remote.Endpoint) error {
	controller := app.NewController(app.Theme{}, nil)
	tabs := make([]string, 0, len(app.TabValues()))
	for _, item := range controller.TabItems() {
		tabs = append(tabs, string(item.Tab))
	}
	lines := []string{
		fmt.Sprintf("honeycomb-mobile %s (protocol=%s)", version, protocol.Version),
		"tabs: " + strings.Join(tabs, " "),
		"endpoint: " + endpointLine(endpoint),
	}
	if _, err := io.WriteString(out, strings.Join(lines, "\n")+"\n"); err != nil {
		return fmt.Errorf("write status: %w", err)
	}
	return nil
}

// endpointLine renders the endpoint summary of the status report.
func endpointLine(endpoint *remote.Endpoint) string {
	if endpoint == nil {
		return "not configured"
	}
	transport := "tls"
	if !endpoint.Secure {
		transport = "loopback-plaintext"
	}
	return endpoint.String() + " (" + transport + ")"
}
