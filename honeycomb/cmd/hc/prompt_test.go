package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// promptGatewayTokenEstimate is the token count the stand-in daemon reports for
// every preview it renders.
const promptGatewayTokenEstimate = 128

// promptGateway serves the prompt injection, preview and swarm quota methods of
// honeycombd from memory over a real unix socket, so the CLI drives the real SDK
// client of the workspace without starting a daemon process.
type promptGateway struct {
	mu            sync.Mutex
	policy        protocol.PromptInjectionPolicy
	quota         protocol.SwarmConcurrencyPolicy
	failures      map[string]error
	setCalls      int
	quotaSetCalls int
	lastSetPolicy *protocol.PromptInjectionPolicy
	lastSetQuota  *protocol.SwarmConcurrencyPolicy
	lastPreview   *client.PromptPreviewRequest
}

// promptGatewaySnapshot is the state of the stand-in daemon after the CLI ran,
// copied under its lock so a test reads a consistent picture.
type promptGatewaySnapshot struct {
	policy        protocol.PromptInjectionPolicy
	quota         protocol.SwarmConcurrencyPolicy
	setCalls      int
	quotaSetCalls int
	lastSetPolicy *protocol.PromptInjectionPolicy
	lastSetQuota  *protocol.SwarmConcurrencyPolicy
	lastPreview   *client.PromptPreviewRequest
}

// startPromptGateway serves the prompt surface on a temporary unix socket.
func startPromptGateway(t *testing.T) (string, *promptGateway) {
	t.Helper()
	state := &promptGateway{
		policy:   protocol.DefaultPromptInjectionPolicy(),
		quota:    protocol.DefaultSwarmConcurrencyPolicy(),
		failures: map[string]error{},
	}
	server, err := gateway.NewServer(gateway.ServerConfig{
		Events:     gateway.NewMemoryEventSource(),
		Pairing:    gateway.NewPairingManager(),
		ReadModels: gateway.NewReadModelStore(),
	})
	if err != nil {
		t.Fatalf("gateway.NewServer() error = %v", err)
	}
	methods := map[string]gateway.RPCHandlerFunc{
		client.MethodPromptSettingsGet: state.handleSettingsGet,
		client.MethodPromptSettingsSet: state.handleSettingsSet,
		client.MethodPromptPreview:     state.handlePreview,
		client.MethodDispatchQuotaGet:  state.handleQuotaGet,
		client.MethodDispatchQuotaSet:  state.handleQuotaSet,
	}
	for name, handler := range methods {
		if err := server.RegisterMethod(name, handler); err != nil {
			t.Fatalf("RegisterMethod(%s) error = %v", name, err)
		}
	}
	socket := testSocketPath(t)
	listener, err := gateway.ListenLocal(gateway.ListenConfig{Addr: "unix://" + socket})
	if err != nil {
		t.Fatalf("gateway.ListenLocal() error = %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() { _ = server.Serve(listener) }()
	return socket, state
}

// seedPolicy stores the injection policy the daemon reports.
func (g *promptGateway) seedPolicy(policy protocol.PromptInjectionPolicy) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.policy = policy.Normalize()
}

// seedQuota stores the swarm quota the daemon reports.
func (g *promptGateway) seedQuota(quota protocol.SwarmConcurrencyPolicy) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.quota = quota.Normalize()
}

// fail makes one method report err, so a test drives the failure path of the
// CLI without a broken socket.
func (g *promptGateway) fail(method string, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failures[method] = err
}

// snapshot copies the state of the daemon for a test to assert on.
func (g *promptGateway) snapshot() promptGatewaySnapshot {
	g.mu.Lock()
	defer g.mu.Unlock()
	return promptGatewaySnapshot{
		policy:        g.policy,
		quota:         g.quota,
		setCalls:      g.setCalls,
		quotaSetCalls: g.quotaSetCalls,
		lastSetPolicy: g.lastSetPolicy,
		lastSetQuota:  g.lastSetQuota,
		lastPreview:   g.lastPreview,
	}
}

// settingsView is the answer of prompt.settings.get with the metadata the
// daemon serves. The caller holds the lock of g.
func (g *promptGateway) settingsView() client.PromptSettingsView {
	return client.PromptSettingsView{
		Policy:            g.policy,
		ResponseLanguages: protocol.ResponseLanguageValues(),
		Limits: client.PromptSettingsLimits{
			MaxResponseLanguageLength:  protocol.MaxResponseLanguageLength,
			MaxCustomInstructionsBytes: protocol.MaxCustomInstructionsBytes,
		},
	}
}

// quotaView is the answer of dispatch.quota.get with the hard ceilings of both
// pools. The caller holds the lock of g.
func (g *promptGateway) quotaView() client.DispatchQuotaView {
	return client.DispatchQuotaView{
		Policy: g.quota,
		Limits: client.DispatchQuotaLimits{
			MaxWorkBeeConcurrency: protocol.MaxWorkBeeConcurrency,
			MaxPeerConcurrency:    protocol.MaxPeerConcurrency,
		},
	}
}

// handleSettingsGet answers prompt.settings.get.
func (g *promptGateway) handleSettingsGet(context.Context, json.RawMessage) (any, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.failures[client.MethodPromptSettingsGet]; err != nil {
		return nil, err
	}
	return g.settingsView(), nil
}

// handleSettingsSet answers prompt.settings.set the way the daemon does: the
// policy is normalized before it is stored, and the stored policy is the answer.
func (g *promptGateway) handleSettingsSet(_ context.Context, params json.RawMessage) (any, error) {
	var policy protocol.PromptInjectionPolicy
	if err := json.Unmarshal(params, &policy); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.failures[client.MethodPromptSettingsSet]; err != nil {
		return nil, err
	}
	g.setCalls++
	stored := policy.Normalize()
	g.policy = stored
	g.lastSetPolicy = &stored
	return g.settingsView(), nil
}

// handlePreview answers prompt.preview with a rendered Prelude that names the
// role and the language it stands in for.
func (g *promptGateway) handlePreview(_ context.Context, params json.RawMessage) (any, error) {
	var request client.PromptPreviewRequest
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.failures[client.MethodPromptPreview]; err != nil {
		return nil, err
	}
	g.lastPreview = &request
	role := strings.TrimSpace(request.Role)
	if role == "" {
		role = protocol.RunRoleWorker
	}
	language := protocol.NormalizeResponseLanguage(g.policy.ResponseLanguage)
	rendered := fmt.Sprintf("HoneyComb Prelude\nrole: %s\nAnswer in %s.", role, language)
	return client.PromptPreviewResult{
		Role:             role,
		Rendered:         rendered,
		EstimatedTokens:  promptGatewayTokenEstimate,
		ResponseLanguage: language,
	}, nil
}

// handleQuotaGet answers dispatch.quota.get.
func (g *promptGateway) handleQuotaGet(context.Context, json.RawMessage) (any, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.failures[client.MethodDispatchQuotaGet]; err != nil {
		return nil, err
	}
	return g.quotaView(), nil
}

// handleQuotaSet answers dispatch.quota.set the way the daemon does: the quota
// is normalized before it is stored, and the stored quota is the answer.
func (g *promptGateway) handleQuotaSet(_ context.Context, params json.RawMessage) (any, error) {
	var quota protocol.SwarmConcurrencyPolicy
	if err := json.Unmarshal(params, &quota); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.failures[client.MethodDispatchQuotaSet]; err != nil {
		return nil, err
	}
	g.quotaSetCalls++
	stored := quota.Normalize()
	g.quota = stored
	g.lastSetQuota = &stored
	return g.quotaView(), nil
}

// runPromptModule drives one command of the prompt module over the gateway
// socket and reports its exit code with everything it printed.
func runPromptModule(t *testing.T, socket string, args ...string) (int, string, string) {
	t.Helper()
	c, stdout, stderr := newSocketCLI(t, socket)
	command := append(append([]string{}, args...), "--socket", socket)
	var code int
	switch {
	case command[0] == "prompt":
		code = c.runPromptCommand(command[1:])
	case len(command) > 1 && command[0] == "dispatch" && command[1] == "quota":
		code = c.runDispatchQuotaCommand(command[2:])
	default:
		t.Fatalf("the prompt module has no command %v", args)
	}
	return code, stdout.String(), stderr.String()
}

// promptSummaryLine renders one label and value pair the way the summaries of
// the module print it.
func promptSummaryLine(width int, label, value string) string {
	return fmt.Sprintf("%-*s %s", width, label, value)
}

// TestPromptShowReportsTheStoredPolicy pins the text summary of hc prompt show.
func TestPromptShowReportsTheStoredPolicy(t *testing.T) {
	socket, state := startPromptGateway(t)
	state.seedPolicy(protocol.PromptInjectionPolicy{
		Enabled:            promptFlagBool(true),
		ResponseLanguage:   "zh-tw",
		CustomInstructions: "Answer in Traditional Chinese.\nNever use emoji.",
		InjectSubagents:    promptFlagBool(false),
	})

	code, stdout, stderr := runPromptModule(t, socket, "prompt", "show")
	if code != exitOK {
		t.Fatalf("prompt show = %d, want 0: %s", code, stderr)
	}
	for _, want := range []string{
		promptSummaryLine(promptLabelWidth, "enabled", "yes"),
		promptSummaryLine(promptLabelWidth, "language", "zh-TW"),
		promptSummaryLine(promptLabelWidth, "inject subagents", "no"),
		promptSummaryLine(promptLabelWidth, "custom", "Answer in Traditional Chinese."),
		strings.Repeat(" ", promptLabelWidth+1) + "Never use emoji.",
		promptSummaryLine(promptLabelWidth, "languages", "auto, en, zh-TW, zh-CN, ja"),
		promptSummaryLine(promptLabelWidth, "limits",
			"language 64 characters, custom instructions 8192 bytes"),
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("prompt show stdout = %q, want it to hold %q", stdout, want)
		}
	}
}

// TestPromptShowPrintsAnEmptyCustomBlockAsADash pins that an unset custom block
// still reads as a filled cell.
func TestPromptShowPrintsAnEmptyCustomBlockAsADash(t *testing.T) {
	socket, _ := startPromptGateway(t)
	code, stdout, stderr := runPromptModule(t, socket, "prompt", "show")
	if code != exitOK {
		t.Fatalf("prompt show = %d, want 0: %s", code, stderr)
	}
	if want := promptSummaryLine(promptLabelWidth, "custom", "-"); !strings.Contains(stdout, want) {
		t.Errorf("prompt show stdout = %q, want it to hold %q", stdout, want)
	}
	if want := promptSummaryLine(promptLabelWidth, "language", "auto"); !strings.Contains(stdout, want) {
		t.Errorf("prompt show stdout = %q, want it to hold %q", stdout, want)
	}
}

// TestPromptShowJSONCarriesThePolicyMetadata pins the JSON document of hc prompt
// show --json.
func TestPromptShowJSONCarriesThePolicyMetadata(t *testing.T) {
	socket, state := startPromptGateway(t)
	state.seedPolicy(protocol.PromptInjectionPolicy{
		Enabled:            promptFlagBool(false),
		ResponseLanguage:   "ja",
		CustomInstructions: "Answer briefly.",
		InjectSubagents:    promptFlagBool(true),
	})

	code, stdout, stderr := runPromptModule(t, socket, "prompt", "show", "--json")
	if code != exitOK {
		t.Fatalf("prompt show --json = %d, want 0: %s", code, stderr)
	}
	var view client.PromptSettingsView
	if err := json.Unmarshal([]byte(stdout), &view); err != nil {
		t.Fatalf("prompt show --json printed %q, want one JSON document: %v", stdout, err)
	}
	if view.Policy.IsEnabled() {
		t.Error("policy.enabled = true, want the stored false")
	}
	if view.Policy.ResponseLanguage != "ja" {
		t.Errorf("policy.responseLanguage = %q, want ja", view.Policy.ResponseLanguage)
	}
	if view.Policy.CustomInstructions != "Answer briefly." {
		t.Errorf("policy.customInstructions = %q, want the stored block", view.Policy.CustomInstructions)
	}
	if !view.Policy.InjectsSubagents() {
		t.Error("policy.injectSubagents = false, want the stored true")
	}
	if len(view.ResponseLanguages) != len(protocol.ResponseLanguageValues()) {
		t.Errorf("responseLanguages = %v, want the built-in presets", view.ResponseLanguages)
	}
	if view.Limits.MaxResponseLanguageLength != protocol.MaxResponseLanguageLength {
		t.Errorf("limits.maxResponseLanguageLength = %d, want %d",
			view.Limits.MaxResponseLanguageLength, protocol.MaxResponseLanguageLength)
	}
	if view.Limits.MaxCustomInstructionsBytes != protocol.MaxCustomInstructionsBytes {
		t.Errorf("limits.maxCustomInstructionsBytes = %d, want %d",
			view.Limits.MaxCustomInstructionsBytes, protocol.MaxCustomInstructionsBytes)
	}
}

// TestPromptSetOverwritesOnlyTheNamedFlags pins that hc prompt set reads the
// stored policy first, so one flag never resets the fields the user left alone.
func TestPromptSetOverwritesOnlyTheNamedFlags(t *testing.T) {
	socket, state := startPromptGateway(t)
	state.seedPolicy(protocol.PromptInjectionPolicy{
		Enabled:            promptFlagBool(false),
		ResponseLanguage:   "ja",
		CustomInstructions: "Keep answers short.",
		InjectSubagents:    promptFlagBool(false),
	})

	code, stdout, stderr := runPromptModule(t, socket, "prompt", "set", "--lang", "zh_tw")
	if code != exitOK {
		t.Fatalf("prompt set = %d, want 0: %s", code, stderr)
	}
	if !strings.Contains(stdout, "saved prompt settings") {
		t.Errorf("prompt set stdout = %q, want the saved summary", stdout)
	}
	if want := promptSummaryLine(promptLabelWidth, "language", "zh-TW"); !strings.Contains(stdout, want) {
		t.Errorf("prompt set stdout = %q, want it to hold %q", stdout, want)
	}
	snap := state.snapshot()
	if snap.setCalls != 1 {
		t.Fatalf("prompt.settings.set calls = %d, want 1", snap.setCalls)
	}
	if snap.lastSetPolicy == nil {
		t.Fatal("the daemon saw no policy payload")
	}
	if snap.lastSetPolicy.ResponseLanguage != "zh-TW" {
		t.Errorf("responseLanguage = %q, want the canonical zh-TW", snap.lastSetPolicy.ResponseLanguage)
	}
	if snap.lastSetPolicy.IsEnabled() {
		t.Error("enabled = true, want the stored false untouched")
	}
	if snap.lastSetPolicy.InjectsSubagents() {
		t.Error("injectSubagents = true, want the stored false untouched")
	}
	if snap.lastSetPolicy.CustomInstructions != "Keep answers short." {
		t.Errorf("customInstructions = %q, want the stored block untouched", snap.lastSetPolicy.CustomInstructions)
	}
	if snap.policy.ResponseLanguage != "zh-TW" {
		t.Errorf("stored responseLanguage = %q, want zh-TW", snap.policy.ResponseLanguage)
	}
}

// TestPromptSetTurnsInjectionAndSubagentsOff pins the two boolean flags.
func TestPromptSetTurnsInjectionAndSubagentsOff(t *testing.T) {
	socket, state := startPromptGateway(t)

	code, stdout, stderr := runPromptModule(t, socket, "prompt", "set",
		"--enabled=false", "--inject-subagents=false")
	if code != exitOK {
		t.Fatalf("prompt set = %d, want 0: %s", code, stderr)
	}
	if want := promptSummaryLine(promptLabelWidth, "enabled", "no"); !strings.Contains(stdout, want) {
		t.Errorf("prompt set stdout = %q, want it to hold %q", stdout, want)
	}
	if want := promptSummaryLine(promptLabelWidth, "inject subagents", "no"); !strings.Contains(stdout, want) {
		t.Errorf("prompt set stdout = %q, want it to hold %q", stdout, want)
	}
	snap := state.snapshot()
	if snap.lastSetPolicy == nil {
		t.Fatal("the daemon saw no policy payload")
	}
	if snap.lastSetPolicy.IsEnabled() {
		t.Error("enabled = true, want false")
	}
	if snap.lastSetPolicy.InjectsSubagents() {
		t.Error("injectSubagents = true, want false")
	}
	if snap.lastSetPolicy.ResponseLanguage != protocol.DefaultResponseLanguage {
		t.Errorf("responseLanguage = %q, want the default %q",
			snap.lastSetPolicy.ResponseLanguage, protocol.DefaultResponseLanguage)
	}
}

// TestPromptSetStoresAndClearsTheCustomInstructions pins the custom block.
func TestPromptSetStoresAndClearsTheCustomInstructions(t *testing.T) {
	socket, state := startPromptGateway(t)

	code, _, stderr := runPromptModule(t, socket, "prompt", "set", "--custom", "Answer in bullet points.")
	if code != exitOK {
		t.Fatalf("prompt set --custom = %d, want 0: %s", code, stderr)
	}
	snap := state.snapshot()
	if snap.lastSetPolicy == nil || snap.lastSetPolicy.CustomInstructions != "Answer in bullet points." {
		t.Fatalf("stored customInstructions = %+v, want the given block", snap.lastSetPolicy)
	}

	code, stdout, stderr := runPromptModule(t, socket, "prompt", "set", "--custom", "")
	if code != exitOK {
		t.Fatalf("prompt set --custom= = %d, want 0: %s", code, stderr)
	}
	if want := promptSummaryLine(promptLabelWidth, "custom", "-"); !strings.Contains(stdout, want) {
		t.Errorf("prompt set stdout = %q, want it to hold %q", stdout, want)
	}
	snap = state.snapshot()
	if snap.lastSetPolicy == nil || snap.lastSetPolicy.CustomInstructions != "" {
		t.Fatalf("stored customInstructions = %+v, want it cleared", snap.lastSetPolicy)
	}
}

// TestPromptSetPrintsJSONWhenAsked pins the JSON document of hc prompt set
// --json.
func TestPromptSetPrintsJSONWhenAsked(t *testing.T) {
	socket, _ := startPromptGateway(t)

	code, stdout, stderr := runPromptModule(t, socket, "prompt", "set", "--lang", "en", "--json")
	if code != exitOK {
		t.Fatalf("prompt set --json = %d, want 0: %s", code, stderr)
	}
	var view client.PromptSettingsView
	if err := json.Unmarshal([]byte(stdout), &view); err != nil {
		t.Fatalf("prompt set --json printed %q, want one JSON document: %v", stdout, err)
	}
	if view.Policy.ResponseLanguage != "en" {
		t.Errorf("policy.responseLanguage = %q, want en", view.Policy.ResponseLanguage)
	}
	if !view.Policy.IsEnabled() {
		t.Error("policy.enabled = false, want the default true")
	}
}

// TestPromptPreviewRendersTheWholePrelude pins that hc prompt preview prints
// the rendered text in full under the token estimate.
func TestPromptPreviewRendersTheWholePrelude(t *testing.T) {
	socket, state := startPromptGateway(t)
	state.seedPolicy(protocol.PromptInjectionPolicy{
		Enabled:            promptFlagBool(true),
		ResponseLanguage:   "zh-TW",
		CustomInstructions: "Answer in Traditional Chinese.",
		InjectSubagents:    promptFlagBool(true),
	})

	code, stdout, stderr := runPromptModule(t, socket, "prompt", "preview")
	if code != exitOK {
		t.Fatalf("prompt preview = %d, want 0: %s", code, stderr)
	}
	for _, want := range []string{
		promptSummaryLine(promptPreviewLabelWidth, "role", "worker"),
		promptSummaryLine(promptPreviewLabelWidth, "language", "zh-TW"),
		promptSummaryLine(promptPreviewLabelWidth, "tokens", fmt.Sprintf("%d", promptGatewayTokenEstimate)),
		"HoneyComb Prelude",
		"role: worker",
		"Answer in zh-TW.",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("prompt preview stdout = %q, want it to hold %q", stdout, want)
		}
	}
	snap := state.snapshot()
	if snap.lastPreview == nil {
		t.Fatal("the daemon saw no preview request")
	}
	if snap.lastPreview.Role != protocol.RunRoleWorker {
		t.Errorf("preview role = %q, want the default %q", snap.lastPreview.Role, protocol.RunRoleWorker)
	}
	if snap.lastPreview.ProjectID != "" || snap.lastPreview.SystemPrompt != "" {
		t.Errorf("preview request = %+v, want no project and no system prompt", snap.lastPreview)
	}
	if snap.lastPreview.Policy != nil {
		t.Errorf("preview request policy = %+v, want the stored settings", snap.lastPreview.Policy)
	}
}

// TestPromptPreviewSendsTheRoleProjectAndSystemPrompt pins the flags of hc
// prompt preview.
func TestPromptPreviewSendsTheRoleProjectAndSystemPrompt(t *testing.T) {
	socket, state := startPromptGateway(t)

	code, stdout, stderr := runPromptModule(t, socket, "prompt", "preview",
		"--role", "LEAD", "--project", "p-1", "--system-prompt", "You are terse.")
	if code != exitOK {
		t.Fatalf("prompt preview = %d, want 0: %s", code, stderr)
	}
	if !strings.Contains(stdout, "role: lead") {
		t.Errorf("prompt preview stdout = %q, want the lead prelude", stdout)
	}
	if want := promptSummaryLine(promptPreviewLabelWidth, "role", "lead"); !strings.Contains(stdout, want) {
		t.Errorf("prompt preview stdout = %q, want it to hold %q", stdout, want)
	}
	snap := state.snapshot()
	if snap.lastPreview == nil {
		t.Fatal("the daemon saw no preview request")
	}
	if snap.lastPreview.Role != protocol.RunRoleLead {
		t.Errorf("preview role = %q, want %q", snap.lastPreview.Role, protocol.RunRoleLead)
	}
	if snap.lastPreview.ProjectID != "p-1" {
		t.Errorf("preview project = %q, want p-1", snap.lastPreview.ProjectID)
	}
	if snap.lastPreview.SystemPrompt != "You are terse." {
		t.Errorf("preview system prompt = %q, want the given text", snap.lastPreview.SystemPrompt)
	}
}

// TestPromptPreviewPrintsJSONWhenAsked pins the JSON document of hc prompt
// preview --json.
func TestPromptPreviewPrintsJSONWhenAsked(t *testing.T) {
	socket, _ := startPromptGateway(t)

	code, stdout, stderr := runPromptModule(t, socket, "prompt", "preview", "--json")
	if code != exitOK {
		t.Fatalf("prompt preview --json = %d, want 0: %s", code, stderr)
	}
	var result client.PromptPreviewResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("prompt preview --json printed %q, want one JSON document: %v", stdout, err)
	}
	if result.Role != protocol.RunRoleWorker {
		t.Errorf("role = %q, want %q", result.Role, protocol.RunRoleWorker)
	}
	if !strings.Contains(result.Rendered, "HoneyComb Prelude") {
		t.Errorf("rendered = %q, want the rendered prelude", result.Rendered)
	}
	if result.EstimatedTokens != promptGatewayTokenEstimate {
		t.Errorf("estimatedTokens = %d, want %d", result.EstimatedTokens, promptGatewayTokenEstimate)
	}
	if result.ResponseLanguage != protocol.DefaultResponseLanguage {
		t.Errorf("responseLanguage = %q, want %q", result.ResponseLanguage, protocol.DefaultResponseLanguage)
	}
}

// TestDispatchQuotaShowReportsBothPools pins the text summary of hc dispatch
// quota show.
func TestDispatchQuotaShowReportsBothPools(t *testing.T) {
	socket, state := startPromptGateway(t)
	state.seedQuota(protocol.SwarmConcurrencyPolicy{
		WorkBeePerSession: 8,
		WorkBeeOverall:    12,
		PeerPerSession:    2,
		PeerOverall:       4,
	})

	code, stdout, stderr := runPromptModule(t, socket, "dispatch", "quota", "show")
	if code != exitOK {
		t.Fatalf("dispatch quota show = %d, want 0: %s", code, stderr)
	}
	for _, want := range []string{
		promptSummaryLine(quotaLabelWidth, "workbee per session", "8"),
		promptSummaryLine(quotaLabelWidth, "workbee overall", "12"),
		promptSummaryLine(quotaLabelWidth, "peer per session", "2"),
		promptSummaryLine(quotaLabelWidth, "peer overall", "4"),
		promptSummaryLine(quotaLabelWidth, "max workbee", fmt.Sprintf("%d", protocol.MaxWorkBeeConcurrency)),
		promptSummaryLine(quotaLabelWidth, "max peer", fmt.Sprintf("%d", protocol.MaxPeerConcurrency)),
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("dispatch quota show stdout = %q, want it to hold %q", stdout, want)
		}
	}
}

// TestDispatchQuotaShowJSONCarriesTheCeilings pins the JSON document of hc
// dispatch quota show --json.
func TestDispatchQuotaShowJSONCarriesTheCeilings(t *testing.T) {
	socket, _ := startPromptGateway(t)

	code, stdout, stderr := runPromptModule(t, socket, "dispatch", "quota", "show", "--json")
	if code != exitOK {
		t.Fatalf("dispatch quota show --json = %d, want 0: %s", code, stderr)
	}
	var view client.DispatchQuotaView
	if err := json.Unmarshal([]byte(stdout), &view); err != nil {
		t.Fatalf("dispatch quota show --json printed %q, want one JSON document: %v", stdout, err)
	}
	if view.Policy != protocol.DefaultSwarmConcurrencyPolicy() {
		t.Errorf("policy = %+v, want the default quota", view.Policy)
	}
	if view.Limits.MaxWorkBeeConcurrency != protocol.MaxWorkBeeConcurrency {
		t.Errorf("limits.maxWorkBeeConcurrency = %d, want %d",
			view.Limits.MaxWorkBeeConcurrency, protocol.MaxWorkBeeConcurrency)
	}
	if view.Limits.MaxPeerConcurrency != protocol.MaxPeerConcurrency {
		t.Errorf("limits.maxPeerConcurrency = %d, want %d",
			view.Limits.MaxPeerConcurrency, protocol.MaxPeerConcurrency)
	}
}

// TestDispatchQuotaSetOverwritesOnlyTheNamedPools pins that hc dispatch quota
// set reads the stored quota first, so one pool never resets the other.
func TestDispatchQuotaSetOverwritesOnlyTheNamedPools(t *testing.T) {
	socket, state := startPromptGateway(t)

	code, stdout, stderr := runPromptModule(t, socket, "dispatch", "quota", "set",
		"--peer-per-session", "2", "--peer-overall", "6")
	if code != exitOK {
		t.Fatalf("dispatch quota set = %d, want 0: %s", code, stderr)
	}
	if !strings.Contains(stdout, "saved dispatch quota") {
		t.Errorf("dispatch quota set stdout = %q, want the saved summary", stdout)
	}
	if want := promptSummaryLine(quotaLabelWidth, "peer overall", "6"); !strings.Contains(stdout, want) {
		t.Errorf("dispatch quota set stdout = %q, want it to hold %q", stdout, want)
	}
	snap := state.snapshot()
	if snap.quotaSetCalls != 1 {
		t.Fatalf("dispatch.quota.set calls = %d, want 1", snap.quotaSetCalls)
	}
	if snap.lastSetQuota == nil {
		t.Fatal("the daemon saw no quota payload")
	}
	want := protocol.SwarmConcurrencyPolicy{
		WorkBeePerSession: protocol.DefaultWorkBeePerSession,
		WorkBeeOverall:    protocol.DefaultWorkBeeOverall,
		PeerPerSession:    2,
		PeerOverall:       6,
	}
	if *snap.lastSetQuota != want {
		t.Errorf("quota payload = %+v, want %+v", *snap.lastSetQuota, want)
	}
	if snap.quota != want {
		t.Errorf("stored quota = %+v, want %+v", snap.quota, want)
	}
}

// TestDispatchQuotaSetRestoresDefaultsWithZero pins that a zero quota falls
// back to the default of the pool instead of storing a zero.
func TestDispatchQuotaSetRestoresDefaultsWithZero(t *testing.T) {
	socket, state := startPromptGateway(t)
	state.seedQuota(protocol.SwarmConcurrencyPolicy{
		WorkBeePerSession: 8,
		WorkBeeOverall:    12,
		PeerPerSession:    2,
		PeerOverall:       4,
	})

	code, _, stderr := runPromptModule(t, socket, "dispatch", "quota", "set", "--workbee-overall", "0")
	if code != exitOK {
		t.Fatalf("dispatch quota set = %d, want 0: %s", code, stderr)
	}
	snap := state.snapshot()
	if snap.lastSetQuota == nil {
		t.Fatal("the daemon saw no quota payload")
	}
	if snap.lastSetQuota.WorkBeeOverall != protocol.DefaultWorkBeeOverall {
		t.Errorf("workBeeOverall = %d, want the default %d",
			snap.lastSetQuota.WorkBeeOverall, protocol.DefaultWorkBeeOverall)
	}
	if snap.lastSetQuota.WorkBeePerSession != 8 {
		t.Errorf("workBeePerSession = %d, want the stored 8", snap.lastSetQuota.WorkBeePerSession)
	}
}

// TestDispatchQuotaSetPrintsJSONWhenAsked pins the JSON document of hc dispatch
// quota set --json.
func TestDispatchQuotaSetPrintsJSONWhenAsked(t *testing.T) {
	socket, _ := startPromptGateway(t)

	code, stdout, stderr := runPromptModule(t, socket, "dispatch", "quota", "set",
		"--workbee-per-session", "4", "--workbee-overall", "6", "--json")
	if code != exitOK {
		t.Fatalf("dispatch quota set --json = %d, want 0: %s", code, stderr)
	}
	var view client.DispatchQuotaView
	if err := json.Unmarshal([]byte(stdout), &view); err != nil {
		t.Fatalf("dispatch quota set --json printed %q, want one JSON document: %v", stdout, err)
	}
	if view.Policy.WorkBeePerSession != 4 || view.Policy.WorkBeeOverall != 6 {
		t.Errorf("policy = %+v, want the workbee pool set to 4 and 6", view.Policy)
	}
	if view.Policy.PeerPerSession != protocol.DefaultPeerPerSession ||
		view.Policy.PeerOverall != protocol.DefaultPeerOverall {
		t.Errorf("policy = %+v, want the peer pool untouched", view.Policy)
	}
}

// TestPromptCommandsRejectInvalidArguments pins that a malformed command line
// stops with the usage exit code before the daemon stores anything.
func TestPromptCommandsRejectInvalidArguments(t *testing.T) {
	socket, state := startPromptGateway(t)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"prompt without a subcommand", []string{"prompt"}, "prompt needs a subcommand: show, set or preview"},
		{"unknown prompt subcommand", []string{"prompt", "toggle"}, "unknown prompt subcommand \"toggle\""},
		{"prompt show argument", []string{"prompt", "show", "extra"}, "prompt show takes no positional argument"},
		{"prompt set without a flag", []string{"prompt", "set"},
			"prompt set needs at least one of --enabled, --lang, --custom or --inject-subagents"},
		{"prompt set argument", []string{"prompt", "set", "--lang", "en", "extra"},
			"prompt set takes no positional argument"},
		{"language too long", []string{"prompt", "set", "--lang",
			strings.Repeat("a", protocol.MaxResponseLanguageLength+1)}, "responseLanguage"},
		{"preview role", []string{"prompt", "preview", "--role", "reviewer"},
			"--role must be lead or worker"},
		{"prompt preview argument", []string{"prompt", "preview", "extra"},
			"prompt preview takes no positional argument"},
		{"quota without a subcommand", []string{"dispatch", "quota"},
			"dispatch quota needs a subcommand: show or set"},
		{"unknown quota subcommand", []string{"dispatch", "quota", "reset"},
			"unknown dispatch quota subcommand \"reset\""},
		{"quota show argument", []string{"dispatch", "quota", "show", "extra"},
			"dispatch quota show takes no positional argument"},
		{"quota set without a flag", []string{"dispatch", "quota", "set"},
			"dispatch quota set needs at least one of"},
		{"quota set argument", []string{"dispatch", "quota", "set", "--peer-overall", "6", "extra"},
			"dispatch quota set takes no positional argument"},
		{"quota above the ceiling", []string{"dispatch", "quota", "set", "--peer-overall", "99"},
			"must be at most 16"},
		{"negative quota", []string{"dispatch", "quota", "set", "--peer-per-session", "-1"},
			"must be greater than or equal to 0"},
		{"session quota above the overall", []string{"dispatch", "quota", "set", "--peer-per-session", "9"},
			"must not exceed peerOverall"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runPromptModule(t, socket, tc.args...)
			if code != exitUsage {
				t.Fatalf("%v = %d, want the usage exit code %d: %s", tc.args, code, exitUsage, stderr)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Errorf("stderr = %q, want it to hold %q", stderr, tc.want)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want nothing on a usage error", stdout)
			}
		})
	}
	snap := state.snapshot()
	if snap.setCalls != 0 || snap.quotaSetCalls != 0 {
		t.Fatalf("the daemon stored %d policies and %d quotas, want none",
			snap.setCalls, snap.quotaSetCalls)
	}
}

// TestPromptCommandsReportDaemonFailures pins that a failing daemon method is
// reported on stderr with its own message and the exit code of a failure.
func TestPromptCommandsReportDaemonFailures(t *testing.T) {
	failure := &client.RPCError{Code: -32603, Message: "the settings store is unavailable"}
	cases := []struct {
		name   string
		method string
		args   []string
		want   string
	}{
		{"prompt show", client.MethodPromptSettingsGet, []string{"prompt", "show"}, "read the prompt settings"},
		{"prompt set", client.MethodPromptSettingsSet, []string{"prompt", "set", "--lang", "en"},
			"write the prompt settings"},
		{"prompt preview", client.MethodPromptPreview, []string{"prompt", "preview"},
			"render the prompt preview"},
		{"quota show", client.MethodDispatchQuotaGet, []string{"dispatch", "quota", "show"},
			"read the dispatch quota"},
		{"quota set", client.MethodDispatchQuotaSet, []string{"dispatch", "quota", "set", "--peer-overall", "6"},
			"write the dispatch quota"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			socket, state := startPromptGateway(t)
			state.fail(tc.method, failure)
			code, stdout, stderr := runPromptModule(t, socket, tc.args...)
			if code != exitError {
				t.Fatalf("%v = %d, want the failure exit code %d", tc.args, code, exitError)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Errorf("stderr = %q, want it to hold %q", stderr, tc.want)
			}
			if !strings.Contains(stderr, failure.Message) {
				t.Errorf("stderr = %q, want it to hold the daemon message %q", stderr, failure.Message)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want nothing on a failed call", stdout)
			}
		})
	}
}

// TestPromptCommandsNeedADaemonWithThePromptSurface pins that a client of an
// older SDK is refused with a described error instead of a panic.
func TestPromptCommandsNeedADaemonWithThePromptSurface(t *testing.T) {
	cases := []struct {
		name string
		run  func(*cli) int
	}{
		{"prompt show", func(c *cli) int { return c.runPromptCommand([]string{"show"}) }},
		{"dispatch quota show", func(c *cli) int { return c.runDispatchQuotaCommand([]string{"show"}) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _, stderr := newTestCLI(newFakeDaemon(t))
			c.dial = func(string, time.Duration) (client.HoneyCombClient, error) {
				return &plainDaemon{}, nil
			}
			if code := tc.run(c); code != exitError {
				t.Fatalf("%s = %d, want %d", tc.name, code, exitError)
			}
			if !strings.Contains(stderr.String(), "does not serve the prompt surface") {
				t.Fatalf("stderr = %q, want a described failure", stderr.String())
			}
		})
	}
}

// TestPromptCommandsReportAMissingSocket pins that an unreachable daemon is a
// described failure and not a silent success.
func TestPromptCommandsReportAMissingSocket(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nothing.sock")
	code, stdout, stderr := runPromptModule(t, missing, "prompt", "show")
	if code != exitError {
		t.Fatalf("prompt show = %d, want %d", code, exitError)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
	if !strings.Contains(stderr, "hc: ") {
		t.Errorf("stderr = %q, want a described failure", stderr)
	}
}
