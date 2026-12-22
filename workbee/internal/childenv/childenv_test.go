package childenv

import (
	"reflect"
	"testing"
)

func TestSecretNamesCoverProviderAndWorkBeeCredentials(t *testing.T) {
	want := []string{
		"WORKBEE_API_KEY",
		"WORKBEE_EXTRA_HEADERS",
		"OPENAI_API_KEY",
		"ANTHROPIC_API_KEY",
		"GEMINI_API_KEY",
		"GOOGLE_GENERATIVE_AI_API_KEY",
		"DEEPSEEK_API_KEY",
		"OPENROUTER_API_KEY",
		"CMD_API_KEY",
		"COMMAND_CODE_API_KEY",
		"OPENKODO_API_KEY",
	}
	if !reflect.DeepEqual(SecretNames, want) {
		t.Fatalf("SecretNames = %v, want %v", SecretNames, want)
	}
	for _, name := range want {
		if !IsSecret(name) {
			t.Fatalf("IsSecret(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"PATH", "HOME", "WORKBEE_MODEL", "OPENAI_BASE_URL", "WORKBEE_MCP_TOKEN"} {
		if IsSecret(name) {
			t.Fatalf("IsSecret(%q) = true, want false", name)
		}
	}
	if !IsSecret("openai_api_key") || !IsSecret("WorkBee_Extra_Headers") {
		t.Fatal("IsSecret must compare case-insensitively")
	}
}

func TestStripRemovesSecretEnvironmentEntries(t *testing.T) {
	in := []string{
		"PATH=/usr/bin",
		"WORKBEE_API_KEY=secret",
		"OPENAI_API_KEY=secret",
		"ANTHROPIC_API_KEY=secret",
		"WORKBEE_MODEL=gpt-5",
		"SSH_AUTH_SOCK=/tmp/agent.sock",
	}
	got := Strip(in)
	want := []string{"PATH=/usr/bin", "WORKBEE_MODEL=gpt-5", "SSH_AUTH_SOCK=/tmp/agent.sock"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Strip() = %v, want %v", got, want)
	}
	if Strip(nil) != nil {
		t.Fatal("Strip(nil) must return nil")
	}
}

func TestStripMapRemovesSecretOverrides(t *testing.T) {
	in := map[string]string{
		"WORKBEE_API_KEY":      "secret",
		"OPENAI_API_KEY":       "secret",
		"WORKBEE_MCP_TOKEN":    "explicit",
		"WORKBEE_MCP_BASE_URL": "https://mcp.example",
	}
	got := StripMap(in)
	want := map[string]string{
		"WORKBEE_MCP_TOKEN":    "explicit",
		"WORKBEE_MCP_BASE_URL": "https://mcp.example",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("StripMap() = %v, want %v", got, want)
	}
	if StripMap(nil) != nil {
		t.Fatal("StripMap(nil) must return nil")
	}
}
