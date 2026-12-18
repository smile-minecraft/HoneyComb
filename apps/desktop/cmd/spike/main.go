// Command spike runs the desktop technical spike probes of HoneyComb Studio.
//
// Without flags it runs the automated probes and prints the report. The
// window mode is only compiled into a build that carries the mygo build tag,
// because the MyGo module needs a workspace toolchain decision first.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/spike"
)

// windowProbe is installed by main_mygo.go when the binary is built with
// -tags mygo. It stays nil in the default zero-cgo build.
var windowProbe func(spike.SpikeReport) error

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("spike", flag.ContinueOnError)
	flags.SetOutput(stderr)
	probe := flags.Bool("probe", false, "run the automated technical spike probes and print the report")
	bench := flags.Bool("benchmark", false, "run the headless benchmarks of the probe hot paths")
	window := flags.Bool("window", false, "open the MyGo native window probe (needs -tags mygo)")
	asJSON := flags.Bool("json", false, "print the probe report as JSON")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if !*probe && !*bench && !*window {
		*probe = true
	}

	exitCode := 0
	if *probe || *window {
		report := spike.RunAutomatedProbes()
		if *asJSON {
			encoded, err := json.MarshalIndent(report, "", "  ")
			if err != nil {
				fmt.Fprintf(stderr, "spike: encode report: %v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "%s\n", encoded)
		} else {
			fmt.Fprint(stdout, report.String())
		}
		if blocked := report.Blocked(); len(blocked) > 0 {
			exitCode = 1
		}
	}

	if *bench {
		fmt.Fprint(stdout, spike.RenderBenchmarks(spike.RunHeadlessBenchmarks()))
	}

	if *window {
		if windowProbe == nil {
			fmt.Fprintln(stderr, "spike: this build has no MyGo window support; rebuild with -tags mygo")
			return 1
		}
		if err := windowProbe(spike.RunAutomatedProbes()); err != nil {
			fmt.Fprintf(stderr, "spike: window probe: %v\n", err)
			return 1
		}
	}

	return exitCode
}
