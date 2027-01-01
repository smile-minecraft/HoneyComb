package nativedriver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Provider ids the native driver speaks for.
const (
	ProviderClaude = "claude"
	ProviderCodex  = "codex"
)

// Options configure a native provider runtime.
type Options struct {
	// ProviderID is claude or codex.
	ProviderID string
	// LookPath resolves the CLI on PATH; tests inject it.
	LookPath func(string) (string, error)
	// Dir is the working directory of driver processes.
	Dir string
	// Env is the complete process environment of driver processes.
	Env []string
	// Fallback is the opt-in ACP backup of the provider.
	Fallback *protocol.ProviderACPFallback
	// Overrides are the operator capability decisions.
	Overrides protocol.CapabilityOverrides
	// Now returns the current time; tests inject it.
	Now func() time.Time
	// HomeDir overrides the home directory probed for sign-in state.
	HomeDir string
}

// Runtime implements protocol.ProviderRuntime over a native driver.
type Runtime struct {
	opts Options
}

// NewRuntime validates opts and builds a runtime.
func NewRuntime(opts Options) (*Runtime, error) {
	if opts.ProviderID != ProviderClaude && opts.ProviderID != ProviderCodex {
		return nil, fmt.Errorf("nativedriver: unknown provider %q", opts.ProviderID)
	}
	if opts.LookPath == nil {
		opts.LookPath = execLookPathImpl
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if err := opts.Overrides.Validate(); err != nil {
		return nil, err
	}
	if opts.Fallback != nil {
		if err := opts.Fallback.Validate(); err != nil {
			return nil, err
		}
	}
	return &Runtime{opts: opts}, nil
}

// Descriptor reports the provider without performing I/O.
func (r *Runtime) Descriptor() protocol.ProviderRuntimeDescriptor {
	d := protocol.ProviderRuntimeDescriptor{
		ProviderID:  r.opts.ProviderID,
		DisplayName: providerDisplayName(r.opts.ProviderID),
		Transport:   protocol.ProviderTransportNative,
		Capabilities: []protocol.CapabilityID{
			protocol.CapabilitySessionLoad,
			protocol.CapabilityModelSelection,
			protocol.CapabilityThoughtLevel,
			protocol.CapabilityAuthStatus,
		},
	}
	if r.opts.ProviderID == ProviderCodex {
		d.Capabilities = append(d.Capabilities, protocol.CapabilityQuotaProbe)
	}
	d.Fallback = r.opts.Fallback.Clone()
	return d
}

func providerDisplayName(id string) string {
	if id == ProviderCodex {
		return "Codex"
	}
	return "Claude Code"
}

func (r *Runtime) cliName() string { return r.opts.ProviderID }

func (r *Runtime) resolve() (Executable, error) {
	return ResolveExecutable(r.cliName(), r.opts.LookPath)
}

// Capabilities negotiates the capability set of the native driver and applies
// the operator overrides.
func (r *Runtime) Capabilities(_ context.Context) (protocol.RuntimeCapabilityReport, error) {
	report := protocol.RuntimeCapabilityReport{
		ProviderID:   r.opts.ProviderID,
		Transport:    protocol.ProviderTransportNative,
		Capabilities: r.driverCapabilities(),
		ProbedAt:     r.opts.Now().UTC(),
	}
	if len(r.opts.Overrides) > 0 {
		report = report.Apply(r.opts.Overrides)
	}
	if err := report.Validate(); err != nil {
		return protocol.RuntimeCapabilityReport{}, err
	}
	return report, nil
}

func (r *Runtime) driverCapabilities() []protocol.CapabilityNegotiation {
	load := protocol.CapabilityNegotiation{ID: protocol.CapabilitySessionLoad, Supported: true, Source: protocol.CapabilitySourceNegotiated}
	model := protocol.CapabilityNegotiation{ID: protocol.CapabilityModelSelection, Supported: true, Source: protocol.CapabilitySourceNegotiated}
	thought := protocol.CapabilityNegotiation{ID: protocol.CapabilityThoughtLevel, Supported: true, Source: protocol.CapabilitySourceNegotiated}
	auth := protocol.CapabilityNegotiation{ID: protocol.CapabilityAuthStatus, Supported: true, Source: protocol.CapabilitySourceNegotiated}
	mcp := protocol.CapabilityNegotiation{ID: protocol.CapabilityDynamicMCP, Supported: false, Source: protocol.CapabilitySourceUnsupported, Detail: "native drivers do not negotiate MCP servers over the protocol"}
	steer := protocol.CapabilityNegotiation{ID: protocol.CapabilitySessionSteer, Supported: false, Source: protocol.CapabilitySourceUnsupported}
	quota := protocol.CapabilityNegotiation{ID: protocol.CapabilityQuotaProbe, Supported: false, Source: protocol.CapabilitySourceUnsupported, Detail: "claude does not publish quota meters"}
	if r.opts.ProviderID == ProviderCodex {
		quota = protocol.CapabilityNegotiation{ID: protocol.CapabilityQuotaProbe, Supported: true, Source: protocol.CapabilitySourceNegotiated}
	}
	return []protocol.CapabilityNegotiation{auth, mcp, model, quota, load, steer, thought}
}

func (r *Runtime) homeDir() string {
	if r.opts.HomeDir != "" {
		return r.opts.HomeDir
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return ""
}

func (r *Runtime) envValue(name string) string {
	if r.opts.Env == nil {
		return os.Getenv(name)
	}
	for _, entry := range r.opts.Env {
		key, value, ok := strings.Cut(entry, "=")
		if ok && key == name {
			return value
		}
	}
	return ""
}

// AuthStatus reports the sign-in state from the executable, credential
// variables and the auth file the CLI keeps on disk. It never reads the
// content of an auth file.
func (r *Runtime) AuthStatus(_ context.Context) (protocol.ProviderAuthStatus, error) {
	now := r.opts.Now().UTC()
	status := protocol.ProviderAuthStatus{
		ProviderID: r.opts.ProviderID,
		Transport:  protocol.ProviderTransportNative,
		CheckedAt:  now,
		State:      protocol.ProviderAuthUnauthenticated,
		Method:     "cli-login",
	}
	if _, err := r.resolve(); err != nil {
		status.Detail = "the " + r.cliName() + " command was not found"
		return status, nil
	}
	if method := r.credentialMethod(); method != "" {
		status.State = protocol.ProviderAuthAuthenticated
		status.Method = method
		status.Detail = "credential found in the environment"
		return status, nil
	}
	if r.authFileExists() {
		status.State = protocol.ProviderAuthAuthenticated
		status.Method = "cli-login"
		return status, nil
	}
	status.Detail = "sign in with " + r.cliName()
	return status, nil
}

func (r *Runtime) credentialMethod() string {
	if r.opts.ProviderID == ProviderClaude {
		for _, name := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"} {
			if strings.TrimSpace(r.envValue(name)) != "" {
				return "api-key"
			}
		}
		return ""
	}
	for _, name := range []string{"OPENAI_API_KEY", "CODEX_API_KEY"} {
		if strings.TrimSpace(r.envValue(name)) != "" {
			return "api-key"
		}
	}
	return ""
}

func (r *Runtime) authFileExists() bool {
	home := r.homeDir()
	if home == "" {
		return false
	}
	var candidates []string
	if r.opts.ProviderID == ProviderClaude {
		configDir := r.envValue("CLAUDE_CONFIG_DIR")
		if configDir != "" {
			candidates = append(candidates, filepath.Join(configDir, ".credentials.json"))
		}
		candidates = append(candidates, filepath.Join(home, ".claude", ".credentials.json"), filepath.Join(home, ".claude.json"))
	} else {
		codexHome := r.envValue("CODEX_HOME")
		if codexHome != "" {
			candidates = append(candidates, filepath.Join(codexHome, "auth.json"))
		}
		candidates = append(candidates, filepath.Join(home, ".codex", "auth.json"))
	}
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// BeginAuth answers the sign-in challenge of the native CLI. The native driver
// runs the CLI login in a terminal, which is the cli-login challenge.
func (r *Runtime) BeginAuth(_ context.Context) (protocol.ProviderAuthChallenge, error) {
	challenge := protocol.ProviderAuthChallenge{
		ProviderID: r.opts.ProviderID,
		Transport:  protocol.ProviderTransportNative,
		Kind:       protocol.ProviderAuthChallengeCLILogin,
		Hint:       "Run " + r.loginCommand() + " in a terminal and sign in",
	}
	if err := challenge.Validate(); err != nil {
		return protocol.ProviderAuthChallenge{}, err
	}
	return challenge, nil
}

func (r *Runtime) loginCommand() string {
	if r.opts.ProviderID == ProviderCodex {
		return "codex login"
	}
	return "claude"
}

// QuotaReport probes the quota meters. Codex reports its rate limits through
// app-server; Claude publishes no quota meter and answers unavailable.
func (r *Runtime) QuotaReport(ctx context.Context) (protocol.ProviderQuotaReport, error) {
	now := r.opts.Now().UTC()
	report := protocol.ProviderQuotaReport{ProviderID: r.opts.ProviderID, Transport: protocol.ProviderTransportNative, ProbedAt: now}
	if r.opts.ProviderID != ProviderCodex {
		report.Availability = protocol.QuotaAvailabilityUnavailable
		report.UnavailableReason = protocol.QuotaUnavailableUnsupported
		report.UnavailableDetail = "claude does not publish quota meters"
		return report, nil
	}
	exe, err := r.resolve()
	if err != nil {
		report.Availability = protocol.QuotaAvailabilityUnavailable
		report.UnavailableReason = protocol.QuotaUnavailableProbeFailed
		report.UnavailableDetail = err.Error()
		return report, nil
	}
	driver := NewCodex(CodexOptions{Executable: exe, Dir: r.opts.Dir, Env: r.opts.Env})
	defer func() { _ = driver.Close() }()
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	limits, err := driver.RateLimits(probeCtx)
	if err != nil {
		report.Availability = protocol.QuotaAvailabilityUnavailable
		report.UnavailableReason = protocol.QuotaUnavailableProbeFailed
		report.UnavailableDetail = err.Error()
		return report, nil
	}
	buckets := QuotaBucketsFromRateLimits("codex", "Codex", limits)
	if len(buckets) == 0 {
		report.Availability = protocol.QuotaAvailabilityUnavailable
		report.UnavailableReason = protocol.QuotaUnavailableUnsupported
		report.UnavailableDetail = "codex reported no rate limit windows"
		return report, nil
	}
	report.Buckets = buckets
	report = report.Normalize()
	if err := report.Validate(); err != nil {
		return protocol.ProviderQuotaReport{}, err
	}
	return report, nil
}

// QuotaBucketsFromRateLimits converts Codex rate limits into protocol quota
// buckets, so the native driver feeds the same usage panel Magpie does.
func QuotaBucketsFromRateLimits(provider, display string, limits *CodexRateLimits) []protocol.QuotaBucket {
	if limits == nil {
		return nil
	}
	var buckets []protocol.QuotaBucket
	add := func(window *CodexRateWindow, kind protocol.QuotaWindow, label string) {
		if window == nil || window.UsedPercent == nil {
			return
		}
		percent := *window.UsedPercent
		if percent < 0 {
			percent = 0
		}
		if percent > 100 {
			percent = 100
		}
		bucket := protocol.QuotaBucket{
			Provider:        provider,
			ProviderDisplay: display,
			Label:           label,
			Window:          kind,
			Used:            percent,
			Limit:           100,
			Percent:         percent,
			Availability:    protocol.QuotaAvailabilityAvailable,
		}
		if window.ResetsAt != nil {
			reset := time.Unix(*window.ResetsAt, 0).UTC()
			bucket.ResetAt = &reset
		}
		buckets = append(buckets, bucket)
	}
	add(limits.Primary, protocol.QuotaWindowFiveHour, "Session")
	add(limits.Secondary, protocol.QuotaWindowWeekly, "Weekly")
	return buckets
}

var _ protocol.ProviderRuntime = (*Runtime)(nil)

// ErrProviderUnknown reports a provider the native driver does not speak for.
var ErrProviderUnknown = errors.New("nativedriver: unknown provider")
