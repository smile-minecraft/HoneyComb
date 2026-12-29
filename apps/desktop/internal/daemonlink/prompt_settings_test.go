package daemonlink_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// promptBoolPtr returns a pointer to a copy of value, for the optional policy
// flags a test sets explicitly.
func promptBoolPtr(value bool) *bool {
	v := value
	return &v
}

// promptRequests hands the requests a fake daemon received back to the test
// goroutine, so the assertions never touch a value the handler wrote.
func promptRequests(capacity int) chan fakeRPC {
	return make(chan fakeRPC, capacity)
}

// TestPromptSettingsContractConstants pins the method and event names of the
// prompt settings, preview and dispatch quota bridge, and fails unless every
// one of them is distinct.
func TestPromptSettingsContractConstants(t *testing.T) {
	constants := []struct {
		name string
		got  string
		want string
	}{
		{"MethodPromptSettingsGet", daemonlink.MethodPromptSettingsGet, "prompt.settings.get"},
		{"MethodPromptSettingsSet", daemonlink.MethodPromptSettingsSet, "prompt.settings.set"},
		{"MethodPromptPreview", daemonlink.MethodPromptPreview, "prompt.preview"},
		{"MethodDispatchQuotaGet", daemonlink.MethodDispatchQuotaGet, "dispatch.quota.get"},
		{"MethodDispatchQuotaSet", daemonlink.MethodDispatchQuotaSet, "dispatch.quota.set"},
		{"EventPromptSettingsChanged", daemonlink.EventPromptSettingsChanged, "prompt.settings.changed"},
		{"EventDispatchQuotaChanged", daemonlink.EventDispatchQuotaChanged, "dispatch.quota.changed"},
	}
	seen := map[string]string{}
	for _, tc := range constants {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
		if other, dup := seen[tc.got]; dup {
			t.Errorf("%s reuses the name %q of %s", tc.name, tc.got, other)
		}
		seen[tc.got] = tc.name
	}
}

// TestPromptSettingsViewJSONRoundTrip proves the wire shape of the prompt
// settings view: the policy, the language presets and the caps survive a round
// trip through JSON under the names the daemon serves.
func TestPromptSettingsViewJSONRoundTrip(t *testing.T) {
	want := daemonlink.PromptSettingsView{
		Policy: protocol.PromptInjectionPolicy{
			Enabled:            promptBoolPtr(false),
			ResponseLanguage:   "ja",
			CustomInstructions: "Answer in short sentences.",
			InjectSubagents:    promptBoolPtr(true),
		},
		ResponseLanguages: []string{"auto", "en", "ja"},
		Limits: daemonlink.PromptSettingsLimits{
			MaxResponseLanguageLength:  64,
			MaxCustomInstructionsBytes: 4096,
		},
	}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	for _, key := range []string{
		`"policy"`, `"enabled":false`, `"responseLanguage":"ja"`,
		`"customInstructions":"Answer in short sentences."`, `"injectSubagents":true`,
		`"responseLanguages":["auto","en","ja"]`,
		`"limits":{"maxResponseLanguageLength":64,"maxCustomInstructionsBytes":4096}`,
	} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("Marshal() = %s, want it to carry %s", raw, key)
		}
	}

	var got daemonlink.PromptSettingsView
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}
}

// TestDispatchQuotaViewJSONRoundTrip proves the wire shape of the swarm quota
// view: both pools of the policy and both hard ceilings under the names the
// daemon serves.
func TestDispatchQuotaViewJSONRoundTrip(t *testing.T) {
	want := daemonlink.DispatchQuotaView{
		Policy: protocol.SwarmConcurrencyPolicy{
			WorkBeePerSession: 8,
			WorkBeeOverall:    16,
			PeerPerSession:    2,
			PeerOverall:       6,
		},
		Limits: daemonlink.DispatchQuotaLimits{
			MaxWorkBeeConcurrency: protocol.MaxWorkBeeConcurrency,
			MaxPeerConcurrency:    protocol.MaxPeerConcurrency,
		},
	}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	for _, key := range []string{
		`"policy":{"workBeePerSession":8,"workBeeOverall":16,"peerPerSession":2,"peerOverall":6}`,
		`"limits":{"maxWorkBeeConcurrency":32,"maxPeerConcurrency":16}`,
	} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("Marshal() = %s, want it to carry %s", raw, key)
		}
	}

	var got daemonlink.DispatchQuotaView
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if got != want {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}
}

// TestDefaultPromptAndQuotaViewsMatchTheProtocolDefaults checks that the views
// a window falls back to when a daemon serves no settings yet carry the
// protocol defaults and ceilings.
func TestDefaultPromptAndQuotaViewsMatchTheProtocolDefaults(t *testing.T) {
	view := daemonlink.DefaultPromptSettingsView()
	if !view.Policy.IsEnabled() || !view.Policy.InjectsSubagents() {
		t.Errorf("default policy = %+v, want injection and subagents on", view.Policy)
	}
	if view.Policy.ResponseLanguage != protocol.DefaultResponseLanguage {
		t.Errorf("default response language = %q, want %q", view.Policy.ResponseLanguage,
			protocol.DefaultResponseLanguage)
	}
	if !reflect.DeepEqual(view.ResponseLanguages, protocol.ResponseLanguageValues()) {
		t.Errorf("default response languages = %v, want %v", view.ResponseLanguages,
			protocol.ResponseLanguageValues())
	}
	if view.Limits.MaxResponseLanguageLength != protocol.MaxResponseLanguageLength {
		t.Errorf("max response language length = %d, want %d",
			view.Limits.MaxResponseLanguageLength, protocol.MaxResponseLanguageLength)
	}
	if view.Limits.MaxCustomInstructionsBytes != protocol.MaxCustomInstructionsBytes {
		t.Errorf("max custom instructions bytes = %d, want %d",
			view.Limits.MaxCustomInstructionsBytes, protocol.MaxCustomInstructionsBytes)
	}

	quota := daemonlink.DefaultDispatchQuotaView()
	if quota.Policy != protocol.DefaultSwarmConcurrencyPolicy() {
		t.Errorf("default quota = %+v, want %+v", quota.Policy, protocol.DefaultSwarmConcurrencyPolicy())
	}
	if quota.Limits.MaxWorkBeeConcurrency != protocol.MaxWorkBeeConcurrency {
		t.Errorf("max WorkBee concurrency = %d, want %d",
			quota.Limits.MaxWorkBeeConcurrency, protocol.MaxWorkBeeConcurrency)
	}
	if quota.Limits.MaxPeerConcurrency != protocol.MaxPeerConcurrency {
		t.Errorf("max peer concurrency = %d, want %d",
			quota.Limits.MaxPeerConcurrency, protocol.MaxPeerConcurrency)
	}
}

// TestPromptSettingsRoundTripReadsAndNormalizesTheAnswer checks that
// prompt.settings.get is sent without parameters and that a daemon answering
// with a bare policy still yields a complete view.
func TestPromptSettingsRoundTripReadsAndNormalizesTheAnswer(t *testing.T) {
	requests := promptRequests(1)
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		requests <- rpc
		return json.RawMessage(`{"policy":{"responseLanguage":" zh_tw "}}`)
	})
	view, err := link.PromptSettings(daemontestContext(t))
	if err != nil {
		t.Fatalf("PromptSettings: %v", err)
	}

	sent := <-requests
	if sent.Method != daemonlink.MethodPromptSettingsGet {
		t.Errorf("method = %q, want %q", sent.Method, daemonlink.MethodPromptSettingsGet)
	}
	if len(sent.Params) != 0 {
		t.Errorf("params = %s, want none", sent.Params)
	}
	if view.Policy.Enabled == nil || !view.Policy.IsEnabled() {
		t.Errorf("policy enabled = %v, want an explicit true", view.Policy.Enabled)
	}
	if view.Policy.InjectSubagents == nil || !view.Policy.InjectsSubagents() {
		t.Errorf("policy injectSubagents = %v, want an explicit true", view.Policy.InjectSubagents)
	}
	if view.Policy.ResponseLanguage != protocol.ResponseLanguageTraditionalChinese {
		t.Errorf("response language = %q, want %q", view.Policy.ResponseLanguage,
			protocol.ResponseLanguageTraditionalChinese)
	}
	if !reflect.DeepEqual(view.ResponseLanguages, protocol.ResponseLanguageValues()) {
		t.Errorf("response languages = %v, want %v", view.ResponseLanguages,
			protocol.ResponseLanguageValues())
	}
	if view.Limits.MaxResponseLanguageLength != protocol.MaxResponseLanguageLength ||
		view.Limits.MaxCustomInstructionsBytes != protocol.MaxCustomInstructionsBytes {
		t.Errorf("limits = %+v, want the protocol caps", view.Limits)
	}
}

// TestSetPromptSettingsSendsTheNormalizedPolicy checks that prompt.settings.set
// carries the policy itself, normalized before it leaves, and that the answer
// is reported as the daemon stores it.
func TestSetPromptSettingsSendsTheNormalizedPolicy(t *testing.T) {
	requests := promptRequests(1)
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		requests <- rpc
		return json.RawMessage(`{"policy":{"enabled":false,"responseLanguage":"en","customInstructions":"Answer in short sentences.","injectSubagents":false}}`)
	})
	view, err := link.SetPromptSettings(daemontestContext(t), protocol.PromptInjectionPolicy{
		ResponseLanguage:   " zh_tw ",
		CustomInstructions: "  Answer in short sentences.  ",
	})
	if err != nil {
		t.Fatalf("SetPromptSettings: %v", err)
	}

	sent := <-requests
	if sent.Method != daemonlink.MethodPromptSettingsSet {
		t.Errorf("method = %q, want %q", sent.Method, daemonlink.MethodPromptSettingsSet)
	}
	var policy protocol.PromptInjectionPolicy
	if err := json.Unmarshal(sent.Params, &policy); err != nil {
		t.Fatalf("Unmarshal(prompt.settings.set params) error = %v", err)
	}
	if policy.Enabled == nil || !policy.IsEnabled() {
		t.Errorf("sent enabled = %v, want an explicit true", policy.Enabled)
	}
	if policy.InjectSubagents == nil || !policy.InjectsSubagents() {
		t.Errorf("sent injectSubagents = %v, want an explicit true", policy.InjectSubagents)
	}
	if policy.ResponseLanguage != protocol.ResponseLanguageTraditionalChinese {
		t.Errorf("sent response language = %q, want %q", policy.ResponseLanguage,
			protocol.ResponseLanguageTraditionalChinese)
	}
	if policy.CustomInstructions != "Answer in short sentences." {
		t.Errorf("sent custom instructions = %q, want the trimmed block", policy.CustomInstructions)
	}
	if view.Policy.IsEnabled() || view.Policy.InjectsSubagents() {
		t.Errorf("stored policy = %+v, want both flags off as the daemon stored them", view.Policy)
	}
	if view.Policy.ResponseLanguage != protocol.ResponseLanguageEnglish {
		t.Errorf("stored response language = %q, want %q", view.Policy.ResponseLanguage,
			protocol.ResponseLanguageEnglish)
	}
	if !reflect.DeepEqual(view.ResponseLanguages, protocol.ResponseLanguageValues()) {
		t.Errorf("response languages = %v, want the protocol presets", view.ResponseLanguages)
	}
}

// TestPreviewPromptCarriesTheRequestAndNormalizesTheAnswer checks that
// prompt.preview sends the role, the project, the system prompt and the policy
// override, and that an answer without a response language reads as the
// default one.
func TestPreviewPromptCarriesTheRequestAndNormalizesTheAnswer(t *testing.T) {
	requests := promptRequests(1)
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		requests <- rpc
		return json.RawMessage(`{"role":"reviewer","rendered":"Prelude: answer in Traditional Chinese.","estimatedTokens":42}`)
	})
	result, err := link.PreviewPrompt(daemontestContext(t), daemonlink.PromptPreviewRequest{
		Role:         "reviewer",
		ProjectID:    "proj-1",
		SystemPrompt: "You review code.",
		Policy: &protocol.PromptInjectionPolicy{
			Enabled:          promptBoolPtr(false),
			ResponseLanguage: " zh_tw ",
		},
	})
	if err != nil {
		t.Fatalf("PreviewPrompt: %v", err)
	}

	sent := <-requests
	if sent.Method != daemonlink.MethodPromptPreview {
		t.Errorf("method = %q, want %q", sent.Method, daemonlink.MethodPromptPreview)
	}
	var preview daemonlink.PromptPreviewRequest
	if err := json.Unmarshal(sent.Params, &preview); err != nil {
		t.Fatalf("Unmarshal(prompt.preview params) error = %v", err)
	}
	if preview.Role != "reviewer" || preview.ProjectID != "proj-1" || preview.SystemPrompt != "You review code." {
		t.Errorf("preview params = %+v, want the role, project and system prompt", preview)
	}
	if preview.Policy == nil || preview.Policy.IsEnabled() || preview.Policy.ResponseLanguage != " zh_tw " {
		t.Errorf("preview policy override = %+v, want the enabled false and en override", preview.Policy)
	}
	if result.Role != "reviewer" || result.Rendered != "Prelude: answer in Traditional Chinese." {
		t.Errorf("result = %+v, want the rendered Prelude prompt", result)
	}
	if result.EstimatedTokens != 42 {
		t.Errorf("estimated tokens = %d, want 42", result.EstimatedTokens)
	}
	if result.ResponseLanguage != protocol.DefaultResponseLanguage {
		t.Errorf("response language = %q, want %q", result.ResponseLanguage,
			protocol.DefaultResponseLanguage)
	}
}

// TestPreviewPromptSendsOnlyTheRoleWhenNothingElseIsSet checks that a preview
// of the default worker prompt leaves the optional fields out of the payload.
func TestPreviewPromptSendsOnlyTheRoleWhenNothingElseIsSet(t *testing.T) {
	requests := promptRequests(1)
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		requests <- rpc
		return json.RawMessage(`{"role":"worker","rendered":"Prelude","estimatedTokens":3,"responseLanguage":" zh_cn "}`)
	})
	result, err := link.PreviewPrompt(daemontestContext(t), daemonlink.PromptPreviewRequest{Role: "worker"})
	if err != nil {
		t.Fatalf("PreviewPrompt: %v", err)
	}

	sent := <-requests
	if strings.TrimSpace(string(sent.Params)) != `{"role":"worker"}` {
		t.Errorf("params = %s, want only the role", sent.Params)
	}
	if result.ResponseLanguage != protocol.ResponseLanguageSimplifiedChinese {
		t.Errorf("response language = %q, want %q", result.ResponseLanguage,
			protocol.ResponseLanguageSimplifiedChinese)
	}
}

// TestDispatchQuotaRoundTripNormalizesAZeroAnswer checks that
// dispatch.quota.get is sent without parameters and that a zero quota answered
// by the daemon reads as the default the daemon applies, with both ceilings.
func TestDispatchQuotaRoundTripNormalizesAZeroAnswer(t *testing.T) {
	requests := promptRequests(1)
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		requests <- rpc
		return json.RawMessage(`{"policy":{"workBeePerSession":0,"workBeeOverall":0,"peerPerSession":0,"peerOverall":0}}`)
	})
	view, err := link.DispatchQuota(daemontestContext(t))
	if err != nil {
		t.Fatalf("DispatchQuota: %v", err)
	}

	sent := <-requests
	if sent.Method != daemonlink.MethodDispatchQuotaGet {
		t.Errorf("method = %q, want %q", sent.Method, daemonlink.MethodDispatchQuotaGet)
	}
	if len(sent.Params) != 0 {
		t.Errorf("params = %s, want none", sent.Params)
	}
	if view.Policy != protocol.DefaultSwarmConcurrencyPolicy() {
		t.Errorf("policy = %+v, want %+v", view.Policy, protocol.DefaultSwarmConcurrencyPolicy())
	}
	if view.Limits.MaxWorkBeeConcurrency != protocol.MaxWorkBeeConcurrency ||
		view.Limits.MaxPeerConcurrency != protocol.MaxPeerConcurrency {
		t.Errorf("limits = %+v, want the protocol ceilings", view.Limits)
	}
}

// TestSetDispatchQuotaSendsTheNormalizedQuota checks that dispatch.quota.set
// carries the quota itself, with every zero pool filled by its default before
// it leaves, and that the answer is reported as the daemon stores it.
func TestSetDispatchQuotaSendsTheNormalizedQuota(t *testing.T) {
	requests := promptRequests(1)
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		requests <- rpc
		return json.RawMessage(`{"policy":{"workBeePerSession":4,"workBeeOverall":24,"peerPerSession":4,"peerOverall":8},"limits":{"maxWorkBeeConcurrency":32,"maxPeerConcurrency":16}}`)
	})
	view, err := link.SetDispatchQuota(daemontestContext(t), protocol.SwarmConcurrencyPolicy{WorkBeePerSession: 4})
	if err != nil {
		t.Fatalf("SetDispatchQuota: %v", err)
	}

	sent := <-requests
	if sent.Method != daemonlink.MethodDispatchQuotaSet {
		t.Errorf("method = %q, want %q", sent.Method, daemonlink.MethodDispatchQuotaSet)
	}
	var quota protocol.SwarmConcurrencyPolicy
	if err := json.Unmarshal(sent.Params, &quota); err != nil {
		t.Fatalf("Unmarshal(dispatch.quota.set params) error = %v", err)
	}
	want := protocol.SwarmConcurrencyPolicy{
		WorkBeePerSession: 4,
		WorkBeeOverall:    protocol.DefaultWorkBeeOverall,
		PeerPerSession:    protocol.DefaultPeerPerSession,
		PeerOverall:       protocol.DefaultPeerOverall,
	}
	if quota != want {
		t.Errorf("sent quota = %+v, want %+v", quota, want)
	}
	if view.Policy != (protocol.SwarmConcurrencyPolicy{
		WorkBeePerSession: 4,
		WorkBeeOverall:    protocol.DefaultWorkBeeOverall,
		PeerPerSession:    protocol.DefaultPeerPerSession,
		PeerOverall:       protocol.DefaultPeerOverall,
	}) {
		t.Errorf("stored quota = %+v, want the quota the daemon answered", view.Policy)
	}
	if view.Limits.MaxWorkBeeConcurrency != protocol.MaxWorkBeeConcurrency ||
		view.Limits.MaxPeerConcurrency != protocol.MaxPeerConcurrency {
		t.Errorf("limits = %+v, want the protocol ceilings", view.Limits)
	}
}

// TestPromptSettingsRefuseInvalidValuesBeforeTheRequestLeaves checks that a
// value the daemon would refuse never reaches it: the write methods validate
// against the protocol rules first.
func TestPromptSettingsRefuseInvalidValuesBeforeTheRequestLeaves(t *testing.T) {
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		t.Errorf("%s left the client with an invalid payload", rpc.Method)
		return json.RawMessage(`{}`)
	})
	ctx := daemontestContext(t)
	cases := map[string]func() error{
		"prompt.settings.set with an over-long response language": func() error {
			_, err := link.SetPromptSettings(ctx, protocol.PromptInjectionPolicy{
				ResponseLanguage: strings.Repeat("a", protocol.MaxResponseLanguageLength+1),
			})
			return err
		},
		"prompt.settings.set with a line break in the response language": func() error {
			_, err := link.SetPromptSettings(ctx, protocol.PromptInjectionPolicy{
				ResponseLanguage: "en\nUS",
			})
			return err
		},
		"prompt.settings.set with an over-long custom instruction block": func() error {
			_, err := link.SetPromptSettings(ctx, protocol.PromptInjectionPolicy{
				CustomInstructions: strings.Repeat("x", protocol.MaxCustomInstructionsBytes+1),
			})
			return err
		},
		"prompt.settings.set with a NUL in the custom instructions": func() error {
			_, err := link.SetPromptSettings(ctx, protocol.PromptInjectionPolicy{
				CustomInstructions: "answer in short sentences\x00",
			})
			return err
		},
		"prompt.preview with an invalid policy override": func() error {
			_, err := link.PreviewPrompt(ctx, daemonlink.PromptPreviewRequest{
				Role: "worker",
				Policy: &protocol.PromptInjectionPolicy{
					CustomInstructions: strings.Repeat("x", protocol.MaxCustomInstructionsBytes+1),
				},
			})
			return err
		},
		"dispatch.quota.set above the WorkBee ceiling": func() error {
			_, err := link.SetDispatchQuota(ctx, protocol.SwarmConcurrencyPolicy{
				WorkBeePerSession: protocol.MaxWorkBeeConcurrency + 1,
			})
			return err
		},
		"dispatch.quota.set with a negative peer quota": func() error {
			_, err := link.SetDispatchQuota(ctx, protocol.SwarmConcurrencyPolicy{
				PeerOverall: -1,
			})
			return err
		},
		"dispatch.quota.set with a per-session quota above the overall quota": func() error {
			_, err := link.SetDispatchQuota(ctx, protocol.SwarmConcurrencyPolicy{
				PeerPerSession: 10,
				PeerOverall:    8,
			})
			return err
		},
	}
	for name, call := range cases {
		name, call := name, call
		t.Run(name, func(t *testing.T) {
			err := call()
			if err == nil {
				t.Fatalf("%s should be refused before the request leaves", name)
			}
			if !strings.Contains(err.Error(), "daemonlink:") {
				t.Errorf("error = %v, want it to name the daemonlink bridge", err)
			}
		})
	}
}

// TestOlderDaemonDegradesToMethodNotFoundForPromptAndQuota checks that every
// method of the prompt settings and swarm quota bridge surfaces the daemon's
// method-not-found answer instead of failing the window.
func TestOlderDaemonDegradesToMethodNotFoundForPromptAndQuota(t *testing.T) {
	link := fakeDaemon(t, func(fakeRPC) any {
		return &daemonlink.RPCError{Code: daemonlink.CodeMethodNotFound, Message: "method not found"}
	})
	ctx := daemontestContext(t)
	checks := map[string]func() error{
		"prompt.settings.get": func() error { _, err := link.PromptSettings(ctx); return err },
		"prompt.settings.set": func() error {
			_, err := link.SetPromptSettings(ctx, protocol.DefaultPromptInjectionPolicy())
			return err
		},
		"prompt.preview": func() error {
			_, err := link.PreviewPrompt(ctx, daemonlink.PromptPreviewRequest{Role: "worker"})
			return err
		},
		"dispatch.quota.get": func() error { _, err := link.DispatchQuota(ctx); return err },
		"dispatch.quota.set": func() error {
			_, err := link.SetDispatchQuota(ctx, protocol.DefaultSwarmConcurrencyPolicy())
			return err
		},
	}
	for name, call := range checks {
		err := call()
		if !daemonlink.IsMethodNotFound(err) {
			t.Errorf("%s error = %v, want a method-not-found answer", name, err)
		}
	}
}

// TestPromptAndQuotaEventsAreRecognized checks that the two events the daemon
// publishes for the prompt settings and the swarm quota are the ones a window
// reads those surfaces again for, and that no other event asks for it.
func TestPromptAndQuotaEventsAreRecognized(t *testing.T) {
	for _, event := range []string{
		daemonlink.EventPromptSettingsChanged,
		daemonlink.EventDispatchQuotaChanged,
	} {
		if !daemonlink.IsPromptOrQuotaEvent(event) {
			t.Errorf("IsPromptOrQuotaEvent(%q) = false, want true", event)
		}
	}
	for _, event := range []string{
		"", "prompt", "prompt.settings", "prompt.settings.changed.extra",
		"dispatch.quota", "session.message", "mcp.changed",
	} {
		if daemonlink.IsPromptOrQuotaEvent(event) {
			t.Errorf("IsPromptOrQuotaEvent(%q) = true, want false", event)
		}
	}
	if !daemonlink.IsPromptSettingsEvent(daemonlink.EventPromptSettingsChanged) {
		t.Error("IsPromptSettingsEvent(prompt.settings.changed) = false, want true")
	}
	if daemonlink.IsPromptSettingsEvent(daemonlink.EventDispatchQuotaChanged) {
		t.Error("IsPromptSettingsEvent(dispatch.quota.changed) = true, want false")
	}
	if !daemonlink.IsDispatchQuotaEvent(daemonlink.EventDispatchQuotaChanged) {
		t.Error("IsDispatchQuotaEvent(dispatch.quota.changed) = false, want true")
	}
	if daemonlink.IsDispatchQuotaEvent(daemonlink.EventPromptSettingsChanged) {
		t.Error("IsDispatchQuotaEvent(prompt.settings.changed) = true, want false")
	}
	if daemonlink.EventPromptSettingsChanged == daemonlink.EventDispatchQuotaChanged {
		t.Errorf("the prompt and quota events must stay distinct: %q",
			daemonlink.EventPromptSettingsChanged)
	}
}

// TestPromptSettingsCallsStopWhenTheContextIsCancelled checks that a cancelled
// context stops the bridge before the request is answered.
func TestPromptSettingsCallsStopWhenTheContextIsCancelled(t *testing.T) {
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		t.Errorf("%s was sent on a cancelled context", rpc.Method)
		return json.RawMessage(`{"policy":{}}`)
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := link.PromptSettings(ctx); err == nil {
		t.Fatal("PromptSettings succeeded on a cancelled context")
	} else if !errors.Is(err, context.Canceled) {
		t.Errorf("PromptSettings error = %v, want context.Canceled", err)
	}
	if _, err := link.DispatchQuota(ctx); err == nil {
		t.Fatal("DispatchQuota succeeded on a cancelled context")
	} else if !errors.Is(err, context.Canceled) {
		t.Errorf("DispatchQuota error = %v, want context.Canceled", err)
	}
	if _, err := link.PreviewPrompt(ctx, daemonlink.PromptPreviewRequest{Role: "worker"}); err == nil {
		t.Fatal("PreviewPrompt succeeded on a cancelled context")
	} else if !errors.Is(err, context.Canceled) {
		t.Errorf("PreviewPrompt error = %v, want context.Canceled", err)
	}
}

// TestPromptSettingsCallsStopWhenTheirContextRunsOut checks that a bridge call
// whose own deadline runs out fails at that deadline instead of waiting for a
// slow daemon.
func TestPromptSettingsCallsStopWhenTheirContextRunsOut(t *testing.T) {
	endpoint := delayServer(t, 400*time.Millisecond)
	link, err := daemonlink.Dial(endpoint, 5*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = link.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = link.SetDispatchQuota(ctx, protocol.DefaultSwarmConcurrencyPolicy())
	if err == nil {
		t.Fatal("SetDispatchQuota with a short deadline succeeded on a slow answer")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 300*time.Millisecond {
		t.Errorf("SetDispatchQuota took %v, want it to stop with its context", elapsed)
	}
}
