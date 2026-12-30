package protocol

import "testing"

func TestProviderColorIdentity(t *testing.T) {
	for alias, name := range map[string]string{" Anthropic ": "claude", "Claude-Code": "claude", "openai": "codex", "Google": "gemini", "OpenCode-Go": "opencode", "magpie": "workbee", "moonshot": "kimi"} {
		if got := ProviderColorToken(alias); got != "provider."+name {
			t.Errorf("%s resolved to %s", alias, got)
		}
	}
	for token := range providerColors {
		light, lok := ProviderColor(token, false)
		dark, dok := ProviderColor(token, true)
		if !lok || !dok || light == dark || len(light) != 7 || len(dark) != 7 {
			t.Errorf("invalid color pair for %s: %s %s", token, light, dark)
		}
	}
	if token := ProviderColorToken("unknown"); token != "textSecondary" {
		t.Fatalf("unexpected fallback %s", token)
	}
}
