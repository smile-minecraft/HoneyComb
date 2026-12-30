package protocol

import "strings"

// ProviderColorToken resolves aliases to a stable identity shared by both clients.
// Unknown providers keep the neutral foreground instead of borrowing a status.
func ProviderColorToken(name string) string {
	key := strings.ToLower(strings.TrimSpace(name))
	switch key {
	case "anthropic", "claude-code", "claude-agent":
		key = "claude"
	case "openai", "chatgpt":
		key = "codex"
	case "google":
		key = "gemini"
	case "opencodego", "opencode-go":
		key = "opencode"
	case "magpie":
		key = "workbee"
	case "moonshot":
		key = "kimi"
	}
	token := "provider." + key
	if _, ok := providerColors[token]; ok {
		return token
	}
	return "textSecondary"
}

// ProviderColor returns an accent against the selected surface.
func ProviderColor(token string, dark bool) (string, bool) {
	pair, ok := providerColors[token]
	if dark {
		return pair[0], ok
	}
	return pair[1], ok
}

var providerColors = map[string][2]string{
	"provider.claude":      {"#E88C6A", "#A94521"},
	"provider.codex":       {"#79E0C8", "#086B59"},
	"provider.gemini":      {"#9DC2FF", "#295FA9"},
	"provider.opencode":    {"#E2DDEB", "#4B4656"},
	"provider.deepseek":    {"#8CC0FF", "#2359B0"},
	"provider.qwen":        {"#C6B5FF", "#6945A5"},
	"provider.kimi":        {"#98CBFF", "#315993"},
	"provider.glm":         {"#9ED8FA", "#146682"},
	"provider.workbee":     {"#FFD572", "#835700"},
	"provider.antigravity": {"#B8A7FF", "#6444A9"},
	"provider.pi":          {"#F4A8CC", "#963F6B"},
	"provider.copilot":     {"#BDD1EA", "#304D71"},
}
