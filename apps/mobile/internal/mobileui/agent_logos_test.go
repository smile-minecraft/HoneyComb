package mobileui

import "testing"

func TestMobileBundledAgentLogosLoad(t *testing.T) {
	ids := []string{
		"amp", "antigravity", "claude", "cline", "codex",
		"cursor-agent", "gemini", "goose", "kimi", "kiro",
		"opencode", "pi", "qwen", "workbee",
	}
	for _, id := range ids {
		if !bundledMobileAgentLogo(id).valid() {
			t.Errorf("expected bundled agent logo for %q to parse cleanly", id)
		}
	}
	aliases := map[string]string{
		"claude-code": "claude",
		"codex-acp":   "codex",
		"gemini-cli":  "gemini",
		"pi-acp":      "pi",
		"qwen-code":   "qwen",
		"openai":      "codex",
		"cursor":      "cursor-agent",
		"amp-acp":     "amp",
		"kimi-code":   "kimi",
		"bee":         "workbee",
	}
	for alias, want := range aliases {
		if got := canonicalAgentLogoID(alias); got != want {
			t.Errorf("canonicalAgentLogoID(%q) = %q, want %q", alias, got, want)
		}
		if !bundledMobileAgentLogo(alias).valid() {
			t.Errorf("expected alias %q to resolve a valid logo", alias)
		}
	}
}
