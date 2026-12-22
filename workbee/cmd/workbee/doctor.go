package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/childenv"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/dataroot"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// doctorCheck is the outcome of one health check.
type doctorCheck struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// doctorCredential reports whether one provider credential is configured. The
// value itself is never read out or printed.
type doctorCredential struct {
	Provider string `json:"provider"`
	Env      string `json:"env"`
	Set      bool   `json:"set"`
	Endpoint string `json:"endpointEnv"`
	// BaseURLSet reports whether a custom endpoint is configured instead of a
	// key, which is enough for a local compatible server.
	BaseURLSet bool `json:"baseURLSet"`
}

// doctorConfig reports the effective standalone configuration.
type doctorConfig struct {
	DataDir              string             `json:"dataDir"`
	DataDirWritable      bool               `json:"dataDirWritable"`
	DataRootError        string             `json:"dataRootError,omitempty"`
	SandboxSpillDir      string             `json:"sandboxSpillDir,omitempty"`
	CodemodeSpillDir     string             `json:"codemodeSpillDir,omitempty"`
	CacheDir             string             `json:"cacheDir,omitempty"`
	WorktreesDir         string             `json:"worktreesDir,omitempty"`
	DefaultModel         string             `json:"defaultModel"`
	MaxConcurrentBees    int                `json:"maxConcurrentBees"`
	MaxHeavyExec         int                `json:"maxHeavyExec"`
	RAMLowWatermarkBytes uint64             `json:"ramLowWatermarkBytes"`
	FreeMemoryBytes      uint64             `json:"freeMemoryBytes,omitempty"`
	Credentials          []doctorCredential `json:"credentials"`
}

// doctorReport is the full health report of the binary.
type doctorReport struct {
	Name            string       `json:"name"`
	Version         string       `json:"version"`
	ProtocolVersion string       `json:"protocolVersion"`
	GoVersion       string       `json:"goVersion"`
	GOOS            string       `json:"goos"`
	GOARCH          string       `json:"goarch"`
	Sandbox         doctorCheck  `json:"sandbox"`
	Git             doctorCheck  `json:"git"`
	Config          doctorConfig `json:"config"`
	Healthy         bool         `json:"healthy"`
}

// doctorCommand reports the health of the sandbox, git and the configuration.
// It needs neither the network nor a model credential.
func doctorCommand(ctx context.Context, args []string, io0 streams) int {
	asJSON := false
	flags := flag.NewFlagSet("workbee doctor", flag.ContinueOnError)
	flags.SetOutput(io0.err)
	flags.BoolVar(&asJSON, "json", false, "print the report as JSON")
	dataDirFlag := flags.String("data-dir", "", "directory of telemetry.jsonl and transcripts")
	flags.Usage = func() {
		fmt.Fprintln(io0.err, "Usage: workbee doctor [--json] [--data-dir <dir>]")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return flagError(io0, "doctor", err)
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(io0.err, "workbee doctor: unexpected argument %q\n", flags.Arg(0))
		return exitUsage
	}

	report := buildDoctorReport(ctx, resolveDataDir(*dataDirFlag))
	if asJSON {
		encoded, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			fmt.Fprintf(io0.err, "workbee doctor: %v\n", err)
			return exitError
		}
		fmt.Fprintf(io0.out, "%s\n", encoded)
	} else {
		writeDoctorReport(io0.out, report)
	}
	if !report.Healthy {
		return exitError
	}
	return exitOK
}

// buildDoctorReport collects every health check.
func buildDoctorReport(ctx context.Context, dataDir string) doctorReport {
	info := swarm.Describe()
	report := doctorReport{
		Name:            info.Name,
		Version:         reportedVersion(),
		ProtocolVersion: protocol.Version,
		GoVersion:       runtime.Version(),
		GOOS:            runtime.GOOS,
		GOARCH:          runtime.GOARCH,
		Sandbox:         checkSandbox(),
		Git:             checkGit(ctx),
		Config:          checkConfig(dataDir),
	}
	report.Healthy = report.Sandbox.OK && report.Git.OK
	return report
}

// checkSandbox verifies that the platform sandbox is usable.
func checkSandbox() doctorCheck {
	if err := sandbox.Probe(); err != nil {
		return doctorCheck{OK: false, Detail: err.Error()}
	}
	return doctorCheck{OK: true, Detail: "platform sandbox available on " + runtime.GOOS}
}

// checkGit verifies that a git binary answers on the host.
func checkGit(ctx context.Context) doctorCheck {
	path, err := exec.LookPath("git")
	if err != nil {
		return doctorCheck{OK: false, Detail: "git not found on PATH"}
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	probe := exec.CommandContext(probeCtx, path, "--version")
	probe.Env = childenv.Strip(os.Environ())
	out, err := probe.Output()
	if err != nil {
		return doctorCheck{OK: false, Detail: fmt.Sprintf("git at %s did not answer: %v", path, err)}
	}
	version := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	if version == "" {
		version = "git"
	}
	return doctorCheck{OK: true, Detail: version + " at " + path}
}

// checkConfig reports the effective standalone configuration and the presence
// of the provider credentials, never their values.
func checkConfig(dataDir string) doctorConfig {
	config := doctorConfig{
		DataDir:              dataDir,
		DataDirWritable:      dataDirWritable(dataDir),
		DefaultModel:         resolveModel(""),
		MaxConcurrentBees:    swarm.MaxConcurrentBees,
		MaxHeavyExec:         swarm.MaxHeavyExec,
		RAMLowWatermarkBytes: swarm.DefaultRAMLowWatermarkBytes,
		Credentials:          checkCredentials(),
	}
	if layout, err := dataroot.Resolve(dataDir); err != nil {
		// The layout is reported instead of failing the probe, so doctor still
		// explains why a data root cannot be used.
		config.DataRootError = err.Error()
	} else if layout.Configured() {
		config.SandboxSpillDir = layout.SandboxSpillDir()
		config.CodemodeSpillDir = layout.CodemodeSpillDir()
		config.CacheDir = layout.CacheDir()
		config.WorktreesDir = layout.WorktreesDir()
	}
	if probe := swarm.DefaultMemoryProbe(); probe != nil {
		if free, err := probe(); err == nil {
			config.FreeMemoryBytes = free
		}
	}
	return config
}

// dataDirWritable reports whether the data directory, or its nearest existing
// parent, accepts a file.
func dataDirWritable(dataDir string) bool {
	if strings.TrimSpace(dataDir) == "" {
		return false
	}
	dir := filepath.Clean(dataDir)
	for {
		info, err := os.Stat(dir)
		if err == nil {
			if !info.IsDir() {
				return false
			}
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
	probe, err := os.CreateTemp(dir, ".workbee-doctor-*")
	if err != nil {
		return false
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return true
}

// checkCredentials reports the presence of every provider credential.
func checkCredentials() []doctorCredential {
	providers := []struct {
		name   string
		keyEnv string
		uriEnv string
	}{
		{name: "anthropic", keyEnv: childenv.AnthropicAPIKey, uriEnv: "ANTHROPIC_BASE_URL"},
		{name: "openai", keyEnv: childenv.OpenAIAPIKey, uriEnv: "OPENAI_BASE_URL"},
		{name: "gemini", keyEnv: childenv.GeminiAPIKey, uriEnv: "GEMINI_BASE_URL"},
	}
	credentials := make([]doctorCredential, 0, len(providers))
	for _, provider := range providers {
		credentials = append(credentials, doctorCredential{
			Provider:   provider.name,
			Env:        provider.keyEnv,
			Set:        strings.TrimSpace(os.Getenv(provider.keyEnv)) != "",
			Endpoint:   provider.uriEnv,
			BaseURLSet: strings.TrimSpace(os.Getenv(provider.uriEnv)) != "",
		})
	}
	return credentials
}

// writeDoctorReport prints the report for a human reader.
func writeDoctorReport(out io.Writer, report doctorReport) {
	fmt.Fprintf(out, "%s %s (protocol %s)\n", report.Name, report.Version, report.ProtocolVersion)
	fmt.Fprintf(out, "%s %s/%s (%s)\n", "runtime", report.GOOS, report.GOARCH, report.GoVersion)
	fmt.Fprintln(out)
	fmt.Fprintf(out, "sandbox  %s  %s\n", statusWord(report.Sandbox.OK), report.Sandbox.Detail)
	fmt.Fprintf(out, "git      %s  %s\n", statusWord(report.Git.OK), report.Git.Detail)
	fmt.Fprintln(out)
	fmt.Fprintln(out, "configuration")
	fmt.Fprintf(out, "  data dir      %s\n", orUnset(report.Config.DataDir))
	fmt.Fprintf(out, "  data dir ok   %v\n", report.Config.DataDirWritable)
	if report.Config.DataRootError != "" {
		fmt.Fprintf(out, "  data root     unusable: %s\n", report.Config.DataRootError)
	}
	fmt.Fprintf(out, "  spill         %s\n", orUnset(report.Config.SandboxSpillDir))
	fmt.Fprintf(out, "  codemode      %s\n", orUnset(report.Config.CodemodeSpillDir))
	fmt.Fprintf(out, "  cache         %s\n", orUnset(report.Config.CacheDir))
	fmt.Fprintf(out, "  worktrees     %s\n", orUnset(report.Config.WorktreesDir))
	fmt.Fprintf(out, "  default model %s\n", report.Config.DefaultModel)
	fmt.Fprintf(out, "  bee cap       %d\n", report.Config.MaxConcurrentBees)
	fmt.Fprintf(out, "  exec permits  %d\n", report.Config.MaxHeavyExec)
	fmt.Fprintf(out, "  ram watermark %d bytes\n", report.Config.RAMLowWatermarkBytes)
	if report.Config.FreeMemoryBytes > 0 {
		fmt.Fprintf(out, "  free memory   %d bytes\n", report.Config.FreeMemoryBytes)
	}
	for _, credential := range report.Config.Credentials {
		fmt.Fprintf(out, "  %-13s %s (%s, endpoint %s)\n",
			credential.Provider, credentialWord(credential.Set), credential.Env, credential.Endpoint)
	}
	fmt.Fprintln(out)
	fmt.Fprintf(out, "healthy  %v\n", report.Healthy)
}

// statusWord renders a check result.
func statusWord(ok bool) string {
	if ok {
		return "ok  "
	}
	return "fail"
}

// credentialWord renders whether a credential is configured.
func credentialWord(set bool) string {
	if set {
		return "configured"
	}
	return "missing"
}

// orUnset renders an empty string as a placeholder.
func orUnset(value string) string {
	if strings.TrimSpace(value) == "" {
		return "(none)"
	}
	return value
}
