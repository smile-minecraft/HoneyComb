package acp

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// managedWorkBeeEnv lists the provider settings the daemon injects into the
// WorkBee process and removes from every third-party provider process.
var managedWorkBeeEnv = []string{
	"WORKBEE_MODEL",
	"WORKBEE_PROVIDER",
	"WORKBEE_BASE_URL",
	"WORKBEE_API_KEY",
	"WORKBEE_EXTRA_HEADERS",
}

// runEnvProbeAgent starts the mock agent subprocess with the process-env
// callback attached and returns the environment snapshot the mock reported.
func runEnvProbeAgent(t *testing.T, providerID string, profileEnv map[string]string, adjust func(AgentProfile) ProcessEnv) map[string]string {
	t.Helper()
	if profileEnv == nil {
		profileEnv = map[string]string{}
	}
	profileEnv[mockServerEnv] = "1"
	profileEnv[mockEnvProbeEnv] = strings.Join(managedWorkBeeEnv, ",")
	caps := ProviderCapabilities{
		ID:                     providerID,
		DisplayName:            "Mock " + providerID,
		Command:                os.Args[0],
		SupportsSessionLoad:    false,
		SupportsDynamicMCP:     true,
		SupportsModelSelection: true,
		SupportsThoughtLevel:   true,
	}
	profile := AgentProfile{
		ProviderID: providerID,
		WorkingDir: t.TempDir(),
		Env:        profileEnv,
	}
	collector := newEventCollector()
	client, err := Start(context.Background(), caps, profile, WithTempRoot(t.TempDir()), WithEventHandler(collector.handle), WithProcessEnv(adjust))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error = %v", err)
	}
	if _, err := client.NewSession(ctx); err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	created := waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
		return event.Kind == protocol.StreamEventStatus && strings.Contains(event.Text, "created")
	})
	index := strings.Index(created.Text, "probe=")
	if index < 0 {
		t.Fatalf("session echo = %q, want the env probe report", created.Text)
	}
	var reported map[string]string
	if err := json.Unmarshal([]byte(created.Text[index+len("probe="):]), &reported); err != nil {
		t.Fatalf("decode env probe %q: %v", created.Text, err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	return reported
}

func TestClientProcessEnvInjectsWorkBeeProviderSettings(t *testing.T) {
	for _, key := range managedWorkBeeEnv {
		t.Setenv(key, "parent-"+key)
	}
	want := map[string]string{
		"WORKBEE_MODEL":         "selected-model-4002",
		"WORKBEE_PROVIDER":      "openai",
		"WORKBEE_BASE_URL":      "https://workbee.example/v1",
		"WORKBEE_API_KEY":       "probe-workbee-key",
		"WORKBEE_EXTRA_HEADERS": `{"X-Tenant":"smile"}`,
	}
	var sawProfile AgentProfile
	reported := runEnvProbeAgent(t, "workbee", map[string]string{
		// A profile value must not win over the host adjustment.
		"WORKBEE_MODEL": "profile-model",
	}, func(profile AgentProfile) ProcessEnv {
		sawProfile = profile
		return ProcessEnv{Set: want}
	})
	if sawProfile.ProviderID != "workbee" {
		t.Fatalf("process-env callback profile = %+v, want the workbee profile", sawProfile)
	}
	for key, value := range want {
		if reported[key] != value {
			t.Errorf("subprocess env %s = %q, want %q", key, reported[key], value)
		}
	}
}

func TestClientProcessEnvRemovesWorkBeeSettingsFromThirdPartyAgents(t *testing.T) {
	for _, providerID := range []string{"opencode", "claude-code", "codex"} {
		t.Run(providerID, func(t *testing.T) {
			for _, key := range managedWorkBeeEnv {
				t.Setenv(key, "parent-"+key)
			}
			var sawProvider string
			reported := runEnvProbeAgent(t, providerID, nil, func(profile AgentProfile) ProcessEnv {
				sawProvider = profile.ProviderID
				return ProcessEnv{Unset: managedWorkBeeEnv}
			})
			if sawProvider != providerID {
				t.Fatalf("process-env callback provider = %q, want %q", sawProvider, providerID)
			}
			for _, key := range managedWorkBeeEnv {
				if reported[key] != "<unset>" {
					t.Errorf("%s subprocess env %s = %q, want it unset", providerID, key, reported[key])
				}
			}
		})
	}
}

// TestSetEnvReplacesEverySpellingOnWindows covers a host that writes a variable
// in another case: Windows takes both for the same one, so only the value of the
// launch may be left there.
func TestSetEnvReplacesEverySpellingOnWindows(t *testing.T) {
	env := map[string]string{"claude_config_dir": "host", "PATH": "p"}
	setEnv(env, "CLAUDE_CONFIG_DIR", "account", "windows")
	if len(env) != 2 || env["CLAUDE_CONFIG_DIR"] != "account" || env["PATH"] != "p" {
		t.Errorf("the environment on Windows = %v", env)
	}
	env = map[string]string{"claude_config_dir": "host"}
	setEnv(env, "CLAUDE_CONFIG_DIR", "account", "linux")
	if len(env) != 2 || env["claude_config_dir"] != "host" {
		t.Errorf("the environment elsewhere = %v", env)
	}
}
